package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	keptText = "[Oryn question oqs_1 · automatic] answered by the owner"
	keptNote = "对「合并吗？」的回答：先等等"
)

func (f *fixture) deliverKept(id string, owner bool) <-chan error {
	f.t.Helper()
	ack := make(chan error, 1)
	_, err := f.s.Deliver(f.ctx, id, AutoMessage{Text: keptText, Tag: "itm_1", Key: "oqs_00000001", Kept: keptNote, OwnerReply: owner}, func(err error) { ack <- err })
	require.NoError(f.t, err)
	return ack
}

// keptAccepted 让 agent 收下一条 kept 的投递，还没读。
func keptAccepted(t *testing.T) (*fixture, *thread, *agentConn, string) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	ack := f.deliverKept(th.id, true)
	frames := sentOf(a, "oqs_1")
	require.Len(t, frames, 1)
	assert.NotContains(t, frames[0], keptNote, "副本不写给 agent")
	f.respond(th, frames[0], true, "")
	require.NoError(t, acked(t, ack))
	return f, th, a, frames[0]
}

// 线程回报与 Space 消息使用普通投递键，等它们确认不应阻止主线切换。交接失败的 kept 消息也不占位。
func TestPendingKeptExcludesOtherSends(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	f.deliverKeyed(th.id)
	require.Len(t, sentOf(a, "rep_1"), 1)
	assert.False(t, f.s.HasPendingKept(f.ctx, th.id))
	ack := f.deliverKept(th.id, true)
	frames := sentOf(a, "oqs_1")
	require.Len(t, frames, 1)
	assert.True(t, f.s.HasPendingKept(f.ctx, th.id))
	f.respond(th, frames[0], false, "")
	require.Error(t, acked(t, ack))
	assert.False(t, f.s.HasPendingKept(f.ctx, th.id))
}

// agent 收下了、还没读到就重启：换进程后恰好再送一次，仍算主人发起；读到之后再重启也不再送。
func TestKeptResentWhenUnread(t *testing.T) {
	f, th, _, _ := keptAccepted(t)
	assert.True(t, f.s.HasPendingKept(f.ctx, th.id), "已收但没读，换进程还会再投")
	f2, a2 := restartOn(t, f, th.id, "bootA.2")
	var frame string
	require.Eventually(t, func() bool {
		if got := sentOf(a2, "oqs_1"); len(got) > 0 {
			frame = got[0]
		}
		return frame != ""
	}, 10*time.Second, 5*time.Millisecond)
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	th2.mu.Lock()
	assert.False(t, th2.autoOnly, "主人的回答带起的回合")
	th2.mu.Unlock()
	f2.respond(th2, frame, true, "")
	f2.appendLines(th2, th2.orbID, "s.jsonl", 0, userLine("u0", "", keptText, 1))

	f3, a3 := restartOn(t, f2, th.id, "bootA.3")
	require.Eventually(t, func() bool {
		rows, err := f3.st.Q.ListOpenThreadSends(f3.ctx, th.id)
		return err == nil && len(rows) == 0
	}, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, sentOf(a2, "oqs_1"))
	assert.Empty(t, sentOf(a3, "oqs_1"))
	assert.False(t, f3.s.HasPendingKept(f3.ctx, th.id), "只留收据不阻止切换")
	assert.Empty(t, f3.copies(th.id))
}

// 读到之后、应答还没记下就重启的，不再送。
func TestKeptNotResentWhenRead(t *testing.T) {
	f, th, _, _ := keptAccepted(t)
	f.appendLines(th, th.orbID, "s.jsonl", 0, userLine("u0", "", keptText, 1))
	f2, a2 := restartOn(t, f, th.id, "bootA.2")
	require.Eventually(t, func() bool {
		rows, err := f2.st.Q.ListOpenThreadSends(f2.ctx, th.id)
		return err == nil && len(rows) == 0
	}, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, sentOf(a2, "oqs_1"))
	require.NoError(t, acked(t, f2.deliverKept(th.id, true)), "同一个键答复第一次的结果")
	assert.Empty(t, sentOf(a2, "oqs_1"))
}

// 写出之后又按过停止的分不清：不再送，把副本留在输入框上方。主人自己的回答可以取回，别的只能复制或丢弃；之后同一个键不再受理。
func TestKeptCopyWhenUnclear(t *testing.T) {
	for _, owner := range []bool{true, false} {
		f, th := startingThread(t)
		a := onProc(th, "bootA.1", f.s)
		ack := f.deliverKept(th.id, owner)
		f.respond(th, sentOf(a, "oqs_1")[0], true, "")
		require.NoError(t, acked(t, ack))
		f.abort(th)

		f2, a2 := restartOn(t, f, th.id, "bootA.2")
		f2.waitCopies(th.id, keptNote)
		assert.False(t, f2.s.HasPendingKept(f2.ctx, th.id), "已经退回的消息不再挡着受限收件")
		d, err := f2.s.GetComposerDraft(f2.ctx, th.id)
		require.NoError(t, err)
		assert.Equal(t, !owner, d.Conflicts[0].Auto())
		require.NoError(t, acked(t, f2.deliverKept(th.id, owner)), "这次运行里还记得 agent 收下过")
		assert.Empty(t, sentOf(a2, "oqs_1"))

		f3, a3 := restartOn(t, f2, th.id, "bootA.3")
		_, err = f3.s.Deliver(f3.ctx, th.id, AutoMessage{Text: keptText, Tag: "itm_1", Key: "oqs_00000001", Kept: keptNote, OwnerReply: owner}, func(error) {})
		var e *Error
		require.ErrorAs(t, err, &e)
		assert.Equal(t, CodeSendReturned, e.Code)
		assert.Empty(t, sentOf(a3, "oqs_1"))
		assert.Len(t, f3.copies(th.id), 1)
	}
}
