package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// auth 只解码公开字段，不把凭据文件路径、原始输出或登录码写进错误。
type authResult struct {
	Authenticated   *bool  `json:"authenticated"`
	Pending         bool   `json:"pending"`
	VerificationURL string `json:"verification_url"`
	Phrase          string `json:"phrase"`
}

func (s *Service) auth(ctx context.Context, action string) (authResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := []string{"auth", action}
	if action == "login" {
		args = append(args, "--client-name", "Oryn")
	}
	cmd := s.link.command(ctx, s.link.path, append(args, "--format", "json")...)
	out := tail{limit: 64 << 10}
	cmd.Stdout = &out
	if err := procgroup.RunKeepDescendants(cmd); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return authResult{}, fmt.Errorf("link-cli auth %s: %w", action, err)
	}
	if action == "logout" {
		return authResult{}, nil
	}
	var values []authResult
	if err := json.Unmarshal(out.buf, &values); err != nil || len(values) != 1 || (action == "status" && values[0].Authenticated == nil) {
		return authResult{}, fmt.Errorf("link-cli auth %s 没有返回有效状态", action)
	}
	return values[0], nil
}

// readAccount 用于启动与安装完成，与登录和退出共用 authMu。
func (s *Service) readAccount(ctx context.Context, installed bool) apigen.PaymentsLinkAccount {
	account := apigen.PaymentsLinkAccount{State: apigen.PaymentsLinkAccountUnknown}
	if installed {
		v, err := s.auth(ctx, "status")
		switch {
		case err != nil:
			account.Error = new(err.Error())
		case *v.Authenticated:
			account.State = apigen.PaymentsLinkSignedIn
		default:
			account.State = apigen.PaymentsLinkSignedOut
		}
	}
	return account
}

// BeginLinkLogin 复用尚未完成的设备登录；成功状态由后台 auth status 推进。
func (s *Service) BeginLinkLogin(ctx context.Context) error {
	s.authMu.Lock()
	defer func() {
		s.authMu.Unlock()
		s.Refresh()
	}()
	s.mu.Lock()
	s.link.probe(ctx)
	installed, signedIn, pending := s.link.installed(), s.account.State == apigen.PaymentsLinkSignedIn, s.pollCancel != nil
	retry := s.login != nil
	s.mu.Unlock()
	if !installed {
		return notInstalled("link-cli")
	}
	if signedIn {
		return conflict("already_signed_in", "Link 已登录")
	}
	if pending {
		return nil
	}
	if retry {
		// 轮询失败或本地超时时，CLI 仍可能有待定登录；重新申请前先确认没换到凭据。
		status, err := s.auth(ctx, "status")
		if err != nil {
			return upstream(err)
		}
		if *status.Authenticated {
			s.mu.Lock()
			s.clearLoginLocked()
			s.account = apigen.PaymentsLinkAccount{State: apigen.PaymentsLinkSignedIn}
			s.mu.Unlock()
			return nil
		}
		if status.Pending {
			if _, err := s.auth(ctx, "logout"); err != nil {
				return upstream(err)
			}
		}
	}
	v, err := s.auth(ctx, "login")
	if err != nil {
		return upstream(err)
	}
	u, err := url.Parse(v.VerificationURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || v.Phrase == "" {
		return upstream(errors.New("Link 没有返回有效的验证链接与口令"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	expires := time.Now().Add(15 * time.Minute)
	poll, cancel := context.WithDeadline(s.ctx, expires)
	s.pollCancel = cancel
	login := &apigen.PaymentsLinkLogin{State: apigen.PaymentsLinkLoginPending, VerificationURL: v.VerificationURL, Phrase: v.Phrase, ExpiresAt: new(expires.UnixMilli())}
	s.login = login
	s.wg.Go(func() { s.pollLogin(poll, login) })
	return nil
}

func (s *Service) pollLogin(ctx context.Context, pending *apigen.PaymentsLinkLogin) {
	failures := 0
	for {
		select {
		case <-ctx.Done():
		case <-time.After(s.pollInterval):
		}
		s.authMu.Lock()
		// 等待 authMu 期间，即使旧的 deadline 已到，登录也可能已取消或被替换。
		s.mu.Lock()
		current := s.login == pending
		s.mu.Unlock()
		if !current || ctx.Err() == context.Canceled {
			s.authMu.Unlock()
			return
		}
		var v authResult
		var err error
		if ctx.Err() == nil {
			v, err = s.auth(ctx, "status")
		}
		if err == nil {
			failures = 0
		} else {
			failures++
		}
		s.mu.Lock()
		login := *pending
		switch {
		case ctx.Err() == context.Canceled:
			s.mu.Unlock()
			s.authMu.Unlock()
			return
		case ctx.Err() == context.DeadlineExceeded:
			login.State = apigen.PaymentsLinkLoginExpired
		case err != nil && failures >= 3:
			login.State, login.Error = apigen.PaymentsLinkLoginFailed, new(err.Error())
		case err == nil && *v.Authenticated:
			s.account = apigen.PaymentsLinkAccount{State: apigen.PaymentsLinkSignedIn}
		case err == nil && !v.Pending:
			login.State = apigen.PaymentsLinkLoginExpired
		default:
			s.mu.Unlock()
			s.authMu.Unlock()
			continue
		}
		s.clearLoginLocked()
		if login.State != apigen.PaymentsLinkLoginPending {
			s.login = &login
		}
		s.mu.Unlock()
		s.authMu.Unlock()
		s.Refresh()
		return
	}
}

func (s *Service) clearLoginLocked() {
	if s.pollCancel != nil {
		s.pollCancel()
		s.pollCancel = nil
	}
	s.login = nil
}

// CancelLinkLogin 放弃待定授权。若轮询已换到凭据，不再执行 logout。
func (s *Service) CancelLinkLogin(ctx context.Context) error { return s.logout(ctx, true) }

// SignOutLink 清除 Link 凭据并撤回工具。
func (s *Service) SignOutLink(ctx context.Context) error { return s.logout(ctx, false) }

func (s *Service) logout(ctx context.Context, cancelOnly bool) error {
	s.authMu.Lock()
	s.mu.Lock()
	skip := cancelOnly && (s.login == nil || s.account.State == apigen.PaymentsLinkSignedIn)
	s.clearLoginLocked()
	installed := s.link.installed()
	s.mu.Unlock()
	if skip || !installed {
		s.authMu.Unlock()
		if !installed && !cancelOnly {
			return notInstalled("link-cli")
		}
		return nil
	}
	_, err := s.auth(ctx, "logout")
	if err == nil {
		s.mu.Lock()
		s.account = apigen.PaymentsLinkAccount{State: apigen.PaymentsLinkSignedOut}
		s.mu.Unlock()
	}
	s.authMu.Unlock()
	if err != nil {
		return upstream(err)
	}
	s.Refresh()
	return nil
}
