package coord

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 通知里的时间按主人的时区写；没设过时区时退回每日回顾的，再没有才是写明的 UTC。
func TestOwnerTime(t *testing.T) {
	ce := newConfirmEnv(t)
	now := ce.clk.Now().UTC()
	at := time.Date(now.Year(), 6, 30, 18, 5, 0, 0, time.UTC).UnixMilli()
	assert.Equal(t, "6月30日 18:05 UTC", ce.c.ownerTime(ce.ctx, at, false))

	_, err := ce.st.Q.SetBotRecap(ce.ctx, db.SetBotRecapParams{RecapEnabled: 1, RecapMinute: 540, RecapDays: 31, RecapTz: "Asia/Shanghai", ID: bots.PrimaryID})
	require.NoError(t, err)
	assert.Equal(t, "7月1日 02:05", ce.c.ownerTime(ce.ctx, at, false))

	require.NoError(t, ce.st.Q.UpsertBudget(ce.ctx, db.UpsertBudgetParams{WarnPct: 80, Timezone: "UTC", DailyUsd: new(5.0)}))
	assert.Equal(t, "6月30日 18:05 UTC", ce.c.ownerTime(ce.ctx, at, false), "明确选了 UTC")

	require.NoError(t, ce.st.Q.UpsertBudget(ce.ctx, db.UpsertBudgetParams{WarnPct: 80, Timezone: "Asia/Tokyo"}))
	assert.Equal(t, "Jul 1, 03:05", ce.c.ownerTime(ce.ctx, at, true))
	assert.Equal(t, "2001年1月1日 09:00", ce.c.ownerTime(ce.ctx, time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), false))

	_, body := lateNotice([]db.CountLateAssistantInboxRow{{Kind: "schedule", N: 2, Oldest: at}}, false,
		func(ms int64) string { return ce.c.ownerTime(ce.ctx, ms, false) })
	assert.Contains(t, body, "最早的是 7月1日 03:05。")
}
