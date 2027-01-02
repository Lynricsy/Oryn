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
	require.Equal(t, "正在查额度，恢复时间还没定", ns[0].Body)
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
	f.advance(3*time.Minute + time.Millisecond)
	require.Empty(t, f.notifications(), "查静止状态时已确认在等，不应先报出错再补进展")
	f.advance(4 * time.Second)
	require.Len(t, f.out.Notes(), 1)
	require.Equal(t, "waiting", f.out.Notes()[0].Recovery.Phase)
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

func TestRecoveryStoppedRollingWindow(t *testing.T) {
	for _, reason := range []string{"weekly", "signed_out"} {
		t.Run(reason, func(t *testing.T) {
			f := newFixture(t)
			b := newTestBot(t)
			f.linked(b)
			// 第一次在整十分钟前，第二次跨过固定格边界。
			f.clock.Advance(9 * time.Minute)
			reset := f.clock.Now().Add(7 * 24 * time.Hour).UnixMilli()
			stop := func(title string) string {
				id := f.thread(title)
				if reason == "weekly" {
					r := f.recovery(id, "checking", "quota_unknown")
					n, err := f.st.Q.ClassifyThreadRecovery(f.ctx, db.ClassifyThreadRecoveryParams{
						ThreadID: id, ID: r.ID, Revision: r.Revision, Phase: "stopped", Reason: reason,
						ResumeAt: &reset, WindowScope: new("same"), WindowMs: new((7 * 24 * time.Hour).Milliseconds()),
					})
					require.NoError(t, err)
					require.EqualValues(t, 1, n)
				} else {
					f.recovery(id, "stopped", reason)
				}
				f.changed(id)
				return id
			}
			a := stop("首次停下")
			require.Equal(t, 1, f.deliverDue())
			next(t, b, "sendMessage")
			first := f.notifications()[0]
			require.NoError(t, f.s.MarkRead(f.ctx, "", first.ID))
			f.clock.Advance(5 * time.Minute)
			f.s = f.newService()
			c := stop("稍后停下")
			require.Len(t, f.notifications(), 1)
			require.Zero(t, f.deliverDue())
			require.Contains(t, next(t, b, "editMessageText").Str("text"), "稍后停下")
			ns := f.out.Notes()
			require.Len(t, ns, 2)
			require.Equal(t, first.ID, ns[1].ID)
			require.Equal(t, 2, ns[1].Recovery.Count)
			require.Equal(t, new(true), ns[1].SilentUpdate)
			f.clock.Advance(48 * time.Hour)
			d := stop("两天后停下")
			f.changed(a)
			f.changed(c)
			f.changed(d)
			require.Len(t, f.notifications(), 2)
			ns = f.out.Notes()
			require.Len(t, ns, 3)
			require.NotEqual(t, first.ID, ns[2].ID)
			require.Nil(t, ns[2].SilentUpdate)
			require.Nil(t, ns[2].ReadAt)
			require.Equal(t, []apigen.RecoveryNoticeTask{{ThreadID: d, Title: "两天后停下"}}, ns[2].Recovery.Tasks)
			require.Equal(t, 1, f.deliverDue())
			txt := next(t, b, "sendMessage").Str("text")
			require.Contains(t, txt, "两天后停下")
			require.NotContains(t, txt, "首次停下")
			require.NotContains(t, txt, "稍后停下")
		})
	}
}

func TestRecoveryStopWindowNotExtended(t *testing.T) {
	f := newFixture(t)
	for i, gap := range []time.Duration{0, 8 * time.Minute, 3 * time.Minute} {
		f.clock.Advance(gap)
		id := f.thread("同名任务")
		f.recovery(id, "stopped", "signed_out")
		f.changed(id)
		ns := f.out.Notes()
		require.Len(t, ns, i+1)
		if i == 2 {
			require.Nil(t, ns[i].SilentUpdate)
			require.Equal(t, []apigen.RecoveryNoticeTask{{ThreadID: id, Title: "同名任务"}}, ns[i].Recovery.Tasks)
		} else {
			require.Equal(t, i+1, ns[i].Recovery.Count)
		}
	}
	require.Len(t, f.notifications(), 2)
}

func TestRecoveryWaitingOutlivesStopWindow(t *testing.T) {
	f := newFixture(t)
	reset := f.clock.Now().Add(8 * time.Hour).UnixMilli()
	for _, title := range []string{"上午", "下午"} {
		id := f.thread(title)
		f.waitForQuota(id, reset, "scope", 1000)
		f.changed(id)
		f.clock.Advance(4 * time.Hour)
		f.s = f.newService()
	}
	ns := f.out.Notes()
	require.Len(t, ns, 2)
	require.Equal(t, ns[0].ID, ns[1].ID)
	require.Equal(t, new(true), ns[1].SilentUpdate)
	require.Equal(t, 2, ns[1].Recovery.Count)
	require.Len(t, f.notifications(), 1)
}

func TestRecoveryNoticeSnapshot(t *testing.T) {
	f := newFixture(t)
	f.s.th = &recoveryThreads{fakeThreads: f.th}
	for _, title := range []string{"补测试", "修脚本", "改翻译"} {
		id := f.thread(title)
		f.recovery(id, "stopped", "signed_out")
		_, err := f.st.DB.ExecContext(f.ctx, `UPDATE thread_recoveries SET provider='anthropic' WHERE thread_id=?`, id)
		require.NoError(t, err)
		f.fail(id)
	}
	f.advance(4 * time.Second)
	ns := f.out.Notes()
	require.Len(t, ns, 1)
	require.Empty(t, ns[0].Body)
	require.NotNil(t, ns[0].Recovery)
	require.Equal(t, 3, ns[0].Recovery.Count)
	require.Equal(t, "signed_out", ns[0].Recovery.Reason)
	require.Equal(t, "anthropic", ns[0].Recovery.Provider)
	require.Equal(t, "Claude", ns[0].Recovery.ProviderName)
	require.Len(t, ns[0].Recovery.Tasks, 3)
	rows := f.notifications()
	require.Len(t, rows, 1)
	require.Equal(t, "Claude 登录失效，3 个任务停下了", rows[0].Title)
	for _, title := range []string{"补测试", "修脚本", "改翻译"} {
		require.Contains(t, rows[0].Body, title)
	}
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
	require.Len(t, ns, 5)
	require.Len(t, f.out.Notes(), 5)
	for _, n := range ns {
		require.Equal(t, KindError, n.Kind)
		require.NotContains(t, n.Title+n.Body, "private")
		require.Contains(t, n.Body, "同组")
		require.Len(t, f.deliveries(n.ID), 1)
	}
	require.Contains(t, ns[4].Title, "登录")
	require.Contains(t, ns[2].Title, "超时")
	f.clock.Advance(11 * time.Minute)
	id := f.thread("下一轮")
	f.recovery(id, "stopped", "timeout")
	f.settle(id)
	f.advance(4 * time.Second)
	ns = f.notifications()
	require.Len(t, ns, 6)
	require.Equal(t, KindError, ns[0].Kind)
	require.Contains(t, ns[0].Title, "超时")
}

func (f *fixture) changed(id string) {
	f.s.RecoveryChanged(id)
	f.s.processEvents(f.ctx)
	f.advance(4 * time.Second)
}

func TestRecoveryLateWaitingOnce(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	f.linked(b)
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
	note := f.notifications()[0]
	require.Equal(t, "正在查额度，恢复时间还没定", note.Body)
	require.Equal(t, 1, f.deliverDue())
	sent := next(t, b, "sendMessage")
	require.Contains(t, sent.Str("text"), note.Body)
	before := f.deliveries(note.ID)
	require.Len(t, before, 1)
	require.NoError(t, f.s.MarkRead(f.ctx, "", note.ID))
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
	require.Len(t, ns, 1)
	require.Equal(t, note.ID, ns[0].ID)
	require.Equal(t, note.CreatedAt, ns[0].CreatedAt)
	require.NotNil(t, ns[0].ReadAt)
	require.Len(t, f.out.Notes(), 2)
	require.Equal(t, "额度用完了，约 1 小时后接着做", ns[0].Body)
	update := f.out.Notes()[1]
	require.Equal(t, note.ID, update.ID)
	require.Equal(t, new(true), update.SilentUpdate)
	require.Equal(t, ns[0].ReadAt, update.ReadAt)
	require.NotNil(t, update.Recovery)
	require.Equal(t, &due, update.Recovery.ResumeAt)
	require.Equal(t, KindError, ns[0].Kind)
	require.Equal(t, before, f.deliveries(note.ID))
	require.Zero(t, f.deliverDue())
	edits := b.Drain()
	require.Len(t, edits, 1)
	require.Equal(t, "editMessageText", edits[0].Method)
	require.Contains(t, edits[0].Str("text"), ns[0].Body)
	chat, msg, ok := parseRef(*before[0].ExternalRef)
	require.True(t, ok)
	require.EqualValues(t, chat, edits[0].Int("chat_id"))
	require.EqualValues(t, msg, edits[0].Int("message_id"))
	// 首条用的是慢查时的 ID，重启后同组新任务也只能更新这一条。
	late := f.thread("后来加入")
	f.waitForQuota(late, due, "", 0)
	f.changed(late)
	require.Len(t, f.notifications(), 1)
	require.Len(t, f.out.Notes(), 3)
	require.Equal(t, note.ID, f.out.Notes()[2].ID)
	require.Equal(t, new(true), f.out.Notes()[2].SilentUpdate)
	require.Equal(t, 2, f.out.Notes()[2].Recovery.Count)
	require.Equal(t, before, f.deliveries(note.ID))
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, id))
	f.changed(id)
	require.Len(t, f.out.Notes(), 3, "清除等待不补发完成")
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
	require.Equal(t, "另一线程", ns[0].Body)
	require.Equal(t, 1, f.out.Notes()[0].Recovery.Count)
	require.Len(t, f.out.Notes(), 1)
}

func (f *fixture) waitForQuota(id string, due int64, scope string, window int64) {
	f.t.Helper()
	r := f.recovery(id, "checking", "quota_unknown")
	n, err := f.st.Q.ClassifyThreadRecovery(f.ctx, db.ClassifyThreadRecoveryParams{
		ThreadID: id, ID: r.ID, Revision: r.Revision, Phase: "waiting", Reason: "quota", DueAt: &due, ResumeAt: &due,
		WindowMs: &window, WindowScope: &scope,
	})
	require.NoError(f.t, err)
	require.EqualValues(f.t, 1, n)
}

func TestRecoveryWaitingGroups(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	f.linked(b)
	due := f.clock.Now().Add(7 * time.Hour).UnixMilli()
	a, c := f.thread("补测试"), f.thread("调样式")
	f.waitForQuota(a, due, "private-a", 1000)
	f.changed(a)
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Equal(t, "补测试", ns[0].Title)
	require.Equal(t, "额度用完了，约 7 小时后接着做", ns[0].Body)
	require.Nil(t, f.out.Notes()[0].SilentUpdate)
	require.NoError(t, f.s.MarkRead(f.ctx, "", ns[0].ID))
	f.s = f.newService()
	f.waitForQuota(c, due, "private-a", 1000)
	f.changed(c)
	f.changed(a)
	require.Len(t, f.notifications(), 1)
	list, err := f.s.List(f.ctx, 10, 0, false)
	require.NoError(t, err)
	require.Zero(t, list.Unread)
	require.Len(t, list.Notifications, 1)
	merged := list.Notifications[0]
	require.Equal(t, ns[0].ID, merged.ID)
	require.Nil(t, merged.SilentUpdate)
	require.Len(t, merged.Deliveries, 1)
	require.ElementsMatch(t, []apigen.RecoveryNoticeTask{{ThreadID: a, Title: "补测试"}, {ThreadID: c, Title: "调样式"}}, merged.Recovery.Tasks)
	require.Len(t, f.out.Notes(), 2)
	require.Equal(t, new(true), f.out.Notes()[1].SilentUpdate)
	require.Equal(t, merged.Recovery, f.out.Notes()[1].Recovery)
	require.Equal(t, 1, f.deliverDue())
	sent := next(t, b, "sendMessage")
	for _, want := range []string{"2 个任务", "补测试", "调样式", "7 小时后"} {
		require.Contains(t, sent.Str("text"), want)
	}
	require.NotContains(t, sent.Str("text"), "private")
	for _, tc := range []struct {
		scope       string
		window, due int64
	}{
		{"private-b", 1000, due},
		{"private-a", 2000, due},
		{"private-a", 1000, due + (48 * time.Hour).Milliseconds()},
	} {
		id := f.thread("不同组")
		f.waitForQuota(id, tc.due, tc.scope, tc.window)
		f.changed(id)
	}
	ns = f.notifications()
	require.Len(t, ns, 4)
	require.Contains(t, ns[0].Body, "约 2 天后")
}

func TestRecoveryBatchResolvesCheckingLast(t *testing.T) {
	f := newFixture(t)
	f.s.th = &recoveryThreads{fakeThreads: f.th}
	slow := f.thread("先查的")
	r := f.recovery(slow, "checking", "quota_unknown")
	f.fail(slow)
	f.advance(4 * time.Minute)
	require.Len(t, f.notifications(), 1)
	initial := f.notifications()[0]
	due := f.clock.Now().Add(time.Hour).UnixMilli()
	fast := f.thread("先收到确认的")
	f.waitForQuota(fast, due, "", 0)
	n, err := f.st.Q.ClassifyThreadRecovery(f.ctx, db.ClassifyThreadRecoveryParams{
		ThreadID: slow, ID: r.ID, Revision: r.Revision, Phase: "waiting", Reason: "quota", DueAt: &due, ResumeAt: &due,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	f.changed(fast)
	f.changed(slow)
	require.Len(t, f.notifications(), 1)
	ns := f.out.Notes()
	require.Len(t, ns, 2)
	require.Equal(t, initial.ID, ns[1].ID)
	require.Equal(t, new(true), ns[1].SilentUpdate)
	require.Equal(t, 2, ns[1].Recovery.Count)
}

func TestRecoveryCheckingOrdinaryAfterNotice(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	f.linked(b)
	f.s.th = &recoveryThreads{fakeThreads: f.th}
	id := f.thread("慢查后确认不是额度问题")
	r := f.recovery(id, "checking", "quota_unknown")
	f.fail(id)
	f.advance(4 * time.Minute)
	require.Len(t, f.notifications(), 1)
	require.Equal(t, 1, f.deliverDue())
	sent := next(t, b, "sendMessage")
	require.NotContains(t, sent.Str("text"), "private-error")
	f.s = f.newService()
	n, err := f.st.Q.StopThreadRecovery(f.ctx, db.StopThreadRecoveryParams{ThreadID: id, ID: r.ID, Revision: r.Revision, Reason: "model_error"})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	f.changed(id)
	f.changed(id)
	ns := f.out.Notes()
	require.Len(t, ns, 2)
	require.Equal(t, ns[0].ID, ns[1].ID)
	require.Equal(t, new(true), ns[1].SilentUpdate)
	require.Nil(t, ns[1].Recovery)
	require.Equal(t, "慢查后确认不是额度问题", ns[1].Title)
	require.Equal(t, "private-error", ns[1].Body)
	require.Len(t, f.notifications(), 1)
	require.Equal(t, ns[1].Body, f.notifications()[0].Body)
	edit := next(t, b, "editMessageText")
	require.Contains(t, edit.Str("text"), "private-error")
	require.NotContains(t, edit.Str("text"), "无法自动接着做")
	require.Zero(t, f.deliverDue())
}

func TestRecoveryStoppedLateJoin(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	f.linked(b)
	for _, title := range []string{"任务甲", "任务乙", "任务丙"} {
		id := f.thread(title)
		f.recovery(id, "stopped", "signed_out")
		f.changed(id)
		f.s = f.newService()
		f.changed(id)
	}
	ns := f.notifications()
	require.Len(t, ns, 1)
	require.Len(t, f.out.Notes(), 3)
	for i, n := range f.out.Notes() {
		require.Equal(t, ns[0].ID, n.ID)
		require.Equal(t, i+1, n.Recovery.Count)
		require.Equal(t, i != 0, n.SilentUpdate != nil && *n.SilentUpdate)
	}
	require.Equal(t, 1, f.deliverDue())
	txt := next(t, b, "sendMessage").Str("text")
	require.NotContains(t, txt, "private")
	require.Contains(t, txt, "登录失效，3 个任务停下了")
	require.Contains(t, txt, "任务甲、任务乙、任务丙")
}

type recoveryOffThreads struct{ *fakeThreads }

func (*recoveryOffThreads) RecoveryEnabled() bool { return false }

func TestRecoverySavedWorkspaceOnce(t *testing.T) {
	f := newFixture(t)
	id := f.thread("待补任务")
	f.recovery(id, "stopped", "workspace_saved")
	f.changed(id)
	f.changed(id)
	notes := f.notifications()
	require.Len(t, notes, 1)
	require.Equal(t, "待补任务", notes[0].Title)
	require.Equal(t, "工作区收起来了，点继续就恢复", notes[0].Body)
	require.Equal(t, "workspace_saved", f.out.Notes()[0].Recovery.Reason)
	for _, title := range []string{"补测试", "补文档"} {
		id = f.thread(title)
		f.recovery(id, "stopped", "workspace_saved")
		f.changed(id)
	}
	notes = f.notifications()
	require.Len(t, notes, 1)
	require.Equal(t, "3 个任务的工作区收起来了", notes[0].Title)
	require.Equal(t, "待补任务、补测试、补文档", notes[0].Body)
}

func TestRecoveryResetJitter(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delta time.Duration
	}{
		{"跨分钟先早后晚", 5 * time.Second}, {"跨分钟先晚后早", -5 * time.Second}, {"两分钟边界", 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			first := f.clock.Now().Add(3*time.Hour + 59*time.Second)
			if tc.delta < 0 {
				first = first.Add(5 * time.Second)
			}
			second := first.Add(tc.delta)
			for i, at := range []time.Time{first, second, first.Add(time.Hour)} {
				id := f.thread("任务")
				f.waitForQuota(id, at.UnixMilli(), "same", 18000000)
				f.changed(id)
				if i == 1 {
					require.Len(t, f.notifications(), 1)
					ns := f.out.Notes()
					require.Len(t, ns, 2)
					require.Equal(t, ns[0].ID, ns[1].ID)
					require.Equal(t, new(true), ns[1].SilentUpdate)
					require.Equal(t, 2, ns[1].Recovery.Count)
					require.Equal(t, new(max(first.UnixMilli(), second.UnixMilli())), ns[1].Recovery.ResumeAt)
				}
				f.s = f.newService()
			}
			require.Len(t, f.notifications(), 2)
		})
	}
}

func TestRecoveryJitterSameBatch(t *testing.T) {
	f := newFixture(t)
	due := f.clock.Now().Add(time.Hour).UnixMilli()
	a, b := f.thread("先到"), f.thread("后到")
	f.waitForQuota(a, due, "scope", 500)
	f.waitForQuota(b, due+4200, "scope", 500)
	f.changed(a)
	f.changed(b)
	ns := f.out.Notes()
	require.Len(t, ns, 1)
	require.Equal(t, 2, ns[0].Recovery.Count)
	require.Equal(t, new(due+4200), ns[0].Recovery.ResumeAt)
}

func TestRecoveryRelativeTelegram(t *testing.T) {
	f := newFixture(t)
	b := newTestBot(t)
	f.linked(b)
	a := f.thread("甲")
	due := f.clock.Now().Add(3*time.Hour + 30*time.Minute).UnixMilli()
	f.waitForQuota(a, due, "same", 1)
	f.changed(a)
	f.clock.Advance(10 * time.Minute)
	require.Equal(t, 1, f.deliverDue())
	txt := next(t, b, "sendMessage").Str("text")
	require.Contains(t, txt, "约 3 小时 20 分钟后接着做")
	require.NotContains(t, txt, "UTC")
	f.clock.Advance(35 * time.Minute)
	c := f.thread("乙")
	f.waitForQuota(c, due, "same", 1)
	f.changed(c)
	edit := next(t, b, "editMessageText").Str("text")
	require.Contains(t, edit, "3 小时 20 分钟后")
	require.NotContains(t, edit, "UTC")
	require.Zero(t, f.deliverDue())
}

func TestRecoveryNoProviderForLocalLimit(t *testing.T) {
	n := &apigen.RecoveryNotice{ProviderName: "Claude", Phase: "stopped", Count: 2, Tasks: []apigen.RecoveryNoticeTask{{Title: "甲"}, {Title: "乙"}}}
	for _, reason := range []string{"budget", "wake_failed", "workspace_changed", "unsafe_retry", "delivery_unknown", "retry_refused"} {
		n.Reason = reason
		title, body := recoveryText(n, "zh-CN", 0)
		require.NotContains(t, title, "Claude", reason)
		require.Equal(t, "甲、乙", body)
		if reason == "budget" {
			require.Equal(t, "到花费上限了，2 个任务停下了", title)
		}
	}
	n.Reason = "balance"
	title, _ := recoveryText(n, "zh-CN", 0)
	require.Equal(t, "Claude 余额不足，2 个任务停下了", title)
}

func TestRecoveryOffOrdinaryError(t *testing.T) {
	f := newFixture(t)
	f.s.th = &recoveryOffThreads{fakeThreads: f.th}
	id := f.thread("普通错误")
	f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateError, Reason: "HTTP 429: quota exhausted"})
	f.advance(defaultDoneDelay)
	ns := f.out.Notes()
	require.Len(t, ns, 1)
	require.Equal(t, apigen.NotificationKindError, ns[0].Kind)
	require.Equal(t, "普通错误", ns[0].Title)
	require.Equal(t, "HTTP 429: quota exhausted", ns[0].Body)
	require.Nil(t, ns[0].Recovery)
	require.Nil(t, ns[0].SilentUpdate)
	f.changed(id)
	require.Len(t, f.notifications(), 1, "清掉最后一张卡关总开关时不补发空错误")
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
