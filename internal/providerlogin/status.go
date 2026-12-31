package providerlogin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 本地管理面不跟随重定向，不向系统代理发送凭据。
var localClient = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 20 * time.Second}, CheckRedirect: noRedirect}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func coreJSON(ctx context.Context, method, endpoint, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := localClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("core request failed")
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

// 只解码展示字段。credential 的 access、refresh、key 以及停用原因不得进入响应。
type identity struct {
	Type                      string
	Email, AccountID, OrgName *string
	Expires                   *int64
}

type credentialRow struct {
	ID         int
	Provider   string
	Credential identity
	Blocks     []struct {
		BlockScope     string
		BlockedUntilMs int64
	}
}

func (row credentialRow) blockedUntil() *int64 {
	for _, b := range row.Blocks {
		if b.BlockScope == "" && b.BlockedUntilMs > time.Now().UnixMilli() {
			return &b.BlockedUntilMs
		}
	}
	return nil
}
func emptyList() apigen.ProviderLoginList {
	var list apigen.ProviderLoginList
	for _, key := range providers {
		list.Providers = append(list.Providers, apigen.ProviderLoginStatus{Provider: key, Accounts: []apigen.ProviderLoginAccount{}, Models: []apigen.ProviderLoginModel{}})
	}
	return list
}

// 只串行化读取快照和发布。慢速的上游配额查询不阻塞注销。
func (s *Service) accounts(ctx context.Context, rt *runtime) (apigen.ProviderLoginList, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	var snap struct{ Credentials []credentialRow }
	if err := coreJSON(ctx, "GET", rt.broker+"/v1/snapshot", rt.brokerToken, &snap); err != nil {
		return apigen.ProviderLoginList{}, err
	}
	list := emptyList()
	for _, row := range snap.Credentials {
		i := slices.Index(providers, row.Provider)
		if i < 0 {
			continue
		}
		p := &list.Providers[i]
		c := row.Credential
		p.Accounts = append(p.Accounts, apigen.ProviderLoginAccount{ID: row.ID, Type: c.Type, Email: c.Email, AccountID: c.AccountID, OrgName: c.OrgName, ExpiresAt: c.Expires, BlockedUntil: row.blockedUntil()})
	}
	var active []string
	for _, p := range list.Providers {
		if len(p.Accounts) > 0 {
			active = append(active, p.Provider)
		}
	}
	s.publish(active)
	s.plansFor(list)
	return list, nil
}

type usageReport struct {
	Provider  string
	FetchedAt int64
	Metadata  struct {
		CredentialID            int
		SubscriptionPlan, Email *string
	}
	ResetCredits struct{ AvailableCount, RedeemableCount *int }
	Limits       []struct {
		Label  string
		Status *string
		Window struct {
			Label      *string
			ResetsAt   *int64
			DurationMs *int64
		}
		Amount struct {
			Used, Remaining, Limit, UsedFraction, RemainingFraction *float64
			Unit                                                    *string
		}
	}
}

var scopeText = regexp.MustCompile(`\(([^()]+)\)\s*$`)

// scopeOf 从「Claude 7 Day (Opus)」取出「Opus」；没写就是算所有模型的。
func scopeOf(label string) *string {
	if m := scopeText.FindStringSubmatch(label); m != nil {
		return &m[1]
	}
	return nil
}

func (report *usageReport) quota() *apigen.ProviderLoginQuota {
	q := &apigen.ProviderLoginQuota{FetchedAt: report.FetchedAt, Plan: report.Metadata.SubscriptionPlan, AvailableResets: report.ResetCredits.AvailableCount, RedeemableResets: report.ResetCredits.RedeemableCount, Limits: make([]apigen.ProviderLoginLimit, 0, len(report.Limits))}
	for _, l := range report.Limits {
		a := l.Amount
		fraction := a.UsedFraction
		if fraction == nil {
			switch {
			case a.Limit != nil && *a.Limit > 0 && a.Used != nil:
				fraction = new(*a.Used / *a.Limit)
			case a.Unit != nil && *a.Unit == "percent" && a.Used != nil:
				fraction = new(*a.Used / 100)
			case a.RemainingFraction != nil:
				fraction = new(1 - *a.RemainingFraction)
			}
		}
		q.Limits = append(q.Limits, apigen.ProviderLoginLimit{Label: l.Label, Scope: scopeOf(l.Label), Status: l.Status, Window: l.Window.Label, WindowMs: l.Window.DurationMs, ResetsAt: l.Window.ResetsAt, UsedFraction: fraction, Used: a.Used, Limit: a.Limit, Remaining: a.Remaining, Unit: a.Unit})
	}
	return q
}

// Status 从 Core 取账号与额度，不读取控制面进程所属用户的个人配置。
func (s *Service) Status(ctx context.Context, refresh bool) (apigen.ProviderLoginList, error) {
	if !s.host.exists() {
		return emptyList(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rt, err := s.host.get(ctx)
	if err != nil {
		return apigen.ProviderLoginList{}, err
	}
	return s.status(ctx, rt, refresh)
}

func (s *Service) status(ctx context.Context, rt *runtime, refresh bool) (apigen.ProviderLoginList, error) {
	list, err := s.accounts(ctx, rt)
	if err != nil {
		return list, err
	}
	var disabled struct {
		Disabled []struct {
			ID       int
			Provider string
			Cause    string
			identity
		}
	}
	if err := coreJSON(ctx, "GET", rt.broker+"/v1/credentials/disabled", rt.brokerToken, &disabled); err != nil {
		return list, err
	}
	for _, row := range disabled.Disabled {
		// Core 的本地登出也是软删除。主动登出的记录不属于需要重新授权的账号。
		if row.Cause == "deleted by user" || row.Cause == "deduplicated duplicate credential" {
			continue
		}
		i := slices.Index(providers, row.Provider)
		if i < 0 {
			continue
		}
		p := &list.Providers[i]
		p.Accounts = append(p.Accounts, apigen.ProviderLoginAccount{ID: row.ID, Type: row.Type, Email: row.Email, AccountID: row.AccountID, OrgName: row.OrgName, Disabled: new(true)})
	}
	if len(s.Active()) == 0 {
		return list, nil
	}
	if refresh {
		if err := coreJSON(ctx, "POST", rt.broker+"/v1/usage/stale", rt.brokerToken, nil); err != nil {
			return list, err
		}
	}
	// 单个上游不可用时仍可管理凭据，缺少报告不代表额度为零。
	var usage struct{ Reports []usageReport }
	if err := coreJSON(ctx, "GET", rt.broker+"/v1/usage", rt.brokerToken, &usage); err != nil && refresh {
		return list, err
	}
	for i := range list.Providers {
		p := &list.Providers[i]
		if len(p.Accounts) == 0 {
			continue
		}
		for j := range p.Accounts {
			a := &p.Accounts[j]
			if a.Disabled != nil {
				continue
			}
			for _, report := range usage.Reports {
				if report.Provider == p.Provider && report.Metadata.CredentialID == a.ID {
					a.Quota = report.quota()
					if a.Email == nil {
						a.Email = report.Metadata.Email
					}
					break
				}
			}
		}
		if !slices.Contains(s.Active(), p.Provider) {
			continue
		}
		var roster struct {
			Models []struct {
				Provider string
				apigen.ProviderLoginModel
			}
		}
		if err := coreJSON(ctx, "GET", rt.gateway+"/v1/pi/models", rt.gatewayTokens[p.Provider], &roster); err == nil {
			for _, m := range roster.Models {
				if m.Provider == p.Provider {
					if m.Kind == "" {
						m.Kind = "chat"
					}
					if m.Name == "" {
						m.Name = m.ID
					}
					p.Models = append(p.Models, m.ProviderLoginModel)
				}
			}
		}
	}
	return list, nil
}
