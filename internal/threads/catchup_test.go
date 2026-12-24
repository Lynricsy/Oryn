package threads

import (
	"encoding/json"
	"fmt"
	"strings"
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

// caughtUp 应答 frames 里最后那次查询，让扣住的消息放行。
func (f *fixture) caughtUp(th *thread, frames []string) {
	f.t.Helper()
	var ask string
	for _, l := range frames {
		if typ, _, _ := frameHeader(json.RawMessage(l)); typ == "get_state" {
			ask = l
		}
	}
	require.NotEmpty(f.t, ask, "没有查询状态")
	f.respond(th, ask, true, `{}`)
}

// next 收下一条 typ 类型的命令，途中的都不应答；返回它与它之前的。
func (a *catchUpAgent) next(typ string) (got string, before []string) {
	a.t.Helper()
	for {
		l := nextLine(a.t, a.in)
		if h, _, _ := frameHeader(json.RawMessage(l)); h == typ {
			return l, before
		}
		before = append(before, l)
	}
}

func (a *catchUpAgent) answer(ask, data string) {
	_, id, _ := frameHeader(json.RawMessage(ask))
	writeLine(a.t, a.st, fmt.Sprintf(`{"type":"response","id":%q,"command":"get_state","success":true,"data":%s}`, id, data))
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

// agent 崩溃后，新进程的流先于 starting、ready 接上：消息照样送出去。
func TestCatchUpWhenStreamPrecedesStatus(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)
	a := openAgent(l, th, "b.1")
	f.agentStatus(th, "ready")
	a.start(false)
	ask, _ := a.next("get_state")
	a.answer(ask, `{"isStreaming":false,"isSettled":true}`)
	f.crashExit(th, 2)

	b := openAgent(l, th, "b.2")
	b.start(false)
	asked := b.quiet()
	f.agentStatus(th, "starting")
	f.agentStatus(th, "ready")
	mixedSends(f, th)
	require.NotEmpty(t, asked, "接上流就查询，不等状态")
	for _, q := range asked {
		b.state(q)
	}
	assert.Len(t, b.messages(3), 3)
}

// 回合中途崩溃：重启的 agent 先答「空闲」，自动续跑照样执行。
func TestCatchUpKeepsCrashResume(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	f.agentStatus(th, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp})
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "scheduled run", Tag: "srn_crash"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	f.crashExit(th, 2)

	f.agentStatus(th, "starting")
	b := openAgent(newAgentLink(f, th.orbID), th, "b.2")
	f.agentStatus(th, "ready")
	b.start(false)
	const rest = `{"isStreaming":false,"isSettled":true}`
	ask, _ := b.next("get_state")
	b.answer(ask, rest)
	ask, _ = b.next("get_state")
	b.answer(ask, rest)
	resume, _ := b.next("prompt")
	assert.Contains(t, resume, "[Oryn auto-resume")
	th.mu.Lock()
	defer th.mu.Unlock()
	assert.NotEqual(t, StateError, f.s.status(th))
}

// 没选过模型的线程：agent 答出它在用的默认模型，不能记成主人选的。
func TestCatchUpKeepsStartupModel(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := openAgent(newAgentLink(f, th.orbID), th, "b.1")
	f.agentStatus(th, "ready")
	a.start(true)
	ask, _ := a.next("get_state")
	a.answer(ask, `{"model":{"provider":"anthropic","id":"claude-opus-5-5"},"isStreaming":false,"isSettled":true}`)
	mark, _ := a.next("oryn_mark_session_start")
	assert.Contains(t, mark, `"explicitModel":false`)
}

// 复制来的线程：接上流时 agent 还开着源会话，它答的状态不写进这条线程；分叉照样先于别的命令。
func TestCatchUpBeforeFork(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	th.mu.Lock()
	th.forkEntry = "e1"
	th.mu.Unlock()
	f.agentStatus(th, "starting")
	a := openAgent(newAgentLink(f, th.orbID), th, "b.1")
	a.start(false)
	mixedSends(f, th)
	ask, _ := a.next("get_state")
	a.answer(ask, `{"model":{"provider":"anthropic","id":"claude-opus-5-5"},"isStreaming":true,"isSettled":false}`)
	a.quiet()
	th.mu.Lock()
	assert.Nil(t, th.model)
	assert.False(t, th.live.working)
	th.mu.Unlock()
	f.agentStatus(th, "ready")
	fork, before := a.next("fork")
	for _, l := range before {
		typ, _, _ := frameHeader(json.RawMessage(l))
		assert.Equal(t, "oryn_register_secret", typ, "分叉之前")
	}
	_, id, _ := frameHeader(json.RawMessage(fork))
	writeLine(t, a.st, fmt.Sprintf(`{"type":"response","id":%q,"command":"fork","success":true,"data":{"cancelled":false}}`, id))
	assert.Equal(t, []string{"分享 steer", "派活 steer", "页面 steer"}, a.messages(3))
}

// 等应答时环境进入冻结、随后没冻成，连接没断：消息照样送出；没有消息排着也要重新同步，否则作答与回合的结论一直停着。
func TestCatchUpSurvivesAbortedFreeze(t *testing.T) {
	for _, queued := range []bool{true, false} {
		t.Run(fmt.Sprintf("有消息=%v", queued), func(t *testing.T) {
			f := newFixture(t, Config{})
			orb := f.orb("ready")
			th := f.thread(orb, StateIdle)
			a := openAgent(newAgentLink(f, orb), th, "b.1")
			f.agentStatus(th, "ready")
			a.start(true)
			if queued {
				mixedSends(f, th)
			}
			ask, _ := a.next("get_state")
			setOrb := func(state string) {
				_, err := f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET state = ? WHERE id = ?`, state, orb)
				require.NoError(t, err)
				f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: orb, Kind: orbEventResync})
			}
			setOrb("freezing")
			a.answer(ask, `{"isStreaming":false,"isSettled":true}`)
			a.quiet()
			setOrb("ready")
			if queued {
				assert.Len(t, a.messages(3), 3)
				return
			}
			ask, _ = a.next("get_state")
			a.answer(ask, `{"isStreaming":false,"isSettled":true}`)
			require.Eventually(t, func() bool {
				th.mu.Lock()
				defer th.mu.Unlock()
				return !th.unsynced
			}, 5*time.Second, 10*time.Millisecond)
		})
	}
}

// 断线时回合正在跑，这时派来一条，断线期间 agent 又问了主人：受理那一刻的状态已经过时，不能照它插话。
func TestDeliverWhileDisconnected(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)
	a := openAgent(l, th, "b.1")
	f.agentStatus(th, "ready")
	a.start(false)
	ask, _ := a.next("get_state")
	a.state(func() string { _, id, _ := frameHeader(json.RawMessage(ask)); return id }())
	ask, _ = a.next("get_state")
	a.state(func() string { _, id, _ := frameHeader(json.RawMessage(ask)); return id }())
	writeLine(t, a.st, `{"type":"agent_start"}`)
	a.quiet()
	th.mu.Lock()
	require.Equal(t, StateWorking, f.s.status(th))
	th.mu.Unlock()
	_ = a.st.Close()
	waitEnded(t, a.ended)

	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "派活", Steer: true, InOrder: true}, nil)
	require.NoError(t, err)
	b := openAgent(l, th, "b.1")
	f.agentStatus(th, "ready")
	b.start(false)
	writeLine(t, b.st, catchUpAsk)
	assert.Equal(t, []string{"派活 followUp"}, b.messages(1))
}

// 一直等不到应答：到时限照样送出，都排在后面、不撤提问；迟到的应答不会再送一遍，之后来的恢复插话。
func TestCatchUpLimit(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.catchUpLimit = 50 * time.Millisecond
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)
	a := openAgent(l, th, "b.1")
	f.agentStatus(th, "ready")
	a.start(false)
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "limit-key-1", prompt("一"), nil))
	ask, before := a.next("prompt")
	assert.Contains(t, ask, `"streamingBehavior":"followUp"`)
	var first string
	for _, l := range before {
		if typ, _, _ := frameHeader(json.RawMessage(l)); typ == "get_state" && first == "" {
			first = l
		}
	}
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "limit-key-2", prompt("二"), nil))
	two, _ := a.next("prompt")
	assert.Contains(t, two, `"streamingBehavior":"followUp"`, "还没确认")
	a.answer(first, `{"isStreaming":true,"isSettled":false}`)
	a.quiet()
	th.mu.Lock()
	assert.False(t, th.unsure)
	th.mu.Unlock()

	// 又断线：重新等一次，旧流上的时限与应答都不算数
	_ = a.st.Close()
	waitEnded(t, a.ended)
	f.s.catchUpLimit = time.Hour
	b := openAgent(l, th, "b.1")
	f.agentStatus(th, "ready")
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "limit-key-3", prompt("三"), nil))
	b.start(false)
	var asked string // 没被确认读入的命令行按协议原样重发，它们不算
	for wait := time.After(150 * time.Millisecond); wait != nil; {
		select {
		case l := <-b.in:
			assert.NotContains(t, l, "三", "新的一次还没补齐")
			if typ, _, _ := frameHeader(json.RawMessage(l)); typ == "get_state" {
				asked = l
			}
		case <-wait:
			wait = nil
		}
	}
	b.answer(asked, `{"isStreaming":true,"isSettled":false}`)
	third, _ := b.next("prompt")
	assert.Contains(t, third, "三")
	assert.Contains(t, third, `"streamingBehavior":"followUp"`, "前两条还没读到，跟着排")
}

// 撤回正在进行时丢帧：撤回完照样重新同步。
func TestLostFramesDuringRecallStillSync(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	th.mu.Lock()
	th.recalling = true
	th.mu.Unlock()
	f.s.onFramesLost(f.ctx, th)
	f.caughtUp(th, sent(a))
	th.mu.Lock()
	th.recalling = false
	f.s.onReadyLocked(f.ctx, th)
	unsynced := th.unsynced
	th.mu.Unlock()
	require.True(t, unsynced)
	f.caughtUp(th, sent(a))
	th.mu.Lock()
	defer th.mu.Unlock()
	assert.False(t, th.unsynced)
}

// 等应答时取回其中一条：只取回那一条，其余照常送出。
func TestReturnWhileCatchingUp(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := openAgent(newAgentLink(f, orb), th, "b.1")
	f.agentStatus(th, "ready")
	a.start(false)
	mixedSends(f, th)
	ask, _ := a.next("get_state")
	res, err := f.s.ReturnWaiting(f.ctx, th.id, []string{"catch-key-1"})
	require.NoError(t, err)
	require.Len(t, res, 1)
	a.answer(ask, `{"isStreaming":false,"isSettled":true}`)
	assert.Equal(t, []string{"派活 steer", "页面 steer"}, a.messages(2))
	a.quiet()
}

// 时限与应答、换流的各种先后：只放行一次，次序不变，正等主人作答的提问不撤，没写明方式的都排在后面。时限由用例触发，不真等。
func TestCatchUpLimitRaces(t *testing.T) {
	behind := []string{"分享 followUp", "派活 followUp", "页面 followUp"}
	type scene struct {
		f    *fixture
		th   *thread
		l    *agentLink
		a    *catchUpAgent
		n    uint64
		asks []string
	}
	var asked []string
	// attach 接上一条流：起始行、提问，三条消息已在等；查询先不应答。
	attach := func(t *testing.T, sc *scene) {
		sc.a = openAgent(sc.l, sc.th, "b.1")
		sc.f.agentStatus(sc.th, "ready")
		sc.a.start(true)
		writeLine(t, sc.a.st, catchUpAsk)
		require.Eventually(t, func() bool { return sc.f.hasUI(sc.th, "ui-1") }, 5*time.Second, time.Millisecond)
		sc.asks = nil
		for wait := time.After(100 * time.Millisecond); wait != nil; {
			select {
			case l := <-sc.a.in:
				typ, id, _ := frameHeader(json.RawMessage(l))
				if typ == "get_state" {
					sc.asks = append(sc.asks, id)
				}
			case <-wait:
				wait = nil
			}
		}
		require.NotEmpty(t, sc.asks)
		sc.asks = sc.asks[len(sc.asks)-1:] // 旧流上没被确认读入的查询按协议原样重发，在前面
		assert.NotContains(t, asked, sc.asks[0], "这条流上自己问一次")
		asked = append(asked, sc.asks[0])
		sc.th.mu.Lock()
		sc.n = sc.th.catchUp
		assert.True(t, sc.th.catchingUp)
		assert.Equal(t, sc.n, sc.th.catchUpTimed, "这条流上自己计时")
		sc.th.mu.Unlock()
	}
	setup := func(t *testing.T) *scene {
		f := newFixture(t, Config{})
		f.s.catchUpLimit = time.Hour
		orb := f.orb("ready")
		sc := &scene{f: f, th: f.thread(orb, StateAwaitingInput), l: newAgentLink(f, orb)}
		attach(t, sc)
		mixedSends(f, sc.th)
		sc.a.quiet()
		return sc
	}
	// once 断言三条各写出一次、按序、都排在后面，提问还在。
	once := func(t *testing.T, sc *scene) {
		assert.Equal(t, behind, sc.a.messages(3))
		sc.a.quiet()
		assert.True(t, sc.f.hasUI(sc.th, "ui-1"), "提问没有被撤")
	}
	t.Run("先到时限，应答随后才到", func(t *testing.T) {
		sc := setup(t)
		sc.f.s.expireCatchUp(sc.th, sc.n)
		assert.Equal(t, behind, sc.a.messages(3))
		sc.a.state(sc.asks[0])
		sc.a.quiet()
		assert.True(t, sc.f.hasUI(sc.th, "ui-1"))
	})
	t.Run("先到应答，时限随后才到", func(t *testing.T) {
		sc := setup(t)
		sc.a.state(sc.asks[0])
		assert.Equal(t, behind, sc.a.messages(3))
		sc.f.s.expireCatchUp(sc.th, sc.n)
		sc.a.quiet()
		sc.th.mu.Lock()
		assert.False(t, sc.th.unsure, "已确认过，不退回去")
		sc.th.mu.Unlock()
		assert.True(t, sc.f.hasUI(sc.th, "ui-1"))
	})
	t.Run("同时到", func(t *testing.T) {
		for range 8 {
			sc := setup(t)
			done := make(chan struct{})
			go func() { sc.f.s.expireCatchUp(sc.th, sc.n); close(done) }()
			sc.a.state(sc.asks[0])
			<-done
			once(t, sc)
		}
	})
	t.Run("等待途中换流：旧的时限与应答不替新流放行", func(t *testing.T) {
		sc := setup(t)
		old, oldAsk, oldN := sc.a, sc.asks[0], sc.n
		attach(t, sc)
		require.NotEqual(t, oldN, sc.n)
		sc.f.s.expireCatchUp(sc.th, oldN)
		sc.a.state(oldAsk) // 重发的旧查询先答
		_ = old.st.Close()
		sc.a.quiet()
		sc.a.state(sc.asks[0])
		once(t, sc)
	})
	t.Run("放行后又断开重连：重新扣住", func(t *testing.T) {
		sc := setup(t)
		sc.f.s.expireCatchUp(sc.th, sc.n)
		assert.Equal(t, behind, sc.a.messages(3))
		_ = sc.a.st.Close()
		waitEnded(t, sc.a.ended)
		attach(t, sc)
		require.NoError(t, sc.f.s.CommandKeyed(sc.f.ctx, sc.th.id, "race-key-4", prompt("又一条"), nil))
		for wait := time.After(150 * time.Millisecond); wait != nil; { // 没被确认读入的前三条按协议原样重发，不算
			select {
			case l := <-sc.a.in:
				assert.NotContains(t, l, "又一条", "这条流上还没补齐")
			case <-wait:
				wait = nil
			}
		}
		sc.a.state(sc.asks[0])
		last, _ := sc.a.next("prompt")
		for !strings.Contains(last, "又一条") {
			last, _ = sc.a.next("prompt")
		}
		assert.Contains(t, last, `"streamingBehavior":"followUp"`)
		assert.True(t, sc.f.hasUI(sc.th, "ui-1"))
	})
}
