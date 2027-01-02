package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/quota"
)

const switchedState = `{"isSettled":true,"isStreaming":false,"model":{"provider":"new","id":"m2"},"supportsRetryWithoutToolReplay":true}`
const switchedRole = `{"model":{"provider":"new","id":"m2"},"role":"fast","source":"role"}`

func (l *recoveryLab) selectCard(ctx context.Context, th *thread, a *agentConn, req apigen.RecoveryRoleRequest) (string, <-chan error) {
	l.t.Helper()
	done := make(chan error, 1)
	go func() { done <- l.s.SelectRecoveryRole(ctx, th.id, req) }()
	frame := recvFrame(l.t, a)
	require.Equal(l.t, []string{"oryn_select_model"}, typesOf([]string{frame}))
	return frame, done
}
func (l *recoveryLab) assertSelectedRetry(th *thread, a *agentConn) {
	l.t.Helper()
	r := l.load(th)
	require.Equal(l.t, "model_selected", r.Reason)
	require.Equal(l.t, "new", r.Provider)
	require.Equal(l.t, "m2", r.Model)
	require.LessOrEqual(l.t, *r.DueAt, l.s.now())
	l.now = *r.DueAt
	require.Equal(l.t, []string{"retry"}, typesOf(l.snapshot(th, a, switchedState)))
	require.EqualValues(l.t, 1, l.load(th).Attempt)
	l.step(th)
	require.Empty(l.t, sent(a))
}
func TestRecoverySelectModelNow(t *testing.T) {
	for _, byRole := range []bool{true, false} {
		l := newRecoveryLab(t)
		th, a, r := l.waiting()
		later := l.now + time.Hour.Milliseconds()
		_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET resume_at=?,due_at=?,attempt=2`, later, later)
		require.NoError(t, err)
		l.s.cfg.RecoveryQuota = quota.New(quota.Config{Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
			t.Error("主动切换不能再等旧额度")
			return apigen.ProviderLoginList{}, nil
		}})
		req := apigen.RecoveryRoleRequest{ID: r.ID, Revision: r.Revision}
		if byRole {
			req.Role = new("fast")
		} else {
			req.Provider, req.ModelID = new("new"), new("m2")
		}
		frame, done := l.selectCard(l.ctx, th, a, req)
		l.step(th)
		require.Empty(t, sent(a))
		if byRole {
			require.Contains(t, frame, `"role":"fast"`)
			l.respond(th, frame, true, switchedRole)
		} else {
			require.Contains(t, frame, `"modelId":"m2"`)
			l.respond(th, frame, true, `{"model":{"provider":"new","id":"m2"},"source":"manual"}`)
		}
		require.NoError(t, <-done)
		l.assertSelectedRetry(th, a)
	}
}

func TestRecoverySelectAtDeadline(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, r := l.waiting()
	req := apigen.RecoveryRoleRequest{ID: r.ID, Revision: r.Revision, Role: new("fast")}
	// 到期方已读出原登记但还没认领。两个设备同时提交同一张卡，只能接受一个。
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() { <-start; done <- l.s.SelectRecoveryRole(l.ctx, th.id, req) }()
	}
	close(start)
	frame := recvFrame(t, a)
	requireCode(t, <-done, CodeRecoveryReplaced)
	won, err := l.w.claim(l.ctx, &r)
	require.NoError(t, err)
	require.False(t, won)
	l.respond(th, frame, true, switchedRole)
	require.NoError(t, <-done)
	require.Empty(t, sent(a))
	l.assertSelectedRetry(th, a)
}

func TestRecoverySelectRevoked(t *testing.T) {
	for _, tc := range []string{"取消", "拒绝", "不回", "模型已变", "启动失败"} {
		t.Run(tc, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			ctx, cancel := context.WithCancel(l.ctx)
			defer cancel()
			frame, done := l.selectCard(ctx, th, a, apigen.RecoveryRoleRequest{ID: r.ID, Revision: r.Revision, Role: new("fast")})
			if tc == "取消" {
				require.NoError(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: l.load(th).ID, Revision: l.load(th).Revision}))
			}
			if tc == "不回" {
				cancel()
				requireCode(t, <-done, CodeModelSwitchFailed)
			}
			l.respond(th, frame, tc != "拒绝", switchedRole)
			switch tc {
			case "取消":
				requireCode(t, <-done, CodeRecoveryChanged)
				_, err := l.st.Reader().GetThreadRecovery(l.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
			case "拒绝":
				requireCode(t, <-done, CodeModelUnavailable)
				require.Equal(t, CodeModelUnavailable, l.load(th).Reason)
			case "不回":
				require.Equal(t, CodeModelSwitchFailed, l.load(th).Reason)
			default:
				require.NoError(t, <-done)
				l.now = *l.load(th).DueAt
				if tc == "模型已变" {
					require.Empty(t, l.snapshot(th, a, readyRecoveryState))
				} else {
					frames := l.snapshot(th, a, switchedState)
					require.Len(t, frames, 1)
					l.respond(th, frames[0], true, `{"retried":false}`)
				}
				got := l.load(th)
				require.Equal(t, "new", got.Provider)
				require.Equal(t, CodeModelStartFailed, got.Reason)
			}
			card, err := l.st.Reader().GetRecoveryCard(l.ctx, th.id)
			require.NoError(t, err)
			require.Nil(t, card.DueAt)
			require.Empty(t, sent(a))
		})
	}
}

func TestRecoveryManualRetryOnce(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, r := l.waiting()
	require.NoError(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}))
	card, err := l.st.Reader().GetRecoveryCard(l.ctx, th.id)
	require.NoError(t, err)
	req := apigen.StopThreadRecoveryRequest{ID: card.ID, Revision: card.Revision}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { errs[i] = l.s.RetryRecovery(l.ctx, th.id, req) })
	}
	wg.Wait()
	if errs[0] != nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	require.NoError(t, errs[0])
	requireCode(t, errs[1], CodeRecoveryReplaced)
	l.now = *l.load(th).DueAt
	frames := l.snapshot(th, a, readyRecoveryState)
	require.Len(t, frames, 1)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(frames[0]), &m))
	require.Equal(t, "retry", m["type"])
	require.NotContains(t, m, "replayTools")
}
