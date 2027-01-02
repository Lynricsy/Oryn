package threads

import (
	"database/sql"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/stretchr/testify/require"
)

func TestResultQuotaRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                                        string
		lateFailure, lateSuccess, end, reload, idle bool
	}{
		{name: "先有失败转录且重启前仍空闲", idle: true},
		{name: "失败和成功转录都迟到", lateFailure: true, lateSuccess: true},
		{name: "工作中重启后失败转录迟到", lateFailure: true, reload: true},
		{name: "等待中停下", end: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newRecoveryLab(t)
			f := l.fixture
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "main.jsonl", 0, msgLine("old-user", "", "user", 1), resultAnswer("old", "old-user", "上次结论", "stop"))
			resultEnd(f, th, "old")
			old := waitResult(t, f.st, th.id, "上次结论")
			resultStart(f, th)
			bounds, err := f.st.Reader().ResultBounds(f.ctx, th.id)
			require.NoError(t, err)
			require.NotNil(t, bounds.ActiveFrom)
			checkWaiting := func() {
				t.Helper()
				got, err := f.st.Reader().ResultBounds(f.ctx, th.id)
				require.NoError(t, err)
				require.Equal(t, bounds, got)
				list, err := f.st.ListThreadResults(f.ctx)
				require.NoError(t, err)
				require.Empty(t, list)
				detail, err := f.st.GetThreadResult(f.ctx, th.id)
				require.NoError(t, err)
				require.Equal(t, old, detail)
			}
			_, off = f.appendLines(th, th.orbID, "main.jsonl", off, msgLine("u", "old", "user", 2))
			if tc.reload {
				f.s.Close()
				f.s = New(f.s.cfg, f.st, recoveryOrbs{f.orbs})
				t.Cleanup(f.s.Close)
				startResultTest(f, nil)
				th, err = f.s.get(f.ctx, th.id)
				require.NoError(t, err)
				onProc(th, "bootB.1")
				th.mu.Lock()
				th.unsynced = false
				th.mu.Unlock()
			}
			if !tc.lateFailure {
				_, off = f.appendLines(th, th.orbID, "main.jsonl", off, recoveryFailure)
			}
			f.frame(th, `{"type":"message_start","messageId":"bad","message":{"role":"assistant"}}`)
			f.frame(th, `{"type":"oryn_entry_committed","messageId":"bad","entryId":"failed"}`)
			f.frame(th, agentEnd(true, assistantMsg("", "error", "usage_limit_reached")))
			checkWaiting()
			if !tc.idle {
				f.frame(th, `{"type":"prompt_result","id":"bad","status":"error","sessionSettled":true}`)
				checkWaiting()
			}
			if tc.lateFailure {
				_, off = f.appendLines(th, th.orbID, "main.jsonl", off, recoveryFailure)
			}
			require.Equal(t, "checking", l.load(th).Phase)
			_, err = f.st.DB.Exec(`UPDATE thread_recoveries SET phase='waiting',reason='quota',resume_at=?,due_at=? WHERE thread_id=?`, l.now, l.now, th.id)
			require.NoError(t, err)
			f.s.Close()
			f.s = New(f.s.cfg, f.st, recoveryOrbs{f.orbs})
			t.Cleanup(f.s.Close)
			l.w.s = f.s
			startResultTest(f, nil)
			th, err = f.s.get(f.ctx, th.id)
			require.NoError(t, err)
			a := fakeAgent(8)
			attach(th, a, apigen.AgentStatusReady)
			checkWaiting()
			if tc.end {
				l.budget.Budget.Enabled = true
				l.budget.Month.Level = apigen.BudgetLevelOver
				l.step(th)
				require.Equal(t, "stopped", l.load(th).Phase)
				require.Eventually(t, func() bool {
					_, err := f.st.Reader().ResultBounds(f.ctx, th.id)
					return err == sql.ErrNoRows
				}, time.Second, time.Millisecond)
				return
			}
			l.dispatch(th, a)
			resultStart(f, th)
			_, off = f.appendLines(th, th.orbID, "main.jsonl", off, `{"type":"custom","id":"move","customType":"oryn-leaf","parentId":"u","activeLeafId":"u"}`)
			checkWaiting()
			if tc.lateSuccess {
				resultEnd(f, th, "ok")
				checkWaiting()
			}
			f.appendLines(th, th.orbID, "main.jsonl", off, resultAnswer("ok", "u", "本次结论", "stop"))
			if !tc.lateSuccess {
				resultEnd(f, th, "ok")
			}
			f.frame(th, `{"type":"session_settled"}`)
			d := waitResult(t, f.st, th.id, "本次结论")
			require.Equal(t, "completed", d.Outcome)
			require.Equal(t, new("u"), d.FromTurn)
			require.Len(t, d.Replies, 1)
			list, err := f.st.ListThreadResults(f.ctx)
			require.NoError(t, err)
			require.Len(t, list, 1)
			require.Equal(t, "本次结论", list[0].Excerpt)
		})
	}
}

func TestResultQuotaCancel(t *testing.T) {
	for _, action := range []string{"停止等待", "手动停止", "切换模型"} {
		t.Run(action, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, _, r := l.waiting()
			require.NoError(t, l.st.Q.BeginResultActivity(l.ctx, db.BeginResultActivityParams{ThreadID: th.id, Cursor: new(int64(0))}))
			startResultTest(l.fixture, nil)
			switch action {
			case "停止等待":
				require.Error(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision + 1}))
				b, err := l.st.Reader().ResultBounds(l.ctx, th.id)
				require.NoError(t, err)
				require.NotNil(t, b.ActiveFrom)
				require.NoError(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}))
			case "手动停止":
				require.NoError(t, l.s.Command(l.ctx, th.id, []byte(`{"type":"abort"}`), noReply))
			case "切换模型":
				require.NoError(t, l.s.Command(l.ctx, th.id, []byte(`{"type":"cycle_model"}`), noReply))
			}
			b, err := l.st.Reader().ResultBounds(l.ctx, th.id)
			require.NoError(t, err)
			require.Nil(t, b.ActiveFrom)
			require.Nil(t, b.CollectFrom)
			_, err = l.st.GetThreadResult(l.ctx, th.id)
			require.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}

func TestResultQuotaRestartStopped(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, r := l.waiting()
	require.NoError(t, l.st.Q.BeginResultActivity(l.ctx, db.BeginResultActivityParams{ThreadID: th.id, Cursor: new(int64(0))}))
	_, err := l.st.Q.StopThreadRecovery(l.ctx, db.StopThreadRecoveryParams{ThreadID: th.id, ID: r.ID, Revision: r.Revision, Reason: "budget"})
	require.NoError(t, err)
	startResultTest(l.fixture, nil)
	_, err = l.st.Reader().ResultBounds(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
	list, err := l.st.ListThreadResults(l.ctx)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestResultQuotaDisabled(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	startResultTest(f, nil)
	resultStart(f, th)
	f.appendLines(th, th.orbID, "main.jsonl", 0, msgLine("u", "", "user", 1), recoveryFailure)
	f.frame(th, agentEnd(true, assistantMsg("", "error", "usage_limit_reached")))
	f.frame(th, `{"type":"prompt_result","id":"bad","status":"error","sessionSettled":true}`)
	_, err := f.st.Reader().ResultBounds(f.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
