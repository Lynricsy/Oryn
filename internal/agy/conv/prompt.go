package conv

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// 文案。英文：它们是给模型看的提示词。

// BridgePreamble 是桥接前言三句：宿主拥有对话与工具；说明里叫 X 的工具就是 mcp_oryn_X，不在直接声明里的经 call_tool 调用；
// 看到历史重放块就从最新输入接着做，不重复已完成的调用。
var BridgePreamble = strings.Join([]string{
	"The host application owns this conversation, its tools and their permissions; use only the tools it provides.",
	"A tool named `X` in the instructions below is the tool `" + ToolPrefix + "X`; when `" + ToolPrefix + "X` is absent from your direct tool declarations, invoke it through `" +
		ToolPrefix + CallToolName + "` with `{\"name\":\"X\",\"arguments\":{...}}`.",
	"When a <conversation-checkpoint> block replays earlier history, continue from the newest input after it without repeating completed tool calls.",
}, "\n")

// NoToolsResult 是 tool_choice 为 none 时模型仍调工具，MCP 桥直接回的错误结果。
const NoToolsResult = "Tool calls are not allowed for this request. Answer directly without calling any tool."

// lateResultText 照 Core 的 late-tool-result.md。
const lateResultText = "The previous turn was cancelled before the tool transport deadline while the host continued running `%s`. That execution has now finished. This is its actual result; do not repeat the completed call."

// ToolChoiceNote 是 tool_choice 要求调用工具时追加在输入末尾的一句（ACP 没有对应的开关，尽力而为）；auto 返回空串。
func ToolChoiceNote(mode, name string) string {
	switch mode {
	case ToolChoiceRequired:
		return "Call at least one tool in your reply to this message."
	case ToolChoiceFunction:
		return fmt.Sprintf("Call the tool `%s%s` in your reply to this message.", ToolPrefix, name)
	case ToolChoiceNone:
		return "Do not call any tool for this message; answer directly."
	}
	return ""
}

// SystemInstructions 组装系统块的正文：桥接前言、系统提示词、<tool_contracts>（不含外层包装，不改写）。
func SystemInstructions(system, contracts string) string {
	parts := []string{BridgePreamble}
	if s := strings.TrimSpace(system); s != "" {
		parts = append(parts, system)
	}
	if c := strings.TrimSpace(contracts); c != "" {
		parts = append(parts, "<tool_contracts>\nFull specifications of host tools whose declarations were compacted or that are reachable only through `"+
			ToolPrefix+CallToolName+"`:\n\n"+c+"\n</tool_contracts>")
	}
	return strings.Join(parts, "\n\n")
}

// Shaper 把文本改写成送进 agy 的样子：系统块全量改写，其余只应用 scope=all 的规则，再消解斜杠命令。零值不改任何东西。
type Shaper struct {
	Cloak *Cloaker
	Slash *Slash
}

// System 改写系统块。
func (s Shaper) System(text string) string { return s.Slash.Defuse(s.Cloak.System(text)) }

// User 改写用户轮次、历史与送进 prompt 的工具结果。
func (s Shaper) User(text string) string { return s.Slash.Defuse(s.Cloak.User(text)) }

// Text 是改写过的一个文本块（上层发通知、工具增量等自己组装的输入用）。
func (s Shaper) Text(text string) Block { return TextBlock(s.User(text)) }

// userBlocks 改写一组块里的文本块，图片原样。
func (s Shaper) userBlocks(blocks []Block) []Block {
	out := make([]Block, len(blocks))
	for i, b := range blocks {
		if b.Type == BlockText {
			b.Text = s.User(b.Text)
		}
		out[i] = b
	}
	return out
}

// Input 把尾部输入（user 消息）转成 prompt 块，多条之间空一行。
func (s Shaper) Input(msgs []Message) []Block {
	var out []Block
	for i, m := range msgs {
		if i > 0 {
			out = append(out, TextBlock("\n\n"))
		}
		out = append(out, s.userBlocks(m.Content.Blocks())...)
	}
	return mergeText(out)
}

// LateResults 是脱钩后另起一轮的 prompt：每条迟到结果一段 Core 的迟到文案与 <tool_result>，再接尾部输入。
// 结果正文超过 SteerResultBytes 时按头尾收敛。
func (s Shaper) LateResults(results []Message, names map[string]string, input []Message) []Block {
	var out []Block
	for _, m := range results {
		name := names[m.ToolCallID]
		out = append(out, TextBlock(fmt.Sprintf(lateResultText, name)+"\n"+resultOpen(m.ToolCallID, name)+"\n"))
		out = append(out, s.boundedResult(m)...)
		out = append(out, TextBlock("\n</tool_result>\n"))
	}
	if len(input) > 0 {
		out = append(out, s.Input(input)...)
	}
	return mergeText(out)
}

// boundedResult 是改写并收敛过的工具结果正文块。
func (s Shaper) boundedResult(m Message) []Block {
	blocks := s.userBlocks(m.Content.Blocks())
	for i, b := range blocks {
		if b.Type == BlockText && len(b.Text) > SteerResultBytes {
			blocks[i].Text = BoundHeadTail(b.Text, SteerResultBytes)
		}
	}
	return blocks
}

// steer 是作为 steering 送进本轮的工具结果：<tool_result> 包住文本与图片（照 Core 的 tool-result-images.md）。文本已改写过，这里只消解斜杠命令。
func (s Shaper) steer(id, name string, text, images []Block) []Block {
	out := []Block{TextBlock(resultOpen(id, name) + "\n")}
	for _, b := range text {
		out = append(out, TextBlock(s.Slash.Defuse(b.Text)))
	}
	out = append(out, images...)
	out = append(out, TextBlock("\n</tool_result>"))
	return mergeText(out)
}

func resultOpen(id, name string) string {
	return fmt.Sprintf("<tool_result id=%s name=%s>", quoteAttr(id), quoteAttr(name))
}

// resultReference 是放行 MCP 调用时的引用句（照 Core 的 tool-result-image-reference.md）。
func resultReference(id, name string, images bool) string {
	what := "Full output"
	if images {
		what = "Images"
	}
	return fmt.Sprintf("[%s delivered in the matching %s prompt block]", what, resultOpen(id, name))
}

// quoteAttr 按 JSON 字符串的写法加引号（Core 用 JSON.stringify）。
func quoteAttr(s string) string {
	var b strings.Builder
	writeJSONString(&b, s)
	return b.String()
}

// mergeText 合并相邻的文本块，去掉空文本块。
func mergeText(blocks []Block) []Block {
	out := blocks[:0:0]
	for _, b := range blocks {
		if b.Type == BlockText {
			if b.Text == "" {
				continue
			}
			if n := len(out); n > 0 && out[n-1].Type == BlockText {
				out[n-1].Text += b.Text
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// ---- 工具集 ----

// ToolSet 是会话知道的工具集（计划默认 12）：会话建立时公布当时的工具集与 call_tool；之后新增的工具在下一条输入前插一段增量通知，
// 经 call_tool 调用；移除的工具通知后拒绝。
type ToolSet struct {
	// Advertised 是会话建立时直接公布的工具 → 声明摘要（不含 call_tool 与预算外的工具）。
	Advertised map[string]string `json:"advertised"`
	// Known 是会话当前知道、可以调用的工具 → 声明摘要。
	Known map[string]string `json:"known"`
}

// NewToolSet 记下会话建立时的工具集；deferred 是 CompactTools 放不进预算、只经 call_tool 可达的工具。
func NewToolSet(tools []Tool, deferred []string) *ToolSet {
	skip := make(map[string]bool, len(deferred))
	for _, n := range deferred {
		skip[n] = true
	}
	ts := &ToolSet{Advertised: map[string]string{}, Known: map[string]string{}}
	for _, t := range tools {
		d := toolDigest(t)
		ts.Known[t.Function.Name] = d
		if !skip[t.Function.Name] {
			ts.Advertised[t.Function.Name] = d
		}
	}
	return ts
}

// Delta 比较这次请求的工具与会话已知的，返回增量通知（没变化时为空串）与新的工具集（t 不变）。
func (t *ToolSet) Delta(tools []Tool) (string, *ToolSet) {
	next := &ToolSet{Advertised: t.Advertised, Known: make(map[string]string, len(tools))}
	var lines []string
	active := make(map[string]bool, len(tools))
	for _, tool := range tools {
		name := tool.Function.Name
		active[name] = true
		d := toolDigest(tool)
		next.Known[name] = d
		old, known := t.Known[name]
		switch {
		case known && old == d:
		case t.Advertised[name] == d:
			lines = append(lines, fmt.Sprintf("[tool restored: %s%s]", ToolPrefix, name))
		default:
			decl, _ := json.Marshal(struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			}{name, tool.Function.Description, paramsOrEmpty(tool.Function.Parameters)})
			verb := "available"
			if known {
				verb = "updated"
			}
			lines = append(lines, fmt.Sprintf("[tool %s via %s%s with {\"name\":%s,\"arguments\":{...}}]: %s",
				verb, ToolPrefix, CallToolName, quoteAttr(name), decl))
		}
	}
	var disabled []string
	for name := range t.Known {
		if !active[name] {
			disabled = append(disabled, name)
		}
	}
	slices.Sort(disabled) // map 的遍历无序，排序让通知稳定
	for _, name := range disabled {
		lines = append(lines, fmt.Sprintf("[tool disabled: %s]", name))
	}
	if len(lines) == 0 {
		return "", next
	}
	return "<host_tool_update>\n" + strings.Join(lines, "\n") + "\n</host_tool_update>", next
}

// Allows 报告 name 是否是会话当前可以调用的工具（经 call_tool 或直接）。
func (t *ToolSet) Allows(name string) bool {
	_, ok := t.Known[name]
	return ok
}

// Direct 报告 name 能否经 mcp_oryn_<name> 直接调用：会话建立时公布过且现在仍可用。
func (t *ToolSet) Direct(name string) bool {
	_, adv := t.Advertised[name]
	return adv && t.Allows(name)
}

func toolDigest(t Tool) string {
	h := sha256.New()
	writeField(h, t.Function.Name)
	writeField(h, t.Function.Description)
	writeField(h, CanonicalJSON(string(t.Function.Parameters)))
	return hex.EncodeToString(h.Sum(nil))
}

func paramsOrEmpty(p json.RawMessage) json.RawMessage {
	if t := strings.TrimSpace(string(p)); t == "" || t == "null" {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return p
}
