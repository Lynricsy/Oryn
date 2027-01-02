package schedule

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func (f *fixture) waitQuota(th string) {
	f.t.Helper()
	now := f.clock.Now()
	f.exec(`INSERT INTO thread_recoveries (thread_id, id, file, entry_id, provider, model, phase, reason, since, due_at)
		VALUES (?, 'rec', 'file', 'entry', 'provider', 'model', 'waiting', 'quota', ?, ?)`, th, now.UnixMilli(), now.Add(time.Hour).UnixMilli())
}

func TestQuotaWaitingPeriodic(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "p"})
	f.exec(`UPDATE schedules SET failures = 2 WHERE id = ?`, s.ID)
	// 到期判断后才开始等，投递同步被拒；下一次到期时已知在等。
	f.th.deliverErr = &threads.Error{Code: "quota_waiting", Message: "额度还没恢复"}
	f.advanceTick(time.Hour)
	f.th.deliverErr = nil
	f.waitQuota(th)
	f.advanceTick(time.Hour)
	runs := f.runs(s.ID)
	require.Len(t, runs, 2)
	for _, r := range runs {
		assert.Equal(t, runSkipped, r.Status)
		assert.Equal(t, "quota_waiting", deref(r.Error))
		assert.NotNil(t, r.FinishedAt)
	}
	assert.Empty(t, f.th.Delivers())
	assert.True(t, f.sched(s.ID).Enabled)
	assert.EqualValues(t, 2, f.sched(s.ID).Failures)
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, th))
	f.advanceTick(30 * time.Minute)
	assert.Empty(t, f.th.Delivers(), "不补周期中跳过的次数")
	f.advanceTick(30 * time.Minute)
	assert.Len(t, f.th.Delivers(), 1)
}

func (f *fixture) quotaOnce(th string, late bool) string {
	f.t.Helper()
	at := f.clock.Now().Add(time.Minute).UnixMilli()
	s := f.putThread(th, Input{Name: "日报", Kind: KindOnce, At: &at, Prompt: "p"})
	if late {
		f.th.deliverErr = &threads.Error{Code: "quota_waiting", Message: "额度还没恢复"}
	} else {
		f.waitQuota(th)
	}
	f.advanceTick(time.Minute)
	if late {
		f.th.deliverErr = nil
		f.waitQuota(th)
	}
	r := f.runs(s.ID)[0]
	require.Equal(f.t, runSkipped, r.Status)
	require.Equal(f.t, "quota_waiting", deref(r.Error))
	require.True(f.t, f.sched(s.ID).Enabled)
	require.Zero(f.t, f.sched(s.ID).Failures)
	assert.Empty(f.t, f.n.Posts(), "额度等待由恢复流程统一提醒")
	return s.ID
}

func TestQuotaWaitingOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		late bool
	}{{"到期前", false}, {"投递时", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			th := f.thread()
			id := f.quotaOnce(th, tc.late)
			f.s = f.newService()
			f.s.recover(f.ctx)
			for range 3 {
				f.advanceTick(10 * time.Minute)
			}
			assert.Empty(t, f.th.Delivers())
			assert.Len(t, f.runs(id), 1)
			assert.EqualValues(t, 1, f.sched(id).RunCount)
			require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, th))
			f.advanceTick(10 * time.Minute)
			require.Len(t, f.th.Delivers(), 1)
			f.done(0)
			f.advanceTick(time.Hour)
			assert.Len(t, f.th.Delivers(), 1)
			assert.False(t, f.sched(id).Enabled)
			assert.Equal(t, runCompleted, f.runs(id)[0].Status)
		})
	}
}

func TestQuotaWaitingOnceManualCompletion(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	id := f.quotaOnce(th, false)
	require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, th))
	f.clock.Advance(time.Second)
	_, err := f.s.RunNow(f.ctx, id)
	require.NoError(t, err)
	f.done(0)
	f.advanceTick(time.Hour)
	assert.Len(t, f.th.Delivers(), 1, "主人手动跑成，不能再补一次")
	assert.False(t, f.sched(id).Enabled)
	assert.Equal(t, runCompleted, f.runs(id)[0].Status)
}

func TestQuotaWaitingOnceOwner(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, leaf string
		completed          bool
	}{
		{"主人做完", "接着做", "ok", true},
		{"仅旧分支成功", "接着做", "error", false},
		{"自动消息", "[Oryn scheduled run \"别的定时\"]", "ok", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			th := f.thread()
			id := f.quotaOnce(th, false)
			require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, th))
			at := f.clock.Now().Add(time.Second).UnixMilli()
			add := func(key string, parent *string, payload string) {
				t.Helper()
				_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: th, File: "s.jsonl", EntryID: key,
					Type: "message", Ts: &at, ParentID: parent, Payload: []byte(payload)})
				require.NoError(t, err)
			}
			add("u", nil, fmt.Sprintf(`{"message":{"role":"user","content":%q}}`, tc.prompt))
			add("ok", new("u"), `{"message":{"role":"assistant","stopReason":"stop","content":"做好了"}}`)
			add("error", new("u"), `{"message":{"role":"assistant","stopReason":"error","content":"失败"}}`)
			f.exec(`UPDATE threads SET last_prompt_at = ?, leaf_entry_id = ? WHERE id = ?`, at, tc.leaf, th)
			f.advanceTick(10 * time.Minute)
			assert.False(t, f.sched(id).Enabled)
			if tc.completed {
				assert.Empty(t, f.th.Delivers())
				assert.Contains(t, deref(f.runs(id)[0].Error), "owner_completed")
			} else {
				assert.Len(t, f.th.Delivers(), 1)
			}
		})
	}
}

func TestQuotaWaitingOnceDeleted(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	id := f.quotaOnce(th, false)
	f.exec(`DELETE FROM threads WHERE id = ?`, th)
	f.advanceTick(time.Hour)
	assert.Empty(t, f.th.Delivers())
	_, err := f.s.Get(f.ctx, id)
	requireCode(t, err, CodeScheduleNotFound)
	assert.Empty(t, f.runs(id), "运行随定时级联删除")
	assert.Empty(t, f.n.Posts())
}

func TestQuotaWaitingOnceStopped(t *testing.T) {
	for _, reason := range []string{"signed_out", "timeout", "attempt_limit", "thread_archived"} {
		t.Run(reason, func(t *testing.T) {
			f := newFixture(t)
			th := f.thread()
			id := f.quotaOnce(th, false)
			if reason == "thread_archived" {
				f.exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, th)
				require.NoError(t, f.st.Q.ForgetThreadRecovery(f.ctx, th))
			} else {
				f.exec(`UPDATE thread_recoveries SET phase = 'stopped', reason = ?, due_at = NULL WHERE thread_id = ?`, reason, th)
			}
			f.advanceTick(10 * time.Minute)
			f.advanceTick(time.Hour)
			assert.Empty(t, f.th.Delivers())
			assert.False(t, f.sched(id).Enabled)
			assert.Nil(t, f.sched(id).NextRunAt)
			assert.Zero(t, f.sched(id).Failures)
			runs := f.runs(id)
			require.Len(t, runs, 1)
			assert.Equal(t, runSkipped, runs[0].Status)
			assert.Contains(t, deref(runs[0].Error), reason)
			assert.Empty(t, f.n.Posts(), "终止只记录原因，不单独通知")
		})
	}
}
