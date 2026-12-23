package memory

// refresh.go：最小刷新间隔（minRefreshSeconds）之外的两件事，Hindsight 1.3 自己做不到，由 orynd 定期补上：
//   - 间隔内的 consolidation 会并进一条停放的刷新，窗口结束时执行，不会丢；但 consolidation 结束时同一模型的刷新
//     正在执行的话，这次提交会被 Hindsight 直接丢弃（skip_if_in_flight），而那次刷新可能已经读完输入。之后没有新的
//     consolidation 时，这部分内容一直不会进摘要。这里对仍然过期且没有刷新在途的模型补一次；
//   - full_refresh_cron 也算自动刷新，会被同一间隔挡住。这里把到期却停放着的每周全量重写放行。
// 两者都用显式刷新提交：显式刷新不受间隔限制，并会释放它并入的那条停放的刷新。

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const (
	// minRefreshSeconds 是同一 mental model 两次自动刷新的最小间隔，从上一次刷新完成时算起。
	minRefreshSeconds = 30 * 60
	// settleInterval 是补刷检查的间隔（与 Hindsight 扫描 cron 的默认间隔相同）。
	settleInterval = 5 * time.Minute
)

// refreshState 是列表接口（detail=metadata）里判断要不要补刷的字段。
type refreshState struct {
	ID              string     `json:"id"`
	Tags            []string   `json:"tags"`
	IsStale         bool       `json:"is_stale"`
	LastRefreshedAt *time.Time `json:"last_refreshed_at"`
	LastFullAt      *time.Time `json:"last_full_refreshed_at"`
	LastFailedAt    *time.Time `json:"last_refresh_failed_at"`
}

// lastFullRefreshDue 是 now 之前最近一次每周全量重写的时刻，与 fullRefreshCron 一致。
func lastFullRefreshDue(now time.Time) time.Time {
	now = now.UTC()
	due := time.Date(now.Year(), now.Month(), now.Day()-int(now.Weekday()), 3, 0, 0, 0, time.UTC)
	if due.After(now) {
		due = due.AddDate(0, 0, -7)
	}
	return due
}

// SettleRefreshes 检查 bank `oryn` 里 Oryn 建的 mental model，补上被丢弃的刷新，并放行被间隔挡住的每周全量重写。
// 上次刷新失败而暂停的模型、遗忘后由 stale.go 负责的模型不碰。同一模型的同一种提交 30 分钟内只做一次：失败的刷新
// 不更新 last_refreshed_at，不能只靠它限速。只由后台循环调用，不可并发。
func (s *Service) SettleRefreshes(ctx context.Context) error {
	if !s.Enabled(ctx) {
		return nil
	}
	c, err := s.admin(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, adminTimeout)
	defer cancel()
	// 先读在途的操作、再读模型状态，且先 consolidation 后刷新、先 pending 后 processing：期间推进的操作只会被多看到
	// 一次，不会漏看成「没有在途」。
	consolidating := false
	for _, status := range []string{"pending", "processing"} {
		ops, err := c.operationModels(ctx, "consolidation", status)
		if err != nil {
			return err
		}
		consolidating = consolidating || len(ops) > 0
	}
	pending, err := c.operationModels(ctx, "refresh_mental_model", "pending")
	if err != nil {
		return err
	}
	processing, err := c.operationModels(ctx, "refresh_mental_model", "processing")
	if err != nil {
		return err
	}
	var out struct {
		Items []refreshState `json:"items"`
	}
	q := url.Values{"detail": {"metadata"}, "limit": {"1000"}}
	if err := c.call(ctx, http.MethodGet, c.root()+"/mental-models?"+q.Encode(), nil, &out); err != nil {
		return err
	}
	forgotten, err := s.StaleModelIDs(ctx)
	if err != nil {
		return err
	}

	now := s.cfg.Now()
	const gap = minRefreshSeconds * time.Second
	for _, m := range out.Items {
		if !managedModel(m.ID, m.Tags) || forgotten[m.ID] || m.LastFailedAt != nil || m.LastRefreshedAt == nil || processing[m.ID] {
			continue
		}
		due := lastFullRefreshDue(now)
		full := pending[m.ID] && (m.LastFullAt == nil || m.LastFullAt.Before(due) && m.LastRefreshedAt.After(*m.LastFullAt))
		// consolidation 在途时不补：它结束时自己会提交刷新
		missed := !pending[m.ID] && !consolidating && m.IsStale && now.Sub(*m.LastRefreshedAt) >= gap
		if !full && !missed {
			continue
		}
		key := settleKey{m.ID, full}
		if last, ok := s.settled[key]; ok && now.Sub(last) < gap {
			continue
		}
		if _, err := c.refreshMentalModel(ctx, m.ID, full); err != nil {
			slog.Warn("补交 mental model 刷新失败", "model", m.ID, "full", full, "err", err)
			continue
		}
		s.settled[key] = now
	}
	return nil
}

// settleKey 区分同一模型的补刷与全量重写放行：前者不该挡住后者。
type settleKey struct {
	model string
	full  bool
}

// operationModels 列出处于 status 的某类操作各自对应的 mental model；没有对应模型的操作（consolidation）键为空串。
func (c adminClient) operationModels(ctx context.Context, typ, status string) (map[string]bool, error) {
	var out struct {
		Operations []struct {
			MentalModelID string `json:"mental_model_id"`
		} `json:"operations"`
	}
	q := url.Values{"type": {typ}, "status": {status}, "limit": {"100"}}
	if err := c.call(ctx, http.MethodGet, c.root()+"/operations?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(out.Operations))
	for _, op := range out.Operations {
		ids[op.MentalModelID] = true
	}
	return ids, nil
}
