// Package mcpbridge 是给 agy 的 HTTP MCP 服务器（Streamable HTTP 的子集）：每个 ACP 会话一个租户，路径
// `/mcp/<tenantKey>`，`Authorization: Bearer <secret>`；tools/call 的 `_meta["antigravity.google/conversation_id"]`
// 必须等于租户绑定的 ACP 会话 id。tools/call 立刻回 SSE 响应头，挂到 CallHandler 给出结果，期间定时发保活注释。
// 只依赖标准库。
package mcpbridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ConversationMetaKey 是 agy 在 tools/call 的 _meta 里报告 ACP 会话 id 的键。
const ConversationMetaKey = "antigravity.google/conversation_id"

// MaxBody 是请求体上限。
const MaxBody = 16 << 20

// KeepAlive 是 tools/call 挂起期间发保活的间隔。
const KeepAlive = 10 * time.Second

// supportedVersions 是支持的 MCP 协议版本，最新的在前。客户端请求其中之一就照回，否则回最新的。
var supportedVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC 错误码。
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// Tool 是 tools/list 里的一个工具。
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]any  `json:"_meta,omitempty"`
}

// Call 是一次 tools/call。
type Call struct {
	ID        string // JSON-RPC id 的字符串形（字符串 id 去引号，数字原样）
	Name      string
	Arguments json.RawMessage // 缺省为 {}
	Meta      map[string]any
}

// Content 是工具结果里的一项。
type Content struct {
	Type     string `json:"type"` // text | image
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// MarshalJSON 按类型输出必填字段（空文本也要有 "text": ""）。
func (c Content) MarshalJSON() ([]byte, error) {
	switch c.Type {
	case "image", "audio":
		return json.Marshal(map[string]string{"type": c.Type, "data": c.Data, "mimeType": c.MimeType})
	default:
		return json.Marshal(map[string]string{"type": c.Type, "text": c.Text})
	}
}

// Result 是工具结果。
type Result struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// CallHandler 是一个租户的工具来源。
type CallHandler interface {
	// Tools 返回 tools/list 的结果（每次现取）。
	Tools() []Tool
	// Call 阻塞到有结果；ctx 在租户关闭、客户端断开时取消；返回 error 时回 JSON-RPC 错误。
	Call(ctx context.Context, c Call) (Result, error)
}

// Bridge 是 http.Handler，服务 /mcp/<tenantKey>。
type Bridge struct {
	keepAlive time.Duration

	mu      sync.Mutex
	tenants map[string]*Tenant
}

// New 构造一个空的桥。
func New() *Bridge {
	return &Bridge{keepAlive: KeepAlive, tenants: map[string]*Tenant{}}
}

// Tenant 是一个租户：一组 key 与 secret，绑定一个 ACP 会话。
type Tenant struct {
	Key, Secret string

	b      *Bridge
	h      CallHandler
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	session string
}

// Open 开一个租户：每次 session/new / session/resume 前调用，换一组 key 与 secret。
func (b *Bridge) Open(h CallHandler) *Tenant {
	ctx, cancel := context.WithCancel(context.Background())
	t := &Tenant{Key: randomHex(16), Secret: randomHex(24), b: b, h: h, ctx: ctx, cancel: cancel}
	b.mu.Lock()
	b.tenants[t.Key] = t
	b.mu.Unlock()
	return t
}

// Close 关闭全部租户。
func (b *Bridge) Close() {
	b.mu.Lock()
	ts := make([]*Tenant, 0, len(b.tenants))
	for _, t := range b.tenants {
		ts = append(ts, t)
	}
	b.mu.Unlock()
	for _, t := range ts {
		t.Close()
	}
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf) // crypto/rand.Read 不会失败
	return hex.EncodeToString(buf)
}

// Path 返回 "/mcp/<key>"。
func (t *Tenant) Path() string { return "/mcp/" + t.Key }

// Authorization 返回 agy 该带的 Authorization 头值。
func (t *Tenant) Authorization() string { return "Bearer " + t.Secret }

// Bind 绑定 ACP 会话 id；tools/call 的 _meta["antigravity.google/conversation_id"] 必须等于它。
func (t *Tenant) Bind(acpSessionID string) {
	t.mu.Lock()
	t.session = acpSessionID
	t.mu.Unlock()
}

func (t *Tenant) bound() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session
}

// Close 作废租户；进行中的 Call 的 ctx 被取消。可重复调用。
func (t *Tenant) Close() {
	t.b.mu.Lock()
	if t.b.tenants[t.Key] == t {
		delete(t.b.tenants, t.Key)
	}
	t.b.mu.Unlock()
	t.cancel()
}

// rpcRequest 是一条进来的 JSON-RPC 消息。
type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (m *rpcRequest) isRequest() bool {
	id := bytes.TrimSpace(m.ID)
	return m.Method != "" && len(id) > 0 && !bytes.Equal(id, []byte("null"))
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func errorResponse(id json.RawMessage, code int, msg string) rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !loopbackHost(r.Host) || !loopbackOrigin(r.Header.Get("Origin")) {
		http.Error(w, "只接受回环地址的请求", http.StatusForbidden)
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/mcp/")
	if !ok || key == "" || strings.Contains(key, "/") {
		http.NotFound(w, r)
		return
	}
	b.mu.Lock()
	t := b.tenants[key]
	b.mu.Unlock()
	if t == nil || t.ctx.Err() != nil {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(t.Authorization())) != 1 {
		http.Error(w, "鉴权失败", http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	var body bytes.Buffer
	if _, err := body.ReadFrom(http.MaxBytesReader(w, r.Body, MaxBody)); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "请求体超过 16 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "读取请求体失败", http.StatusBadRequest)
		return
	}
	raw := bytes.TrimSpace(body.Bytes())
	batch := len(raw) > 0 && raw[0] == '['
	var msgs []rpcRequest
	if batch {
		if err := json.Unmarshal(raw, &msgs); err != nil {
			writeJSON(w, http.StatusBadRequest, errorResponse(nil, codeParseError, "Parse error"))
			return
		}
	} else {
		var m rpcRequest
		if err := json.Unmarshal(raw, &m); err != nil {
			writeJSON(w, http.StatusBadRequest, errorResponse(nil, codeParseError, "Parse error"))
			return
		}
		msgs = []rpcRequest{m}
	}
	var reqs []rpcRequest
	for _, m := range msgs {
		if m.isRequest() {
			reqs = append(reqs, m)
		}
	}
	if len(reqs) == 0 { // 只有通知或客户端的响应
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !batch && reqs[0].Method == "tools/call" {
		b.serveCall(w, r, t, reqs[0])
		return
	}
	out := make([]rpcResponse, len(reqs))
	for i, m := range reqs {
		out[i] = answer(t, m)
	}
	if batch {
		writeJSON(w, http.StatusOK, out)
		return
	}
	writeJSON(w, http.StatusOK, out[0])
}

// answer 应答 tools/call 以外的请求。
func answer(t *Tenant, m rpcRequest) rpcResponse {
	ok := func(result any) rpcResponse { return rpcResponse{JSONRPC: "2.0", ID: m.ID, Result: result} }
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		return ok(map[string]any{
			"protocolVersion": negotiate(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "oryn", "title": "Oryn", "version": "1"},
		})
	case "ping":
		return ok(struct{}{})
	case "tools/list":
		src := t.h.Tools()
		tools := make([]Tool, len(src))
		for i, tool := range src {
			if len(bytes.TrimSpace(tool.InputSchema)) == 0 {
				tool.InputSchema = json.RawMessage(`{"type":"object"}`)
			}
			tools[i] = tool
		}
		return ok(map[string]any{"tools": tools})
	case "tools/call":
		return errorResponse(m.ID, codeInvalidRequest, "tools/call 必须单独发送，不能放在批量请求里")
	default:
		return errorResponse(m.ID, codeMethodNotFound, "Method not found: "+m.Method)
	}
}

func negotiate(v string) string {
	for _, s := range supportedVersions {
		if s == v {
			return v
		}
	}
	return supportedVersions[0]
}

// serveCall 处理 tools/call：校验会话、立刻回 SSE 头、挂到结果、期间保活。
func (b *Bridge) serveCall(w http.ResponseWriter, r *http.Request, t *Tenant, m rpcRequest) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      map[string]any  `json:"_meta"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
		writeJSON(w, http.StatusOK, errorResponse(m.ID, codeInvalidParams, "tools/call 参数无效"))
		return
	}
	conv, _ := p.Meta[ConversationMetaKey].(string)
	if bound := t.bound(); bound == "" || conv != bound {
		writeJSON(w, http.StatusForbidden, errorResponse(m.ID, codeInvalidRequest, "工具调用不属于本租户绑定的会话"))
		return
	}
	args := p.Arguments
	if len(bytes.TrimSpace(args)) == 0 || bytes.Equal(bytes.TrimSpace(args), []byte("null")) {
		args = json.RawMessage(`{}`)
	}
	call := Call{ID: idString(m.ID), Name: p.Name, Arguments: args, Meta: p.Meta}

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()

	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := t.h.Call(ctx, call)
		done <- outcome{res, err}
	}()

	progress := p.Meta["progressToken"]
	tick := time.NewTicker(b.keepAlive)
	defer tick.Stop()
	ticks := 0
	for {
		select {
		case o := <-done:
			resp := rpcResponse{JSONRPC: "2.0", ID: m.ID}
			if o.err != nil {
				resp.Error = &rpcError{Code: codeInternalError, Message: o.err.Error()}
			} else {
				if o.res.Content == nil {
					o.res.Content = []Content{}
				}
				resp.Result = o.res
			}
			_ = writeEvent(w, resp)
			_ = rc.Flush()
			return
		case <-r.Context().Done():
			return // 客户端断开：ctx 已随之取消，结果没人收
		case <-tick.C:
			ticks++
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if progress != nil {
				_ = writeEvent(w, map[string]any{
					"jsonrpc": "2.0", "method": "notifications/progress",
					"params": map[string]any{"progressToken": progress, "progress": ticks, "message": "Oryn 正在执行工具"},
				})
			}
			_ = rc.Flush()
		}
	}
}

func idString(id json.RawMessage) string {
	var s string
	if json.Unmarshal(id, &s) == nil {
		return s
	}
	return string(bytes.TrimSpace(id))
}

func writeEvent(w http.ResponseWriter, v any) error {
	raw, err := marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw)
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// marshal 编码 JSON，不转义 HTML 字符、不带末尾换行。
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// loopbackHost 判断 Host 头是否指向回环地址。
func loopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loopbackOrigin 判断 Origin 头（有的话）是否回环；没有 Origin 视为通过。
func loopbackOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && loopbackHost(u.Host)
}
