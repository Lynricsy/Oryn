// Package conv 是 Antigravity 网关（M50）的纯逻辑：OpenAI Chat Completions 的线上类型、会话账本与续接规划（PlanTurn）、
// 历史重放与首条 prompt 的布局、提示词改写（cloak）、斜杠命令消解、工具结果收敛与 schema 压缩、agy 通知与错误的分类、
// 模型元数据。不起 goroutine、不碰网络与进程，只依赖标准库与 agyapi；状态机与 HTTP 端点在上层 internal/agy。
package conv

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// 消息角色。
const (
	RoleSystem    = "system"
	RoleDeveloper = "developer"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// ChatRequest 是 POST /v1/chat/completions 的请求体（只取网关用得到的键，其余忽略）。
type ChatRequest struct {
	Model               string          `json:"model"`
	Messages            []Message       `json:"messages"`
	Stream              bool            `json:"stream"`
	StreamOptions       *StreamOptions  `json:"stream_options,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Tools               []Tool          `json:"tools,omitempty"`
	ToolChoice          json.RawMessage `json:"tool_choice,omitempty"`
}

// StreamOptions 是流式选项。
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// Message 是一条对话消息。
type Message struct {
	Role             string     `json:"role"`
	Content          Content    `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	Name             string     `json:"name,omitempty"`
}

// Content 是消息正文：线上既可能是字符串，也可能是 part 数组，还可能是 null。Raw 保留收到的原始 JSON。
type Content struct {
	Text  string        // 字符串形的正文
	Parts []ContentPart // 数组形的正文（IsParts 为真时有效）
	// IsParts 为真时线上是数组形。
	IsParts bool
	Raw     json.RawMessage
}

// ContentPart 是数组形正文的一段。
type ContentPart struct {
	Type     string    `json:"type"` // text / image_url；其它类型原样保留但不送进 agy
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

// ImageURL 是图片地址；omp 发的是 data URL。
type ImageURL struct {
	URL string `json:"url"`
}

// TextContent 返回字符串形的正文。
func TextContent(s string) Content { return Content{Text: s} }

// PartsContent 返回数组形的正文。
func PartsContent(parts ...ContentPart) Content { return Content{Parts: parts, IsParts: true} }

// UnmarshalJSON 接受字符串、数组与 null。
func (c *Content) UnmarshalJSON(b []byte) error {
	*c = Content{Raw: append(json.RawMessage(nil), b...)}
	t := bytes.TrimSpace(b)
	switch {
	case len(t) == 0 || bytes.Equal(t, []byte("null")):
		return nil
	case t[0] == '"':
		return json.Unmarshal(t, &c.Text)
	case t[0] == '[':
		c.IsParts = true
		return json.Unmarshal(t, &c.Parts)
	}
	return fmt.Errorf("消息正文既不是字符串也不是数组")
}

// MarshalJSON 优先输出收到的原始 JSON。
func (c Content) MarshalJSON() ([]byte, error) {
	if len(c.Raw) > 0 {
		return c.Raw, nil
	}
	if c.IsParts {
		if c.Parts == nil {
			return []byte("[]"), nil
		}
		return json.Marshal(c.Parts)
	}
	return json.Marshal(c.Text)
}

// PlainText 把正文的文本段按顺序拼起来（图片与未知段忽略）。
func (c Content) PlainText() string {
	if !c.IsParts {
		return c.Text
	}
	var b strings.Builder
	for _, p := range c.Parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// Blocks 把正文转成 prompt 内容块：文本段一块一段，data URL 图片转成图片块，其它地址的图片以文字引用。
func (c Content) Blocks() []Block {
	if !c.IsParts {
		if c.Text == "" {
			return nil
		}
		return []Block{TextBlock(c.Text)}
	}
	out := make([]Block, 0, len(c.Parts))
	for _, p := range c.Parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, TextBlock(p.Text))
			}
		case "image_url":
			if p.ImageURL == nil {
				continue
			}
			if b, ok := imageBlock(p.ImageURL.URL); ok {
				out = append(out, b)
			} else {
				out = append(out, TextBlock("[image: "+p.ImageURL.URL+"]"))
			}
		}
	}
	return out
}

// imageBlock 解析 base64 的 data URL（data:<mime>;base64,<数据>）。
func imageBlock(url string) (Block, bool) {
	rest, ok := strings.CutPrefix(url, "data:")
	if !ok {
		return Block{}, false
	}
	meta, data, ok := strings.Cut(rest, ",")
	if !ok {
		return Block{}, false
	}
	mime, ok := strings.CutSuffix(meta, ";base64")
	if !ok || mime == "" {
		return Block{}, false
	}
	return Block{Type: BlockImage, MimeType: mime, Data: data}, true
}

// ToolCall 是 assistant 消息里的一个工具调用。
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall 是工具调用的函数名与参数（参数是 JSON 文本）。
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Tool 是请求里声明的一个工具。
type Tool struct {
	Type     string       `json:"type"`
	Function FunctionDecl `json:"function"`
}

// FunctionDecl 是工具的函数声明。
type FunctionDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// 工具选择方式（ParseToolChoice 的结果）。
const (
	ToolChoiceAuto     = "auto"
	ToolChoiceNone     = "none"
	ToolChoiceRequired = "required"
	ToolChoiceFunction = "function" // 指定了一个函数
)

// ParseToolChoice 解析 tool_choice：缺省与无法识别的形状都按 auto；指定函数时 name 是函数名。
func ParseToolChoice(raw json.RawMessage) (mode, name string) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return ToolChoiceAuto, ""
	}
	var s string
	if json.Unmarshal(t, &s) == nil {
		switch s {
		case ToolChoiceNone, ToolChoiceRequired:
			return s, ""
		}
		return ToolChoiceAuto, ""
	}
	var obj struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(t, &obj) == nil && obj.Function.Name != "" {
		return ToolChoiceFunction, obj.Function.Name
	}
	return ToolChoiceAuto, ""
}

// 块类型。
const (
	BlockText  = "text"
	BlockImage = "image"
)

// Block 是送进 agy 的 prompt 内容块的中性表示（上层转成 ACP 的 ContentBlock）。
type Block struct {
	Type     string // BlockText / BlockImage
	Text     string
	MimeType string
	Data     string // 图片的 base64
}

// TextBlock 返回一个文本块。
func TextBlock(s string) Block { return Block{Type: BlockText, Text: s} }

// imageBytes 返回图片块解码后的字节；解码失败时返回原始 base64 文本（只用于摘要）。
func (b Block) imageBytes() []byte {
	raw, err := base64.StdEncoding.DecodeString(b.Data)
	if err != nil {
		return []byte(b.Data)
	}
	return raw
}

// ---- 响应：SSE 块 ----

// Chunk 是一个 chat.completion.chunk。
type Chunk struct {
	ID      string        `json:"id"`
	Object  string        `json:"object"`
	Created int64         `json:"created"`
	Model   string        `json:"model"`
	Choices []ChunkChoice `json:"choices"` // 只含 usage 的块是空数组
	Usage   *Usage        `json:"usage,omitempty"`
}

// ChunkChoice 是块里的唯一一个选项。
type ChunkChoice struct {
	Index        int     `json:"index"`
	Delta        Delta   `json:"delta"`
	FinishReason *string `json:"finish_reason"`
}

// Delta 是增量内容。
type Delta struct {
	Role             string          `json:"role,omitempty"`
	Content          string          `json:"content,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCallDelta `json:"tool_calls,omitempty"`
}

// ToolCallDelta 是一个完整的工具调用（网关每个调用只发一块，参数完整）。
type ToolCallDelta struct {
	Index    int          `json:"index"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// Usage 是 OpenAI 形的用量。
type Usage struct {
	PromptTokens            int                      `json:"prompt_tokens"`
	CompletionTokens        int                      `json:"completion_tokens"`
	TotalTokens             int                      `json:"total_tokens"`
	PromptTokensDetails     *PromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *CompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

// PromptTokensDetails 是输入用量的细分。
type PromptTokensDetails struct {
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

// CompletionTokensDetails 是输出用量的细分。
type CompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// Tokens 是中性的一步用量：Input 是未缓存的输入，Output 不含思考。
type Tokens struct {
	Input      int
	CacheRead  int
	CacheWrite int
	Output     int
	Reasoning  int
}

// Usage 换算成 OpenAI 形：prompt_tokens = 未缓存输入 + 缓存读 + 缓存写，completion_tokens = 输出 + 思考。
func (t Tokens) Usage() *Usage {
	prompt := t.Input + t.CacheRead + t.CacheWrite
	completion := t.Output + t.Reasoning
	return &Usage{
		PromptTokens:            prompt,
		CompletionTokens:        completion,
		TotalTokens:             prompt + completion,
		PromptTokensDetails:     &PromptTokensDetails{CachedTokens: t.CacheRead, CacheWriteTokens: t.CacheWrite},
		CompletionTokensDetails: &CompletionTokensDetails{ReasoningTokens: t.Reasoning},
	}
}

// finish_reason 的取值。
const (
	FinishStop          = "stop"
	FinishLength        = "length"
	FinishToolCalls     = "tool_calls"
	FinishContentFilter = "content_filter"
)

// FinishReason 把 session/prompt 的 stopReason 映射成 finish_reason：end_turn → stop，max_tokens / max_turn_requests → length，
// refusal → content_filter；其余按 stop。
func FinishReason(stopReason string) string {
	switch stopReason {
	case "max_tokens", "max_turn_requests":
		return FinishLength
	case "refusal":
		return FinishContentFilter
	}
	return FinishStop
}

// Stream 生成同一次响应的各个块（同一个 id、model、created）。
type Stream struct {
	ID      string
	Model   string
	Created int64
}

func (s Stream) chunk(d Delta, finish *string) Chunk {
	return Chunk{ID: s.ID, Object: "chat.completion.chunk", Created: s.Created, Model: s.Model,
		Choices: []ChunkChoice{{Delta: d, FinishReason: finish}}}
}

// Text 是一段正文。
func (s Stream) Text(text string) Chunk {
	return s.chunk(Delta{Role: RoleAssistant, Content: text}, nil)
}

// Reasoning 是一段思考。
func (s Stream) Reasoning(text string) Chunk {
	return s.chunk(Delta{Role: RoleAssistant, ReasoningContent: text}, nil)
}

// ToolCall 是第 index 个工具调用（参数完整）。
func (s Stream) ToolCall(index int, c ToolCall) Chunk {
	return s.chunk(Delta{Role: RoleAssistant, ToolCalls: []ToolCallDelta{{
		Index: index, ID: c.ID, Type: "function", Function: c.Function,
	}}}, nil)
}

// Finish 是带 finish_reason 的收尾块。
func (s Stream) Finish(reason string) Chunk {
	return s.chunk(Delta{}, &reason)
}

// Usage 是只含用量的块（choices 为空数组）。
func (s Stream) Usage(u *Usage) Chunk {
	return Chunk{ID: s.ID, Object: "chat.completion.chunk", Created: s.Created, Model: s.Model, Choices: []ChunkChoice{}, Usage: u}
}

// WriteSSE 把 v 编码成一条 SSE 事件 `data: <JSON>\n\n`。
func WriteSSE(w io.Writer, v any) error {
	var buf bytes.Buffer
	buf.WriteString("data: ")
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	// Encode 已写了一个换行，再补一个结束事件。
	buf.WriteByte('\n')
	_, err := w.Write(buf.Bytes())
	return err
}

// WriteDone 写流的结束标记 `data: [DONE]`。
func WriteDone(w io.Writer) error {
	_, err := io.WriteString(w, "data: [DONE]\n\n")
	return err
}

// ErrorBody 是 OpenAI 形的错误正文 `{"error": {...}}`：非流式时是 HTTP 响应体，流式开始后是一条 SSE 事件。
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail 是错误详情。
type ErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}
