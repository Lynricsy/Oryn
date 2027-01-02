package threads

import (
	"context"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// RecoveryCredentials 只记录凭据变更，不在登录请求或 Core 回调里访问额度源。
// key 区分密钥与账号；login 只在授权真正成功后置位，切换账号不是重新登录。
func (s *Service) RecoveryCredentials(provider string, key, login bool) {
	if !s.RecoveryEnabled() || provider == "" {
		return
	}
	reason := "credential_changed"
	if key {
		reason = "key_changed"
	}
	changed, err := s.st.Q.SignalRecoveryCredentials(s.ctx, db.SignalRecoveryCredentialsParams{Provider: provider, Now: s.now(), Reason: reason, Login: login})
	if err != nil {
		slog.Warn("更新换凭据后的额度等待失败", "err", err)
		return
	}
	s.publishRecoveries(changed)
}

func (s *Service) publishRecoveries(changed []string) {
	if len(changed) == 0 {
		return
	}
	s.go_(func(ctx context.Context) {
		for _, id := range changed {
			s.publishParent(ctx, id)
		}
	})
}

// ListLoginRecoveries 只在登录成功的那一处列出尚未处理的卡，单条卡片仍可从线程本身访问。
func (s *Service) ListLoginRecoveries(ctx context.Context, provider string) ([]apigen.LoginRecovery, error) {
	out := []apigen.LoginRecovery{}
	if !s.RecoveryEnabled() {
		return out, nil
	}
	rows, err := s.st.Reader().ListLoginRecoveries(ctx, provider)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, apigen.LoginRecovery{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Title: &r.Title})
	}
	return out, nil
}

// 每条独立执行一次条件更新，受理与版本核对在同一条语句里。某条写失败不回滚已受理项。
func (s *Service) DecideLoginRecoveries(ctx context.Context, in apigen.LoginRecoveryDecision) ([]apigen.LoginRecoveryResult, error) {
	if !s.RecoveryEnabled() || !in.Action.Valid() {
		return nil, ErrNotFound
	}
	out := make([]apigen.LoginRecoveryResult, len(in.Items))
	var changed []string
	for i, r := range in.Items {
		result := &out[i]
		result.ThreadID = r.ThreadID
		var n int64
		var err error
		if in.Action == apigen.LoginRecoveryContinue {
			n, err = s.st.Q.ContinueLoginRecovery(ctx, db.ContinueLoginRecoveryParams{Provider: in.Provider, ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Now: s.now()})
			result.Status = apigen.LoginContinued
		} else {
			n, err = s.st.Q.DismissLoginRecovery(ctx, db.DismissLoginRecoveryParams{Provider: in.Provider, ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision})
			result.Status = apigen.LoginDismissed
		}
		switch {
		case err != nil:
			slog.Warn("写入登录后额度决定失败", "thread", r.ThreadID, "err", err)
			result.Status, result.Reason = apigen.LoginFailed, new("storage_error")
		case n == 0:
			result.Status, result.Reason = apigen.LoginChanged, new(CodeRecoveryChanged)
		default:
			changed = append(changed, r.ThreadID)
		}
	}
	s.publishRecoveries(changed)
	if len(changed) > 0 && in.Action == apigen.LoginRecoveryContinue {
		s.signalRecovery()
	}
	return out, nil
}

// 换凭据不代表额度已恢复。保留原来的期限和组，只有新读数明确可用才提前排队。
// 重核后仍经过正常调度的名额、预算、唤醒和发送检查，绝不在这里启动机器。
func (w *recoveryWorker) checkCredentials(ctx context.Context, r db.ThreadRecovery) error {
	fresh := w.changedQuota
	if fresh == nil {
		read, cancel := context.WithTimeout(ctx, 15*time.Second)
		fresh = w.s.recoverySource().AfterCredentialChange(read, r.Provider)
		cancel()
		if w.readings != nil {
			w.changedQuota = fresh
		}
	}
	return w.applyCredentialQuota(ctx, r, fresh(r.Model))
}

func (w *recoveryWorker) applyCredentialQuota(ctx context.Context, r db.ThreadRecovery, status apigen.QuotaStatus) error {
	now := w.now()
	p := db.ClassifyThreadRecoveryParams{Phase: "waiting", Reason: "quota", WindowLabel: r.WindowLabel, WindowMs: r.WindowMs, WindowScope: r.WindowScope, ResumeAt: &now, DueAt: &now}
	switch status.State {
	case apigen.QuotaAvailable:
		if r.Reason == "login_continue" {
			p.Reason = "manual_continue"
		}
	case apigen.QuotaExhausted:
		p = initialQuotaDecision(status, r.Since, now)
	case apigen.QuotaUnknown:
		if r.Reason == "login_continue" && status.Reason != nil && *status.Reason == apigen.QuotaSignedOut {
			p = initialQuotaDecision(status, r.Since, now)
		} else {
			p.Reason = "credential_unknown"
			if r.Reason == "key_changed" || r.Reason == "key_unknown" {
				p.Reason = "key_unknown"
			}
			if r.ResumeAt != nil && *r.ResumeAt > now {
				p.ResumeAt, p.DueAt = r.ResumeAt, r.ResumeAt
			} else {
				next := r.Since + recoveryHorizon.Milliseconds()
				if status.CheckAt != nil && *status.CheckAt > now {
					next = min(next, *status.CheckAt)
				}
				p.Phase, p.ResumeAt, p.DueAt = "checking", nil, &next
			}
			p.CheckAt = p.DueAt
		}
	}
	p.ThreadID, p.ID, p.Revision = r.ThreadID, r.ID, r.Revision
	n, err := w.s.st.Q.ClassifyThreadRecovery(ctx, p)
	if n > 0 {
		w.changed(r.ThreadID)
	}
	return err
}
