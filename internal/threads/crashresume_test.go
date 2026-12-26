package threads

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// crashExit 模拟 orbd 报回合中途崩溃：exited 带 restartsLeft 与 interrupted。
func (f *fixture) crashExit(th *thread, left int) {
	f.t.Helper()
	code, tail, yes := 134, "panic: boom", true
	p, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{
		ThreadID: th.id, Status: "exited", ExitCode: &code, StderrTail: &tail, RestartsLeft: &left, Interrupted: &yes,
	})
	f.s.onAgentStatus(f.ctx, th.orbID, p)
}

// restartAgent 模拟 orbd 自重启出的新进程：starting → 新流挂上 a2 → ready。
func (f *fixture) restartAgent(th *thread, a2 *agentConn) {
	f.t.Helper()
	f.agentStatus(th, "starting")
	th.mu.Lock()
	th.agent = a2
	th.mu.Unlock()
	f.agentStatus(th, "ready")
}

// sentOf 取走写到 a 上的帧（同 sent），返回其中含 substr 的（按写出顺序）。
func sentOf(a *agentConn, substr string) []string {
	var out []string
	for _, s := range sent(a) {
		if strings.Contains(s, substr) {
			out = append(out, s)
		}
	}
	return out
}

// issue #9：带标签的回合（另有一条带标签的 steer）在工具调用途中 agent 崩溃。还会重启时先不结算、线程保持 working；
// 新进程就绪后先 get_state、再投递 Oryn 自动续跑消息，静止快照不结算任何被接手的标签。续跑的回合又崩溃时不再续跑：
// 全部标签以 agent_crashed 结算，线程进入 error（Thread.error 的 agent_crashed）；下一个回合开始时清除。
func TestCrashMidTurnAutoResume(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	f.agentStatus(th, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp}) // 预热 orb 状态缓存（ready）
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "scheduled run", Tag: "srn_crash"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	runTool(f, th)
	steer := deliverTagged(t, f, th, a, AutoMessage{Text: "also this", Tag: "rep_steer", Steer: true})
	require.Contains(t, steer, `"type":"steer"`)
	f.respond(th, steer, true, "")

	f.crashExit(th, 2)
	assert.Empty(t, o.turnEvents(), "排定了续跑：被打断回合的标签先不结算")
	assert.Equal(t, StateWorking, f.s.status(th), "重启间隙仍算在跑")

	a2 := fakeAgent(64)
	f.restartAgent(th, a2)
	all := sent(a2)
	getState, resume := -1, -1
	for i, s := range all {
		switch {
		case strings.Contains(s, `"get_state"`) && getState < 0:
			getState = i
		case strings.Contains(s, "[Oryn auto-resume · automatic]"):
			require.Equal(t, -1, resume, "只续跑一次")
			resume = i
		}
	}
	require.GreaterOrEqual(t, getState, 0)
	require.Greater(t, resume, getState, "续跑消息排在 get_state 之后")
	assert.Contains(t, all[resume], "exit code 134")
	assert.NotContains(t, all[resume], "panic: boom", "续跑消息是公开可见的 user 消息，不带 stderr")

	// 重新同步的快照是续跑之前的静止状态：不得把续跑接手的任何标签（含 steer 的）当作已结束
	f.respond(th, all[getState], true, `{"isStreaming":false,"isSettled":true}`)
	assert.Empty(t, o.turnEvents())
	f.respond(th, all[resume], true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)

	// 续跑的回合又崩溃：不再续跑
	f.crashExit(th, 1)
	require.Len(t, o.turnEvents(), 2)
	for _, ev := range o.turnEvents() {
		assert.Equal(t, TurnError, ev.Status, ev.Tag)
		assert.Equal(t, crashErrorReason, ev.Error, ev.Tag)
	}
	assert.ElementsMatch(t, []string{"srn_crash", "rep_steer"}, []string{o.turnEvents()[0].Tag, o.turnEvents()[1].Tag})
	assert.Equal(t, StateError, f.s.status(th))
	e := f.s.agentCrashError(th.id)
	require.NotNil(t, e)
	assert.Equal(t, apigen.AgentCrashed, e.Kind)
	assert.Equal(t, "panic: boom", e.Reason)
	require.NotNil(t, e.Detail)
	assert.Equal(t, "134", *e.Detail)

	a3 := fakeAgent(64)
	f.restartAgent(th, a3)
	assert.Empty(t, sentOf(a3, "[Oryn auto-resume"), "这段活动已续跑过一次")
	assert.Equal(t, StateError, f.s.status(th), "新进程就绪不清除：等下一个回合")

	f.frame(th, `{"type":"agent_start"}`)
	assert.Nil(t, f.s.agentCrashError(th.id))
	assert.Equal(t, StateWorking, f.s.status(th))
}

// 续跑接手两个标签、续跑的回合正常结束：prompt 的标签随 prompt_result、steer 的标签随终态 agent_end，各以 completed 结算一次。
func TestCrashResumeSettlesAllTagsWithResumedTurn(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	f.agentStatus(th, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp})
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "scheduled run", Tag: "srn_a"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	f.respond(th, deliverTagged(t, f, th, a, AutoMessage{Text: "steer", Tag: "rep_b", Steer: true}), true, "")
	f.crashExit(th, 2)

	a2 := fakeAgent(64)
	f.restartAgent(th, a2)
	all := sent(a2)
	var getState, resume string
	for _, s := range all {
		switch {
		case strings.Contains(s, `"get_state"`) && getState == "":
			getState = s
		case strings.Contains(s, "[Oryn auto-resume"):
			resume = s
		}
	}
	require.NotEmpty(t, resume)
	f.respond(th, getState, true, `{"isStreaming":false,"isSettled":true}`)
	f.respond(th, resume, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, agentEnd(true, assistantMsg("recovered", "stop", "")))
	f.frame(th, `{"type":"prompt_result","id":"`+frameID(t, resume)+`","status":"completed","agentInvoked":true}`)
	byTag := map[string]TurnEvent{}
	for _, ev := range o.turnEvents() {
		byTag[ev.Tag] = ev
	}
	require.Len(t, o.turnEvents(), 2)
	assert.Equal(t, TurnEvent{ThreadID: th.id, Tag: "srn_a", Status: TurnCompleted, Text: "recovered", HasText: true}, byTag["srn_a"])
	assert.Equal(t, TurnEvent{ThreadID: th.id, Tag: "rep_b", Status: TurnCompleted, Text: "recovered", HasText: true}, byTag["rep_b"])
}

// 续跑排定后、新进程就绪前重启用尽：续跑作罢，标签以 agent_crashed 结算。
func TestCrashResumeDroppedWhenRestartsExhausted(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	f.agentStatus(th, "ready")
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "run", Tag: "srn_gone"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)

	f.crashExit(th, 1)
	assert.Empty(t, o.turnEvents())
	code, tail, left := 2, "spawn failed", 0
	p, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited", ExitCode: &code, StderrTail: &tail, RestartsLeft: &left})
	f.s.onAgentStatus(f.ctx, th.orbID, p)
	require.Len(t, o.turnEvents(), 1)
	assert.Equal(t, TurnEvent{ThreadID: th.id, Tag: "srn_gone", Status: TurnError, Error: crashErrorReason}, o.turnEvents()[0])
	assert.Equal(t, StateError, f.s.status(th))
	assert.NotNil(t, f.s.agentCrashError(th.id))
}

// 主人在重启间隙发了消息：由它接着对话，不再自动续跑；被打断回合的标签以 agent_crashed 结算。
func TestCrashResumeYieldsToOwnerMessage(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	f.agentStatus(th, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp}) // 预热 orb 状态缓存（ready）
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "run", Tag: "srn_owner"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	f.crashExit(th, 2)

	f.agentStatus(th, "starting")
	err := f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"carry on"}`), nil)
	require.NoError(t, err)
	a2 := fakeAgent(64)
	th.mu.Lock()
	th.agent = a2
	th.mu.Unlock()
	f.agentStatus(th, "ready")

	out := strings.Join(sent(a2), "\n")
	assert.NotContains(t, out, "[Oryn auto-resume")
	assert.Equal(t, 1, strings.Count(out, "carry on"))
	require.Len(t, o.turnEvents(), 1)
	assert.Equal(t, TurnEvent{ThreadID: th.id, Tag: "srn_owner", Status: TurnError, Error: crashErrorReason}, o.turnEvents()[0])
}
