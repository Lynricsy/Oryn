package egress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"sync"
)

// MCP 守门人（M42 S4）：Resolver 实现 MCPGate 时，助手凭据（按对话签发或旧格式）发来的 /mcp/ 请求先经 readMCPRequest
// 严格解析（批量、畸形、压缩体一律拒绝）；tools/call 同步交给 MCPToolCall 审查，放行才转发，否则以 JSON-RPC 错误回给 Bot；
// tools/list（以及旧式 SSE 传输的 GET 事件流）的应答里剔除主人设为工具级 deny 的工具。后台研究凭据不经这里（白名单过滤）。

// MCPGate 是 Resolver 的可选能力：MCP 守门人（M42）。
type MCPGate interface {
	// MCPToolCall 审一次助手的 tools/call，同步返回结论（可能要等审查模型）。
	MCPToolCall(ctx context.Context, c MCPToolCall) MCPVerdict
	// MCPHiddenTools 返回服务器 server（MCPRoute.Name）上要从 tools/list 剔除的工具名（工具级 deny）；没有或读不到时为空。
	MCPHiddenTools(ctx context.Context, server string) map[string]bool
}

// MCPToolCall 是一次待审的 tools/call。
type MCPToolCall struct {
	// Caller 是通过凭据核对的调用方（已归属：Attributed 为真，ThreadID 非空）。
	Caller MCPCaller
	// Key 是路由键（m<i>）；Route 是解析请求时的路由（Name 是服务器名）。
	Key   string
	Route MCPRoute
	// Tool 是 params.name；Args 是 params.arguments（缺省为 {}）。
	Tool string
	Args json.RawMessage
	// Body 是请求体原文（单个 JSON-RPC 对象），供批准后重放。
	Body []byte
}

// MCPVerdict 是 MCPToolCall 的结论。
type MCPVerdict struct {
	// Run 为真时转发；否则把 Text 作为 JSON-RPC 错误回给 Bot，上游收不到请求。
	Run  bool
	Text string
	// Done 非 nil 时在确认上游成功执行后调用一次（HTTP 2xx 且 JSON-RPC 应答带 result、没有 error）；看不出成功
	// （失败、压缩、超限、旧式 SSE 传输的 202）时不调。
	Done func(ctx context.Context)
}

// mcpGateErrCode 是守门人不执行时 JSON-RPC 错误的 code（实现自定义的服务器错误段）。
const mcpGateErrCode = -32001

// mcpLegacyTokenText 是旧格式凭据（未归属到对话）调用工具时回给 Bot 的说明：守门人要按对话取回合来源与出卡，
// 没有对话 id 就审不了，所以一律不执行。
const mcpLegacyTokenText = "Not run: this conversation was started before the action gate and its MCP credential is not " +
	"tied to a conversation, so tool calls cannot be checked. Ask the owner to restart the assistant conversation."

// mcpRespMax 是守门人读入 tools/list 的 JSON 应答、或观察 tools/call 应答时的上限；SSE 按单个事件计。
const mcpRespMax = 4 << 20

// mcpGated 是一次经守门人的请求在应答时要做的事。
type mcpGated struct {
	// hidden 非空时从应答里剔除这些工具（tools/list 与 GET 事件流）。
	hidden map[string]bool
	// id / done：tools/call 放行后，观察到 id 的成功应答时调 done（至多一次）。
	id   json.RawMessage
	done func(ctx context.Context)
	ctx  context.Context
	once sync.Once
}

// mcpGate 处理助手凭据的 /mcp/ 请求：handled 为真时已写出响应（拒绝或守门人不执行），否则 g 非 nil 时应答要经
// mcpGated.response 处理。
func (h *Handler) mcpGate(w http.ResponseWriter, r *http.Request, t target, g MCPGate) (mg *mcpGated, handled bool) {
	m, handled := readMCPRequest(w, r, mcpGateBodyMax)
	if handled {
		return nil, true
	}
	ctx := r.Context()
	hide := func() *mcpGated {
		if hidden := g.MCPHiddenTools(ctx, t.mcpRoute.Name); len(hidden) > 0 {
			return &mcpGated{hidden: hidden}
		}
		return nil
	}
	switch {
	case m == nil:
		if r.Method == http.MethodGet {
			// 旧式 SSE 传输的应答走 GET 事件流：其中的工具清单同样剔除
			return hide(), false
		}
		return nil, false
	case m.method == "tools/list":
		return hide(), false
	case m.method != "tools/call":
		return nil, false
	}
	id := m.msg["id"]
	if !t.mcpCaller.Attributed {
		writeJSONRPCError(w, id, mcpGateErrCode, mcpLegacyTokenText)
		return nil, true
	}
	args := m.args
	switch {
	case !m.hasTool:
		writeJSONRPCError(w, id, -32602, "tools/call needs params.name as a string")
		return nil, true
	case len(args) == 0 || string(args) == "null":
		args = json.RawMessage("{}")
	case args[0] != '{':
		writeJSONRPCError(w, id, -32602, "tools/call params.arguments must be an object")
		return nil, true
	}
	v := g.MCPToolCall(ctx, MCPToolCall{
		Caller: t.mcpCaller, Key: t.mcpKey, Route: t.mcpRoute, Tool: m.tool, Args: args, Body: m.body,
	})
	if !v.Run {
		writeJSONRPCError(w, id, mcpGateErrCode, v.Text)
		return nil, true
	}
	if v.Done == nil {
		return nil, false
	}
	return &mcpGated{id: id, done: v.Done, ctx: context.WithoutCancel(ctx)}, false
}

// response 在应答交回 orb 之前处理：剔除工具或挂上成功观察。只处理 2xx、没有压缩编码的 JSON 与 SSE 应答。
func (g *mcpGated) response(resp *http.Response) {
	if resp.StatusCode/100 != 2 || !identityEncoding(resp.Header) {
		return
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch {
	case len(g.hidden) > 0 && mt == "application/json":
		g.filterJSON(resp)
	case len(g.hidden) > 0 && mt == "text/event-stream":
		resp.Body = newSSEEvents(resp.Body, func(data []byte) []byte {
			b, _ := filterTools(data, g.hidden)
			return b
		})
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	case g.done != nil && mt == "application/json":
		resp.Body = &mcpObserve{src: resp.Body, end: func(b []byte) {
			if rpcSucceeded(b, g.id) {
				g.succeed()
			}
		}}
	case g.done != nil && mt == "text/event-stream":
		resp.Body = newSSEEvents(resp.Body, func(data []byte) []byte {
			if rpcSucceeded(data, g.id) {
				g.succeed()
			}
			return nil
		})
	}
}

func (g *mcpGated) succeed() { g.once.Do(func() { g.done(g.ctx) }) }

// filterJSON 读入 JSON 应答（至多 mcpRespMax）并剔除工具；超限或不是工具清单时原样转交。
func (g *mcpGated) filterJSON(resp *http.Response) {
	buf, err := io.ReadAll(io.LimitReader(resp.Body, mcpRespMax+1))
	if err != nil || len(buf) > mcpRespMax {
		slog.Warn("egress: MCP 工具清单读取失败或过大，未剔除禁用的工具", "err", err)
		resp.Body = readCloser{io.MultiReader(bytes.NewReader(buf), errReader{err}, resp.Body), resp.Body}
		return
	}
	resp.Body.Close()
	if out, ok := filterTools(buf, g.hidden); ok {
		buf = out
	}
	resp.Body = io.NopCloser(bytes.NewReader(buf))
	resp.ContentLength = int64(len(buf))
	resp.Header.Del("Content-Length")
}

// errReader 返回固定的读错误（nil 时直接 EOF，MultiReader 接着读下一段）。
type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	return 0, io.EOF
}

// filterTools 从 JSON-RPC 应答 b 的 result.tools 里剔除 hidden 中的工具；不是工具清单或没有要剔除的时 ok 为假。
func filterTools(b []byte, hidden map[string]bool) (out []byte, ok bool) {
	var msg map[string]json.RawMessage
	if json.Unmarshal(b, &msg) != nil {
		return nil, false
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(msg["result"], &result) != nil || result == nil {
		return nil, false
	}
	var tools []json.RawMessage
	if json.Unmarshal(result["tools"], &tools) != nil || tools == nil {
		return nil, false
	}
	kept := make([]json.RawMessage, 0, len(tools))
	for _, raw := range tools {
		var tool struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &tool) == nil && hidden[tool.Name] {
			continue
		}
		kept = append(kept, raw)
	}
	if len(kept) == len(tools) {
		return nil, false
	}
	var err error
	if result["tools"], err = json.Marshal(kept); err != nil {
		return nil, false
	}
	if msg["result"], err = json.Marshal(result); err != nil {
		return nil, false
	}
	if out, err = json.Marshal(msg); err != nil {
		return nil, false
	}
	return out, true
}

// rpcSucceeded 报告 b 是 id 等于 id 的 JSON-RPC 应答，且带 result、没有 error。
func rpcSucceeded(b []byte, id json.RawMessage) bool {
	var rr struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(b, &rr) != nil || len(rr.Result) == 0 || string(rr.Result) == "null" {
		return false
	}
	if len(rr.Error) > 0 && string(rr.Error) != "null" {
		return false
	}
	return sameJSON(rr.ID, id)
}

// sameJSON 报告两段 JSON 值去掉空白后相同（JSON-RPC 的 id 是字符串或数字）。
func sameJSON(a, b json.RawMessage) bool {
	var ca, cb bytes.Buffer
	if json.Compact(&ca, a) != nil || json.Compact(&cb, b) != nil {
		return false
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}

// mcpObserve 原样转交 JSON 应答，同时留下前 mcpRespMax 字节；读到结尾时把留下的内容交给 end（超限时不调）。
type mcpObserve struct {
	src  io.ReadCloser
	buf  bytes.Buffer
	over bool
	end  func([]byte)
	once sync.Once
}

func (o *mcpObserve) Read(p []byte) (int, error) {
	n, err := o.src.Read(p)
	if !o.over {
		if o.buf.Len()+n > mcpRespMax {
			o.over, o.buf = true, bytes.Buffer{}
		} else {
			o.buf.Write(p[:n])
		}
	}
	if errors.Is(err, io.EOF) && !o.over {
		o.once.Do(func() { o.end(o.buf.Bytes()) })
	}
	return n, err
}

func (o *mcpObserve) Close() error { return o.src.Close() }

// sseEvents 按事件处理 SSE 应答：每个事件结束（空行或流结束）时把它的 data（多行以 \n 连接）交给 fn；fn 返回非 nil 时
// 这个事件的 data 行换成一行 `data: <返回值>`，其余字段行原样保留；返回 nil 时事件原样转交。单个事件超过 mcpRespMax
// 或单行超过读缓冲时，这个事件不再交给 fn、原样转交。事件按到达逐个转交，不攒整条流。
type sseEvents struct {
	src io.ReadCloser
	br  *bufio.Reader
	fn  func(data []byte) []byte
	// ev 是当前事件已读的原始行；raw 为真时当前事件改为原样转交（已超限）。
	ev   [][]byte
	size int
	raw  bool
	out  bytes.Buffer
	err  error
}

func newSSEEvents(src io.ReadCloser, fn func([]byte) []byte) *sseEvents {
	return &sseEvents{src: src, br: bufio.NewReaderSize(src, 64<<10), fn: fn}
}

func (s *sseEvents) Read(p []byte) (int, error) {
	for s.out.Len() == 0 && s.err == nil {
		s.step()
	}
	if s.out.Len() > 0 {
		return s.out.Read(p)
	}
	return 0, s.err
}

func (s *sseEvents) Close() error { return s.src.Close() }

// step 读一行并按需分派事件。
func (s *sseEvents) step() {
	line, err := s.br.ReadSlice('\n')
	full := errors.Is(err, bufio.ErrBufferFull)
	if len(line) > 0 {
		cp := append([]byte(nil), line...)
		switch {
		case s.raw:
			s.out.Write(cp)
		case full || s.size+len(cp) > mcpRespMax:
			// 超限：已攒的行与这一行原样转交，本事件余下的行也原样转交
			s.flushRaw()
			s.out.Write(cp)
			s.raw = true
		default:
			s.ev = append(s.ev, cp)
			s.size += len(cp)
		}
		if !full && isBlankLine(cp) {
			if !s.raw {
				s.dispatch()
			}
			s.raw = false
		}
	}
	if err != nil && !full {
		if !s.raw {
			s.dispatch()
		}
		s.err = err
	}
}

func isBlankLine(l []byte) bool { return len(bytes.TrimRight(l, "\r\n")) == 0 }

func (s *sseEvents) flushRaw() {
	for _, l := range s.ev {
		s.out.Write(l)
	}
	s.ev, s.size = s.ev[:0], 0
}

// dispatch 把攒下的事件交给 fn 并写出。
func (s *sseEvents) dispatch() {
	if len(s.ev) == 0 {
		return
	}
	var data [][]byte
	for _, l := range s.ev {
		t := bytes.TrimRight(l, "\r\n")
		if v, ok := bytes.CutPrefix(t, []byte("data:")); ok {
			data = append(data, bytes.TrimPrefix(v, []byte(" ")))
		}
	}
	var rep []byte
	if len(data) > 0 {
		rep = s.fn(bytes.Join(data, []byte("\n")))
	}
	if rep == nil || bytes.ContainsAny(rep, "\r\n") {
		s.flushRaw()
		return
	}
	wrote := false
	for _, l := range s.ev {
		if bytes.HasPrefix(l, []byte("data:")) {
			if !wrote {
				s.out.WriteString("data: ")
				s.out.Write(rep)
				s.out.WriteByte('\n')
				wrote = true
			}
			continue
		}
		s.out.Write(l)
	}
	s.ev, s.size = s.ev[:0], 0
}
