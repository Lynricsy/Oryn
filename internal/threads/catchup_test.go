package threads

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/link"
)

const catchUpAsk = `{"type":"extension_ui_request","id":"ui-1","method":"select","title":"t","options":["a","b"]}`

// catchUpAgent 是一条由用例逐行控制的 agent 流。
type catchUpAgent struct {
	t     *testing.T
	st    *link.Stream
	in    <-chan string
	ended chan struct{}
}

func openAgent(l *agentLink, th *thread, proc string) *catchUpAgent {
	l.f.t.Helper()
	st, in, ended := l.open(th, proc, 0)
	require.Equal(l.f.t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(l.f.t, in))))
	return &catchUpAgent{l.f.t, st, in, ended}
}

func (a *catchUpAgent) start(lost bool) {
	writeLine(a.t, a.st, string(agentlink.EncodeStart(1, lost)))
}

// quiet 断言一会儿之内没有消息写过来；期间的查询不应答，留着返回。
func (a *catchUpAgent) quiet() (asked []string) {
	a.t.Helper()
	for {
		select {
		case l := <-a.in:
			typ, id, _ := frameHeader(json.RawMessage(l))
			require.False(a.t, messageCommands[typ], "状态还没补齐就写出了 %s", l)
			if typ == "get_state" {
				asked = append(asked, id)
			}
		case <-time.After(150 * time.Millisecond):
			return asked
		}
	}
}

func (a *catchUpAgent) state(id string) {
	writeLine(a.t, a.st, fmt.Sprintf(`{"type":"response","id":%q,"command":"get_state","success":true,"data":{"isStreaming":true,"isSettled":false}}`, id))
}

// messages 收 n 条消息，途中的查询都应答。
func (a *catchUpAgent) messages(n int) (out []string) {
	a.t.Helper()
	for len(out) < n {
		l := nextLine(a.t, a.in)
		typ, id, _ := frameHeader(json.RawMessage(l))
		if typ == "get_state" {
			a.state(id)
		}
		if messageCommands[typ] {
			out = append(out, l)
		}
	}
	return lanesOf(out)
}

// 三种来源各发一条没写明方式的，再加一条页面上写明插话的。
func mixedSends(f *fixture, th *thread) {
	f.t.Helper()
	require.NoError(f.t, f.s.CommandKeyed(f.ctx, th.id, "catch-key-1", prompt("分享"), nil))
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "派活", Steer: true, InOrder: true}, nil)
	require.NoError(f.t, err)
	f.sendKeyed(th.id, "catch-key-3", promptText("页面"), noReply)
}

// 主人正要作答时控制面重启：重放的提问还没读到就来的消息，等读到再定方式，不撤掉提问。
func TestMessagesWaitForReplayedAsk(t *testing.T) {
	for _, before := range []bool{true, false} { // 消息在流接上之前就受理，还是接上之后、提问重放之前
		t.Run(fmt.Sprintf("接上之前受理=%v", before), func(t *testing.T) {
			old := newFixture(t, Config{})
			orb := old.orb("ready")
			id := old.thread(orb, StateAwaitingInput).id
			f := old.restart()
			th, err := f.s.get(f.ctx, id)
			require.NoError(t, err)
			if before {
				mixedSends(f, th)
			}
			l := newAgentLink(f, orb)
			a := openAgent(l, th, "b.1")
			f.agentStatus(th, "ready")
			if !before {
				mixedSends(f, th)
			}
			a.quiet()
			a.start(true)
			asked := a.quiet()
			require.NotEmpty(t, asked)
			writeLine(t, a.st, catchUpAsk)
			a.quiet()
			for _, q := range asked {
				a.state(q)
			}
			assert.Equal(t, []string{"分享 followUp", "派活 followUp", "页面 followUp"}, a.messages(3))
		})
	}
}

// 断线期间开始的提问也一样：重连后帧还没读完，不能插话；读完发现没有提问，照旧插话，先后不变。
func TestMessagesWaitForReconnect(t *testing.T) {
	for _, tc := range []struct {
		name      string
		lost, ask bool
		want      string
	}{{"补发的帧里有提问", false, true, "followUp"}, {"丢帧后重放提问", true, true, "followUp"}, {"没有提问", false, false, "steer"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			orb := f.orb("ready")
			th := f.thread(orb, StateIdle)
			l := newAgentLink(f, orb)
			a := openAgent(l, th, "b.1")
			f.agentStatus(th, "ready")
			a.start(false)
			writeLine(t, a.st, `{"type":"agent_start"}`)
			for _, q := range a.quiet() {
				a.state(q)
			}
			_ = a.st.Close()
			waitEnded(t, a.ended)

			mixedSends(f, th)
			b := openAgent(l, th, "b.1")
			f.agentStatus(th, "ready")
			b.quiet()
			writeLine(t, b.st, string(agentlink.EncodeStart(3, tc.lost)))
			if tc.ask {
				writeLine(t, b.st, catchUpAsk)
			}
			asked := b.quiet()
			require.NotEmpty(t, asked)
			// 查询没应答又断线：从头再来，消息还在
			_ = b.st.Close()
			waitEnded(t, b.ended)
			c := openAgent(l, th, "b.1")
			f.agentStatus(th, "ready")
			writeLine(t, c.st, string(agentlink.EncodeStart(4, false)))
			assert.Equal(t, []string{"分享 " + tc.want, "派活 " + tc.want, "页面 " + tc.want}, c.messages(3))
		})
	}
}

// 流中途声明丢帧：之前那次查询的应答不算数，等这一次的。
func TestLostFramesHoldMessagesAgain(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := openAgent(newAgentLink(f, orb), th, "b.1")
	f.agentStatus(th, "ready")
	a.start(false)
	writeLine(t, a.st, `{"type":"agent_start"}`)
	first := a.quiet()
	require.NotEmpty(t, first)
	writeLine(t, a.st, string(agentlink.EncodeStart(5, true)))
	second := a.quiet()
	require.NotEmpty(t, second)
	mixedSends(f, th)
	for _, q := range first {
		a.state(q)
	}
	a.quiet()
	writeLine(t, a.st, catchUpAsk)
	for _, q := range second {
		a.state(q)
	}
	assert.Equal(t, []string{"分享 followUp", "派活 followUp", "页面 followUp"}, a.messages(3))
}

// 查询一直没有应答时，停止照样能写出去，消息留着；进程换了就送给新进程。
func TestUnansweredCatchUpDoesNotBlockStop(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)
	a := openAgent(l, th, "b.1")
	f.agentStatus(th, "ready")
	a.start(false)
	writeLine(t, a.st, `{"type":"agent_start"}`)
	mixedSends(f, th)
	a.quiet()
	f.abort(th)
	require.Eventually(t, func() bool {
		typ, _, _ := frameHeader(json.RawMessage(nextLine(t, a.in)))
		return typ == "abort"
	}, 5*time.Second, time.Millisecond)
	a.quiet()

	b := openAgent(l, th, "b.2")
	f.agentStatus(th, "ready")
	b.start(false)
	assert.Equal(t, []string{"分享 steer", "派活 steer", "页面 steer"}, b.messages(3))
}
