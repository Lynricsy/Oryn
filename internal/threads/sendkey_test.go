package threads

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const keyedText = "[Oryn thread report · automatic] T-1 is now idle (rep_1)."

// deliverKeyed 按 Key 投递一次；返回的通道收到发起方得到的答复。
func (f *fixture) deliverKeyed(id string) <-chan error {
	f.t.Helper()
	ack := make(chan error, 1)
	_, err := f.s.Deliver(f.ctx, id, AutoMessage{Text: keyedText, Key: "rep_00000001", Peer: "T-1"}, func(err error) { ack <- err })
	require.NoError(f.t, err)
	return ack
}

func (f *fixture) arrived(id string, want SendArrival) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		got, err := f.s.SendArrived(f.ctx, id, "rep_00000001")
		return err == nil && got == want
	}, 5*time.Second, 5*time.Millisecond)
}

func acked(t *testing.T, ack <-chan error) error {
	t.Helper()
	select {
	case err := <-ack:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("等不到答复")
		return nil
	}
}

// agent 应答了只说明它进了队列，会话里出现它才算到了。
func TestKeyedDeliveryNeedsTranscript(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	ack := f.deliverKeyed(th.id)
	f.respond(th, sentOf(a, "rep_1")[0], true, "")
	require.NoError(t, acked(t, ack))
	f.arrived(th.id, SendPending)
	// 别的消息里写着同一个编号、甚至引用了整条正文，都不是它
	_, end := f.appendLines(th, th.orbID, "s.jsonl", 0, userLine("u0", "", "rep_1 怎么样了？", 1), userLine("u1", "u0", "> "+keyedText, 2),
		assistantLine("a0", "u1", keyedText, "stop", "", 3))
	f.arrived(th.id, SendPending)
	f.appendLines(th, th.orbID, "s.jsonl", end, userLine("u2", "a0", keyedText, 4))
	f.arrived(th.id, SendYes)
}

// 已经执行、记录还没同步回来就重启：没追平时不下结论，追平后认出来，不再送第二次。
func TestKeyedDeliveryRunBeforeSync(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	f.deliverKeyed(th.id)
	f.respond(th, sentOf(a, "rep_1")[0], true, "")

	f2 := f.restart()
	f2.orbs.behind.Store(true)
	f2.s.sendCheck = 5 * time.Millisecond
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	a2 := onProc(th2, "bootA.2", f2.s)
	time.Sleep(20 * f2.s.sendCheck)
	f2.arrived(th.id, SendPending)
	f2.appendLines(th2, th2.orbID, "s.jsonl", 0, userLine("u0", "", keyedText, 1))
	f2.arrived(th.id, SendYes)
	f2.orbs.behind.Store(false)
	require.NoError(t, acked(t, f2.deliverKeyed(th.id)))
	assert.Empty(t, sentOf(a2, "rep_1"))
}

// 收下它的进程没了、会话里没有它：不知道执行没有，不能当作没送达去重投；证据迟到时照样认出来。
func TestKeyedDeliveryUnsure(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	f.deliverKeyed(th.id)
	require.Len(t, sentOf(a, "rep_1"), 1)
	f.arrived(th.id, SendPending)

	f2 := f.restart()
	f2.s.sendCheck = 5 * time.Millisecond
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	a2 := onProc(th2, "bootA.2", f2.s)
	f2.arrived(th.id, SendUnsure)
	assert.Empty(t, f2.copies(th.id), "主人没有写过它，不放到输入框上方")
	got, err := f2.s.KeyedSend(f2.ctx, th.id, "rep_00000001")
	require.NoError(t, err)
	assert.True(t, got.Unsure && got.At > 0, "收下过，但没法确认")
	require.Error(t, acked(t, f2.deliverKeyed(th.id)), "不会用同一个键再送一次")
	assert.Empty(t, sentOf(a2, "rep_1"))
	f2.appendLines(th2, th2.orbID, "s.jsonl", 0, userLine("u0", "", keyedText, 1))
	f2.arrived(th.id, SendYes)
}

// 收下它的进程刚没、会话记录还没核对：这时也不能当作已经送达。
func TestSendProgressProcessGone(t *testing.T) {
	f, th := startingThread(t)
	f.s.sendCheck = time.Hour // 核对一直轮不到
	a := onProc(th, "bootA.1", f.s)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: keyedText, Tag: "rep_00000002", Key: "rep_00000001", Peer: "T-1"}, nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(sentOf(a, "rep_1")) == 1 }, 5*time.Second, 5*time.Millisecond)
	unsure := func(want bool) {
		t.Helper()
		byKey, err := f.s.KeyedSend(f.ctx, th.id, "rep_00000001")
		require.NoError(t, err)
		byTag, err := f.s.TaggedSend(f.ctx, th.id, "rep_00000002")
		require.NoError(t, err)
		assert.Equal(t, byKey, byTag)
		assert.True(t, byKey.At > 0 && !byKey.Queued)
		assert.Equal(t, want, byKey.Unsure)
	}
	unsure(false)
	th.mu.Lock()
	f.s.endProcLocked(th, "agent_exited")
	th.mu.Unlock()
	unsure(true)
}

// Core 先受理、开始之前才因为没有模型失败：确定没有执行。用同一个 Key 再投时 Core 还记得上一次的键，得换一个才会执行；
// 失败的结局也不带上一个回合的正文。
func TestKeyedDeliveryNotStartedThenResent(t *testing.T) {
	f, th := startingThread(t)
	o := &recObserver{}
	f.s.AddObserver(o)
	a := onProc(th, "bootA.1", f.s)
	th.mu.Lock()
	th.lastYield = &yieldInfo{status: TurnCompleted, text: "上一个回合"}
	th.mu.Unlock()
	send := func() (frame string) {
		t.Helper()
		_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: keyedText, Tag: "rep_00000001", Key: "rep_00000001", Peer: "T-1"}, nil)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			got := sentOf(a, "rep_1")
			if len(got) > 0 {
				frame = got[0]
			}
			return frame != ""
		}, 5*time.Second, 5*time.Millisecond)
		assert.NotContains(t, frame, orynAttemptKey)
		return frame
	}
	first := send()
	f.respond(th, first, true, "")
	f.frame(th, `{"type":"prompt_result","id":"`+idOf(t, first)+`","status":"error","agentInvoked":false,"error":{"message":"No model selected."}}`)
	f.arrived(th.id, SendNo)
	got, err := f.s.KeyedSend(f.ctx, th.id, "rep_00000001")
	require.NoError(t, err)
	assert.Zero(t, got, "确定没有执行，可以再投")
	require.Len(t, o.turnEvents(), 1)
	assert.Equal(t, TurnError, o.turnEvents()[0].Status)
	assert.Empty(t, o.turnEvents()[0].Text)
	assert.True(t, o.turnEvents()[0].HasText, "不去会话记录里找正文")

	assert.NotEqual(t, frameKey([]byte(first)), frameKey([]byte(send())))
	f.arrived(th.id, SendPending)
}

// 主人把排着的派发移走：当场按没有执行结算；Core 之后按别的回合给它的结局不算。
func TestQueueRemoveEndsTag(t *testing.T) {
	f, th := startingThread(t)
	o := &recObserver{}
	f.s.AddObserver(o)
	a := onProc(th, "bootA.1", f.s)
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "one", Tag: "rep_1"})
	f.respond(th, cmd, true, "")
	f.frame(th, `{"type":"queue_update","steering":[],"followUp":[{"id":"q1","text":"one"}]}`)
	f.frame(th, `{"type":"queue_update","steering":[{"id":"q1","text":"one"}],"followUp":[]}`)
	assert.Empty(t, o.turnEvents(), "提到前面不是移走")
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"queue_remove","queueId":"q1"}`), nil))
	f.frame(th, `{"type":"queue_update","steering":[],"followUp":[]}`)
	f.respond(th, sentOf(a, "queue_remove")[0], true, "")
	f.frame(th, `{"type":"prompt_result","id":"`+idOf(t, cmd)+`","status":"completed","agentInvoked":true}`)
	require.Len(t, o.turnEvents(), 1)
	assert.Equal(t, queueRemovedError, o.turnEvents()[0].Error)
	assert.Empty(t, o.turnEvents()[0].Text)
}

// 控制面退出时没写出去的投递留着续投：既不算没执行（发起方会再投一次），也不算不确定（会去告诉协调者）。
func TestKeyedDeliveryKeptOnShutdown(t *testing.T) {
	f, th := startingThread(t)
	o := &recObserver{}
	f.s.AddObserver(o)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: keyedText, Tag: "rep_00000001", Key: "rep_00000001", Peer: "T-1"}, nil)
	require.NoError(t, err)
	f.s.Close()
	a := fakeAgent(64)
	close(a.done)
	attach(th, a, "ready")
	th.mu.Lock()
	th.rxProc = "bootA.1"
	f.s.onReadyLocked(context.Background(), th)
	th.mu.Unlock()
	assert.Empty(t, o.turnEvents(), "没有结局")
	f.arrived(th.id, SendPending)

	f2, a2 := restartReady(t, f, th.id)
	require.Eventually(t, func() bool { return len(messageOrder(sent(a2))) == 1 }, 5*time.Second, 5*time.Millisecond)
	f2.arrived(th.id, SendPending)
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.appendLines(th2, th2.orbID, "s.jsonl", 0, userLine("u0", "", keyedText, 1))
	f2.arrived(th.id, SendYes)
	assert.Empty(t, messageOrder(sent(a2)), "只送一次")
}

// 之前写出过、结果未知，用同一个键再写时流正满：这次没写成不说明之前没执行。
func TestRewriteFailureStaysUnsure(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "run", Tag: "srn_1"}, nil)
	require.NoError(t, err)
	require.Len(t, sentOf(a, "run"), 1)

	f2 := f.restart()
	o := &recObserver{}
	f2.s.AddObserver(o)
	f2.s.sendCheck = 5 * time.Millisecond
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	attach(th2, fakeAgent(0), apigen.AgentStatusReady)
	th2.mu.Lock()
	th2.rxProc = "bootA.1"
	f2.s.onReadyLocked(context.Background(), th2)
	th2.mu.Unlock()
	require.Eventually(t, func() bool { return len(o.turnEvents()) > 0 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, TurnUnknown, o.turnEvents()[0].Status)
	never := func(string) bool { return false }
	_, ok, err := f2.s.RecoveredOutcomeMatch(f2.ctx, th.id, "srn_1", never, 0)
	require.NoError(t, err)
	assert.False(t, ok)
	f2.appendLines(th2, th2.orbID, "s.jsonl", 0, userLine("u0", "", "run", 1), assistantLine("a0", "u0", "DONE", "stop", "", 2))
	ev, ok, err := f2.s.RecoveredOutcomeMatch(f2.ctx, th.id, "srn_1", never, 0)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "DONE", ev.Text)
}

// 两路各排一条、只清空其中一路：只有被清掉的算没有执行。清空前后有消息轮到自己、离开队列的，条数对不上，就都不下结论。
func TestQueueClearOnlyItsLane(t *testing.T) {
	both := `{"type":"queue_update","steering":[{"id":"q1","text":"one"}],"followUp":[{"id":"q2","text":"two"}]}`
	for name, tc := range map[string]struct {
		lane, removed string
		updates       []string
		failed        []string
	}{
		"只清插话":     {"steering", "1", []string{`{"type":"queue_update","steering":[],"followUp":[{"id":"q2","text":"two"}]}`}, []string{"srn_1"}},
		"只清排队":     {"followUp", "1", []string{`{"type":"queue_update","steering":[{"id":"q1","text":"one"}],"followUp":[]}`}, []string{"srn_2"}},
		"两路都清":     {"", "2", []string{`{"type":"queue_update","steering":[],"followUp":[]}`}, []string{"srn_1", "srn_2"}},
		"插话刚好轮到执行": {"", "1", []string{`{"type":"queue_update","steering":[],"followUp":[{"id":"q2","text":"two"}]}`, `{"type":"queue_update","steering":[],"followUp":[]}`}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, th := startingThread(t)
			a := onProc(th, "bootA.1", f.s)
			f.respond(th, deliverTagged(t, f, th, a, AutoMessage{Text: "one", Tag: "srn_1"}), true, "")
			f.respond(th, deliverTagged(t, f, th, a, AutoMessage{Text: "two", Tag: "srn_2"}), true, "")
			f.frame(th, both)
			cmd := `{"type":"queue_clear"}`
			if tc.lane != "" {
				cmd = `{"type":"queue_clear","lane":"` + tc.lane + `"}`
			}
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(cmd), nil))
			for _, u := range tc.updates {
				f.frame(th, u)
			}
			f.respond(th, sentOf(a, "queue_clear")[0], true, `{"removed":`+tc.removed+`}`)

			f2 := f.restart()
			for _, tag := range []string{"srn_1", "srn_2"} {
				ev, ok, err := f2.s.RecoveredOutcomeMatch(f2.ctx, th.id, tag, func(string) bool { return false }, 0)
				require.NoError(t, err)
				if slices.Contains(tc.failed, tag) {
					assert.True(t, ok, tag)
					assert.Equal(t, queueRemovedError, ev.Error, tag)
				} else {
					assert.False(t, ok, "%s 没有被移走的证据", tag)
				}
			}
			f2.appendLines(th, th.orbID, "s.jsonl", 0, userLine("u0", "", "one", 1), assistantLine("a0", "u0", "ONE", "stop", "", 2),
				userLine("u1", "a0", "two", 3), assistantLine("a1", "u1", "TWO", "stop", "", 4))
			for tag, want := range map[string]string{"srn_1": "ONE", "srn_2": "TWO"} {
				ev, ok, err := f2.s.RecoveredOutcomeMatch(f2.ctx, th.id, tag, func(string) bool { return false }, 0)
				require.NoError(t, err)
				if !slices.Contains(tc.failed, tag) {
					assert.True(t, ok, tag)
					assert.Equal(t, want, ev.Text, tag)
				}
			}
		})
	}
}

// 还排着就重启：由发送队列续投，这时再投的只等它的结果；另一方已不在范围内的不续投。
func TestKeyedDeliveryResumed(t *testing.T) {
	for _, allow := range []bool{true, false} {
		f, th := startingThread(t)
		f.deliverKeyed(th.id)
		f2 := f.restart()
		f2.s.sendCheck = 5 * time.Millisecond
		f2.s.SetCoordinator(gateCoordinator{allow: allow})
		th2, err := f2.s.get(f2.ctx, th.id)
		require.NoError(t, err)
		if !allow {
			a := onProc(th2, "bootA.2", f2.s)
			f2.arrived(th.id, SendNo)
			assert.Empty(t, sentOf(a, "rep_1"))
			continue
		}
		ack := f2.deliverKeyed(th.id)
		a := onProc(th2, "bootA.2", f2.s)
		frames := sentOf(a, "rep_1")
		require.Len(t, frames, 1)
		f2.respond(th2, frames[0], true, "")
		require.NoError(t, acked(t, ack))
	}
}

// 排着的消息停机太久、续投被拒：明确没有执行，同一个键再投时恰好送出一次，不会一直等上一次的结果，后面的也不受影响。
func TestKeyedDeliveryExpiredThenResent(t *testing.T) {
	send := func(f *fixture, id, key string) {
		t.Helper()
		_, err := f.s.Deliver(f.ctx, id, AutoMessage{Text: "msg " + key, Tag: key, Key: key}, nil)
		require.NoError(t, err)
	}
	f, th := startingThread(t)
	send(f, th.id, "spm_00000001")
	_, err := f.st.DB.Exec(`UPDATE thread_sends SET created_at = ?`, f.s.now()-2*resumeAge.Milliseconds())
	require.NoError(t, err)

	f2 := f.restart()
	o := &recObserver{}
	f2.s.AddObserver(o)
	f2.s.sendCheck = 5 * time.Millisecond
	f2.s.ResumeSends()
	require.Eventually(t, func() bool { return len(o.turnEvents()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.True(t, o.turnEvents()[0].NotRun)
	got, err := f2.s.SendArrived(f2.ctx, th.id, "spm_00000001")
	require.NoError(t, err)
	require.Equal(t, SendNo, got)

	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	a := onProc(th2, "bootA.2", f2.s)
	for _, key := range []string{"spm_00000001", "spm_00000001", "spm_00000002"} {
		send(f2, th.id, key)
	}
	frames := sentOf(a, "msg spm_")
	require.Len(t, frames, 2)
	for i, fr := range frames {
		assert.Contains(t, fr, []string{"spm_00000001", "spm_00000002"}[i])
	}
}

// agent 拒收的如实答复，同一个 Key 可以再投。
func TestKeyedDeliveryRefused(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	ack := f.deliverKeyed(th.id)
	f.respondErr(th, sentOf(a, "rep_1")[0], "agent is busy")
	require.ErrorContains(t, acked(t, ack), "agent is busy")
	f.arrived(th.id, SendNo)
	ack = f.deliverKeyed(th.id)
	frames := sentOf(a, "rep_1")
	require.Len(t, frames, 1)
	f.respond(th, frames[0], true, "")
	require.NoError(t, acked(t, ack))
}

// 正文相同的两次投递，前一次确定没有执行（被拒、没写进流、排队时被主人移走）：会话里那条是后一次的，前一次按没有执行结算。
func TestUnexecutedInputNotClaimed(t *testing.T) {
	never := func(string) bool { return false }
	for name, tc := range map[string]struct {
		drop func(f *fixture, th *thread, a *agentConn)
		want string
	}{
		"被拒": {func(f *fixture, th *thread, a *agentConn) {
			f.respondErr(th, deliverTagged(f.t, f, th, a, AutoMessage{Text: "run", Tag: "srn_1"}), "no model")
		}, "no model"},
		"没写进流": {func(f *fixture, th *thread, a *agentConn) {
			th.mu.Lock()
			th.agent = fakeAgent(0)
			th.mu.Unlock()
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "run", Tag: "srn_1"}, nil)
			require.NoError(f.t, err)
			th.mu.Lock()
			th.agent = a
			th.mu.Unlock()
		}, agentStreamBusy},
		"排队时移走": {func(f *fixture, th *thread, a *agentConn) {
			f.respond(th, deliverTagged(f.t, f, th, a, AutoMessage{Text: "run", Tag: "srn_1"}), true, "")
			f.frame(th, `{"type":"queue_update","steering":[],"followUp":[{"id":"q1","text":"run"}]}`)
			require.NoError(f.t, f.s.Command(context.Background(), th.id, json.RawMessage(`{"type":"queue_remove","queueId":"q1"}`), nil))
			f.respond(th, sentOf(a, "queue_remove")[0], true, "")
		}, queueRemovedError},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, a, _ := readyThread(f)
			tc.drop(f, th, a)
			deliverTagged(t, f, th, a, AutoMessage{Text: "run", Tag: "srn_2"})
			f.appendLines(th, th.orbID, "s.jsonl", 0, userLine("u0", "", "run", 1), assistantLine("a0", "u0", "DONE", "stop", "", 2))
			ev, ok, err := f.s.RecoveredOutcomeMatch(f.ctx, th.id, "srn_2", never, 0)
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, "DONE", ev.Text)
			ev, ok, err = f.s.RecoveredOutcomeMatch(f.ctx, th.id, "srn_1", never, 0)
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, TurnEvent{ThreadID: th.id, Status: TurnError, Error: tc.want, HasText: true, NotRun: true}, ev)
		})
	}
}
