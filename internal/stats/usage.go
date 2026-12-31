package stats

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 用量的分组维度（apigen.UsageGroupBy 中非时间粒度的取值）。
const (
	GroupTotal   = "total"
	GroupModel   = "model"
	GroupThread  = "thread"
	GroupProject = "project"
	GroupSpace   = "space"
	GroupPurpose = "purpose"
	// GroupProvider 是模型的供应商（`<provider>/<model>` 的前半）。
	GroupProvider = "provider"
	// GroupHourOfDay 把窗口里各天叠在一起，按本地钟点分 24 组（键 00–23，稠密）；不能再给 Series。
	GroupHourOfDay = "hourOfDay"
	GroupType      = "type"
	GroupOrb       = "orb"
)

// UsageQuery 是一次用量查询。GroupBy 必填；Series 为空或时间粒度（GroupBy 本身是时间粒度时不得再给）；
// Loc 为 nil 时取 UTC；Limit 为 0 时取 DefaultLimit。
type UsageQuery struct {
	GroupBy, Series string
	From, To        int64
	Loc             *time.Location
	// CompareFrom / CompareTo 同时给出时，另算这一段里相同分组的用量（UsageStats.Previous）；不能与时间分组同用。
	CompareFrom, CompareTo *int64
	Filter                 Filter
	Limit                  int
	// Models 为真且按线程分组时，各组带上花费最多的几个模型（UsageStat.Models）。
	Models bool
	// NoTools 为真时不统计工具调用与回合（都为 0，只有它们、没有请求的分组也不出现），省去两张表的扫描。
	NoTools bool
}

// uacc 是一个分组的累加量（和 + 计数，折叠精确）。
type uacc struct {
	requests, requestErrors, unknownCostErrors int64
	in, out, cacheR, cacheW                    int64
	cost, subCost                              float64
	ttftSum, ttftN, timedOut, durMs            int64
	toolCalls, toolErrors, turns               int64
}

func (a *uacc) add(b *uacc) {
	a.requests = satAdd(a.requests, b.requests)
	a.requestErrors = satAdd(a.requestErrors, b.requestErrors)
	a.unknownCostErrors = satAdd(a.unknownCostErrors, b.unknownCostErrors)
	a.in = satAdd(a.in, b.in)
	a.out = satAdd(a.out, b.out)
	a.cacheR = satAdd(a.cacheR, b.cacheR)
	a.cacheW = satAdd(a.cacheW, b.cacheW)
	a.cost += b.cost
	a.subCost += b.subCost
	a.ttftSum = satAdd(a.ttftSum, b.ttftSum)
	a.ttftN = satAdd(a.ttftN, b.ttftN)
	a.timedOut = satAdd(a.timedOut, b.timedOut)
	a.durMs = satAdd(a.durMs, b.durMs)
	a.toolCalls = satAdd(a.toolCalls, b.toolCalls)
	a.toolErrors = satAdd(a.toolErrors, b.toolErrors)
	a.turns = satAdd(a.turns, b.turns)
}

// satAdd 是饱和加法：SQL 里 CAST(TOTAL(…) AS INTEGER) 会把过大的和饱和到 MaxInt64，Go 侧再相加不能回绕成负数。
func satAdd(a, b int64) int64 {
	c := a + b
	if (c > a) != (b > 0) {
		if b > 0 {
			return math.MaxInt64
		}
		return math.MinInt64
	}
	return c
}

// finite 把 NaN / ±Inf 换成 0：encoding/json 编码不了非有限值（会让整个响应失败）。
func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func (a *uacc) addRow(r db.StatsUsageAggRow) {
	a.add(&uacc{
		requests: r.Requests, requestErrors: r.RequestErrors, unknownCostErrors: r.UnknownCostErrors,
		in: r.InputTokens, out: r.OutputTokens, cacheR: r.CacheReadTokens, cacheW: r.CacheWriteTokens,
		cost: r.CostUsd, subCost: r.SubagentCostUsd,
		ttftSum: r.TtftSumMs, ttftN: r.TtftN, timedOut: r.TimedOutputTokens, durMs: r.DurationMs,
	})
}

// tokens 是四类 token 之和。
func (a *uacc) tokens() int64 {
	return satAdd(satAdd(a.in, a.out), satAdd(a.cacheR, a.cacheW))
}

func (a *uacc) zero() bool {
	return a.requests == 0 && a.toolCalls == 0 && a.turns == 0 && a.cost == 0 &&
		a.in == 0 && a.out == 0 && a.cacheR == 0 && a.cacheW == 0
}

// stat 输出一个分组；浮点字段都经 finite，保证响应可编码。
func (a *uacc) stat(key string) apigen.UsageStat {
	s := apigen.UsageStat{
		Key: key, Requests: a.requests, RequestErrors: a.requestErrors, InputTokens: a.in, OutputTokens: a.out,
		CacheReadTokens: a.cacheR, CacheWriteTokens: a.cacheW, CostUsd: finite(a.cost),
		ToolCalls: a.toolCalls, ToolErrors: a.toolErrors, Turns: a.turns,
	}
	if a.unknownCostErrors > 0 {
		s.UnknownCostErrors = new(a.unknownCostErrors)
	}
	sub := finite(a.subCost)
	s.SubagentCostUsd = &sub
	if a.ttftN > 0 {
		v := finite(float64(a.ttftSum) / float64(a.ttftN))
		s.AvgTtftMs = &v
	}
	if a.durMs > 0 {
		v := finite(float64(a.timedOut) / (float64(a.durMs) / 1000))
		s.TokensPerSecond = &v
	}
	return s
}

// cell 是「网格下标 × 分组键」；不分时间桶时下标恒为 0。
type cell struct {
	slot int
	key  string
}

func isUsageGroup(g string) bool {
	switch g {
	case GroupTotal, GroupModel, GroupThread, GroupProject, GroupSpace, GroupPurpose, GroupProvider, GroupHourOfDay:
		return true
	}
	return IsGrain(g)
}

// usageCells 按切分 tp 聚合用量，返回「桶 × 分组键」的累加量；工具调用与回合由 addToolCells 另加。
func usageCells(ctx context.Context, q *db.Queries, tp timePlan, dim string, filter Filter) (map[cell]*uacc, error) {
	f := filter.norm()
	cells := map[cell]*uacc{}
	// 每个片段拆成头 / 中 / 尾（rollup.go）；各段的本地序号都按片段 seg 映射到同一网格
	for _, seg := range tp.segs {
		for _, pt := range tp.parts(seg) {
			err := eachUsageAgg(ctx, q, db.StatsUsageAggParams{
				ByBucket: tp.bucketed, OffsetMs: tp.sqlOffset(seg), BucketMs: tp.bucketMs, Dim: sqlDim(dim),
				Thread: f.Thread, Project: f.Project, Space: f.Space, Model: f.Model, Provider: f.Provider,
			}, pt, func(r db.StatsUsageAggRow) {
				if i := tp.slot(seg, r.Bucket); i >= 0 {
					cellOf(cells, i, usageKey(dim, r.Key)).addRow(r)
				}
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return cells, nil
}

func cellOf(cells map[cell]*uacc, slot int, key string) *uacc {
	c := cell{slot, key}
	a := cells[c]
	if a == nil {
		a = &uacc{}
		cells[c] = a
	}
	return a
}

// addToolCells 把工具调用与回合加进 cells。它们不归属到模型：按模型 / 供应商筛选或按 model / provider / purpose 分组时不加。
func addToolCells(ctx context.Context, q *db.Queries, tp timePlan, dim string, filter Filter, cells map[cell]*uacc) error {
	f := filter.norm()
	if f.Model != nil || f.Provider != nil || dim == GroupModel || dim == GroupProvider || dim == GroupPurpose {
		return nil
	}
	sd := sqlDim(dim)
	for _, seg := range tp.segs {
		for _, pt := range tp.parts(seg) {
			tools, err := toolAgg(ctx, q, db.StatsToolAggParams{
				ByBucket: tp.bucketed, OffsetMs: tp.sqlOffset(seg), BucketMs: tp.bucketMs, Dim: sd,
				Thread: f.Thread, Project: f.Project, Space: f.Space,
			}, pt)
			if err != nil {
				return err
			}
			for _, r := range tools {
				if i := tp.slot(seg, r.Bucket); i >= 0 {
					a := cellOf(cells, i, usageKey(dim, r.Key))
					a.toolCalls = satAdd(a.toolCalls, r.Calls)
					a.toolErrors = satAdd(a.toolErrors, r.Errors)
				}
			}
			turns, err := turnAgg(ctx, q, db.StatsTurnAggParams{
				ByBucket: tp.bucketed, OffsetMs: tp.sqlOffset(seg), BucketMs: tp.bucketMs, Dim: sd,
				Thread: f.Thread, Project: f.Project, Space: f.Space,
			}, pt)
			if err != nil {
				return err
			}
			for _, r := range turns {
				if i := tp.slot(seg, r.Bucket); i >= 0 {
					a := cellOf(cells, i, usageKey(dim, r.Key))
					a.turns = satAdd(a.turns, r.Turns)
				}
			}
		}
	}
	return nil
}

// Usage 聚合 [From, To) 的用量、工具调用与回合。时间粒度的 groups / series 稠密；非时间分组按成本降序
// （并列按键）取前 Limit 个，其余折叠成 OtherKey；total 在折叠前求和。按模型 / 供应商筛选或按 model / provider / purpose 分组时
// 工具与回合为 0（它们不归属到模型）。
func Usage(ctx context.Context, q *db.Queries, uq UsageQuery) (apigen.UsageStats, error) {
	if !isUsageGroup(uq.GroupBy) {
		return apigen.UsageStats{}, errorf(CodeInvalidRequest, "groupBy %q 无效", uq.GroupBy)
	}
	timed := IsGrain(uq.GroupBy) || uq.GroupBy == GroupHourOfDay
	if uq.Series != "" && (!IsGrain(uq.Series) || timed) {
		return apigen.UsageStats{}, errorf(CodeInvalidRequest, "series 须是时间粒度，且 groupBy 为时间粒度时不得再给")
	}
	if uq.From >= uq.To {
		return apigen.UsageStats{}, errorf(CodeInvalidRequest, "from 必须早于 to")
	}
	compare := uq.CompareFrom != nil || uq.CompareTo != nil
	if compare && (uq.CompareFrom == nil || uq.CompareTo == nil || *uq.CompareFrom >= *uq.CompareTo || timed) {
		return apigen.UsageStats{}, errorf(CodeInvalidRequest, "compareFrom 与 compareTo 须同时给出、前者较早，且 groupBy 不是时间分组")
	}
	limit, err := checkLimit(uq.Limit)
	if err != nil {
		return apigen.UsageStats{}, err
	}
	loc := uq.Loc
	if loc == nil {
		loc = time.UTC
	}
	grain, dim := uq.Series, uq.GroupBy
	if timed {
		grain, dim = uq.GroupBy, ""
	}
	var tp timePlan
	if grain == GroupHourOfDay {
		tp = hourOfDayPlan(loc, uq.From, uq.To)
	} else if tp, err = newTimePlan(loc, uq.From, uq.To, grain); err != nil {
		return apigen.UsageStats{}, err
	}
	withModels := uq.Models && dim == GroupThread
	scan := dim
	if withModels {
		scan = groupThreadModel
	}
	cells, err := usageCells(ctx, q, tp, scan, uq.Filter)
	if err != nil {
		return apigen.UsageStats{}, err
	}
	var models map[string][]string
	if withModels {
		cells, models = foldThreadModels(cells)
	}
	if !uq.NoTools {
		if err := addToolCells(ctx, q, tp, dim, uq.Filter, cells); err != nil {
			return apigen.UsageStats{}, err
		}
	}

	out := apigen.UsageStats{
		GroupBy: apigen.UsageGroupBy(uq.GroupBy), From: uq.From, To: uq.To, Tz: loc.String(),
	}
	var total uacc
	for _, a := range cells {
		total.add(a)
	}
	out.Total = total.stat(GroupTotal)

	if dim == "" {
		// 时间粒度：groups 即稠密的桶
		out.Groups = make([]apigen.UsageStat, 0, len(tp.grid))
		for i, b := range tp.grid {
			a := cells[cell{i, ""}]
			if a == nil {
				a = &uacc{}
			}
			s := a.stat(b.Key)
			if grain != GroupHourOfDay {
				s.Start = new(b.Start)
			}
			out.Groups = append(out.Groups, s)
		}
		return out, nil
	}

	// 同一键的非空桶串在一起。按排名遍历这些桶，避免为稀疏序列探测「全部键 × 全部桶」。
	type group struct {
		key   string
		total uacc
		first int
	}
	type point struct {
		slot, next int
		value      *uacc
	}
	var points []point
	if tp.bucketed {
		points = make([]point, 0, len(cells))
	}
	byKey := make(map[string]*group)
	var ranked []*group
	for c, a := range cells {
		g := byKey[c.key]
		if g == nil {
			g = &group{key: c.key, first: -1}
			byKey[c.key] = g
			ranked = append(ranked, g)
		}
		g.total.add(a)
		if tp.bucketed {
			points = append(points, point{slot: c.slot, next: g.first, value: a})
			g.first = len(points) - 1
		}
	}
	slices.SortFunc(ranked, func(a, b *group) int {
		if c := cmp.Compare(b.total.cost, a.total.cost); c != 0 {
			return c
		}
		return cmp.Compare(a.key, b.key)
	})
	if dim == GroupTotal {
		limit = len(ranked)
	}
	kept := make([]string, min(limit, len(ranked)))
	for i := range kept {
		kept[i] = ranked[i].key
	}
	labels, err := usageLabels(ctx, q, dim, kept)
	if err != nil {
		return apigen.UsageStats{}, err
	}
	stat := func(a *uacc, key string) apigen.UsageStat {
		s := a.stat(key)
		if l := labels[key]; l != "" && key != OtherKey {
			s.Label = new(l)
		}
		return s
	}
	out.Groups = make([]apigen.UsageStat, 0, len(kept)+1)
	for _, g := range ranked[:len(kept)] {
		out.Groups = append(out.Groups, stat(&g.total, g.key))
	}
	if withModels {
		for i := range out.Groups {
			out.Groups[i].Models = models[out.Groups[i].Key]
		}
	}
	if len(ranked) > len(kept) {
		var other uacc
		for _, g := range ranked[len(kept):] {
			other.add(&g.total)
		}
		out.Groups = append(out.Groups, stat(&other, OtherKey))
	}
	if dim == GroupTotal && len(out.Groups) == 0 {
		out.Groups = append(out.Groups, out.Total)
	}
	if dim == GroupModel {
		var tokens int64
		requests := total.unknownCostErrors
		for _, g := range ranked {
			if g.total.cost != 0 {
				continue
			}
			if n := g.total.tokens(); n > 0 {
				tokens = satAdd(tokens, n)
			} else {
				requests = satAdd(requests, g.total.requests-g.total.requestErrors)
			}
		}
		out.UnpricedTokens, out.UnpricedRequests = &tokens, &requests
	}
	if compare {
		if dim == GroupTotal { // 本段没有用量时也有合计这一组，比较段要与它对得上
			kept = []string{GroupTotal}
		}
		if out.Previous, err = previousUsage(ctx, q, uq, dim, kept, len(ranked) > len(kept), stat); err != nil {
			return apigen.UsageStats{}, err
		}
	}
	if !tp.bucketed {
		return out, nil
	}
	// 仍以全局排名顺序累加各桶，保持浮点加法顺序、折叠和空桶的线路形态。
	out.Series = make([]apigen.UsageSeriesPoint, len(tp.grid))
	for i, b := range tp.grid {
		out.Series[i] = apigen.UsageSeriesPoint{Key: b.Key, Start: b.Start, Groups: []apigen.UsageStat{}}
	}
	// 各单元格的全局合计已完成。拿首个分组的累加器保存桶合计，不给空桶分配累加器。
	totals := make([]*uacc, len(tp.grid))
	var others []uacc
	if len(ranked) > len(kept) {
		others = make([]uacc, len(tp.grid))
	}
	for rank, g := range ranked {
		for j := g.first; j >= 0; j = points[j].next {
			i, a := points[j].slot, points[j].value
			if rank >= len(kept) {
				others[i].add(a)
			} else if !a.zero() {
				out.Series[i].Groups = append(out.Series[i].Groups, stat(a, g.key))
			}
			if totals[i] == nil {
				totals[i] = a
			} else {
				totals[i].add(a)
			}
		}
	}
	for i := range out.Series {
		if others != nil && !others[i].zero() {
			out.Series[i].Groups = append(out.Series[i].Groups, stat(&others[i], OtherKey))
		}
		a := totals[i]
		if a == nil {
			a = &uacc{}
		}
		out.Series[i].Total = a.stat(GroupTotal)
	}
	return out, nil
}

// previousUsage 算比较段里与 kept 相同的分组（次序也相同，没有用量的为全零）。folded 或有不在 kept 里的分组时末尾补一项
// OtherKey，所以各组之和总等于合计。
func previousUsage(ctx context.Context, q *db.Queries, uq UsageQuery, dim string, kept []string, folded bool, stat func(*uacc, string) apigen.UsageStat) (*apigen.UsagePrevious, error) {
	sums, err := usageSums(ctx, q, *uq.CompareFrom, *uq.CompareTo, dim, uq.Filter, !uq.NoTools)
	if err != nil {
		return nil, err
	}
	out := &apigen.UsagePrevious{From: *uq.CompareFrom, To: *uq.CompareTo, Groups: make([]apigen.UsageStat, 0, len(kept)+1)}
	var total, other uacc
	for _, a := range sums {
		total.add(a)
	}
	for _, key := range kept {
		a := sums[key]
		if a == nil {
			a = &uacc{}
		}
		out.Groups = append(out.Groups, stat(a, key))
		delete(sums, key)
	}
	for _, a := range sums {
		other.add(a)
	}
	if folded || len(sums) > 0 {
		out.Groups = append(out.Groups, stat(&other, OtherKey))
	}
	out.Total = total.stat(GroupTotal)
	return out, nil
}

// usageSums 按 dim 聚合 [from, to)，不分时间桶；tools 为假时不含工具调用与回合。
func usageSums(ctx context.Context, q *db.Queries, from, to int64, dim string, f Filter, tools bool) (map[string]*uacc, error) {
	tp, err := newTimePlan(time.UTC, from, to, "")
	if err != nil {
		return nil, err
	}
	cells, err := usageCells(ctx, q, tp, dim, f)
	if err != nil {
		return nil, err
	}
	if tools {
		if err := addToolCells(ctx, q, tp, dim, f, cells); err != nil {
			return nil, err
		}
	}
	out := make(map[string]*uacc, len(cells))
	for c, a := range cells {
		out[c.key] = a
	}
	return out, nil
}

// groupThreadModel 只在包内用：一条线程与一个模型的组合，键为 `<线程 id>\x1f<provider>/<model>`。
const groupThreadModel = "threadModel"

const maxThreadModels = 3

// foldThreadModels 把按 groupThreadModel 扫出来的单元格合成按线程的单元格，并给出每条线程花费最多的几个模型
// （花费相同按 token 数）；线程 id 为键，已删的线程合在空键下。
func foldThreadModels(cells map[cell]*uacc) (map[cell]*uacc, map[string][]string) {
	threads := make(map[cell]*uacc, len(cells))
	sums := map[string]*uacc{}
	// 浮点加法的次序固定，同样的查询才逐位相同
	order := slices.SortedFunc(maps.Keys(cells), func(a, b cell) int {
		return cmp.Or(cmp.Compare(a.slot, b.slot), cmp.Compare(a.key, b.key))
	})
	for _, c := range order {
		a := cells[c]
		thread, _, _ := strings.Cut(c.key, "\x1f")
		cellOf(threads, c.slot, thread).add(a)
		sum := sums[c.key]
		if sum == nil {
			sum = &uacc{}
			sums[c.key] = sum
		}
		sum.add(a)
	}
	keys := slices.SortedFunc(maps.Keys(sums), func(a, b string) int {
		x, y := sums[a], sums[b]
		return cmp.Or(cmp.Compare(y.cost, x.cost), cmp.Compare(y.tokens(), x.tokens()), cmp.Compare(a, b))
	})
	models := map[string][]string{}
	for _, k := range keys {
		thread, model, _ := strings.Cut(k, "\x1f")
		if len(models[thread]) < maxThreadModels {
			models[thread] = append(models[thread], model)
		}
	}
	return threads, models
}

// usageKey 把 SQL 按 sqlDim(dim) 返回的键还原成维度 dim 下的分组键：total 的唯一分组键是 "total"，其余原样
// （线程 / 项目 / Space / 模型 / 用途，时间粒度为空串）。
func usageKey(dim, key string) string {
	if dim == GroupTotal {
		return GroupTotal
	}
	return key
}

// usageLabels 返回维度 dim 的 键 → 显示名（线程标题仅按 kept 批量查，避免全表扫 threads；项目名/Space 名量极小）。
func usageLabels(ctx context.Context, q *db.Queries, dim string, keys []string) (map[string]string, error) {
	switch dim {
	case GroupThread:
		return threadTitles(ctx, q, keys)
	case GroupProject:
		return projectNames(ctx, q)
	case GroupSpace:
		return spaceNames(ctx, q)
	}
	return nil, nil
}

func threadTitles(ctx context.Context, q *db.Queries, ids []string) (map[string]string, error) {
	filtered := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && id != OtherKey {
			filtered = append(filtered, id)
		}
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	rows, err := q.ListThreadTitlesByIDs(ctx, filtered)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, t := range rows {
		out[t.ID] = store.DisplayTitle(t.Title)
	}
	return out, nil
}

func projectNames(ctx context.Context, q *db.Queries) (map[string]string, error) {
	rows, err := q.ListProjects(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, p := range rows {
		out[p.ID] = p.Name
	}
	return out, nil
}

func spaceNames(ctx context.Context, q *db.Queries) (map[string]string, error) {
	rows, err := q.ListSpaces(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, s := range rows {
		out[s.ID] = s.Name
	}
	return out, nil
}
