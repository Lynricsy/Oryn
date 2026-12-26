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

// 没有送达的消息：静音（主人设的，或 Space、Bot 派出时缺省的，同一列）与归档的线程也写进通知列表，已读、不推送；没静音的照常推送。
// 别的通知在这些线程上照旧不留。
func TestLostMessageKeptWhenMuted(t *testing.T) {
	for _, tc := range []struct{ name, set string }{{"没静音", ""}, {"静音", "muted = 1"}, {"归档", "archived_at = 5"}, {"静音又归档", "muted = 1, archived_at = 5"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			b := newTestBot(t)
			f.linked(b)
			id := f.thread("t")
			quiet := tc.set != ""
			if quiet {
				_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET `+tc.set+` WHERE id = ?`, id)
				require.NoError(t, err)
				require.NoError(t, f.s.PostThread(f.ctx, id, KindError, "别的出错"))
				require.Empty(t, f.notifications())
			}
			f.s.SendOutcomes(f.ctx, false, []threads.SendOutcome{{ThreadID: id, Key: "snd-1", Auto: true}, {ThreadID: id, Key: "snd-2", Auto: true}, {ThreadID: id, Key: "nokey_a"}})
			ns := f.notifications()
			require.Len(t, ns, 1, "合并成一条")
			assert.Equal(t, id, *ns[0].ThreadID)
			assert.Contains(t, ns[0].Body, "自动发来的 2 条")
			assert.Equal(t, quiet, ns[0].ReadAt != nil)
			assert.Len(t, f.deliveries(ns[0].ID), map[bool]int{true: 0, false: 1}[quiet])
			unread, err := f.st.Q.CountUnreadNotifications(f.ctx)
			require.NoError(t, err)
			assert.Equal(t, !quiet, unread == 1)
		})
	}
}

// 需要主人决定的（agent 申请换配置）：静音线程也留在通知列表里，只是不推送；没静音的照常推送。
func TestPostThreadDecisionOnMutedThread(t *testing.T) {
	f := newFixture(t)
	h := newHook(t)
	f.webhookChannel(h.srv.URL+"/in", "", apigen.NotificationKindInput)
	id := f.thread("跑构建")
	f.setMuted(id, true)
	require.NoError(t, f.s.PostThreadDecision(f.ctx, id, "申请把 orb 换成 large"))
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.Equal(t, KindInput, ns[0].Kind)
	assert.NotNil(t, ns[0].ReadAt)
	assert.Empty(t, f.deliveries(ns[0].ID))

	f.setMuted(id, false)
	require.NoError(t, f.s.PostThreadDecision(f.ctx, id, "申请把 orb 换成 xlarge"))
	pushed := 0
	for _, n := range f.notifications() {
		pushed += len(f.deliveries(n.ID))
	}
	assert.Equal(t, 1, pushed)
}
