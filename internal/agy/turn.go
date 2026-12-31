package agy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

// turn 是 agy 里进行中的一个回合。它的事件先进缓冲，由处理请求的 goroutine 取走；挂起期间到达的事件留到下一次请求。
//
// 回合持有三样本地资源：这台 orb 的回合名额、父进程的保活引用、挂起中的 MCP 调用。它们只在 finalize 里释放，
// finalize 只由持有会话 serial 的一方调用（处理请求的 goroutine、无人看管时的收尾、挂起超时、作废），所以有且只有一条收尾路径。
type turn struct {
	s       *session
	conn    *acp.Conn
	acpID   string
	gen     uint64 // 开这个回合的请求被准入时的账号代次：账号副作用只认这一代
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	endCh   chan struct{} // agy 那边结束（代表回合的 prompt 返回或绊线）时关闭
	done    chan struct{} // 本地收尾（finalize）完成时关闭：挂起的 MCP 调用随之放弃
	settled chan struct{} // 当前这条 session/prompt 落定时关闭
	// releaseOrb 归还这台 orb 的回合名额（回合挂起期间一直占着，续接复用）。
	releaseOrb func()

	// 以下由 s.mu 保护。
	events     []event
	activity   time.Time // agy 最近一次有动静（任何通知、权限请求或工具调用）的时刻
	heard      bool      // 当前这条 session/prompt 发出后收到过正文、思考或工具调用
	settledUse acp.Usage // 被 steering 顶替、先行落定的各条 session/prompt 的用量之和
	prompt     int       // 当前代表回合的 session/prompt 的代号；steer 之后旧的那条返回时不算回合结束
	ended      bool
	final      bool // 已经 finalize
	parked     bool
	detaching  bool // 挂起超时，已在 serial 下发 session/cancel
	hold       *time.Timer
	holdSeq    int // 每次布置或撤掉挂起计时加一：过期的计时回调认得出自己已作废
	calls      map[string]*pendingCall

	// 以下只由持有 serial 的一方读写。
	filter   conv.NoticeFilter
	stepOut  bool        // 本步（回合开始或上次挂起之后）产出过文本、思考或工具调用
	reported conv.Tokens // 本回合已经报过的用量（逐字段）
}

type eventKind int

const (
	evText eventKind = iota
	evThought
	evCall
	evDone
)

type event struct {
	kind  eventKind
	text  string
	call  *pendingCall
	stop  string
	usage *acp.Usage
	err   error
}

// pendingCall 是一次挂起的 MCP 工具调用。
type pendingCall struct {
	id     string // 发给 omp 的 call id
	name   string // omp 的工具名
	args   string // 参数 JSON（斜杠已还原）
	ctx    context.Context
	result chan mcpbridge.Result
}

// pushLocked 追加一个事件并唤醒读者（持有 s.mu）。
func (t *turn) pushLocked(ev event) {
	t.events = append(t.events, ev)
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// endLocked 把回合标成在 agy 那边结束（持有 s.mu）。
func (t *turn) endLocked() {
	if !t.ended {
		t.ended = true
		close(t.endCh)
	}
}

func (t *turn) isEnded() bool {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	return t.ended
}

func (t *turn) waitEnd(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-t.endCh:
		return true
	case <-timer.C:
		return false
	}
}

// stopHoldLocked 撤掉挂起计时（持有 s.mu）。
func (t *turn) stopHoldLocked() {
	t.holdSeq++
	if t.hold != nil {
		t.hold.Stop()
		t.hold = nil
	}
}

// takeCall 取出一个挂起中的调用。
func (t *turn) takeCall(id string) *pendingCall {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	pc := t.calls[id]
	delete(t.calls, id)
	return pc
}

// finalize 是回合唯一的本地收尾（持有 serial）：标成结束、撤计时、放弃挂起的 MCP 调用、取消进行中的 prompt 调用，
// 归还 orb 名额与父进程保活引用。可重复调用。
func (s *session) finalize(t *turn) {
	s.mu.Lock()
	if t.final {
		s.mu.Unlock()
		return
	}
	t.final = true
	t.endLocked()
	t.stopHoldLocked()
	t.calls = nil
	if s.turn == t {
		s.turn = nil
	}
	s.active.Store(s.serving || s.turn != nil)
	s.mu.Unlock()
	close(t.done)
	t.cancel()
	if t.releaseOrb != nil {
		t.releaseOrb()
	}
	s.e.unretain()
}

// runPrompt 发一条 session/prompt 并等它返回；它若仍代表回合，返回即回合结束：结果进缓冲，并安排无人看管时的收尾
// （有读者时读者先收尾，收尾 goroutine 拿到 serial 后看到已收尾就什么也不做）。agy 在推理之前就以参数错误拒收附件时，
// 把附件换成说明文字重发一次，否则之后每次重放都会带上同一个坏文件。
func (t *turn) runPrompt(seq int, blocks []acp.ContentBlock, settled chan struct{}) {
	defer close(settled) // 落定时回合的状态已经更新完
	s := t.s
	resp, err := t.conn.Prompt(t.ctx, acp.PromptRequest{SessionID: t.acpID, Prompt: blocks})
	var rpc *acp.RPCError
	if errors.As(err, &rpc) {
		// agy 可能在参数错误里回显附件；识别错误类别，但不要把原件放进诊断、响应或日志。
		if plain, replaced := withoutMedia(blocks); replaced {
			if rpc.Code == acp.CodeInvalidParams && t.unheard(seq) {
				s.e.log.Info("antigravity: agy 拒收附件，换成说明文字重发", "key", s.key)
				resp, err = t.conn.Prompt(t.ctx, acp.PromptRequest{SessionID: t.acpID, Prompt: plain})
			} else {
				err = conv.NewError(classify(err).Kind, "Antigravity 未能处理含附件的请求")
			}
		}
	}
	s.mu.Lock()
	if seq != t.prompt || t.ended {
		if err == nil && resp.Usage != nil {
			t.settledUse = addUsage(t.settledUse, *resp.Usage)
		}
		s.mu.Unlock()
		return
	}
	t.endLocked()
	t.stopHoldLocked()
	t.pushLocked(event{kind: evDone, stop: resp.StopReason, usage: resp.Usage, err: err})
	s.mu.Unlock()
	go s.unattended(t)
}

// unheard 报告代号 seq 的 prompt 是否仍代表回合、且 agy 还没有对它做出任何响应。
func (t *turn) unheard(seq int) bool {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	return seq == t.prompt && !t.ended && !t.heard
}

// tripLocked 是绊线：原生工具进入运行，取消本轮、本次请求报错（持有 s.mu）。
func (t *turn) tripLocked(name string) {
	t.abortLocked(conv.NewError(conv.KindUpstream, fmt.Sprintf("agy 试图运行原生工具 %q，已中止本轮并关闭会话", name)))
}

// checkStall 检查模型是不是超过 stallWait 没有任何进展：是就取消本轮（只动这个会话），返回 0，错误经事件缓冲交给读者；
// 否则返回还要等多久。有工具调用在等结果、有事件没读完或回合已结束都不算没有进展。
func (t *turn) checkStall() time.Duration {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(t.calls) > 0 || len(t.events) > 0 || t.ended {
		return s.stallWait
	}
	if left := s.stallWait - time.Since(t.activity); left > 0 {
		return left
	}
	s.e.log.Warn("antigravity: 模型长时间没有进展，取消本轮", "key", s.key, "after", s.stallWait)
	t.abortLocked(conv.NewError(conv.KindUpstream, fmt.Sprintf("模型 %s 没有任何进展，已取消本轮", s.stallWait)))
	return 0
}

// abortLocked 由网关这边中止回合（持有 s.mu）：之后 prompt 的返回不再算数。回合随后由读者或无人看管的收尾作废，
// 这个 ACP 会话不再复用，所以异步发出的 session/cancel 碰不到别的回合。
func (t *turn) abortLocked(err error) {
	if t.ended {
		return
	}
	t.prompt++
	t.endLocked()
	t.stopHoldLocked()
	t.pushLocked(event{kind: evDone, err: err})
	conn, id := t.conn, t.acpID
	go func() { _ = conn.Cancel(id) }()
	go t.s.unattended(t)
}

// armHoldLocked 在回合挂起时开始计时（持有 s.mu）：hold_limit 内没有请求来放行就取消本轮，转为脱钩（计划默认 7）。
func (t *turn) armHoldLocked(d time.Duration) {
	t.stopHoldLocked()
	seq := t.holdSeq
	t.hold = time.AfterFunc(d, func() { t.s.expire(t, seq) })
}

// expire 处理挂起超时。全程持有 serial：取消发出、等 agy 确认（旧的 prompt 落定）都在同一把锁里完成，下一次请求
// 不可能在这期间在同一个 ACP 会话上开新回合，取消也就落不到新回合上。确认期限（settleWait）内没落定就关掉 worker，下次重放。
func (s *session) expire(t *turn, seq int) {
	_ = s.lock(context.Background())
	defer s.e.kick()
	defer s.unlock()
	s.mu.Lock()
	if s.turn != t || t.ended || !t.parked || t.holdSeq != seq {
		s.mu.Unlock()
		return
	}
	t.hold = nil
	t.detaching = true
	conn, id := t.conn, t.acpID
	s.mu.Unlock()
	s.e.log.Info("antigravity: 挂起超时，取消本轮", "key", s.key)
	if h := s.e.beforeHoldCancel; h != nil {
		h(s.key)
	}
	_ = conn.Cancel(id)
	if t.waitEnd(s.e.settleWait) {
		s.conclude(t)
		return
	}
	s.e.log.Warn("antigravity: 取消后 agy 没有确认，关闭 worker", "key", s.key)
	s.drop()
}

// unattended 在回合于两次请求之间结束时收拾它（拿到 serial 后回合仍未收尾才动手）。
func (s *session) unattended(t *turn) {
	_ = s.lock(context.Background())
	s.mu.Lock()
	pending := s.turn == t && !t.final
	s.mu.Unlock()
	if pending {
		s.conclude(t)
	}
	s.unlock()
	s.e.kick()
}

// conclude 收拾一个已在 agy 那边结束、没有读者的回合（持有 serial）：缓冲里的事件照样过通知过滤器，错误照样分类并
// 产生账号副作用（与有读者时同一套判据，见 verdict 与 fail），只是不写响应。挂起超时取消后正常落定的转为脱钩
// （worker 与账本留着，等迟到的结果）；挂起期间父进程退出的同样脱钩，结果到了先恢复会话；其余作废，下次重放。
func (s *session) conclude(t *turn) {
	s.mu.Lock()
	evs, parked := t.events, t.parked
	t.events = nil
	s.mu.Unlock()
	var done *event
	for i := range evs {
		ev := evs[i]
		switch ev.kind {
		case evText:
			if t.filter.Push(ev.text) != "" {
				t.stepOut = true
			}
		case evThought, evCall:
			t.filter.Flush()
			t.stepOut = true
		case evDone:
			done = &ev
		}
	}
	s.finalize(t)
	if done == nil {
		s.drop()
		return
	}
	if t.detaching && done.err == nil {
		s.detachedUse = s.stepTokens(t, done.usage, true)
		s.detachedModel = s.applied.model
		return
	}
	if failure, trusted, _, _ := s.verdict(t, *done); failure != nil {
		s.fail(context.Background(), *failure, nil, trusted, t.gen)
	}
	if parked && !s.oneShot && connLost(t.conn, done.err) {
		s.releaseWorker()
		return
	}
	s.drop()
}

// verdict 判定结束了的回合（持有 serial）：结构化的 ACP 错误可信；正文结尾的 `⚠ …` 通知只在本步除它之外什么也没产出时
// 可信（模型正文里引用的通知不能改全局账号状态）。返回失败（nil = 正常结束）、是否可信、finish_reason 与剩下的正文。
func (s *session) verdict(t *turn, ev event) (failure *conv.Classified, trusted bool, reason, rest string) {
	reason = conv.FinishStop
	if ev.err != nil {
		c := classify(ev.err)
		return &c, true, reason, ""
	}
	rest, nerr := t.filter.End()
	if nerr != nil {
		return nerr, rest == "" && !t.stepOut, reason, ""
	}
	switch ev.stop {
	case acp.StopMaxTokens, acp.StopMaxTurnRequests:
		reason = conv.FinishLength
	case acp.StopRefusal:
		reason = conv.FinishContentFilter
	case acp.StopCancelled:
		c := conv.NewError(conv.KindUpstream, "agy 取消了本轮")
		return &c, false, reason, rest
	}
	return nil, false, reason, rest
}

// ---- agy → 网关 ----

// onUpdate 收 session/update（在连接的读循环里，不能阻塞）。
func (s *session) onUpdate(u acp.SessionUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turn
	live := t != nil && !t.ended
	if live {
		t.activity = time.Now()
	}
	switch u.Kind {
	case acp.UpdateAgentMessageChunk, acp.UpdateAgentThoughtChunk:
		if !live || u.Content == nil || u.Content.Type != "text" || u.Content.Text == "" {
			return
		}
		kind := evText
		if u.Kind == acp.UpdateAgentThoughtChunk {
			kind = evThought
		}
		t.heard = true
		t.pushLocked(event{kind: kind, text: u.Content.Text})
	case acp.UpdateConfigOption:
		s.liveOpts = u.ConfigOptions
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		if live {
			t.heard = true
		}
		s.watchToolLocked(u, t, live)
	}
}

// watchToolLocked 是绊线（持有 s.mu）：只有带可验证 MCP 来源的工具（agy 起的名字带 mcp_oryn_ 前缀，或 _meta 标了 oryn
// 服务器）算 oryn 的；裸名字不算，哪怕与调用方声明的工具同名。其余工具（包括没带身份、之前没见过的）一进入运行，
// 进行中的回合立即中止；重放分块期间（没有回合）记下来，由 seed 报错。
func (s *session) watchToolLocked(u acp.SessionUpdate, t *turn, live bool) {
	name := u.Name
	if name == "" {
		name = u.Title
	}
	srv, _ := u.Meta["mcpServerName"].(string)
	ours, known := s.toolIDs[u.ToolCallID]
	if (name != "" || srv != "") && (u.Kind == acp.UpdateToolCall || !known) {
		ours = strings.HasPrefix(name, conv.ToolPrefix) || srv == conv.MCPServerName
		known = true
		s.toolIDs[u.ToolCallID] = ours
	}
	if (known && ours) || (u.Status != "in_progress" && u.Status != "completed") {
		return
	}
	s.e.log.Warn("antigravity: 原生工具进入运行，触发绊线", "key", s.key, "tool", name)
	switch {
	case live:
		t.tripLocked(name)
	case s.seeding && s.seedTrip == "":
		s.seedTrip = cmpOrUnknown(name)
		conn, id := s.conn, s.acpID
		go func() { _ = conn.Cancel(id) }()
	}
}

func cmpOrUnknown(name string) string {
	if name == "" {
		return "(未具名)"
	}
	return name
}

// permission 只放行本会话、本轮、工具名在已公布集合里的 MCP 调用，其余 reject_once（计划默认 4）。
func (s *session) permission(req acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turn
	if t == nil || t.ended || req.SessionID != t.acpID {
		return acp.Reject(req)
	}
	t.activity = time.Now()
	name := req.ToolCall.Name
	if name == "" {
		name = req.ToolCall.Title
	}
	tool, ok := strings.CutPrefix(name, conv.ToolPrefix)
	if !ok {
		return acp.Reject(req)
	}
	if tool == conv.CallToolName || (s.ledger.Meta.Tools != nil && s.ledger.Meta.Tools.Direct(tool)) {
		return acp.AllowOnce(req)
	}
	return acp.Reject(req)
}

// tenantHandler 是一个 ACP 会话的 MCP 工具来源。
type tenantHandler struct {
	s     *session
	tools []mcpbridge.Tool
}

func (h *tenantHandler) Tools() []mcpbridge.Tool { return h.tools }

const outsideTurn = "This tool call arrived outside an active turn and was not executed."

// Call 把 agy 的工具调用挂起，翻译成给 omp 的工具调用，等下一次请求带结果来放行；回合收尾时放弃。
func (h *tenantHandler) Call(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
	s := h.s
	s.mu.Lock()
	t, tools, noTools := s.turn, s.ledger.Meta.Tools, s.noTools
	live := t != nil && !t.ended
	s.mu.Unlock()
	switch {
	case !live:
		return errorResult(outsideTurn), nil
	case noTools:
		return errorResult(conv.NoToolsResult), nil
	}
	sh, _ := s.e.shaper()
	name, args, msg := resolveCall(tools, c, sh.Slash)
	if msg != "" {
		return errorResult(msg), nil
	}
	pc := &pendingCall{id: "call_" + ulid.Make().String(), name: name, args: args, ctx: ctx, result: make(chan mcpbridge.Result, 1)}
	s.mu.Lock()
	if s.turn != t || t.ended {
		s.mu.Unlock()
		return errorResult(outsideTurn), nil
	}
	t.calls[pc.id] = pc
	t.activity, t.heard = time.Now(), true
	t.pushLocked(event{kind: evCall, call: pc})
	s.mu.Unlock()
	select {
	case r := <-pc.result:
		return r, nil
	case <-t.done:
		return errorResult("The turn ended before this tool call was answered; it was not executed."), nil
	case <-ctx.Done():
		t.takeCall(pc.id)
		return mcpbridge.Result{}, ctx.Err()
	}
}

func errorResult(text string) mcpbridge.Result {
	return mcpbridge.Result{Content: []mcpbridge.Content{{Type: "text", Text: text}}, IsError: true}
}

func mcpResult(blocks []conv.Block, isError bool) mcpbridge.Result {
	r := mcpbridge.Result{IsError: isError}
	for _, b := range blocks {
		if b.Type == conv.BlockText {
			r.Content = append(r.Content, mcpbridge.Content{Type: "text", Text: b.Text})
		}
	}
	if len(r.Content) == 0 {
		r.Content = []mcpbridge.Content{{Type: "text", Text: ""}}
	}
	return r
}

func bridgeTools(ts []conv.MCPTool) []mcpbridge.Tool {
	out := make([]mcpbridge.Tool, len(ts))
	for i, t := range ts {
		out[i] = mcpbridge.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, Meta: t.Meta}
	}
	return out
}

func toolCallsOf(calls []*pendingCall) []conv.ToolCall {
	out := make([]conv.ToolCall, len(calls))
	for i, c := range calls {
		out[i] = conv.ToolCall{ID: c.id, Type: "function", Function: conv.FunctionCall{Name: c.name, Arguments: c.args}}
	}
	return out
}
