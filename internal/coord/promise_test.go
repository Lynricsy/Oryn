package coord

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestPromisesLater(t *testing.T) {
	for _, text := range []string{
		"我查一下，稍后告诉你。",
		"好的，完成后通知你结果",
		"构建跑完之后我再跟你说进展",
		"收到，我先看一下",
		"让我先确认一下…",
		"稍后汇报",
		"有结果后告诉您",
		"I'll get back to you once the build finishes.",
		"I will report back when it's done.",
		"Sure — I'll let you know when the deploy is out.",
		"Let me check.",
		"We're going to circle back after the review.",
	} {
		assert.True(t, promisesLater(text), text)
	}
	for _, text := range []string{
		"已经修好了，CI 全绿。",
		"有需要再告诉我。",
		"完成后告诉我一声，我再继续。",
		"随时告诉我",
		"Let me know if you want changes.",
		"Tell me when you're ready.",
		"I checked: the server is up.",
		"Done. The PR is merged.",
		"我查过了，问题出在缓存。",
	} {
		assert.False(t, promisesLater(text), text)
	}
}

// tellCall 是主线一条 tell_owner 调用的 assistant 内容。
func tellCall(id, text string) []any {
	return []any{map[string]any{"type": "toolCall", "id": id, "name": ToolTellOwner, "arguments": map[string]any{"text": text}}}
}

// M41 + M40 S6：主线回合结束后的核查。主人回合以纯文本结束 → 以最后的文本兜底送达一次；自动回合以纯文本结束 → 沉默；
// 说出口的最后一条消息承诺「稍后告诉你」却没有东西会叫醒它 → 追问一次（同一回合链不重复；追问开启的回合不核查、不计数；
// 有回报登记、本回合链派过线程时不追问）；主人回合里说过话又干了活没汇报 → 收尾提醒一次。
func TestMainTurnCheck(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'idle' WHERE id = ?`, main.ID)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE bots SET speech_since = 0`)
	require.NoError(t, err)
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver
	var pushed []string
	e.c.SetMainPush(func(_ context.Context, _, text string) { pushed = append(pushed, text) })

	ts := e.c.nowMs()
	n := 0
	say := func(role string, content any) {
		n++
		ts++
		addMainMsg(t, e, main.ID, n, ts, role, content)
		require.NoError(t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: new(fmt.Sprintf("m%03d", n)), ID: main.ID}))
	}
	messages := func() []db.MainMessage {
		rows, err := e.st.Q.ListMainMessagesSince(e.ctx, db.ListMainMessagesSinceParams{ThreadID: main.ID})
		require.NoError(t, err)
		return rows
	}

	// 主人回合以纯文本结束：兜底送达（锚点 = 那条 assistant 条目），再按它做承诺核查
	say("user", "查下服务器为什么慢")
	say("assistant", "我查一下，稍后告诉你。")
	e.c.checkMainTurn(e.ctx, main.ID)
	msgs := messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, "fallback", msgs[0].Source)
	assert.Equal(t, "m002", deref(msgs[0].AnchorEntryID))
	assert.Equal(t, "m001", deref(msgs[0].TurnKey))
	assert.Equal(t, []string{"我查一下，稍后告诉你。"}, pushed)
	got := sink.to(main.ID)
	require.Len(t, got, 1)
	assert.Equal(t, selfCheckText, got[0].Text)
	assert.True(t, strings.HasPrefix(got[0].Tag, "chk_"), got[0].Tag)
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, messages(), 1, "同一回合链至多兜底一次")
	assert.Len(t, sink.to(main.ID), 1, "同一回合链至多追问一次")

	// 追问开启的回合：结束时不计入一段的回合数，也不核查
	e.c.mu.Lock()
	turns := e.c.botMainLocked("").ep.turns
	e.c.mu.Unlock()
	e.c.StateChanged(threads.StateEvent{ThreadID: main.ID, Prev: threads.StateIdle, State: threads.StateWorking})
	e.c.StateChanged(threads.StateEvent{ThreadID: main.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	e.c.mu.Lock()
	assert.Equal(t, turns, e.c.botMainLocked("").ep.turns, "追问开启的回合不计数")
	assert.Zero(t, e.c.botMainLocked("").ep.autoTurns)
	e.c.mu.Unlock()
	say("user", selfCheckText)
	say("assistant", "还在等结果，稍后告诉你。")
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, messages(), 1, "系统通知开启的回合不兜底")
	assert.Len(t, sink.to(main.ID), 1, "系统通知开启的回合不核查")

	// 自动回合以纯文本结束：沉默（D1）
	say("user", "[Oryn automation results · automatic] 1 result(s).\n{}")
	say("assistant", "例行结果，不用打扰主人。")
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, messages(), 1)
	assert.Len(t, sink.to(main.ID), 1)

	// 主人回合用 tell_owner 承诺，有回报登记指向主线 → 不追问；没有兜底（已经说过）
	say("user", "顺便看看磁盘")
	say("assistant", tellCall("t1", "好的，完成后通知你。"))
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "好的，完成后通知你。", Source: mainMsgTool, ToolCallID: new("t1")}, speech{})
	require.NoError(t, err)
	say("assistant", "（幕后：派个线程）")
	w := e.work("disk")
	require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{ThreadID: w.ID, ReportTo: main.ID, RequestedAt: ts, Gen: "rep_disk"}))
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, messages(), 2, "说过话的回合不兜底")
	assert.Len(t, sink.to(main.ID), 1, "有线程会回报")
	_, err = e.st.Q.DeleteThreadReportGen(e.ctx, db.DeleteThreadReportGenParams{ThreadID: w.ID, Gen: "rep_disk"})
	require.NoError(t, err)

	// 本回合链派过线程（意图日志里有 create_thread）→ 不追问
	_, err = e.st.Q.InsertHostToolIntent(e.ctx, db.InsertHostToolIntentParams{ID: "hti_p", ThreadID: main.ID, CallKey: "hti_p",
		ToolName: ToolCreateThread, Class: intentVerify, BootID: e.c.bootID, StartedAt: ts})
	require.NoError(t, err)
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1, "本回合链派过线程")

	// 说过话之后干的活，最后落在一张提问卡上：提问就是汇报，不追问
	say("user", "挑个头像")
	say("assistant", tellCall("t1b", "先画三张。"))
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "先画三张。", Source: mainMsgTool, ToolCallID: new("t1b")}, speech{})
	require.NoError(t, err)
	say("assistant", []any{map[string]any{"type": "toolCall", "id": "c7", "name": ToolDraftCharacter, "arguments": map[string]any{}}})
	say("assistant", []any{map[string]any{"type": "toolCall", "id": "c8", "name": ToolAskOwner, "arguments": map[string]any{}}})
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1)

	// 主人回合：说过话之后又调用了别的工具、最后没再说 → 收尾提醒（D2）
	say("user", "再看下内存")
	say("assistant", tellCall("t2", "开始看内存"))
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "开始看内存", Source: mainMsgTool, ToolCallID: new("t2")}, speech{})
	require.NoError(t, err)
	say("assistant", []any{map[string]any{"type": "toolCall", "id": "c9", "name": ToolReadThread, "arguments": map[string]any{}}})
	say("assistant", "内存正常。")
	e.c.checkMainTurn(e.ctx, main.ID)
	got = sink.to(main.ID)
	require.Len(t, got, 2)
	assert.Equal(t, closeOutText, got[1].Text)
	assert.Len(t, messages(), 4, "说过话的回合不兜底")

	// 最后一条说出口的消息承诺稍后汇报、没有后台工作 → 追问
	say("user", "还有 CPU")
	say("assistant", tellCall("t3", "I'll get back to you shortly."))
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "I'll get back to you shortly.", Source: mainMsgTool, ToolCallID: new("t3")}, speech{})
	require.NoError(t, err)
	e.c.checkMainTurn(e.ctx, main.ID)
	got = sink.to(main.ID)
	require.Len(t, got, 3)
	assert.Equal(t, selfCheckText, got[2].Text)

	// 主线又在工作：不核查（它结束时再核查）
	say("user", "还有网络")
	say("assistant", "Let me check.")
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'working' WHERE id = ?`, main.ID)
	require.NoError(t, err)
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 3)
	assert.Len(t, messages(), 5, "working 时不兜底")
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'idle' WHERE id = ?`, main.ID)
	require.NoError(t, err)

	// 主人回合里只发了一张视图（已落库）、最后以幕后正文结束：视图就是说过话，不兜底、不追问
	say("user", "今天有什么安排")
	say("assistant", []any{map[string]any{"type": "toolCall", "id": "v1", "name": ToolRenderUI, "arguments": map[string]any{"title": "今天的安排"}}})
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "今天的安排", Source: mainMsgTool, ToolCallID: new("v1")}, speech{})
	require.NoError(t, err)
	say("assistant", "（幕后：卡片已经发了）")
	before := len(messages())
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, messages(), before, "只发了视图的回合不兜底")
	for _, m := range messages() {
		assert.NotEqual(t, "（幕后：卡片已经发了）", m.Text)
	}
	assert.Len(t, sink.to(main.ID), 3, "只发了视图的回合不追问")

	// 先应答再派线程：说过话之后只派了线程，不算干了活没汇报（线程会叫醒主线）
	const ack = "已经派线程去查了。"
	require.False(t, promisesLater(ack))
	say("user", "帮我查下 X")
	say("assistant", tellCall("t4", ack))
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: ack, Source: mainMsgTool, ToolCallID: new("t4")}, speech{})
	require.NoError(t, err)
	say("assistant", []any{map[string]any{"type": "toolCall", "id": "c10", "name": ToolCreateThread, "arguments": map[string]any{"prompt": "查 X"}}})
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 3, "说过话之后只派了线程不追问")
}

// M55：主人回合以纯文本「我帮你盯着」结束 → 兜底照发，随后追问一次（没经过盯守核验）；同一开启消息只追问一次。
func TestFallbackWatchCheck(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'idle' WHERE id = ?`, main.ID)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE bots SET speech_since = 0`)
	require.NoError(t, err)
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver
	ts := e.c.nowMs()
	n := 0
	say := func(role string, content any) {
		n++
		ts++
		addMainMsg(t, e, main.ID, n, ts, role, content)
		require.NoError(t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: new(fmt.Sprintf("m%03d", n)), ID: main.ID}))
	}
	say("user", "这款显卡有货吗")
	say("assistant", "暂时没货，我帮你盯着，补货了告诉你。")
	e.c.checkMainTurn(e.ctx, main.ID)
	msgs, err := e.st.Q.ListMainMessagesSince(e.ctx, db.ListMainMessagesSinceParams{ThreadID: main.ID})
	require.NoError(t, err)
	require.Len(t, msgs, 1, "兜底照发")
	got := sink.to(main.ID)
	require.Len(t, got, 1)
	assert.True(t, strings.HasPrefix(got[0].Text, "[Oryn self-check · automatic] Your last reply told the owner you are watching"), got[0].Text)
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1, "同一开启消息只追问一次")
}

// 主人回合忘了调 tell_owner、又分两段说完：兜底把结论和更正一起送达。
func TestFallbackSendsWholeTurn(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	e.exec(t, `UPDATE threads SET state = 'idle' WHERE id = ?`, main.ID)
	e.exec(t, `UPDATE bots SET speech_since = 0`)
	e.c.autoDeliver = (&captureDeliver{}).deliver
	for i, m := range [][2]string{{"user", "改好了吗"}, {"assistant", "三个文件都改了"}, {"assistant", "是两个文件"}} {
		addMainMsg(t, e, main.ID, i+1, e.c.nowMs()+int64(i)+1000, m[0], m[1])
	}
	e.exec(t, `UPDATE entries SET payload = json_set(payload, '$.message.stopReason', 'stop') WHERE thread_id = ? AND json_extract(payload, '$.message.role') = 'assistant'`, main.ID)
	require.NoError(t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: new("m003"), ID: main.ID}))
	e.c.checkMainTurn(e.ctx, main.ID)
	msgs, err := e.st.Q.ListMainMessagesSince(e.ctx, db.ListMainMessagesSinceParams{ThreadID: main.ID})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, "三个文件都改了\n\n是两个文件", msgs[0].Text)
}
