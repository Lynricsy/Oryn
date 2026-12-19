// Package gate 是 M42 守门人的判定引擎：对外部世界的动作（MCP `tools/call`、对外类 `oryn` 操作）在执行前
// 依次过工具级覆盖、底线、限额、免审漏斗与两阶段模型审查，给出放行、回给 Bot、出卡或拒绝。引擎不访问数据库，
// 需要查库的事实（限额计数、被拒冷却、重试与坚持重提）由调用方算好放进 Request。
//
// 审查模型由控制面直连（决策 D3）：经 relayroute 解析出的上游转发原生协议请求，凭据注入与回显脱敏沿用 egress 的规则。
package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
)

// Upstream 解析中央模型目录里一个模型的协议族与转发器；relayroute.Router 满足它。
type Upstream interface {
	Upstream(ctx context.Context, providerKey, modelID string) (memory.ModelUpstream, error)
}

// ToolSpec 是要求模型强制调用的工具。Parameters 是 JSON Schema 对象；Gemini 只认其中的 OpenAPI 子集
// （type、properties、required、enum、description、items），不要写 additionalProperties、$ref 等。
type ToolSpec struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Protocol 是审查请求所用的原生协议。
type Protocol string

const (
	// ProtocolChat 是 OpenAI 兼容的 `POST /chat/completions`。
	ProtocolChat Protocol = "chat"
	// ProtocolResponses 是 OpenAI 的 `POST /responses`。
	ProtocolResponses Protocol = "responses"
	// ProtocolAnthropic 是 Anthropic 的 `POST /v1/messages`。
	ProtocolAnthropic Protocol = "anthropic"
	// ProtocolGemini 是 Gemini 的 `POST /v1beta/models/<模型>:generateContent`。
	ProtocolGemini Protocol = "gemini"
)

// ProtocolOf 给出协议族发审查请求所用的协议。openai 族（models.yml 的 `openai-completions` 与 `openai-responses`）
// 一律用 chat completions：relayroute 不区分两者，记忆中转对这些 provider 同样只发 chat completions。
func ProtocolOf(f apigen.MemoryFamily) (Protocol, error) {
	switch f {
	case apigen.MemoryFamilyOpenai:
		return ProtocolChat, nil
	case apigen.MemoryFamilyAnthropic:
		return ProtocolAnthropic, nil
	case apigen.MemoryFamilyGemini:
		return ProtocolGemini, nil
	}
	return "", fmt.Errorf("gate: 不支持的模型协议族 %q", f)
}

// ErrNoToolCall 表示模型没有按要求调用工具：没有工具调用、调用了别的工具，或参数不是 JSON 对象。
var ErrNoToolCall = errors.New("gate: 审查模型没有调用指定的工具")

// ErrNoText 表示第一阶段的响应里没有文本输出。
var ErrNoText = errors.New("gate: 审查模型没有输出文本")

const (
	// respMax 是审查响应体的上限；工具参数只有几百字节，超出说明上游返回的不是预期的响应。
	respMax = 1 << 20
	// anthropicMaxTokens 是 Anthropic 必填的 max_tokens，足够一次工具调用的参数。
	anthropicMaxTokens = 2048
	// textMaxTokens 是第一阶段（只要一个词）的输出上限。
	textMaxTokens = 8
	// responsesMinOutputTokens 是 `/responses` 的 max_output_tokens：该接口不接受小于 16 的值。
	responsesMinOutputTokens = 16
	// anthropicVersion 是 Anthropic 的 API 版本头；relayroute 只注入凭据，不补这个头。
	anthropicVersion = "2023-06-01"
)

// CallTool 让模型在一轮对话里强制调用 tool，返回工具参数（JSON 对象）。system 为空时不发系统提示；
// 不设 temperature（推理类模型拒绝非默认温度），单次超时 timeout。非 2xx 的错误不带上游正文（可能回显请求内容）。
func CallTool(ctx context.Context, up memory.ModelUpstream, model, system, user string, tool ToolSpec,
	timeout time.Duration) (json.RawMessage, error) {
	p, err := ProtocolOf(up.Family)
	if err != nil {
		return nil, err
	}
	return CallToolVia(ctx, up.Forward, p, model, "", system, user, tool, timeout)
}

// CallToolVia 同 CallTool，但显式指定协议（用于能区分 `openai-responses` 的上游），并按思考档位 level
// （空 = 不指定，见 thinkingVariants）写思考参数：上游对一种写法回 400 时换下一种，每次尝试各自超时 timeout。
func CallToolVia(ctx context.Context, fwd http.Handler, p Protocol, model, level, system, user string, tool ToolSpec,
	timeout time.Duration) (json.RawMessage, error) {
	variants := thinkingVariants(p, level)
	if len(variants) == 0 {
		variants = []thinking{nil}
	}
	var body []byte
	var err error
	for i, think := range variants {
		body, err = call(ctx, fwd, p, model, system, user, &tool, think, timeout)
		var se *statusError
		if err == nil || i == len(variants)-1 || !errors.As(err, &se) || se.status != http.StatusBadRequest {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	args, err := parseResponse(p, body, tool.Name)
	if err != nil {
		return nil, err
	}
	if !isObject(args) {
		return nil, fmt.Errorf("%w：参数不是 JSON 对象", ErrNoToolCall)
	}
	return args, nil
}

// CallText 让模型不带工具地回一段短文本（第一阶段只要一个词），返回去掉首尾空白的文本。
// 请求与 CallTool 共用构造（同一系统提示与用户内容，前缀可命中缓存），输出上限 textMaxTokens。
func CallText(ctx context.Context, up memory.ModelUpstream, model, system, user string,
	timeout time.Duration) (string, error) {
	p, err := ProtocolOf(up.Family)
	if err != nil {
		return "", err
	}
	return CallTextVia(ctx, up.Forward, p, model, system, user, timeout)
}

// CallTextVia 同 CallText，但显式指定协议。
func CallTextVia(ctx context.Context, fwd http.Handler, p Protocol, model, system, user string,
	timeout time.Duration) (string, error) {
	body, err := call(ctx, fwd, p, model, system, user, nil, nil, timeout)
	if err != nil {
		return "", err
	}
	return parseText(p, body)
}

// statusError 是上游的非 2xx 响应；不带上游正文（可能回显请求内容）。
type statusError struct{ status int }

func (e *statusError) Error() string {
	return fmt.Sprintf("gate: 审查模型返回 HTTP %d", e.status)
}

// call 发一次审查请求，返回 2xx 的响应体。tool 为 nil 时是第一阶段的纯文本请求；think 非 nil 时把思考参数写进请求体。
func call(ctx context.Context, fwd http.Handler, p Protocol, model, system, user string, tool *ToolSpec,
	think thinking, timeout time.Duration) ([]byte, error) {
	path, body, err := buildRequest(p, model, system, user, tool, think)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// origin-form（只有路径）：egress 只把 origin-form 当模型路由解析
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p == ProtocolAnthropic {
		req.Header.Set("Anthropic-Version", anthropicVersion)
	}
	rec := &recorder{header: http.Header{}}
	fwd.ServeHTTP(rec, req)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("gate: 审查模型调用未完成：%w", err)
	}
	// 什么都没写时与 net/http 一样当 200（随后因空响应体报解析错误）
	if s := rec.status; s != 0 && (s < 200 || s > 299) {
		return nil, &statusError{status: s}
	}
	if rec.truncated {
		return nil, fmt.Errorf("gate: 审查模型响应超过 %d 字节", respMax)
	}
	return rec.buf.Bytes(), nil
}

// buildRequest 按协议构造最小请求，返回原生路径与请求体。tool 非 nil 时强制调用它；
// 为 nil 时不带工具、输出上限 textMaxTokens（第一阶段）。两种请求的系统提示与消息部分完全一致。
// think 非 nil 时最后把思考参数写进请求体（可能改写 tool_choice 与 max_tokens）。
func buildRequest(p Protocol, model, system, user string, tool *ToolSpec, think thinking) (string, []byte, error) {
	var path string
	var body map[string]any
	switch p {
	case ProtocolChat:
		msgs := make([]map[string]any, 0, 2)
		if system != "" {
			msgs = append(msgs, map[string]any{"role": "system", "content": system})
		}
		msgs = append(msgs, map[string]any{"role": "user", "content": user})
		path = "/chat/completions"
		body = map[string]any{"model": model, "messages": msgs, "stream": false}
		if tool != nil {
			body["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{
				"name": tool.Name, "description": tool.Description, "parameters": tool.Parameters,
			}}}
			body["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": tool.Name}}
		} else {
			body["max_tokens"] = textMaxTokens
		}
	case ProtocolResponses:
		path = "/responses"
		body = map[string]any{
			"model":  model,
			"input":  []any{map[string]any{"role": "user", "content": user}},
			"store":  false,
			"stream": false,
		}
		if system != "" {
			body["instructions"] = system
		}
		if tool != nil {
			body["tools"] = []any{map[string]any{
				"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters,
				"strict": false,
			}}
			body["tool_choice"] = map[string]any{"type": "function", "name": tool.Name}
		} else {
			body["max_output_tokens"] = responsesMinOutputTokens
		}
	case ProtocolAnthropic:
		path = "/v1/messages"
		body = map[string]any{
			"model":      model,
			"max_tokens": anthropicMaxTokens,
			"messages":   []any{map[string]any{"role": "user", "content": user}},
		}
		if system != "" {
			body["system"] = system
		}
		if tool != nil {
			body["tools"] = []any{map[string]any{
				"name": tool.Name, "description": tool.Description, "input_schema": tool.Parameters,
			}}
			body["tool_choice"] = map[string]any{"type": "tool", "name": tool.Name}
		} else {
			body["max_tokens"] = textMaxTokens
		}
	case ProtocolGemini:
		path = "/v1beta/models/" + model + ":generateContent"
		body = map[string]any{
			"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": user}}}},
		}
		if system != "" {
			body["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": system}}}
		}
		if tool != nil {
			body["tools"] = []any{map[string]any{"functionDeclarations": []any{map[string]any{
				"name": tool.Name, "description": tool.Description, "parameters": tool.Parameters,
			}}}}
			body["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{
				"mode": "ANY", "allowedFunctionNames": []string{tool.Name},
			}}
		} else {
			body["generationConfig"] = map[string]any{"maxOutputTokens": textMaxTokens}
		}
	default:
		return "", nil, fmt.Errorf("gate: 不支持的协议 %q", p)
	}
	if think != nil {
		think(body)
	}
	b, err := json.Marshal(body)
	return path, b, err
}

// parseText 从各协议的非流式响应里取出模型的文本输出（各段相连、去掉首尾空白；Gemini 的思考段不算）。
func parseText(p Protocol, body []byte) (string, error) {
	var sb strings.Builder
	bad := func(err error) (string, error) {
		return "", fmt.Errorf("gate: 解析审查模型响应：%w", err)
	}
	switch p {
	case ProtocolChat:
		var r struct {
			Choices []struct {
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		if len(r.Choices) > 0 {
			c := r.Choices[0].Message.Content
			var s string
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			// content 一般是字符串；少数兼容实现回内容段数组
			if json.Unmarshal(c, &s) == nil {
				sb.WriteString(s)
			} else if json.Unmarshal(c, &parts) == nil {
				for _, part := range parts {
					if part.Type == "text" || part.Type == "output_text" {
						sb.WriteString(part.Text)
					}
				}
			}
		}
	case ProtocolResponses:
		var r struct {
			Output []struct {
				Type    string `json:"type"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"output"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		for _, o := range r.Output {
			if o.Type != "message" {
				continue
			}
			for _, c := range o.Content {
				if c.Type == "output_text" {
					sb.WriteString(c.Text)
				}
			}
		}
	case ProtocolAnthropic:
		var r struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		for _, c := range r.Content {
			if c.Type == "text" {
				sb.WriteString(c.Text)
			}
		}
	case ProtocolGemini:
		var r struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text    string `json:"text"`
						Thought bool   `json:"thought"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		if len(r.Candidates) > 0 {
			for _, part := range r.Candidates[0].Content.Parts {
				if !part.Thought {
					sb.WriteString(part.Text)
				}
			}
		}
	default:
		return "", fmt.Errorf("gate: 不支持的协议 %q", p)
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		return "", ErrNoText
	}
	return text, nil
}

// parseResponse 从各协议的非流式响应里取出名为 name 的第一个工具调用的参数。
func parseResponse(p Protocol, body []byte, name string) (json.RawMessage, error) {
	bad := func(err error) (json.RawMessage, error) {
		return nil, fmt.Errorf("gate: 解析审查模型响应：%w", err)
	}
	switch p {
	case ProtocolChat:
		var r struct {
			Choices []struct {
				Message struct {
					ToolCalls []struct {
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		if len(r.Choices) > 0 {
			for _, c := range r.Choices[0].Message.ToolCalls {
				if c.Function.Name == name {
					return json.RawMessage(c.Function.Arguments), nil
				}
			}
		}
	case ProtocolResponses:
		var r struct {
			Output []struct {
				Type      string `json:"type"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"output"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		for _, o := range r.Output {
			if o.Type == "function_call" && o.Name == name {
				return json.RawMessage(o.Arguments), nil
			}
		}
	case ProtocolAnthropic:
		var r struct {
			Content []struct {
				Type  string          `json:"type"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		for _, c := range r.Content {
			if c.Type == "tool_use" && c.Name == name {
				return c.Input, nil
			}
		}
	case ProtocolGemini:
		var r struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						FunctionCall *struct {
							Name string          `json:"name"`
							Args json.RawMessage `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(err)
		}
		if len(r.Candidates) > 0 {
			for _, part := range r.Candidates[0].Content.Parts {
				if part.FunctionCall != nil && part.FunctionCall.Name == name {
					return part.FunctionCall.Args, nil
				}
			}
		}
	}
	return nil, ErrNoToolCall
}

// isObject 报告 b 是一个 JSON 对象。
func isObject(b json.RawMessage) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '{' && json.Valid(b)
}

// recorder 捕获 Forward 写出的响应：状态码与至多 respMax 字节的响应体。
type recorder struct {
	header    http.Header
	status    int
	buf       bytes.Buffer
	truncated bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *recorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.truncated || r.buf.Len()+len(p) > respMax {
		r.truncated = true
		r.buf.Reset()
		return len(p), nil
	}
	return r.buf.Write(p)
}

// Flush 让 egress 的流式透传（http.ResponseController）在这里无害地生效。
func (r *recorder) Flush() {}
