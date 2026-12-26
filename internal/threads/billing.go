package threads

import (
	"context"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// writeBilling 记下一条新用量的计费方式（判断不了时不写，没有行就是未知）。单独一张按去重键的表：用量行会随条目重发、
// 回填、拷贝被删掉重建，计费方式只在请求发生时知道一次，不能跟着丢。记不下来不影响条目与用量入库。
func (s *Service) writeBilling(ctx context.Context, q *db.Queries, orbID string, pe *ParsedEntry, now int64) {
	u := pe.Usage
	if u == nil || s.cfg.Billing == nil {
		return
	}
	at := u.TS
	if at == 0 {
		at = now
	}
	mode := s.cfg.Billing(orbID, u.Provider, u.Model, at)
	if mode == billing.Unknown {
		return
	}
	if err := q.InsertUsageBilling(ctx, db.InsertUsageBillingParams{Ukey: factKey(pe.EntryID, at), Ts: clampFactTS(at, now), Billing: string(mode)}); err != nil {
		slog.Warn("threads: 没有记下这次请求的计费方式", "orb", orbID, "err", err)
	}
}
