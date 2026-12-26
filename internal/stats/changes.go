package stats

import (
	"cmp"
	"context"
	"math"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 变化可以按哪个量算。
const (
	metricCost     = "cost"
	metricTokens   = "tokens"
	metricRequests = "requests"
)

// ChangesQuery 比较两段时间里每个分组的用量。Metric 为空时按花费；Limit 是增、减两侧各自列出的组数，为 0 时取 6。
type ChangesQuery struct {
	By, Metric             string
	From, To               int64
	CompareFrom, CompareTo int64
	Filter                 Filter
	Limit                  int
}

const defaultChanges = 6

// Changes 找出从比较段到本段变化最大的分组：两段的分组取并集，所以本段才出现的、本段已经没有的都算在内。
// Current − Previous = Up、Down 与两项其余之和。
func Changes(ctx context.Context, q *db.Queries, cq ChangesQuery) (apigen.UsageChanges, error) {
	metric := cmp.Or(cq.Metric, metricCost)
	of := map[string]func(*uacc) float64{
		metricCost:     func(a *uacc) float64 { return finite(a.cost) },
		metricTokens:   func(a *uacc) float64 { return float64(a.tokens()) },
		metricRequests: func(a *uacc) float64 { return float64(a.requests) },
	}[metric]
	switch {
	case !slices.Contains([]string{GroupModel, GroupProvider, GroupThread, GroupProject, GroupSpace, GroupPurpose}, cq.By):
		return apigen.UsageChanges{}, errorf(CodeInvalidRequest, "by %q 无效", cq.By)
	case of == nil:
		return apigen.UsageChanges{}, errorf(CodeInvalidRequest, "metric %q 无效", cq.Metric)
	case cq.From >= cq.To || cq.CompareFrom >= cq.CompareTo:
		return apigen.UsageChanges{}, errorf(CodeInvalidRequest, "from 必须早于 to，compareFrom 必须早于 compareTo")
	}
	limit, err := checkLimit(cmp.Or(cq.Limit, defaultChanges))
	if err != nil {
		return apigen.UsageChanges{}, err
	}
	cur, err := usageSums(ctx, q, cq.From, cq.To, cq.By, cq.Filter, false)
	if err != nil {
		return apigen.UsageChanges{}, err
	}
	prev, err := usageSums(ctx, q, cq.CompareFrom, cq.CompareTo, cq.By, cq.Filter, false)
	if err != nil {
		return apigen.UsageChanges{}, err
	}
	all := make([]apigen.UsageChange, 0, len(cur)+len(prev))
	out := apigen.UsageChanges{By: apigen.UsageChangesBy(cq.By), Metric: apigen.UsageChangesMetric(metric)}
	for key, a := range cur {
		c := apigen.UsageChange{Key: key, Current: of(a)}
		if p := prev[key]; p != nil {
			c.Previous = of(p)
			delete(prev, key)
		}
		all = append(all, c)
	}
	for key, p := range prev {
		all = append(all, apigen.UsageChange{Key: key, Previous: of(p)})
	}
	delta := func(c apigen.UsageChange) float64 { return c.Current - c.Previous }
	slices.SortFunc(all, func(a, b apigen.UsageChange) int {
		return cmp.Or(cmp.Compare(math.Abs(delta(b)), math.Abs(delta(a))), cmp.Compare(a.Key, b.Key))
	})
	out.Up, out.Down = []apigen.UsageChange{}, []apigen.UsageChange{}
	var keys []string
	for _, c := range all {
		out.Current += c.Current
		out.Previous += c.Previous
		d := delta(c)
		side, rest := &out.Up, &out.OtherUp
		if d < 0 {
			side, rest = &out.Down, &out.OtherDown
		}
		switch {
		case d == 0:
		case len(*side) < limit:
			*side = append(*side, c)
			keys = append(keys, c.Key)
		default:
			rest.Count++
			rest.Delta += d
		}
	}
	labels, err := usageLabels(ctx, q, cq.By, keys)
	if err != nil {
		return apigen.UsageChanges{}, err
	}
	for _, side := range [][]apigen.UsageChange{out.Up, out.Down} {
		for i := range side {
			if l := labels[side[i].Key]; l != "" {
				side[i].Label = &l
			}
		}
	}
	return out, nil
}
