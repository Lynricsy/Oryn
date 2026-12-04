package coord

import (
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

// M36 S6：主线回复「稍后告诉你」却没有任何东西会叫醒它 → 追问一次；同一回合链不重复；追问开启的回合不核查、不计数；
// 有回报登记、有提醒、本回合链派过线程时不追问。
func TestPromiseCheck(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'idle' WHERE id = ?`, main.ID)
	require.NoError(t, err)
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver

	ts := e.c.nowMs()
	leaf := ""
	say := func(role, text string) {
		ts++
		leaf = e.entry(main.ID, leaf, role, text, "stop", "", ts)
	}
	say("user", "查下服务器为什么慢")
	say("assistant", "我查一下，稍后告诉你。")
	e.c.checkPromise(e.ctx, main.ID)
	got := sink.to(main.ID)
	require.Len(t, got, 1)
	assert.Equal(t, selfCheckText, got[0].Text)
	assert.True(t, len(got[0].Tag) > 4 && got[0].Tag[:4] == "chk_", got[0].Tag)
	e.c.checkPromise(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1, "同一回合链至多追问一次")

	// 追问开启的回合：结束时不计入一段的回合数，回复里再承诺也不追问
	e.c.mu.Lock()
	turns := e.c.mainEp.turns
	e.c.mu.Unlock()
	e.c.StateChanged(threads.StateEvent{ThreadID: main.ID, Prev: threads.StateIdle, State: threads.StateWorking})
	e.c.StateChanged(threads.StateEvent{ThreadID: main.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	e.c.mu.Lock()
	assert.Equal(t, turns, e.c.mainEp.turns, "追问开启的回合不计数")
	assert.False(t, e.c.mainEp.autoTurn)
	e.c.mu.Unlock()
	say("user", selfCheckText)
	say("assistant", "还在等结果，稍后告诉你。")
	e.c.checkPromise(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1, "系统通知开启的回合不核查")

	// 新的主人消息：有回报登记指向主线 → 不追问
	say("user", "顺便看看磁盘")
	say("assistant", "好的，完成后通知你。")
	w := e.work("disk")
	require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{ThreadID: w.ID, ReportTo: main.ID, RequestedAt: ts, Gen: "rep_disk"}))
	e.c.checkPromise(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1, "有线程会回报")
	_, err = e.st.Q.DeleteThreadReportGen(e.ctx, db.DeleteThreadReportGenParams{ThreadID: w.ID, Gen: "rep_disk"})
	require.NoError(t, err)

	// 本回合链派过线程（意图日志里有 create_thread）→ 不追问
	_, err = e.st.Q.InsertHostToolIntent(e.ctx, db.InsertHostToolIntentParams{ID: "hti_p", ThreadID: main.ID, CallKey: "hti_p",
		ToolName: ToolCreateThread, Class: intentVerify, BootID: e.c.bootID, StartedAt: ts})
	require.NoError(t, err)
	e.c.checkPromise(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 1, "本回合链派过线程")

	// 下一条主人消息、没有任何后台工作 → 追问
	say("user", "再看下内存")
	say("assistant", "I'll get back to you shortly.")
	e.c.checkPromise(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 2)

	// 主线又在工作：不核查（它结束时再核查）
	say("user", "还有 CPU")
	say("assistant", "Let me check.")
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'working' WHERE id = ?`, main.ID)
	require.NoError(t, err)
	e.c.checkPromise(e.ctx, main.ID)
	assert.Len(t, sink.to(main.ID), 2)
}
