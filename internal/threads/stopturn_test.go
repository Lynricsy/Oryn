package threads

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

type stopFixture struct {
	*fixture
	th *thread
	a  *agentConn
	n  int // Admit 的次数
	// last 是最近下发的正文：agent 读到的输入就是它。
	last string
}

func newStopFixture(t *testing.T) *stopFixture {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.spaceID = "spc_a"
	th.mu.Unlock()
	return &stopFixture{fixture: f, th: th, a: a}
}

func (g *stopFixture) frame(format string, args ...any) {
	g.s.onFrame(g.ctx, g.th, g.th.orbID, []byte(fmt.Sprintf(format, args...)))
}

// begin 让 agent 开始执行一条输入。
func (g *stopFixture) begin(ts int) {
	g.frame(`{"type":"agent_start"}`)
	g.input(ts)
}

func (g *stopFixture) input(ts int) {
	text, _ := json.Marshal(g.last)
	g.frame(`{"type":"message_start","message":{"role":"user","content":%s,"timestamp":%d}}`, text, ts)
}

func (g *stopFixture) auto(text, tag string) string {
	g.t.Helper()
	_, err := g.s.Deliver(g.ctx, g.th.id, AutoMessage{Text: text, Tag: tag}, nil)
	require.NoError(g.t, err)
	f := recvFrame(g.t, g.a)
	g.respond(g.th, f, true, `{"agentInvoked":true}`)
	g.last = text
	return f
}

func (g *stopFixture) owner(frame string) {
	g.t.Helper()
	require.NoError(g.t, g.s.Command(g.ctx, g.th.id, []byte(frame), noReply))
	f := recvFrame(g.t, g.a)
	g.respond(g.th, f, true, `{"agentInvoked":true}`)
	g.last = messageOf(g.t, f)
}

// coreTurn 是 Core 报一次当前回合（空串 = 没有）。
func (g *stopFixture) coreTurn(id string) {
	if id == "" {
		g.frame(`{"type":"oryn_turn","turn":null}`)
		return
	}
	g.frame(`{"type":"oryn_turn","turn":%q}`, id)
}

// turn 是客户端看到的当前回合标识。
func (g *stopFixture) turn() string {
	g.th.mu.Lock()
	defer g.th.mu.Unlock()
	return g.th.turn.id
}

// abort 是中止当前回合的命令。
func (g *stopFixture) abort() []byte {
	return fmt.Appendf(nil, `{"type":"abort","orynTurn":%q}`, g.turn())
}

type stopResult struct {
	stopped bool
	err     error
}

func (g *stopFixture) stop() <-chan stopResult {
	ch := make(chan stopResult, 1)
	go func() {
		ok, err := g.s.StopTurn(g.ctx, g.th.id, StopTurnParams{Conversation: "T-c", SpaceID: "spc_a", SpaceName: "A", Reason: "r",
			Admit: func() error { g.n++; return nil }})
		ch <- stopResult{ok, err}
	}()
	return ch
}

func stopCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// 命令带的是核对时的回合标识，且走 oryn_stop_turn 而不是不带标识的 abort；agent 说换了回合就不算中止，也不留来源记录。
func TestStopTurnBoundToTurn(t *testing.T) {
	g := newStopFixture(t)
	g.auto("one", "rep_1")
	g.begin(100)
	g.auto("two", "rep_2")
	g.input(200) // 同一段活动里注入的下一条
	res := g.stop()
	f := recvFrame(t, g.a)
	var cmd struct {
		Type, ToolName string
		Arguments      struct {
			Turn          int64
			Space, Reason string
		}
	}
	require.NoError(t, json.Unmarshal([]byte(f), &cmd))
	assert.Equal(t, "oryn_tool_call", cmd.Type)
	assert.Equal(t, "oryn_stop_turn", cmd.ToolName)
	assert.EqualValues(t, 200, cmd.Arguments.Turn, "绑定最近一条输入开的回合")
	assert.Equal(t, "A", cmd.Arguments.Space)
	g.respond(g.th, f, true, `{"result":{"details":{"outcome":"changed"}}}`)
	r := <-res
	assert.False(t, r.stopped)
	assert.Equal(t, CodeTurnChanged, stopCode(r.err))
	assert.Equal(t, 1, g.n)
	g.th.mu.Lock()
	assert.Empty(t, g.th.stops, "没有中止成，不能记成协调者中止")
	g.th.mu.Unlock()

	res = g.stop()
	g.respond(g.th, recvFrame(t, g.a), true, `{"result":{"details":{"outcome":"stopped"}}}`)
	r = <-res
	assert.True(t, r.stopped)
	require.NoError(t, r.err)
}

// 主人参与过的活动一律拒绝：主人开的回合、自动回合里主人插话或排队、主人发的推进类命令。来源不明与离开 Space 也拒绝；
// 拒绝时什么也不下发，不占限额。
// 协调者的停止不是 abort 命令，但同样会作废 agent 还在准备的消息：写出之前也要落库。
func TestStopTurnMarksUnsettledSends(t *testing.T) {
	g := newStopFixture(t)
	g.auto("one", "rep_1")
	g.begin(100)
	g.auto("two", "rep_2")
	res := g.stop()
	f := recvFrame(t, g.a)
	rows, err := g.st.Q.ListOpenThreadSends(g.ctx, g.th.id)
	require.NoError(t, err)
	stopped := map[string]bool{}
	for _, r := range rows {
		stopped[r.Tag] = r.Stopped != 0
	}
	assert.True(t, stopped["rep_2"], "%v", stopped)
	g.respond(g.th, f, true, `{"result":{"details":{"outcome":"stopped"}}}`)
	<-res
}

func TestStopTurnRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(g *stopFixture)
		code  string
	}{
		"主人开的回合":    {func(g *stopFixture) { g.owner(`{"type":"prompt","message":"hi"}`); g.begin(1) }, CodeOwnerTurn},
		"自动回合里主人插话": {func(g *stopFixture) { g.auto("a", "rep_1"); g.begin(1); g.owner(`{"type":"steer","message":"hi"}`) }, CodeOwnerTurn},
		"自动回合后排着主人的消息": {func(g *stopFixture) {
			g.auto("a", "rep_1")
			g.begin(1)
			g.owner(`{"type":"prompt","message":"hi","streamingBehavior":"followUp"}`)
		}, CodeOwnerTurn},
		"主人插话的附件还在投递": {func(g *stopFixture) {
			g.auto("a", "rep_1")
			g.begin(1)
			g.th.mu.Lock()
			g.th.msgOrder = []*msgSlot{{p: &pendingCmd{cmdType: "steer", origin: originUser}}}
			g.th.mu.Unlock()
		}, CodeOwnerTurn},
		"主人让它继续": {func(g *stopFixture) { g.owner(`{"type":"resume"}`); g.begin(1) }, CodeOwnerTurn},
		"来源不明":   {func(g *stopFixture) { g.begin(1) }, CodeTurnUnknown},
		"还没看到输入": {func(g *stopFixture) { g.auto("a", "rep_1"); g.frame(`{"type":"agent_start"}`) }, CodeTurnUnknown},
		"已离开 Space": {func(g *stopFixture) {
			g.auto("a", "rep_1")
			g.begin(1)
			g.th.mu.Lock()
			g.th.spaceID = ""
			g.th.mu.Unlock()
		}, "forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newStopFixture(t)
			tc.setup(g)
			r := <-g.stop()
			assert.False(t, r.stopped)
			assert.Equal(t, tc.code, stopCode(r.err))
			assert.Zero(t, g.n)
			assert.Empty(t, sent(g.a))
		})
	}
	g := newStopFixture(t)
	assert.Equal(t, stopResult{}, <-g.stop(), "没有进行中的回合不是错误")
}

// 主人那段活动结束之后，协调者再开的回合可以中止。
func TestStopTurnAfterOwnerSegment(t *testing.T) {
	g := newStopFixture(t)
	g.owner(`{"type":"prompt","message":"hi"}`)
	g.begin(1)
	g.frame(`{"type":"agent_end","messages":[]}`)
	g.frame(`{"type":"session_settled"}`)
	sent(g.a)
	g.auto("a", "rep_1")
	g.begin(2)
	res := g.stop()
	g.respond(g.th, recvFrame(t, g.a), true, `{"result":{"details":{"outcome":"stopped"}}}`)
	assert.Equal(t, stopResult{stopped: true}, <-res)
}

// 旧 orb 的扩展没有这个工具：说明原因，不退回不带标识的 abort。
func TestStopTurnOutdatedAgent(t *testing.T) {
	g := newStopFixture(t)
	g.auto("a", "rep_1")
	g.begin(1)
	res := g.stop()
	f := recvFrame(t, g.a)
	id := idOf(t, f)
	g.frame(`{"type":"response","id":%q,"command":"oryn_tool_call","success":false,"error":"Unknown tool: oryn_stop_turn"}`, id)
	assert.Equal(t, CodeAgentOutdated, stopCode((<-res).err))
	assert.NotContains(t, typesOf(sent(g.a)), "abort")
}

func idOf(t *testing.T, frame string) string {
	t.Helper()
	var h struct{ ID string }
	require.NoError(t, json.Unmarshal([]byte(frame), &h))
	return h.ID
}

// 终态写明谁中止的；同一段活动里有不同的中止者、或没有记录时来源不明。
func TestTurnStopper(t *testing.T) {
	stop := func(g *stopFixture, f func() error) {
		done := make(chan error, 1)
		go func() { done <- f() }()
		g.respond(g.th, recvFrame(g.t, g.a), true, `{}`)
		require.NoError(g.t, <-done)
	}
	owner := func(g *stopFixture) {
		stop(g, func() error { return g.s.Command(g.ctx, g.th.id, g.abort(), noReply) })
	}
	system := func(g *stopFixture) { stop(g, func() error { return g.s.Abort(g.ctx, g.th.id) }) }
	for name, tc := range map[string]struct {
		do     func(g *stopFixture)
		status string
		want   Stopper
	}{
		"主人": {owner, TurnAborted, Stopper{Kind: StoppedByOwner}},
		"系统": {system, TurnAborted, Stopper{Kind: StoppedBySystem}},
		"助手": {func(g *stopFixture) { stop(g, func() error { return byAssistant(g, g.turn()) }) }, TurnAborted, Stopper{Kind: StoppedByAssistant}},
		"协调者": {func(g *stopFixture) {
			res := g.stop()
			g.respond(g.th, recvFrame(g.t, g.a), true, `{"result":{"details":{"outcome":"stopped"}}}`)
			<-res
		}, TurnAborted, Stopper{Kind: StoppedByCoordinator, Conversation: "T-c"}},
		"两方都中止过":    {func(g *stopFixture) { owner(g); system(g) }, TurnAborted, Stopper{}},
		"没有记录":      {func(*stopFixture) {}, TurnAborted, Stopper{}},
		"中止没赶上，已完成": {owner, TurnCompleted, Stopper{}},
	} {
		t.Run(name, func(t *testing.T) {
			g := newStopFixture(t)
			obs := &recObserver{}
			g.s.AddObserver(obs)
			id := idOf(t, g.auto("a", "rep_1"))
			g.coreTurn("A")
			g.begin(1)
			tc.do(g)
			g.frame(`{"type":"agent_end","messages":[]}`)
			g.frame(`{"type":"prompt_result","id":%q,"status":%q}`, id, tc.status)
			evs := obs.snapshot().turns
			require.Len(t, evs, 1)
			assert.Equal(t, tc.status, evs[0].Status)
			assert.Equal(t, tc.want, evs[0].Stop)
		})
	}
}

// 中止落在 Core 取走下一条、还没开始执行的时候：队列先是空的，那一条随后退回来，仍要放行，且只放行一次；下一个 run
// 已经开始之后的队列变化与这次中止无关。
func TestStopTurnReleasesReturnedMessage(t *testing.T) {
	const back = `{"type":"queue_update","steering":[],"followUp":[{"text":"two"}]}`
	stopped := func() *stopFixture {
		g := newStopFixture(t)
		g.auto("a", "rep_1")
		g.begin(1)
		g.frame(`{"type":"queue_update","steering":[],"followUp":[]}`)
		res := g.stop()
		g.respond(g.th, recvFrame(t, g.a), true, `{"result":{"details":{"outcome":"stopped"}}}`)
		<-res
		assert.Empty(t, sent(g.a))
		return g
	}
	g := stopped()
	g.frame(back)
	g.frame(back)
	assert.Equal(t, []string{"promote_queued_message"}, typesOf(sent(g.a)))

	g = stopped()
	g.frame(`{"type":"agent_start"}`)
	g.frame(back)
	assert.Empty(t, sent(g.a))
}

// Core 中止后不会自己执行排队的 follow-up：放行第一条，其余随它的 run 执行；没中止成、或已有 steer 时不动队列。
func TestStopTurnReleasesQueue(t *testing.T) {
	for name, tc := range map[string]struct {
		queue, outcome string
		want           []string
	}{
		"有排队的消息":   {`{"type":"queue_update","steering":[],"followUp":[{"text":"two"},{"text":"three"}]}`, "stopped", []string{"promote_queued_message"}},
		"已有 steer": {`{"type":"queue_update","steering":[{"text":"s"}],"followUp":[{"text":"two"}]}`, "stopped", nil},
		"没有排队":     {`{"type":"queue_update","steering":[],"followUp":[]}`, "stopped", nil},
		"没中止成":     {`{"type":"queue_update","steering":[],"followUp":[{"text":"two"}]}`, "changed", nil},
	} {
		t.Run(name, func(t *testing.T) {
			g := newStopFixture(t)
			g.auto("a", "rep_1")
			g.begin(1)
			g.frame("%s", tc.queue)
			res := g.stop()
			g.respond(g.th, recvFrame(t, g.a), true, `{"result":{"details":{"outcome":"`+tc.outcome+`"}}}`)
			<-res
			out := sent(g.a)
			assert.Equal(t, tc.want, typesOf(out))
			if len(tc.want) > 0 {
				assert.Contains(t, out[0], `"message":"two"`)
			}
		})
	}
}
