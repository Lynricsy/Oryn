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
	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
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
	// 以下默认取包级常量，测试可改。
	queueWait   time.Duration
	mergeWindow time.Duration
	settleWait  time.Duration
	perOrb      int

	// genOff 为真时不再读 agy 会话库的 gen_metadata（一处不合预期即在本进程内永久关掉）。
	genOff atomic.Bool

	mu        sync.Mutex
	conn      *acp.Conn
	rosterDue bool // 父进程重启后还没用 session/new 的结果更新名单
	slash     *conv.Slash
	commands  []string
	routes    map[string]*session // ACP 会话 id → 会话
	sessions  map[string]*session // 会话键 → 会话
	slots     map[*session]bool   // 占着活会话名额（有 agy worker）的会话
	slotFreed chan struct{}
	orbTurns  map[string]int
	orbFreed  chan struct{}
	closed    bool

	stop chan struct{}
	wg   sync.WaitGroup
}

func newEngine(svc *Service, h *host.Host, cfg config.Antigravity, version string) (*engine, error) {
	e := &engine{
		svc: svc, host: h, bridge: mcpbridge.New(), log: svc.log, version: version,
		ledgerDir:   filepath.Join(h.Dir(), "ledgers"),
		maxSessions: max(cfg.MaxSessions, 1), idle: cfg.IdleTimeout.D(), hold: cfg.HoldLimit.D(), ttl: cfg.SessionTTL.D(),
		queueWait: defaultQueueWait, mergeWindow: defaultMergeWindow, settleWait: defaultSettleWait, perOrb: defaultPerOrb,
		slash:  conv.NewSlash(nil),
		routes: map[string]*session{}, sessions: map[string]*session{}, slots: map[*session]bool{},
		slotFreed: make(chan struct{}), orbTurns: map[string]int{}, orbFreed: make(chan struct{}),
		stop: make(chan struct{}),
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
	e.sup = h.Supervisor(e.ready)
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
	e.conn, e.rosterDue = c, true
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
	e.sup.Touch()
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

// rosterOf 由 configOptions 生成模型名单。
func rosterOf(opts []acp.ConfigOption) []agyapi.Model {
	m := acp.FindOption(opts, acp.ConfigModel)
	if m == nil {
		return nil
	}
	var levels []string
	if lv := acp.FindOption(opts, acp.ConfigThoughtLevel); lv != nil {
		levels = lv.Values()
	}
	return conv.Roster(m.Values(), levels)
}

// probe 开一个不带工具的会话确认登录可用并取模型名单，随即关掉它。
func (e *engine) probe(ctx context.Context) ([]agyapi.Model, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*rpcTimeout)
	defer cancel()
	c, err := e.connection(ctx)
	if err != nil {
		return nil, err
	}
	const key = "probe"
	dir, err := e.host.WorkDir(key)
	if err != nil {
		return nil, conv.NewError(conv.KindUpstream, err.Error())
	}
	defer func() { _ = e.host.RemoveWorkDir(key) }()
	resp, err := c.NewSession(ctx, acp.NewSessionRequest{Cwd: dir, Meta: sessionMeta("")})
	if err != nil {
		return nil, err
	}
	e.takeRosterDue()
	_ = c.CloseSession(ctx, resp.SessionID)
	e.removeStore(resp.SessionID)
	r := rosterOf(resp.ConfigOptions)
	if len(r) == 0 {
		return nil, conv.NewError(conv.KindUpstream, "agy 没有给出模型名单")
	}
	return r, nil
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

// session 返回键对应的会话（没有就建一个空的）。
func (e *engine) session(key, orbID string) (*session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, conv.NewError(conv.KindUpstream, "网关正在关闭")
	}
	if s := e.sessions[key]; s != nil {
		return s, nil
	}
	s := newSession(e, key, orbID, false)
	e.sessions[key] = s
	return s, nil
}

// forget 把会话移出会话表并作废它（只在持有它的 serial 时调用）。
func (e *engine) forget(s *session) {
	e.mu.Lock()
	if e.sessions[s.key] == s {
		delete(e.sessions, s.key)
	}
	e.mu.Unlock()
	s.mu.Lock()
	s.dead = true
	s.mu.Unlock()
}

// serve 处理一次补全请求。
func (e *engine) serve(ctx context.Context, orbID, header string, req *conv.ChatRequest, out responder) {
	release, err := e.acquireOrb(ctx, orbID)
	if err != nil {
		if ctx.Err() == nil {
			out.fail(classify(err))
		}
		return
	}
	defer release()
	oneShot := conv.IsOneShot(*req)
	for {
		var s *session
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
		} else if s, err = e.session(conv.SessionKey(orbID, header, req.Messages), orbID); err != nil {
			out.fail(classify(err))
			return
		}
		if s.lock(ctx) != nil {
			return
		}
		if s.isDead() {
			s.unlock()
			continue
		}
		s.serve(ctx, req, out)
		if oneShot {
			e.forget(s)
		}
		s.unlock()
		e.kick()
		return
	}
}

// ---- 名额 ----

// liveSessions 是活着的会话（有 agy worker）的数目。
func (e *engine) liveSessions() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.slots)
}

func (e *engine) hasSlot(s *session) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.slots[s]
}

// acquireSlot 为会话占一个活会话名额：满了先回收最久没用的空闲会话，全忙就排队，到期回 KindConcurrency。
// 调用方持有 s 的 serial。
func (e *engine) acquireSlot(ctx context.Context, s *session) error {
	timer := time.NewTimer(e.queueWait)
	defer timer.Stop()
	for {
		e.mu.Lock()
		if e.slots[s] {
			e.mu.Unlock()
			return nil
		}
		if len(e.slots) < e.maxSessions {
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
		select {
		case <-ch:
		case <-timer.C:
			return conv.NewError(conv.KindConcurrency, fmt.Sprintf("活着的会话已达上限 %d", e.maxSessions))
		case <-ctx.Done():
			return ctx.Err()
		}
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

// closeAll 作废并清掉全部会话（登出、账号停用）：取消回合、关 worker、删会话库与账本。
func (e *engine) closeAll() {
	e.mu.Lock()
	list := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		list = append(list, s)
	}
	clear(e.sessions)
	e.mu.Unlock()
	for _, s := range list {
		s.kill(true)
	}
}

// forgetOrb 清掉一台 orb 名下的会话：内存里的与只在盘上的账本。
func (e *engine) forgetOrb(orbID string) {
	e.mu.Lock()
	var list []*session
	for k, s := range e.sessions {
		if s.orbID == orbID {
			list = append(list, s)
			delete(e.sessions, k)
		}
	}
	e.mu.Unlock()
	for _, s := range list {
		s.kill(true)
	}
	e.scanLedgers(func(key string, meta conv.LedgerMeta, _ time.Time) {
		if meta.OrbID == orbID {
			e.removeOnDisk(key, meta)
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
	list := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		list = append(list, s)
	}
	clear(e.sessions)
	e.mu.Unlock()
	close(e.stop)
	for _, s := range list {
		s.kill(false)
	}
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
		case <-e.stop:
			return
		case <-t.C:
			e.sweep(time.Now())
		}
	}
}

// sweep 回收空闲超过 idle 的 worker（留账本），清掉账本空闲超过 ttl 的会话（会话库、账本、工作目录）。
func (e *engine) sweep(now time.Time) {
	e.mu.Lock()
	list := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		list = append(list, s)
	}
	e.mu.Unlock()
	for _, s := range list {
		if s.active.Load() || !s.tryLock() {
			continue
		}
		if !s.active.Load() && now.Sub(time.Unix(0, s.lastUsed.Load())) >= e.idle && s.turnless() {
			s.releaseWorker()
			if !s.hasLedgerNow() {
				e.forget(s)
			}
		}
		s.unlock()
	}
	e.scanLedgers(func(key string, meta conv.LedgerMeta, mod time.Time) {
		if now.Sub(mod) < e.ttl {
			return
		}
		e.mu.Lock()
		s := e.sessions[key]
		e.mu.Unlock()
		if s != nil {
			if s.active.Load() || !s.tryLock() {
				return
			}
			s.drop()
			e.forget(s)
			s.unlock()
			return
		}
		e.removeOnDisk(key, meta)
	})
}

// scanLedgers 对盘上每个账本调用 fn（读不了的账本直接删掉）。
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
		l, err := e.readLedger(key)
		if err != nil {
			_ = os.Remove(e.ledgerPath(key))
			continue
		}
		fn(key, l.Meta, info.ModTime())
	}
}

// removeOnDisk 删掉一个不在内存里的会话的会话库、工作目录与账本。
func (e *engine) removeOnDisk(key string, meta conv.LedgerMeta) {
	e.removeStore(meta.SessionID)
	_ = e.host.RemoveWorkDir(key)
	e.removeLedger(key)
}

// ---- 错误 ----

// classify 把内部错误归到错误映射表的一行。
func classify(err error) conv.Classified {
	var c conv.Classified
	if errors.As(err, &c) {
		return c
	}
	var rpc *acp.RPCError
	if errors.As(err, &rpc) {
		if rpc.Code == acp.CodeInvalidParams {
			return conv.Classified{Status: 400, Type: "invalid_request_error", Code: "invalid_request", Message: "agy 拒绝了这次请求的参数：" + rpc.Message, Detail: rpc.Message}
		}
		return conv.ClassifyACPError(rpc.Code, rpc.Message)
	}
	return conv.NewError(conv.KindUpstream, err.Error())
}
