package agy

import (
	"context"
	"time"

	"github.com/Lynricsy/Oryn/internal/billing"
)

const (
	planFresh = 10 * time.Minute // 查一次额度要起一个 agy 进程，不必跟着请求频繁查
	planStale = 20 * time.Minute // 更旧的读数不再作数
)

// Billing 是经 Antigravity 发出的请求此刻的计费方式。从不等待：读数旧了先按旧的答，同时在后台查一次。
func (s *Service) Billing() billing.Mode {
	q, ok := s.host.CachedQuota()
	now := time.Now()
	age := now.Sub(time.UnixMilli(q.FetchedAt))
	if !ok || age > planFresh {
		if last := s.planTried.Load(); now.UnixMilli()-last > planFresh.Milliseconds() && s.planTried.CompareAndSwap(last, now.UnixMilli()) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				_, _ = s.host.Quota(ctx) // 失败写在缓存的 Quota.Error 里
			}()
		}
	}
	if !ok || q.Error != "" || age > planStale {
		return billing.Unknown
	}
	var used []float64
	for _, g := range q.Groups {
		for _, b := range g.Buckets {
			if !b.Disabled {
				used = append(used, 1-b.RemainingFraction)
			}
		}
	}
	return billing.OfPlan(used)
}
