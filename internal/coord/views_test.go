package coord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// viewOf 返回结果的 details.view（JSON 往返后的形状，与写进 host_tool_result 的一致）。
func viewOf(t *testing.T, res threads.HostToolResult) map[string]any {
	t.Helper()
	b, err := json.Marshal(res.Details)
	require.NoError(t, err)
	var d map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &d))
	require.Contains(t, d, "view")
	var v map[string]any
	require.NoError(t, json.Unmarshal(d["view"], &v))
	return v
}

// specJSON 返回 details.view.spec 的 JSON 文本。
func specJSON(t *testing.T, view map[string]any) string {
	t.Helper()
	b, err := json.Marshal(view["spec"])
	require.NoError(t, err)
	return string(b)
}

// 视图工具只给生成式 UI 开启的全局助手：Space 协调者、研究员、受限的一段与开关关闭时都没有。开局只在按需工具目录里，
// load_tools 加载 views 组后两个工具同进，用法进系统提示词。
func TestViewToolsInProfile(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	hasViews := func(p threads.AgentProfile) bool {
		assert.NotContains(t, toolNames(p.Tools), ToolRenderUI, "视图工具按需加载，开局不在工具表里")
		listed := strings.Contains(p.SystemPrompt, "- views (render_ui, render_html): ")
		assert.Equal(t, listed, strings.Contains(p.SystemPrompt, "# Writing blocks"), "写作块指引跟随生成式 UI 开关")
		assert.Equal(t, listed, strings.Contains(p.SystemPrompt, "# Embeds and references"), "内嵌引用指引跟随生成式 UI 开关")
		assert.NotContains(t, p.SystemPrompt, "# Views (render_ui / render_html)", "用法在加载之后才给")
		return listed
	}

	p, err := e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.True(t, hasViews(p), "所有者未初始化时按开启")

	res := e.call(conv, ToolLoadTools, `{"groups":["views"]}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "# Views (render_ui / render_html)", "结果给出用法")
	loaded, err := e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.Contains(t, loaded.SystemPrompt, "# Views (render_ui / render_html)", "已加载组的用法进系统提示词")
	assert.NotContains(t, loaded.SystemPrompt, "- views (", "已加载的组不再列在目录里")
	names := toolNames(loaded.Tools)
	assert.Contains(t, names, ToolRenderUI)
	assert.Contains(t, names, ToolRenderHTML)
	for _, d := range loaded.Tools {
		if n := frameName(d); n == ToolRenderUI || n == ToolRenderHTML {
			assert.Equal(t, "essential", d["loadMode"], n)
			assert.NotEmpty(t, d["description"], n)
			assert.Equal(t, "object", d["parameters"].(obj)["type"], n)
		}
	}

	sp := e.space("s", "")
	sprof, err := e.c.AgentProfile(e.ctx, sp.ThreadID)
	require.NoError(t, err)
	assert.False(t, hasViews(sprof), "Space 协调者没有视图")

	resID, err := e.c.EnsureResearcher(e.ctx, "private")
	require.NoError(t, err)
	rp, err := e.c.AgentProfile(e.ctx, resID)
	require.NoError(t, err)
	assert.False(t, hasViews(rp), "研究员没有视图")

	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	mp, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.True(t, hasViews(mp), "主线有视图")
	e.c.mu.Lock()
	e.c.botMainLocked("").restrict.want = true
	e.c.mu.Unlock()
	mp, err = e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.False(t, hasViews(mp), "受限的一段没有视图")
	e.c.mu.Lock()
	e.c.botMainLocked("").restrict.want = false
	e.c.mu.Unlock()

	require.NoError(t, e.st.Q.CreateOwner(e.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	n, err := e.st.Q.SetOwnerGenerativeUI(e.ctx, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	p, err = e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.False(t, hasViews(p), "开关关闭后没有视图")
}

// 非 await 与参数检查：文本按 C3，details.view.spec 是去掉 await 的参数（HTML 只留 libs / height）。
func TestViewRenderedResults(t *testing.T) {
	e := newEnv(t, true)
	asst := e.assistant()

	res := e.call(asst, ToolRenderUI, `{"title":"T","blocks":[{"type":"heading","text":"Hi"}],"await":true}`, true)
	require.False(t, res.IsError)
	assert.Equal(t, viewTextRendered, res.Text, "没有交互块时 await 被忽略")
	v := viewOf(t, res)
	assert.Equal(t, "rendered", v["outcome"])
	assert.JSONEq(t, `{"title":"T","blocks":[{"type":"heading","text":"Hi"}]}`, specJSON(t, v))
	assert.NotContains(t, v, "answer")

	// 嵌在 columns → card 里的表单也算交互块；form 自己的 columns 是数字
	nested := `{"blocks":[{"type":"columns","columns":[{"blocks":[{"type":"text","text":"a"}]},{"blocks":[{"type":"card","blocks":[{"type":"form","columns":2,"fields":[{"name":"n","label":"N","kind":"text"}]}]}]}]}]}`
	res = e.call(asst, ToolRenderUI, nested, true)
	require.False(t, res.IsError)
	assert.Equal(t, "Rendered. The user's input will arrive as their next message; end this turn now.", res.Text)
	assert.JSONEq(t, nested, specJSON(t, viewOf(t, res)))
	res = e.call(asst, ToolRenderUI, `{"blocks":[{"type":"tabs","tabs":[{"label":"a","blocks":[{"type":"divider"}]},{"label":"b","blocks":[{"type":"actions","buttons":[{"label":"Go","prompt":"go"}]}]}]}],"await":false}`, true)
	assert.Equal(t, viewTextRenderedInteractive, res.Text)
	// 只有链接按钮的 actions 不会发回内容，不算交互块
	res = e.call(asst, ToolRenderUI, `{"blocks":[{"type":"actions","buttons":[{"label":"Open","url":"https://example.com/r"}]}]}`, true)
	require.False(t, res.IsError)
	assert.Equal(t, viewTextRendered, res.Text)

	res = e.call(asst, ToolRenderHTML, `{"title":"H","html":"<p>hi</p>","libs":["chartjs"],"height":300}`, true)
	require.False(t, res.IsError)
	assert.Equal(t, "Rendered.", res.Text)
	v = viewOf(t, res)
	assert.Equal(t, "rendered", v["outcome"])
	assert.JSONEq(t, `{"libs":["chartjs"],"height":300}`, specJSON(t, v))
	assert.JSONEq(t, `{}`, specJSON(t, viewOf(t, e.call(asst, ToolRenderHTML, `{"html":"x"}`, true))))

	// endTurn：结果带 orynEndTurn（Core 据此结束回合），spec 里去掉；没标时不带。没有交互块时 await 被忽略，endTurn 照常生效
	res = e.call(asst, ToolRenderUI, `{"blocks":[{"type":"divider"}],"await":true,"endTurn":true}`, true)
	require.False(t, res.IsError)
	assert.Equal(t, true, res.Details.(map[string]any)["orynEndTurn"])
	assert.JSONEq(t, `{"blocks":[{"type":"divider"}]}`, specJSON(t, viewOf(t, res)))
	res = e.call(asst, ToolRenderHTML, `{"html":"x","endTurn":true}`, true)
	assert.Equal(t, true, res.Details.(map[string]any)["orynEndTurn"])
	assert.JSONEq(t, `{}`, specJSON(t, viewOf(t, res)))
	assert.NotContains(t, e.call(asst, ToolRenderUI, `{"blocks":[{"type":"divider"}],"endTurn":false}`, true).Details, "orynEndTurn")

	blocks41 := "[" + strings.TrimSuffix(strings.Repeat(`{"type":"divider"},`, 41), ",") + "]"
	for _, bad := range []struct{ name, args string }{
		{ToolRenderUI, `{"blocks":[]}`},
		{ToolRenderUI, `{"blocks":` + blocks41 + `}`},
		{ToolRenderUI, `{"blocks":"[]"}`},
		{ToolRenderUI, `[]`},
		{ToolRenderHTML, `{"html":""}`},
		{ToolRenderHTML, `{"html":"` + strings.Repeat("字", viewMaxHTML+1) + `"}`},
	} {
		res := e.call(asst, bad.name, bad.args, true)
		assert.True(t, res.IsError, bad.args)
		assert.True(t, strings.HasPrefix(res.Text, CodeInvalid+": "), res.Text)
		assert.Nil(t, res.Details, "参数不合格时没有 details.view")
	}

	sp := e.space("s", "")
	errText(t, e.call(e.spaceChat(sp), ToolRenderUI, `{"blocks":[{"type":"divider"}]}`, true), "unknown_tool")
	assert.Equal(t, viewToolTimeout, e.c.HostToolTimeout(ToolRenderUI))
	assert.Equal(t, viewToolTimeout, e.c.HostToolTimeout(ToolRenderHTML))
}

// 主线上的视图自己就是一次投递：不挂起、endTurn 照常；写一条 main_messages（正文为标题）、置未读、没人看时推送标题；
// 同一工具调用重放只记一条；没有标题被拒。助手对话不变；主线提示词随视图工具带上用法。
func TestViewOnMain(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	var pushed []string
	e.c.SetMainPush(func(_ context.Context, threadID, text string) { pushed = append(pushed, threadID+":"+text) })
	call := func(toolCallID, name, args string) threads.HostToolResult {
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, CallID: "h", ToolCallID: toolCallID,
			Name: name, Args: json.RawMessage(args), OwnerTurn: true})
	}
	messages := func() []db.MainMessage {
		msgs, err := e.st.Q.ListMainMessagesSince(e.ctx, db.ListMainMessagesSinceParams{ThreadID: main.ID})
		require.NoError(t, err)
		return msgs
	}

	actions := `{"title":"今天的安排","blocks":[{"type":"actions","buttons":[{"label":"Go","prompt":"go"}]}],"await":true,"endTurn":true}`
	done := make(chan threads.HostToolResult, 1)
	go func() { done <- call("v-1", ToolRenderUI, actions) }()
	var res threads.HostToolResult
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("主线上的视图不应挂起等作答")
	}
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, viewTextDeliveredMainInteractive, res.Text)
	d := res.Details.(map[string]any)
	assert.Equal(t, true, d["orynEndTurn"], "主线上 endTurn 照常生效")
	id, _ := d["messageId"].(string)
	assert.True(t, strings.HasPrefix(id, "mmsg_"), id)
	v := viewOf(t, res)
	assert.Equal(t, "rendered", v["outcome"])
	assert.JSONEq(t, `{"title":"今天的安排","blocks":[{"type":"actions","buttons":[{"label":"Go","prompt":"go"}]}]}`, specJSON(t, v))
	assert.Empty(t, pending(t, e.th, main.ID), "主线上不挂作答请求")
	msgs := messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, "今天的安排", msgs[0].Text)
	assert.Equal(t, "tool", msgs[0].Source)
	assert.Equal(t, []string{main.ID + ":今天的安排"}, pushed)
	row, err := e.st.Q.GetThread(e.ctx, main.ID)
	require.NoError(t, err)
	assert.True(t, row.Unread)

	again := call("v-1", ToolRenderUI, actions)
	require.False(t, again.IsError, again.Text)
	assert.Equal(t, id, again.Details.(map[string]any)["messageId"], "同一工具调用只记一条")
	assert.Len(t, pushed, 1, "重放不再推送")
	assert.Len(t, messages(), 1)

	errText(t, call("v-2", ToolRenderUI, `{"blocks":[{"type":"heading","text":"Hi"}]}`), CodeInvalid)
	errText(t, call("v-3", ToolRenderUI, `{"title":"  ","blocks":[{"type":"heading","text":"Hi"}]}`), CodeInvalid)
	errText(t, call("v-4", ToolRenderUI, `{"title":"`+strings.Repeat("字", viewTitleMax+1)+`","blocks":[{"type":"divider"}]}`), CodeInvalid)
	assert.Len(t, messages(), 1, "被拒的视图不落库")

	res = call("v-5", ToolRenderHTML, `{"title":"图表","html":"x"}`)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, viewTextDeliveredMain, res.Text)
	assert.NotContains(t, res.Details, "orynEndTurn")
	assert.Len(t, messages(), 2)

	// 助手对话照旧
	asst := e.assistant()
	res = e.call(asst, ToolRenderUI, `{"blocks":[{"type":"actions","buttons":[{"label":"Go","prompt":"go"}]}],"endTurn":true}`, true)
	assert.Equal(t, viewTextRenderedInteractive, res.Text)
	assert.Equal(t, true, res.Details.(map[string]any)["orynEndTurn"])

	const guide = "is its own message to the owner here"
	p, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Contains(t, p.SystemPrompt, guide)
	e.c.mu.Lock()
	e.c.botMainLocked("").restrict.want = true
	e.c.mu.Unlock()
	p, err = e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.NotContains(t, p.SystemPrompt, guide, "受限的一段没有视图用法")
	e.c.mu.Lock()
	e.c.botMainLocked("").restrict.want = false
	e.c.mu.Unlock()
}

// viewAwaitCall 在后台以对话 conv 的身份调用视图工具（工具调用 id 为 toolCallID：同一 id 再来会被意图日志当成重复调用），
// 返回结果通道。
func viewAwaitCall(ctx context.Context, e *env, conv apigen.Thread, toolCallID, name, args string) <-chan threads.HostToolResult {
	out := make(chan threads.HostToolResult, 1)
	go func() {
		out <- e.c.HostToolCall(ctx, threads.HostToolCall{ThreadID: conv.ID, Kind: threads.KindAssistant, CallID: "h-1",
			ToolCallID: toolCallID, Name: name, Args: json.RawMessage(args), OwnerTurn: true})
	}()
	return out
}

// waitViewRequest 等对话里挂出视图作答请求，返回解析后的请求帧。
func waitViewRequest(t *testing.T, e *env, conv apigen.Thread) map[string]any {
	t.Helper()
	var frames []json.RawMessage
	require.Eventually(t, func() bool {
		frames = pending(t, e.th, conv.ID)
		return len(frames) == 1
	}, 5*time.Second, 10*time.Millisecond, "视图作答请求挂出")
	var f map[string]any
	require.NoError(t, json.Unmarshal(frames[0], &f))
	return f
}

func viewResultOf(t *testing.T, ch <-chan threads.HostToolResult) threads.HostToolResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("视图调用没有返回")
		return threads.HostToolResult{}
	}
}

// await：作答（带 {v:1} 的 JSON 与旧客户端的纯文本）、主人改为打字（cancelled）、10 分钟到时、调用取消。
func TestViewAwait(t *testing.T) {
	ce := newConfirmEnv(t)
	e := ce.env
	asst := e.assistant()
	// endTurn 在真正挂起等作答时被忽略：spec 里没有它，结果也不带 orynEndTurn
	const form = `{"title":"Pick a plan","blocks":[{"type":"form","fields":[{"name":"plan","label":"Plan","kind":"text"}]}],"await":true,"endTurn":true}`
	respond := func(id string, body map[string]any) {
		t.Helper()
		body["type"], body["id"] = "extension_ui_response", id
		b, err := json.Marshal(body)
		require.NoError(t, err)
		require.NoError(t, e.th.UIResponse(e.ctx, asst.ID, b))
	}

	t.Run("answered", func(t *testing.T) {
		ch := viewAwaitCall(e.ctx, e, asst, "tc-1", ToolRenderUI, form)
		f := waitViewRequest(t, e, asst)
		id, _ := f["id"].(string)
		assert.True(t, strings.HasPrefix(id, "vwa_"), id)
		assert.Equal(t, "input", f["method"])
		assert.Equal(t, "Pick a plan", f["title"])
		assert.Equal(t, "oryn-view:tc-1", f["placeholder"])
		require.Eventually(t, func() bool {
			got, err := e.th.Get(e.ctx, asst.ID)
			return err == nil && string(got.State) == threads.StateAwaitingInput
		}, 10*time.Second, 20*time.Millisecond, "等待作答时对话处于 awaiting_input")

		text := "Pick a plan\n- Plan: B\n\n```json\n{\"plan\":\"B\"}\n```"
		value, err := json.Marshal(map[string]any{"v": 1, "answer": map[string]any{"block": "0", "kind": "form", "values": map[string]any{"plan": "B"}}, "text": text})
		require.NoError(t, err)
		respond(id, map[string]any{"value": string(value)})
		res := viewResultOf(t, ch)
		require.False(t, res.IsError)
		assert.Equal(t, "The user answered in the view:\n"+text, res.Text)
		v := viewOf(t, res)
		assert.Equal(t, "answered", v["outcome"])
		assert.Equal(t, map[string]any{"block": "0", "kind": "form", "values": map[string]any{"plan": "B"}}, v["answer"])
		assert.JSONEq(t, `{"title":"Pick a plan","blocks":[{"type":"form","fields":[{"name":"plan","label":"Plan","kind":"text"}]}]}`, specJSON(t, v))
		assert.NotContains(t, res.Details, "orynEndTurn")
		assert.Empty(t, pending(t, e.th, asst.ID))
	})

	t.Run("plain text answer", func(t *testing.T) {
		ch := viewAwaitCall(e.ctx, e, asst, "tc-2", ToolRenderHTML, `{"html":"<button>x</button>","libs":["tailwind"],"await":true}`)
		f := waitViewRequest(t, e, asst)
		assert.Equal(t, viewWaitingTitleZh, f["title"], "没有 title 时按语言取缺省标题")
		respond(f["id"].(string), map[string]any{"value": "typed in the dock"})
		res := viewResultOf(t, ch)
		assert.Equal(t, "The user answered in the view:\ntyped in the dock", res.Text)
		v := viewOf(t, res)
		assert.Equal(t, "answered", v["outcome"])
		assert.NotContains(t, v, "answer")
		assert.JSONEq(t, `{"libs":["tailwind"]}`, specJSON(t, v))
	})

	t.Run("dismissed", func(t *testing.T) {
		ch := viewAwaitCall(e.ctx, e, asst, "tc-3", ToolRenderUI, form)
		f := waitViewRequest(t, e, asst)
		respond(f["id"].(string), map[string]any{"cancelled": true})
		res := viewResultOf(t, ch)
		require.False(t, res.IsError)
		assert.Equal(t, "The user chose to reply in text instead; their message follows.", res.Text)
		assert.Equal(t, "dismissed", viewOf(t, res)["outcome"])
	})

	t.Run("timeout", func(t *testing.T) {
		old := viewAwaitTimeout
		viewAwaitTimeout = 200 * time.Millisecond
		t.Cleanup(func() { viewAwaitTimeout = old })
		ch := viewAwaitCall(e.ctx, e, asst, "tc-4", ToolRenderUI, form)
		f := waitViewRequest(t, e, asst)
		res := viewResultOf(t, ch)
		require.False(t, res.IsError)
		assert.Equal(t, "No response within 10 minutes. The view stays usable: a later answer arrives as a user message. Continue without it or end the turn.", res.Text)
		assert.Equal(t, "timeout", viewOf(t, res)["outcome"])
		assert.Empty(t, pending(t, e.th, asst.ID), "到时撤回请求")
		assert.ErrorIs(t, e.th.UIResponse(e.ctx, asst.ID, json.RawMessage(`{"type":"extension_ui_response","id":"`+f["id"].(string)+`","value":"late"}`)), threads.ErrUIResolved)
	})

	t.Run("aborted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(e.ctx)
		ch := viewAwaitCall(ctx, e, asst, "tc-5", ToolRenderUI, form)
		waitViewRequest(t, e, asst)
		cancel()
		res := viewResultOf(t, ch)
		assert.True(t, res.IsError)
		assert.Equal(t, "Aborted.", res.Text)
		assert.Equal(t, "aborted", viewOf(t, res)["outcome"])
		assert.Empty(t, pending(t, e.th, asst.ID), "取消时撤回请求")
	})

	t.Run("english title", func(t *testing.T) {
		require.NoError(t, e.st.Q.CreateOwner(e.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
		_, err := e.st.Q.SetOwnerLanguage(e.ctx, string(apigen.En))
		require.NoError(t, err)
		ch := viewAwaitCall(e.ctx, e, asst, "tc-6", ToolRenderUI, `{"blocks":[{"type":"actions","buttons":[{"label":"A","prompt":"a"}]}],"await":true}`)
		f := waitViewRequest(t, e, asst)
		assert.Equal(t, viewWaitingTitleEn, f["title"])
		respond(f["id"].(string), map[string]any{"cancelled": true})
		viewResultOf(t, ch)
	})
}
