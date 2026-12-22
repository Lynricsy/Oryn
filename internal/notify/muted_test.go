package notify

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func (f *fixture) setMuted(id string, on bool) {
	f.t.Helper()
	v := 0
	if on {
		v = 1
	}
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET muted = ? WHERE id = ?`, v, id)
	require.NoError(f.t, err)
}

// 静音线程：完成、出错与立即通知都不留通知；待答请求留一条已读、不投递的，仍可作答与解决。取消静音后照常通知。
func TestMutedThread(t *testing.T) {
	f := newFixture(t)
	h := newHook(t)
	f.webhookChannel(h.srv.URL+"/in", "", apigen.NotificationKindDone, apigen.NotificationKindError, apigen.NotificationKindInput)
	id := f.thread("Bot 派出的")
	f.setMuted(id, true)

	f.done(id)
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateError, Reason: "boom"})
	f.flush()
	require.NoError(t, f.s.PostThread(f.ctx, id, KindDone, "PR #1 merged"))
	assert.Empty(t, f.notifications())
	assert.Empty(t, f.out.Notes())

	f.s.InputRequested(threads.InputEvent{ThreadID: id, RequestID: "r1", Frame: uiFrame("r1")})
	f.flush()
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.NotNil(t, ns[0].ReadAt, "写入时就已读")
	assert.Empty(t, f.deliveries(ns[0].ID), "不投递")
	require.Len(t, f.out.Notes(), 1)
	assert.NotNil(t, f.out.Notes()[0].ReadAt, "客户端据此不弹提示")
	assert.NotNil(t, f.out.Notes()[0].QuickAnswer, "仍可就地作答")
	f.s.mu.Lock()
	assert.Empty(t, f.s.unread)
	f.s.mu.Unlock()
	f.s.InputResolved(id, "r1")
	f.s.processEvents(f.ctx)
	n, err := f.st.Q.GetNotification(f.ctx, ns[0].ID)
	require.NoError(t, err)
	assert.NotNil(t, n.ResolvedAt)

	f.setMuted(id, false)
	f.done(id)
	ns = f.notifications()
	require.Len(t, ns, 2)
	for _, n := range ns {
		if n.Kind == KindDone {
			assert.Nil(t, n.ReadAt)
			assert.Len(t, f.deliveries(n.ID), 1)
		}
	}
}

// 静音线程不为用不上的完成通知调用总结模型。
func TestMutedThreadSkipsSummary(t *testing.T) {
	m := &fakeSummary{text: "摘要"}
	f, id := summaryFixture(t, m, true, 8)
	f.setMuted(id, true)
	f.settle(id)
	<-f.summaryOf(id).done
	m.mu.Lock()
	defer m.mu.Unlock()
	assert.Empty(t, m.timeouts)
}
