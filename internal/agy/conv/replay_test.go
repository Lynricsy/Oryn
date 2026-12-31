package conv

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// joinText 拼起一组块的文本（图片记为 [IMG]）。
func joinText(blocks []Block) string {
	var b strings.Builder
	for _, x := range blocks {
		if x.Type == BlockImage {
			b.WriteString("[IMG]")
			continue
		}
		b.WriteString(x.Text)
	}
	return b.String()
}

func TestBuildFirstPromptLayout(t *testing.T) {
	t.Parallel()
	msgs := []Message{
		sysMsg("You are omp's trusted coding assistant.\nUse /plan wisely."),
		userMsg("check foo"),
		{Role: RoleAssistant, Content: TextContent("looking"), ReasoningContent: "SECRET-THOUGHT",
			ToolCalls: []ToolCall{call("call_1", "read", `{"path": "foo"}`)}},
		toolMsg("call_1", "file body"),
		asstMsg("done"),
		userMsg("next step"),
	}
	cloak, err := NewCloaker(nil)
	require.NoError(t, err)
	fp, err := BuildFirstPrompt(msgs, PromptOptions{Shaper: Shaper{Cloak: cloak, Slash: NewSlash(nil)}, Contracts: "### mcp_oryn_big\n\nfull text"})
	require.NoError(t, err)
	require.Len(t, fp.Chunks, 1)
	assert.Empty(t, fp.Append)
	text := joinText(fp.Chunks[0])

	order := []string{
		"<external_system_instructions>\n" + BridgePreamble,
		"You are omp's coding assistant.",
		"Use /\u2060plan wisely.",
		"<tool_contracts>",
		"</external_system_instructions>",
		"<conversation-checkpoint>",
		"<user>\ncheck foo\n</user>",
		"<assistant>\nlooking\n<tool_call id=\"call_1\" name=\"read\">{\"path\":\"foo\"}</tool_call>\n</assistant>",
		"<tool_result id=\"call_1\" name=\"read\">\nfile body\n</tool_result>",
		"<assistant>\ndone\n</assistant>",
		"</conversation-checkpoint>",
		"next step",
	}
	at := 0
	for _, s := range order {
		i := strings.Index(text[at:], s)
		require.GreaterOrEqual(t, i, 0, "缺少或顺序不对：%q", s)
		at += i + len(s)
	}
	assert.True(t, strings.HasSuffix(text, "next step"))
	assert.NotContains(t, text, "SECRET-THOUGHT", "重放不带思考")
	assert.NotContains(t, text, "trusted")

	// append 放置：系统块进 Append，prompt 里没有外层包装。
	fp, err = BuildFirstPrompt(msgs, PromptOptions{Placement: agyapi.PlacementAppend})
	require.NoError(t, err)
	assert.Contains(t, fp.Append, BridgePreamble)
	assert.Contains(t, fp.Append, "trusted", "没有 Cloaker 时不改写")
	assert.NotContains(t, joinText(fp.Chunks[0]), "external_system_instructions")

	// 历史以工具结果结尾、没有新输入：提示模型接着做。
	fp, err = BuildFirstPrompt(msgs[:4], PromptOptions{})
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(joinText(fp.Chunks[0]), continueNote))

	// 只有系统与输入：没有重放块。
	fp, err = BuildFirstPrompt(msgs[:2], PromptOptions{})
	require.NoError(t, err)
	assert.NotContains(t, joinText(fp.Chunks[0]), checkpointOpen)
}

func TestBuildFirstPromptChunks(t *testing.T) {
	t.Parallel()
	msgs := []Message{sysMsg("sys")}
	for i := range 40 {
		msgs = append(msgs, userMsg(strings.Repeat("问题", 100)+string(rune('a'+i%26))), asstMsg(strings.Repeat("答\n", 120)))
	}
	img := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,AAEC"}}
	msgs = append(msgs, Message{Role: RoleUser, Content: PartsContent(ContentPart{Type: "text", Text: "final"}, img)})

	whole, err := BuildFirstPrompt(msgs, PromptOptions{ChunkBytes: 1 << 30})
	require.NoError(t, err)
	require.Len(t, whole.Chunks, 1)

	const limit = 4096
	fp, err := BuildFirstPrompt(msgs, PromptOptions{ChunkBytes: limit})
	require.NoError(t, err)
	require.Greater(t, len(fp.Chunks), 5)
	var rebuilt strings.Builder
	for i, c := range fp.Chunks {
		text := joinText(c)
		assert.LessOrEqual(t, TextBytes(c), limit, "第 %d 块", i)
		assert.True(t, utf8.ValidString(text))
		for _, b := range c {
			assert.True(t, b.Type != BlockText || utf8.ValidString(b.Text), "块内文本不切断码点")
		}
		if i > 0 {
			require.True(t, strings.HasPrefix(text, chunkContinued))
			text = strings.TrimPrefix(text, chunkContinued)
		}
		if i < len(fp.Chunks)-1 {
			require.True(t, strings.HasSuffix(text, chunkContinues))
			text = strings.TrimSuffix(text, chunkContinues)
		}
		rebuilt.WriteString(text)
	}
	assert.Equal(t, joinText(whole.Chunks[0]), rebuilt.String(), "去掉接续标记后与不分块的内容一致")
	last := fp.Chunks[len(fp.Chunks)-1]
	assert.Equal(t, BlockImage, last[len(last)-1].Type, "图片留在原位")
}

func TestHistorySeedBudget(t *testing.T) {
	t.Parallel()
	large := strings.Repeat("x", 6*PromptChunkBytes+1)
	_, err := BuildFirstPrompt([]Message{userMsg(large), asstMsg("done"), userMsg("next")}, PromptOptions{})
	limit, ok := err.(Classified)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "context_length_exceeded", limit.Code)
	// 限制只算旧记录，不因本次用户发来同样多的内容就要求压缩。
	fp, err := BuildFirstPrompt([]Message{userMsg("first"), asstMsg("done"), userMsg(large)}, PromptOptions{})
	require.NoError(t, err)
	assert.Contains(t, joinText(fp.Chunks[0]), "first")
}

func TestBuildFirstPromptBudget(t *testing.T) {
	t.Parallel()
	msgs := []Message{sysMsg("sys"), userMsg("FIRST-" + strings.Repeat("a", 2000))}
	for i := range 10 {
		id := "c" + string(rune('0'+i))
		msgs = append(msgs, asstMsg("", call(id, "read", `{}`)), toolMsg(id, strings.Repeat("r", 2000)))
	}
	msgs = append(msgs, asstMsg("LAST-ANSWER"), userMsg("now"))

	full, err := BuildFirstPrompt(msgs, PromptOptions{})
	require.NoError(t, err)
	assert.Zero(t, full.Dropped)
	size := TextBytes(full.Chunks[0])

	fp, err := BuildFirstPrompt(msgs, PromptOptions{BudgetBytes: size - 3000})
	require.NoError(t, err)
	require.Positive(t, fp.Dropped)
	text := joinText(fp.Chunks[0])
	assert.NotContains(t, text, "FIRST-", "最早的历史被丢掉")
	assert.Contains(t, text, "LAST-ANSWER")
	assert.Contains(t, text, "earlier messages")
	assert.Contains(t, text, "did not fit the context budget")
	// 留下的历史不以孤立的工具结果开头。
	rest := text[strings.Index(text, checkpointOpen)+len(checkpointOpen):]
	rest = rest[strings.Index(rest, "\n<")+1:]
	assert.True(t, strings.HasPrefix(rest, "<assistant>") || strings.HasPrefix(rest, "<user>"), rest[:20])
	assert.LessOrEqual(t, TextBytes(fp.Chunks[0]), size-3000)

	// 系统块与输入本身就放不下。
	_, err = BuildFirstPrompt(msgs, PromptOptions{BudgetBytes: 100})
	c, ok := err.(Classified)
	require.True(t, ok, "%v", err)
	assert.Equal(t, KindContext, c.Kind)
	assert.Equal(t, "context_length_exceeded", c.Code)
}

func TestLateResultsAndInput(t *testing.T) {
	t.Parallel()
	s := Shaper{Slash: NewSlash(nil)}
	img := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/jpeg;base64,/9j/"}}
	results := []Message{
		toolMsg("c1", "built ok /plan"),
		{Role: RoleTool, ToolCallID: "c2", Content: PartsContent(ContentPart{Type: "text", Text: "shot"}, img)},
	}
	blocks := s.LateResults(results, map[string]string{"c1": "bash", "c2": "screenshot"}, []Message{userMsg("thanks")})
	text := joinText(blocks)
	assert.Contains(t, text, "continued running `bash`. That execution has now finished.")
	assert.Contains(t, text, "<tool_result id=\"c1\" name=\"bash\">\nbuilt ok /\u2060plan\n</tool_result>")
	assert.Contains(t, text, "<tool_result id=\"c2\" name=\"screenshot\">\nshot[IMG]\n</tool_result>")
	assert.True(t, strings.HasSuffix(text, "thanks"))

	in := s.Input([]Message{userMsg("a"), userMsg("b")})
	assert.Equal(t, []Block{TextBlock("a\n\nb")}, in)
}

func TestToolSetDelta(t *testing.T) {
	t.Parallel()
	tool := func(name, desc string) Tool {
		return Tool{Type: "function", Function: FunctionDecl{Name: name, Description: desc, Parameters: []byte(`{"type":"object"}`)}}
	}
	ts := NewToolSet([]Tool{tool("read", "r"), tool("grep", "g"), tool("huge", "h")}, []string{"huge"})
	assert.True(t, ts.Direct("read"))
	assert.False(t, ts.Direct("huge"))
	assert.True(t, ts.Allows("huge"))

	notice, same := ts.Delta([]Tool{tool("read", "r"), tool("grep", "g"), tool("huge", "h")})
	assert.Empty(t, notice)
	assert.Equal(t, ts.Known, same.Known)

	notice, next := ts.Delta([]Tool{tool("read", "r2"), tool("todo", "t")})
	assert.Contains(t, notice, "<host_tool_update>")
	assert.Contains(t, notice, `[tool updated via mcp_oryn_call_tool with {"name":"read","arguments":{...}}]: {"name":"read","description":"r2"`)
	assert.Contains(t, notice, `[tool available via mcp_oryn_call_tool with {"name":"todo"`)
	assert.Contains(t, notice, "[tool disabled: grep]\n[tool disabled: huge]")
	assert.False(t, next.Allows("grep"))
	assert.False(t, next.Direct("grep"))
	assert.True(t, next.Allows("todo"))
	assert.False(t, next.Direct("todo"))
	assert.True(t, ts.Allows("grep"), "原工具集不变")

	notice, back := next.Delta([]Tool{tool("read", "r"), tool("grep", "g"), tool("todo", "t")})
	assert.Contains(t, notice, "[tool restored: mcp_oryn_read]")
	assert.Contains(t, notice, "[tool restored: mcp_oryn_grep]")
	assert.True(t, back.Direct("grep"))
}

func TestToolChoice(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string][2]string{
		``:           {ToolChoiceAuto, ""},
		`"auto"`:     {ToolChoiceAuto, ""},
		`"none"`:     {ToolChoiceNone, ""},
		`"required"`: {ToolChoiceRequired, ""},
		`{"type":"function","function":{"name":"read"}}`: {ToolChoiceFunction, "read"},
		`{"type":"weird"}`: {ToolChoiceAuto, ""},
	} {
		mode, name := ParseToolChoice([]byte(raw))
		assert.Equal(t, want, [2]string{mode, name}, raw)
	}
	assert.Contains(t, ToolChoiceNote(ToolChoiceFunction, "read"), "`mcp_oryn_read`")
	assert.Empty(t, ToolChoiceNote(ToolChoiceAuto, ""))
}
