package threads

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// 收件方已经收下、发起方还没记下就重启：用同一个 Key 再投，直接得到「已收下」，agent 不会再读到一次。
func TestKeyedDeliveryOnce(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	ack := f.deliverKeyed(th.id)
	frames := sentOf(a, "rep_1")
	require.Len(t, frames, 1)
	f.respond(th, frames[0], true, "")
	require.NoError(t, acked(t, ack))
	f.appendLines(th, th.orbID, "s.jsonl", 0, userLine("u0", "", keyedText, f.s.now()))

	f2 := f.restart()
	f2.s.sendCheck = 5 * time.Millisecond
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	a2 := onProc(th2, "bootA.2", f2.s)
	require.NoError(t, acked(t, f2.deliverKeyed(th.id)))
	f2.arrived(th.id, SendYes)
	require.NoError(t, acked(t, f2.deliverKeyed(th.id)))
	assert.Empty(t, sentOf(a2, "rep_1"))
}

// 写给收件方的途中重启、会话里没有它：不能因为记录先写了就当作收下。核对之后可以用同一个 Key 重投，恰好再送一次。
func TestKeyedDeliveryLostInFlight(t *testing.T) {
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
	f2.arrived(th.id, SendNo)
	assert.Empty(t, sentOf(a2, "rep_1"))
	assert.Empty(t, f2.copies(th.id), "主人没有写过它，不放到输入框上方")
	ack := f2.deliverKeyed(th.id)
	frames := sentOf(a2, "rep_1")
	require.Len(t, frames, 1)
	f2.respond(th2, frames[0], true, "")
	require.NoError(t, acked(t, ack))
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
