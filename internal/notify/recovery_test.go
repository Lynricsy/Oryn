package notify

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 假线程不运行 Core。可单独模拟已经 idle 但还没收到静止确认的窗口。
type recoveryThreads struct {
	*fakeThreads
	busy    bool
	onCheck func()
}

func (th *recoveryThreads) TurnSettled(context.Context, string) (bool, error) {
	if th.onCheck != nil {
		th.onCheck()
	}
	return !th.busy, nil
}

func (f *fixture) recovery(id, phase, reason string) db.ThreadRecovery {
	f.t.Helper()
	key := ids.New("rec")
	now := f.clock.Now().UnixMilli()
	p := db.RegisterThreadRecoveryParams{ThreadID: id, ID: key, File: "s.jsonl", EntryID: key,
		Provider: "private-provider", Model: "private-model", Phase: phase, Reason: reason, Since: now}
	if phase != "stopped" {
		p.DueAt = &now
	}
	n, err := f.st.Q.RegisterThreadRecovery(f.ctx, p)
	require.NoError(f.t, err)
	require.EqualValues(f.t, 1, n)
	r, err := f.st.Q.GetRecoveryCard(f.ctx, id)
	require.NoError(f.t, err)
	return r
}

func (f *fixture) fail(id string) {
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateError, Reason: "private-error"})
}

func TestRecoverySilentUntilFinished(t *testing.T) {
	f := newFixture(t)
	id := f.thread("待接续")
	for _, phase := range []string{"checking", "waiting", "queued", "resuming"} {
		f.recovery(id, phase, "quota")
		f.fail(id)
		f.advance(10 * time.Second)
		f.settle(id)
		f.advance(10 * time.Second)
		require.Empty(t, f.out.Notes(), phase)
	}
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking})
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, id))
	f.reply(id, 1, "已完成")
	f.settle(id)
	f.advance(3 * time.Second)
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Equal(t, KindDone, ns[0].Kind)
	require.Equal(t, "已完成", ns[0].Body)
}

func TestRecoveryCheckingDeadline(t *testing.T) {
	f := newFixture(t)
	f.s.th = &recoveryThreads{fakeThreads: f.th}
	id := f.thread("核对额度")
	f.recovery(id, "checking", "quota_unknown")
	f.clock.Advance(time.Minute)
	require.NoError(t, f.st.Q.SetThreadState(f.ctx, db.SetThreadStateParams{ID: id, State: threads.StateError, StateChangedAt: f.clock.Now().UnixMilli()}))
	f.fail(id)
	f.advance(3 * time.Minute)
	require.Empty(t, f.out.Notes(), "从真正停下算，正好三分钟还不报错")
	f.advance(time.Millisecond)
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Equal(t, KindError, ns[0].Kind)
	require.NotContains(t, ns[0].Body, "private")
}

func TestRecoveryWhileWaitingTitle(t *testing.T) {
	f := newFixture(t)
	id := f.thread("")
	f.s.th = &recoveryThreads{fakeThreads: f.th, busy: true}
	f.settle(id)
	f.advance(3 * time.Second)
	f.recovery(id, "checking", "quota_unknown")
	f.advance(4 * time.Minute)
	f.s.TitleUpdated(id)
	f.s.processEvents(f.ctx)
	require.Empty(t, f.notifications())
	f.s.Seen(id)
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, id))
	f.changed(id)
	require.Empty(t, f.notifications(), "接管不补发旧完成")
}

func TestRecoveryMovedDuringCoreCheck(t *testing.T) {
	f := newFixture(t)
	id := f.thread("已查到额度")
	r := f.recovery(id, "checking", "quota_unknown")
	f.s.th = &recoveryThreads{fakeThreads: f.th, onCheck: func() {
		due := f.clock.Now().Add(time.Hour).UnixMilli()
		n, err := f.st.Q.ClassifyThreadRecovery(f.ctx, db.ClassifyThreadRecoveryParams{
			ThreadID: id, ID: r.ID, Revision: r.Revision, Phase: "waiting", Reason: "quota", DueAt: &due, ResumeAt: &due,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		f.s.RecoveryChanged(id)
	}}
	f.fail(id)
	f.advance(4 * time.Minute)
	require.Empty(t, f.notifications(), "查静止状态时已确认在等，不应先报出错再补进展")
}

func TestRecoveryWaitingSkipsSummary(t *testing.T) {
	m := &fakeSummary{text: "旧答复的摘要"}
	f, id := summaryFixture(t, m, true, 8)
	f.recovery(id, "waiting", "quota")
	f.settle(id)
	<-f.summaryOf(id).done
	f.advance(4 * time.Second)
	require.Zero(t, m.callCount())
	require.Empty(t, f.notifications())
}

func TestRecoveryResetRound(t *testing.T) {
	f := newFixture(t)
	reset := f.clock.Now().Add(time.Hour).UnixMilli()
	for i, scope := range []string{"private-a", "private-a", "private-b", "private-b"} {
		id := f.thread("接着做")
		r := f.recovery(id, "checking", "quota_unknown")
		if i == 3 {
			reset += time.Hour.Milliseconds()
		}
		n, err := f.st.Q.ClassifyThreadRecovery(f.ctx, db.ClassifyThreadRecoveryParams{
			ThreadID: id, ID: r.ID, Revision: r.Revision, Phase: "stopped", Reason: "weekly",
			ResumeAt: &reset, WindowScope: &scope, WindowMs: new((7 * 24 * time.Hour).Milliseconds()),
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		f.changed(id)
		f.clock.Advance(5 * time.Minute)
	}
	require.Len(t, f.notifications(), 3)
}

func TestRecoveryNoticeSnapshot(t *testing.T) {
	f := newFixture(t)
	f.s.th = &recoveryThreads{fakeThreads: f.th}
	for range 3 {
		id := f.thread("同组")
		f.recovery(id, "stopped", "attempt_limit")
		f.fail(id)
	}
	f.advance(4 * time.Second)
	ns := f.out.Notes()
	require.Len(t, ns, 1)
	require.Empty(t, ns[0].Body)
	require.NotNil(t, ns[0].Recovery)
	require.Equal(t, 3, ns[0].Recovery.Count)
	require.Equal(t, "attempt_limit", ns[0].Recovery.Reason)
	require.Equal(t, "private-provider", ns[0].Recovery.Provider)
	rows := f.notifications()
	require.Len(t, rows, 1)
	require.Contains(t, rows[0].Body, "3")
}

func TestRecoveryTerminalGroups(t *testing.T) {
	f := newFixture(t)
	f.s.th = &recoveryThreads{fakeThreads: f.th}
	h := newHook(t)
	f.webhookChannel(h.srv.URL+"/on", "", apigen.NotificationKindError)
	f.webhookChannel(h.srv.URL+"/off", "", apigen.NotificationKindDone)
	for _, reason := range []string{"signed_out", "unreadable", "timeout", "unsafe_retry", "attempt_limit"} {
		id := f.thread("同组")
		f.recovery(id, "stopped", reason)
		f.fail(id)
		f.advance(4 * time.Second)
	}
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Len(t, f.out.Notes(), 1)
	require.Equal(t, KindError, ns[0].Kind)
	require.Equal(t, "同组", ns[0].Title)
	require.NotContains(t, ns[0].Body, "private")
	require.Contains(t, ns[0].Body, "登录")
	require.Len(t, f.deliveries(ns[0].ID), 1)
	f.clock.Advance(3 * time.Minute)
	id := f.thread("下一轮")
	f.recovery(id, "stopped", "timeout")
	f.settle(id)
	f.advance(4 * time.Second)
	ns = f.notifications()
	require.Len(t, ns, 2)
	require.Equal(t, KindError, ns[0].Kind)
	require.Contains(t, ns[0].Body, "超时")
}

func (f *fixture) changed(id string) {
	f.s.RecoveryChanged(id)
	f.s.processEvents(f.ctx)
	f.advance(4 * time.Second)
}

func TestRecoveryLateWaitingOnce(t *testing.T) {
	f := newFixture(t)
	id := f.thread("原线程")
	th := &recoveryThreads{fakeThreads: f.th, busy: true}
	f.s.th = th
	r := f.recovery(id, "checking", "quota_unknown")
	f.settle(id)
	f.advance(4 * time.Minute)
	require.Empty(t, f.notifications(), "Core 还在退避不能报错")
	th.busy = false
	f.s.SessionSettled(id)
	f.s.processEvents(f.ctx)
	require.Len(t, f.notifications(), 1)
	f.changed(id)
	require.Len(t, f.notifications(), 1)
	f.s = f.newService()
	f.s.th = th
	f.changed(id)
	require.Len(t, f.out.Notes(), 1)
	due := f.clock.Now().Add(time.Hour).UnixMilli()
	n, err := f.st.Q.ClassifyThreadRecovery(f.ctx, db.ClassifyThreadRecoveryParams{
		ThreadID: id, ID: r.ID, Revision: r.Revision, Phase: "waiting", Reason: "quota", DueAt: &due, ResumeAt: &due,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	f.changed(id)
	f.s = f.newService()
	f.changed(id)
	ns := f.notifications()
	require.Len(t, ns, 2)
	require.Len(t, f.out.Notes(), 2)
	require.Contains(t, ns[0].Body, "等额度")
	require.NotNil(t, f.out.Notes()[1].Recovery)
	require.Equal(t, &due, f.out.Notes()[1].Recovery.ResumeAt)
	require.Equal(t, KindError, ns[0].Kind)
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, id))
	f.changed(id)
	require.Len(t, f.out.Notes(), 2, "清除等待不补发完成")
}

func TestRecoveryChangedFilters(t *testing.T) {
	f := newFixture(t)
	id := f.thread("需接管")
	f.recovery(id, "waiting", "quota")
	f.changed(id)
	for _, reason := range []string{"manual_stop", "login_ready", "login_dismissed", "owner_stopped", "disabled"} {
		f.recovery(id, "stopped", reason)
		f.changed(id)
		f.fail(id)
		f.advance(4 * time.Second)
		require.Empty(t, f.notifications(), reason)
	}
	f.recovery(id, "stopped", "signed_out")
	f.setMuted(id, true)
	f.changed(id)
	f.setMuted(id, false)
	f.s.cfg.Presence.Focus("watch", id)
	f.changed(id)
	require.Empty(t, f.notifications())
	active := f.thread("另一线程")
	f.recovery(active, "stopped", "signed_out")
	f.changed(active)
	f.s = f.newService()
	f.changed(active)
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Equal(t, "另一线程", ns[0].Title)
	require.Len(t, f.out.Notes(), 1)
}

func TestRecoveryCheckingTurnsOutOrdinary(t *testing.T) {
	f := newFixture(t)
	id := f.thread("普通限流")
	r := f.recovery(id, "checking", "quota_unknown")
	f.fail(id)
	f.advance(time.Minute)
	n, err := f.st.Q.StopThreadRecovery(f.ctx, db.StopThreadRecoveryParams{ThreadID: id, ID: r.ID, Revision: r.Revision, Reason: "model_error"})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	f.changed(id)
	f.changed(id)
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Equal(t, "private-error", ns[0].Body)
}

func TestRecoveryAnsweredBeforeClear(t *testing.T) {
	f := newFixture(t)
	id := f.thread("接续结束")
	f.recovery(id, "resuming", "quota")
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE thread_recoveries SET sent_at=since, progress='answered' WHERE thread_id=?`, id)
	require.NoError(t, err)
	f.reply(id, 1, "结果")
	f.settle(id)
	f.advance(5 * time.Second)
	require.Empty(t, f.notifications())
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, id))
	f.changed(id)
	f.changed(id)
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Equal(t, KindDone, ns[0].Kind)
	require.Equal(t, "结果", ns[0].Body)
}
