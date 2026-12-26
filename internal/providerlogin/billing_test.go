package providerlogin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/billing"
)

func TestPlanBilling(t *testing.T) {
	var reports []usageReport
	require.NoError(t, json.Unmarshal([]byte(`[
		{"provider":"anthropic","metadata":{"credentialId":1},"limits":[
			{"label":"5h","amount":{"usedFraction":0.4,"unit":"percent"}},
			{"label":"extra","amount":{"used":10,"limit":10,"unit":"usd"}}]},
		{"provider":"anthropic","metadata":{"credentialId":2},"limits":[{"label":"5h","amount":{"usedFraction":1,"unit":"percent"}}]},
		{"provider":"anthropic","metadata":{"credentialId":3},"limits":[]}]`), &reports))
	for _, c := range []struct {
		name     string
		accounts []int
		want     billing.Mode
	}{
		{"有余量；按金额计的额外花费上限不算套餐额度", []int{1}, billing.Subscription},
		{"轮换的账号里有一个用满", []int{1, 2}, billing.Unknown},
		{"有账号没有额度读数", []int{1, 3}, billing.Unknown},
		{"有账号没有报告", []int{1, 9}, billing.Unknown},
	} {
		require.Equal(t, c.want, planBilling("anthropic", c.accounts, reports), c.name)
	}
}
