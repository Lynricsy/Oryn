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
	"slices"
	"strings"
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
	applied       appliedConfig // 最近一次核实过的模型与档位
	everProduced  bool          // 当前 agy 会话产出过内容（文本、思考或工具调用）
	firstGenFails int           // 首次生成连续失败于裸 RESOURCE_EXHAUSTED 的次数
	genCursor     int64         // gen_metadata 读到的最大 idx（worker 一到手就定好）
	genStale      bool          // 上个回合的用量按 prompt 的 usage 报过了：它晚写进会话库的行要跳过，否则记两遍
	detachedUse   conv.Tokens   // 挂起超时取消时未报的用量，只补给同会话同模型
	detachedModel string
	gen           uint64        // 当前请求被准入时的账号代次
	stallWait     time.Duration // 模型多久没有任何进展就取消本轮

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
	seeding     bool               // 正在发重放分块（没有回合）
	seedTrip    string             // 重放分块期间进入运行的原生工具
	liveOpts    []acp.ConfigOption // agy 主动报来、还没并进 opts 的配置项
	cancelServe context.CancelFunc
}

// appliedConfig 是会话上生效的模型与档位，以及它对应的请求。
type appliedConfig struct {
	model, requested string // 请求的模型与 reasoning_effort
	value, level     string // agy 的 model 与 thought_level 取值；level 为空表示这个模型没有可调的档位
}

// modelStallWait 是模型多久没有任何进展（正文、思考、工具、用量，什么通知都没有）就取消本轮。agy 会静默重试上游错误、
// 部分模型不流出思考，所以放得很宽，只需短于 omp 自己的流空闲看门狗（15 分钟）。等工具结果的时间不算。
const modelStallWait = 10 * time.Minute

// preserved 标记「会话还没被动过」的失败：账本、会话库与历史仍对得上，这次请求只报错，会话留给下一次续接。
type preserved struct{ err error }

func (p preserved) Error() string { return p.err.Error() }
func (p preserved) Unwrap() error { return p.err }

func newSession(e *engine, key, orbID string, oneShot bool) *session {
	s := &session{e: e, key: key, orbID: orbID, oneShot: oneShot, serial: make(chan struct{}, 1), gone: make(chan struct{}),
		genCursor: -1, loaded: oneShot, stallWait: modelStallWait, toolIDs: map[string]bool{}}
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
	if s.isAside(req) {
		s.serveAside(ctx, gen, req, out)
		return false
	}
	s.settle()
	s.mu.Lock()
	stale, t := s.conn != nil && connDone(s.conn), s.turn
	s.mu.Unlock()
	if stale {
		if t != nil { // settle 之后还在的回合都挂起着：工具结果转为迟到结果送
			s.finalize(t)
		}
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
	t = nil
	var err error
	from := 0
	if plan.Kind == conv.PlanContinue {
		from = plan.From
		if plan.Mode == conv.ModeRelease {
			t = s.release(req, plan, note)
		} else if err = take(); err == nil {
			t, err = s.proceed(ctx, req, plan, note, &quota)
		} else {
			err = preserved{err}
		}
	} else {
		s.e.log.Debug("antigravity: 重放", "key", s.key, "reason", plan.Reason)
	}
	if t == nil && err == nil {
		from = 0
		if !s.turnless() { // 旧回合占着这台 orb 的名额，先收掉，免得排队等自己
			s.drop()
		}
		if err = take(); err == nil {
			t, err = s.rebuild(ctx, req, note, &quota)
		}
	}
	if err != nil {
		c := classify(err)
		if ctx.Err() == nil {
			s.fail(ctx, c, out, true, gen)
		}
		// 会话还没动过的（排队超时、恢复失败于账号或配额、请求在发出之前取消）留着它；其余作废，下次重放
		var keep preserved
		if !errors.As(err, &keep) && c.Kind != conv.KindConcurrency && !s.e.isClosed() {
			s.drop()
		}
		return false
	}
	oc := s.pump(ctx, t, out)
	s.finish(req, from, oc)
	return false
}

// isAside 报告这是不是借用了主对话会话键的临时请求（摘要之类）：主对话正等工具结果，来的请求却不带工具、也接不上账本。
// 按普通重建处理会把挂起的回合与整个会话作废。
func (s *session) isAside(req *conv.ChatRequest) bool {
	if s.oneShot || len(req.Tools) > 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.ledger.Meta
	return len(m.Pending) > 0 && m.Tools != nil && len(m.Tools.Known) > 0 &&
		conv.PlanTurn(conv.PlanInput{Ledger: s.ledger.Entries, State: conv.StateDetached, Pending: m.Pending, Messages: req.Messages}).Kind == conv.PlanRebuild
}

// serveAside 在一个用完即弃的会话里答临时请求，主会话（账本、挂起的回合与它的计时）不受影响。全程持有主会话的 serial。
func (s *session) serveAside(ctx context.Context, gen uint64, req *conv.ChatRequest, out responder) {
	a := newSession(s.e, "os-"+randomHex(16), s.orbID, true)
	a.stallWait = s.stallWait
	a.serial <- struct{}{} // 新对象，没有别人拿着
	s.e.mu.Lock()
	closed := s.e.closed
	if !closed {
		s.e.sessions[a.key] = a
	}
	s.e.mu.Unlock()
	if closed || a.serve(ctx, gen, req, out) {
		out.fail(conv.NewError(conv.KindUpstream, "会话已被关闭"))
	}
	s.e.retire(a)
	a.unlock()
	s.e.kick()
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
		return nil, preserved{err}
	}
	sh, _ := s.e.shaper()
	blocks, tools := s.toolDelta(sh, req)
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
	if size, budget := conv.PromptCost(blocks), conv.BudgetBytes(meta.ContextWindow); size > budget {
		return nil, preserved{conv.NewError(conv.KindContext, fmt.Sprintf("本次输入约 %d KiB，超过预算 %d KiB", size>>10, budget>>10))}
	}
	if err := ctx.Err(); err != nil { // 请求已取消而输入还没发出：会话原样留着
		return nil, preserved{err}
	}
	if s.genStale {
		s.genCursor, s.genStale = max(s.genCursor, s.e.genMax(s.agyID())), false
	}
	chunks := conv.ChunkPrompt(blocks, conv.PromptChunkBytes)
	s.mu.Lock()
	s.ledger.Meta.Tools = tools
	s.mu.Unlock()
	if err := s.seedAll(ctx, chunks[:len(chunks)-1], req.Model); err != nil {
		return nil, err
	}
	if plan.Mode == conv.ModeLate {
		s.mu.Lock()
		s.ledger.Meta.Pending = nil
		s.mu.Unlock()
	}
	return s.startTurn(chunks[len(chunks)-1], req.Model, quota), nil
}

func (s *session) agyID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acpID
}

// toolDelta 比较这次请求的工具与会话已知的，返回增量通知块（没变化时为空）与新的工具集；工具集由调用方在通知送出时记下。
func (s *session) toolDelta(sh conv.Shaper, req *conv.ChatRequest) ([]conv.Block, *conv.ToolSet) {
	s.mu.Lock()
	ts := s.ledger.Meta.Tools
	s.mu.Unlock()
	if ts == nil {
		ts = conv.NewToolSet(nil, nil)
	}
	delta, next := ts.Delta(req.Tools)
	if delta == "" {
		return nil, next
	}
	return []conv.Block{sh.Text(delta + "\n\n")}, next
}

// release 放行挂起的工具调用（计划默认 16）：先原子地核对并认领全部要放行的调用；图片、大文本、结果之后的输入与
// tool_choice 的要求作为 steering 送进本轮，等旧的 prompt 落定（agy 接受了 steering），再逐个放行 MCP 调用，同一个回合
// 继续输出。steering 超过单条 prompt 的上限时分几条依次送。任何一步不成立（回合不在、调用已被 agy 放弃、模型或档位要换、
// steering 超过总预算或没被接受）都返回 nil，按这次请求的完整历史重建；认领了的调用随旧回合收尾而放弃，结果不算已交付。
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
	more, tools := s.toolDelta(sh, req)
	more = append(more, sh.Input(plan.Input)...)
	if note != "" {
		more = append(more, conv.TextBlock(note))
	}
	if len(more) > 0 {
		if len(steer) > 0 {
			steer = append(steer, conv.TextBlock("\n\n"))
		}
		steer = append(steer, more...)
	}
	s.mu.Lock()
	s.ledger.Meta.Tools = tools
	s.mu.Unlock()
	if len(steer) > 0 {
		meta, _ := s.e.svc.modelMeta(req.Model)
		if conv.PromptCost(steer) > conv.BudgetBytes(meta.ContextWindow) {
			s.e.log.Info("antigravity: steering 超过总预算，改为重放", "key", s.key)
			return nil
		}
		for _, chunk := range conv.ChunkPrompt(steer, conv.PromptChunkBytes) {
			if !s.steer(t, chunk, req.Model) {
				s.e.log.Info("antigravity: steering 没有被接受，改为重放", "key", s.key)
				return nil
			}
		}
		// 等 steering 落定期间 agy 可能已放弃调用：结果送不到，不能当作已交付
		for _, pc := range pcs {
			if pc.ctx.Err() != nil {
				s.e.log.Info("antigravity: 等 steering 期间工具调用已被放弃，改为重放", "key", s.key)
				return nil
			}
		}
	}
	for i, pc := range pcs {
		pc.result <- results[i]
	}
	return t
}

// steer 在回合进行中再发一条 session/prompt，等旧的那条落定；落定而回合没有结束即 agy 接受了 steering。最多等 settleWait，
// 带音视频或 PDF 时 agy 要先处理附件，放宽到 rpcTimeout。
func (s *session) steer(t *turn, blocks []conv.Block, model string) bool {
	wait := s.e.settleWait
	if slices.ContainsFunc(blocks, conv.Block.IsMedia) {
		wait = max(wait, rpcTimeout)
	}
	s.mu.Lock()
	prev := t.settled
	t.prompt++
	t.heard = false
	seq := t.prompt
	ch := make(chan struct{})
	t.settled = ch
	s.mu.Unlock()
	go t.runPrompt(seq, mediaBlocks(blocks, t.conn.Capabilities(), model), ch)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-prev:
		return !t.isEnded()
	case <-t.endCh:
		return false
	case <-timer.C:
		return false
	}
}

// rebuild 关掉旧会话、新建会话并重放（计划默认 10、11）。
func (s *session) rebuild(ctx context.Context, req *conv.ChatRequest, note string, quota *func()) (*turn, error) {
	compacted := conv.CompactTools(req.Tools)
	sh, placement := s.e.shaper()
	meta, _ := s.e.svc.modelMeta(req.Model)
	fp, err := conv.BuildFirstPrompt(req.Messages, conv.PromptOptions{
		Shaper: sh, Placement: placement, Contracts: compacted.Contracts,
		BudgetBytes: conv.BudgetBytes(meta.ContextWindow), Note: note,
	})
	if err != nil {
		return nil, preserved{err}
	}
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
	tools := conv.NewToolSet(req.Tools, compacted.Deferred)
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
	s.toolIDs, s.liveOpts = map[string]bool{}, nil
	s.ledger = conv.Ledger{Meta: conv.LedgerMeta{Key: s.key, OrbID: s.orbID, SessionID: resp.SessionID, Model: req.Model, Tools: tools}}
	s.hasLedger = !s.oneShot
	s.mu.Unlock()
	s.e.route(resp.SessionID, s)
	s.fresh, s.genCursor, s.genStale, s.opts = true, -1, false, resp.ConfigOptions
	if s.e.takeRosterDue() {
		s.e.svc.rosterSeen(rosterOf(resp.ConfigOptions))
	}
	if err := s.configure(req); err != nil {
		return nil, err
	}
	last := len(fp.Chunks) - 1
	if err := s.seedAll(ctx, fp.Chunks[:last], req.Model); err != nil {
		return nil, err
	}
	return s.startTurn(fp.Chunks[last], req.Model, quota), nil
}

// seedAll 依次送进最后一块之前的各块；请求已取消就不再往下发，也不让调用方开回合。
func (s *session) seedAll(ctx context.Context, chunks [][]conv.Block, model string) error {
	s.mu.Lock()
	conn, id := s.conn, s.acpID
	s.mu.Unlock()
	for _, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.seed(conn, id, mediaBlocks(chunk, conn.Capabilities(), model)); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// seed 把一块输入送进会话：agy 接受后立即取消（只为把内容留在会话里），输出丢弃（此时没有回合，Update 不收正文）。
// 期间原生工具进入运行同样触发绊线：取消并报错，会话随后作废。
func (s *session) seed(conn *acp.Conn, id string, blocks []acp.ContentBlock) error {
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

func (s *session) seedPrompt(conn *acp.Conn, id string, blocks []acp.ContentBlock) error {
	ctx, cancel := s.rpcContext()
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := conn.Prompt(ctx, acp.PromptRequest{SessionID: id, Prompt: blocks})
		done <- err
	}()
	t := time.NewTimer(seedCancelDelay)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
	}
	_ = conn.Cancel(id)
	// 没等到确认不能假设分块已经保存，否则会带着缺口继续生成。
	return <-done
}

// resume 在已回收的会话上恢复 worker（计划默认 10）。ok 为假且 err 为 nil 时改走重放：会话不在了、这个 agy 恢复不了，
// 或结果不明（超时；worker 可能已起来，由 abandon 按僵尸名额记着）。与会话本身无关的失败（登录、验证、停用、额度、限流、
// 上游忙、断网、排队、作废）原样报错并保留会话：重放同样会失败，还白费一份历史。父进程恰好退出时换新的再试一次。
func (s *session) resume(ctx context.Context, req *conv.ChatRequest) (bool, error) {
	s.mu.Lock()
	sid := s.ledger.Meta.SessionID
	s.mu.Unlock()
	if sid == "" {
		return false, nil
	}
	for retried := false; ; retried = true {
		conn, err := s.reopen(ctx, req, sid)
		var keep preserved
		switch {
		case err == nil:
			return true, nil
		case errors.As(err, &keep):
			return false, err
		case s.life.Err() != nil || outageKind(err):
			return false, preserved{err}
		case !retried && connLost(conn, err):
			continue
		}
		s.e.log.Info("antigravity: 恢复会话失败，改为重放", "key", s.key, "err", classify(err).Message)
		return false, nil
	}
}

// outageKind 报告错误是不是出在账号、配额、容量或网络上，与会话的内容无关。
func outageKind(err error) bool {
	switch c := classify(err); c.Kind {
	case conv.KindLogin, conv.KindVerification, conv.KindSuspended, conv.KindQuota, conv.KindRateLimit, conv.KindOverloaded, conv.KindConcurrency:
		return true
	case conv.KindUpstream:
		return strings.Contains(strings.ToLower(c.Detail), "network issue connecting to the server")
	}
	return false
}

// connLost 报告一次 ACP 调用是不是因连接断开（父进程退出）而失败。
func connLost(conn *acp.Conn, err error) bool {
	return errors.Is(err, acp.ErrDisconnected) || errors.Is(err, acp.ErrClosed) || (err != nil && conn != nil && connDone(conn))
}

// reopen 试一次恢复。发出 ACP 请求之前的失败都标成 preserved；之后的原样返回，由 resume 判定。
func (s *session) reopen(ctx context.Context, req *conv.ChatRequest, sid string) (*acp.Conn, error) {
	s.mu.Lock()
	known := s.ledger.Meta.Tools
	s.mu.Unlock()
	if err := s.e.acquireSlot(ctx, s); err != nil {
		return nil, preserved{err}
	}
	early := func(err error) (*acp.Conn, error) {
		s.e.releaseSlot(s)
		return nil, preserved{err}
	}
	if c := s.e.svc.admit(s.gen); c != nil {
		return early(*c)
	}
	conn, err := s.e.connection(ctx)
	if err != nil {
		return early(err)
	}
	dir, err := s.e.host.WorkDir(s.key)
	if err != nil {
		return early(conv.NewError(conv.KindUpstream, err.Error()))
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
	resp, err := s.restore(rctx, conn, req, acp.ResumeSessionRequest{SessionID: sid, Cwd: dir, McpServers: s.mcpServers(tenant)})
	if err != nil {
		tenant.Close()
		s.e.abandon(s, conn, err)
		return conn, err
	}
	tenant.Bind(sid)
	s.mu.Lock()
	s.conn, s.acpID, s.tenant = conn, sid, tenant
	s.toolIDs, s.liveOpts = map[string]bool{}, nil
	if known != nil {
		s.ledger.Meta.Tools = &conv.ToolSet{Advertised: advertised, Known: known.Known}
	}
	s.mu.Unlock()
	s.e.route(sid, s)
	if !s.adoptOpts(resp.ConfigOptions) {
		for i := range s.opts { // 没报当前值：恢复前的不作数，下面一定重设
			s.opts[i].CurrentValue = ""
		}
	}
	// 恢复后的第一条 prompt 之前定好用量游标：之后写进会话库的都是这个回合的
	s.genCursor, s.genStale = s.e.genMax(sid), false
	return conn, nil
}

// restore 按握手宣告的能力选恢复方法：有 resume 用 resume（不回放历史），只有 load 用 load。旧 agy 可能两样都不宣告，
// 先试 resume；方法不存在时再试 load，此时 agy 肯定还没动过会话。load 回放的历史在结果之前到达，那时还没有路由，会被丢弃。
func (s *session) restore(ctx context.Context, conn *acp.Conn, req *conv.ChatRequest, r acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	caps := conn.Capabilities()
	r.Meta = sessionMeta(s.appendedSystem(req))
	if caps.SessionCapabilities.Resume != nil || !caps.LoadSession {
		resp, err := conn.ResumeSession(ctx, r)
		var rpc *acp.RPCError
		if !errors.As(err, &rpc) || rpc.Code != acp.CodeMethodNotFound {
			return resp, err
		}
	}
	return conn.LoadSession(ctx, acp.LoadSessionRequest{SessionID: r.SessionID, Cwd: r.Cwd, McpServers: r.McpServers, Meta: r.Meta})
}

// appendedSystem 是 append 放置时随 session/load 重新带上的系统提示词；放在首条 prompt 里的已在历史中，返回空串。
func (s *session) appendedSystem(req *conv.ChatRequest) string {
	sh, placement := s.e.shaper()
	n := 0
	for n < len(req.Messages) && (req.Messages[n].Role == conv.RoleSystem || req.Messages[n].Role == conv.RoleDeveloper) {
		n++
	}
	fp, err := conv.BuildFirstPrompt(req.Messages[:n], conv.PromptOptions{Shaper: sh, Placement: placement, Contracts: conv.CompactTools(req.Tools).Contracts})
	if err != nil {
		return ""
	}
	return fp.Append
}

func (s *session) mcpServers(t *mcpbridge.Tenant) []acp.McpServer {
	url := "http://" + s.e.host.Proxy().Addr() + t.Path()
	return []acp.McpServer{acp.HTTPServer(conv.MCPServerName, url, acp.HTTPHeader{Name: "Authorization", Value: t.Authorization()})}
}

// effortSuffixes 是 agy 用作模型值后缀的档位，由低到高。
var effortSuffixes = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// desiredConfig 按 agy 此刻给出的候选算请求要的 model 取值与思考档位。候选里只有带档位后缀的值时档位就在 value 里，level 为空；
// 当前模型没有可调的档位时 level 也为空。thought_level 的候选随模型而变，换过模型要重新算。
func (s *session) desiredConfig(req *conv.ChatRequest) (value, level string) {
	meta, _ := s.e.svc.modelMeta(req.Model)
	var advertised []string
	if mo := acp.FindOption(s.opts, acp.ConfigModel); mo != nil {
		advertised = mo.Values()
	}
	efforts := meta.Efforts
	if len(advertised) > 0 && !slices.Contains(advertised, req.Model) {
		efforts = nil
		for _, l := range effortSuffixes {
			if slices.Contains(advertised, req.Model+"-"+l) {
				efforts = append(efforts, l)
			}
		}
	}
	value = conv.AgyModelValue(req.Model, conv.MapEffort(req.ReasoningEffort, efforts, meta.DefaultEffort), meta.DefaultEffort, advertised)
	if value != req.Model || (len(meta.Efforts) == 0 && req.ReasoningEffort == "") {
		return value, ""
	}
	if lo := acp.FindOption(s.opts, acp.ConfigThoughtLevel); lo != nil {
		level = conv.MapEffort(req.ReasoningEffort, lo.Values(), meta.DefaultEffort)
	}
	return value, level
}

// configure 按请求设模型与思考档位（session/set_config_option），并核对 agy 报回的当前值。
func (s *session) configure(req *conv.ChatRequest) error {
	s.mu.Lock()
	s.ledger.Meta.Model = req.Model
	s.mu.Unlock()
	s.adoptLiveOpts()
	rctx, cancel := s.rpcContext()
	defer cancel()
	value, _ := s.desiredConfig(req)
	if err := s.setOption(rctx, acp.ConfigModel, value); err != nil {
		return err
	}
	_, level := s.desiredConfig(req)
	if level != "" {
		if err := s.setOption(rctx, acp.ConfigThoughtLevel, level); err != nil {
			return err
		}
	}
	s.applied = appliedConfig{model: req.Model, requested: req.ReasoningEffort, value: value, level: level}
	return nil
}

// adoptLiveOpts 换用 agy 主动报来的配置项（config_option_update），返回有没有。
func (s *session) adoptLiveOpts() bool {
	s.mu.Lock()
	live := s.liveOpts
	s.liveOpts = nil
	s.mu.Unlock()
	return s.adoptOpts(live)
}

// adoptOpts 换用 agy 报回的配置项，返回有没有。按协议是全量：没有 thought_level 就是当前模型不能调档；
// 缺了 model 则保留已知的那项，免得之后再也换不了模型。
func (s *session) adoptOpts(opts []acp.ConfigOption) bool {
	if len(opts) == 0 {
		return false
	}
	if old := acp.FindOption(s.opts, acp.ConfigModel); old != nil && acp.FindOption(opts, acp.ConfigModel) == nil {
		opts = append(slices.Clone(opts), *old)
	}
	s.opts = opts
	return true
}

// setOption 把一个配置项设成 want 并核对：agy 明确报回别的值就报错，不带着旧的模型或档位开回合。agy 没有这一项、
// 或当前值已经是它时什么也不做。结果里不带配置项的旧 agy 按已接受处理。
func (s *session) setOption(ctx context.Context, id, want string) error {
	o := acp.FindOption(s.opts, id)
	if o == nil || o.CurrentValue == want {
		return nil
	}
	s.mu.Lock()
	conn, sid := s.conn, s.acpID
	s.liveOpts = nil
	s.mu.Unlock()
	resp, err := conn.SetConfigOption(ctx, acp.SetConfigOptionRequest{SessionID: sid, ConfigID: o.ID, Value: want})
	if err != nil {
		o.CurrentValue = "" // 可能已生效也可能没有：下次一定重设
		return err
	}
	o.CurrentValue = want
	if !s.adoptOpts(resp.ConfigOptions) && !s.adoptLiveOpts() && id == acp.ConfigModel {
		if lo := acp.FindOption(s.opts, acp.ConfigThoughtLevel); lo != nil {
			lo.CurrentValue = "" // 换了模型，旧模型的档位不作数
		}
	}
	if got := acp.FindOption(s.opts, id); got != nil && got.CurrentValue != "" && got.CurrentValue != want {
		msg := fmt.Sprintf("Antigravity 没有按请求切换 %s：要 %q，实际仍是 %q", id, want, got.CurrentValue)
		return conv.Classified{Status: 400, Type: "invalid_request_error", Code: "model_config_mismatch", Message: msg, Detail: msg}
	}
	return nil
}

// configMatches 报告这次请求要的模型与档位是不是会话开这一轮时设好的那套。放行续在旧回合上，回合中途换不了模型与档位。
func (s *session) configMatches(req *conv.ChatRequest) bool {
	a := s.applied
	if a.model != req.Model {
		return false
	}
	if a.requested == req.ReasoningEffort {
		return true
	}
	value, level := s.desiredConfig(req)
	return value == a.value && level == a.level
}

// startTurn 发一条 session/prompt，开一个新回合；回合接手这台 orb 的回合名额（*quota 置空）并持有父进程的保活引用。
func (s *session) startTurn(blocks []conv.Block, model string, quota *func()) *turn {
	ch := make(chan struct{})
	s.mu.Lock()
	t := &turn{s: s, conn: s.conn, acpID: s.acpID, gen: s.gen, wake: make(chan struct{}, 1), endCh: make(chan struct{}),
		done: make(chan struct{}), calls: map[string]*pendingCall{}, prompt: 1, settled: ch, releaseOrb: *quota, activity: time.Now()}
	*quota = nil
	t.ctx, t.cancel = context.WithCancel(context.Background())
	s.turn = t
	s.active.Store(true)
	s.mu.Unlock()
	s.e.retain()
	go t.runPrompt(1, mediaBlocks(blocks, t.conn.Capabilities(), model), ch)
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
		s.e.refreshQuotaAsync()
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

// finish 按一次响应的结局记账本或作废会话。即使没有可见输出，发过 prompt 也不能假定原生历史没有推进。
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
	s.fresh, s.opts, s.genCursor, s.genStale = false, nil, -1, false
	s.detachedUse, s.detachedModel = conv.Tokens{}, ""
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
	s.everProduced = true // 账本只在回合成功后才写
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
