package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/billing"
)

func TestUsageBilling(t *testing.T) {
	e := newFactsEnv(t)
	e.s.cfg.Billing = func(orbID, provider, model string, at int64) billing.Mode {
		if orbID != factsOrb || at != factsT0+1 {
			return billing.Unknown
		}
		return billing.Subscription
	}
	e.thread("T-1", threadOpt{})
	known := usageLine("k", "", "", factsT0+1, "title", 0.5)
	unknown := usageLine("u", "", "", factsT0+2, "title", 0.5)
	e.appendLines("T-1", "main.jsonl", known, unknown)
	rows := func() []string {
		return e.rows(`SELECT substr(ukey, 1, 1) || '|' || billing FROM usage_billing ORDER BY 1`)
	}
	require.Equal(t, []string{"k|subscription"}, rows(), "判断不了的不写")

	// 条目变了、事实行重建：请求早已结束，计费方式取不回来了，但已记下的不能丢
	e.s.cfg.Billing = func(string, string, string, int64) billing.Mode { return billing.Metered }
	e.rewrite("T-1", "main.jsonl", usageLine("k", "", "", factsT0+1, "title", 0.7), unknown)
	require.NoError(t, RebuildThreadFacts(e.ctx, e.st, "T-1", nil))
	assert.Equal(t, []string{"k|subscription"}, rows())
	assert.Equal(t, []string{"2"}, e.rows(`SELECT COUNT(*) FROM usage_records`))
}

// 计费方式记不下来时，条目与用量照常入库。
func TestUsageBillingFailureKeepsUsage(t *testing.T) {
	e := newFactsEnv(t)
	e.s.cfg.Billing = func(string, string, string, int64) billing.Mode { return billing.Metered }
	e.thread("T-1", threadOpt{})
	e.rows(`DROP TABLE usage_billing`)
	e.appendLines("T-1", "main.jsonl", usageLine("k", "", "", factsT0+1, "title", 0.5), usageLine("l", "", "", factsT0+2, "title", 0.5))
	assert.Equal(t, []string{"2"}, e.rows(`SELECT COUNT(*) FROM usage_records`))
	assert.Equal(t, []string{"2"}, e.rows(`SELECT COUNT(*) FROM entries`))
}
