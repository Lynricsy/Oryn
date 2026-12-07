package conv

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sysMsg(s string) Message  { return Message{Role: RoleSystem, Content: TextContent(s)} }
func userMsg(s string) Message { return Message{Role: RoleUser, Content: TextContent(s)} }
func toolMsg(id, s string) Message {
	return Message{Role: RoleTool, ToolCallID: id, Content: TextContent(s)}
}
func asstMsg(text string, calls ...ToolCall) Message {
	return Message{Role: RoleAssistant, Content: TextContent(text), ToolCalls: calls}
}
func call(id, name, args string) ToolCall {
	return ToolCall{ID: id, Type: "function", Function: FunctionCall{Name: name, Arguments: args}}
}

// 一个已完成的回合：读文件，再回答。
func finishedTurn() []Message {
	return []Message{
		sysMsg("system prompt"),
		userMsg("check foo"),
		asstMsg("", call("call_1", "read", `{"path": "foo", "limit": 10.0}`)),
		toolMsg("call_1", strings.Repeat("x", 200)),
		asstMsg("done "),
	}
}

func TestPlanTurn(t *testing.T) {
	t.Parallel()
	turn := finishedTurn()
	ledger := EntriesOf(turn)
	// 挂起中：assistant 发出了两个并行调用。
	parked := []Message{sysMsg("s"), userMsg("go"), asstMsg("", call("c1", "read", `{}`), call("c2", "grep", `{"q":"x"}`))}
	parkedLedger := EntriesOf(parked)

	with := func(base []Message, more ...Message) []Message {
		return append(append([]Message(nil), base...), more...)
	}
	replace := func(base []Message, i int, m Message) []Message {
		out := with(base)
		out[i] = m
		return out
	}

	tests := []struct {
		name    string
		in      PlanInput
		kind    PlanKind
		mode    ContinueMode
		reason  string
		resume  bool
		results []string
		input   []string
	}{
		{name: "前缀续接", in: PlanInput{Ledger: ledger, State: StateIdle, Messages: with(turn, userMsg("next"))},
			kind: PlanContinue, mode: ModePrompt, input: []string{"next"}},
		{name: "已回收的会话先 resume", in: PlanInput{Ledger: ledger, State: StateClosed, Messages: with(turn, userMsg("next"))},
			kind: PlanContinue, mode: ModePrompt, resume: true, input: []string{"next"}},
		{name: "裁剪过的工具结果不算分叉",
			in:   PlanInput{Ledger: ledger, State: StateIdle, Messages: with(replace(turn, 3, toolMsg("call_1", "[elided]")), userMsg("next"))},
			kind: PlanContinue, mode: ModePrompt, input: []string{"next"}},
		{name: "别的调用的工具结果算分叉",
			in:   PlanInput{Ledger: ledger, State: StateIdle, Messages: with(replace(turn, 3, toolMsg("call_9", "[elided]")), userMsg("next"))},
			kind: PlanRebuild, reason: ReasonDiverged},
		{name: "assistant 参数被重新序列化仍匹配",
			in: PlanInput{Ledger: ledger, State: StateIdle, Messages: with(
				replace(turn, 2, asstMsg("", call("call_1", "read", `{"limit":10,"path":"\u0066oo"}`))), userMsg("next"))},
			kind: PlanContinue, mode: ModePrompt, input: []string{"next"}},
		{name: "思考不同不算分叉",
			in: PlanInput{Ledger: ledger, State: StateIdle, Messages: with(
				replace(turn, 4, Message{Role: RoleAssistant, Content: TextContent("done "), ReasoningContent: "hmm"}), userMsg("next"))},
			kind: PlanContinue, mode: ModePrompt, input: []string{"next"}},
		{name: "assistant 正文变了算分叉（尾部空白也比）",
			in:   PlanInput{Ledger: ledger, State: StateIdle, Messages: with(replace(turn, 4, asstMsg("done")), userMsg("next"))},
			kind: PlanRebuild, reason: ReasonDiverged},
		{name: "参数值变了算分叉",
			in: PlanInput{Ledger: ledger, State: StateIdle, Messages: with(
				replace(turn, 2, asstMsg("", call("call_1", "read", `{"path":"bar","limit":10}`))), userMsg("next"))},
			kind: PlanRebuild, reason: ReasonDiverged},
		{name: "压缩后历史变短",
			in:   PlanInput{Ledger: ledger, State: StateIdle, Messages: []Message{sysMsg("system prompt"), userMsg("summary of earlier work"), userMsg("next")}},
			kind: PlanRebuild, reason: ReasonDiverged},
		{name: "system 变了", in: PlanInput{Ledger: ledger, State: StateIdle, Messages: with(replace(turn, 0, sysMsg("system prompt v2")), userMsg("next"))},
			kind: PlanRebuild, reason: ReasonDiverged},
		{name: "没有新内容", in: PlanInput{Ledger: ledger, State: StateIdle, Messages: turn},
			kind: PlanRebuild, reason: ReasonNothingNew},
		{name: "没有会话", in: PlanInput{State: StateNone, Messages: with(turn, userMsg("next"))},
			kind: PlanRebuild, reason: ReasonNoSession},
		{name: "idle 时尾部有 assistant", in: PlanInput{Ledger: ledger[:2], State: StateIdle, Messages: with(turn, userMsg("next"))},
			kind: PlanRebuild, reason: ReasonUnexpected},
		{name: "挂起：结果覆盖全部调用（顺序不同）后跟输入",
			in:   PlanInput{Ledger: parkedLedger, State: StateParked, Pending: []string{"c1", "c2"}, Messages: with(parked, toolMsg("c2", "B"), toolMsg("c1", "A"), userMsg("also"))},
			kind: PlanContinue, mode: ModeRelease, results: []string{"A", "B"}, input: []string{"also"}},
		{name: "挂起：只覆盖一部分调用",
			in:   PlanInput{Ledger: parkedLedger, State: StateParked, Pending: []string{"c1", "c2"}, Messages: with(parked, toolMsg("c1", "A"), userMsg("also"))},
			kind: PlanRebuild, reason: ReasonPartialResult},
		{name: "挂起：多出不认识的结果",
			in:   PlanInput{Ledger: parkedLedger, State: StateParked, Pending: []string{"c1"}, Messages: with(parked, toolMsg("c1", "A"), toolMsg("c2", "B"))},
			kind: PlanRebuild, reason: ReasonPartialResult},
		{name: "挂起：同一调用两条结果",
			in:   PlanInput{Ledger: parkedLedger, State: StateParked, Pending: []string{"c1", "c2"}, Messages: with(parked, toolMsg("c1", "A"), toolMsg("c1", "A"))},
			kind: PlanRebuild, reason: ReasonPartialResult},
		{name: "脱钩：迟到结果另起一轮",
			in:   PlanInput{Ledger: parkedLedger, State: StateDetached, Pending: []string{"c1", "c2"}, Messages: with(parked, toolMsg("c1", "A"), toolMsg("c2", "B"))},
			kind: PlanContinue, mode: ModeLate, results: []string{"A", "B"}},
		{name: "脱钩：没有结果只有输入",
			in:   PlanInput{Ledger: parkedLedger, State: StateDetached, Pending: []string{"c1", "c2"}, Messages: with(parked, userMsg("hello?"))},
			kind: PlanRebuild, reason: ReasonPartialResult},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := PlanTurn(tc.in)
			require.Equal(t, tc.kind, p.Kind, p.Reason)
			if tc.kind == PlanRebuild {
				assert.Equal(t, tc.reason, p.Reason)
				return
			}
			assert.Equal(t, tc.mode, p.Mode)
			assert.Equal(t, tc.resume, p.Resume)
			assert.Equal(t, len(tc.in.Ledger), p.From)
			var results, input []string
			for _, m := range p.Results {
				results = append(results, m.Content.PlainText())
			}
			for _, m := range p.Input {
				input = append(input, m.Content.PlainText())
			}
			assert.Equal(t, tc.results, results)
			assert.Equal(t, tc.input, input)
		})
	}
}

func TestEntryDigests(t *testing.T) {
	t.Parallel()
	png1 := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,AAEC"}}
	png2 := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,AAED"}}
	text := ContentPart{Type: "text", Text: "look"}
	// 字符串形与单个文本段相同。
	assert.Equal(t, EntryOf(userMsg("look")), EntryOf(Message{Role: RoleUser, Content: PartsContent(text)}))
	// 图片比字节。
	assert.NotEqual(t, EntryOf(Message{Role: RoleUser, Content: PartsContent(text, png1)}),
		EntryOf(Message{Role: RoleUser, Content: PartsContent(text, png2)}))
	// 不同角色同内容不相等。
	assert.NotEqual(t, EntryOf(userMsg("x")), EntryOf(sysMsg("x")))
	assert.Equal(t, Entry{Role: RoleTool, ToolCallID: "c1"}, EntryOf(toolMsg("c1", "anything")))
}

func TestCanonicalJSON(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`{"b": 1.0, "a": ["\u00e9", "\/x", true, null]}`: `{"a":["é","/x",true,null],"b":1}`,
		``:            `{}`,
		`  `:          `{}`,
		`not json`:    `not json`,
		`{"a":1} x`:   `{"a":1} x`,
		`{"h":"<&>"}`: `{"h":"<&>"}`,
	} {
		assert.Equal(t, want, CanonicalJSON(in), in)
	}
}

func TestLedgerFile(t *testing.T) {
	t.Parallel()
	l := Ledger{Meta: LedgerMeta{Key: "k", OrbID: "orb", SessionID: "s1", Model: "m"}, Entries: EntriesOf(finishedTurn()[:2])}
	var buf bytes.Buffer
	_, err := l.WriteTo(&buf)
	require.NoError(t, err)
	more := EntriesOf(finishedTurn()[2:])
	require.NoError(t, AppendEntries(&buf, more))
	meta := l.Meta
	meta.Pending = []string{"call_1"}
	meta.Tools = NewToolSet([]Tool{{Type: "function", Function: FunctionDecl{Name: "read"}}}, nil)
	require.NoError(t, AppendMeta(&buf, meta))
	// 写到一半的最后一行被忽略。
	buf.WriteString(`{"entry":{"role":"us`)

	got, err := ReadLedger(&buf)
	require.NoError(t, err)
	assert.Equal(t, meta, got.Meta)
	assert.Equal(t, append(append([]Entry(nil), l.Entries...), more...), got.Entries)

	_, err = ReadLedger(strings.NewReader(`{"entry":{"role":"user","digest":"x"}}` + "\n"))
	assert.ErrorIs(t, err, ErrLedgerCorrupt)
	_, err = ReadLedger(strings.NewReader(""))
	assert.ErrorIs(t, err, ErrLedgerCorrupt)
	_, err = ReadLedger(strings.NewReader("{oops\n"))
	assert.ErrorIs(t, err, ErrLedgerCorrupt)
}

func TestSessionKey(t *testing.T) {
	t.Parallel()
	a := []Message{sysMsg("s"), userMsg("u")}
	b := []Message{sysMsg("s"), userMsg("u"), asstMsg("x"), userMsg("more")}
	assert.Equal(t, SessionKey("orb", "h1", a), SessionKey("orb", "h1", nil))
	assert.NotEqual(t, SessionKey("orb", "h1", a), SessionKey("orb2", "h1", a))
	assert.NotEqual(t, SessionKey("orb", "h1", a), SessionKey("orb", "h2", a))
	// 没有头时按 system 与首条 user 取键：后续步骤同键，首条 user 不同则不同键。
	assert.Equal(t, SessionKey("orb", "", a), SessionKey("orb", "", b))
	assert.NotEqual(t, SessionKey("orb", "", a), SessionKey("orb", "", []Message{sysMsg("s"), userMsg("v")}))
	assert.NotEqual(t, SessionKey("orb", "", a), SessionKey("orb", "h1", a))
}

func TestIsOneShot(t *testing.T) {
	t.Parallel()
	assert.True(t, IsOneShot(ChatRequest{Messages: []Message{sysMsg("title this"), userMsg("x")}}))
	assert.False(t, IsOneShot(ChatRequest{Messages: []Message{sysMsg("s"), userMsg("x"), userMsg("y")}}))
	assert.False(t, IsOneShot(ChatRequest{Messages: []Message{userMsg("x")}, Tools: []Tool{{Type: "function"}}}))
}
