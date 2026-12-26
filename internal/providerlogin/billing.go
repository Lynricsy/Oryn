package providerlogin

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/billing"
)

const (
	planFresh = 5 * time.Minute  // 与 Core 自己的额度缓存同步
	planStale = 15 * time.Minute // 更旧的读数不再作数
)

// plan 是一个供应商的订阅额度读数。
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
	if rt, err := s.host.get(ctx); err == nil {
		var usage struct{ Reports []usageReport }
		list, err := s.accounts(ctx, rt)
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
				mode := billing.Unknown
				if oauth {
					mode = planBilling(p.Provider, ids, usage.Reports)
				}
				plans[p.Provider] = plan{at: time.Now(), mode: mode}
			}
		}
	}
	s.planMu.Lock()
	defer s.planMu.Unlock()
	maps.Copy(s.plans, plans) // 读不到时沿用旧读数，到 planStale 为止
}

// planBilling 要求每个账号都有额度读数且都没有快用满：Core 会在账号之间轮换，不知道某次请求用的是哪一个。
// 以金额计的一行是套餐之外的花费上限，不是套餐额度。
func planBilling(provider string, accounts []int, reports []usageReport) billing.Mode {
	var used []float64
	for _, id := range accounts {
		i := slices.IndexFunc(reports, func(r usageReport) bool { return r.Provider == provider && r.Metadata.CredentialID == id })
		if i < 0 {
			return billing.Unknown
		}
		n := len(used)
		for _, l := range reports[i].quota().Limits {
			if l.UsedFraction != nil && (l.Unit == nil || *l.Unit != "usd") {
				used = append(used, *l.UsedFraction)
			}
		}
		if len(used) == n {
			return billing.Unknown
		}
	}
	return billing.OfPlan(used)
}
