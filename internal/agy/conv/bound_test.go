package conv

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBoundHeadTail(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "short", BoundHeadTail("short", 100))

	// 一整行多字节文本：按码点截，头尾都是原文的前后缀。
	cjk := strings.Repeat("汉字😀", 2000)
	for _, limit := range []int{200, 201, 202, 203, 1000, 9600} {
		got := BoundHeadTail(cjk, limit)
		assert.LessOrEqual(t, len(got), limit, limit)
		assert.True(t, utf8.ValidString(got), limit)
		head, tail, ok := strings.Cut(got, "\n[... ")
		require.True(t, ok, limit)
		tail = tail[strings.Index(tail, "...]\n")+len("...]\n"):]
		assert.True(t, strings.HasPrefix(cjk, head), limit)
		assert.True(t, strings.HasSuffix(cjk, tail), limit)
		assert.Greater(t, len(head), len(tail), "头多尾少")
		assert.Contains(t, got, fmt.Sprintf("%d bytes", len(cjk)-len(head)-len(tail)))
	}

	// 多行：按行留头尾，注明省略的行数。
	var lines []string
	for i := range 1000 {
		lines = append(lines, fmt.Sprintf("line %04d", i))
	}
	text := strings.Join(lines, "\n")
	got := BoundHeadTail(text, 1000)
	assert.LessOrEqual(t, len(got), 1000)
	assert.True(t, strings.HasPrefix(got, "line 0000\nline 0001\n"))
	assert.True(t, strings.HasSuffix(got, "line 0998\nline 0999"))
	kept := strings.Count(got, "line ")
	assert.Contains(t, got, fmt.Sprintf("(%d lines) omitted", 1000-kept))
}

func TestDeliverResult(t *testing.T) {
	t.Parallel()
	s := Shaper{Slash: NewSlash(nil)}
	img := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,AAEC"}}

	d := s.DeliverResult(toolMsg("c1", "small /plan"), "bash")
	assert.Equal(t, []Block{TextBlock("small /plan")}, d.MCP, "MCP 结果不消解斜杠命令")
	assert.Empty(t, d.Steer)

	mid := strings.Repeat("m", DirectResultBytes+1) + " /plan"
	d = s.DeliverResult(toolMsg("c1", mid), "bash")
	assert.Equal(t, []Block{TextBlock(`[Full output delivered in the matching <tool_result id="c1" name="bash"> prompt block]`)}, d.MCP)
	assert.Equal(t, `<tool_result id="c1" name="bash">`+"\n"+strings.Repeat("m", DirectResultBytes+1)+" /\u2060plan\n</tool_result>", joinText(d.Steer))
	assert.Zero(t, d.Omitted)

	huge := strings.Repeat("h\n", SteerResultBytes)
	d = s.DeliverResult(toolMsg("c1", huge), "bash")
	assert.Positive(t, d.Omitted)
	assert.LessOrEqual(t, len(joinText(d.Steer)), SteerResultBytes+100)
	assert.Contains(t, joinText(d.Steer), "omitted")

	d = s.DeliverResult(Message{Role: RoleTool, ToolCallID: "c2", Content: PartsContent(ContentPart{Type: "text", Text: "see"}, img)}, "shot")
	assert.Equal(t, "see", d.MCP[0].Text)
	assert.Equal(t, `[Images delivered in the matching <tool_result id="c2" name="shot"> prompt block]`, d.MCP[1].Text)
	require.Len(t, d.Steer, 3)
	assert.Equal(t, Block{Type: BlockImage, MimeType: "image/png", Data: "AAEC"}, d.Steer[1])
}

// bigTool 是说明很长的工具：工具说明 2,000 字，每个参数说明 300 字，另有一个名叫 description 的参数。
func bigTool(name string) Tool {
	long := strings.Repeat("Explain the parameter in detail. ", 10)
	params := fmt.Sprintf(`{"type":"object","properties":{
		"path":{"type":"string","description":%q},
		"mode":{"type":"string","enum":["a","b"],"description":%q},
		"description":{"type":"string","description":%q},
		"nested":{"type":"object","properties":{"deep":{"type":"integer","description":%q}}}
	},"required":["path","description"]}`, long, long, long, long)
	return Tool{Type: "function", Function: FunctionDecl{Name: name, Description: strings.Repeat("Does many things. ", 110), Parameters: json.RawMessage(params)}}
}

func TestCompactTools(t *testing.T) {
	t.Parallel()
	small := Tool{Type: "function", Function: FunctionDecl{Name: "ls", Description: "List.", Parameters: json.RawMessage(`{"type":"object","properties":{"p":{"type":"string"}}}`)}}
	ct := CompactTools([]Tool{small, bigTool("edit"), {Type: "function", Function: FunctionDecl{Name: "noargs"}}})
	require.Len(t, ct.Tools, 4)
	assert.Equal(t, CallToolName, ct.Tools[0].Name)
	for _, tl := range ct.Tools {
		assert.Equal(t, true, tl.Meta["antigravity/alwaysLoad"], tl.Name)
		assert.LessOrEqual(t, toolBytes(tl), MaxEagerToolBytes, tl.Name)
		assert.True(t, json.Valid(tl.InputSchema), tl.Name)
	}
	assert.Equal(t, "List.", ct.Tools[1].Description, "小工具不动")
	assert.JSONEq(t, `{"type":"object","properties":{}}`, string(ct.Tools[3].InputSchema))

	var schema map[string]any
	require.NoError(t, json.Unmarshal(ct.Tools[2].InputSchema, &schema))
	props := schema["properties"].(map[string]any)
	assert.ElementsMatch(t, []any{"path", "description"}, schema["required"])
	assert.Contains(t, props, "description", "名叫 description 的参数保留")
	assert.Equal(t, []any{"a", "b"}, props["mode"].(map[string]any)["enum"])
	assert.Contains(t, props["nested"].(map[string]any)["properties"], "deep")
	assert.Contains(t, ct.Contracts, "### mcp_oryn_edit\n\nDoes many things.")
	assert.Contains(t, ct.Contracts, "- `path`: Explain the parameter")
	assert.NotContains(t, ct.Contracts, "mcp_oryn_ls")
	assert.Empty(t, ct.Deferred)

	// 预算：每个大工具压缩后约 200 token，装不下的排在后面的只经 call_tool 可达。
	var many []Tool
	for i := range 150 {
		many = append(many, bigTool(fmt.Sprintf("t%d", i)))
	}
	ct = CompactTools(many)
	require.NotEmpty(t, ct.Deferred)
	used := 0
	for _, tl := range ct.Tools {
		used += toolTokens(tl)
	}
	assert.LessOrEqual(t, used, ToolTokenBudget)
	assert.Equal(t, len(many), len(ct.Tools)-1+len(ct.Deferred))
	assert.Equal(t, "t149", ct.Deferred[len(ct.Deferred)-1])
	assert.Equal(t, many[len(ct.Tools)-1].Function.Name, ct.Deferred[0], "按请求顺序装，先装不下的是排在后面的")
	assert.Contains(t, ct.Contracts, `### t149 (not declared directly: call mcp_oryn_call_tool with {"name":"t149","arguments":{...}})`)
	assert.Contains(t, ct.Contracts, `Parameters (JSON Schema): {"type":"object"`)
}
