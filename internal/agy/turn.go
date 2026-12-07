package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

// turn 是 agy 里进行中的一个回合。它的事件先进缓冲，由处理请求的 goroutine 取走；挂起期间到达的事件留到下一次请求。
type turn struct {
	s       *session
	conn    *acp.Conn
	acpID   string
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	endCh   chan struct{}
	settled chan struct{} // 当前这条 session/prompt 落定时关闭

	// 以下由 s.mu 保护。
	events    []event
	gen       int // 当前代表回合的 session/prompt 的代号；steer 之后旧的那条返回时不算回合结束
	ended     bool
	parked    bool
	detaching bool // 挂起超时，已发 session/cancel
	holdOff   bool
	hold      *time.Timer
	calls     map[string]*pendingCall // 已挂起、等结果的 MCP 调用（按网关的 call id）
	toolIDs   map[string]bool         // agy 的 tool_call id → 是不是 oryn 的工具

	// 以下只由处理请求的 goroutine 读写。
	filter   conv.NoticeFilter
	used     int64 // 最近一次 usage_update.used
	reported int   // 本回合已经报过的输入
}

type eventKind int

const (
	evText eventKind = iota
	evThought
	evUsage
	evCall
	evDone
)

type event struct {
	kind  eventKind
	text  string
	used  int64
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

// endLocked 把回合标成结束（持有 s.mu）。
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

// stopHold 停掉挂起计时（持有 s.mu）。
func (t *turn) stopHold() {
	if t.hold != nil {
		t.hold.Stop()
		t.hold = nil
	}
}

// stop 结束回合在网关这边的一切：标成结束、停计时、取消进行中的 prompt 调用。
func (t *turn) stop() {
	t.s.mu.Lock()
	t.endLocked()
	t.stopHold()
	t.s.mu.Unlock()
	t.cancel()
}

// takeCall 取出一个挂起中的调用。
func (t *turn) takeCall(id string) *pendingCall {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	pc := t.calls[id]
	delete(t.calls, id)
	return pc
}

// runPrompt 发一条 session/prompt 并等它返回；它若仍代表回合，返回即回合结束。
func (t *turn) runPrompt(gen int, blocks []acp.ContentBlock, settled chan struct{}) {
	resp, err := t.conn.Prompt(t.ctx, acp.PromptRequest{SessionID: t.acpID, Prompt: blocks})
	close(settled)
	s := t.s
	s.mu.Lock()
	if gen != t.gen || t.ended {
		s.mu.Unlock()
		return
	}
	t.endLocked()
	t.stopHold()
	t.pushLocked(event{kind: evDone, stop: resp.StopReason, usage: resp.Usage, err: err})
	unattended := !s.serving && s.turn == t
	s.mu.Unlock()
	if unattended {
		go s.unattendedEnd(t)
	}
}

// trip 是绊线：原生工具进入运行，取消本轮、本次请求报错（持有 s.mu）。
func (t *turn) tripLocked(name string) {
	if t.ended {
		return
	}
	t.gen++ // 之后 prompt 的返回不再算数
	t.endLocked()
	t.stopHold()
	t.pushLocked(event{kind: evDone, err: conv.NewError(conv.KindUpstream, fmt.Sprintf("agy 试图运行原生工具 %q，已中止本轮并关闭会话", name))})
	conn, id := t.conn, t.acpID
	go func() { _ = conn.Cancel(id) }()
	if !t.s.serving {
		go t.s.unattendedEnd(t)
	}
}

// armHold 在回合挂起时开始计时（持有 s.mu）：hold_limit 内没有请求来放行就取消本轮，转为脱钩（计划默认 7）。
func (t *turn) armHoldLocked(d time.Duration) {
	t.stopHold()
	t.holdOff = false
	t.hold = time.AfterFunc(d, func() { t.s.holdExpired(t) })
}

func (s *session) holdExpired(t *turn) {
	s.mu.Lock()
	if s.turn != t || t.ended || t.holdOff || !t.parked || t.detaching {
		s.mu.Unlock()
		return
	}
	t.detaching = true
	conn, id := t.conn, t.acpID
	s.mu.Unlock()
	s.e.log.Info("antigravity: 挂起超时，取消本轮", "key", s.key)
	_ = conn.Cancel(id)
}

// ---- agy → 网关 ----

// onUpdate 收 session/update（在连接的读循环里，不能阻塞）。
func (s *session) onUpdate(u acp.SessionUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turn
	if t == nil || t.ended {
		return
	}
	switch u.Kind {
	case acp.UpdateAgentMessageChunk, acp.UpdateAgentThoughtChunk:
		if u.Content == nil || u.Content.Type != "text" || u.Content.Text == "" {
			return
		}
		kind := evText
		if u.Kind == acp.UpdateAgentThoughtChunk {
			kind = evThought
		}
		t.pushLocked(event{kind: kind, text: u.Content.Text})
	case acp.UpdateUsage:
		t.pushLocked(event{kind: evUsage, used: u.Used})
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		name := u.Name
		if name == "" {
			name = u.Title
		}
		ours, known := t.toolIDs[u.ToolCallID]
		if name != "" && (u.Kind == acp.UpdateToolCall || !known) {
			// 认作 oryn 的工具：带 mcp_oryn_ 前缀、_meta 标了 oryn 服务器，或是本会话已知的工具名（agy 的标题写法未经真机确认）
			srv, _ := u.Meta["mcpServerName"].(string)
			ts := s.ledger.Meta.Tools
			ours = strings.HasPrefix(name, conv.ToolPrefix) || srv == conv.MCPServerName || name == conv.CallToolName || (ts != nil && ts.Allows(name))
			known = true
			t.toolIDs[u.ToolCallID] = ours
		}
		if known && !ours && (u.Status == "in_progress" || u.Status == "completed") {
			s.e.log.Warn("antigravity: 原生工具进入运行，触发绊线", "key", s.key, "tool", name)
			t.tripLocked(name)
		}
	}
}

// permission 只放行本会话、本轮、工具名在已公布集合里的 MCP 调用，其余 reject_once（计划默认 4）。
func (s *session) permission(req acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turn
	if t == nil || t.ended || req.SessionID != t.acpID {
		return acp.Reject(req)
	}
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

// Call 把 agy 的工具调用挂起，翻译成给 omp 的工具调用，等下一次请求带结果来放行。
func (h *tenantHandler) Call(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
	s := h.s
	s.mu.Lock()
	t, tools, noTools := s.turn, s.ledger.Meta.Tools, s.noTools
	s.mu.Unlock()
	switch {
	case t == nil || t.isEnded():
		return errorResult("This tool call arrived outside an active turn and was not executed."), nil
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
		return errorResult("This tool call arrived outside an active turn and was not executed."), nil
	}
	t.calls[pc.id] = pc
	t.pushLocked(event{kind: evCall, call: pc})
	s.mu.Unlock()
	select {
	case r := <-pc.result:
		return r, nil
	case <-ctx.Done():
		t.takeCall(pc.id)
		return mcpbridge.Result{}, ctx.Err()
	}
}

// resolveCall 解析 agy 的 MCP 调用：call_tool 分发到目标工具，核对工具集，还原参数里被消解的斜杠命令。msg 非空时拒绝。
func resolveCall(tools *conv.ToolSet, c mcpbridge.Call, slash *conv.Slash) (name, args, msg string) {
	name, raw := c.Name, string(c.Arguments)
	if name == conv.CallToolName {
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(c.Arguments, &p) != nil || p.Name == "" {
			return "", "", "`" + conv.ToolPrefix + conv.CallToolName + "` needs {\"name\": \"<tool name>\", \"arguments\": {...}}."
		}
		name, raw = strings.TrimPrefix(p.Name, conv.ToolPrefix), string(p.Arguments)
		if tools == nil || !tools.Allows(name) {
			return "", "", fmt.Sprintf("Tool %q is not available.", name)
		}
	} else if tools == nil || !tools.Direct(name) {
		return "", "", fmt.Sprintf("Tool %q is not available.", name)
	}
	if t := strings.TrimSpace(raw); t == "" || t == "null" {
		raw = "{}"
	}
	return name, slash.RestoreJSON(raw), ""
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

func acpBlocks(bs []conv.Block) []acp.ContentBlock {
	out := make([]acp.ContentBlock, 0, len(bs))
	for _, b := range bs {
		if b.Type == conv.BlockImage {
			out = append(out, acp.ImageBlock(b.MimeType, b.Data))
		} else {
			out = append(out, acp.TextBlock(b.Text))
		}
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
