package providerlogin

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/billing"
)

func TestPlanOf(t *testing.T) {
	var reports []usageReport
	require.NoError(t, json.Unmarshal([]byte(`[
		{"provider":"anthropic","fetchedAt":9000,"metadata":{"credentialId":1},"limits":[
			{"label":"5h","window":{"durationMs":18000000},"amount":{"usedFraction":0.4,"unit":"percent"}},
			{"label":"extra","amount":{"used":10,"limit":10,"unit":"usd"}}]},
		{"provider":"anthropic","fetchedAt":9000,"metadata":{"credentialId":2},"limits":[{"label":"5h","window":{"durationMs":18000000},"amount":{"usedFraction":1,"unit":"percent"}}]},
		{"provider":"anthropic","fetchedAt":9000,"metadata":{"credentialId":3},"limits":[]},
		{"provider":"anthropic","fetchedAt":9000,"metadata":{"credentialId":4},"limits":[{"label":"Spend cap","window":{"label":"Spend cap"},"amount":{"used":1,"limit":100,"unit":"credits"}}]},
		{"provider":"anthropic","fetchedAt":3000,"metadata":{"credentialId":5},"limits":[{"label":"7d","window":{"durationMs":604800000},"amount":{"usedFraction":0.1,"unit":"percent"}}]}]`), &reports))
	for _, c := range []struct {
		name     string
		accounts []int
		want     billing.Mode
	}{
		{"有余量；按金额计的额外花费上限不算套餐额度", []int{1}, billing.Subscription},
		{"轮换的账号里有一个用满", []int{1, 2}, billing.Unknown},
		{"有账号没有额度读数", []int{1, 3}, billing.Unknown},
		{"有账号没有报告", []int{1, 9}, billing.Unknown},
		{"只有点数上限的席位按点数扣费，没有套餐额度", []int{4}, billing.Unknown},
	} {
		require.Equal(t, c.want, planOf("anthropic", c.accounts, reports).mode, c.name)
	}
	require.EqualValues(t, 3000, planOf("anthropic", []int{1, 5}, reports).at.UnixMilli(), "以最早的读数为准，不是取回的时刻")
}

// 换了账号，旧账号的判断不能沿用；没换时照旧。
func TestPlansForAccounts(t *testing.T) {
	list := func(ids ...int) apigen.ProviderLoginList {
		p := apigen.ProviderLoginStatus{Provider: "anthropic"}
		for _, id := range ids {
			p.Accounts = append(p.Accounts, apigen.ProviderLoginAccount{ID: id})
		}
		return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{p}}
	}
	s := &Service{plans: map[string]plan{}}
	s.plansFor(list(1))
	s.planTried = time.Now() // 不触发后台读取
	s.plans["anthropic"] = plan{at: time.Now(), mode: billing.Subscription}
	s.plansFor(list(1))
	require.Equal(t, billing.Subscription, s.Billing("anthropic"))
	s.plansFor(list(1, 2))
	require.Empty(t, s.plans)
}
