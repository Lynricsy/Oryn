package conv

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// 工具结果的三档（计划默认 16）。agy 在 MCP 结果约 10,240 字节处截掉中段（dsh 的实测），所以直接返回的上限留了余量。
const (
	// DirectResultBytes 以内的文本直接作为 MCP 结果。
	DirectResultBytes = 9_600
	// SteerResultBytes 以内的文本先作为 steering 的 session/prompt 送进本轮，MCP 结果只给一句引用。
	SteerResultBytes = 100 << 10
)

// headShare 是收敛时留给开头的比例，其余给结尾。
const headShare = 0.7

// BoundHeadTail 把 text 收敛到 limit 字节以内：按行留开头约 70%、结尾约 30%，中间换成一行说明省略了多少字节与行。
// 单行超过它那份时按码点边界截，不切断 UTF-8。text 不超过 limit 时原样返回。
func BoundHeadTail(text string, limit int) string {
	total := len(text)
	if total <= limit {
		return text
	}
	// 说明行按最宽的数字预留。
	space := limit - len(omission(total, total))
	if space <= 0 {
		return utf8Head(omission(total, strings.Count(text, "\n")+1), limit)
	}
	headBudget := int(float64(space) * headShare)
	tailBudget := space - headBudget
	lines := strings.SplitAfter(text, "\n")

	headCount, headBytes := 0, 0
	for headCount < len(lines) && headBytes+len(lines[headCount]) <= headBudget {
		headBytes += len(lines[headCount])
		headCount++
	}
	tailCount, tailBytes := 0, 0
	for tailCount < len(lines)-headCount && tailBytes+len(lines[len(lines)-1-tailCount]) <= tailBudget {
		tailBytes += len(lines[len(lines)-1-tailCount])
		tailCount++
	}
	var head, tail string
	partial := 0
	if headCount > 0 {
		head = strings.Join(lines[:headCount], "")
	} else {
		head = utf8Head(lines[0], headBudget)
		partial++
	}
	if tailCount > 0 {
		tail = strings.Join(lines[len(lines)-tailCount:], "")
	} else if rest := len(lines) - headCount - partial; rest > 0 {
		tail = utf8Tail(lines[len(lines)-1], tailBudget)
		partial++
	} else {
		// 只有一行且被截了头：尾巴取同一行的末尾。
		tail = utf8Tail(lines[0][len(head):], tailBudget)
	}
	omittedLines := max(len(lines)-headCount-tailCount-partial, 0)
	return head + omission(total-len(head)-len(tail), omittedLines) + tail
}

func omission(bytes, lines int) string {
	return fmt.Sprintf("\n[... %d bytes (%d lines) omitted ...]\n", bytes, lines)
}

// utf8Head 返回 s 不超过 n 字节、不切断码点的最长前缀。
func utf8Head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// utf8Tail 返回 s 不超过 n 字节、不切断码点的最长后缀。
func utf8Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// ---- 工具 schema 压缩 ----

// 工具 schema 的约束（计划默认 17）。
const (
	// MaxEagerToolBytes 是单个工具声明的上限：超过约 1,500 字节的工具被 agy 改成按需加载，模型用不到（dsh 的实测）。
	MaxEagerToolBytes = 1_350
	// ToolTokenBudget 是全部工具声明的 token 预算：agy 的工具定制预算约 20,000 token，超出时整件丢工具（Magpie tool-budget.mjs）。
	ToolTokenBudget = 18_000
)

// MCP 工具的命名：服务器名 oryn，模型看到的工具名是 mcp_oryn_<原名>；分发工具 call_tool。
const (
	MCPServerName = "oryn"
	ToolPrefix    = "mcp_oryn_"
	CallToolName  = "call_tool"
)

// MCPTool 是经 MCP tools/list 公布的一个工具（中性表示，上层转成 mcpbridge.Tool）。
type MCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]any  `json:"_meta,omitempty"`
}

// alwaysLoad 是每个工具都带的 _meta：不带时较大的工具被 agy 改成按需加载（Magpie README）。
func alwaysLoad() map[string]any { return map[string]any{"antigravity/alwaysLoad": true} }

// CallTool 是分发工具：直接声明里没有的工具（预算外的、会话中途新增的）经它调用。
func CallTool() MCPTool {
	return MCPTool{
		Name:        CallToolName,
		Description: "Invoke any host tool by exact name when " + ToolPrefix + "<name> is absent from your direct tool declarations.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Exact host tool name without the ` +
			ToolPrefix + ` prefix."},"arguments":{"type":"object","description":"Arguments object matching that tool's schema."}},"required":["name"]}`),
		Meta: alwaysLoad(),
	}
}

// CompactedTools 是 CompactTools 的结果。
type CompactedTools struct {
	// Tools 是要公布的工具（call_tool 在最前），每个带 alwaysLoad。
	Tools []MCPTool
	// Contracts 是 <tool_contracts> 的正文：被压缩过的工具的完整说明，以及只经 call_tool 可达的工具的完整声明。空 = 都没有。
	Contracts string
	// Deferred 是放不进预算、只经 call_tool 可达的工具名（按请求顺序）。
	Deferred []string
}

// CompactTools 把请求里的工具转成 MCP 声明：单个超过 MaxEagerToolBytes 时先裁嵌套 description、再裁工具 description
// （参数名、类型、required、enum 一概不动）；按请求顺序装进 ToolTokenBudget（token 按 UTF-8 字节 / 3 向上取整估算，与 agy 一致），
// 放不下的不公布，只经 call_tool 可达。
func CompactTools(tools []Tool) CompactedTools {
	var out CompactedTools
	call := CallTool()
	out.Tools = append(out.Tools, call)
	used := toolTokens(call)
	var contracts []string
	for _, t := range tools {
		full := mcpToolOf(t)
		compact, trimmed := compactTool(full)
		cost := toolTokens(compact)
		if used+cost > ToolTokenBudget {
			out.Deferred = append(out.Deferred, full.Name)
			contracts = append(contracts, deferredContract(t))
			continue
		}
		used += cost
		out.Tools = append(out.Tools, compact)
		if trimmed {
			contracts = append(contracts, fullContract(t))
		}
	}
	out.Contracts = strings.Join(contracts, "\n\n")
	return out
}

func mcpToolOf(t Tool) MCPTool {
	return MCPTool{Name: t.Function.Name, Description: t.Function.Description, InputSchema: paramsOrEmpty(t.Function.Parameters), Meta: alwaysLoad()}
}

// toolBytes 是一个工具声明的线上字节数（不含 _meta）。
func toolBytes(t MCPTool) int {
	b, _ := json.Marshal(struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}{t.Name, t.Description, t.InputSchema})
	return len(b)
}

func toolTokens(t MCPTool) int { return (toolBytes(t) + 2) / 3 }

// compactTool 依次尝试：嵌套 description 缩到 90 字 → 去掉嵌套 description → 工具 description 缩到 220 字 → 140 字 → 去掉；
// 第一个不超过 MaxEagerToolBytes 的就用。都不行时用最后一档（schema 结构本身就超了）。
func compactTool(t MCPTool) (MCPTool, bool) {
	if toolBytes(t) <= MaxEagerToolBytes {
		return t, false
	}
	var schema any
	if json.Unmarshal(t.InputSchema, &schema) != nil {
		schema = nil
	}
	steps := []struct{ nested, desc int }{{90, -1}, {0, -1}, {0, 220}, {0, 140}, {0, 0}}
	var c MCPTool
	for _, st := range steps {
		c = MCPTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, Meta: t.Meta}
		if schema != nil {
			b, err := json.Marshal(compactSchema(schema, st.nested))
			if err == nil {
				c.InputSchema = b
			}
		}
		if st.desc >= 0 {
			c.Description = shortenText(t.Description, st.desc)
		}
		if toolBytes(c) <= MaxEagerToolBytes {
			break
		}
	}
	return c, true
}

// compactSchema 把 schema 里的 description 缩到 maxRunes 个字符（0 = 去掉）；properties 下的键是参数名，不当关键字看。
func compactSchema(v any, maxRunes int) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = compactSchema(e, maxRunes)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			switch {
			case k == "description":
				if s, ok := e.(string); ok {
					if maxRunes > 0 {
						out[k] = shortenText(s, maxRunes)
					}
					continue
				}
				out[k] = compactSchema(e, maxRunes)
			case k == "properties":
				props, ok := e.(map[string]any)
				if !ok {
					out[k] = compactSchema(e, maxRunes)
					continue
				}
				np := make(map[string]any, len(props))
				for name, p := range props {
					np[name] = compactSchema(p, maxRunes)
				}
				out[k] = np
			default:
				out[k] = compactSchema(e, maxRunes)
			}
		}
		return out
	}
	return v
}

// shortenText 把空白归一并缩到 maxRunes 个字符：首句够长又放得下就只留首句，否则截断加省略号。0 = 空串。
func shortenText(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	clean := strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(clean) <= maxRunes {
		return clean
	}
	if end := strings.Index(clean, ". "); end >= 32 && utf8.RuneCountInString(clean[:end+1]) <= maxRunes {
		return clean[:end+1]
	}
	r := []rune(clean)
	return strings.TrimRight(string(r[:maxRunes-1]), " ") + "…"
}

// fullContract 是被压缩过的工具的完整说明：描述与各参数的说明。
func fullContract(t Tool) string {
	var b strings.Builder
	b.WriteString("### " + ToolPrefix + t.Function.Name)
	if d := strings.TrimSpace(t.Function.Description); d != "" {
		b.WriteString("\n\n" + d)
	}
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if json.Unmarshal(t.Function.Parameters, &schema) == nil && len(schema.Properties) > 0 {
		names := make([]string, 0, len(schema.Properties))
		for n := range schema.Properties {
			names = append(names, n)
		}
		slices.Sort(names)
		var params []string
		for _, n := range names {
			if d := strings.TrimSpace(schema.Properties[n].Description); d != "" {
				params = append(params, fmt.Sprintf("- `%s`: %s", n, d))
			}
		}
		if len(params) > 0 {
			b.WriteString("\n\nParameters:\n" + strings.Join(params, "\n"))
		}
	}
	return b.String()
}

// deferredContract 是只经 call_tool 可达的工具的完整声明。
func deferredContract(t Tool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### %s (not declared directly: call %s%s with {\"name\":%q,\"arguments\":{...}})", t.Function.Name, ToolPrefix, CallToolName, t.Function.Name)
	if d := strings.TrimSpace(t.Function.Description); d != "" {
		b.WriteString("\n\n" + d)
	}
	b.WriteString("\n\nParameters (JSON Schema): " + strings.TrimSpace(string(paramsOrEmpty(t.Function.Parameters))))
	return b.String()
}

// ---- 工具结果的投递 ----

// ResultDelivery 是一条工具结果的投递方式。
type ResultDelivery struct {
	// MCP 是作为 MCP tools/call 结果返回的内容（文本块）。
	MCP []Block
	// Steer 非空时先作为 steering 的 session/prompt 送进本轮（已含 <tool_result> 包装），再放行 MCP 调用。
	Steer []Block
	// Omitted 是因超过 SteerResultBytes 截掉的字节数。
	Omitted int
}

// DeliverResult 按三档决定工具结果怎么送（计划默认 16）：不超过 DirectResultBytes 的文本直接作为 MCP 结果；
// 更大的（到 SteerResultBytes）作为 steering 送进本轮，MCP 结果只给一句引用；再大的先按头 70% 尾 30% 收敛到 SteerResultBytes 再 steer。
// 结果里的图片与媒体一律走 steering（agy 把 MCP 结果里的图片转存成模型看不到的文件）。
func (s Shaper) DeliverResult(m Message, toolName string) ResultDelivery {
	var text strings.Builder
	var attachments []Block
	what := "Images"
	for _, b := range m.Content.Blocks() {
		if b.Type != BlockText {
			attachments = append(attachments, b)
			if b.IsMedia() {
				what = "Attachments"
			}
			continue
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(b.Text)
	}
	body := s.Cloak.User(text.String())
	var d ResultDelivery
	switch {
	case len(body) <= DirectResultBytes && len(attachments) == 0:
		d.MCP = []Block{TextBlock(body)}
		return d
	case len(body) <= DirectResultBytes:
		d.MCP = []Block{TextBlock(body), TextBlock(resultReference(m.ToolCallID, toolName, what))}
		d.Steer = s.steer(m.ToolCallID, toolName, nil, attachments)
		return d
	}
	if len(body) > SteerResultBytes {
		bounded := BoundHeadTail(body, SteerResultBytes)
		d.Omitted = len(body) - len(bounded)
		body = bounded
	}
	d.MCP = []Block{TextBlock(resultReference(m.ToolCallID, toolName, "Full output"))}
	d.Steer = s.steer(m.ToolCallID, toolName, []Block{TextBlock(body)}, attachments)
	return d
}
