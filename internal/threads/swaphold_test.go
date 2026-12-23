package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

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

// userEntry 入库一条主会话 user 消息条目，正文为 text（omp 的 content 块形态）。
func (f *fixture) userEntry(threadID, entryID, text string) {
	f.t.Helper()
	payload, err := json.Marshal(map[string]any{"type": "message", "id": entryID, "parentId": nil,
		"message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}, "timestamp": 1}})
	require.NoError(f.t, err)
	_, err = f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: entryID, Type: "message", Payload: payload})
	require.NoError(f.t, err)
}

// countMsg 是 frames 里 message 为 msg 的消息帧数。
func countMsg(t *testing.T, frames []string, msg string) int {
	t.Helper()
	n := 0
	for _, fr := range frames {
		if typ, _, ok := frameHeader(json.RawMessage(fr)); ok && heldCommands[typ] && msgOf(t, fr) == msg {
			n++
		}
	}
	return n
}

// releaseNow 结束搬迁并把暂持帧放回原 orb。
func (f *fixture) releaseNow(th *thread, op string) {
	f.t.Helper()
	f.endSwap(op)
	th.mu.Lock()
	f.s.returnHeldLocked(f.ctx, th)
	th.mu.Unlock()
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
	for i, fr := range out {
		f2.userEntry(th.id, fmt.Sprintf("u%d", i), msgOf(t, fr))
		f2.respond(th2, fr, true, `{"agentInvoked":true}`)
	}
	frames, _ = f2.startupRow(th.id)
	assert.Empty(t, frames, "全部确认且条目入库后清空")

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

// 三条放出后第一条已应答且入库，第二、三条写给了随后消失的进程：重启后第一条算送达，另两条会话里没有，还给主人，都不自动重发。
func TestSwapHoldFirstAnsweredThenRestart(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	op := f.startSwap(orb)
	for _, m := range []string{"m1", "m2", "m3"} {
		require.NoError(t, f.s.Command(f.ctx, th.id, prompt(m), nil))
	}
	f.endSwap(op)
	a := onProc(th, "bootA.1")
	th.mu.Lock()
	f.s.returnHeldLocked(f.ctx, th)
	th.mu.Unlock()
	out := sent(a)
	require.Len(t, out, 3)
	f.userEntry(th.id, "u1", "m1") // m1 的用户消息已入库
	f.respond(th, out[0], true, `{"agentInvoked":true}`)
	frames, _ := f.startupRow(th.id)
	assert.Empty(t, frames, "放出后正文不再留在 startup_frames")

	f2, a2 := restartOn(t, f, th.id, "bootA.2")
	f2.waitCopies(th.id, "m2", "m3")
	assert.NotContains(t, sentTypesOf(sent(a2)), "prompt")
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
	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"oryn_turn","turn":"A"}`))

	for _, c := range []string{`{"type":"steer","message":"s"}`, `{"type":"abort","orynTurn":"A"}`, `{"type":"get_state"}`} {
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(c), nil), c)
	}
	assert.Equal(t, []string{"steer", "abort", "get_state"}, sentTypes(a), "放行的命令直达 agent")

	err := f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"bash","command":"ls"}`), nil)
	assert.Equal(t, CodeOrbSwapping, errCode(err))
	err = f.s.SetModel(f.ctx, th.id, apigen.ModelRef{Provider: "p", ID: "m"}, "")
	assert.Equal(t, CodeOrbSwapping, errCode(err))

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"follow_up","message":"f"}`), nil))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"abort_and_prompt","message":"ap","orynTurn":"A"}`), nil))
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
	frames, _ := f3.startupRow(th.id)
	assert.Empty(t, frames)
	open, err := f3.st.Q.ListOpenThreadSends(f3.ctx, th.id)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, sendQueued, open[0].State, "尚未写到 agent 流")
}

// 回归（S3 丢消息）：A 应答 → A 的条目迟到入库 → B（带附件，仍在上传）未下发 → 重启 → B 恰好下发一次，A 不重发。
// 旧规则按全线程消息数判定，会把 B 当作已送达丢掉。
func TestSwapHoldLateIngestPendingAttachment(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := onProc(th, "bootA.1")
	begun := make(chan struct{})
	f.s.SetAttachments(&stubAttachments{deliver: func(ctx context.Context, _ []string) ([]DeliveredAttachment, error) {
		close(begun)
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("A"), nil))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"B","orynAttachments":["att_B"]}`), nil))
	f.releaseNow(th, op)
	<-begun
	out := sent(a)
	require.Len(t, out, 1)
	require.Equal(t, "A", msgOf(t, out[0]))
	f.respond(th, out[0], true, `{"agentInvoked":true}`)
	f.userEntry(th.id, "uA", "A") // 应答之后才入库

	f2 := f.restart()
	f2.s.sendCheck = 5 * time.Millisecond
	f2.s.SetAttachments(&stubAttachments{deliver: func(_ context.Context, ids []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: ids[0], Path: "/" + ids[0]}}, nil
	}})
	th2, err := f2.s.get(f.ctx, th.id)
	require.NoError(t, err)
	a2 := onProc(th2, "bootA.2", f2.s)
	var got string
	for !strings.Contains(got, `"prompt"`) {
		got = recvFrame(t, a2)
	}
	assert.Equal(t, 1, countMsg(t, []string{got}, "B"+attachmentBlock([]DeliveredAttachment{{ID: "att_B", Path: "/att_B"}})))
	time.Sleep(300 * time.Millisecond)
	rest := sent(a2)
	assert.Zero(t, countMsg(t, rest, "A"), "A 不重发")
	assert.NotContains(t, sentTypesOf(rest), "prompt", "B 只下发一次")
	require.Eventually(t, func() bool {
		open, err := f2.st.Q.ListOpenThreadSends(f2.ctx, th.id)
		return err == nil && len(open) == 1 && open[0].State == sendWritten
	}, 10*time.Second, 5*time.Millisecond, "A 在会话里找到，只剩写出、没应答的 B")
	assert.Empty(t, f2.copies(th.id))
}

// 同样的时序，B 不带附件、仍排在 t.queue 里（A 已写出，B 还没轮到）：重启后 B 下发一次，A 不重发。
func TestSwapHoldLateIngestQueued(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("A"), nil))
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("B"), nil))
	f.releaseNow(th, op) // agent 未就绪：两条都进 t.queue
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	require.Len(t, th.queue, 2)
	head := th.queue[0]
	th.queue = th.queue[1:]
	f.s.dispatchLocked(th, head) // 只写出了 A
	th.mu.Unlock()
	out := sent(a)
	require.Len(t, out, 1)
	require.Equal(t, "A", msgOf(t, out[0]))
	f.respond(th, out[0], true, `{"agentInvoked":true}`)
	f.userEntry(th.id, "uA", "A")

	f2 := f.restart()
	th2, err := f2.s.get(f.ctx, th.id)
	require.NoError(t, err)
	th2.mu.Lock()
	require.Len(t, th2.queue, 1)
	assert.Contains(t, string(th2.queue[0]), `"message":"B"`)
	th2.mu.Unlock()
}

// B 已写出、应答丢在重启里，会话里有它的条目（锚点之后、内容相同）：不重发。
func TestSwapHoldSentWithEntryNotResent(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	f.userEntry(th.id, "u0", "B") // 锚点之前的同内容条目不算证据
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("B"), nil))
	f.releaseNow(th, op)
	require.Len(t, sent(a), 1)
	f.userEntry(th.id, "uB", "B")

	f2 := f.restart()
	th2, err := f2.s.get(f.ctx, th.id)
	require.NoError(t, err)
	th2.mu.Lock()
	assert.Empty(t, th2.queue, "已送达：不重发")
	th2.mu.Unlock()
	frames, _ := f2.startupRow(th.id)
	assert.Empty(t, frames)
}

// 放出的消息写给了随后消失的进程，会话里只有更早的一条同文消息：不是它，无法确认，还给主人而不是再发一次。
func TestSwapHoldSentWithoutEntryReturned(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	f.userEntry(th.id, "u0", "B")
	th.mu.Lock()
	th.lastSeq = 1
	th.mu.Unlock()
	a := onProc(th, "bootA.1")
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("B"), nil))
	f.releaseNow(th, op)
	require.Len(t, sent(a), 1)

	f2, a2 := restartOn(t, f, th.id, "bootA.2")
	f2.waitCopies(th.id, "B")
	assert.NotContains(t, sentTypesOf(sent(a2)), "prompt")
}

// 两条同文消息只有一条进了会话：各算各的，另一条还给主人。
func TestSwapHoldDuplicateContent(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := onProc(th, "bootA.1")
	op := f.startSwap(orb)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("same"), nil))
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("same"), nil))
	f.releaseNow(th, op)
	require.Len(t, sent(a), 2)
	f.userEntry(th.id, "u1", "same")

	f2, a2 := restartOn(t, f, th.id, "bootA.2")
	f2.waitCopies(th.id, "same")
	assert.NotContains(t, sentTypesOf(sent(a2)), "prompt")
}

// 旧版本留在 startup_frames 里、已放出的帧：没写出过的续投；写出过的按会话记录核对；已应答的不再管。
func TestImportReleasedFrames(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	mark := func(msg string, extra map[string]any) json.RawMessage {
		extra[orynHeldKey], extra[orynHoldIDKey] = false, newHoldID()
		return mustSetKeys(prompt(msg), extra)
	}
	blob := startupFrames(
		mark("应答过", map[string]any{orynSentKey: sentMark{Sha: textSha("应答过")}, orynAckedKey: true}),
		mark("读到了", map[string]any{orynSentKey: sentMark{Sha: textSha("读到了")}}),
		mark("不知道", map[string]any{orynSentKey: sentMark{Sha: textSha("不知道")}}),
		mark("没写出", map[string]any{}))
	require.NoError(t, f.st.Q.SetThreadStartupHold(f.ctx, db.SetThreadStartupHoldParams{StartupFrames: blob, ID: th.id}))
	f.userEntry(th.id, "u1", "读到了")
	f2, a := restartOn(t, f, th.id, "bootA.2")
	f2.waitCopies(th.id, "不知道", "没写出")
	frames := sent(a)
	for _, m := range []string{"应答过", "读到了", "不知道", "没写出"} {
		assert.Zero(t, countText(frames, m), m)
	}
	left, _ := f2.startupRow(th.id)
	assert.Empty(t, left)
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
		StartupFrames: encodeStartup([]json.RawMessage{prompt("first"), mustSetKeys(prompt("held"), map[string]any{orynHeldKey: true})})}))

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
