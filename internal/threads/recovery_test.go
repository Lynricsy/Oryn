package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const recoveryFailure = `{"type":"message","id":"failed","parentId":"u","message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":429,"errorMessage":"usage_limit_reached: 2 hours"}}`

func TestRecoveryRegistration(t *testing.T) {
	at := time.Now().Add(2 * time.Hour).UnixMilli()
	ready := make(chan struct{}, 1)
	qs := quota.New(quota.Config{Logins: func(ctx context.Context, refresh bool) (apigen.ProviderLoginList, error) {
		ready <- struct{}{}
		return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "lab", Accounts: []apigen.ProviderLoginAccount{{Type: "oauth", Quota: &apigen.ProviderLoginQuota{
			FetchedAt: time.Now().UnixMilli(), Limits: []apigen.ProviderLoginLimit{{Label: "5h", WindowMs: new((5 * time.Hour).Milliseconds()), UsedFraction: new(1.0), ResetsAt: &at}},
		}}}}}}, nil
	}})
	f := newFixture(t, Config{RecoveryQuota: qs})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	require.Empty(t, th.live.State, "登记时进程可以已经退出")
	_, end := f.appendLines(th, orb, "main.jsonl", 0, sourceLine("r", "", slowSource), msgLine("u", "r", "user", 1), recoveryFailure)
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("额度未核对")
	}
	var r *apigen.ThreadRecovery
	require.Eventually(t, func() bool {
		got, err := f.s.Get(f.ctx, th.id)
		r = got.Recovery
		return err == nil && r != nil && r.Phase == apigen.RecoveryWaiting
	}, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, "quota", r.Reason)
	require.Equal(t, "slow", *r.Role)
	require.Equal(t, at, *r.ResumeAt)
	require.Equal(t, "5h", r.Window.Label)
	require.Contains(t, r.Actions, apigen.RecoveryStopWaiting)
	list, err := f.s.List(f.ctx, ListFilter{})
	require.NoError(t, err)
	require.Equal(t, r, list[0].Recovery)
	assistant := auth.WithPrincipal(f.ctx, auth.Principal{Kind: auth.KindAssistant})
	hidden, err := f.s.Get(assistant, th.id)
	require.NoError(t, err)
	require.Nil(t, hidden.Recovery)
	list, err = f.s.List(assistant, ListFilter{})
	require.NoError(t, err)
	require.Nil(t, list[0].Recovery)
	_, end = f.appendLines(th, orb, "main.jsonl", end, `{"id":"exit","type":"custom","customType":"session_exit","parentId":"failed"}`)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.Equal(t, r, got.Recovery)
	f.appendLines(th, orb, "main.jsonl", end, msgLine("next", "exit", "user", 2))
	_, err = f.st.Reader().GetThreadRecovery(f.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestRecoveryUpgradeWhileWaiting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state json.RawMessage
	}{
		{"进程已退出", nil},
		{"进程为旧版", raw(`{"isSettled":true}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := time.Now().Add(time.Hour).UnixMilli()
			qs := quota.New(quota.Config{Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
				acct := apigen.ProviderLoginAccount{Type: "oauth", Quota: &apigen.ProviderLoginQuota{
					FetchedAt: time.Now().UnixMilli(), Limits: []apigen.ProviderLoginLimit{{UsedFraction: new(1.0), ResetsAt: &at}},
				}}
				return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "lab", Accounts: []apigen.ProviderLoginAccount{acct}}}}, nil
			}})
			f := newFixture(t, Config{RecoveryQuota: qs})
			orb := f.orb("ready")
			th := f.thread(orb, StateIdle)
			th.live.SetState(tc.state)
			f.appendLines(th, orb, "main.jsonl", 0, msgLine("start", "", "user", 1),
				`{"type":"message","id":"a","parentId":"start","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"call"}]}}`,
				`{"type":"message","id":"u","parentId":"a","message":{"role":"toolResult","toolCallId":"call","isError":true}}`, recoveryFailure)
			var r db.ThreadRecovery
			require.Eventually(t, func() bool {
				var err error
				r, err = f.st.Reader().GetThreadRecovery(f.ctx, th.id)
				return err == nil && r.Phase != "checking"
			}, 2*time.Second, 5*time.Millisecond)
			require.Equal(t, "waiting", r.Phase)
			require.Equal(t, &at, r.DueAt)
			cmd, err := recoveryRetry(f.ctx, f.st.Reader(), r, raw(`{"isSettled":true}`))
			require.NoError(t, err)
			require.Empty(t, cmd)
			cmd, err = recoveryRetry(f.ctx, f.st.Reader(), r, raw(`{"supportsRetryWithoutToolReplay":true}`))
			require.NoError(t, err)
			require.JSONEq(t, `{"type":"retry","replayTools":false}`, string(cmd))
		})
	}
}

func TestRecoveryDisabledOrSuperseded(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cfg := Config{}
		if enabled {
			cfg.RecoveryQuota = quota.New(quota.Config{})
		}
		f := newFixture(t, cfg)
		orb := f.orb("ready")
		th := f.thread(orb, StateIdle)
		lines := []string{msgLine("u", "", "user", 1), recoveryFailure}
		if enabled {
			lines = append(lines, msgLine("new", "failed", "user", 3))
		}
		f.appendLines(th, orb, "main.jsonl", 0, lines...)
		_, err := f.st.Reader().GetThreadRecovery(f.ctx, th.id)
		require.ErrorIs(t, err, sql.ErrNoRows)
	}
}

func TestRecoveryContextIsNotReplacedByLateQuota(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	qs := quota.New(quota.Config{Logins: func(ctx context.Context, _ bool) (apigen.ProviderLoginList, error) {
		close(started)
		select {
		case <-ctx.Done():
		case <-release:
		}
		return apigen.ProviderLoginList{}, nil
	}})
	f := newFixture(t, Config{RecoveryQuota: qs})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	_, end := f.appendLines(th, orb, "main.jsonl", 0, msgLine("u", "", "user", 1), recoveryFailure)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("额度未核对")
	}
	f.appendLines(th, orb, "main.jsonl", end, msgLine("new", "failed", "user", 2), `{"type":"message","id":"later","parentId":"new","message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":402}}`)
	close(release)
	f.s.Close()
	r, err := f.st.Reader().GetThreadRecovery(f.ctx, th.id)
	require.NoError(t, err)
	require.Equal(t, "later", r.EntryID)
	require.Equal(t, "balance", r.Reason)
	require.Nil(t, r.DueAt)
}

func TestRecoveryHorizon(t *testing.T) {
	const now int64 = 100000
	day := (24 * time.Hour).Milliseconds()
	for _, tc := range []struct {
		name        string
		span, delay int64
		want        string
		wait        bool
	}{
		{"周窗只差一小时也停", 7 * day, day / 24, "weekly", false},
		{"一天整", day, day, "quota", true},
		{"总时限而非当前剩余", 0, day + 1, "too_late", false},
		{"没有重置时间", 0, 0, "no_reset", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := apigen.QuotaStatus{State: apigen.QuotaExhausted, Window: &apigen.QuotaStatusWindow{WindowMs: &tc.span}}
			if tc.delay > 0 {
				status.ResumeAt = new(now + tc.delay)
				status.CheckAt = status.ResumeAt
			}
			got := initialQuotaDecision(status, now, now+100)
			require.Equal(t, tc.want, got.Reason)
			require.Equal(t, tc.wait, got.DueAt != nil)
		})
	}
}

func TestRecoveryNoAutomaticRetryOnUncertainTail(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	for _, tail := range []string{
		`{"type":"message","id":"u","parentId":"missing","message":{"role":"toolResult","toolCallId":"call","isError":false}}`,
		`{"type":"message","id":"u","parentId":"a","message":{"role":"toolResult","toolCallId":"call"}}`,
		`{"type":"message","id":"u","parentId":"a","message":{"role":"toolResult","toolCallId":"other","isError":false}}`,
		`{"type":"message","id":"u","parentId":"a","message":{"role":"toolResult","toolCallId":"call","isError":false}}`,
	} {
		th := f.thread(orb, StateIdle)
		f.appendLines(th, orb, "main.jsonl", 0,
			`{"type":"message","id":"a","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"call"},{"type":"toolCall","id":"missing"}]}}`,
			tail, recoveryFailure)
		got, err := recoveryRetry(f.ctx, f.st.Reader(), db.ThreadRecovery{ThreadID: th.id, File: "main.jsonl", EntryID: "failed"}, raw(`{"isSettled":true}`))
		require.NoError(t, err)
		require.Empty(t, got, tail)
	}
}

func TestRecoveryUnknownAndAccessFailures(t *testing.T) {
	now := time.Now().UnixMilli()
	for _, tc := range []struct {
		status apigen.QuotaStatus
		reason string
		check  bool
	}{
		{apigen.QuotaStatus{State: apigen.QuotaUnknown, CheckAt: new(now + 300000)}, "quota_unknown", true},
		{apigen.QuotaStatus{State: apigen.QuotaUnknown, Reason: new(apigen.QuotaSignedOut)}, "signed_out", false},
		{apigen.QuotaStatus{State: apigen.QuotaUnknown, Reason: new(apigen.QuotaUnreadable)}, "unreadable", false},
		{apigen.QuotaStatus{State: apigen.QuotaAvailable}, "model_error", false},
	} {
		got := initialQuotaDecision(tc.status, now, now)
		require.Equal(t, tc.reason, got.Reason)
		require.Equal(t, tc.check, got.DueAt != nil)
		require.Nil(t, got.ResumeAt)
	}
}

func TestRecoveryRetrySafety(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	const old = `{"isSettled":true}`
	const capable = `{"isSettled":true,"supportsRetryWithoutToolReplay":true}`
	for _, tc := range []struct {
		name, state string
		errors      []bool
		want        string
	}{
		{"旧版无工具", old, nil, `{"type":"retry"}`},
		{"旧版成功", old, []bool{false, false}, `{"type":"retry"}`},
		{"旧版失败", old, []bool{true}, ""},
		{"旧版部分失败", old, []bool{true, false}, ""},
		{"明确不支持", `{"supportsRetryWithoutToolReplay":false}`, []bool{true}, ""},
		{"伪能力", `{"supportsRetryWithoutToolReplay":"true"}`, []bool{true}, ""},
		{"缺少进程快照", `null`, nil, ""},
		{"大小写不符", `{"SupportsRetryWithoutToolReplay":true}`, []bool{true}, ""},
		{"新版失败", capable, []bool{true, true}, `{"type":"retry","replayTools":false}`},
		{"新版无工具", capable, nil, `{"type":"retry","replayTools":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := f.thread(orb, StateIdle)
			lines := []string{msgLine("u", "", "user", 1)}
			parent := "u"
			if len(tc.errors) > 0 {
				var calls []map[string]string
				for i := range tc.errors {
					calls = append(calls, map[string]string{"type": "toolCall", "id": fmt.Sprint(i)})
				}
				content, err := json.Marshal(calls)
				require.NoError(t, err)
				lines = append(lines, fmt.Sprintf(`{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","stopReason":"toolUse","content":%s}}`, content))
				parent = "a"
				for i, failed := range tc.errors {
					lines = append(lines, fmt.Sprintf(`{"type":"message","id":"r%d","parentId":%q,"message":{"role":"toolResult","toolCallId":"%d","isError":%t}}`, i, parent, i, failed))
					parent = fmt.Sprint("r", i)
				}
			}
			lines = append(lines, fmt.Sprintf(`{"type":"message","id":"e","parentId":%q,"message":{"role":"assistant","stopReason":"error"}}`, parent), `{"type":"custom","customType":"session_exit","id":"meta","parentId":"e"}`)
			_, end := f.appendLines(th, orb, "m.jsonl", 0, lines...)
			r := db.ThreadRecovery{ThreadID: th.id, File: "m.jsonl", EntryID: "e"}
			got, err := recoveryRetry(f.ctx, f.st.Reader(), r, raw(tc.state))
			require.NoError(t, err)
			if tc.want == "" {
				require.Empty(t, got)
			} else {
				require.JSONEq(t, tc.want, string(got))
			}
			f.appendLines(th, orb, "m.jsonl", end, msgLine("u2", "meta", "user", 3))
			got, err = recoveryRetry(f.ctx, f.st.Reader(), r, raw(capable))
			require.NoError(t, err)
			require.Empty(t, got, "不能跳到另一回合")
		})
	}
}
