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

// deleteSamplesBefore 分批删除 before 之前的采样，直到某批不足一整批；每批之间检查 ctx，返回总删除行数。
func (s *Service) deleteSamplesBefore(ctx context.Context, before int64) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := s.st.Q.DeleteOrbSamplesBeforeBatch(ctx, db.DeleteOrbSamplesBeforeBatchParams{Before: before, Lim: sampleSweepBatch})
		total += n
		if err != nil || n < sampleSweepBatch {
			return total, err
		}
	}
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
			step{"orb_events", q.DeleteDeadOrbEventsBefore},
			step{"orb_setup_runs", q.DeleteDeadOrbSetupRunsBefore})
		// 预算账本是「每周期每级只告警一次」的去重键：至少保留到最长的预算周期（月）结束，
		// 否则 events 缩到 24h 时同一个月会重复告警
		run(min(now-d.Milliseconds(), now-budgetLedgerKeep.Milliseconds()),
			step{"budget_alerts", q.DeleteBudgetAlertsBefore})
	}
	if d := r.Usage.D(); d > 0 {
		run(now-d.Milliseconds(),
			step{"usage_records", q.DeleteUsageBefore},
			step{"tool_calls", q.DeleteToolCallsBefore},
			step{"turns", q.DeleteTurnsBefore})
	}
}
