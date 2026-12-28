// Package conv 是 Antigravity 网关（M50）的纯逻辑：OpenAI Chat Completions 的线上类型、会话账本与续接规划（PlanTurn）、
// 历史重放与首条 prompt 的布局、提示词改写（cloak）、斜杠命令消解、工具结果收敛与 schema 压缩、agy 通知与错误的分类、
// 模型元数据。不起 goroutine、不碰网络与进程，只依赖标准库与 agyapi；状态机与 HTTP 端点在上层 internal/agy。
package conv

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	Type       string      `json:"type"` // text / image_url / input_audio / video_url / file；其它类型由上层拒绝
	Text       string      `json:"text,omitempty"`
	ImageURL   *ImageURL   `json:"image_url,omitempty"`
	InputAudio *InputAudio `json:"input_audio,omitempty"`
	VideoURL   *VideoURL   `json:"video_url,omitempty"`
	File       *FileData   `json:"file,omitempty"`
}

// InputAudio 是内嵌音频：Data 是裸 base64，Format 是 wav 或 mp3。
type InputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

// VideoURL 是视频地址；只接受 data URL（omp 对 Chat Completions 的扩展）。
type VideoURL struct {
	URL string `json:"url"`
}

// FileData 是内嵌文件；只接受 PDF 的 data URL。FileID 指向 OpenAI 的文件存储，网关取不到。
type FileData struct {
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`
	Filename string `json:"filename,omitempty"`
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

// maxImageRef 是以文字引用图片地址时的长度上限：更长的多半是没认出来的内嵌数据，不能写进正文。
const maxImageRef = 4 << 10

// Blocks 把正文转成 prompt 内容块：文本段一块一段，data URL 图片转成图片块，其它地址的图片以文字引用；音频、视频与 PDF 转成
// 媒体块，送不了的换成说明文字（不带原始数据）。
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
			url := p.ImageURL.URL
			if b, ok := imageBlock(url); ok {
				out = append(out, b)
			} else if len(url) > maxImageRef || hasPrefixFold(url, "data:") {
				out = append(out, TextBlock("[image omitted: invalid embedded data]"))
			} else {
				out = append(out, TextBlock("[image: "+url+"]"))
			}
		case PartAudio, PartVideo, PartFile:
			b, err := p.MediaBlock()
			if err != nil {
				b = TextBlock("[attachment omitted: invalid embedded data]")
			}
			out = append(out, b)
		}
	}
	return out
}

// imageBlock 解析图片的 data URL。
func imageBlock(url string) (Block, bool) {
	mime, data, ok := cutDataURL(url)
	if !ok || !hasPrefixFold(mime, "image/") {
		return Block{}, false
	}
	return Block{Type: BlockImage, MimeType: mime, Data: data}, true
}

// cutDataURL 拆开 base64 的 data URL（data:<mime>;base64,<数据>）；不检查数据。
func cutDataURL(url string) (mime, data string, ok bool) {
	rest, ok := strings.CutPrefix(url, "data:")
	if !ok {
		return "", "", false
	}
	meta, data, ok := strings.Cut(rest, ",")
	if !ok {
		return "", "", false
	}
	mime, ok = strings.CutSuffix(meta, ";base64")
	return mime, data, ok && mime != ""
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// 媒体段的类型。
const (
	PartAudio = "input_audio"
	PartVideo = "video_url"
	PartFile  = "file"
)

// 媒体段不合协议时的错误。文案会回给客户端，不带请求里的任何内容。
var (
	ErrMediaMissing   = errors.New("缺少内嵌的媒体数据")
	ErrMediaRemote    = errors.New("只接受内嵌的 base64 data URL，不拉取远端地址或 file_id")
	ErrMediaFormat    = errors.New("不支持的媒体格式：音频只接受 wav / mp3，视频只接受 data URL 形式的 MP4 / WebM，文件只接受 PDF")
	ErrMediaMalformed = errors.New("媒体数据不是合法的 base64")
)

// MediaBlock 解析一个媒体段。不合协议时返回上面的错误之一；合乎协议但 agy 读不了的（视频是别的封装、内容与声明的格式不符）
// 返回说明文字块：omp 每轮都重发历史，为一个坏附件拒绝整个请求会让会话再也走不下去。
// base64 只检查开头（认封装用），完整检查由上层在收到请求时做一次。
func (p ContentPart) MediaBlock() (Block, error) {
	var b Block
	var kind string
	switch p.Type {
	case PartAudio:
		if p.InputAudio == nil {
			return Block{}, ErrMediaMissing
		}
		kind = "audio"
		b = Block{Type: BlockAudio, Data: p.InputAudio.Data}
		switch p.InputAudio.Format {
		case "wav":
			b.MimeType = "audio/wav"
		case "mp3":
			b.MimeType = "audio/mpeg"
		default:
			return Block{}, ErrMediaFormat
		}
	case PartVideo:
		if p.VideoURL == nil || p.VideoURL.URL == "" {
			return Block{}, ErrMediaMissing
		}
		kind = "video"
		mime, data, err := embeddedMedia(p.VideoURL.URL)
		if err != nil {
			return Block{}, err
		}
		if !strings.HasPrefix(mime, "video/") {
			return Block{}, ErrMediaFormat
		}
		if mime != "video/mp4" && mime != "video/webm" { // omp 会原样发 video/quicktime
			return TextBlock("[video attachment omitted: only MP4 and WebM are supported]"), nil
		}
		b = Block{Type: BlockVideo, MimeType: mime, Data: data}
	case PartFile:
		if p.File == nil || p.File.FileData == "" {
			if p.File != nil && p.File.FileID != "" {
				return Block{}, ErrMediaRemote
			}
			return Block{}, ErrMediaMissing
		}
		kind = "PDF"
		mime, data, err := embeddedMedia(p.File.FileData)
		if err != nil {
			return Block{}, err
		}
		if mime != "application/pdf" {
			return Block{}, ErrMediaFormat
		}
		b = Block{Type: BlockFile, MimeType: mime, Data: data}
	default:
		return Block{}, ErrMediaFormat
	}
	if b.Data == "" {
		return Block{}, ErrMediaMissing
	}
	head, err := base64.StdEncoding.DecodeString(b.Data[:min(len(b.Data), mediaHeadChars)])
	if err != nil {
		return Block{}, ErrMediaMalformed
	}
	if !matchesContainer(b.MimeType, head) {
		return TextBlock("[" + kind + " attachment omitted: its content does not match the declared format]"), nil
	}
	return b, nil
}

// embeddedMedia 拆开媒体的 data URL：MIME 归一成小写、去掉参数。
func embeddedMedia(url string) (mime, data string, err error) {
	mime, data, ok := cutDataURL(url)
	if !ok {
		if hasPrefixFold(url, "data:") {
			return "", "", ErrMediaMalformed
		}
		return "", "", ErrMediaRemote
	}
	mime, _, _ = strings.Cut(mime, ";")
	return strings.ToLower(strings.TrimSpace(mime)), data, nil
}

// mediaHeadChars 是认封装时解码的 base64 字符数（4 的倍数）：PDF 的文件头允许出现在前 1024 字节内。
const mediaHeadChars = 1376

// matchesContainer 按文件头核对封装。
func matchesContainer(mime string, head []byte) bool {
	switch mime {
	case "audio/wav":
		return len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE"
	case "audio/mpeg":
		return bytes.HasPrefix(head, []byte("ID3")) || len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0
	case "video/mp4":
		return len(head) >= 8 && string(head[4:8]) == "ftyp"
	case "video/webm":
		return bytes.HasPrefix(head, []byte{0x1A, 0x45, 0xDF, 0xA3})
	case "application/pdf":
		return bytes.Contains(head, []byte("%PDF-"))
	}
	return false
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
	BlockAudio = "audio"
	BlockVideo = "video"
	BlockFile  = "file" // PDF
)

// Block 是送进 agy 的 prompt 内容块的中性表示（上层转成 ACP 的 ContentBlock）。
type Block struct {
	Type     string // Block* 之一
	Text     string
	MimeType string
	Data     string // 图片与媒体的 base64
}

// IsMedia 报告 b 是不是音频、视频或 PDF（图片不算：它一直原样送，不受模型与握手能力限制）。
func (b Block) IsMedia() bool {
	return b.Type == BlockAudio || b.Type == BlockVideo || b.Type == BlockFile
}

// MediaDigest 是媒体块 base64 文本的 SHA-256。分段喂给哈希，不为几十 MB 的数据另做一份拷贝。
func (b Block) MediaDigest() [sha256.Size]byte {
	h := sha256.New()
	buf := make([]byte, 32<<10)
	for rest := b.Data; rest != ""; {
		n := copy(buf, rest)
		h.Write(buf[:n])
		rest = rest[n:]
	}
	return [sha256.Size]byte(h.Sum(nil))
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
