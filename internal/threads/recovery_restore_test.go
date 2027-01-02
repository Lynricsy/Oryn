package threads_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// 复用真实回收、还原、改绑及 agent 流。harness 通常模拟不支持冲刷的旧 orbd，
// 此处在收起前已等失败消息写入，模拟更新后的冲刷确认。fakeomp 不支持 retry，
// 因此以唯一一条已落库的尝试及它返回的拒绝作为送达证据，不把它当作模型成功。
type recoveryArchiveOrbs struct{ *threadstest.Orbs }

func (o recoveryArchiveOrbs) FlushEntries(context.Context, string, string) (bool, error) {
	return true, nil
}

func TestRecoverySavedWorkspace(t *testing.T) {
	for _, action := range []string{"自动到点", "换角色", "继续", "手动重试", "原消息已变"} {
		t.Run(action, func(t *testing.T) {
			w := newWSEnv(t)
			id := w.newThread("")
			sibling := w.newThread(w.orbOf(id))
			w.prompt(id, "fakeomp:error")
			w.waitText(id, `"stopReason":"error"`)
			require.Eventually(t, func() bool { return w.view(id).State == apigen.ThreadStateError }, 10*time.Second, 10*time.Millisecond)
			turns := func() int {
				var n int
				require.NoError(t, w.st.DB.QueryRow(`SELECT count(*) FROM entries WHERE thread_id=? AND type='message'`, sibling).Scan(&n))
				return n
			}
			before := turns()
			var file, entry string
			require.NoError(t, w.st.DB.QueryRow(`SELECT file,entry_id FROM entries WHERE thread_id=? AND json_extract(payload,'$.message.stopReason')='error' ORDER BY seq DESC LIMIT 1`, id).Scan(&file, &entry))
			arc := w.reclaim(w.orbOf(id))
			w.s.Close()
			w.o.Rebind()
			w.cfg.RecoveryQuota = quota.New(quota.Config{})
			w.s = threads.New(w.cfg, w.st, recoveryArchiveOrbs{w.o})
			t.Cleanup(w.s.Close)
			w.s.SetHandOver(w.hand)
			w.s.SetProfiles(w.profiles)
			w.s.SetWorkspaceArchives(w.wsa)
			w.s.SetReclaimer(w.reclaimer)
			w.s.SetSink(w.sink)
			require.NoError(t, w.s.StartSwaps())
			if action == "原消息已变" {
				entry = "unrelated"
			}
			phase, reason := "stopped", "owner_stopped"
			var due *int64
			if action == "自动到点" {
				phase, reason, due = "waiting", "quota", new(time.Now().UnixMilli())
			} else if action == "继续" {
				reason = "disabled"
			}
			_, err := w.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at) VALUES (?,'r',?,?,'lab','m',?,?,?,?,?)`, id, file, entry, phase, reason, time.Now().UnixMilli(), due, due)
			require.NoError(t, err)
			switch action {
			case "换角色":
				require.NoError(t, w.s.SelectRecoveryRole(w.ctx, id, apigen.RecoveryRoleRequest{ID: "r", Revision: 1, Role: new("fast")}))
			case "继续":
				got, e := w.s.DecideLoginRecoveries(w.ctx, apigen.LoginRecoveryDecision{Provider: "lab", Action: apigen.LoginRecoveryContinue, Items: []apigen.LoginRecovery{{ThreadID: id, ID: "r", Revision: 1}}})
				require.NoError(t, e)
				require.Equal(t, apigen.LoginContinued, got[0].Status)
			case "手动重试", "原消息已变":
				require.NoError(t, w.s.RetryRecovery(w.ctx, id, apigen.StopThreadRecoveryRequest{ID: "r", Revision: 1}))
			}
			require.NoError(t, w.s.StartRecovery(w.ctx, func(context.Context) (apigen.BudgetStatus, error) { return apigen.BudgetStatus{}, nil }))
			var row db.ThreadRecovery
			require.Eventually(t, func() bool {
				row, err = w.st.Reader().GetRecoveryCard(w.ctx, id)
				return err == nil && row.Phase == "stopped"
			}, 15*time.Second, 10*time.Millisecond, "没有收到恢复后的明确结果")
			if action == "自动到点" {
				require.Equal(t, "workspace_saved", row.Reason)
				_, e := w.st.Reader().GetLatestSwapOpByArchive(w.ctx, arc)
				require.ErrorIs(t, e, sql.ErrNoRows)
				card := w.view(id).Recovery
				require.NotNil(t, card)
				require.Equal(t, []apigen.ThreadRecoveryActions{apigen.RecoveryContinue, apigen.RecoveryChangeRole}, card.Actions)
				got, e := w.s.DecideLoginRecoveries(w.ctx, apigen.LoginRecoveryDecision{Provider: "lab", Action: apigen.LoginRecoveryContinue, Items: []apigen.LoginRecovery{{ThreadID: id, ID: card.ID, Revision: card.Revision}}})
				require.NoError(t, e)
				require.Equal(t, apigen.LoginContinued, got[0].Status)
				require.Eventually(t, func() bool {
					row, err = w.st.Reader().GetRecoveryCard(w.ctx, id)
					return err == nil && row.Phase == "stopped"
				}, 15*time.Second, 10*time.Millisecond)
			}
			op, err := w.st.Reader().GetLatestSwapOpByArchive(w.ctx, arc)
			require.NoError(t, err)
			require.Equal(t, threads.SwapStageDone, op.Stage)
			require.Equal(t, op.ToOrbID, w.view(id).OrbID)
			require.Equal(t, op.ToOrbID, w.view(sibling).OrbID)
			w.waitIdle(sibling)
			require.Equal(t, before, turns(), "同机其它线程只还原工作区，不得触发回合")
			if action == "原消息已变" {
				require.Equal(t, "workspace_changed", row.Reason)
				require.Nil(t, row.SentAt)
				return
			}
			require.NotNil(t, row.SentAt, "未发送，原因 %s %v", row.Reason, row.WakeReason)
			require.EqualValues(t, 1, row.Attempt)
			require.Nil(t, row.ResentAt)
			if action == "换角色" {
				require.Equal(t, "model_start_failed", row.Reason)
				require.Equal(t, new("fast"), row.Role)
			} else {
				require.Equal(t, "retry_refused", row.Reason)
			}
		})
	}
}
