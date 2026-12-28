package stats

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 比较段与变化的各部分必须加得回合计，花费排名之外的分组也不能丢。
func TestUsageCompareAndChanges(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"T-1", "T-2", "T-3", "T-4"} {
		f.thread(id, "", "", "work")
	}
	d := dayMs
	// 前一段：T-1 5、T-2 9、T-4 1；本段：T-1 8、T-3 2、T-4 1、无标价模型一次
	f.usage("T-1", dayD+1, "m1", 5)
	f.usage("T-2", dayD+2, "m1", 9)
	f.usage("T-4", dayD+3, "m2", 1)
	f.usage("T-1", dayD+d+1, "m1", 8)
	f.usage("T-3", dayD+d+2, "m2", 2)
	f.usage("T-4", dayD+d+3, "m2", 1)
	f.usage("T-4", dayD+d+4, "gift", 0)

	u, err := Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupThread, From: dayD + d, To: dayD + 2*d, CompareFrom: new(dayD), CompareTo: new(dayD + d), Limit: 1})
	require.NoError(t, err)
	costs := func(gs []apigen.UsageStat) map[string]float64 {
		m := map[string]float64{}
		for _, g := range gs {
			m[g.Key] = g.CostUsd
		}
		return m
	}
	assert.Equal(t, map[string]float64{"T-1": 8, OtherKey: 3}, costs(u.Groups))
	assert.Equal(t, map[string]float64{"T-1": 5, OtherKey: 10}, costs(u.Previous.Groups))
	assert.InDelta(t, 15, u.Previous.Total.CostUsd, 1e-9)

	// 本段没有折叠，但前一段有不在其中的分组（T-2）：同样要有「其他」
	u, err = Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupThread, From: dayD + d, To: dayD + 2*d, CompareFrom: new(dayD), CompareTo: new(dayD + d)})
	require.NoError(t, err)
	assert.Equal(t, map[string]float64{"T-1": 5, "T-3": 0, "T-4": 1, OtherKey: 9}, costs(u.Previous.Groups))

	u, err = Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupThread, From: dayD, To: dayD + 2*d, Models: true})
	require.NoError(t, err)
	models := map[string][]string{}
	for _, g := range u.Groups {
		models[g.Key] = g.Models
	}
	assert.Equal(t, map[string][]string{"T-1": {"p/m1"}, "T-2": {"p/m1"}, "T-3": {"p/m2"}, "T-4": {"p/m2", "p/gift"}}, models, "按花费从多到少")

	m, err := Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupModel, From: dayD + d, To: dayD + 2*d, Limit: 1})
	require.NoError(t, err)
	gift, err := Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupTotal, From: dayD + d + 4, To: dayD + d + 5})
	require.NoError(t, err)
	assert.Equal(t, gift.Total.InputTokens+gift.Total.OutputTokens+gift.Total.CacheReadTokens+gift.Total.CacheWriteTokens, *m.UnpricedTokens)
	assert.Positive(t, *m.UnpricedTokens)
	assert.Zero(t, *m.UnpricedRequests)

	// 按张收费又没返回价格的出图没有 token，按次数报；报错的不算
	none := func(p *db.InsertUsageRecordParams) {
		p.InputTokens, p.OutputTokens, p.CacheReadTokens, p.CacheWriteTokens = 0, 0, 0, 0
	}
	f.usage("T-1", dayD+2*d+1, "image", 0, none)
	f.usage("T-1", dayD+2*d+2, "image", 0, none, func(p *db.InsertUsageRecordParams) { p.StopReason = "error" })
	m, err = Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupModel, From: dayD + 2*d, To: dayD + 3*d})
	require.NoError(t, err)
	assert.Equal(t, []int64{0, 1}, []int64{*m.UnpricedTokens, *m.UnpricedRequests})

	c, err := Changes(f.ctx, f.st.Q, ChangesQuery{By: GroupThread, From: dayD + d, To: dayD + 2*d, CompareFrom: dayD, CompareTo: dayD + d, Limit: 1})
	require.NoError(t, err)
	require.Len(t, c.Up, 1)
	require.Len(t, c.Down, 1)
	assert.Equal(t, []any{"T-1", 8.0, 5.0}, []any{c.Up[0].Key, c.Up[0].Current, c.Up[0].Previous})
	assert.Equal(t, []any{"T-2", 0.0, 9.0}, []any{c.Down[0].Key, c.Down[0].Current, c.Down[0].Previous}, "本段已经没有的线程也算")
	assert.Equal(t, apigen.UsageChangeRest{Count: 1, Delta: 2}, c.OtherUp, "没有变化的 T-4 不算")
	assert.Zero(t, c.OtherDown.Count)
	assert.InDelta(t, c.Current-c.Previous, 3-9+c.OtherUp.Delta, 1e-9)

	c, err = Changes(f.ctx, f.st.Q, ChangesQuery{By: GroupThread, Metric: metricRequests, From: dayD + d, To: dayD + 2*d, CompareFrom: dayD, CompareTo: dayD + d})
	require.NoError(t, err)
	assert.Equal(t, []any{4.0, 3.0}, []any{c.Current, c.Previous})
}

func TestUsageHourOfDay(t *testing.T) {
	f := newFixture(t)
	f.thread("T-1", "", "", "work")
	loc, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	at := func(m time.Month, d, h, min int) int64 { return time.Date(2026, m, d, h, min, 0, 0, loc).UnixMilli() }
	f.usage("T-1", at(1, 5, 9, 10), "m1", 1) // 冬令时
	f.usage("T-1", at(7, 5, 9, 50), "m1", 2) // 夏令时，同一个钟点
	// 10 月 25 日 02:30 出现两次，都归 02
	first := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC).UnixMilli()
	f.usage("T-1", first, "m1", 4)
	f.usage("T-1", first+hourMs, "m1", 8)
	u, err := Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupHourOfDay, From: at(1, 1, 0, 0), To: at(12, 31, 0, 0), Loc: loc})
	require.NoError(t, err)
	require.Len(t, u.Groups, 24)
	got := map[string]float64{}
	for _, g := range u.Groups {
		assert.Nil(t, g.Start)
		if g.CostUsd > 0 {
			got[g.Key] = g.CostUsd
		}
	}
	assert.Equal(t, map[string]float64{"09": 3, "02": 12}, got)
	assert.InDelta(t, 15, u.Total.CostUsd, 1e-9)
}

func TestUsageProvider(t *testing.T) {
	f := newFixture(t)
	f.thread("T-1", "", "", "work")
	f.usage("T-1", dayD+1, "m1", 1)
	f.usage("T-1", dayD+2, "m2", 2)
	u, err := Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupProvider, From: dayD, To: dayD + dayMs})
	require.NoError(t, err)
	require.Len(t, u.Groups, 1)
	assert.InDelta(t, 3, u.Groups[0].CostUsd, 1e-9)
	p := u.Groups[0].Key
	for provider, want := range map[string]float64{p: 3, "nobody": 0} {
		u, err = Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupModel, From: dayD, To: dayD + dayMs, Filter: Filter{Provider: &provider}})
		require.NoError(t, err)
		assert.InDelta(t, want, u.Total.CostUsd, 1e-9)
		n, err := CountUsageRecords(f.ctx, f.st.Q, dayD, dayD+dayMs, Filter{Provider: &provider})
		require.NoError(t, err)
		assert.EqualValues(t, map[bool]int{true: 2, false: 0}[want > 0], n)
	}
}

func TestCompareErrors(t *testing.T) {
	f := newFixture(t)
	for _, uq := range []UsageQuery{
		{GroupBy: GroupModel, To: 2, CompareFrom: new(int64(0))},
		{GroupBy: GroupModel, To: 2, CompareFrom: new(int64(1)), CompareTo: new(int64(1))},
		{GroupBy: GrainDay, To: 2, CompareFrom: new(int64(0)), CompareTo: new(int64(1))},
		{GroupBy: GroupHourOfDay, Series: GrainDay, To: 2},
	} {
		_, err := Usage(f.ctx, f.st.Q, uq)
		var se *Error
		require.ErrorAs(t, err, &se)
	}
	for _, cq := range []ChangesQuery{{By: GrainDay, To: 2, CompareTo: 1}, {By: GroupModel, Metric: "x", To: 2, CompareTo: 1}, {By: GroupModel, To: 2}} {
		_, err := Changes(f.ctx, f.st.Q, cq)
		var se *Error
		require.ErrorAs(t, err, &se)
	}
}

// 带模型的线程查询与不带时是同一笔账；NoTools 只去掉工具与回合。
func TestUsageThreadModelsAndNoTools(t *testing.T) {
	f := usageFixture(t)
	q := UsageQuery{GroupBy: GroupThread, Series: "day", From: dayD, To: dayD + 3*dayMs}
	plain, err := Usage(f.ctx, f.st.Q, q)
	require.NoError(t, err)
	require.Positive(t, plain.Total.ToolCalls)
	require.Positive(t, plain.Total.Turns)

	q.Models = true
	with, err := Usage(f.ctx, f.st.Q, q)
	require.NoError(t, err)
	for i := range with.Groups {
		with.Groups[i].Models = nil
	}
	assert.Equal(t, plain, with)

	q.NoTools = true
	bare, err := Usage(f.ctx, f.st.Q, q)
	require.NoError(t, err)
	assert.Zero(t, bare.Total.ToolCalls+bare.Total.ToolErrors+bare.Total.Turns)
	assert.InDelta(t, plain.Total.CostUsd, bare.Total.CostUsd, 1e-9)
	assert.Equal(t, plain.Total.Requests, bare.Total.Requests)
}

// 本段没有用量时，合计这一组两段都在，键也对得上。
func TestUsageComparePreviousTotalOnly(t *testing.T) {
	f := newFixture(t)
	f.thread("T-1", "", "", "work")
	f.usage("T-1", dayD+1, "m1", 5)
	u, err := Usage(f.ctx, f.st.Q, UsageQuery{GroupBy: GroupTotal, Series: "day", From: dayD + dayMs, To: dayD + 2*dayMs, CompareFrom: new(dayD), CompareTo: new(dayD + dayMs)})
	require.NoError(t, err)
	assert.Equal(t, []string{GroupTotal}, groupKeys(u.Groups))
	assert.Equal(t, []string{GroupTotal}, groupKeys(u.Previous.Groups))
	assert.InDelta(t, 5, u.Previous.Groups[0].CostUsd, 1e-9)
}
