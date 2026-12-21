package egress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
)

// MCP 守门人（M42 S4）：Resolver 实现 MCPGate 时，助手凭据（按对话签发或旧格式）发来的 /mcp/ 请求先经 readMCPRequest
// 严格解析（批量、畸形、压缩体一律拒绝）；tools/call 同步交给 MCPToolCall 审查，放行才转发，否则以 JSON-RPC 错误回给 Bot。
// 其余请求按调用方在这个服务器上的可见范围（MCPAccess：守门人的工具级 deny 与按 Bot 的访问规则）处理：受限时 tools/list
// （以及旧式 SSE 传输的 GET 事件流）的应答只留看得见的工具，过滤不了的应答不转交（失败关闭）；服务器级没给调用方时
// 工具以外的方法不转发。后台研究凭据不经这里（白名单过滤）。

// MCPGate 是 Resolver 的可选能力：MCP 守门人（M42）。
type MCPGate interface {
	// MCPToolCall 审一次助手的 tools/call，同步返回结论（可能要等审查模型）。
	MCPToolCall(ctx context.Context, c MCPToolCall) MCPVerdict
	// MCPAccess 返回调用方 caller 在服务器 server（MCPRoute.Name）上的可见范围；读不到规则时返回错误，请求不转发。
	MCPAccess(ctx context.Context, caller MCPCaller, server string) (MCPFilter, error)
}

// MCPFilter 是助手凭据在一个 MCP 服务器上的可见范围。零值 = 不受限：请求与应答原样转交。
type MCPFilter struct {
	// Keep 非 nil 时调用方在这个服务器上受限：tools/list 的应答（含旧式 SSE 事件流里的工具清单）只留 Keep 为真的工具；
	// 应答压缩、超限、不是 JSON / SSE 或解析不了时不转交（JSON 换成 502，事件流断开）。
	Keep func(tool string) bool
	// NoServer 为真时服务器级没给调用方（Keep 也非 nil）：resources/list、resources/templates/list、prompts/list 由代理
	// 直接回空列表，握手、心跳、通知、tools/list 与 tools/call 以外的方法回 JSON-RPC 错误，上游都收不到。
	NoServer bool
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

// mcpAccessErrText 是读不到可见范围时回给 Bot 的说明。
const mcpAccessErrText = "Not run: Oryn could not check which tools of this MCP server this conversation may use. Try again later."

// mcpRespMax 是守门人读入 tools/list 的 JSON 应答、或观察 tools/call 应答时的上限；SSE 按单个事件计。
const mcpRespMax = 4 << 20

// sseEndpointMax 是旧式 SSE 传输 endpoint 事件的 data（POST 地址）上限。
const sseEndpointMax = 2 << 10

// errMCPFilter 表示受限的 MCP 应答过滤不了：不是 JSON-RPC 对象或数组、工具条目没有字符串 name、超限等。
var errMCPFilter = errors.New("restricted MCP response cannot be filtered")

// mcpEmptyLists 是服务器级没给调用方时由代理直接回的空列表（方法 → result）。
var mcpEmptyLists = map[string]string{
	"resources/list":           `{"resources":[]}`,
	"resources/templates/list": `{"resourceTemplates":[]}`,
	"prompts/list":             `{"prompts":[]}`,
}

// mcpAccessFree 报告方法不需要看可见范围：握手、心跳与通知照常转发；tools/call 由守门人按工具判定。
func mcpAccessFree(method string) bool {
	switch method {
	case "initialize", "ping", "server/discover", "tools/call":
		return true
	}
	return strings.HasPrefix(method, "notifications/")
}

// mcpGated 是一次经守门人的请求在应答时要做的事。
type mcpGated struct {
	// filter.Keep 非 nil 时按可见范围严格过滤应答（tools/list 与 GET 事件流）。
	filter MCPFilter
	// id / done：tools/call 放行后，观察到 id 的成功应答时调 done（至多一次）。
	id   json.RawMessage
	done func(ctx context.Context)
	ctx  context.Context
	once sync.Once
}

// mcpGate 处理助手凭据的 /mcp/ 请求：handled 为真时已写出响应（拒绝、守门人不执行或代理代答），否则 mg 非 nil 时
// 应答要经 mcpGated.response 处理。
func (h *Handler) mcpGate(w http.ResponseWriter, r *http.Request, t target, g MCPGate) (mg *mcpGated, handled bool) {
	m, handled := readMCPRequest(w, r, mcpGateBodyMax)
	if handled {
		return nil, true
	}
	ctx := r.Context()
	var f MCPFilter
	if (m == nil && r.Method == http.MethodGet) || (m != nil && m.hasMethod && !mcpAccessFree(m.method)) {
		var err error
		if f, err = g.MCPAccess(ctx, t.mcpCaller, t.mcpRoute.Name); err != nil {
			slog.Warn("egress: 读取 MCP 可见范围失败，请求不转发", "server", t.mcpRoute.Name, "err", err)
			if m == nil {
				http.Error(w, "oryn egress: 无法核对这个对话的 MCP 可见范围", http.StatusServiceUnavailable)
			} else {
				writeJSONRPCError(w, m.msg["id"], mcpGateErrCode, mcpAccessErrText)
			}
			return nil, true
		}
	}
	switch {
	case m == nil:
		// GET 是旧式 SSE 传输的应答事件流（其中的工具清单同样过滤）；DELETE 结束会话
		if f.Keep != nil {
			return &mcpGated{filter: f}, false
		}
		return nil, false
	case !m.hasMethod:
		return nil, false
	case m.method == "tools/list":
		if f.Keep != nil {
			return &mcpGated{filter: f}, false
		}
		return nil, false
	case m.method == "tools/call":
	case f.NoServer:
		id := m.msg["id"]
		if res, ok := mcpEmptyLists[m.method]; ok {
			writeJSONRPCResult(w, id, json.RawMessage(res))
		} else {
			writeJSONRPCError(w, id, -32601, fmt.Sprintf("method %q of this MCP server is not available to this Bot", m.method))
		}
		return nil, true
	default:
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

// writeJSONRPCResult 以 HTTP 200 回一个 JSON-RPC 成功应答（代理代答）；id 为空时回 null。
func writeJSONRPCResult(w http.ResponseWriter, id json.RawMessage, result json.RawMessage) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// response 在应答交回 orb 之前处理：受限时严格过滤（strictResponse），否则对放行的 tools/call 挂上成功观察（只处理
// 2xx、没有压缩编码的 JSON 与 SSE 应答）。
func (g *mcpGated) response(resp *http.Response) {
	if g.filter.Keep != nil {
		g.strictResponse(resp)
		return
	}
	if g.done == nil || resp.StatusCode/100 != 2 || !identityEncoding(resp.Header) {
		return
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mt {
	case "application/json":
		resp.Body = &mcpObserve{src: resp.Body, end: func(b []byte) {
			if rpcSucceeded(b, g.id) {
				g.succeed()
			}
		}}
	case "text/event-stream":
		resp.Body = newSSEEvents(resp.Body, false, func(_ string, data []byte) ([]byte, error) {
			if rpcSucceeded(data, g.id) {
				g.succeed()
			}
			return nil, nil
		})
	}
}

func (g *mcpGated) succeed() { g.once.Do(func() { g.done(g.ctx) }) }

// strictResponse 按可见范围过滤受限请求的应答，过滤不了就不转交：非 2xx 原样（客户端不会当成清单）；202 / 204 没有
// 正文时原样（旧式 SSE 传输的 POST 应答）；其余必须是未压缩的 JSON（整体至多 mcpRespMax）或 SSE（逐事件，严格模式），
// 否则换成 502。
func (g *mcpGated) strictResponse(resp *http.Response) {
	if resp.StatusCode/100 != 2 {
		return
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		var one [1]byte
		n, err := io.ReadFull(resp.Body, one[:])
		if n == 0 && errors.Is(err, io.EOF) {
			return
		}
		resp.Body = readCloser{io.MultiReader(bytes.NewReader(one[:n]), errReader{err}, resp.Body), resp.Body}
	}
	if !identityEncoding(resp.Header) {
		mcpFilterFailed(resp, "compressed")
		return
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mt {
	case "application/json":
		g.filterJSON(resp)
	case "text/event-stream":
		resp.Body = newSSEEvents(resp.Body, true, func(_ string, data []byte) ([]byte, error) {
			out, changed, err := filterMessage(data, g.filter)
			if err != nil || !changed {
				return nil, err
			}
			return out, nil
		})
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	default:
		mcpFilterFailed(resp, "content type "+mt)
	}
}

// filterJSON 读入 JSON 应答（至多 mcpRespMax）并按可见范围过滤；读失败、超限或解析不了时换成 502。
func (g *mcpGated) filterJSON(resp *http.Response) {
	buf, err := io.ReadAll(io.LimitReader(resp.Body, mcpRespMax+1))
	if err != nil || len(buf) > mcpRespMax {
		mcpFilterFailed(resp, "unreadable or too large")
		return
	}
	resp.Body.Close()
	out, changed, err := filterMessage(buf, g.filter)
	if err != nil {
		mcpFilterFailed(resp, err.Error())
		return
	}
	if changed {
		buf = out
	}
	resp.Body = io.NopCloser(bytes.NewReader(buf))
	resp.ContentLength = int64(len(buf))
	resp.Header.Del("Content-Length")
}

// mcpFilterFailed 把过滤不了的受限应答换成 502（原正文丢弃，客户端收不到其中的工具清单）。
func mcpFilterFailed(resp *http.Response, reason string) {
	slog.Warn("egress: 受限的 MCP 应答无法过滤，未转交", "reason", reason)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	body := "oryn egress: 受限的 MCP 应答无法过滤，未转交"
	resp.StatusCode, resp.Status = http.StatusBadGateway, "502 Bad Gateway"
	resp.Header = http.Header{"Content-Type": {"text/plain; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}}
	resp.Body = io.NopCloser(strings.NewReader(body))
	resp.ContentLength = int64(len(body))
}

// errReader 返回固定的读错误（nil 时直接 EOF，MultiReader 接着读下一段）。
type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	return 0, io.EOF
}

// filterMessage 按可见范围 f 处理一条 JSON-RPC 消息（单个对象或批量数组，逐个元素处理）：result 里的 tools 只留
// f.Keep 为真的工具；f.NoServer 时 result 里的 resources / resourceTemplates / prompts 换成空数组。没有要改的时
// changed 为假（原样转交）。不是对象或数组、工具条目不是带字符串 name 的对象时返回 errMCPFilter。
func filterMessage(b []byte, f MCPFilter) (out []byte, changed bool, err error) {
	t := bytes.TrimSpace(b)
	if len(t) == 0 || t[0] != '[' {
		return filterObject(t, f)
	}
	var arr []json.RawMessage
	if json.Unmarshal(t, &arr) != nil {
		return nil, false, errMCPFilter
	}
	for i, el := range arr {
		o, ch, err := filterObject(el, f)
		if err != nil {
			return nil, false, err
		}
		if ch {
			arr[i], changed = o, true
		}
	}
	if !changed {
		return nil, false, nil
	}
	if out, err = json.Marshal(arr); err != nil {
		return nil, false, errMCPFilter
	}
	return out, true, nil
}

// filterObject 是 filterMessage 对单个 JSON-RPC 对象的处理。键按精确写法取（与客户端的 JSON.parse 一致）。
func filterObject(b []byte, f MCPFilter) (out []byte, changed bool, err error) {
	var msg map[string]json.RawMessage
	if json.Unmarshal(b, &msg) != nil || msg == nil {
		return nil, false, errMCPFilter
	}
	res := bytes.TrimSpace(msg["result"])
	if len(res) == 0 || res[0] != '{' {
		return nil, false, nil
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(res, &result) != nil {
		return nil, false, errMCPFilter
	}
	if raw, ok := result["tools"]; ok {
		var tools []json.RawMessage
		if json.Unmarshal(raw, &tools) != nil {
			return nil, false, errMCPFilter
		}
		kept := make([]json.RawMessage, 0, len(tools))
		for _, rt := range tools {
			var tool map[string]json.RawMessage
			var name string
			if json.Unmarshal(rt, &tool) != nil || json.Unmarshal(tool["name"], &name) != nil {
				return nil, false, errMCPFilter
			}
			if f.Keep(name) {
				kept = append(kept, rt)
			}
		}
		if len(kept) != len(tools) {
			if result["tools"], err = json.Marshal(kept); err != nil {
				return nil, false, errMCPFilter
			}
			changed = true
		}
	}
	if f.NoServer {
		for _, k := range []string{"resources", "resourceTemplates", "prompts"} {
			if v, ok := result[k]; ok && string(bytes.TrimSpace(v)) != "[]" {
				result[k], changed = json.RawMessage("[]"), true
			}
		}
	}
	if !changed {
		return nil, false, nil
	}
	if msg["result"], err = json.Marshal(result); err != nil {
		return nil, false, errMCPFilter
	}
	if out, err = json.Marshal(msg); err != nil {
		return nil, false, errMCPFilter
	}
	return out, true, nil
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

// sseEvents 按事件处理 SSE 应答：每个事件结束（空行或流结束）时把它的类型（event 字段，缺省 message）与 data（多行以
// \n 连接）交给 fn；fn 返回非 nil 时这个事件的 data 行换成一行 `data: <返回值>`，其余字段行原样保留；返回 nil 时事件
// 原样转交。没有 data 的事件（注释、心跳）原样转交。事件按到达逐个转交，不攒整条流；超过读缓冲的长行拼完整再处理。
//
// 非严格模式：单个事件超过 mcpRespMax 时这个事件不再交给 fn、原样转交；fn 出错时原样转交。
// 严格模式（受限请求的过滤）：endpoint 事件（旧式 SSE 传输的 POST 地址）须是单行、不超过 sseEndpointMax 的 data，
// 原样转交、不当 JSON 解析；message 事件交给 fn；其它类型的事件丢弃（MCP 只定义这两种）。超限、fn 出错、返回值带换行
// 或 endpoint 不合格时丢掉当前事件并以 errMCPFilter 结束流（反向代理随之断开连接），已转交的事件不受影响。
type sseEvents struct {
	src    io.ReadCloser
	br     *bufio.Reader
	fn     func(event string, data []byte) ([]byte, error)
	strict bool
	// ev 是当前事件已读完整的原始行；line 是读到一半的行；mid 为真时下一段接在半行之后；raw 为真时当前事件改为原样
	// 转交（非严格模式下已超限）。
	ev   [][]byte
	size int
	line []byte
	mid  bool
	raw  bool
	out  bytes.Buffer
	err  error
}

func newSSEEvents(src io.ReadCloser, strict bool, fn func(event string, data []byte) ([]byte, error)) *sseEvents {
	return &sseEvents{src: src, br: bufio.NewReaderSize(src, 64<<10), fn: fn, strict: strict}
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

// step 读一段（至多一行）并按需分派事件。
func (s *sseEvents) step() {
	chunk, err := s.br.ReadSlice('\n')
	full := errors.Is(err, bufio.ErrBufferFull)
	if len(chunk) > 0 {
		lineStart := !s.mid
		s.mid = full
		switch {
		case s.raw:
			s.out.Write(chunk)
			if lineStart && !full && isBlankLine(chunk) {
				s.raw = false
			}
		case s.size+len(s.line)+len(chunk) > mcpRespMax:
			if s.strict {
				s.fail("event too large")
				return
			}
			// 超限：已攒的行、半行与这一段原样转交，本事件余下的行也原样转交
			s.flushRaw()
			s.out.Write(s.line)
			s.out.Write(chunk)
			s.line, s.raw = nil, true
		default:
			s.line = append(s.line, chunk...)
			if !full {
				l := s.line
				s.line = nil
				s.ev = append(s.ev, l)
				s.size += len(l)
				if isBlankLine(l) {
					s.dispatch()
				}
			}
		}
	}
	if err != nil && !full {
		if !s.raw && s.err == nil {
			if len(s.line) > 0 {
				s.ev = append(s.ev, s.line)
				s.line = nil
			}
			s.dispatch()
		}
		if s.err == nil {
			s.err = err
		}
	}
}

// fail 丢掉当前事件并以 errMCPFilter 结束流（严格模式）。
func (s *sseEvents) fail(reason string) {
	slog.Warn("egress: 受限的 MCP 事件流无法过滤，已断开", "reason", reason)
	s.ev, s.size, s.line = nil, 0, nil
	s.err = errMCPFilter
}

func isBlankLine(l []byte) bool { return len(bytes.TrimRight(l, "\r\n")) == 0 }

func (s *sseEvents) flushRaw() {
	for _, l := range s.ev {
		s.out.Write(l)
	}
	s.ev, s.size = s.ev[:0], 0
}

// sseField 返回 SSE 字段行 `name:value` 的值（冒号后至多去掉一个空格）。
func sseField(line []byte, name string) ([]byte, bool) {
	v, ok := bytes.CutPrefix(line, []byte(name+":"))
	if !ok {
		return nil, false
	}
	return bytes.TrimPrefix(v, []byte(" ")), true
}

// dispatch 把攒下的事件交给 fn 并写出。
func (s *sseEvents) dispatch() {
	if len(s.ev) == 0 {
		return
	}
	event := "message"
	var data [][]byte
	for _, l := range s.ev {
		t := bytes.TrimRight(l, "\r\n")
		if v, ok := sseField(t, "data"); ok {
			data = append(data, v)
		} else if v, ok := sseField(t, "event"); ok {
			event = string(v)
		}
	}
	if len(data) == 0 {
		s.flushRaw()
		return
	}
	joined := bytes.Join(data, []byte("\n"))
	if s.strict {
		switch event {
		case "message":
		case "endpoint":
			if len(data) != 1 || len(joined) == 0 || len(joined) > sseEndpointMax {
				s.fail("invalid endpoint event")
				return
			}
			s.flushRaw()
			return
		default:
			s.ev, s.size = s.ev[:0], 0
			return
		}
	}
	rep, err := s.fn(event, joined)
	switch {
	case err == nil && rep == nil:
		s.flushRaw()
		return
	case err != nil || bytes.ContainsAny(rep, "\r\n"):
		if s.strict {
			s.fail("unfilterable message event")
			return
		}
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
