package acp

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// ProtocolVersion 是本客户端支持的 ACP 主版本。
const ProtocolVersion = 1

// JSON-RPC 与 ACP 的错误码。
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
	// CodeAuthRequired 是 ACP 的 auth_required：agent 没有可用凭据。
	CodeAuthRequired = -32000
)

// StopReason 的取值。
const (
	StopEndTurn         = "end_turn"
	StopMaxTokens       = "max_tokens"
	StopMaxTurnRequests = "max_turn_requests"
	StopRefusal         = "refusal"
	StopCancelled       = "cancelled"
)

// SessionUpdate.Kind 的取值（上层只认这几种，其余原样保留在 Raw 里）。
const (
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateAgentThoughtChunk = "agent_thought_chunk"
	UpdateUserMessageChunk  = "user_message_chunk"
	UpdateToolCall          = "tool_call"
	UpdateToolCallUpdate    = "tool_call_update"
	UpdateUsage             = "usage_update"
	UpdateConfigOption      = "config_option_update"
	UpdateAvailableCommands = "available_commands_update"
)

// PermissionOption.Kind 的取值。
const (
	PermissionAllowOnce    = "allow_once"
	PermissionAllowAlways  = "allow_always"
	PermissionRejectOnce   = "reject_once"
	PermissionRejectAlways = "reject_always"
)

// 权限请求的结果。
const (
	OutcomeSelected  = "selected"
	OutcomeCancelled = "cancelled"
)

// 会话配置项的 id（agy 只有这两项）。
const (
	ConfigModel        = "model"
	ConfigThoughtLevel = "thought_level"
)

// Meta 是 ACP 保留的 `_meta` 扩展字段。
type Meta = map[string]any

// Implementation 是 clientInfo / agentInfo。
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// FileSystemCapability 声明客户端能否替 agent 读写文件（Oryn 一律不能）。
type FileSystemCapability struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

// ClientCapabilities 是客户端能力。
type ClientCapabilities struct {
	FS       FileSystemCapability `json:"fs"`
	Terminal bool                 `json:"terminal"`
	Meta     Meta                 `json:"_meta,omitempty"`
}

// InitializeRequest 是 initialize 的参数。
type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
	Meta               Meta               `json:"_meta,omitempty"`
}

// PromptCapabilities 是 agent 在 prompt 里接受的块类型。
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// McpCapabilities 是 agent 支持的 MCP 传输。
type McpCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

// Capability 是「有这个能力」的空对象形；nil 表示没有。
type Capability struct {
	Meta Meta `json:"_meta,omitempty"`
}

// SessionCapabilities 是会话相关的可选能力。
type SessionCapabilities struct {
	Close  *Capability `json:"close,omitempty"`
	Resume *Capability `json:"resume,omitempty"`
	List   *Capability `json:"list,omitempty"`
}

// AgentCapabilities 是 agent 能力。
type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities"`
	McpCapabilities     McpCapabilities     `json:"mcpCapabilities"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
	Meta                Meta                `json:"_meta,omitempty"`
}

// AuthMethod 是 agent 声明的一种认证方式。
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// InitializeResponse 是 initialize 的结果。
type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod      `json:"authMethods,omitempty"`
	Meta              Meta              `json:"_meta,omitempty"`
}

// HTTPHeader 是 MCP 服务器请求头。
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// McpServer 是 session/new 等方法里的 MCP 服务器（只用 HTTP 形）。
type McpServer struct {
	Type    string       `json:"type"`
	Name    string       `json:"name"`
	URL     string       `json:"url"`
	Headers []HTTPHeader `json:"headers"`
}

// HTTPServer 构造一个 HTTP 形的 MCP 服务器。
func HTTPServer(name, url string, headers ...HTTPHeader) McpServer {
	if headers == nil {
		headers = []HTTPHeader{}
	}
	return McpServer{Type: "http", Name: name, URL: url, Headers: headers}
}

// NewSessionRequest 是 session/new 的参数。
type NewSessionRequest struct {
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
	Meta       Meta        `json:"_meta,omitempty"`
}

// ConfigOptionValue 是选择型配置项的一个可选值。分组形状解析时被拍平，Group 记所属组 id。
type ConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

// ConfigOption 是一个会话配置项（agy 的 model、thought_level）。
// CurrentValue 对布尔型是 "true" / "false"。
type ConfigOption struct {
	ID           string              `json:"id"`
	Name         string              `json:"name,omitempty"`
	Description  string              `json:"description,omitempty"`
	Category     string              `json:"category,omitempty"`
	Type         string              `json:"type,omitempty"`
	CurrentValue string              `json:"currentValue,omitempty"`
	Options      []ConfigOptionValue `json:"options,omitempty"`
	Meta         Meta                `json:"_meta,omitempty"`
}

// UnmarshalJSON 认选项的平铺与分组两种形状，以及字符串与布尔两种当前值。
func (o *ConfigOption) UnmarshalJSON(data []byte) error {
	var aux struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Description  string          `json:"description"`
		Category     string          `json:"category"`
		Type         string          `json:"type"`
		CurrentValue json.RawMessage `json:"currentValue"`
		Options      json.RawMessage `json:"options"`
		Meta         Meta            `json:"_meta"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*o = ConfigOption{ID: aux.ID, Name: aux.Name, Description: aux.Description, Category: aux.Category, Type: aux.Type, Meta: aux.Meta}
	if cv := bytes.TrimSpace(aux.CurrentValue); len(cv) > 0 && !bytes.Equal(cv, []byte("null")) {
		var s string
		var b bool
		switch {
		case json.Unmarshal(cv, &s) == nil:
			o.CurrentValue = s
		case json.Unmarshal(cv, &b) == nil:
			o.CurrentValue = strconv.FormatBool(b)
		default:
			o.CurrentValue = string(cv)
		}
	}
	if len(aux.Options) == 0 || bytes.Equal(bytes.TrimSpace(aux.Options), []byte("null")) {
		return nil
	}
	var items []struct {
		Value       *string             `json:"value"`
		Name        string              `json:"name"`
		Description string              `json:"description"`
		Group       string              `json:"group"`
		Options     []ConfigOptionValue `json:"options"`
	}
	if err := json.Unmarshal(aux.Options, &items); err != nil {
		return err
	}
	for _, it := range items {
		if it.Value != nil {
			o.Options = append(o.Options, ConfigOptionValue{Value: *it.Value, Name: it.Name, Description: it.Description})
			continue
		}
		for _, v := range it.Options {
			v.Group = it.Group
			o.Options = append(o.Options, v)
		}
	}
	return nil
}

// Values 返回全部可选值。
func (o ConfigOption) Values() []string {
	out := make([]string, len(o.Options))
	for i, v := range o.Options {
		out[i] = v.Value
	}
	return out
}

// FindOption 按 id 找配置项，找不到再按 category 找；都没有返回 nil。
func FindOption(opts []ConfigOption, id string) *ConfigOption {
	for i := range opts {
		if opts[i].ID == id {
			return &opts[i]
		}
	}
	for i := range opts {
		if opts[i].Category == id {
			return &opts[i]
		}
	}
	return nil
}

// SessionModel 是 agy 在会话结果里附带的模型清单（不稳定扩展，含每个档位后缀的变体）。
type SessionModel struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// SessionModels 是 `models` 字段。
type SessionModels struct {
	AvailableModels []SessionModel `json:"availableModels,omitempty"`
	CurrentModelID  string         `json:"currentModelId,omitempty"`
}

// NewSessionResponse 是 session/new 的结果。
type NewSessionResponse struct {
	SessionID     string          `json:"sessionId"`
	ConfigOptions []ConfigOption  `json:"configOptions,omitempty"`
	Modes         json.RawMessage `json:"modes,omitempty"`
	Models        *SessionModels  `json:"models,omitempty"`
	Meta          Meta            `json:"_meta,omitempty"`
}

// ResumeSessionRequest 是 session/resume 的参数（不重放历史）。
type ResumeSessionRequest struct {
	SessionID  string      `json:"sessionId"`
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
	Meta       Meta        `json:"_meta,omitempty"`
}

// ResumeSessionResponse 是 session/resume 的结果。
type ResumeSessionResponse struct {
	ConfigOptions []ConfigOption  `json:"configOptions,omitempty"`
	Modes         json.RawMessage `json:"modes,omitempty"`
	Models        *SessionModels  `json:"models,omitempty"`
	Meta          Meta            `json:"_meta,omitempty"`
}

// LoadSessionRequest 是 session/load 的参数（agent 用 session/update 把历史流式发回）。
type LoadSessionRequest struct {
	SessionID  string      `json:"sessionId"`
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
	Meta       Meta        `json:"_meta,omitempty"`
}

// LoadSessionResponse 是 session/load 的结果。
type LoadSessionResponse = ResumeSessionResponse

// EmbeddedResource 是 resource 块里的资源：Blob 非空时是二进制形，否则是文本形。
type EmbeddedResource struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// MarshalJSON 按文本 / 二进制形输出必填字段。
func (r EmbeddedResource) MarshalJSON() ([]byte, error) {
	m := map[string]any{"uri": r.URI}
	if r.MimeType != "" {
		m["mimeType"] = r.MimeType
	}
	if r.Blob != "" {
		m["blob"] = r.Blob
	} else {
		m["text"] = r.Text
	}
	return json.Marshal(m)
}

// ContentBlock 是 ACP 内容块（text / image / audio / resource_link / resource）的扁平形。
type ContentBlock struct {
	Type        string            `json:"type"`
	Text        string            `json:"text,omitempty"`
	Data        string            `json:"data,omitempty"`
	MimeType    string            `json:"mimeType,omitempty"`
	URI         string            `json:"uri,omitempty"`
	Name        string            `json:"name,omitempty"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Size        *int64            `json:"size,omitempty"`
	Resource    *EmbeddedResource `json:"resource,omitempty"`
	Annotations json.RawMessage   `json:"annotations,omitempty"`
	Meta        Meta              `json:"_meta,omitempty"`
}

// TextBlock 构造文本块。
func TextBlock(text string) ContentBlock { return ContentBlock{Type: "text", Text: text} }

// ImageBlock 构造图片块（data 是 base64）。
func ImageBlock(mimeType, data string) ContentBlock {
	return ContentBlock{Type: "image", MimeType: mimeType, Data: data}
}

// AudioBlock 构造音频块（data 是 base64）；要求 promptCapabilities.audio。
func AudioBlock(mimeType, data string) ContentBlock {
	return ContentBlock{Type: "audio", MimeType: mimeType, Data: data}
}

// BlobBlock 构造内嵌二进制资源块（blob 是 base64）；要求 promptCapabilities.embeddedContext。
func BlobBlock(uri, mimeType, blob string) ContentBlock {
	return ContentBlock{Type: "resource", Resource: &EmbeddedResource{URI: uri, MimeType: mimeType, Blob: blob}}
}

// MarshalJSON 按块类型输出必填字段（例如空文本也要有 "text": ""）。
func (b ContentBlock) MarshalJSON() ([]byte, error) {
	m := map[string]any{"type": b.Type}
	opt := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	switch b.Type {
	case "text":
		m["text"] = b.Text
	case "image", "audio":
		m["data"] = b.Data
		m["mimeType"] = b.MimeType
		opt("uri", b.URI)
	case "resource_link":
		m["uri"] = b.URI
		m["name"] = b.Name
		opt("mimeType", b.MimeType)
		opt("title", b.Title)
		opt("description", b.Description)
		if b.Size != nil {
			m["size"] = *b.Size
		}
	case "resource":
		if b.Resource != nil {
			m["resource"] = b.Resource
		} else {
			m["resource"] = EmbeddedResource{}
		}
	default:
		opt("text", b.Text)
		opt("data", b.Data)
		opt("mimeType", b.MimeType)
		opt("uri", b.URI)
	}
	if len(b.Annotations) > 0 {
		m["annotations"] = b.Annotations
	}
	if len(b.Meta) > 0 {
		m["_meta"] = b.Meta
	}
	return json.Marshal(m)
}

// PromptRequest 是 session/prompt 的参数。回合进行中再发一次是 steering。
type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
	Meta      Meta           `json:"_meta,omitempty"`
}

// Usage 是 session/prompt 结果里的本回合用量（agy 的扩展，字段可能缺）。
type Usage struct {
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	CachedReadTokens  int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64 `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int64 `json:"thoughtTokens,omitempty"`
	TotalTokens       int64 `json:"totalTokens,omitempty"`
}

// PromptResponse 是 session/prompt 的结果。
type PromptResponse struct {
	StopReason string `json:"stopReason"`
	Usage      *Usage `json:"usage,omitempty"`
	Meta       Meta   `json:"_meta,omitempty"`
}

// SetConfigOptionRequest 是 session/set_config_option 的参数（取值 id 形）。
type SetConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
	Meta      Meta   `json:"_meta,omitempty"`
}

// SetConfigOptionResponse 是 session/set_config_option 的结果：全部配置项的最新值。
type SetConfigOptionResponse struct {
	ConfigOptions []ConfigOption `json:"configOptions"`
	Meta          Meta           `json:"_meta,omitempty"`
}

// Cost 是 usage_update 里的累计费用。
type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// AvailableCommand 是 agent 的一个斜杠命令。
type AvailableCommand struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Input       json.RawMessage `json:"input,omitempty"`
}

// SessionUpdate 是 session/update 的载荷，按判别字段 `sessionUpdate` 解析成扁平结构。
// Content 只在 *_chunk 类型上有值；工具调用的内容数组原样放在 ToolContent。Raw 是整条载荷。
type SessionUpdate struct {
	Kind              string
	Content           *ContentBlock
	MessageID         string
	ToolCallID        string
	Name              string
	Title             string
	ToolKind          string
	Status            string
	ToolContent       json.RawMessage
	Locations         json.RawMessage
	RawInput          json.RawMessage
	RawOutput         json.RawMessage
	Used              int64
	Size              int64
	Cost              *Cost
	ConfigOptions     []ConfigOption
	AvailableCommands []AvailableCommand
	Meta              Meta
	Raw               json.RawMessage
}

// UnmarshalJSON 按 sessionUpdate 判别解析。
func (u *SessionUpdate) UnmarshalJSON(data []byte) error {
	var aux struct {
		Kind              string             `json:"sessionUpdate"`
		Content           json.RawMessage    `json:"content"`
		MessageID         string             `json:"messageId"`
		ToolCallID        string             `json:"toolCallId"`
		Name              string             `json:"name"`
		Title             string             `json:"title"`
		ToolKind          string             `json:"kind"`
		Status            string             `json:"status"`
		Locations         json.RawMessage    `json:"locations"`
		RawInput          json.RawMessage    `json:"rawInput"`
		RawOutput         json.RawMessage    `json:"rawOutput"`
		Used              int64              `json:"used"`
		Size              int64              `json:"size"`
		Cost              *Cost              `json:"cost"`
		ConfigOptions     []ConfigOption     `json:"configOptions"`
		AvailableCommands []AvailableCommand `json:"availableCommands"`
		Meta              Meta               `json:"_meta"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*u = SessionUpdate{
		Kind: aux.Kind, MessageID: aux.MessageID, ToolCallID: aux.ToolCallID, Name: aux.Name, Title: aux.Title,
		ToolKind: aux.ToolKind, Status: aux.Status, Locations: aux.Locations, RawInput: aux.RawInput,
		RawOutput: aux.RawOutput, Used: aux.Used, Size: aux.Size, Cost: aux.Cost, ConfigOptions: aux.ConfigOptions,
		AvailableCommands: aux.AvailableCommands, Meta: aux.Meta, Raw: append(json.RawMessage(nil), data...),
	}
	if c := bytes.TrimSpace(aux.Content); len(c) > 0 && !bytes.Equal(c, []byte("null")) {
		if c[0] == '{' {
			var b ContentBlock
			if err := json.Unmarshal(c, &b); err != nil {
				return err
			}
			u.Content = &b
		} else {
			u.ToolContent = aux.Content
		}
	}
	return nil
}

// MarshalJSON 输出原始载荷（只在 Raw 为空时按字段重建最小形）。
func (u SessionUpdate) MarshalJSON() ([]byte, error) {
	if len(u.Raw) > 0 {
		return u.Raw, nil
	}
	m := map[string]any{"sessionUpdate": u.Kind}
	if u.Content != nil {
		m["content"] = u.Content
	}
	if u.ToolCallID != "" {
		m["toolCallId"] = u.ToolCallID
	}
	if u.Title != "" {
		m["title"] = u.Title
	}
	if u.Status != "" {
		m["status"] = u.Status
	}
	return json.Marshal(m)
}

// SessionNotification 是 session/update 通知。
type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
	Meta      Meta          `json:"_meta,omitempty"`
}

// ToolCallUpdate 是权限请求里描述的工具调用。
type ToolCallUpdate struct {
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name,omitempty"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Meta       Meta            `json:"_meta,omitempty"`
}

// PermissionOption 是权限请求的一个选项。
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// RequestPermissionRequest 是对端发来的 session/request_permission。
type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallUpdate     `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
	Meta      Meta               `json:"_meta,omitempty"`
}

// OptionOf 返回第一个给定种类的选项 id。
func (r RequestPermissionRequest) OptionOf(kind string) (string, bool) {
	for _, o := range r.Options {
		if o.Kind == kind {
			return o.OptionID, true
		}
	}
	return "", false
}

// PermissionOutcome 是权限请求的结果。
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// RequestPermissionResponse 是 session/request_permission 的应答。
type RequestPermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
	Meta    Meta              `json:"_meta,omitempty"`
}

// Selected 构造「选中某个选项」的应答。
func Selected(optionID string) RequestPermissionResponse {
	return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: OutcomeSelected, OptionID: optionID}}
}

// Cancelled 构造「已取消」的应答。
func Cancelled() RequestPermissionResponse {
	return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: OutcomeCancelled}}
}

// Reject 按请求给出的选项拒绝一次：有 reject_once 选它，否则 reject_always，都没有回已取消。
func Reject(req RequestPermissionRequest) RequestPermissionResponse {
	for _, kind := range []string{PermissionRejectOnce, PermissionRejectAlways} {
		if id, ok := req.OptionOf(kind); ok {
			return Selected(id)
		}
	}
	return Cancelled()
}

// AllowOnce 按请求给出的选项放行一次：只认 allow_once，没有就回已取消（绝不选 allow_always）。
func AllowOnce(req RequestPermissionRequest) RequestPermissionResponse {
	if id, ok := req.OptionOf(PermissionAllowOnce); ok {
		return Selected(id)
	}
	return Cancelled()
}
