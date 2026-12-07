package agy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

// session 是一个会话键上的状态（计划第 3 节）：同一个键上的请求经 serial 串行；agy worker（ACP 会话）、账本与进行中的回合。
//
// 锁：serial 管 worker 的生命周期、回合的收尾与全部 ACP 调用（持有它的是处理请求的 goroutine、无人看管的收尾、挂起超时、
// 回收与清理）；mu 只护内存字段，持有 mu 时绝不做 ACP 调用（Update 在连接的读循环里要取 mu）。先 s.mu 后 e.mu，反过来不行。
//
// 作废：dead 置位后不再接请求，但对象留在会话表里，直到持有 serial 的清理者销毁完资源再 retire（关闭 gone）；
// 同键的新请求等 gone 之后才建新对象，旧对象退场前拿不到新的。
type session struct {
	e       *engine
	key     string
	orbID   string
	oneShot bool
	serial  chan struct{}
	life    context.Context // 会话对象的寿命：作废时取消，进行中的 ACP 调用随之放弃
	endLife context.CancelFunc

	dead     atomic.Bool
	gone     chan struct{}
	goneOnce sync.Once
	waiters  atomic.Int32 // 正在等 serial 的一方的数目

	active   atomic.Bool  // 正在服务请求或有回合（不能被回收）
	lastUsed atomic.Int64 // 最近一次请求结束的时刻（UnixNano）

	// 以下只在持有 serial 时读写。
	loaded        bool
	fresh         bool // 账本要整体重写（新会话）
	opts          []acp.ConfigOption
	everProduced  bool   // 当前 agy 会话产出过内容（文本、思考或工具调用）
	firstGenFails int    // 首次生成连续失败于裸 RESOURCE_EXHAUSTED 的次数
	genCursor     int64  // gen_metadata 读到的最大 idx（worker 一到手就定好）
	gen           uint64 // 当前请求被准入时的账号代次

	mu          sync.Mutex
	conn        *acp.Conn
	acpID       string
	tenant      *mcpbridge.Tenant
	toolIDs     map[string]bool // 当前 ACP 会话里 agy 的 tool_call id → 是不是 oryn 的工具
	turn        *turn
	ledger      conv.Ledger
	hasLedger   bool
	serving     bool
	noTools     bool
	seeding     bool   // 正在发重放分块（没有回合）
	seedTrip    string // 重放分块期间进入运行的原生工具
	cancelServe context.CancelFunc
}

func newSession(e *engine, key, orbID string, oneShot bool) *session {
	s := &session{e: e, key: key, orbID: orbID, oneShot: oneShot, serial: make(chan struct{}, 1), gone: make(chan struct{}),
		genCursor: -1, loaded: oneShot, toolIDs: map[string]bool{}}
	s.life, s.endLife = context.WithCancel(context.Background())
	s.lastUsed.Store(time.Now().UnixNano())
	return s
}

func (s *session) lock(ctx context.Context) error {
	s.waiters.Add(1)
	defer s.waiters.Add(-1)
	select {
	case s.serial <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *session) tryLock() bool {
	select {
	case s.serial <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *session) unlock() { <-s.serial }

func (s *session) turnless() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn == nil
}

func (s *session) hasLedgerNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasLedger
}

// workerAlive 报告 agy worker 是否还在（连接没断）。
func (s *session) workerAlive() bool {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	return c != nil && !connDone(c)
}

// rpcContext 是控制类 ACP 调用的期限：会话作废时立即放弃。
func (s *session) rpcContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(s.life, rpcTimeout)
}

// stateLocked 是 PlanTurn 看到的状态。
func (s *session) stateLocked() conv.State {
	switch {
	case !s.hasLedger:
		return conv.StateNone
	case s.turn != nil && s.turn.parked && !s.turn.ended:
		return conv.StateParked
	case s.turn != nil:
		return conv.StateRunning
	case len(s.ledger.Meta.Pending) > 0:
		return conv.StateDetached
	case s.conn != nil:
		return conv.StateIdle
	}
	return conv.StateClosed
}

// ---- 一次请求 ----

// serve 处理一次请求（持有 serial）。会话在拿到 serial 之前已被作废时返回真，调用方换一个会话对象重来。
func (s *session) serve(ctx context.Context, gen uint64, req *conv.ChatRequest, out responder) (retry bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	s.serving, s.cancelServe = true, cancel
	s.active.Store(true)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.serving, s.cancelServe = false, nil
		s.active.Store(s.turn != nil)
		s.mu.Unlock()
		s.lastUsed.Store(time.Now().UnixNano())
	}()
	// kill 先置 dead 再取 cancelServe：要么它取消了这次请求，要么这里看得到 dead
	if s.dead.Load() {
		return true
	}
	s.gen = gen
	if !s.loaded {
		s.load()
	}
	s.settle()
	s.mu.Lock()
	stale, busy := s.conn != nil && connDone(s.conn), s.turn != nil
	s.mu.Unlock()
	switch {
	case stale && busy:
		s.drop()
	case stale:
		s.releaseWorker()
	}

	mode, fname := conv.ParseToolChoice(req.ToolChoice)
	note := conv.ToolChoiceNote(mode, fname)
	s.mu.Lock()
	s.noTools = mode == conv.ToolChoiceNone
	plan := conv.Plan{Kind: conv.PlanRebuild, Reason: "一次性请求"}
	if !s.oneShot {
		plan = conv.PlanTurn(conv.PlanInput{Ledger: s.ledger.Entries, State: s.stateLocked(), Pending: s.ledger.Meta.Pending, Messages: req.Messages})
	}
	s.mu.Unlock()

	// 这台 orb 的回合名额：新回合先占一个，由 startTurn 交给回合，回合收尾时归还；放行续用挂起回合已占的那个。
	// 同键排队等 serial 的请求不占名额。
	var quota func()
	defer func() {
		if quota != nil {
			quota()
		}
	}()
	take := func() error {
		if quota != nil {
			return nil
		}
		r, err := s.e.acquireOrb(ctx, s.orbID)
		quota = r
		return err
	}
	var t *turn
	var err error
	from := 0
	if plan.Kind == conv.PlanContinue {
		from = plan.From
		if plan.Mode == conv.ModeRelease {
			t = s.release(req, plan, note)
		} else if err = take(); err == nil {
			t, err = s.proceed(ctx, req, plan, note, &quota)
		}
	} else {
		s.e.log.Debug("antigravity: 重放", "key", s.key, "reason", plan.Reason)
	}
	if t == nil && err == nil {
		from = 0
		if err = take(); err == nil {
			t, err = s.rebuild(ctx, req, note, &quota)
		}
	}
	if err != nil {
		c := classify(err)
		if ctx.Err() == nil {
			s.fail(ctx, c, out, true, gen)
		}
		// 排队超时时会话还没动过（续接路径），留着它；其余作废，下次重放
		if c.Kind != conv.KindConcurrency && !s.e.isClosed() {
			s.drop()
		}
		return false
	}
	oc := s.pump(ctx, t, out)
	s.finish(req, from, oc)
	return false
}

// settle 处理上一次请求之后留下的回合（持有 serial）：已在 agy 那边结束的就地收尾；还挂着的撤掉挂起计时，这次请求接手。
func (s *session) settle() {
	s.mu.Lock()
	t := s.turn
	if t == nil {
		s.mu.Unlock()
		return
	}
	ended := t.ended
	if !ended {
		t.stopHoldLocked()
	}
	parked := t.parked
	s.mu.Unlock()
	switch {
	case ended:
		s.conclude(t)
	case !parked: // 不该出现：没有读者的回合只会挂起或已结束
		s.drop()
	}
}

// proceed 执行 prompt / late 两种续接；返回 (nil, nil) 表示要重建。
func (s *session) proceed(ctx context.Context, req *conv.ChatRequest, plan conv.Plan, note string, quota *func()) (*turn, error) {
	if !s.workerAlive() {
		ok, err := s.resume(ctx, req)
		if err != nil || !ok {
			return nil, err
		}
	}
	if err := s.configure(req); err != nil {
		return nil, err
	}
	sh, _ := s.e.shaper()
	blocks := s.toolDelta(sh, req)
	if plan.Mode == conv.ModeLate {
		blocks = append(blocks, sh.LateResults(plan.Results, conv.ToolNames(req.Messages), plan.Input)...)
	} else {
		blocks = append(blocks, sh.Input(plan.Input)...)
	}
	if note != "" {
		blocks = append(blocks, conv.TextBlock("\n\n"+note))
	}
	// 与重放同一套预算：本次输入超过总预算回 context_length_exceeded；超过单条 prompt 的上限就分块，前面的块送进会话后取消
	meta, _ := s.e.svc.modelMeta(req.Model)
	if size, budget := promptBytes(blocks), conv.BudgetBytes(meta.ContextWindow); size > budget {
		return nil, conv.NewError(conv.KindContext, fmt.Sprintf("本次输入约 %d KiB，超过预算 %d KiB", size>>10, budget>>10))
	}
	chunks := conv.ChunkPrompt(blocks, conv.PromptChunkBytes)
	s.mu.Lock()
	conn, id := s.conn, s.acpID
	s.mu.Unlock()
	for _, chunk := range chunks[:len(chunks)-1] {
		if err := s.seed(conn, id, chunk); err != nil {
			return nil, err
		}
	}
	if plan.Mode == conv.ModeLate {
		s.mu.Lock()
		s.ledger.Meta.Pending = nil
		s.mu.Unlock()
	}
	return s.startTurn(chunks[len(chunks)-1], quota), nil
}

// imageCostBytes 是预算里一张图片按多少字节计（与 conv 重放预算的计法相同）。
const imageCostBytes = 3 << 10

// promptBytes 是一组块在预算里的字节数。
func promptBytes(blocks []conv.Block) int {
	n := 0
	for _, b := range blocks {
		if b.Type == conv.BlockImage {
			n += imageCostBytes
		} else {
			n += len(b.Text)
		}
	}
	return n
}

// toolDelta 比较这次请求的工具与会话已知的，有变化时返回增量通知块并更新工具集。
func (s *session) toolDelta(sh conv.Shaper, req *conv.ChatRequest) []conv.Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := s.ledger.Meta.Tools
	if ts == nil {
		ts = conv.NewToolSet(nil, nil)
	}
	delta, next := ts.Delta(req.Tools)
	s.ledger.Meta.Tools = next
	if delta == "" {
		return nil
	}
	return []conv.Block{sh.Text(delta + "\n\n")}
}

// release 放行挂起的工具调用（计划默认 16）：先原子地核对并认领全部要放行的调用；图片、大文本、结果之后的输入与
// tool_choice 的要求作为 steering 送进本轮，等旧的 prompt 落定（agy 接受了 steering），再逐个放行 MCP 调用，同一个回合
// 继续输出。任何一步不成立（回合不在、调用已被 agy 放弃、模型或档位要换、steering 太大或没被接受）都返回 nil，
// 按这次请求的完整历史重建；认领了的调用随旧回合收尾而放弃，结果不算已交付。
func (s *session) release(req *conv.ChatRequest, plan conv.Plan, note string) *turn {
	if !s.configMatches(req) {
		s.e.log.Debug("antigravity: 放行时模型或档位要换，改为重放", "key", s.key)
		return nil
	}
	s.mu.Lock()
	t := s.turn
	if t == nil || t.ended || !t.parked {
		s.mu.Unlock()
		return nil
	}
	pcs := make([]*pendingCall, len(plan.Results))
	for i, m := range plan.Results {
		pc := t.calls[m.ToolCallID]
		if pc == nil || pc.ctx.Err() != nil {
			s.mu.Unlock()
			s.e.log.Info("antigravity: 挂起的工具调用已被放弃，改为重放", "key", s.key, "call", m.ToolCallID)
			return nil
		}
		pcs[i] = pc
	}
	for _, m := range plan.Results {
		delete(t.calls, m.ToolCallID)
	}
	t.parked = false
	s.mu.Unlock()

	sh, _ := s.e.shaper()
	names := conv.ToolNames(req.Messages)
	var steer []conv.Block
	results := make([]mcpbridge.Result, len(pcs))
	for i, m := range plan.Results {
		d := sh.DeliverResult(m, names[m.ToolCallID])
		if len(d.Steer) > 0 {
			if len(steer) > 0 {
				steer = append(steer, conv.TextBlock("\n\n"))
			}
			steer = append(steer, d.Steer...)
		}
		results[i] = mcpResult(d.MCP, false)
	}
	more := append(s.toolDelta(sh, req), sh.Input(plan.Input)...)
	if note != "" {
		more = append(more, conv.TextBlock(note))
	}
	if len(more) > 0 {
		if len(steer) > 0 {
			steer = append(steer, conv.TextBlock("\n\n"))
		}
		steer = append(steer, more...)
	}
	if len(steer) > 0 {
		if promptBytes(steer) > conv.PromptChunkBytes {
			s.e.log.Info("antigravity: steering 超过单条 prompt 的上限，改为重放", "key", s.key)
			return nil
		}
		if !s.steer(t, steer) || t.isEnded() {
			s.e.log.Info("antigravity: steering 没有被接受，改为重放", "key", s.key)
			return nil
		}
	}
	for i, pc := range pcs {
		pc.result <- results[i]
	}
	return t
}

// steer 在回合进行中再发一条 session/prompt，等旧的那条落定（最多 settleWait）；落定即 agy 接受了 steering。
func (s *session) steer(t *turn, blocks []conv.Block) bool {
	s.mu.Lock()
	prev := t.settled
	t.prompt++
	seq := t.prompt
	ch := make(chan struct{})
	t.settled = ch
	s.mu.Unlock()
	go t.runPrompt(seq, acpBlocks(blocks), ch)
	timer := time.NewTimer(s.e.settleWait)
	defer timer.Stop()
	select {
	case <-prev:
		return true
	case <-timer.C:
		return false
	}
}

// rebuild 关掉旧会话、新建会话并重放（计划默认 10、11）。
func (s *session) rebuild(ctx context.Context, req *conv.ChatRequest, note string, quota *func()) (*turn, error) {
	s.drop()
	s.everProduced = false
	if err := s.e.acquireSlot(ctx, s); err != nil {
		return nil, err
	}
	// 排队期间账号可能已登出或停用：建 worker 之前再过一次准入
	if c := s.e.svc.admit(s.gen); c != nil {
		return nil, *c
	}
	conn, err := s.e.connection(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := s.e.host.WorkDir(s.key)
	if err != nil {
		return nil, conv.NewError(conv.KindUpstream, err.Error())
	}
	compacted := conv.CompactTools(req.Tools)
	tools := conv.NewToolSet(req.Tools, compacted.Deferred)
	sh, placement := s.e.shaper()
	meta, _ := s.e.svc.modelMeta(req.Model)
	fp, err := conv.BuildFirstPrompt(req.Messages, conv.PromptOptions{
		Shaper: sh, Placement: placement, Contracts: compacted.Contracts,
		BudgetBytes: conv.BudgetBytes(meta.ContextWindow), Note: note,
	})
	if err != nil {
		return nil, err
	}
	tenant := s.e.bridge.Open(&tenantHandler{s: s, tools: bridgeTools(compacted.Tools)})
	rctx, cancel := s.rpcContext()
	defer cancel()
	resp, err := conn.NewSession(rctx, acp.NewSessionRequest{Cwd: dir, McpServers: s.mcpServers(tenant), Meta: sessionMeta(fp.Append)})
	if err != nil {
		tenant.Close()
		s.e.abandon(s, conn, err)
		return nil, err
	}
	tenant.Bind(resp.SessionID)
	s.mu.Lock()
	s.conn, s.acpID, s.tenant = conn, resp.SessionID, tenant
	s.toolIDs = map[string]bool{}
	s.ledger = conv.Ledger{Meta: conv.LedgerMeta{Key: s.key, OrbID: s.orbID, SessionID: resp.SessionID, Model: req.Model, Tools: tools}}
	s.hasLedger = !s.oneShot
	s.mu.Unlock()
	s.e.route(resp.SessionID, s)
	s.fresh, s.genCursor, s.opts = true, -1, resp.ConfigOptions
	if s.e.takeRosterDue() {
		s.e.svc.rosterSeen(rosterOf(resp.ConfigOptions))
	}
	if err := s.configure(req); err != nil {
		return nil, err
	}
	last := len(fp.Chunks) - 1
	for _, chunk := range fp.Chunks[:last] {
		if err := s.seed(conn, resp.SessionID, chunk); err != nil {
			return nil, err
		}
	}
	return s.startTurn(fp.Chunks[last], quota), nil
}

// seed 把一块输入送进会话：agy 接受后立即取消（只为把内容留在会话里），输出丢弃（此时没有回合，Update 不收正文）。
// 期间原生工具进入运行同样触发绊线：取消并报错，会话随后作废。
func (s *session) seed(conn *acp.Conn, id string, blocks []conv.Block) error {
	s.mu.Lock()
	s.seeding, s.seedTrip = true, ""
	s.mu.Unlock()
	err := s.seedPrompt(conn, id, blocks)
	s.mu.Lock()
	s.seeding = false
	trip := s.seedTrip
	s.mu.Unlock()
	if trip != "" {
		return conv.NewError(conv.KindUpstream, fmt.Sprintf("agy 试图运行原生工具 %q，已中止重放并关闭会话", trip))
	}
	return err
}

func (s *session) seedPrompt(conn *acp.Conn, id string, blocks []conv.Block) error {
	ctx, cancel := s.rpcContext()
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := conn.Prompt(ctx, acp.PromptRequest{SessionID: id, Prompt: acpBlocks(blocks)})
		done <- err
	}()
	t := time.NewTimer(seedCancelDelay)
	defer t.Stop()
	select {
	case err := <-done:
		return seedErr(err)
	case <-t.C:
	}
	_ = conn.Cancel(id)
	return seedErr(<-done)
}

func seedErr(err error) error {
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}

// resume 在已回收的会话上 session/resume（计划默认 10）。ok 为假且 err 为 nil 时改走重放。
func (s *session) resume(ctx context.Context, req *conv.ChatRequest) (bool, error) {
	s.mu.Lock()
	sid := s.ledger.Meta.SessionID
	known := s.ledger.Meta.Tools
	s.mu.Unlock()
	if sid == "" {
		return false, nil
	}
	if err := s.e.acquireSlot(ctx, s); err != nil {
		return false, err
	}
	if c := s.e.svc.admit(s.gen); c != nil {
		return false, *c
	}
	conn, err := s.e.connection(ctx)
	if err != nil {
		return false, err
	}
	dir, err := s.e.host.WorkDir(s.key)
	if err != nil {
		return false, conv.NewError(conv.KindUpstream, err.Error())
	}
	// 只重新公布会话建立时直接公布过、且声明没变的工具；Advertised 以新租户实际公布的为准，其余经 call_tool
	current := conv.NewToolSet(req.Tools, nil)
	advertised := map[string]string{}
	var tools []conv.MCPTool
	for _, mt := range conv.CompactTools(req.Tools).Tools {
		switch d := current.Known[mt.Name]; {
		case mt.Name == conv.CallToolName:
		case known != nil && d != "" && known.Advertised[mt.Name] == d:
			advertised[mt.Name] = d
		default:
			continue
		}
		tools = append(tools, mt)
	}
	tenant := s.e.bridge.Open(&tenantHandler{s: s, tools: bridgeTools(tools)})
	rctx, cancel := s.rpcContext()
	defer cancel()
	resp, err := conn.ResumeSession(rctx, acp.ResumeSessionRequest{SessionID: sid, Cwd: dir, McpServers: s.mcpServers(tenant)})
	if err != nil {
		tenant.Close()
		s.e.abandon(s, conn, err)
		s.e.log.Info("antigravity: session/resume 失败，改为重放", "key", s.key, "err", err)
		return false, nil
	}
	tenant.Bind(sid)
	s.mu.Lock()
	s.conn, s.acpID, s.tenant = conn, sid, tenant
	s.toolIDs = map[string]bool{}
	if known != nil {
		s.ledger.Meta.Tools = &conv.ToolSet{Advertised: advertised, Known: known.Known}
	}
	s.mu.Unlock()
	s.e.route(sid, s)
	s.opts = resp.ConfigOptions
	// 恢复后的第一条 prompt 之前定好用量游标：之后写进会话库的都是这个回合的
	s.genCursor = s.e.genMax(sid)
	return true, nil
}

func (s *session) mcpServers(t *mcpbridge.Tenant) []acp.McpServer {
	url := "http://" + s.e.host.Proxy().Addr() + t.Path()
	return []acp.McpServer{acp.HTTPServer(conv.MCPServerName, url, acp.HTTPHeader{Name: "Authorization", Value: t.Authorization()})}
}

// desiredConfig 是请求要的 model 配置值与思考档位。
func (s *session) desiredConfig(req *conv.ChatRequest) (value, effort string) {
	meta, _ := s.e.svc.modelMeta(req.Model)
	effort = conv.MapEffort(req.ReasoningEffort, meta.Efforts, meta.DefaultEffort)
	var advertised []string
	if mo := acp.FindOption(s.opts, acp.ConfigModel); mo != nil {
		advertised = mo.Values()
	}
	return conv.AgyModelValue(req.Model, effort, meta.DefaultEffort, advertised), effort
}

// configure 按请求设模型与思考档位（session/set_config_option）。
func (s *session) configure(req *conv.ChatRequest) error {
	value, effort := s.desiredConfig(req)
	s.mu.Lock()
	conn, id := s.conn, s.acpID
	s.ledger.Meta.Model = req.Model
	s.mu.Unlock()
	rctx, cancel := s.rpcContext()
	defer cancel()
	set := func(o *acp.ConfigOption, value string) error {
		resp, err := conn.SetConfigOption(rctx, acp.SetConfigOptionRequest{SessionID: id, ConfigID: o.ID, Value: value})
		if err != nil {
			return err
		}
		if len(resp.ConfigOptions) > 0 {
			s.opts = resp.ConfigOptions
		} else {
			o.CurrentValue = value
		}
		return nil
	}
	if mo := acp.FindOption(s.opts, acp.ConfigModel); mo != nil && mo.CurrentValue != value {
		if err := set(mo, value); err != nil {
			return err
		}
	}
	if value != req.Model || effort == "" {
		return nil
	}
	if lo := acp.FindOption(s.opts, acp.ConfigThoughtLevel); lo != nil && lo.CurrentValue != effort && containsValue(lo.Values(), effort) {
		return set(lo, effort)
	}
	return nil
}

// configMatches 报告 agy 会话的配置是否已经是这次请求要的。放行续在旧回合上，回合中途换不了模型与档位。
func (s *session) configMatches(req *conv.ChatRequest) bool {
	s.mu.Lock()
	model := s.ledger.Meta.Model
	s.mu.Unlock()
	if model != req.Model {
		return false
	}
	value, effort := s.desiredConfig(req)
	if mo := acp.FindOption(s.opts, acp.ConfigModel); mo != nil && mo.CurrentValue != value {
		return false
	}
	if value != req.Model || effort == "" {
		return true
	}
	lo := acp.FindOption(s.opts, acp.ConfigThoughtLevel)
	return lo == nil || lo.CurrentValue == effort || !containsValue(lo.Values(), effort)
}

func containsValue(vs []string, v string) bool {
	for _, x := range vs {
		if x == v {
			return true
		}
	}
	return false
}

// startTurn 发一条 session/prompt，开一个新回合；回合接手这台 orb 的回合名额（*quota 置空）并持有父进程的保活引用。
func (s *session) startTurn(blocks []conv.Block, quota *func()) *turn {
	ch := make(chan struct{})
	s.mu.Lock()
	t := &turn{s: s, conn: s.conn, acpID: s.acpID, gen: s.gen, wake: make(chan struct{}, 1), endCh: make(chan struct{}),
		done: make(chan struct{}), calls: map[string]*pendingCall{}, prompt: 1, settled: ch, releaseOrb: *quota}
	*quota = nil
	t.ctx, t.cancel = context.WithCancel(context.Background())
	s.turn = t
	s.active.Store(true)
	s.mu.Unlock()
	s.e.retain()
	go t.runPrompt(1, acpBlocks(blocks), ch)
	return t
}

// ---- 结束与清理 ----

// fail 报错并按类别更新诊断与账号状态（持有 serial）；out 为 nil 时（无人看管）只更新状态。
//   - 同一会话首次生成连续两次裸 RESOURCE_EXHAUSTED、而额度还有余量时判为提示词被拒；任何别的结局都结束这个连续计数。
//   - 账号副作用只认可信的来源（trusted：结构化的上游错误，或本步只有那一行通知）；停用还要独立确认（额度查询或
//     session/new 探测同样指向停用）。确认不了只让本次请求失败。gen 是开回合时的账号代次，过期的不改状态。
func (s *session) fail(ctx context.Context, c conv.Classified, out responder, trusted bool, gen uint64) {
	if c.Kind == conv.KindRateLimit && !s.everProduced {
		s.firstGenFails++
		if s.firstGenFails >= 2 {
			qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 50*time.Second)
			room := s.e.svc.quotaHasRoom(qctx)
			cancel()
			if room {
				c = conv.NewError(conv.KindPromptRejected, c.Detail)
			}
		}
	} else {
		s.firstGenFails = 0
	}
	if c.Kind == conv.KindQuota {
		go func() {
			qctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_, _ = s.e.host.RefreshQuota(qctx)
		}()
	}
	if c.Account != "" {
		switch {
		case !trusted:
			s.e.log.Info("antigravity: 正文里的账号类通知不改账号状态", "key", s.key, "kind", c.Kind)
			c.Account = ""
		case c.Kind == conv.KindSuspended && !s.e.confirmSuspended(ctx):
			s.e.log.Warn("antigravity: agy 报告账号停用，独立确认没有证实，只让本次请求失败", "key", s.key)
			c.Account = ""
		}
	}
	s.e.svc.noteError(c)
	s.e.svc.accountError(c, gen)
	if out != nil {
		out.fail(c)
	}
}

// finish 按一次响应的结局记账本或作废会话。
func (s *session) finish(req *conv.ChatRequest, from int, oc outcome) {
	switch oc.kind {
	case outFailed, outGone:
		if !s.e.isClosed() || oc.kind == outFailed {
			s.drop()
		}
		return
	}
	if s.oneShot {
		s.drop()
		return
	}
	entries := conv.EntriesOf(req.Messages[from:])
	entries = append(entries, conv.EntryOf(conv.Message{Role: conv.RoleAssistant, Content: conv.TextContent(oc.text), ToolCalls: toolCallsOf(oc.calls)}))
	var pending []string
	for _, c := range oc.calls {
		pending = append(pending, c.id)
	}
	s.mu.Lock()
	s.ledger.Entries = append(s.ledger.Entries, entries...)
	s.ledger.Meta.Pending = pending
	l := conv.Ledger{Meta: s.ledger.Meta, Entries: s.ledger.Entries}
	s.mu.Unlock()
	var err error
	if s.fresh {
		err = s.e.writeLedger(s.key, l)
		s.fresh = err != nil
	} else {
		err = s.e.appendLedger(s.key, entries, l.Meta)
	}
	if err != nil {
		s.e.log.Warn("antigravity: 写账本失败", "key", s.key, "err", err)
	}
}

// drop 作废会话（持有 serial）：收尾回合、关 worker、删 agy 会话库、账本与工作目录。下一次请求重放。
func (s *session) drop() {
	s.mu.Lock()
	t := s.turn
	s.turn = nil
	conn, id, tenant := s.conn, s.acpID, s.tenant
	s.conn, s.acpID, s.tenant = nil, "", nil
	ledgerID := s.ledger.Meta.SessionID
	s.ledger, s.hasLedger = conv.Ledger{}, false
	s.active.Store(s.serving)
	s.mu.Unlock()
	if t != nil {
		if !t.isEnded() && conn != nil {
			_ = conn.Cancel(id)
		}
		s.finalize(t)
	}
	if tenant != nil {
		tenant.Close()
	}
	s.e.unroute(id, s)
	s.e.freeWorker(s, conn, id)
	s.e.removeStore(id)
	if ledgerID != id {
		s.e.removeStore(ledgerID)
	}
	if !s.oneShot {
		s.e.removeLedger(s.key)
	}
	_ = s.e.host.RemoveWorkDir(s.key)
	s.fresh, s.opts, s.genCursor = false, nil, -1
}

// releaseWorker 回收 agy worker（空闲回收、名额回收），账本与会话库留着，下次 session/resume。持有 serial、没有回合时调用。
func (s *session) releaseWorker() {
	s.mu.Lock()
	conn, id, tenant := s.conn, s.acpID, s.tenant
	s.conn, s.acpID, s.tenant = nil, "", nil
	s.mu.Unlock()
	if tenant != nil {
		tenant.Close()
	}
	s.e.unroute(id, s)
	s.e.freeWorker(s, conn, id)
}

// kill 作废会话：先封住准入（dead）、取消进行中的请求与 ACP 调用，等拿到 serial 后清理，清理完才把它移出会话表。
// 不设放弃的期限：持有 serial 的一方做的每件事都有期限或随 life 取消，清理责任不会半途丢下。
// full 为假时（网关关停）留下账本与会话库。
func (s *session) kill(full bool) {
	s.dead.Store(true)
	s.mu.Lock()
	cancel := s.cancelServe
	s.mu.Unlock()
	s.endLife()
	if cancel != nil {
		cancel()
	}
	_ = s.lock(context.Background())
	defer s.unlock()
	if full {
		if !s.loaded {
			s.load()
		}
		s.drop()
	} else {
		s.mu.Lock()
		t := s.turn
		tenant := s.tenant
		s.tenant = nil
		s.mu.Unlock()
		if t != nil {
			s.finalize(t)
		}
		if tenant != nil {
			tenant.Close()
		}
	}
	s.e.retire(s)
}

// load 读盘上的账本（orynd 重启后）：有挂起调用的按脱钩恢复，其余按已回收。
func (s *session) load() {
	s.loaded = true
	l, err := s.e.readLedger(s.key)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.e.log.Warn("antigravity: 账本读不了，按重放处理", "key", s.key, "err", err)
			s.e.removeLedger(s.key)
		}
		return
	}
	if l.Meta.OrbID != s.orbID {
		return
	}
	s.mu.Lock()
	s.ledger, s.hasLedger = l, true
	s.mu.Unlock()
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- 账本文件 ----

func (e *engine) ledgerPath(key string) string { return filepath.Join(e.ledgerDir, key+".jsonl") }

func (e *engine) readLedger(key string) (conv.Ledger, error) {
	f, err := os.Open(e.ledgerPath(key))
	if err != nil {
		return conv.Ledger{}, err
	}
	defer f.Close()
	return conv.ReadLedger(f)
}

// writeLedger 整体重写账本（先写临时文件再改名）。
func (e *engine) writeLedger(key string, l conv.Ledger) error {
	var buf bytes.Buffer
	if _, err := l.WriteTo(&buf); err != nil {
		return err
	}
	tmp := e.ledgerPath(key) + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, e.ledgerPath(key))
}

// appendLedger 追加新项与一行元数据。
func (e *engine) appendLedger(key string, entries []conv.Entry, meta conv.LedgerMeta) error {
	var buf bytes.Buffer
	if err := conv.AppendEntries(&buf, entries); err != nil {
		return err
	}
	if err := conv.AppendMeta(&buf, meta); err != nil {
		return err
	}
	f, err := os.OpenFile(e.ledgerPath(key), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	return errors.Join(err, f.Close())
}

func (e *engine) removeLedger(key string) { _ = os.Remove(e.ledgerPath(key)) }

// clearLedgers 清空账本目录的内容（登出），目录本身留着供之后写入。
func (e *engine) clearLedgers() error {
	ents, err := os.ReadDir(e.ledgerDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.MkdirAll(e.ledgerDir, 0o700)
		}
		return err
	}
	var errs []error
	for _, de := range ents {
		errs = append(errs, os.RemoveAll(filepath.Join(e.ledgerDir, de.Name())))
	}
	return errors.Join(errs...)
}
