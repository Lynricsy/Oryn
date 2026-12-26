package stats

import (
	"context"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// budgetLedgerKeep 是预算告警账本的最短保留期：覆盖最长的自然月（31 天）再加上时区偏移的余量。
const budgetLedgerKeep = 33 * 24 * time.Hour

// sampleSweepBatch 是 orb_samples 保留清理每批删除的行数。采样表是最大的表（50 台常在线 orb 30 天约 864 万行），
// 缩短保留期后一条 DELETE 可能一次删掉数百万行、长时间独占唯一的 SQLite 连接；分批删、批间归还连接，
// 让请求与采样写入在批间拿到连接。变量而非常量：测试缩小批次以确定性地验证分批。
var sampleSweepBatch int64 = 5000

// factSweepBatch 是事实表（usage_records / tool_calls / turns / orb_events / orb_setup_runs）
// 分批清理的每批行数：删事实行会逐行触发 rollup AFTER DELETE 触发器，分批可在批间让出写连接。
var factSweepBatch int64 = 2000

func deleteBatched(ctx context.Context, limit int64, fn func(context.Context, int64) (int64, error)) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := fn(ctx, limit)
		total += n
		if err != nil || n < limit {
			return total, err
		}
	}
}

// deleteSamplesBefore 分批删除 before 之前的采样，直到某批不足一整批；每批之间检查 ctx，返回总删除行数。
func (s *Service) deleteSamplesBefore(ctx context.Context, before int64) (int64, error) {
	return deleteBatched(ctx, sampleSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
		return s.st.Q.DeleteOrbSamplesBeforeBatch(ctx, db.DeleteOrbSamplesBeforeBatchParams{Before: before, Lim: lim})
	})
}

// Sweep 按保留期清理：Samples → orb 资源采样；Events → 已删除 orb 的事件与 setup 记录、预算告警账本（活 orb 的事件
// 被运行逻辑依赖，永不删）；Usage → 用量 / 工具调用 / 回合事实行。值为 0 的一项不清理。错误只记日志。
func (s *Service) Sweep(ctx context.Context) {
	now := s.Now()
	r := s.retention()
	type step struct {
		name string
		fn   func(context.Context, int64) (int64, error)
	}
	run := func(before int64, steps ...step) {
		for _, st := range steps {
			n, err := st.fn(ctx, before)
			if err != nil {
				slog.Warn("统计保留期清理失败", "table", st.name, "err", err)
				continue
			}
			if n > 0 {
				slog.Info("统计保留期清理", "table", st.name, "rows", n)
			}
		}
	}
	q := s.st.Q
	if d := r.Samples.D(); d > 0 {
		run(now-d.Milliseconds(), step{"orb_samples", s.deleteSamplesBefore})
	}
	if d := r.Events.D(); d > 0 {
		run(now-d.Milliseconds(),
			step{"orb_events", func(ctx context.Context, before int64) (int64, error) {
				return deleteBatched(ctx, factSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
					return q.DeleteDeadOrbEventsBeforeBatch(ctx, db.DeleteDeadOrbEventsBeforeBatchParams{Before: before, Lim: lim})
				})
			}},
			step{"orb_setup_runs", func(ctx context.Context, before int64) (int64, error) {
				return deleteBatched(ctx, factSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
					return q.DeleteDeadOrbSetupRunsBeforeBatch(ctx, db.DeleteDeadOrbSetupRunsBeforeBatchParams{Before: before, Lim: lim})
				})
			}})
		// 预算账本是「每周期每级只告警一次」的去重键：至少保留到最长的预算周期（月）结束，
		// 否则 events 缩到 24h 时同一个月会重复告警
		run(min(now-d.Milliseconds(), now-budgetLedgerKeep.Milliseconds()),
			step{"budget_alerts", q.DeleteBudgetAlertsBefore})
	}
	if d := r.Usage.D(); d > 0 {
		run(now-d.Milliseconds(),
			step{"usage_records", func(ctx context.Context, before int64) (int64, error) {
				return deleteBatched(ctx, factSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
					return q.DeleteUsageBeforeBatch(ctx, db.DeleteUsageBeforeBatchParams{Before: before, Lim: lim})
				})
			}},
			step{"usage_billing", func(ctx context.Context, before int64) (int64, error) {
				return deleteBatched(ctx, factSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
					return q.DeleteUsageBillingBeforeBatch(ctx, db.DeleteUsageBillingBeforeBatchParams{Before: before, Lim: lim})
				})
			}},
			step{"tool_calls", func(ctx context.Context, before int64) (int64, error) {
				return deleteBatched(ctx, factSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
					return q.DeleteToolCallsBeforeBatch(ctx, db.DeleteToolCallsBeforeBatchParams{Before: before, Lim: lim})
				})
			}},
			step{"turns", func(ctx context.Context, before int64) (int64, error) {
				return deleteBatched(ctx, factSweepBatch, func(ctx context.Context, lim int64) (int64, error) {
					return q.DeleteTurnsBeforeBatch(ctx, db.DeleteTurnsBeforeBatchParams{Before: before, Lim: lim})
				})
			}})
	}
}
