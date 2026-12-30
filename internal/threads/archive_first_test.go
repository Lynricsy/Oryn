package threads

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestArchivedFirstFailure(t *testing.T) {
	for _, before := range []bool{true, false} {
		name := "归档后重试耗尽"
		if before {
			name = "启动失败后归档"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			o := &recObserver{}
			f.s.AddObserver(o)
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "旧任务", Tag: "rep_test"})
			require.NoError(t, err)
			id := out.ID
			th, err := f.s.get(f.ctx, id)
			require.NoError(t, err)
			fail := func(left int) {
				b, err := json.Marshal(apigen.LinkCtlAgentStatusParams{Status: "exited", ThreadID: id, RestartsLeft: &left})
				require.NoError(t, err)
				f.s.onAgentStatus(f.ctx, th.orbID, b)
			}
			if before {
				fail(0)
			} else {
				fail(1)
			}
			require.NoError(t, f.s.Archive(f.ctx, id))
			if !before {
				require.Equal(t, []string{firstSendKey}, f.waitingKeys(id))
				require.Empty(t, f.copies(id))
				fail(0)
			}
			fail(0)
			require.Empty(t, f.waitingKeys(id))
			events := o.turnEvents()
			require.Len(t, events, 1)
			assert.Equal(t, "rep_test", events[0].Tag)
			assert.True(t, events[0].NotRun)
			assert.Contains(t, events[0].Error, "归档时还没送出，没有执行")
			_, err = f.s.Patch(f.ctx, id, apigen.ThreadPatch{Archived: new(false)})
			require.NoError(t, err)
			f2, a := restartReady(t, f, id)
			assert.Zero(t, countText(sent(a), "旧任务"))
			d, err := f2.s.GetComposerDraft(f.ctx, id)
			require.NoError(t, err)
			require.Len(t, d.Conflicts, 1)
			assert.True(t, d.Conflicts[0].Auto())
			assert.Equal(t, "旧任务", d.Conflicts[0].Text)
		})
	}
}

// 旧版留下的首条任务：只结清同一代、还在等结果的派发，已经在送的回报不能动。
func TestArchivedFirstOnRestart(t *testing.T) {
	for name, age := range map[string]time.Duration{"刚归档": time.Minute, "旧归档": 2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			to := f.thread(f.orb("ready"), StateIdle)
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "旧派发", Tag: "rep_old"})
			require.NoError(t, err)
			at := time.Now().Add(-age).UnixMilli()
			_, err = f.st.DB.Exec(`UPDATE threads SET archived_at = ? WHERE id = ?`, at, out.ID)
			require.NoError(t, err)
			for _, gen := range []string{"rep_sending", "rep_old"} {
				require.NoError(t, f.st.Q.UpsertThreadReport(f.ctx, db.UpsertThreadReportParams{ThreadID: out.ID, ReportTo: to.id, RequestedAt: at, Gen: gen}))
				if gen == "rep_sending" {
					_, err = f.st.DB.Exec(`UPDATE thread_reports SET phase='report' WHERE gen=?`, gen)
					require.NoError(t, err)
				}
			}
			f = f.restart()
			o := &recObserver{}
			f.s.AddObserver(o)
			f.s.ResumeSends()
			require.Eventually(t, func() bool {
				row, err := f.st.Reader().GetThread(f.ctx, out.ID)
				return err == nil && len(row.StartupFrames) == 0
			}, 5*time.Second, 5*time.Millisecond, "离线线程无人打开，也应在启动时处理")
			require.Empty(t, f.waitingKeys(out.ID))
			rows, err := f.st.Q.ListThreadReports(f.ctx, out.ID)
			require.NoError(t, err)
			if age > time.Hour {
				require.Len(t, rows, 1)
				assert.Equal(t, "rep_sending", rows[0].Gen)
			} else {
				require.Len(t, rows, 2)
				require.Len(t, o.turnEvents(), 1)
			}
			ev, ok, err := f.s.RecoveredOutcomeMatch(f.ctx, out.ID, "rep_old", nil, at)
			require.NoError(t, err)
			require.True(t, ok && ev.NotRun)
			assert.Contains(t, ev.Error, "归档时还没送出，没有执行")
			f2, a := restartReady(t, f, out.ID)
			assert.Zero(t, countText(sent(a), "旧派发"))
			assert.Equal(t, []string{"旧派发"}, f2.copies(out.ID))
		})
	}
}

func TestArchivedFirstOwnerResend(t *testing.T) {
	f := newFixture(t, Config{})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "自己写的", StartMode: StartModePlan})
	require.NoError(t, err)
	require.NoError(t, f.s.Archive(f.ctx, out.ID))
	f = f.restart()
	_, err = f.s.Patch(f.ctx, out.ID, apigen.ThreadPatch{Archived: new(false)})
	require.NoError(t, err)
	d, err := f.s.GetComposerDraft(f.ctx, out.ID)
	require.NoError(t, err)
	require.Len(t, d.Conflicts, 1)
	require.False(t, d.Conflicts[0].Auto())
	require.Equal(t, "自己写的", d.Conflicts[0].Text)
	f, a := restartReady(t, f, out.ID)
	frames := sent(a)
	assert.NotContains(t, strings.Join(frames, "\n"), startModeFrame[StartModePlan])
	assert.Zero(t, countText(frames, "自己写的"))
	f.sendKeyed(out.ID, "manual-resend", promptText(d.Conflicts[0].Text), noReply)
	assert.Equal(t, 1, countText(sent(a), "自己写的"))
}

// 环境事件读到的行可能已经过时：归档和撤销都以拿到线程锁时的状态为准。
func TestArchivedFirstReadyDecision(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(map[bool]string{false: "就绪时已归档", true: "就绪时已恢复"}[restore], func(t *testing.T) {
			f := newFixture(t, Config{})
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "未启动", Title: "标题", Role: "default"})
			require.NoError(t, err)
			th, err := f.s.get(f.ctx, out.ID)
			require.NoError(t, err)
			row, err := f.st.Q.GetThread(f.ctx, out.ID)
			require.NoError(t, err)
			require.NoError(t, f.s.Archive(f.ctx, out.ID))
			if restore {
				row, err = f.st.Q.GetThread(f.ctx, out.ID)
				require.NoError(t, err)
				_, err = f.s.Patch(f.ctx, out.ID, apigen.ThreadPatch{Archived: new(false)})
				require.NoError(t, err)
			}
			f.s.startOrbThreads(f.ctx, []db.Thread{row})
			if restore {
				th.mu.Lock()
				status := th.agentStatus
				th.mu.Unlock()
				assert.Equal(t, apigen.AgentStatusStarting, status)
				assert.Equal(t, 1, countText(sent(onProc(th, "bootA.1", f.s)), "未启动"))
				assert.Empty(t, f.copies(out.ID))
				return
			}
			assert.Equal(t, []string{"未启动"}, f.copies(out.ID))
			settled, err := f.s.TurnSettled(f.ctx, out.ID)
			require.NoError(t, err)
			assert.True(t, settled, "首批角色与标题也不能再占住队列")
			assert.True(t, f.s.AgentCold(f.ctx, out.ID))
			row, err = f.st.Q.GetThread(f.ctx, out.ID)
			require.NoError(t, err)
			assert.Equal(t, StateIdle, row.State)
		})
	}
}

// 恢复到 error 时旧失败仍有效；已经开始新的启动尝试，则不能按旧状态退回。
func TestArchivedFirstRecoveredFailure(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(map[bool]string{false: "仍离线", true: "已经重试"}[retry], func(t *testing.T) {
			f := newFixture(t, Config{})
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "旧失败"})
			require.NoError(t, err)
			th, err := f.s.get(f.ctx, out.ID)
			require.NoError(t, err)
			f.s.markFailed(f.ctx, th, assert.AnError)
			f = f.restart()
			th, err = f.s.get(f.ctx, out.ID)
			require.NoError(t, err)
			if retry {
				f.s.onAgentStatus(f.ctx, th.orbID, []byte(`{"threadId":"`+th.id+`","status":"starting"}`))
			}
			require.NoError(t, f.s.Archive(f.ctx, out.ID))
			if retry {
				assert.Empty(t, f.copies(out.ID))
				assert.Equal(t, 1, countText(sent(onProc(th, "bootA.1", f.s)), "旧失败"))
			} else {
				assert.Equal(t, []string{"旧失败"}, f.copies(out.ID))
				assert.Zero(t, countText(sent(onProc(th, "bootA.1", f.s)), "旧失败"))
			}
		})
	}
}

// 没有进程会来唤醒附件投递，退回后也不能让它占着队列。
func TestArchivedFirstBeforeAttachmentDelivery(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		t.Error("未启动就退回的任务不应投递附件")
		return nil, assert.AnError
	}})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "带附件", Attachments: []string{attPlain},
		InitTx: func(ctx context.Context, q *db.Queries, id string) error {
			return q.InsertAttachment(ctx, db.InsertAttachmentParams{ID: attPlain, ThreadID: &id, Name: "a.txt", Mime: "text/plain", Size: 1, Sha256: "x", CreatedAt: 1})
		}})
	require.NoError(t, err)
	require.NoError(t, f.s.Archive(f.ctx, out.ID))
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	f.s.startOrbThreads(f.ctx, []db.Thread{row})
	require.Eventually(t, func() bool {
		settled, err := f.s.TurnSettled(f.ctx, out.ID)
		return err == nil && settled
	}, 3*time.Second, 10*time.Millisecond)
	d, err := f.s.GetComposerDraft(f.ctx, out.ID)
	require.NoError(t, err)
	require.Len(t, d.Conflicts, 1)
	assert.Contains(t, d.Conflicts[0].State, attPlain)
	row, err = f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Equal(t, StateIdle, row.State)
}

func TestArchivedFirstReadyRace(t *testing.T) {
	f := newFixture(t, Config{})
	for range 12 {
		out, err := f.s.Create(f.ctx, CreateParams{Prompt: "只处理一次"})
		require.NoError(t, err)
		th, err := f.s.get(f.ctx, out.ID)
		require.NoError(t, err)
		f.s.markFailed(f.ctx, th, assert.AnError)
		a := fakeAgent(32)
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() { <-start; done <- f.s.Archive(f.ctx, out.ID) }()
		close(start)
		th.mu.Lock()
		th.agent, th.rxProc = a, "bootA.1"
		f.s.agentUpLocked(context.Background(), th)
		th.mu.Unlock()
		require.NoError(t, <-done)
		n := countText(sent(a), "只处理一次")
		require.Equal(t, 1, n+len(f.copies(out.ID)))
		if n == 1 {
			assert.Equal(t, "handed_over", f.returnKeys(out.ID, firstSendKey)[firstSendKey])
		}
	}
}
