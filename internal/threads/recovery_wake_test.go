package threads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (l *recoveryLab) coldAction(kind, state string) (*thread, *agentConn, db.ThreadRecovery) {
	l.t.Helper()
	th, a, r := l.waiting()
	l.setOrbState(th.orbID, state)
	l.s.applyOrbState(th.orbID, state, 100, false)
	if state == "stopped" {
		th.mu.Lock()
		th.agent = nil
		th.agentStatus = apigen.AgentStatusNone
		th.mu.Unlock()
	}
	switch kind {
	case "role":
		req := apigen.RecoveryRoleRequest{ID: r.ID, Revision: r.Revision, Role: new("fast")}
		require.NoError(l.t, l.s.SelectRecoveryRole(l.ctx, th.id, req))
		requireCode(l.t, l.s.SelectRecoveryRole(l.ctx, th.id, req), CodeRecoveryReplaced)
	case "continue":
		_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET phase='stopped',reason='disabled',due_at=NULL WHERE thread_id=?`, th.id)
		require.NoError(l.t, err)
		in := apigen.LoginRecoveryDecision{Provider: r.Provider, Action: apigen.LoginRecoveryContinue, Items: []apigen.LoginRecovery{{ThreadID: th.id, ID: r.ID, Revision: r.Revision}}}
		for _, want := range []apigen.LoginRecoveryResultStatus{apigen.LoginContinued, apigen.LoginChanged} {
			out, e := l.s.DecideLoginRecoveries(l.ctx, in)
			require.NoError(l.t, e)
			require.Equal(l.t, want, out[0].Status)
		}
	case "retry":
		_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET phase='stopped',reason='owner_stopped',due_at=NULL WHERE thread_id=?`, th.id)
		require.NoError(l.t, err)
		token := apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}
		require.NoError(l.t, l.s.RetryRecovery(l.ctx, th.id, token))
		requireCode(l.t, l.s.RetryRecovery(l.ctx, th.id, token), CodeRecoveryReplaced)
	}
	r = l.load(th)
	l.now = *r.DueAt
	return th, a, r
}
func (l *recoveryLab) coldDispatch(th *thread) <-chan error {
	l.t.Helper()
	done := make(chan error, 1)
	go func() { done <- l.w.step(l.ctx, th.id) }()
	select {
	case <-l.orbs.wakes:
	case e := <-done:
		l.t.Fatalf("没有唤醒：%v", e)
	case <-time.After(2 * time.Second):
		l.t.Fatal("没有进入唤醒")
	}
	return done
}
func (l *recoveryLab) coldReady(th *thread, a *agentConn) {
	l.t.Helper()
	attach(th, a, apigen.AgentStatusReady)
	l.setOrbState(th.orbID, "ready")
	l.s.applyOrbState(th.orbID, "ready", 102, false)
	th.mu.Lock()
	l.s.notifyReadyWaiters(th, apigen.AgentStatusReady)
	th.mu.Unlock()
}
func TestRecoveryColdActions(t *testing.T) {
	for _, st := range []string{"frozen", "stopped"} {
		for _, kind := range []string{"role", "continue", "retry"} {
			t.Run(st+"/"+kind, func(t *testing.T) {
				l := newRecoveryLab(t)
				l.s.cfg.CallTimeout = 100 * time.Millisecond
				th, a, _ := l.coldAction(kind, st)
				done := l.coldDispatch(th)
				if st == "stopped" { // 明确让启动跨过旧命令期限，旧实现会在环境就绪前放弃。
					select {
					case e := <-done:
						t.Fatalf("环境没就绪就结束：%v", e)
					case <-time.After(2 * l.s.cfg.CallTimeout):
					}
				}
				card := recoverySummary(l.load(th))
				require.Equal(t, apigen.RecoveryResuming, card.Phase)
				require.Equal(t, []apigen.ThreadRecoveryActions{apigen.RecoveryStopWaiting}, card.Actions)
				require.Empty(t, sent(a))
				l.coldReady(th, a)
				first := recvFrame(t, a)
				if kind == "role" {
					require.Equal(t, []string{"oryn_select_model"}, typesOf([]string{first}))
					l.respond(th, first, true, switchedRole)
					require.NoError(t, <-done)
					l.assertSelectedRetry(th, a)
				} else {
					require.Equal(t, []string{"get_state"}, typesOf([]string{first}))
					l.respond(th, first, true, readyRecoveryState)
					require.NoError(t, <-done)
					require.Equal(t, []string{"retry"}, typesOf(sent(a)))
				}
				require.EqualValues(t, 1, l.load(th).Attempt)
			})
		}
	}
}
func TestRecoveryStopDuringWake(t *testing.T) {
	for _, action := range []string{"stop", "prompt"} {
		t.Run(action, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, _ := l.coldAction("role", "frozen")
			done := l.coldDispatch(th)
			r := l.load(th)
			if action == "stop" {
				require.NoError(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}))
			} else {
				require.NoError(t, l.s.Command(l.ctx, th.id, []byte(`{"type":"prompt","message":"改做别的"}`), noReply))
			}
			select {
			case e := <-done:
				require.NoError(t, e)
			case <-time.After(2 * time.Second):
				t.Fatal("撤销后仍占名额")
			}
			l.coldReady(th, a)
			l.step(th)
			frames := typesOf(sent(a))
			require.NotContains(t, frames, "retry")
			require.NotContains(t, frames, "oryn_select_model")
		})
	}
}
func TestRecoveryColdRestart(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, r := l.coldAction("role", "stopped")
	claimed, e := l.w.prepareFor(l.ctx, th.id, r.Provider)
	require.NoError(t, e)
	require.NotNil(t, claimed)
	// 进程退出时已受理、已领取但没有发到 Core。新实例必须读出目标角色，而不是重发旧模型。
	l.s.Close()
	l.s = New(l.s.cfg, l.st, recoveryOrbs{l.orbs})
	t.Cleanup(l.s.Close)
	l.w.s = l.s
	fresh, e := l.s.get(l.ctx, th.id)
	require.NoError(t, e)
	l.coldReady(fresh, a)
	require.NoError(t, l.s.StartRecovery(l.ctx, func(context.Context) (apigen.BudgetStatus, error) { return apigen.BudgetStatus{}, nil }))
	frame := recvFrame(t, a)
	require.Equal(t, []string{"oryn_select_model"}, typesOf([]string{frame}))
	require.Contains(t, frame, `"role":"fast"`)
	l.respond(fresh, frame, true, switchedRole)
	select {
	case line := <-a.out:
		l.respond(fresh, string(line), true, switchedState)
	case <-time.After(4 * time.Second):
		t.Fatal("缺少重启后的发送核对")
	}
	require.Equal(t, []string{"retry"}, typesOf([]string{recvFrame(t, a)}))
	require.EqualValues(t, 1, l.load(fresh).Attempt)
	require.Empty(t, sent(a))
}
func TestRecoveryWakeFailureBeforeSelection(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, _ := l.coldAction("role", "stopped")
	l.orbs.wakeErr = orbs.ErrOrbLost
	l.step(th)
	r := l.load(th)
	require.Equal(t, "wake_failed", r.Reason)
	require.Equal(t, new("machine_lost"), r.WakeReason)
	require.Nil(t, r.DueAt)
	require.Empty(t, sent(a))
}
