package threads

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestRecoveryOffStaysParked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 无读连接。即使过了整整一天也不应进入任何到期扫描，关闭服务仍能退出。
		s := &Service{recoveryWake: make(chan struct{}, 1)}
		s.recoveryOff.Store(true)
		var scans atomic.Int32
		w := &recoveryWorker{s: s, now: func() int64 { scans.Add(1); return time.Now().UnixMilli() }}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); w.run(ctx) }()
		synctest.Wait()
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		cancel()
		<-done
		require.Zero(t, scans.Load())
	})
}

func TestRecoveryDefaultReclaimAfterHorizon(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, r := l.waiting()
	l.setOrbState(th.orbID, "stopped")
	now := l.now
	_, err := l.st.DB.Exec(`UPDATE orbs SET created_at=?,last_agent_activity_at=? WHERE id=?`, now-(10*24*time.Hour).Milliseconds(), now-(8*24*time.Hour).Milliseconds(), th.orbID)
	require.NoError(t, err)
	require.NoError(t, l.st.Q.InsertOrbEvent(l.ctx, db.InsertOrbEventParams{OrbID: th.orbID, Ts: now - 100, FromState: "starting", ToState: "ready", Detail: "{}"}))
	_, err = l.st.DB.Exec(`UPDATE threads SET last_message_at=? WHERE id=?`, now, th.id)
	require.NoError(t, err)
	candidates := func(at int64) []db.ListReclaimCandidatesRow {
		rows, e := l.st.Reader().ListReclaimCandidates(l.ctx, db.ListReclaimCandidatesParams{Before: at - config.DefaultOrynd().Workspace.ReclaimAfter.D().Milliseconds()})
		require.NoError(t, e)
		return rows
	}
	require.Empty(t, candidates(r.Since+recoveryHorizon.Milliseconds()))
	require.Equal(t, []db.ListReclaimCandidatesRow{{ID: th.orbID, LastActivity: now}}, candidates(now+(7*24*time.Hour).Milliseconds()))
}

func TestRecoverySettingsDefaultAndReenable(t *testing.T) {
	f := newFixture(t, Config{})
	var reads atomic.Int32
	src := quota.New(quota.Config{Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
		reads.Add(1)
		return apigen.ProviderLoginList{}, nil
	}})
	require.NoError(t, f.st.Q.CreateOwner(f.ctx, db.CreateOwnerParams{DisplayName: "owner", UserHandle: []byte("u"), CreatedAt: 1}))
	require.NoError(t, f.s.ConfigureRecovery(f.ctx, src))
	require.False(t, f.s.AutomaticRecovery())
	first, a, _ := readyThread(f)
	f.appendLines(first, first.orbID, "main.jsonl", 0, msgLine("u", "", "user", 1), recoveryFailure)
	_, err := f.st.Reader().GetRecoveryCard(f.ctx, first.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
	f.s.RecoveryCredentials("lab", false, true)
	require.Zero(t, reads.Load())
	require.Empty(t, sent(a))
	require.NoError(t, f.s.SetAutomaticRecovery(f.ctx, true))
	require.True(t, f.s.AutomaticRecovery())
	next, b, _ := readyThread(f)
	f.frame(next, `{"type":"agent_start"}`)
	f.appendLines(next, next.orbID, "main.jsonl", 0, msgLine("u", "", "user", 1), recoveryFailure)
	r, err := f.st.Reader().GetThreadRecovery(f.ctx, next.id)
	require.NoError(t, err)
	require.NotNil(t, r.DueAt)
	require.NoError(t, f.s.SetAutomaticRecovery(f.ctx, false))
	require.False(t, f.s.AutomaticRecovery())
	card, err := f.st.Reader().GetRecoveryCard(f.ctx, next.id)
	require.NoError(t, err)
	require.Equal(t, "disabled", card.Reason)
	require.Nil(t, card.DueAt)
	require.Contains(t, recoverySummary(card).Actions, apigen.RecoveryContinue)
	require.NoError(t, f.s.SetAutomaticRecovery(f.ctx, true))
	f.s.RecoveryCredentials("lab", true, false)
	due, err := f.st.Reader().HasDueRecoveries(f.ctx)
	require.NoError(t, err)
	require.False(t, due)
	require.Empty(t, sent(b))
	require.Zero(t, reads.Load())
}

func TestRecoveryDisableAfterClaim(t *testing.T) {
	l := newRecoveryLab(t)
	require.NoError(t, l.st.Q.CreateOwner(l.ctx, db.CreateOwnerParams{DisplayName: "owner", UserHandle: []byte("u"), CreatedAt: 1}))
	require.NoError(t, l.s.SetAutomaticRecovery(l.ctx, true))
	th, a, _ := l.waiting()
	other, b, _ := l.waiting()
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET window_scope='separate' WHERE thread_id=?`, other.id)
	require.NoError(t, err)
	l.dispatch(other, b)
	before := l.load(other)
	r, err := l.w.prepareFor(l.ctx, th.id, "lab")
	require.NoError(t, err)
	require.NotNil(t, r)
	done := make(chan error, 1)
	go func() { done <- l.w.dispatch(l.ctx, *r) }()
	probe := recvFrame(t, a)
	require.Equal(t, []string{"get_state"}, typesOf([]string{probe}))
	require.NoError(t, l.s.SetAutomaticRecovery(l.ctx, false))
	l.respond(th, probe, true, readyRecoveryState)
	require.NoError(t, <-done)
	require.Empty(t, sent(a))
	require.Equal(t, before, l.load(other))
	card, err := l.st.Reader().GetRecoveryCard(l.ctx, th.id)
	require.NoError(t, err)
	require.Nil(t, card.DueAt)
	out, err := l.s.DecideLoginRecoveries(l.ctx, apigen.LoginRecoveryDecision{Provider: "lab", Action: apigen.LoginRecoveryContinue, Items: []apigen.LoginRecovery{{ThreadID: th.id, ID: card.ID, Revision: card.Revision}}})
	require.NoError(t, err)
	require.Equal(t, apigen.LoginContinued, out[0].Status)
	l.now = *l.load(th).DueAt
	l.dispatch(th, a)
}

func TestRecoveryOrdinaryErrorNoCard(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, _ := readyThread(l.fixture)
	l.appendLines(th, th.orbID, "main.jsonl", 0, msgLine("u", "", "user", 1), `{"type":"message","id":"ordinary","parentId":"u","message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":500}}`)
	got, err := l.s.Get(l.ctx, th.id)
	require.NoError(t, err)
	require.Nil(t, got.Recovery)
	rows, err := l.s.List(l.ctx, ListFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Nil(t, rows[0].Recovery)
	due, err := l.st.Reader().HasDueRecoveries(l.ctx)
	require.NoError(t, err)
	require.False(t, due)
}

func TestRecoveryHistoryRestart(t *testing.T) {
	l := newRecoveryLab(t)
	stopped, _, r := l.waiting()
	require.NoError(t, l.s.StopWaitingRecovery(l.ctx, stopped.id, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}))
	owners := map[string]string{stopped.id: "owner_stopped"}
	for _, frame := range []string{`{"type":"prompt","message":"我来处理"}`, `{"type":"oryn_select_model","role":"fast"}`, `{"type":"set_model","provider":"new","modelId":"new"}`, `{"type":"set_thinking_level","level":"high"}`} {
		th, a, _ := l.waiting()
		owners[th.id] = "owner_took_over"
		require.NoError(t, l.s.Command(l.ctx, th.id, []byte(frame), noReply))
		cmd := recvFrame(t, a)
		l.respond(th, cmd, true, switchedRole)
		l.step(th)
		require.Empty(t, sent(a))
		l.frame(th, `{"type":"agent_start"}`)
		got, err := l.s.Get(l.ctx, th.id)
		require.NoError(t, err)
		require.NotNil(t, got.Recovery)
		require.Equal(t, "owner_took_over", got.Recovery.Reason)
		require.Empty(t, got.Recovery.Actions)
	}
	l.s.Close()
	s := New(Config{}, l.st, l.orbs)
	t.Cleanup(s.Close)
	require.NoError(t, s.ConfigureRecovery(l.ctx, l.s.cfg.RecoveryQuota))
	s.RecoveryCredentials("lab", false, true)
	for id, reason := range owners {
		card, err := l.st.Reader().GetRecoveryCard(l.ctx, id)
		require.NoError(t, err)
		require.Equal(t, reason, card.Reason)
		require.Nil(t, card.DueAt)
		require.Equal(t, "failed", card.EntryID)
	}
	list, err := s.ListLoginRecoveries(l.ctx, "lab")
	require.NoError(t, err)
	require.Empty(t, list)
	due, err := l.st.Reader().ListDueThreadRecoveries(l.ctx, db.ListDueThreadRecoveriesParams{Now: time.Now().Add(48 * time.Hour).UnixMilli(), Limit: 32})
	require.NoError(t, err)
	require.Empty(t, due)
}
