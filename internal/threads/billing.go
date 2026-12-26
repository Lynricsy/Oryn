package threads

import (
	"context"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// billingOf 是一条新用量的计费方式；判断不了时返回 false，不写（没有行就是未知）。
func (s *Service) billingOf(orbID string, pe *ParsedEntry, now int64) (db.InsertUsageBillingParams, bool) {
	u := pe.Usage
	if u == nil || s.cfg.Billing == nil {
		return db.InsertUsageBillingParams{}, false
	}
	at := u.TS
	if at == 0 {
		at = now
	}
	mode := s.cfg.Billing(orbID, u.Provider, u.Model, at)
	return db.InsertUsageBillingParams{Ukey: factKey(pe.EntryID, at), Ts: clampFactTS(at, now), Billing: string(mode)}, mode != billing.Unknown
}

// writeBilling 在条目与用量提交之后另开一个事务写：写不下时（如磁盘满）SQLite 可能回滚整个事务，不能连累它们。
// 单独一张按去重键的表：用量行会随条目重发、回填、拷贝被删掉重建，计费方式只在请求发生时知道一次，不能跟着丢。
func (s *Service) writeBilling(ctx context.Context, orbID string, rows []db.InsertUsageBillingParams) {
	if len(rows) == 0 {
		return
	}
	err := s.st.BatchTx(ctx, len(rows), func(q *db.Queries) error {
		for _, r := range rows {
			if err := q.InsertUsageBilling(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("threads: 没有记下这几次请求的计费方式", "orb", orbID, "n", len(rows), "err", err)
	}
}
