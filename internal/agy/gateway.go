package agy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/egress"
)

// maxRequestBody 是补全请求体的上限。
const maxRequestBody = 32 << 20

// gateway 是 OpenAI 兼容端点（计划第 4 节）。出站代理已去掉 /llm/antigravity 前缀并把调用方放进 ctx。
type gateway struct{ svc *Service }

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	caller, ok := egress.LLMCallerFrom(r.Context())
	if !ok || caller.OrbID == "" {
		writeError(w, http.StatusForbidden, "permission_error", "forbidden", "Antigravity 网关只接受经出站代理转来的请求", 0)
		return
	}
	switch {
	case r.URL.Path == "/v1/chat/completions" && r.Method == http.MethodPost:
		g.chat(w, r, caller)
	case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
		g.models(w)
	case r.Method == http.MethodGet:
		writeError(w, http.StatusNotFound, "invalid_request_error", "not_found", "没有这个端点", 0)
	default:
		writeError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "不支持的方法", 0)
	}
}

func (g *gateway) models(w http.ResponseWriter) {
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	list := []model{}
	if g.svc.Active() {
		for _, m := range g.svc.roster() {
			list = append(list, model{ID: m.ID, Object: "model", OwnedBy: "antigravity"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": list}, 0)
}

func (g *gateway) chat(w http.ResponseWriter, r *http.Request, caller egress.LLMCaller) {
	var req conv.ChatRequest
	if status, code, msg := decodeBody(w, r, &req); status != 0 {
		writeError(w, status, "invalid_request_error", code, msg, 0)
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "messages 不能为空", 0)
		return
	}
	gen, c := g.svc.gate()
	if c != nil {
		writeClassified(w, *c)
		return
	}
	if _, ok := g.svc.modelMeta(req.Model); !ok {
		writeError(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "Antigravity 的模型名单里没有 "+strconv.Quote(req.Model), 0)
		return
	}
	if me, ok := errors.AsType[*mediaError](validateMedia(&req)); ok {
		writeError(w, me.status, "invalid_request_error", me.code, me.msg, 0)
		return
	}
	var out responder
	base := chunkBase{id: "chatcmpl-" + randomHex(12), model: req.Model, created: time.Now().Unix()}
	if req.Stream {
		out = &sseWriter{w: w, chunkBase: base}
	} else {
		out = &jsonWriter{w: w, chunkBase: base}
	}
	g.svc.eng.serve(r.Context(), gen, caller.OrbID, r.Header.Get(sessionHeader), &req, out)
}

// decodeBody 读完整个请求体（上限 32 MiB）：恰好一个 JSON 对象，后面只许有空白。超限回 413，不合法或有多余内容回 400；
// 都在开始上游请求之前判定。
func decodeBody(w http.ResponseWriter, r *http.Request, v any) (status int, code, msg string) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	err := dec.Decode(v)
	if err == nil {
		if _, err = dec.Token(); err == io.EOF {
			return 0, "", ""
		} else if err == nil {
			return http.StatusBadRequest, "invalid_json", "请求体在 JSON 对象之后还有多余的内容"
		}
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return http.StatusRequestEntityTooLarge, "request_too_large", "请求体超过 32 MiB"
	}
	return http.StatusBadRequest, "invalid_json", "请求体不是合法的 JSON：" + err.Error()
}

// responder 是一次响应的输出：流式（SSE）或缓冲成一个 chat.completion。响应头延迟到首个事件（计划默认 21），
// 之前的错误用真实的 HTTP 状态码。
type responder interface {
	text(s string)
	thought(s string)
	toolCalls(calls []*pendingCall)
	finish(reason string, u *conv.Usage)
	fail(c conv.Classified)
}

type chunkBase struct {
	id      string
	model   string
	created int64
}

// ---- SSE ----

type sseWriter struct {
	chunkBase
	w     http.ResponseWriter
	began bool
	role  bool
	dead  bool
}

func (s *sseWriter) begin() {
	if s.began {
		return
	}
	s.began = true
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	s.w.WriteHeader(http.StatusOK)
}

func (s *sseWriter) send(v any) {
	if s.dead {
		return
	}
	s.begin()
	var buf bytes.Buffer
	buf.WriteString("data: ")
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	buf.WriteString("\n")
	if _, err := s.w.Write(buf.Bytes()); err != nil {
		s.dead = true
		return
	}
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *sseWriter) delta(d conv.Delta, finish *string) {
	if !s.role {
		d.Role, s.role = "assistant", true
	}
	s.send(conv.Chunk{ID: s.id, Object: "chat.completion.chunk", Created: s.created, Model: s.model,
		Choices: []conv.ChunkChoice{{Delta: d, FinishReason: finish}}})
}

func (s *sseWriter) text(t string)    { s.delta(conv.Delta{Content: t}, nil) }
func (s *sseWriter) thought(t string) { s.delta(conv.Delta{ReasoningContent: t}, nil) }

func (s *sseWriter) toolCalls(calls []*pendingCall) {
	for i, c := range calls {
		s.delta(conv.Delta{ToolCalls: []conv.ToolCallDelta{{Index: i, ID: c.id, Type: "function", Function: conv.FunctionCall{Name: c.name, Arguments: c.args}}}}, nil)
	}
}

func (s *sseWriter) finish(reason string, u *conv.Usage) {
	s.delta(conv.Delta{}, &reason)
	s.send(conv.Chunk{ID: s.id, Object: "chat.completion.chunk", Created: s.created, Model: s.model, Choices: []conv.ChunkChoice{}, Usage: u})
	if !s.dead {
		if _, err := s.w.Write([]byte("data: [DONE]\n\n")); err == nil {
			if f, ok := s.w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}
}

func (s *sseWriter) fail(c conv.Classified) {
	if !s.began {
		writeClassified(s.w, c)
		s.began, s.dead = true, true
		return
	}
	s.send(c.Body())
	s.dead = true
}

// ---- 非流式 ----

type jsonWriter struct {
	chunkBase
	w         http.ResponseWriter
	content   bytes.Buffer
	reasoning bytes.Buffer
	calls     []conv.ToolCall
}

func (j *jsonWriter) text(t string)    { j.content.WriteString(t) }
func (j *jsonWriter) thought(t string) { j.reasoning.WriteString(t) }

func (j *jsonWriter) toolCalls(calls []*pendingCall) {
	j.calls = append(j.calls, toolCallsOf(calls)...)
}

func (j *jsonWriter) finish(reason string, u *conv.Usage) {
	type message struct {
		Role             string          `json:"role"`
		Content          *string         `json:"content"`
		ReasoningContent string          `json:"reasoning_content,omitempty"`
		ToolCalls        []conv.ToolCall `json:"tool_calls,omitempty"`
	}
	type choice struct {
		Index        int     `json:"index"`
		Message      message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	}
	msg := message{Role: "assistant", ReasoningContent: j.reasoning.String(), ToolCalls: j.calls}
	if j.content.Len() > 0 || len(j.calls) == 0 {
		c := j.content.String()
		msg.Content = &c
	}
	writeJSON(j.w, http.StatusOK, map[string]any{
		"id": j.id, "object": "chat.completion", "created": j.created, "model": j.model,
		"choices": []choice{{Message: msg, FinishReason: reason}}, "usage": u,
	}, 0)
}

func (j *jsonWriter) fail(c conv.Classified) { writeClassified(j.w, c) }

// ---- 错误 ----

func writeClassified(w http.ResponseWriter, c conv.Classified) {
	if c.Status == 0 {
		c = conv.NewError(conv.KindUpstream, c.Message)
	}
	writeJSON(w, c.Status, c.Body(), c.RetryAfter)
}

func writeError(w http.ResponseWriter, status int, typ, code, msg string, retryAfter int) {
	writeJSON(w, status, conv.ErrorBody{Error: conv.ErrorDetail{Message: msg, Type: typ, Code: code}}, retryAfter)
}

func writeJSON(w http.ResponseWriter, status int, v any, retryAfter int) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if retryAfter > 0 {
		h.Set("Retry-After", strconv.Itoa(retryAfter))
	}
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
