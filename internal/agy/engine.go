package agy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/host"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
	"github.com/Lynricsy/Oryn/internal/config"
)

// sessionHeader 是 omp 每次请求带的会话 id 头（models.yml 的 compat.sessionHeader）。
const sessionHeader = "x-oryn-agy-session"

// 时长与上限（计划默认 6、7、20）。
const (
	defaultQueueWait   = 60 * time.Second       // 活会话或 orb 回合满时排队多久
	defaultMergeWindow = 250 * time.Millisecond // 并行工具调用的归并窗口
	defaultSettleWait  = 5 * time.Second        // steer 后等旧的 prompt 落定、取消后等回合结束
	defaultPerOrb      = 4                      // 每台 orb 同时进行中的回合
	seedCancelDelay    = 50 * time.Millisecond  // 重放分块发出后多久取消
	rpcTimeout         = 30 * time.Second       // 控制类 ACP 调用的期限
	closeTimeout       = 5 * time.Second        // session/close 的期限；逾期按结果不明处理
	defaultKeepEvery   = time.Minute            // 有回合时记父进程活动的间隔（远小于父进程的空闲回收期限）
)

// nativeTools 是 session/new 的 _meta.antigravity.disabledTools：关掉 agy 的全部原生工具（计划默认 4）。取值形状
// （工具名字符串数组）与名单来自 Hermes 插件对 agy 1.5.2 的记录与 Antigravity 公开的工具名，待真机探针 P3 验证；
// 名单漏掉的工具由绊线兜底（任何非 mcp_oryn_* 的工具进入运行即取消本轮、关会话）。
var nativeTools = []string{
	"run_command", "command_status", "send_command_input", "read_terminal",
	"view_file", "view_file_outline", "view_code_item", "list_dir", "find_by_name", "grep_search", "codebase_search",
	"write_to_file", "replace_file_content", "multi_replace_file_content",
	"read_url_content", "view_content_chunk", "search_web", "browser_subagent", "open_browser_url",
	"generate_image", "task_boundary", "notify_user", "invoke_subagent", "start_subagent",
}

// engine 管 agy 父进程上的连接、全部会话与资源上限。
type engine struct {
	svc       *Service
	host      *host.Host
	sup       *host.Supervisor
	bridge    *mcpbridge.Bridge
	log       *slog.Logger
	version   string
	ledgerDir string

	maxSessions int
	idle        time.Duration
	hold        time.Duration
	ttl         time.Duration
	// 以下默认取包级常量，测试可改（在网关接请求之前）。
	queueWait   time.Duration
	mergeWindow time.Duration
	settleWait  time.Duration
	perOrb      int
	keepEvery   time.Duration // 有回合时多久记一次父进程活动
	touch       func()        // 记一次父进程活动（推迟空闲回收）
	// 测试钩子：过期清理在键级锁之前、挂起超时在发 session/cancel 之前调用。
	beforeExpire     func(key string)
	beforeHoldCancel func(key string)

	// genOff 为真时不再读 agy 会话库的 gen_metadata（一处不合预期即在本进程内永久关掉）。
	genOff atomic.Bool

	mu        sync.Mutex
	conn      *acp.Conn
	rosterDue bool // 父进程重启后还没用 session/new 的结果更新名单
	// 名单发现（roster.go）：discoverDue 为真时父进程重启后还没逐个看过模型；discovery 是进行中的那一次；
	// windows 是探测会话 id → 收它的 usage_update.size。
	discoverDue bool
	discovery   *discovery
	windows     map[string]chan int
	slash       *conv.Slash
	commands    []string
	routes      map[string]*session // ACP 会话 id → 会话
	sessions    map[string]*session // 会话键 → 会话
	slots       map[*session]bool   // 占着活会话名额（有 agy worker）的会话
	zombies     map[*acp.Conn]int   // 结果不明的 worker（关闭没确认、建会话超时）：占着名额直到所在的父进程退出
	zombieN     int
	slotFreed   chan struct{}
	orbTurns    map[string]int
	orbFreed    chan struct{}
	busy        int  // 进行中的回合数：父进程的保活引用，不为零时不让它因空闲被回收
	keeping     bool // 保活循环在跑
	closed      bool

	life    context.Context // 后台任务随网关关停一起取消
	endLife context.CancelFunc
	wg      sync.WaitGroup
}

func newEngine(svc *Service, h *host.Host, cfg config.Antigravity, version string) (*engine, error) {
	e := &engine{
		svc: svc, host: h, bridge: mcpbridge.New(), log: svc.log, version: version,
		ledgerDir:   filepath.Join(h.Dir(), "ledgers"),
		maxSessions: max(cfg.MaxSessions, 1), idle: cfg.IdleTimeout.D(), hold: cfg.HoldLimit.D(), ttl: cfg.SessionTTL.D(),
		queueWait: defaultQueueWait, mergeWindow: defaultMergeWindow, settleWait: defaultSettleWait, perOrb: defaultPerOrb,
		keepEvery: defaultKeepEvery,
		slash:     conv.NewSlash(nil),
		routes:    map[string]*session{}, sessions: map[string]*session{}, slots: map[*session]bool{}, zombies: map[*acp.Conn]int{},
		slotFreed: make(chan struct{}), orbTurns: map[string]int{}, orbFreed: make(chan struct{}), windows: map[string]chan int{},
	}
	if e.idle <= 0 {
		e.idle = 5 * time.Minute
	}
	if e.hold <= 0 {
		e.hold = 150 * time.Second
	}
	if e.ttl <= 0 {
		e.ttl = 336 * time.Hour
	}
	if err := os.MkdirAll(e.ledgerDir, 0o700); err != nil {
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	e.life, e.endLife = context.WithCancel(context.Background())
	e.sup = h.Supervisor(e.ready)
	e.touch = e.sup.Touch
	h.Proxy().SetMCP(e.bridge)
	e.wg.Add(1)
	go e.janitor()
	return e, nil
}

// ready 是父进程启动后的 ACP 握手（clientInfo 如实填，计划默认 5）。
func (e *engine) ready(ctx context.Context, p *host.Proc) error {
	c := acp.NewConn(p.Stdout, p.Stdin, e)
	_, err := c.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersion,
		ClientInfo:      &acp.Implementation{Name: "oryn", Title: "Oryn", Version: e.version},
	})
	if err != nil {
		_ = c.Close()
		return err
	}
	e.mu.Lock()
	e.conn, e.rosterDue, e.discoverDue = c, true, true
	e.mu.Unlock()
	go func() {
		select {
		case <-p.Done():
		case <-c.Done():
		}
		_ = c.Close()
	}()
	return nil
}

// connection 返回活着的父进程上的连接，没有就启动一个。
func (e *engine) connection(ctx context.Context) (*acp.Conn, error) {
	if _, err := e.sup.Get(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, conv.NewError(conv.KindUpstream, err.Error())
	}
	e.touchNow()
	e.mu.Lock()
	c := e.conn
	e.mu.Unlock()
	if c == nil || connDone(c) {
		return nil, conv.NewError(conv.KindUpstream, "agy 父进程刚刚退出")
	}
	return c, nil
}

func connDone(c *acp.Conn) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// restart 结束父进程（登录、登出、换二进制之后）；会话的 worker 随之失效，下次请求 resume 或重放。
func (e *engine) restart() { e.sup.Restart() }

// takeRosterDue 报告这是不是父进程重启后的第一次 session/new。
func (e *engine) takeRosterDue() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	due := e.rosterDue
	e.rosterDue = false
	return due
}

// probe 开一个不带工具的会话确认登录可用，随即关掉它；inspect 为真时还逐个查看模型、返回名单。它和请求的会话一样占
// 活会话名额（怎么占由 slot 定），关不掉时同样记成僵尸名额。不过准入：登录、停用确认要在账号不可用时也能探。
func (e *engine) probe(ctx context.Context, inspect bool, slot func(context.Context, *session) error) (sighting, error) {
	p := newSession(e, "probe-"+randomHex(8), "", true)
	defer p.endLife()
	if err := p.lock(ctx); err != nil {
		return sighting{}, err
	}
	defer p.unlock()
	p.active.Store(true)
	if err := slot(ctx, p); err != nil {
		return sighting{}, err
	}
	c, err := e.connection(ctx)
	if err != nil {
		e.releaseSlot(p)
		return sighting{}, err
	}
	if inspect {
		// 每个父进程只自动发现一次：失败了等下次重启、登录或点刷新，不跟着每个请求重试
		e.mu.Lock()
		e.discoverDue = false
		e.mu.Unlock()
	}
	dir, err := e.host.WorkDir(p.key)
	if err != nil {
		e.releaseSlot(p)
		return sighting{}, conv.NewError(conv.KindUpstream, err.Error())
	}
	defer func() { _ = e.host.RemoveWorkDir(p.key) }()
	resp, err := c.NewSession(ctx, acp.NewSessionRequest{Cwd: dir, Meta: sessionMeta("")})
	if err != nil {
		e.abandon(p, c, err)
		return sighting{}, err
	}
	var v sighting
	if inspect {
		e.takeRosterDue()
		v = e.inspect(ctx, c, resp.SessionID, resp.ConfigOptions)
	}
	e.freeWorker(p, c, resp.SessionID)
	e.removeStore(resp.SessionID)
	if inspect && len(conv.ProbeValues(v.values)) == 0 {
		return sighting{}, conv.NewError(conv.KindUpstream, "agy 没有给出模型名单")
	}
	return v, nil
}

// refreshQuotaAsync 不阻塞额度错误的响应。关停时取消并等查询退出，避免 agy 继续操作宿主目录。
func (e *engine) refreshQuotaAsync() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.wg.Go(func() {
		ctx, cancel := context.WithTimeout(e.life, time.Minute)
		defer cancel()
		_, _ = e.host.RefreshQuota(ctx)
	})
}

// confirmSuspended 独立确认账号是否真被停用（计划第 4 节的熔断要有两处证据）：立即查一次额度，再不行开一个探测会话，
// 任一处的错误同样指向停用才算确认。
func (e *engine) confirmSuspended(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*rpcTimeout)
	defer cancel()
	if _, err := e.host.RefreshQuota(ctx); err != nil && conv.ClassifyError(err.Error()).Kind == conv.KindSuspended {
		return true
	}
	_, err := e.probe(ctx, false, e.acquireSlot)
	return err != nil && classify(err).Kind == conv.KindSuspended
}

// sessionMeta 是 session/new 的 _meta：关原生工具，append 放置时带系统提示词。
func sessionMeta(appendSystem string) acp.Meta {
	ag := map[string]any{"disabledTools": nativeTools}
	if appendSystem != "" {
		ag["systemPrompt"] = map[string]any{"append": appendSystem}
	}
	return acp.Meta{"antigravity": ag}
}

// ---- acp.Handler：按 sessionId 分发 ----

// Update 分发 session/update。
func (e *engine) Update(n acp.SessionNotification) {
	if n.Update.Kind == acp.UpdateAvailableCommands {
		e.setCommands(n.Update.AvailableCommands)
		return
	}
	if n.Update.Kind == acp.UpdateUsage {
		e.sawWindow(n.SessionID, n.Update.Size)
	}
	e.mu.Lock()
	s := e.routes[n.SessionID]
	e.mu.Unlock()
	if s != nil {
		s.onUpdate(n.Update)
	}
}

// RequestPermission 分发权限请求；不认识的会话一律拒绝。
func (e *engine) RequestPermission(_ context.Context, req acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	e.mu.Lock()
	s := e.routes[req.SessionID]
	e.mu.Unlock()
	if s == nil {
		return acp.Reject(req)
	}
	return s.permission(req)
}

func (e *engine) setCommands(cmds []acp.AvailableCommand) {
	names := make([]string, 0, len(cmds))
	for _, c := range cmds {
		names = append(names, strings.TrimPrefix(c.Name, "/"))
	}
	slices.Sort(names)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Equal(names, e.commands) {
		e.commands = names
		e.slash = conv.NewSlash(names)
	}
}

// shaper 返回当前的改写器与斜杠消解。
func (e *engine) shaper() (conv.Shaper, string) {
	cloak, placement := e.svc.promptSettings()
	e.mu.Lock()
	sl := e.slash
	e.mu.Unlock()
	return conv.Shaper{Cloak: cloak, Slash: sl}, placement
}

func (e *engine) route(id string, s *session) {
	if id == "" {
		return
	}
	e.mu.Lock()
	e.routes[id] = s
	e.mu.Unlock()
}

func (e *engine) unroute(id string, s *session) {
	if id == "" {
		return
	}
	e.mu.Lock()
	if e.routes[id] == s {
		delete(e.routes, id)
	}
	e.mu.Unlock()
}

// ---- 会话表 ----

// session 返回键对应的会话（没有就建一个空的）。表里的会话已作废时等它退场（gone）再取，同键不会同时有两个活对象。
func (e *engine) session(ctx context.Context, key, orbID string) (*session, error) {
	for {
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return nil, conv.NewError(conv.KindUpstream, "网关正在关闭")
		}
		s := e.sessions[key]
		if s == nil {
			s = newSession(e, key, orbID, false)
			e.sessions[key] = s
		}
		if !s.dead.Load() {
			e.mu.Unlock()
			return s, nil
		}
		gone := s.gone
		e.mu.Unlock()
		select {
		case <-gone:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// retire 把清理完的会话移出会话表并放行等它退场的一方（持有它的 serial、资源已销毁之后调用）。
func (e *engine) retire(s *session) {
	s.dead.Store(true)
	e.mu.Lock()
	if e.sessions[s.key] == s {
		delete(e.sessions, s.key)
	}
	e.mu.Unlock()
	s.goneOnce.Do(func() { close(s.gone) })
}

// serve 处理一次补全请求。gen 是请求在 HTTP 入口被准入时的账号代次：排队拿到 serial 后再过一次准入，
// 登出或停用之前排进来的请求不会在之后起会话。
func (e *engine) serve(ctx context.Context, gen uint64, orbID, header string, req *conv.ChatRequest, out responder) {
	oneShot := conv.IsOneShot(*req)
	for {
		var s *session
		var err error
		if oneShot {
			s = newSession(e, "os-"+randomHex(16), orbID, true)
			e.mu.Lock()
			closed := e.closed
			if !closed {
				e.sessions[s.key] = s
			}
			e.mu.Unlock()
			if closed {
				out.fail(conv.NewError(conv.KindUpstream, "网关正在关闭"))
				return
			}
		} else if s, err = e.session(ctx, conv.SessionKey(orbID, header, req.Messages), orbID); err != nil {
			if ctx.Err() == nil {
				out.fail(classify(err))
			}
			return
		}
		if s.lock(ctx) != nil {
			return
		}
		if s.dead.Load() {
			s.unlock()
			continue
		}
		if c := e.svc.admit(gen); c != nil {
			s.unlock()
			out.fail(*c)
			return
		}
		retry := s.serve(ctx, gen, req, out)
		if oneShot && !retry {
			e.retire(s) // 答完即作废：finish / 出错路径已经 drop 过
		}
		s.unlock()
		e.kick()
		if !retry {
			e.discoverSoon()
			return
		}
	}
}

// ---- 名额 ----

// liveSessions 是活着的会话（有 agy worker，含结果不明的）的数目。
func (e *engine) liveSessions() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.slots) + e.zombieN
}

// acquireSlot 为会话占一个活会话名额：满了先回收最久没用的空闲会话，全忙就排队，到期回 KindConcurrency。
// 名额被结果不明的 worker 占着、而没有进行中的回合时，重启父进程把它们真正收掉（空闲的 worker 之后 resume）。
// 调用方持有 s 的 serial。
func (e *engine) acquireSlot(ctx context.Context, s *session) error {
	timer := time.NewTimer(e.queueWait)
	defer timer.Stop()
	restarted := false
	for {
		e.mu.Lock()
		if e.slots[s] {
			e.mu.Unlock()
			return nil
		}
		if len(e.slots)+e.zombieN < e.maxSessions {
			e.slots[s] = true
			e.mu.Unlock()
			return nil
		}
		var idle []*session
		for v := range e.slots {
			if v != s && !v.active.Load() {
				idle = append(idle, v)
			}
		}
		stuck := e.zombieN > 0 && e.busy == 0
		ch := e.slotFreed
		e.mu.Unlock()
		slices.SortFunc(idle, func(a, b *session) int { return cmp.Compare(a.lastUsed.Load(), b.lastUsed.Load()) })
		reclaimed := false
		for _, v := range idle {
			if !v.tryLock() {
				continue
			}
			if !v.active.Load() && v.turnless() {
				v.releaseWorker()
				reclaimed = true
			}
			v.unlock()
			if reclaimed {
				break
			}
		}
		if reclaimed {
			continue
		}
		if stuck && !restarted {
			restarted = true
			e.log.Warn("antigravity: 活会话名额被关不掉的 worker 占着，重启 agy 父进程")
			e.restart()
		}
		select {
		case <-ch:
		case <-timer.C:
			return conv.NewError(conv.KindConcurrency, fmt.Sprintf("活着的会话已达上限 %d", e.maxSessions))
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// closeRemote 关掉一个 agy worker；返回是否确认已关（连接断了也算：worker 随父进程没了）。
func (e *engine) closeRemote(conn *acp.Conn, id string) bool {
	if conn == nil || id == "" || connDone(conn) {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	return conn.CloseSession(ctx, id) == nil || connDone(conn)
}

// freeWorker 关掉会话的 worker 并归还名额；关闭没确认时名额记成僵尸，等所在的父进程退出才算真空出来。
func (e *engine) freeWorker(s *session, conn *acp.Conn, id string) {
	if !e.closeRemote(conn, id) {
		e.log.Warn("antigravity: session/close 没有确认，名额留到父进程退出", "session", id)
		e.zombie(conn)
	}
	e.releaseSlot(s)
}

// abandon 在建会话或 resume 失败后归还名额：失败于期限或作废（agy 可能已经建好、只是我们不再等）时结果不明，记成僵尸。
func (e *engine) abandon(s *session, conn *acp.Conn, err error) {
	if conn != nil && !connDone(conn) && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		e.zombie(conn)
	}
	e.releaseSlot(s)
}

// zombie 记一个结果不明的 worker：占一个名额，直到 conn 所在的父进程退出。
func (e *engine) zombie(conn *acp.Conn) {
	e.mu.Lock()
	first := e.zombies[conn] == 0
	e.zombies[conn]++
	e.zombieN++
	e.mu.Unlock()
	if !first {
		return
	}
	go func() {
		<-conn.Done()
		e.mu.Lock()
		e.zombieN -= e.zombies[conn]
		delete(e.zombies, conn)
		e.mu.Unlock()
		e.kick()
	}()
}

// retain 取一个父进程保活引用（回合开始）；引用从零变一时起保活循环。
func (e *engine) retain() {
	e.mu.Lock()
	e.busy++
	start := !e.keeping && !e.closed
	if start {
		e.keeping = true
		e.wg.Add(1)
	}
	every := e.keepEvery
	e.mu.Unlock()
	e.touchNow()
	if start {
		go e.keepalive(every)
	}
}

// unretain 放掉保活引用（回合收尾）；归零时记一次活动，空闲计时从此刻算起。
func (e *engine) unretain() {
	e.mu.Lock()
	e.busy--
	e.mu.Unlock()
	e.touchNow()
}

func (e *engine) touchNow() {
	e.mu.Lock()
	touch := e.touch
	e.mu.Unlock()
	touch()
}

// keepalive 在有进行中的回合时定期记父进程活动：父进程只在保活引用归零、再空闲满期限后才会被回收。引用归零后退出。
func (e *engine) keepalive(every time.Duration) {
	defer e.wg.Done()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-e.life.Done():
			return
		case <-t.C:
		}
		e.mu.Lock()
		busy, touch := e.busy > 0, e.touch
		if !busy {
			e.keeping = false
		}
		e.mu.Unlock()
		if !busy {
			return
		}
		touch()
	}
}

// releaseSlot 释放会话的名额。
func (e *engine) releaseSlot(s *session) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.slots[s] {
		delete(e.slots, s)
		close(e.slotFreed)
		e.slotFreed = make(chan struct{})
	}
}

// kick 唤醒排队等名额的请求：有会话刚变空闲（可回收）。
func (e *engine) kick() {
	e.mu.Lock()
	close(e.slotFreed)
	e.slotFreed = make(chan struct{})
	e.mu.Unlock()
}

// acquireOrb 占一个这台 orb 的回合名额（每台 orb 同时最多 perOrb 个），返回释放函数。
func (e *engine) acquireOrb(ctx context.Context, orbID string) (func(), error) {
	timer := time.NewTimer(e.queueWait)
	defer timer.Stop()
	for {
		e.mu.Lock()
		if e.orbTurns[orbID] < e.perOrb {
			e.orbTurns[orbID]++
			e.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					e.mu.Lock()
					if e.orbTurns[orbID]--; e.orbTurns[orbID] <= 0 {
						delete(e.orbTurns, orbID)
					}
					close(e.orbFreed)
					e.orbFreed = make(chan struct{})
					e.mu.Unlock()
				})
			}, nil
		}
		ch := e.orbFreed
		e.mu.Unlock()
		select {
		case <-ch:
		case <-timer.C:
			return nil, conv.NewError(conv.KindConcurrency, fmt.Sprintf("这台 orb 同时进行中的回合已达上限 %d", e.perOrb))
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// ---- 清理 ----

// all 返回会话表里（match 为 nil 时全部）的会话。
func (e *engine) all(match func(*session) bool) []*session {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		if match == nil || match(s) {
			list = append(list, s)
		}
	}
	return list
}

// killAll 并行作废一组会话，等它们全部清理完。
func killAll(list []*session, full bool) {
	var wg sync.WaitGroup
	for _, s := range list {
		wg.Go(func() { s.kill(full) })
	}
	wg.Wait()
}

// closeAll 作废并清掉全部会话（登出、账号停用）：取消回合、关 worker、删会话库与账本，停掉进行中的名单发现。
func (e *engine) closeAll() {
	e.stopDiscovery()
	killAll(e.all(nil), true)
}

// forgetOrb 清掉一台 orb 名下的会话：内存里的与只在盘上的账本，后者同样先在会话表里占住键再清，返回时都已清完。
func (e *engine) forgetOrb(orbID string) {
	killAll(e.all(func(s *session) bool { return s.orbID == orbID }), true)
	e.scanLedgers(func(key string, meta conv.LedgerMeta, _ time.Time) {
		if meta.OrbID != orbID {
			return
		}
		if s, err := e.session(context.Background(), key, orbID); err == nil {
			s.kill(true)
		}
	})
}

// close 停掉网关：作废全部会话但留下账本与会话库（重启后按账本续接），关父进程与 MCP 桥。
func (e *engine) close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	e.mu.Unlock()
	e.endLife()
	killAll(e.all(nil), false)
	e.sup.Close()
	e.bridge.Close()
	e.wg.Wait()
}

func (e *engine) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

// janitor 定时回收空闲的 worker、清掉过期的会话。
func (e *engine) janitor() {
	defer e.wg.Done()
	every := min(max(e.idle/4, time.Second), time.Minute)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-e.life.Done():
			return
		case <-t.C:
			e.sweep(time.Now())
		}
	}
}

// sweep 回收空闲超过 idle 的 worker（留账本），清掉账本空闲超过 ttl 的会话（会话库、账本、工作目录）。
func (e *engine) sweep(now time.Time) {
	for _, s := range e.all(nil) {
		if s.active.Load() || !s.tryLock() {
			continue
		}
		if !s.dead.Load() && !s.active.Load() && now.Sub(time.Unix(0, s.lastUsed.Load())) >= e.idle && s.turnless() {
			s.releaseWorker()
			if !s.hasLedgerNow() {
				e.retire(s)
			}
		}
		s.unlock()
	}
	e.scanLedgers(func(key string, meta conv.LedgerMeta, mod time.Time) {
		if now.Sub(mod) < e.ttl {
			return
		}
		if h := e.beforeExpire; h != nil {
			h(key)
		}
		e.expireKey(key, meta.OrbID, now)
	})
}

// expireKey 清掉一个看起来过期的会话：先在会话表里占住键、拿到它的 serial，再重新核对账本的修改时间与是否正在用——
// 扫描之后同键请求可能刚写过账本。只为核对而建的空对象核对不过就退场。
func (e *engine) expireKey(key, orbID string, now time.Time) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	s := e.sessions[key]
	created := s == nil
	if created {
		s = newSession(e, key, orbID, false)
		e.sessions[key] = s
	}
	e.mu.Unlock()
	if s.dead.Load() || !s.tryLock() {
		return
	}
	defer s.unlock()
	if s.dead.Load() {
		return
	}
	info, err := os.Stat(e.ledgerPath(key))
	if err != nil || now.Sub(info.ModTime()) < e.ttl || s.active.Load() {
		if created {
			e.retire(s)
		}
		return
	}
	if !s.loaded {
		s.load()
	}
	s.drop()
	e.retire(s)
}

// scanLedgers 对盘上每个账本调用 fn；读不了的账本 meta 为零值（删不删由调用方在键级锁下决定）。
func (e *engine) scanLedgers(fn func(key string, meta conv.LedgerMeta, mod time.Time)) {
	ents, err := os.ReadDir(e.ledgerDir)
	if err != nil {
		return
	}
	for _, de := range ents {
		key, ok := strings.CutSuffix(de.Name(), ".jsonl")
		if !ok || de.IsDir() {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		l, _ := e.readLedger(key)
		fn(key, l.Meta, info.ModTime())
	}
}

// ---- 错误 ----

// classify 把内部错误归到错误映射表的一行。参数错误里先认明确的上下文超长（agy 用 -32602 报 prompt too large），
// 调用方才会压缩后重试；其余参数错误才是通用的 invalid_request。
func classify(err error) conv.Classified {
	var c conv.Classified
	if errors.As(err, &c) {
		return c
	}
	var rpc *acp.RPCError
	if errors.As(err, &rpc) {
		if rpc.Code == acp.CodeInvalidParams {
			if c := conv.ClassifyError(rpc.Message); c.Kind == conv.KindContext {
				return c
			}
			return conv.Classified{Status: 400, Type: "invalid_request_error", Code: "invalid_request", Message: "agy 拒绝了这次请求的参数：" + rpc.Message, Detail: rpc.Message}
		}
		return conv.ClassifyACPError(rpc.Code, rpc.Message)
	}
	return conv.NewError(conv.KindUpstream, err.Error())
}
