package threads

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

// lastState 返回最后一次 StateChanged。
func lastState(t *testing.T, o *recObserver) StateEvent {
	t.Helper()
	got := o.snapshot().states
	require.NotEmpty(t, got)
	return got[len(got)-1]
}

// M41：主线只经 tell_owner 说话——离开 working 不置未读、StateEvent 恒带 Quiet（出错除外）；MarkSpoke 才置未读。
func TestMainLeavingWorkingIsQuiet(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	th.mu.Lock()
	th.main = true
	th.mu.Unlock()

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
	f.respond(th, recvFrame(t, a), true, "")
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	ev := lastState(t, o)
	assert.Equal(t, StateIdle, ev.State)
	assert.True(t, ev.Quiet)
	assert.False(t, ev.Auto)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.False(t, row.Unread, "主线回合结束本身不置未读")

	f.s.MarkSpoke(f.ctx, th.id)
	row, err = f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, row.Unread, "说了话才置未读")
}

// 自动化消息开启、随后主人插话：这段活动不再全是自动化。
func TestAutoTurnJoinedByOwner(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)

	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "tick"}, nil)
	require.NoError(t, err)
	f.respond(th, recvFrame(t, a), true, "")
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"wait","streamingBehavior":"steer"}`), noReply))
	f.respond(th, recvFrame(t, a), true, "")
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	ev := lastState(t, o)
	assert.False(t, ev.Auto)
	assert.False(t, ev.Quiet, "工作线程照常")
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, row.Unread)
}

// 主人让 Space 协调者继续或重试上一个自动回合：这个回合算主人发起，之后并入的线程回报也不改变它。工作线程不变。
func TestOwnerResumeIsNotAuto(t *testing.T) {
	for _, tc := range []struct {
		kind, cmd string
		auto      bool
	}{{KindSpace, "resume", false}, {KindSpace, "retry", false}, {KindWork, "resume", true}} {
		t.Run(tc.kind+"/"+tc.cmd, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, a, o := readyThread(f)
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "report"}, nil)
			require.NoError(t, err)
			f.respond(th, recvFrame(t, a), true, "")
			f.frame(th, `{"type":"agent_end","isTerminal":true}`)
			f.frame(th, `{"type":"session_settled"}`)
			require.True(t, lastState(t, o).Auto)
			th.mu.Lock()
			th.kind = tc.kind
			th.mu.Unlock()

			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"`+tc.cmd+`"}`), noReply))
			f.respond(th, recvFrame(t, a), true, "")
			f.frame(th, `{"type":"agent_start"}`)
			_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "report 2", Steer: true}, nil)
			require.NoError(t, err)
			f.respond(th, recvFrame(t, a), true, "")
			f.frame(th, `{"type":"agent_end","isTerminal":true}`)
			ev := lastState(t, o)
			assert.Equal(t, StateIdle, ev.State)
			assert.Equal(t, tc.auto, ev.Auto)
		})
	}
}

// 主人在提问卡上的回答由控制面代投：开启的回合、并入的自动回合都不再算全自动；别的自动消息照旧。
func TestOwnerReplyTurnIsNotAuto(t *testing.T) {
	for _, tc := range []struct {
		name string
		msgs []AutoMessage
		auto bool
	}{
		{"回答开启的回合", []AutoMessage{{Text: "answer", OwnerReply: true}}, false},
		{"回答并入自动回合", []AutoMessage{{Text: "report"}, {Text: "answer", OwnerReply: true}}, false},
		{"回答的回合里又来回报", []AutoMessage{{Text: "answer", OwnerReply: true}, {Text: "report", Steer: true}}, false},
		{"只有自动消息", []AutoMessage{{Text: "report"}, {Text: "report 2", Steer: true}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, a, o := readyThread(f)
			for _, m := range tc.msgs {
				_, err := f.s.Deliver(f.ctx, th.id, m, nil)
				require.NoError(t, err)
				f.respond(th, recvFrame(t, a), true, "")
			}
			f.frame(th, `{"type":"agent_end","isTerminal":true}`)
			ev := lastState(t, o)
			assert.Equal(t, StateIdle, ev.State)
			assert.Equal(t, tc.auto, ev.Auto)
		})
	}
}

// 带投递标签的首条提示词（定时、触发规则建的线程）算自动化来源：完成通知据此判断“交给助手”。
func TestQuietStartupTaggedPromptIsAuto(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	th.mu.Lock()
	err := f.s.queueStartupLocked(th, []json.RawMessage{json.RawMessage(`{"type":"prompt","message":"run","` + orynTagKey + `":"srn_1"}`)})
	th.mu.Unlock()
	require.NoError(t, err)
	f.respond(th, recvFrame(t, a), true, "")
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	assert.True(t, lastState(t, o).Auto)
}

// 工作线程里全由自动化投递的回合以 [SILENT] 收尾：按沉默结束（不置未读、StateEvent 带 Quiet），TurnEvent 也带 Quiet。
func TestSilentReplyQuietsAutoTurn(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "check", Tag: "srn_q"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, agentEnd(true, assistantMsg("Nothing new since last run.\n[SILENT]", "stop", "")))
	ev := lastState(t, o)
	assert.Equal(t, StateIdle, ev.State)
	assert.True(t, ev.Quiet)
	f.frame(th, fmt.Sprintf(`{"type":"prompt_result","id":%q,"status":"completed","agentInvoked":true}`, frameID(t, cmd)))
	require.Len(t, o.turnEvents(), 1)
	assert.True(t, o.turnEvents()[0].Quiet)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.False(t, row.Unread)

	// 没有标签的自动化投递同样适用
	f.frame(th, `{"type":"session_settled"}`)
	_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "tick"}, nil)
	require.NoError(t, err)
	f.respond(th, recvFrame(t, a), true, "")
	f.frame(th, agentEnd(true, assistantMsg("[silent]", "stop", "")))
	assert.True(t, lastState(t, o).Quiet)
}

// 主人发起的回合、出错的回合、标记夹在句中：照常结束。
func TestSilentReplyIgnored(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
	f.respond(th, recvFrame(t, a), true, "")
	f.frame(th, agentEnd(true, assistantMsg("[SILENT]", "stop", "")))
	assert.False(t, lastState(t, o).Quiet, "主人发起的回合")

	// 结论有内容，只有顾问之后的补话是「没什么要说」：照常结束，正文里不带标记
	f.frame(th, `{"type":"session_settled"}`)
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "check", Tag: "srn_adv"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, agentEnd(true, assistantMsg("proxy jp is down", "stop", ""), advisorMsg, assistantMsg("[SILENT]", "stop", "")))
	assert.False(t, lastState(t, o).Quiet, "结论有内容")
	f.frame(th, fmt.Sprintf(`{"type":"prompt_result","id":%q,"status":"completed","agentInvoked":true}`, frameID(t, cmd)))
	ends := o.turnEvents()
	assert.Equal(t, "proxy jp is down", ends[len(ends)-1].Text)
	assert.False(t, ends[len(ends)-1].Quiet)

	f.frame(th, `{"type":"session_settled"}`)
	cmd = deliverTagged(t, f, th, a, AutoMessage{Text: "check", Tag: "srn_e"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, agentEnd(true, assistantMsg("[SILENT]", "error", "rate limited")))
	assert.False(t, lastState(t, o).Quiet, "出错的回合")

	f.frame(th, `{"type":"session_settled"}`)
	cmd = deliverTagged(t, f, th, a, AutoMessage{Text: "check", Tag: "srn_m"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, agentEnd(true, assistantMsg("I would say [SILENT] but proxy jp is down", "stop", "")))
	assert.False(t, lastState(t, o).Quiet, "句中的标记")
}

func TestSilentReply(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"[SILENT]", true},
		{"  [silent]\n", true},
		{"[SILENT]\nnothing changed", true},
		{"all good\n\n[SILENT]  ", true},
		{"", false},
		{"SILENT", false},
		{"all good [SILENT]", false},
		{"a\n[SILENT]\nb", false},
	} {
		assert.Equal(t, tc.want, transcript.Silent(tc.text), "Silent(%q)", tc.text)
	}
}
