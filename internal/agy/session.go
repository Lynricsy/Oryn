package agy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
// 锁：serial 管 worker 的生命周期与全部 ACP 调用（持有它的只有处理请求的 goroutine、回收与清理）；mu 只护内存字段，
// 持有 mu 时绝不做 ACP 调用（Update 在连接的读循环里要取 mu）。先 s.mu 后 e.mu，反过来不行。
type session struct {
	e       *engine
	key     string
	orbID   string
	oneShot bool
	serial  chan struct{}

	active   atomic.Bool  // 正在服务请求或有回合（不能被回收）
	lastUsed atomic.Int64 // 最近一次请求结束的时刻（UnixNano）

	// 以下只在持有 serial 时读写。
	loaded        bool
	fresh         bool // 账本要整体重写（新会话）
	opts          []acp.ConfigOption
	everProduced  bool  // 当前 agy 会话产出过内容
	firstGenFails int   // 首次生成连续失败于裸 RESOURCE_EXHAUSTED 的次数
	genCursor     int64 // gen_metadata 读到的最大 idx；-2 = 还不知道

	mu          sync.Mutex
	conn        *acp.Conn
	acpID       string
	tenant      *mcpbridge.Tenant
	turn        *turn
	ledger      conv.Ledger
	hasLedger   bool
	serving     bool
	noTools     bool
	dead        bool
	cancelServe context.CancelFunc
}

func newSession(e *engine, key, orbID string, oneShot bool) *session {
	s := &session{e: e, key: key, orbID: orbID, oneShot: oneShot, serial: make(chan struct{}, 1), genCursor: -2, loaded: oneShot}
	s.lastUsed.Store(time.Now().UnixNano())
	return s
}

func (s *session) lock(ctx context.Context) error {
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

func (s *session) isDead() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dead
}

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

// serve 处理一次请求（持有 serial）。
func (s *session) serve(ctx context.Context, req *conv.ChatRequest, out responder) {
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
	if !s.loaded {
		s.load()
	}
	s.settle()
	s.mu.Lock()
	stale := s.conn != nil && connDone(s.conn)
	s.mu.Unlock()
	if stale {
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

	var t *turn
	var err error
	from := 0
	if plan.Kind == conv.PlanContinue {
		from = plan.From
		t, err = s.proceed(ctx, req, plan, note)
	} else {
		s.e.log.Debug("antigravity: 重放", "key", s.key, "reason", plan.Reason)
	}
	if t == nil && err == nil {
		from = 0
		t, err = s.rebuild(ctx, req, note)
	}
	if err != nil {
		c := classify(err)
		if ctx.Err() == nil {
			s.fail(ctx, c, out)
		}
		// 排队超时时会话还没动过（续接路径），留着它；其余作废，下次重放
		if c.Kind != conv.KindConcurrency && !s.e.isClosed() {
			s.drop()
		}
		return
	}
	oc := s.pump(ctx, t, out)
	s.finish(req, from, oc)
}

// settle 处理上一次请求之后无人看管时结束的回合：挂起超时取消的 → 脱钩；其余（出错、agy 自己结束、取消没生效）→ 作废重放。
// 回合还挂着时关掉它的挂起计时（这次请求要接手）。
func (s *session) settle() {
	s.mu.Lock()
	t := s.turn
	if t == nil {
		s.mu.Unlock()
		return
	}
	if !t.ended && !t.detaching {
		if s.serving {
			t.holdOff = true
			t.stopHold()
		}
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if !t.waitEnd(s.e.settleWait) {
		s.drop()
		return
	}
	s.mu.Lock()
	if s.turn == t && t.detaching {
		s.turn = nil
		s.active.Store(s.serving)
		s.mu.Unlock()
		t.stop()
		return
	}
	s.mu.Unlock()
	s.drop()
}

// unattendedEnd 在回合于两次请求之间结束时收拾它。
func (s *session) unattendedEnd(t *turn) {
	_ = s.lock(context.Background())
	s.mu.Lock()
	cur := s.turn == t
	s.mu.Unlock()
	if cur {
		s.settle()
	}
	s.unlock()
	s.e.kick()
}

// proceed 执行续接；返回 (nil, nil) 表示要重建。
func (s *session) proceed(ctx context.Context, req *conv.ChatRequest, plan conv.Plan, note string) (*turn, error) {
	if plan.Mode == conv.ModeRelease {
		return s.release(req, plan), nil
	}
	if !s.workerAlive() {
		ok, err := s.resume(ctx, req)
		if err != nil || !ok {
			return nil, err
		}
	}
	if err := s.configure(ctx, req); err != nil {
		return nil, err
	}
	sh, _ := s.e.shaper()
	blocks := s.toolDelta(sh, req)
	if plan.Mode == conv.ModeLate {
		blocks = append(blocks, sh.LateResults(plan.Results, conv.ToolNames(req.Messages), plan.Input)...)
		s.mu.Lock()
		s.ledger.Meta.Pending = nil
		s.mu.Unlock()
	} else {
		blocks = append(blocks, sh.Input(plan.Input)...)
	}
	if note != "" {
		blocks = append(blocks, conv.TextBlock("\n\n"+note))
	}
	return s.startTurn(blocks), nil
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

// release 放行挂起的工具调用（计划默认 16）：图片、大文本与结果之后的输入先作为 steering 送进本轮，等旧的 prompt 落定，
// 再逐个放行 MCP 调用，同一个回合继续输出。回合已经不在时返回 nil（重建）。
func (s *session) release(req *conv.ChatRequest, plan conv.Plan) *turn {
	s.mu.Lock()
	t := s.turn
	if t == nil || t.ended || t.detaching {
		s.mu.Unlock()
		return nil
	}
	t.parked = false
	s.mu.Unlock()
	sh, _ := s.e.shaper()
	names := conv.ToolNames(req.Messages)
	var steer []conv.Block
	type delivery struct {
		pc  *pendingCall
		res mcpbridge.Result
	}
	var ds []delivery
	for _, m := range plan.Results {
		d := sh.DeliverResult(m, names[m.ToolCallID])
		if len(d.Steer) > 0 {
			if len(steer) > 0 {
				steer = append(steer, conv.TextBlock("\n\n"))
			}
			steer = append(steer, d.Steer...)
		}
		ds = append(ds, delivery{t.takeCall(m.ToolCallID), mcpResult(d.MCP, false)})
	}
	if more := append(s.toolDelta(sh, req), sh.Input(plan.Input)...); len(more) > 0 {
		if len(steer) > 0 {
			steer = append(steer, conv.TextBlock("\n\n"))
		}
		steer = append(steer, more...)
	}
	if len(steer) > 0 {
		s.steer(t, steer)
	}
	for _, d := range ds {
		if d.pc != nil {
			d.pc.result <- d.res
		}
	}
	return t
}

// steer 在回合进行中再发一条 session/prompt，等旧的那条落定（最多 settleWait）。
func (s *session) steer(t *turn, blocks []conv.Block) {
	s.mu.Lock()
	prev := t.settled
	t.gen++
	gen := t.gen
	ch := make(chan struct{})
	t.settled = ch
	s.mu.Unlock()
	go t.runPrompt(gen, acpBlocks(blocks), ch)
	timer := time.NewTimer(s.e.settleWait)
	defer timer.Stop()
	select {
	case <-prev:
	case <-timer.C:
	}
}

// rebuild 关掉旧会话、新建会话并重放（计划默认 10、11）。
func (s *session) rebuild(ctx context.Context, req *conv.ChatRequest, note string) (*turn, error) {
	s.drop()
	s.everProduced = false
	if err := s.e.acquireSlot(ctx, s); err != nil {
		return nil, err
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
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rpcTimeout)
	defer cancel()
	resp, err := conn.NewSession(rctx, acp.NewSessionRequest{Cwd: dir, McpServers: s.mcpServers(tenant), Meta: sessionMeta(fp.Append)})
	if err != nil {
		tenant.Close()
		return nil, err
	}
	tenant.Bind(resp.SessionID)
	s.mu.Lock()
	s.conn, s.acpID, s.tenant = conn, resp.SessionID, tenant
	s.ledger = conv.Ledger{Meta: conv.LedgerMeta{Key: s.key, OrbID: s.orbID, SessionID: resp.SessionID, Model: req.Model, Tools: tools}}
	s.hasLedger = !s.oneShot
	s.mu.Unlock()
	s.e.route(resp.SessionID, s)
	s.fresh, s.genCursor, s.opts = true, -1, resp.ConfigOptions
	if s.e.takeRosterDue() {
		s.e.svc.rosterSeen(rosterOf(resp.ConfigOptions))
	}
	if err := s.configure(ctx, req); err != nil {
		return nil, err
	}
	last := len(fp.Chunks) - 1
	for _, chunk := range fp.Chunks[:last] {
		if err := s.seed(conn, resp.SessionID, chunk); err != nil {
			return nil, err
		}
	}
	return s.startTurn(fp.Chunks[last]), nil
}

// seed 把重放的一块送进会话：agy 接受后立即取消（只为把历史留在会话里），输出丢弃（此时没有回合，Update 不收）。
func (s *session) seed(conn *acp.Conn, id string, blocks []conv.Block) error {
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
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
	conn, err := s.e.connection(ctx)
	if err != nil {
		return false, err
	}
	dir, err := s.e.host.WorkDir(s.key)
	if err != nil {
		return false, conv.NewError(conv.KindUpstream, err.Error())
	}
	var tools []conv.MCPTool
	for _, mt := range conv.CompactTools(req.Tools).Tools {
		if mt.Name == conv.CallToolName || (known != nil && known.Advertised[mt.Name] != "") {
			tools = append(tools, mt)
		}
	}
	tenant := s.e.bridge.Open(&tenantHandler{s: s, tools: bridgeTools(tools)})
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rpcTimeout)
	defer cancel()
	resp, err := conn.ResumeSession(rctx, acp.ResumeSessionRequest{SessionID: sid, Cwd: dir, McpServers: s.mcpServers(tenant)})
	if err != nil {
		tenant.Close()
		s.e.releaseSlot(s)
		s.e.log.Info("antigravity: session/resume 失败，改为重放", "key", s.key, "err", err)
		return false, nil
	}
	tenant.Bind(sid)
	s.mu.Lock()
	s.conn, s.acpID, s.tenant = conn, sid, tenant
	s.mu.Unlock()
	s.e.route(sid, s)
	s.opts = resp.ConfigOptions
	s.genCursor = -2
	return true, nil
}

func (s *session) mcpServers(t *mcpbridge.Tenant) []acp.McpServer {
	url := "http://" + s.e.host.Proxy().Addr() + t.Path()
	return []acp.McpServer{acp.HTTPServer(conv.MCPServerName, url, acp.HTTPHeader{Name: "Authorization", Value: t.Authorization()})}
}

// configure 按请求设模型与思考档位（session/set_config_option）。
func (s *session) configure(ctx context.Context, req *conv.ChatRequest) error {
	meta, _ := s.e.svc.modelMeta(req.Model)
	effort := conv.MapEffort(req.ReasoningEffort, meta.Efforts, meta.DefaultEffort)
	s.mu.Lock()
	conn, id := s.conn, s.acpID
	s.ledger.Meta.Model = req.Model
	s.mu.Unlock()
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rpcTimeout)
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
	mo := acp.FindOption(s.opts, acp.ConfigModel)
	var advertised []string
	if mo != nil {
		advertised = mo.Values()
	}
	value := conv.AgyModelValue(req.Model, effort, meta.DefaultEffort, advertised)
	if mo != nil && mo.CurrentValue != value {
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

func containsValue(vs []string, v string) bool {
	for _, x := range vs {
		if x == v {
			return true
		}
	}
	return false
}

// startTurn 发一条 session/prompt，开一个新回合。
func (s *session) startTurn(blocks []conv.Block) *turn {
	ch := make(chan struct{})
	s.mu.Lock()
	t := &turn{s: s, conn: s.conn, acpID: s.acpID, wake: make(chan struct{}, 1), endCh: make(chan struct{}),
		calls: map[string]*pendingCall{}, toolIDs: map[string]bool{}, gen: 1, settled: ch}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	s.turn = t
	s.active.Store(true)
	s.mu.Unlock()
	go t.runPrompt(1, acpBlocks(blocks), ch)
	return t
}

// ---- 结束与清理 ----

// fail 报错并按类别更新诊断与账号状态；同一会话首次生成连续两次裸 RESOURCE_EXHAUSTED、而额度还有余量时判为提示词被拒。
func (s *session) fail(ctx context.Context, c conv.Classified, out responder) {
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
	}
	if c.Kind == conv.KindQuota {
		go func() {
			qctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_, _ = s.e.host.RefreshQuota(qctx)
		}()
	}
	s.e.svc.noteError(c)
	s.e.svc.accountError(c)
	out.fail(c)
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

// drop 作废会话（持有 serial）：取消回合、关 worker、删 agy 会话库、账本与工作目录。下一次请求重放。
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
		t.stop()
	}
	s.closeRemote(conn, id)
	if tenant != nil {
		tenant.Close()
	}
	s.e.unroute(id, s)
	s.e.releaseSlot(s)
	s.e.removeStore(id)
	if ledgerID != id {
		s.e.removeStore(ledgerID)
	}
	if !s.oneShot {
		s.e.removeLedger(s.key)
	}
	_ = s.e.host.RemoveWorkDir(s.key)
	s.fresh, s.opts, s.genCursor = false, nil, -2
}

// releaseWorker 回收 agy worker（空闲回收、名额回收），账本与会话库留着，下次 session/resume。持有 serial、没有回合时调用。
func (s *session) releaseWorker() {
	s.mu.Lock()
	conn, id, tenant := s.conn, s.acpID, s.tenant
	s.conn, s.acpID, s.tenant = nil, "", nil
	s.mu.Unlock()
	s.closeRemote(conn, id)
	if tenant != nil {
		tenant.Close()
	}
	s.e.unroute(id, s)
	s.e.releaseSlot(s)
}

func (s *session) closeRemote(conn *acp.Conn, id string) {
	if conn == nil || id == "" || connDone(conn) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = conn.CloseSession(ctx, id)
}

// kill 作废会话：取消进行中的请求，等它退出后清理。full 为假时（网关关停）留下账本与会话库。
func (s *session) kill(full bool) {
	s.mu.Lock()
	s.dead = true
	cancel := s.cancelServe
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if s.lock(ctx) != nil {
		return
	}
	defer s.unlock()
	if full {
		s.drop()
		return
	}
	s.mu.Lock()
	t := s.turn
	s.turn = nil
	tenant := s.tenant
	s.mu.Unlock()
	if t != nil {
		t.stop()
	}
	if tenant != nil {
		tenant.Close()
	}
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
