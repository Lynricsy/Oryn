package threads

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M46：当前回合的投递标签（turntag.go）。

type tagFixture struct {
	*fixture
	t  *testing.T
	th *thread
	a  *agentConn
}

func newTagFixture(t *testing.T) *tagFixture {
	f := newFixture(t, Config{})
	f.s.SetCoordinator(newFakeCoord())
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	return &tagFixture{fixture: f, t: t, th: th, a: a}
}

// deliver 以自动化身份投递一条带标签的消息并以成功应答受理；steer 为真时线程须在 working。返回命令帧。
func (g *tagFixture) deliver(text, tag string, steer bool) string {
	g.t.Helper()
	_, err := g.s.Deliver(g.ctx, g.th.id, AutoMessage{Text: text, Tag: tag, Steer: steer}, nil)
	require.NoError(g.t, err)
	frame := recvFrame(g.t, g.a)
	var m map[string]any
	require.NoError(g.t, json.Unmarshal([]byte(frame), &m))
	if steer {
		require.Equal(g.t, "steer", m["type"])
	}
	return frame
}

func (g *tagFixture) accept(frame string) {
	g.t.Helper()
	g.respond(g.th, frame, true, `{"agentInvoked":true}`)
}

func (g *tagFixture) owner(text string) {
	g.t.Helper()
	b, _ := json.Marshal(map[string]string{"type": "prompt", "message": text})
	require.NoError(g.t, g.s.Command(g.ctx, g.th.id, b, noReply))
	g.accept(recvFrame(g.t, g.a))
}

func (g *tagFixture) frame(s string) { g.s.onFrame(g.ctx, g.th, g.th.orbID, []byte(s)) }

// user 发出一条 user 输入（omp 注入消息时的 message_start）。
func (g *tagFixture) user(text string, steering bool) {
	m := map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}, "timestamp": 1}
	if steering {
		m["steering"] = true
	}
	b, _ := json.Marshal(map[string]any{"type": "message_start", "message": m})
	g.frame(string(b))
}

func (g *tagFixture) assistant() {
	g.frame(`{"type":"message_start","message":{"role":"assistant","content":[],"timestamp":2}}`)
}

func (g *tagFixture) tag() string {
	o, ok := g.s.TurnOrigin(g.th.id)
	require.True(g.t, ok)
	return o.TurnTag
}

const (
	srnText = "[Oryn schedule · automatic] daily inbox\nsummarize mail"
	rmText  = "[Oryn room Launch (ab12) · owner — messages from the room, not typed to you by the owner]\n#3 owner (owner): @Alice go"
	rmTag   = "rm_01J_w1_d2_s2"
)

func TestTurnTag(t *testing.T) {
	cases := []struct {
		name string
		run  func(g *tagFixture)
		want string
	}{
		{"空闲时投递，开回合的 user 输入认出标签", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
		}, rmTag},
		{"followUp 排队：先跑的私聊自动回合不是排着的房间回合", func(g *tagFixture) {
			g.accept(g.deliver(srnText, "srn_1", false))
			g.frame(`{"type":"agent_start"}`)
			g.accept(g.deliver(rmText, rmTag, false))
			g.user(srnText, false)
		}, "srn_1"},
		{"followUp 注入同一个 run：房间回合的 user 输入出现后才是它", func(g *tagFixture) {
			g.accept(g.deliver(srnText, "srn_1", false))
			g.frame(`{"type":"agent_start"}`)
			g.accept(g.deliver(rmText, rmTag, false))
			g.user(srnText, false)
			g.assistant()
			g.user(rmText, false)
		}, rmTag},
		{"每条一个 run：yield 后到下一条 user 输入之前归属不明", func(g *tagFixture) {
			g.accept(g.deliver(srnText, "srn_1", false))
			g.frame(`{"type":"agent_start"}`)
			g.accept(g.deliver(rmText, rmTag, false))
			g.user(srnText, false)
			g.assistant()
			g.frame(agentEnd(true, assistantMsg("done", "stop", "")))
			g.frame(`{"type":"agent_start"}`)
		}, ""},
		{"不 yield 的 agent_end（重试）保留标签", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
			g.frame(`{"type":"agent_end","isTerminal":false,"yielded":false,"messages":[]}`)
		}, rmTag},
		{"下发 steer 即归属不明", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
			g.accept(g.deliver("[Oryn report · automatic] thread done", "rep_1", true))
		}, ""},
		{"回合在跑时下发没写明方式的 prompt：同样会并入，归属不明", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
			g.owner("please check")
		}, ""},
		{"steer 并入后仍归属不明", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
			g.accept(g.deliver("[Oryn report · automatic] thread done", "rep_1", true))
			g.assistant()
			g.user("[Oryn report · automatic] thread done", true)
		}, ""},
		{"同一批注入多条 user 输入", func(g *tagFixture) {
			g.accept(g.deliver(srnText, "srn_1", false))
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
			g.user(srnText, false)
		}, ""},
		{"无标签的主人消息", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.owner("please check")
			g.frame(`{"type":"agent_start"}`)
			g.user("please check", false)
		}, ""},
		{"认不出的 user 输入", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user("something else", false)
		}, ""},
		{"omp 改写了正文：按首行认", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user("[Oryn room Launch (ab12) · owner — messages from the room, not typed to you by the owner]\n#3 owner (owner): @Alice (expanded) go", false)
		}, rmTag},
		{"首行能认成两个不同标签：归属不明", func(g *tagFixture) {
			g.accept(g.deliver(srnText, "srn_1", false))
			g.accept(g.deliver("[Oryn schedule · automatic] daily inbox\nsecond run", "srn_2", false))
			g.frame(`{"type":"agent_start"}`)
			g.user("[Oryn schedule · automatic] daily inbox\nrewritten", false)
		}, ""},
		{"失败应答的投递不再认领", func(g *tagFixture) {
			g.respondErr(g.th, g.deliver(rmText, rmTag, false), "boom")
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
		}, ""},
		{"session_settled 清空登记", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"session_settled"}`)
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
		}, ""},
		{"agent 重启：旧进程的登记与标签作废", func(g *tagFixture) {
			g.accept(g.deliver(rmText, rmTag, false))
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
			require.Equal(g.t, rmTag, g.tag())
			g.th.mu.Lock()
			g.s.endProcLocked(g.th, "agent_exited")
			g.th.mu.Unlock()
			require.Equal(g.t, "", g.tag())
			g.frame(`{"type":"agent_start"}`)
			g.user(rmText, false)
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newTagFixture(t)
			tc.run(g)
			assert.Equal(t, tc.want, g.tag())
		})
	}
}

// 宿主工具调用带上当前回合的实际标签。
func TestHostToolCallTurnTag(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	g := &tagFixture{fixture: f, t: t, th: th, a: a}

	g.accept(g.deliver(srnText, "srn_1", false))
	g.frame(`{"type":"agent_start"}`)
	g.accept(g.deliver(rmText, rmTag, false))
	call := func(id string) HostToolCall {
		g.frame(fmt.Sprintf(`{"type":"host_tool_call","id":%q,"toolCallId":"tc","toolName":"update_profile","arguments":{}}`, id))
		c := <-coord.calls
		_ = recvFrame(t, a)
		return c
	}
	assert.Equal(t, "", call("h-0").TurnTag, "agent_start 之后、user 输入之前归属不明")
	g.user(srnText, false)
	c := call("h-1")
	assert.Equal(t, "srn_1", c.TurnTag)
	assert.False(t, c.OwnerTurn)
	g.assistant()
	g.user(rmText, false)
	assert.Equal(t, rmTag, call("h-2").TurnTag)
}
