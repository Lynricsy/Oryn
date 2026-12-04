package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// startSwap 以 orb 为来源插入一条未结束的搬迁（S6 之前没有受理路径，直接写库）。
func (f *fixture) startSwap(orbID string) string {
	f.t.Helper()
	id := ids.New("swp")
	snap := ids.Snapshot()
	require.NoError(f.t, f.st.Q.CreateSwapOp(f.ctx, db.CreateSwapOpParams{ID: id, Kind: "snapshot", Stage: "quiesce", FromOrbID: &orbID,
		SnapshotID: &snap, TargetProvider: "p", TargetType: "large", RequestedBy: "owner", Now: 1}))
	return id
}

// endSwap 结束搬迁（取消）。
func (f *fixture) endSwap(opID string) {
	f.t.Helper()
	n, err := f.st.Q.FinishSwapOp(f.ctx, db.FinishSwapOpParams{ID: opID, FromStage: "quiesce", Stage: "cancelled", Now: 2})
	require.NoError(f.t, err)
	require.EqualValues(f.t, 1, n)
}

// restart 模拟控制面重启：同一数据库上的新服务。
func (f *fixture) restart() *fixture {
	f.t.Helper()
	f.s.Close()
	s := New(Config{DataDir: f.t.TempDir()}, f.st, f.orbs)
	f.t.Cleanup(s.Close)
	return &fixture{t: f.t, ctx: f.ctx, st: f.st, orbs: f.orbs, sink: f.sink, s: s}
}

func (f *fixture) startupRow(threadID string) ([]json.RawMessage, int64) {
	f.t.Helper()
	row, err := f.st.Q.GetThread(f.ctx, threadID)
	require.NoError(f.t, err)
	return decodeStartup(threadID, row.StartupFrames), row.StartupAfter
}

func (f *fixture) addMessage(threadID, entryID string) {
	f.t.Helper()
	_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: entryID, Type: "message",
		Payload: []byte(msgLine(entryID, "", "user", 1))})
	require.NoError(f.t, err)
}

func prompt(msg string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"prompt","message":%q}`, msg))
}

func msgOf(t *testing.T, frame string) string {
	t.Helper()
	var m struct {
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(frame), &m))
	return m.Message
}

func errCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func sentTypesOf(frames []string) []string {
	var out []string
	for _, f := range frames {
		if typ, _, ok := frameHeader(json.RawMessage(f)); ok {
			out = append(out, typ)
		}
	}
	return out
}

// 暂持 3 条 prompt 后重启（搬迁仍未结束）：继续暂持；搬迁结束后按受理顺序下发一次，应答保留到原发起方；
// 全部确认后库里清空，再重启不重发。
func TestSwapHoldPromptsSurviveRestart(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	op := f.startSwap(orb)
	for _, m := range []string{"m1", "m2", "m3"} {
		require.NoError(t, f.s.Command(f.ctx, th.id, prompt(m), func(json.RawMessage) {}))
	}
	assert.Empty(t, sent(a), "暂持：不下发到 agent")
	th.mu.Lock()
	assert.Len(t, th.swapHeld, 3)
	assert.Empty(t, th.queue, "暂持的帧不进队列，不挡静止闸门")
	th.mu.Unlock()
	frames, after := f.startupRow(th.id)
	require.Len(t, frames, 3)
	assert.Zero(t, after)
	for _, fr := range frames {
		assert.Equal(t, holdPending, holdOf(fr))
	}

	f2 := f.restart()
	th2, err := f2.s.get(f.ctx, th.id)
	require.NoError(t, err)
	th2.mu.Lock()
	assert.Len(t, th2.swapHeld, 3, "搬迁未结束：重启后继续暂持")
	assert.Empty(t, th2.queue)
	th2.mu.Unlock()

	f2.endSwap(op)
	a2 := fakeAgent(16)
	attach(th2, a2, apigen.AgentStatusReady)
	th2.mu.Lock()
	f2.s.returnHeldLocked(f.ctx, th2)
	th2.mu.Unlock()
	out := sent(a2)
	require.Len(t, out, 3)
	for i, m := range []string{"m1", "m2", "m3"} {
		assert.Equal(t, m, msgOf(t, out[i]))
		assert.NotContains(t, out[i], orynHeldKey, "扩展字段不下发")
	}
	frames, _ = f2.startupRow(th.id)
	for _, fr := range frames {
		assert.Equal(t, holdReleased, holdOf(fr))
	}
	for _, fr := range out {
		f2.respond(th2, fr, true, `{"agentInvoked":true}`)
	}
	frames, _ = f2.startupRow(th.id)
	assert.Empty(t, frames, "全部确认后清空")

	f3 := f2.restart()
	th3, err := f3.s.get(f.ctx, th.id)
	require.NoError(t, err)
	th3.mu.Lock()
	assert.Empty(t, th3.queue, "不重复下发")
	assert.Empty(t, th3.swapHeld)
	th3.mu.Unlock()
}

// 暂持的应答回调在放出后仍交给原发起方。
func TestSwapHoldKeepsReply(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	op := f.startSwap(orb)
	var replies []string
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("hi"), func(r json.RawMessage) { replies = append(replies, string(r)) }))
	f.endSwap(op)
	th.mu.Lock()
	f.s.returnHeldLocked(f.ctx, th)
	th.mu.Unlock()
	out := sent(a)
	require.Len(t, out, 1)
	f.respond(th, out[0], true, `{"agentInvoked":true}`)
	require.Len(t, replies, 1)
	assert.Contains(t, replies[0], `"success":true`)
}

// 第 1 条已应答后重启：只下发后 2 条。
func TestSwapHoldFirstAnsweredThenRestart(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	op := f.startSwap(orb)
	for _, m := range []string{"m1", "m2", "m3"} {
		require.NoError(t, f.s.Command(f.ctx, th.id, prompt(m), nil))
	}
	f.endSwap(op)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.returnHeldLocked(f.ctx, th)
	th.mu.Unlock()
	out := sent(a)
	require.Len(t, out, 3)
	f.addMessage(th.id, "u1") // m1 的用户消息已入库
	f.respond(th, out[0], true, `{"agentInvoked":true}`)
	frames, after := f.startupRow(th.id)
	require.Len(t, frames, 2)
	assert.EqualValues(t, 1, after, "startup_after 推进到确认时的消息数")

	f2 := f.restart()
	th2, err := f2.s.get(f.ctx, th.id)
	require.NoError(t, err)
	a2 := fakeAgent(16)
	attach(th2, a2, apigen.AgentStatusReady)
	th2.mu.Lock()
	require.Len(t, th2.queue, 2)
	f2.s.onReadyLocked(f.ctx, th2)
	th2.mu.Unlock()
	out = afterMark(t, sent(a2))
	require.GreaterOrEqual(t, len(out), 2, "就绪时另有 get_state")
	assert.Equal(t, "m2", msgOf(t, out[0]))
	assert.Equal(t, "m3", msgOf(t, out[1]))
	assert.NotContains(t, sentTypesOf(out[2:]), "prompt", "m1 不重发")
}

// 搬迁期间的命令分类：steer、abort、只读查询直达 agent；消息命令（含 follow_up、abort_and_prompt）与自动化投递暂持；
// 其余改变 agent 状态的命令返回 orb_swapping；暂持中的投递可撤回。
func TestSwapHoldCommandClasses(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	f.startSwap(orb)

	for _, c := range []string{`{"type":"steer","message":"s"}`, `{"type":"abort"}`, `{"type":"get_state"}`} {
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(c), nil), c)
	}
	assert.Equal(t, []string{"steer", "abort", "get_state"}, sentTypes(a), "放行的命令直达 agent")

	err := f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"bash","command":"ls"}`), nil)
	assert.Equal(t, CodeOrbSwapping, errCode(err))
	err = f.s.SetModel(f.ctx, th.id, apigen.ModelRef{Provider: "p", ID: "m"}, "")
	assert.Equal(t, CodeOrbSwapping, errCode(err))

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"follow_up","message":"f"}`), nil))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"abort_and_prompt","message":"ap"}`), nil))
	cancel, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "auto", Tag: "rep_1"}, nil)
	require.NoError(t, err)
	assert.Empty(t, sent(a), "消息命令与投递暂持")
	th.mu.Lock()
	assert.Len(t, th.swapHeld, 3)
	th.mu.Unlock()
	frames, _ := f.startupRow(th.id)
	require.Len(t, frames, 3)
	assert.Contains(t, string(frames[2]), `"orynTag":"rep_1"`, "投递标签随暂持帧持久化")

	assert.True(t, cancel(), "暂持中的投递可撤回")
	th.mu.Lock()
	assert.Len(t, th.swapHeld, 2)
	th.mu.Unlock()
	frames, _ = f.startupRow(th.id)
	assert.Len(t, frames, 2)
	assert.NotContains(t, string(frames[0])+string(frames[1]), "rep_1")
}

// 带附件的消息同样暂持：附件 id 随帧持久化，放出后投递附件再下发。
func TestSwapHoldAttachments(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	f.s.SetAttachments(&stubAttachments{deliver: func(_ context.Context, ids []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: ids[0], Path: "/" + ids[0]}}, nil
	}})
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"pic","orynAttachments":["att_A"]}`), nil))
	frames, _ := f.startupRow(th.id)
	require.Len(t, frames, 1)
	assert.Contains(t, string(frames[0]), `"orynAttachments":["att_A"]`)
	th.mu.Lock()
	assert.Zero(t, th.deliveries, "暂持期间不投递")
	th.mu.Unlock()

	f.endSwap(op)
	th.mu.Lock()
	f.s.returnHeldLocked(f.ctx, th)
	th.mu.Unlock()
	got := recvFrame(t, a)
	assert.Contains(t, got, `"message":"pic`)
	assert.Contains(t, got, "/att_A")
	assert.NotContains(t, got, "orynAttachments")
}

// 暂持中的帧不按消息数判断：搬迁受理时线程仍在回合中，之后入库的消息不说明暂持的输入已送达。
// 搬迁在停机期间结束时，加载即放出。
func TestPendingStartupHeldIgnoresMessageCount(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("later"), nil))
	f.addMessage(th.id, "a1")
	f.addMessage(th.id, "a2")

	f2 := f.restart()
	th2, err := f2.s.get(f.ctx, th.id)
	require.NoError(t, err)
	th2.mu.Lock()
	assert.Len(t, th2.swapHeld, 1)
	th2.mu.Unlock()

	f2.endSwap(op)
	f3 := f2.restart()
	th3, err := f3.s.get(f.ctx, th.id)
	require.NoError(t, err)
	th3.mu.Lock()
	assert.Empty(t, th3.swapHeld)
	require.Len(t, th3.queue, 1, "搬迁已结束：加载即放出")
	assert.Contains(t, string(th3.queue[0]), `"later"`)
	th3.mu.Unlock()
	frames, after := f3.startupRow(th.id)
	require.Len(t, frames, 1)
	assert.Equal(t, holdReleased, holdOf(frames[0]))
	assert.EqualValues(t, 2, after, "放出时记下当时的消息数")
}

// 已放出的帧：消息数 > startup_after 时第一条消息视为已送达（丢弃它并推进 startup_after），其余照常下发。
func TestPendingStartupReleasedDeliveredHead(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	id := ids.Thread()
	require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, OrbID: &orb, TitleSource: "auto", State: StateIdle,
		SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
	r1, r2 := withHold(prompt("r1"), false), withHold(prompt("r2"), false)
	require.NoError(t, f.st.Q.SetThreadStartupHold(f.ctx, db.SetThreadStartupHoldParams{ID: id, StartupFrames: encodeStartup([]json.RawMessage{r1, r2}), StartupAfter: 0}))
	f.addMessage(id, "u1")

	th, err := f.s.get(f.ctx, id)
	require.NoError(t, err)
	th.mu.Lock()
	require.Len(t, th.queue, 1)
	assert.Contains(t, string(th.queue[0]), `"r2"`)
	th.mu.Unlock()
	frames, after := f.startupRow(id)
	require.Len(t, frames, 1)
	assert.EqualValues(t, 1, after)

	f2 := f.restart()
	th2, err := f2.s.get(f.ctx, id)
	require.NoError(t, err)
	th2.mu.Lock()
	require.Len(t, th2.queue, 1, "消息数没再增长：r2 仍待下发")
	th2.mu.Unlock()
}

// 首批命令得到确认时只清首批命令，同列里的暂持帧保留。
func TestPendingStartupCreateBatchKeepsHeld(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	id := ids.Thread()
	require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, OrbID: &orb, TitleSource: "auto", State: StateIdle,
		SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
	f.startSwap(orb)
	require.NoError(t, f.st.Q.SetThreadStartupHold(f.ctx, db.SetThreadStartupHoldParams{ID: id,
		StartupFrames: encodeStartup([]json.RawMessage{prompt("first"), withHold(prompt("held"), true)})}))

	th, err := f.s.get(f.ctx, id)
	require.NoError(t, err)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	assert.Len(t, th.swapHeld, 1)
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	out := afterMark(t, sent(a))
	require.NotEmpty(t, out)
	assert.NotContains(t, sentTypesOf(out[1:]), "prompt", "暂持帧不随首批命令下发")
	assert.Equal(t, "first", msgOf(t, out[0]))
	f.respond(th, out[0], true, `{"agentInvoked":true}`)
	frames, _ := f.startupRow(id)
	require.Len(t, frames, 1)
	assert.Equal(t, holdPending, holdOf(frames[0]))
}
