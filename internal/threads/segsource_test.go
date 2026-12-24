package threads

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 中止前的来源判断（segsource.go）：只有确知从静止开始的每条输入都是自动的，才允许中止。

const (
	settledFrame = `{"type":"session_settled"}`
	endFrame     = `{"type":"agent_end","messages":[]}`
	ownerPrompt  = `{"type":"prompt","message":"hi"}`
	streaming    = `{"isStreaming":true,"isSettled":false}`
	atRest       = `{"isStreaming":false,"isSettled":true}`
)

// refused 断言此刻中止被拒绝，什么也没下发。
func (g *stopFixture) refused(code string) {
	g.t.Helper()
	sent(g.a)
	res := g.stop()
	select {
	case r := <-res:
		assert.False(g.t, r.stopped)
		assert.Equal(g.t, code, stopCode(r.err))
	case f := <-g.a.out:
		g.t.Fatalf("应拒绝（%s），却下发了 %s", code, f)
	}
}

// stoppable 断言此刻可以中止。
func (g *stopFixture) stoppable() {
	g.t.Helper()
	sent(g.a)
	res := g.stop()
	g.respond(g.th, g.stopFrame(), true, `{"result":{"details":{"outcome":"stopped"}}}`)
	assert.Equal(g.t, stopResult{stopped: true}, <-res)
}

// steer 是协调者插一句话并被 agent 读到。
func (g *stopFixture) steer(ts int) {
	g.t.Helper()
	_, err := g.s.Deliver(g.ctx, g.th.id, AutoMessage{Text: "steer", Steer: true}, nil)
	require.NoError(g.t, err)
	f := g.next(`"message":"steer"`)
	g.respond(g.th, f, true, "")
	g.last = "steer"
	g.input(ts)
}

// next 取下一条含 substr 的命令，跳过其余的。
func (g *stopFixture) next(substr string) string {
	g.t.Helper()
	for {
		if f := recvFrame(g.t, g.a); strings.Contains(f, substr) {
			return f
		}
	}
}

// messageOf 取命令的正文。
func messageOf(t *testing.T, frame string) string {
	t.Helper()
	var m struct{ Message string }
	require.NoError(t, json.Unmarshal([]byte(frame), &m))
	return m.Message
}

// settle 结束当前这段活动。
func (g *stopFixture) settle() {
	g.frame(endFrame)
	g.frame(settledFrame)
}

// reload 模拟控制面重启：从库里重新加载线程，接回同一个 agent，get_state 以 state 作答。
func (g *stopFixture) reload(state string) {
	g.t.Helper()
	require.NoError(g.t, g.st.Q.SetThreadState(g.ctx, db.SetThreadStateParams{State: StateWorking, StateChangedAt: 1, ID: g.th.id}))
	g.s.mu.Lock()
	delete(g.s.threads, g.th.id)
	g.s.mu.Unlock()
	th, err := g.s.get(g.ctx, g.th.id)
	require.NoError(g.t, err)
	g.th, g.a = th, fakeAgent(64)
	attach(th, g.a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.spaceID = "spc_a"
	th.mu.Unlock()
	g.s.refreshState(th)
	g.respond(th, g.next(`"get_state"`), true, state)
}

// crash 让 agent 在回合中途崩溃并重启，返回自动续跑的消息（已被读到，新回合标识为 ts）。
func (g *stopFixture) crash(ts int) {
	g.t.Helper()
	g.agentStatus(g.th, "ready")
	g.s.handleOrbEvent(g.ctx, OrbEvent{OrbID: g.th.orbID, Kind: OrbEventLinkUp})
	sent(g.a)
	g.crashExit(g.th, 2)
	g.a = fakeAgent(64)
	g.restartAgent(g.th, g.a)
	g.respond(g.th, g.next(`"get_state"`), true, atRest)
	f := g.next("[Oryn auto-resume")
	g.respond(g.th, f, true, `{"agentInvoked":true}`)
	g.last = messageOf(g.t, f)
	g.begin(ts)
}

// A：控制面重启时主人的回合正在跑。来源没有记录，协调者插话不能把它变成自动的；这段活动结束后恢复正常。
func TestStopTurnAfterControlRestart(t *testing.T) {
	g := newStopFixture(t)
	g.owner(ownerPrompt)
	g.begin(1)
	g.reload(streaming)
	g.refused(CodeTurnUnknown)
	g.steer(2)
	g.refused(CodeTurnUnknown)

	g.settle()
	g.auto("a", "rep_1")
	g.begin(3)
	g.stoppable()
}

// 重启期间回合已经结束：get_state 说静止，之后协调者开的回合可以中止。
func TestStopTurnRestartedAtRest(t *testing.T) {
	g := newStopFixture(t)
	g.reload(atRest)
	g.auto("a", "rep_1")
	g.begin(1)
	g.stoppable()
}

// B：崩溃后的自动续跑继承原回合的来源。
func TestStopTurnAfterCrashResume(t *testing.T) {
	g := newStopFixture(t)
	g.owner(ownerPrompt)
	g.begin(1)
	g.crash(2)
	g.refused(CodeOwnerTurn)
	g.steer(3)
	g.refused(CodeOwnerTurn)

	g = newStopFixture(t)
	g.auto("a", "rep_1")
	g.begin(1)
	g.crash(2)
	g.stoppable()
}

// C：主人的消息已经发出，上一轮的 session_settled 才到。主人参与跟着那条消息走，直到它的那段活动结束。
func TestStopTurnLateSettle(t *testing.T) {
	for name, cmd := range map[string]struct {
		frame    string
		answered bool
	}{
		"应答已到":       {ownerPrompt, true},
		"应答还没到":      {ownerPrompt, false},
		"steer":      {`{"type":"steer","message":"hi"}`, true},
		"follow_up":  {`{"type":"follow_up","message":"hi"}`, true},
		"继续命令（没有正文）": {`{"type":"resume"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newStopFixture(t)
			g.auto("a", "rep_1")
			g.begin(1)
			g.frame(endFrame)
			sent(g.a)
			require.NoError(t, g.s.Command(g.ctx, g.th.id, []byte(cmd.frame), noReply))
			f := recvFrame(t, g.a)
			if cmd.answered {
				g.respond(g.th, f, true, `{"agentInvoked":true}`)
			}
			g.frame(settledFrame)
			if !cmd.answered {
				g.respond(g.th, f, true, `{"agentInvoked":true}`)
			}
			g.last = messageOf(t, f)
			g.begin(2)
			g.steer(3)
			g.refused(CodeOwnerTurn)

			g.settle()
			g.auto("b", "rep_2")
			g.begin(4)
			g.stoppable()
		})
	}
}

// 主人的消息被 omp 展开得认不出（技能）：那段活动拒绝中止，结束后不再影响协调者的下一轮。
func TestStopTurnRewrittenInput(t *testing.T) {
	g := newStopFixture(t)
	require.NoError(t, g.s.Command(g.ctx, g.th.id, []byte(`{"type":"prompt","message":"/skill:x"}`), noReply))
	f := recvFrame(t, g.a)
	g.respond(g.th, f, true, `{"agentInvoked":true}`)
	g.last = "展开后的技能正文"
	g.begin(1)
	g.steer(2)
	g.refused(CodeOwnerTurn)
	g.frame(endFrame)
	var cmd struct{ ID string }
	require.NoError(t, json.Unmarshal([]byte(f), &cmd))
	g.frame(`{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"completed"}`, cmd.ID)
	g.frame(settledFrame)
	g.auto("a", "rep_1")
	g.begin(3)
	g.stoppable()
}

// 组合：重启后来源不明的回合又崩溃续跑；来源不明期间主人插话；主人的消息撞上收尾后崩溃续跑。
func TestStopTurnCombinedSources(t *testing.T) {
	t.Run("重启后又崩溃续跑", func(t *testing.T) {
		g := newStopFixture(t)
		g.owner(ownerPrompt)
		g.begin(1)
		g.reload(streaming)
		g.crash(2)
		g.steer(3)
		g.refused(CodeTurnUnknown)
	})
	t.Run("来源不明期间主人插话", func(t *testing.T) {
		g := newStopFixture(t)
		g.reload(streaming)
		g.owner(`{"type":"steer","message":"hi"}`)
		g.input(2)
		g.steer(3)
		g.refused(CodeOwnerTurn)
		g.crash(4)
		g.refused(CodeOwnerTurn)
	})
	t.Run("撞上收尾后崩溃续跑", func(t *testing.T) {
		g := newStopFixture(t)
		g.auto("a", "rep_1")
		g.begin(1)
		g.frame(endFrame)
		sent(g.a)
		g.owner(ownerPrompt)
		g.frame(settledFrame)
		g.begin(2)
		g.crash(3)
		g.steer(4)
		g.refused(CodeOwnerTurn)
	})
}

// 没有经控制面的输入、没有记录就开始的 run、丢过帧：都分不清主人有没有参与。
func TestStopTurnUnseenInput(t *testing.T) {
	for name, setup := range map[string]func(g *stopFixture){
		"自动回合里出现认不出的输入": func(g *stopFixture) {
			g.auto("a", "rep_1")
			g.begin(1)
			g.last = "没有下发过的"
			g.input(2)
		},
		"静止时自己开始的 run": func(g *stopFixture) {
			g.last = "没有下发过的"
			g.begin(1)
			g.steer(2)
		},
		"没见到输入模型就开始回复": func(g *stopFixture) {
			g.frame(`{"type":"agent_start"}`)
			g.frame(`{"type":"message_start","message":{"role":"assistant","content":[],"timestamp":1}}`)
			g.steer(2)
		},
		"库里是静止、agent 其实在跑": func(g *stopFixture) {
			g.s.refreshState(g.th)
			g.respond(g.th, g.next(`"get_state"`), true, streaming)
			g.steer(2)
		},
		"丢过帧": func(g *stopFixture) {
			g.auto("a", "rep_1")
			g.begin(1)
			g.s.onFramesLost(g.ctx, g.th)
			g.caughtUp(g.th, []string{g.next(`"get_state"`)})
			g.respond(g.th, g.next(`"get_state"`), true, streaming)
			g.steer(2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newStopFixture(t)
			setup(g)
			g.refused(CodeTurnUnknown)
		})
	}
}
