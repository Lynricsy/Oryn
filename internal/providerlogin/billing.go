package providerlogin

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/billing"
)

const (
	planFresh = 5 * time.Minute  // 与 Core 自己的额度缓存同步
	planStale = 15 * time.Minute // 更旧的读数不再作数
)

// plan 是一个供应商的订阅额度读数；at 是读数本身的时刻（几个账号取最早的），不是取回它的时刻：上游取不到时 Core 会给旧读数。
type plan struct {
	at   time.Time
	mode billing.Mode
}

// Billing 是经这个登录发出的请求此刻的计费方式。从不等待：没有新读数时先答判断不了，同时在后台取一次。
// Stencil 的账号按它自己的余额结算，这里分不出来。
func (s *Service) Billing(key string) billing.Mode {
	if key != "anthropic" && key != "openai-codex" {
		return billing.Unknown
	}
	s.planMu.Lock()
	defer s.planMu.Unlock()
	p := s.plans[key]
	now := time.Now()
	if now.Sub(s.planTried) > planFresh {
		s.planTried = now
		go s.readPlans()
	}
	if now.Sub(p.at) > planStale {
		return billing.Unknown
	}
	return p.mode
}

func (s *Service) readPlans() {
	ctx, cancel := context.WithTimeout(s.closed, 30*time.Second)
	defer cancel()
	plans := map[string]plan{}
	key := ""
	if rt, err := s.host.get(ctx); err == nil {
		var usage struct{ Reports []usageReport }
		list, err := s.accounts(ctx, rt)
		key = accountsKey(list)
		if err == nil {
			err = coreJSON(ctx, "GET", rt.broker+"/v1/usage", rt.brokerToken, &usage)
		}
		if err == nil {
			for _, p := range list.Providers {
				ids := make([]int, 0, len(p.Accounts))
				oauth := len(p.Accounts) > 0
				for _, a := range p.Accounts {
					ids = append(ids, a.ID)
					oauth = oauth && a.Type == "oauth"
				}
				if oauth {
					plans[p.Provider] = planOf(p.Provider, ids, usage.Reports)
				} else {
					plans[p.Provider] = plan{}
				}
			}
		}
	}
	s.planMu.Lock()
	defer s.planMu.Unlock()
	if key != s.planAccounts { // 取数期间换过账号：这份读数说的不是现在的账号
		return
	}
	maps.Copy(s.plans, plans) // 读不到时沿用旧读数，到 planStale 为止
}

// plansFor 在登录的账号变了时作废已有的判断：新账号有没有套餐、用了多少都还不知道。
func (s *Service) plansFor(list apigen.ProviderLoginList) {
	key := accountsKey(list)
	s.planMu.Lock()
	defer s.planMu.Unlock()
	if key != s.planAccounts {
		s.planAccounts, s.planTried = key, time.Time{}
		clear(s.plans)
	}
}

func accountsKey(list apigen.ProviderLoginList) string {
	var b strings.Builder
	for _, p := range list.Providers {
		for _, a := range p.Accounts {
			fmt.Fprintf(&b, "%s:%d ", p.Provider, a.ID)
		}
	}
	return b.String()
}

// planOf 要求每个账号都有额度读数且都没有快用满：Core 会在账号之间轮换，不知道某次请求用的是哪一个。
// 只认有时长的窗口（5 小时、7 天）：以金额或点数计的花费上限没有时长，按点数扣费的席位只有这种上限，没有套餐额度。
func planOf(provider string, accounts []int, reports []usageReport) plan {
	var used []float64
	var at int64
	for _, id := range accounts {
		i := slices.IndexFunc(reports, func(r usageReport) bool { return r.Provider == provider && r.Metadata.CredentialID == id })
		if i < 0 {
			return plan{}
		}
		if at == 0 || reports[i].FetchedAt < at {
			at = reports[i].FetchedAt
		}
		n := len(used)
		for j, l := range reports[i].quota().Limits {
			if l.UsedFraction != nil && reports[i].Limits[j].Window.DurationMs != nil && (l.Unit == nil || (*l.Unit != "usd" && *l.Unit != "credits")) {
				used = append(used, *l.UsedFraction)
			}
		}
		if len(used) == n {
			return plan{}
		}
	}
	return plan{at: time.UnixMilli(at), mode: billing.OfPlan(used)}
}
