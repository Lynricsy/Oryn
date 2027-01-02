package threads

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// recObserver 记录 Observer 回调。
type recObserver struct {
	mu       sync.Mutex
	states   []StateEvent
	inputs   []InputEvent
	resolved []string
	reasons  []apigen.WsServerNotificationsResolvedReason
	seen     []string
	turns    []TurnEvent
	appended []string
	late     []TurnEvent
	// order 按到达顺序记录 state:<prev>→<state> / turn:<tag>:<status> / entries:<thread>。
	order []string
}

func (r *recObserver) StateChanged(ev StateEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states = append(r.states, ev)
	r.order = append(r.order, "state:"+ev.Prev+"→"+ev.State)
}

func (r *recObserver) TurnSupplemented(ev TurnEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.late = append(r.late, ev)
}

func (r *recObserver) supplements() []TurnEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.late
}

func (r *recObserver) InputRequested(ev InputEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.inputs = append(r.inputs, ev)
}

func (r *recObserver) InputResolved(threadID, id string) {
	r.InputResolvedWithReason(threadID, id, "")
}

func (r *recObserver) InputResolvedWithReason(_, id string, reason apigen.WsServerNotificationsResolvedReason) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resolved = append(r.resolved, id)
	r.reasons = append(r.reasons, reason)
}

func (r *recObserver) Seen(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, id)
}

func (r *recObserver) TurnEnded(ev TurnEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.turns = append(r.turns, ev)
	r.order = append(r.order, "turn:"+ev.Tag+":"+ev.Status)
}

func (r *recObserver) EntriesAppended(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appended = append(r.appended, id)
	r.order = append(r.order, "entries:"+id)
}

func (r *recObserver) snapshot() recObserver {
	r.mu.Lock()
	defer r.mu.Unlock()
	return recObserver{states: append([]StateEvent(nil), r.states...), inputs: append([]InputEvent(nil), r.inputs...),
		resolved: append([]string(nil), r.resolved...), seen: append([]string(nil), r.seen...),
		reasons: append([]apigen.WsServerNotificationsResolvedReason(nil), r.reasons...),
		turns:   append([]TurnEvent(nil), r.turns...), appended: append([]string(nil), r.appended...), order: append([]string(nil), r.order...)}
}

func (f *fixture) frame(th *thread, s string) {
	f.t.Helper()
	f.s.onFrame(f.ctx, th, th.orbID, []byte(s))
}

func readyThread(f *fixture) (*thread, *agentConn, *recObserver) {
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	o := &recObserver{}
	f.s.AddObserver(o)
	return th, a, o
}

type readyRecorder struct {
	recObserver
	ready []string
}

func (o *readyRecorder) AgentReady(threadID string) { o.ready = append(o.ready, threadID) }

// agent 就绪时通知 ReadyObserver：被拒收过的投递据此马上再投。
func TestObserverAgentReady(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	o := &readyRecorder{}
	f.s.AddObserver(o)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	assert.Equal(t, []string{th.id}, o.ready)
}

func TestObserverStateChanged(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, o := readyThread(f)

	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	got := o.snapshot().states
	require.Len(t, got, 2)
	assert.Equal(t, StateEvent{ThreadID: th.id, Prev: StateIdle, State: StateWorking}, got[0])
	assert.Equal(t, StateEvent{ThreadID: th.id, Prev: StateWorking, State: StateIdle}, got[1])

	// 有连接在看：Focused 为真
	f.s.Focus(f.ctx, "c1", th.id)
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	got = o.snapshot().states
	require.Len(t, got, 4)
	assert.True(t, f.s.Focused(th.id))
	assert.False(t, th.unread)
	f.s.Focus(f.ctx, "c1", "")
	assert.False(t, f.s.Focused(th.id))

	// 没有变化时不回调
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	assert.Len(t, o.snapshot().states, 4)
}

// fork 产生的 provisioning→idle 同样上报（过滤在通知侧）。
func TestObserverProvisioningToIdle(t *testing.T) {
	f := newFixture(t, Config{})
	o := &recObserver{}
	f.s.AddObserver(o)
	orb := f.orb("ready")
	th := f.thread(orb, StateProvisioning)
	th.mu.Lock()
	th.agent, th.agentStatus = fakeAgent(16), apigen.AgentStatusReady
	f.s.onReadyLocked(f.ctx, th)
	f.s.recompute(f.ctx, th)
	th.mu.Unlock()
	got := o.snapshot().states
	require.NotEmpty(t, got)
	assert.Equal(t, StateProvisioning, got[0].Prev)
	assert.Equal(t, StateIdle, got[0].State)
}

func TestObserverErrorReason(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, o := readyThread(f)
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"prompt_result","status":"error"}`)
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	got := o.snapshot().states
	last := got[len(got)-1]
	assert.Equal(t, StateError, last.State)
	assert.Equal(t, "", last.Reason, "orb 未失败时没有原因")
}

func TestObserverInputRequestedAndResolved(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, o := readyThread(f)

	ask := func(id string) string {
		return `{"type":"extension_ui_request","id":"` + id + `","method":"select","title":"pick","options":["a","b"]}`
	}
	f.frame(th, ask("u1"))
	f.frame(th, ask("u2"))
	f.frame(th, ask("u1")) // 重复到达（orbd 重放）不再回调
	f.frame(th, `{"type":"extension_ui_request","id":"n1","method":"notify","message":"hi"}`)
	in := o.snapshot().inputs
	require.Len(t, in, 2)
	assert.Equal(t, "u1", in[0].RequestID)
	assert.Equal(t, "u2", in[1].RequestID)
	assert.False(t, in[0].Plan)
	var got map[string]any
	require.NoError(t, json.Unmarshal(in[0].Frame, &got))
	assert.Contains(t, got, "orynAt", "带提问的时刻")
	delete(got, "orynAt")
	rest, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, ask("u1"), string(rest))

	// 作答
	require.NoError(t, f.s.UIResponse(f.ctx, th.id, json.RawMessage(`{"type":"extension_ui_response","id":"u1","value":"a"}`)))
	// cancel
	f.frame(th, `{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"u2"}`)
	snap := o.snapshot()
	assert.Equal(t, []string{"u1", "u2"}, snap.resolved)
	assert.Equal(t, []apigen.WsServerNotificationsResolvedReason{apigen.ResolutionAnswered, ""}, snap.reasons)
	assert.Contains(t, snap.seen, th.id, "ui.response 记为 Seen")

	// 计划提案：第一次回调，重复提案不回调；plan_approval 成功 → InputResolved("plan")
	f.frame(th, `{"type":"plan_proposal","title":"p"}`)
	f.frame(th, `{"type":"plan_proposal","title":"p2"}`)
	in = o.snapshot().inputs
	require.Len(t, in, 3)
	assert.True(t, in[2].Plan)
	assert.Equal(t, PlanRequestID, in[2].RequestID)
	var cmd string
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"plan_approval","approved":true}`), noReply))
	for _, s := range sent(th.agent) {
		if typ, _, _ := frameHeader(json.RawMessage(s)); typ == "plan_approval" {
			cmd = s
		}
	}
	require.NotEmpty(t, cmd)
	f.respond(th, cmd, true, "")
	assert.Equal(t, []string{"u1", "u2", PlanRequestID}, o.snapshot().resolved)

	// agent 退出：缓冲重置，仍待答的请求逐个 InputResolved
	f.frame(th, ask("u3"))
	f.frame(th, `{"type":"plan_proposal","title":"again"}`)
	raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited"})
	f.s.onAgentStatus(f.ctx, th.orbID, raw)
	res := o.snapshot().resolved
	assert.ElementsMatch(t, []string{"u1", "u2", PlanRequestID, "u3", PlanRequestID}, res)
	assert.Equal(t, []apigen.WsServerNotificationsResolvedReason{apigen.ResolutionAnswered, "", "", "", ""}, o.snapshot().reasons)
}

// Core 的超时和主动撤回使用同一帧；归档或停下回合也不是答复。
func TestObserverUnansweredRequest(t *testing.T) {
	for _, end := range []string{"cancel", "stop", "archive"} {
		t.Run(end, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, o := readyThread(f)
			f.frame(th, `{"type":"agent_start"}`)
			f.frame(th, askFrame)
			switch end {
			case "stop":
				f.frame(th, `{"type":"agent_end","isTerminal":true,"stopReason":"aborted"}`)
			case "archive":
				require.NoError(t, f.s.Archive(f.ctx, th.id))
			}
			f.frame(th, `{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"ui-1"}`)
			f.agentStatus(th, "exited")
			assert.Equal(t, []string{"ui-1"}, o.snapshot().resolved)
			assert.Equal(t, []apigen.WsServerNotificationsResolvedReason{""}, o.snapshot().reasons)
		})
	}
}

func TestObserverSeenOnFocusAndCommand(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, o := readyThread(f)
	f.s.Focus(f.ctx, "c1", th.id)
	f.s.Focus(f.ctx, "c1", "")
	assert.Equal(t, []string{th.id}, o.snapshot().seen, "focus 空串不算")
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
	assert.Equal(t, []string{th.id, th.id}, o.snapshot().seen)
	// 只读查询不是用户交互
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"get_state"}`), noReply))
	assert.Len(t, o.snapshot().seen, 2)
}

func TestThreadPublicShares(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.Nil(t, got.PublicShares)

	ins := func() string {
		id := ids.New("shr")
		require.NoError(t, f.st.Q.InsertThreadShare(f.ctx, db.InsertThreadShareParams{ID: id, ThreadID: th.id, Slug: id, Mode: "live", CreatedAt: 1}))
		return id
	}
	a := ins()
	ins()
	got, err = f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, got.PublicShares)
	assert.Equal(t, 2, *got.PublicShares)
	list, err := f.s.List(f.ctx, ListFilter{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NotNil(t, list[0].PublicShares)
	assert.Equal(t, 2, *list[0].PublicShares)

	// Publish 推送带最新计数的 index.patch
	sink := &orbRecSink{}
	f.s.SetSink(sink)
	_, err = f.st.Q.RevokeThreadShare(f.ctx, db.RevokeThreadShareParams{Now: 2, ID: a})
	require.NoError(t, err)
	f.s.Publish(f.ctx, th.id)
	sink.mu.Lock()
	require.Len(t, sink.index, 1)
	assert.Equal(t, 1, *sink.index[0].PublicShares)
	sink.mu.Unlock()
}

// 回归（B5）：agent.gap 只是帧不连续，同一进程会在新流上重放仍待答的交互。gap 不得立即对待答请求发 InputResolved
// （否则通知被标为已处理、重放后又生成一条）；gap 后第一份真实 get_state 应答到达时（重放必然先于它），
// 只对没有重现的请求（断连期间已作答 / 取消）发 InputResolved，重现的仍可作答。
func TestObserverAgentGapDefersInputResolution(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	ask := func(id string) string {
		return `{"type":"extension_ui_request","id":"` + id + `","method":"select","title":"pick","options":["a","b"]}`
	}
	f.frame(th, ask("u1"))
	f.frame(th, ask("u2"))
	f.frame(th, `{"type":"plan_proposal","title":"p"}`)
	f.frame(th, `{"type":"plan_proposal","title":"p2"}`)
	sent(a)

	f.s.onFramesLost(f.ctx, th)
	assert.Empty(t, o.snapshot().resolved, "gap 不解决待答请求")
	f.sink.mu.Lock()
	require.NotEmpty(t, f.sink.resetEnded)
	assert.False(t, f.sink.resetEnded[len(f.sink.resetEnded)-1], "丢帧不是进程结束")
	f.sink.mu.Unlock()

	// 新流上重放：u1 与计划提案仍待答；u2 在断连期间已作答
	f.frame(th, ask("u1"))
	f.frame(th, `{"type":"plan_proposal","title":"p2"}`)
	assert.Empty(t, o.snapshot().resolved)

	// gap 后的 state 刷新应答：核对差集
	var getState string
	for _, s := range sent(a) {
		if typ, _, _ := frameHeader(json.RawMessage(s)); typ == "get_state" {
			getState = s
		}
	}
	require.NotEmpty(t, getState, "gap 后刷新 state")
	f.respond(th, getState, true, `{"isStreaming":false,"isSettled":true}`)
	assert.Equal(t, []string{"u2"}, o.snapshot().resolved, "只解决没有重现的请求")

	// 重现的请求仍可作答
	require.NoError(t, f.s.UIResponse(f.ctx, th.id, json.RawMessage(`{"type":"extension_ui_response","id":"u1","value":"a"}`)))
	assert.Equal(t, []string{"u2", "u1"}, o.snapshot().resolved)
	assert.Equal(t, []apigen.WsServerNotificationsResolvedReason{"", apigen.ResolutionAnswered}, o.snapshot().reasons)
}

// B5：gap 后尚未核对时 agent 退出（实时缓冲真正丢弃），挂起的请求一并解决；gap / 退出时合成的失败应答不触发核对。
func TestObserverAgentGapThenExitResolvesSuspended(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	f.frame(th, `{"type":"extension_ui_request","id":"u1","method":"confirm","title":"ok?"}`)
	sent(a)
	f.s.onFramesLost(f.ctx, th)
	// 第二次 gap：上一次的 get_state 以合成失败结束，不得据空缓冲解决 u1
	f.s.onFramesLost(f.ctx, th)
	assert.Empty(t, o.snapshot().resolved)

	st, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited"})
	f.s.onAgentStatus(f.ctx, th.orbID, st)
	assert.Equal(t, []string{"u1"}, o.snapshot().resolved)
}

// 回归（WS1-06）：Core 进程退出后其内存队列随之消失，订阅快照不得再下发旧进程的 queue_update（否则重连 / 刷新后
// 输入坞仍显示已不存在的排队项）；同一进程的 agent.gap 不丢队列，快照照旧带上。
func TestAgentExitDropsCoreQueueFromSnapshot(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	queue := `{"type":"queue_update","steering":[{"id":"s1","text":"改走 sqlite","editable":true,"timestamp":1}],"followUp":[{"id":"f1","text":"补文档","editable":true,"timestamp":2}]}`
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, queue)
	snapQueue := func() json.RawMessage {
		var q json.RawMessage
		require.NoError(t, f.s.Subscribe(f.ctx, th.id, func(s Snapshot) { q = s.Agent.Queue }))
		return q
	}
	require.JSONEq(t, queue, string(snapQueue()), "前置条件：queue_update 进入快照")

	f.s.onFramesLost(f.ctx, th)
	require.JSONEq(t, queue, string(snapQueue()), "gap 是同一进程，队列仍在")

	st, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited", ExitCode: new(1), RestartsLeft: new(2)})
	f.s.onAgentStatus(f.ctx, th.orbID, st)
	assert.Empty(t, string(snapQueue()), "旧进程的队列随进程消失，快照不再带它")
}

// orb 冻结（协调宿主的冻结就是结束进程）/ 停机 / 删除时 orbd 有意停下 agent：exited 不带 restartsLeft，
// 线程不得进入 error（也就不会产生空原因的错误通知）；崩溃且重启耗尽（restartsLeft = 0）才是 error。
func TestDeliberateAgentStopIsNotError(t *testing.T) {
	for _, orbState := range []string{"freezing", "stopping", "deleting"} {
		t.Run(orbState, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, o := readyThread(f)
			f.setOrbState(th.orbID, orbState)
			f.s.applyOrbState(th.orbID, orbState, 100, false)
			raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited", ExitCode: new(0)})
			f.s.onAgentStatus(f.ctx, th.orbID, raw)
			th.mu.Lock()
			assert.Equal(t, StateIdle, th.state)
			assert.False(t, th.live.restartExhausted)
			th.mu.Unlock()
			for _, ev := range o.snapshot().states {
				assert.NotEqual(t, StateError, ev.State, "%+v", ev)
			}
		})
	}

	f := newFixture(t, Config{})
	th, _, o := readyThread(f)
	raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited", ExitCode: new(1), RestartsLeft: new(0)})
	f.s.onAgentStatus(f.ctx, th.orbID, raw)
	th.mu.Lock()
	assert.Equal(t, StateError, th.state, "崩溃且重启耗尽仍是 error")
	th.mu.Unlock()
	require.NotEmpty(t, o.snapshot().states)
}

// settleObserver 另实现 SettleObserver。
type settleObserver struct {
	recObserver
	settled []string
}

func (o *settleObserver) SessionSettled(id string) { o.settled = append(o.settled, id) }

// 转入 idle 时会话还在收尾，TurnSettled 为假；静止之后另行通知，那时 TurnSettled 已为真（等着投递的一方靠它，不必轮询）。
func TestSessionSettledObserver(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	o := &settleObserver{}
	f.s.AddObserver(o)
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "run", Tag: "srn_1"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, agentEnd(true, `{"role":"user","content":"run"}`, assistantMsg("ok", "stop", "")))
	f.frame(th, fmt.Sprintf(`{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"completed"}`, frameID(t, cmd)))
	st := o.snapshot().states
	require.NotEmpty(t, st)
	assert.Equal(t, StateIdle, st[len(st)-1].State)
	settled, err := f.s.TurnSettled(f.ctx, th.id)
	require.NoError(t, err)
	assert.False(t, settled)
	assert.Empty(t, o.settled)

	f.frame(th, `{"type":"session_settled"}`)
	assert.Equal(t, []string{th.id}, o.settled)
	settled, err = f.s.TurnSettled(f.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, settled, "自己刷新状态的 get_state 还没应答不算没处理完的消息")
}
