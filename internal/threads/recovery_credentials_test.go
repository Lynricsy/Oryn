package threads

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/quota"
)

func TestRecoveryCredentialSessionReply(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, _ := l.waiting()
	th.mu.Lock()
	th.model = new("lab/m")
	th.mu.Unlock()
	for _, tc := range []struct {
		ok           bool
		data, reason string
	}{
		{false, `{}`, "quota"},
		{true, `{"changed":false}`, "quota"},
		{true, `{"changed":true}`, "credential_changed"},
	} {
		require.NoError(t, l.s.Command(l.ctx, th.id, []byte(`{"type":"set_session_oauth_account","credentialId":1}`), nil))
		require.Equal(t, "quota", l.load(th).Reason)
		frames := sent(a)
		require.Len(t, frames, 1)
		l.respond(th, frames[0], tc.ok, tc.data)
		require.Equal(t, tc.reason, l.load(th).Reason)
	}
}

func TestRecoveryCredentialChange(t *testing.T) {
	l := newRecoveryLab(t)
	var group []*thread
	for range 4 {
		th, _, _ := l.waiting()
		group = append(group, th)
	}
	other, _, _ := l.waiting()
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET provider='other' WHERE thread_id=?`, other.id)
	require.NoError(t, err)
	later := l.now + time.Hour.Milliseconds()
	_, err = l.st.DB.Exec(`UPDATE thread_recoveries SET resume_at=?,due_at=?,attempt=1`, later, later)
	require.NoError(t, err)
	first := l.load(group[0])
	l.s.RecoveryCredentials("lab", false, false)
	l.now = *l.load(group[0]).DueAt
	require.Less(t, l.now, later)
	for _, th := range group {
		l.step(th)
		r := l.load(th)
		require.Equal(t, first.Since, r.Since)
		require.EqualValues(t, 1, r.Attempt)
		require.Less(t, *r.DueAt, later)
		require.Equal(t, "waiting", r.Phase)
	}
	require.Equal(t, later, *l.load(other).DueAt)
	r, err := l.w.prepareFor(l.ctx, group[0].id, "lab")
	require.NoError(t, err)
	require.NotNil(t, r)
	l.step(group[1])
	require.Equal(t, "queued", l.load(group[1]).Phase)
	_, err = l.st.DB.Exec(`UPDATE thread_recoveries SET sent_at=? WHERE thread_id=?`, l.now, group[0].id)
	require.NoError(t, err)
	require.NoError(t, l.st.Q.MarkRecoveryAnswered(l.ctx, group[0].id))
	for _, th := range group[1:3] {
		r, err = l.w.prepareFor(l.ctx, th.id, "lab")
		require.NoError(t, err)
		require.NotNil(t, r)
	}
	l.step(group[3])
	require.Equal(t, "queued", l.load(group[3]).Phase)
}

func TestRecoveryCredentialUnknown(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, r := l.waiting()
	later := l.now + 3600000
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET resume_at=?,due_at=?`, later, later)
	require.NoError(t, err)
	calls := 0
	l.s.cfg.RecoveryQuota = quota.New(quota.Config{Logins: func(ctx context.Context, fresh bool) (apigen.ProviderLoginList, error) {
		require.True(t, fresh)
		calls++
		return apigen.ProviderLoginList{}, nil
	}})
	for _, key := range []bool{false, true} {
		l.s.RecoveryCredentials("lab", key, false)
		l.now = *l.load(th).DueAt
		require.Less(t, l.now, later)
		l.step(th)
		got := l.load(th)
		require.Equal(t, r.Since, got.Since)
		require.Equal(t, later, *got.DueAt)
		require.Equal(t, later, *got.ResumeAt)
		require.Equal(t, map[bool]string{false: "credential_unknown", true: "key_unknown"}[key], got.Reason)
		require.Empty(t, a.out)
	}
	require.Equal(t, 2, calls)
}

func (l *recoveryLab) loginCard() (*thread, *agentConn, apigen.LoginRecoveryDecision) {
	l.t.Helper()
	th, a, _ := l.waiting()
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET phase='stopped',reason='login_ready',resume_at=NULL,due_at=NULL WHERE thread_id=?`, th.id)
	require.NoError(l.t, err)
	r := l.load(th)
	return th, a, apigen.LoginRecoveryDecision{Provider: "lab", Action: apigen.LoginRecoveryContinue, Items: []apigen.LoginRecovery{{ThreadID: th.id, ID: r.ID, Revision: r.Revision}}}
}

func TestRecoveryLoginTwoDevices(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, in := l.loginCard()
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]apigen.LoginRecoveryResultStatus, 2)
	for i := range results {
		wg.Go(func() {
			<-start
			got, err := l.s.DecideLoginRecoveries(l.ctx, in)
			if err != nil || len(got) != 1 {
				t.Errorf("操作结果 %v %v", got, err)
				return
			}
			results[i] = got[0].Status
		})
	}
	close(start)
	wg.Wait()
	require.ElementsMatch(t, []apigen.LoginRecoveryResultStatus{apigen.LoginContinued, apigen.LoginChanged}, results)
	l.now = *l.load(th).DueAt
	l.step(th)
	l.dispatch(th, a)
	require.EqualValues(t, 1, l.load(th).Attempt)
}

func TestRecoveryLoginOwnerTakesOver(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, in := l.loginCard()
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		<-start
		done <- l.s.Command(l.ctx, th.id, []byte(`{"type":"prompt","message":"我来处理"}`), noReply)
	}()
	close(start)
	got, err := l.s.DecideLoginRecoveries(l.ctx, in)
	require.NoError(t, err)
	require.NoError(t, <-done)
	require.Contains(t, []apigen.LoginRecoveryResultStatus{apigen.LoginContinued, apigen.LoginChanged}, got[0].Status)
	_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
	l.step(th)
	require.Equal(t, []string{"prompt"}, typesOf(sent(a)))
	got, err = l.s.DecideLoginRecoveries(l.ctx, in)
	require.NoError(t, err)
	require.Equal(t, apigen.LoginChanged, got[0].Status)
}

func TestRecoveryLoginTimerInFlight(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, in := l.loginCard()
	accepted, err := l.s.DecideLoginRecoveries(l.ctx, in)
	require.NoError(t, err)
	require.Equal(t, apigen.LoginContinued, accepted[0].Status)
	l.now = *l.load(th).DueAt
	l.step(th)
	done := make(chan error, 1)
	go func() { done <- l.w.step(l.ctx, th.id) }()
	check := recvFrame(t, a)
	require.Equal(t, []string{"get_state"}, typesOf([]string{check}))
	old, err := l.s.DecideLoginRecoveries(l.ctx, in)
	require.NoError(t, err)
	require.Equal(t, apigen.LoginChanged, old[0].Status)
	l.respond(th, check, true, readyRecoveryState)
	require.NoError(t, <-done)
	require.Equal(t, []string{"retry"}, typesOf(sent(a)))
	require.EqualValues(t, 1, l.load(th).Attempt)
}

func TestRecoveryLoginPartialFailure(t *testing.T) {
	l := newRecoveryLab(t)
	a, _, in := l.loginCard()
	b, _, other := l.loginCard()
	c, _, last := l.loginCard()
	in.Items = append(in.Items, other.Items[0], last.Items[0])
	_, err := l.st.DB.Exec(`CREATE TRIGGER refuse_second BEFORE UPDATE ON thread_recoveries WHEN OLD.thread_id=(SELECT thread_id FROM thread_recoveries WHERE model='blocked') BEGIN SELECT RAISE(ABORT,'private detail'); END`)
	require.NoError(t, err)
	_, err = l.st.DB.Exec(`UPDATE thread_recoveries SET model='blocked' WHERE thread_id=?`, b.id)
	require.NoError(t, err)
	got, err := l.s.DecideLoginRecoveries(l.ctx, in)
	require.NoError(t, err)
	require.Equal(t, []apigen.LoginRecoveryResult{{ThreadID: a.id, Status: apigen.LoginContinued}, {ThreadID: b.id, Status: apigen.LoginFailed, Reason: new("storage_error")}, {ThreadID: c.id, Status: apigen.LoginContinued}}, got)
	require.Nil(t, l.load(b).DueAt)
	require.NotNil(t, l.load(a).DueAt)
	require.NotNil(t, l.load(c).DueAt)
}

func TestRecoveryLoginDecision(t *testing.T) {
	l := newRecoveryLab(t)
	a, _, _ := l.waiting()
	b, _, _ := l.waiting()
	c, _, _ := l.waiting()
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET phase='stopped',reason='signed_out',due_at=NULL,resume_at=NULL,attempt=2`)
	require.NoError(t, err)
	l.s.RecoveryCredentials("lab", false, false)
	require.Equal(t, "signed_out", l.load(a).Reason)
	l.s.RecoveryCredentials("lab", false, true)
	rows, err := l.s.ListLoginRecoveries(l.ctx, "lab")
	require.NoError(t, err)
	require.Len(t, rows, 3)
	pick := func(th *thread) apigen.LoginRecovery {
		r := l.load(th)
		require.Nil(t, r.DueAt)
		require.Contains(t, recoverySummary(r).Actions, apigen.RecoveryContinue)
		return apigen.LoginRecovery{ThreadID: th.id, ID: r.ID, Revision: r.Revision}
	}
	old := pick(b)
	pickA := pick(a)
	pickC := pick(c)
	decide := func(action apigen.LoginRecoveryDecisionAction, items ...apigen.LoginRecovery) []apigen.LoginRecoveryResult {
		v, e := l.s.DecideLoginRecoveries(l.ctx, apigen.LoginRecoveryDecision{Provider: "lab", Action: action, Items: items})
		require.NoError(t, e)
		return v
	}
	require.Equal(t, apigen.LoginDismissed, decide(apigen.LoginRecoveryDismiss, old)[0].Status)
	l.s.RecoveryCredentials("lab", false, true)
	require.Equal(t, "login_dismissed", l.load(b).Reason)
	require.Equal(t, []apigen.LoginRecoveryResult{{ThreadID: a.id, Status: apigen.LoginContinued}, {ThreadID: b.id, Status: apigen.LoginChanged, Reason: new("recovery_changed")}, {ThreadID: c.id, Status: apigen.LoginContinued}}, decide(apigen.LoginRecoveryContinue, pickA, old, pickC))
	require.EqualValues(t, 0, l.load(a).Attempt)
	require.Equal(t, "login_continue", l.load(c).Reason)
	rows, err = l.s.ListLoginRecoveries(l.ctx, "lab")
	require.NoError(t, err)
	require.Empty(t, rows)
	require.Equal(t, apigen.LoginContinued, decide(apigen.LoginRecoveryContinue, pick(b))[0].Status)
	l.now = *l.load(b).DueAt
	l.step(b)
	require.Equal(t, "manual_continue", l.load(b).Reason)
}
