package sandboxes

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ownerGone 是 owner orb 离场的状态：进入其一即销毁它拥有的沙箱（冻结不算）。
var ownerGone = []string{orbs.StateStopping, orbs.StateStopped, orbs.StateDeleting, orbs.StateDeleted, orbs.StateFailed}

// Run 跑对账循环（启动时先跑一次）并处理 orb 事件，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	s.Reconcile(ctx)
	t := time.NewTicker(s.cfg.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.events:
			s.onEvent(ctx, ev)
		case <-t.C:
			s.Reconcile(ctx)
		}
	}
}

// ThreadRetired 在线程归档（deleted=false）或删除（deleted=true）之后调用：异步销毁它名下在用的沙箱。归档时一轮还在跑的先留着，
// 由对账在这一轮结束后销毁；一直不结束的照常受空闲超时与最长寿命约束。
func (s *Service) ThreadRetired(threadID string, deleted bool) {
	reason := ReasonThreadArchived
	if deleted {
		reason = ReasonThreadDeleted
	}
	go func() {
		ctx := context.Background()
		if !deleted {
			t, err := s.st.Q.GetThread(ctx, threadID)
			if err != nil || !store.ArchivedAndDone(t) { // 读不到的也交给对账
				return
			}
		}
		since := s.now().UnixMilli()
		rows, err := s.st.Q.ListSandboxesByThread(ctx, db.ListSandboxesByThreadParams{OwnerThreadID: threadID, Since: &since})
		if err != nil {
			slog.Warn("sandboxes: 列出线程的沙箱失败，对账兜底", "thread", threadID, "err", err)
			return
		}
		s.destroyLive(ctx, rows, reason)
	}()
}

// destroyLive 销毁 rows 里 creating / ready 的沙箱。
func (s *Service) destroyLive(ctx context.Context, rows []db.Sandbox, reason string) {
	for _, sb := range rows {
		if sb.State != stateCreating && sb.State != stateReady {
			continue
		}
		if err := s.destroy(ctx, sb, reason); err != nil {
			slog.Warn("sandboxes: 销毁沙箱失败，对账兜底", "sandbox", sb.ID, "reason", reason, "err", err)
		}
	}
}

// onEvent 处理一条 orb 状态事件：owner orb 离场 → 销毁它的沙箱；沙箱 orb 到达 deleted → 行置为 destroyed；
// 沙箱 orb 在 ready 之后失败 → 按 lost 销毁。
func (s *Service) onEvent(ctx context.Context, ev orbs.Event) {
	if orbs.IsSandbox(ev.Orb) {
		sb, err := s.st.Q.GetSandboxByOrb(ctx, ev.OrbID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("sandboxes: 读取沙箱行失败", "orb", ev.OrbID, "err", err)
			}
			return
		}
		switch {
		case ev.To == orbs.StateDeleted:
			s.markDestroyed(ctx, sb)
		case ev.To == orbs.StateFailed && sb.State == stateReady:
			if err := s.destroy(ctx, sb, ReasonLost); err != nil {
				slog.Warn("sandboxes: 销毁失联沙箱失败", "sandbox", sb.ID, "err", err)
			}
		}
		return
	}
	if !slices.Contains(ownerGone, ev.To) {
		return
	}
	since := s.now().UnixMilli()
	rows, err := s.st.Q.ListSandboxesByOwnerOrb(ctx, db.ListSandboxesByOwnerOrbParams{OwnerOrbID: ev.OrbID, Since: &since})
	if err != nil {
		slog.Warn("sandboxes: 列出 orb 的沙箱失败，对账兜底", "orb", ev.OrbID, "err", err)
		return
	}
	s.destroyLive(ctx, rows, ReasonOwnerOrbGone)
}

// markDestroyed 把 destroying 的行置为 destroyed（orb 已删除）。
func (s *Service) markDestroyed(ctx context.Context, sb db.Sandbox) {
	now := s.now().UnixMilli()
	n, err := s.st.Q.MarkSandboxDestroyed(ctx, db.MarkSandboxDestroyedParams{Now: &now, ID: sb.ID})
	if err != nil {
		slog.Warn("sandboxes: 标记沙箱已销毁失败", "sandbox", sb.ID, "err", err)
		return
	}
	if n > 0 {
		s.changed(sb.OwnerThreadID)
	}
}

const (
	// defaultProbeTimeout 是一轮空闲探测阶段的总期限（Config.ProbeTimeout）：沙箱 link 在线、HTTP 流却不应答时，探测
	// 最多挡这么久，到期一律取消（orbs.Transport 不设响应头时限，由调用方负责取消）。
	defaultProbeTimeout = 10 * time.Second
	// probeConcurrency 是同时在途的空闲探测数。
	probeConcurrency = 8
	// destroyRetryBase / destroyRetryMax 是沙箱 orb 删除失败后的重试退避：第 n 次重试之后至少等 base·2^n，封顶 max。
	destroyRetryBase = 30 * time.Second
	destroyRetryMax  = time.Hour
)

// destroyRetryDelay 返回第 attempts 次重试之后的等待。
func destroyRetryDelay(attempts int64) time.Duration {
	d := destroyRetryBase
	for range min(attempts, 7) {
		d *= 2
	}
	return min(d, destroyRetryMax)
}

// Reconcile 对账一轮：清理孤儿沙箱 orb、推进销毁、执行级联与各种到期，并定期裁剪旧行。只读库的步骤先对全部沙箱做完，
// 需要向沙箱发请求的空闲探测放在最后并发进行、整体限时（D4）：单台不应答的沙箱挡不住其余沙箱的硬期限、孤儿与销毁。
func (s *Service) Reconcile(ctx context.Context) {
	now := s.now()
	orphans, err := s.st.Q.ListOrphanSandboxOrbs(ctx, now.Add(-orphanGrace).UnixMilli())
	if err != nil {
		slog.Warn("sandboxes: 列出孤儿沙箱 orb 失败", "err", err)
	}
	for _, o := range orphans {
		slog.Info("sandboxes: 删除孤儿沙箱 orb", "orb", o.ID)
		if err := s.orbs.Delete(ctx, o.ID); err != nil && !errors.Is(err, orbs.ErrNotFound) {
			slog.Warn("sandboxes: 删除孤儿沙箱 orb 失败", "orb", o.ID, "err", err)
		}
	}
	live, err := s.st.Q.ListLiveSandboxes(ctx)
	if err != nil {
		slog.Warn("sandboxes: 列出在用沙箱失败", "err", err)
		return
	}
	var idle []db.Sandbox
	for _, sb := range live {
		if ctx.Err() != nil {
			return
		}
		if s.reconcileOne(ctx, sb, now) {
			idle = append(idle, sb)
		}
	}
	s.probeIdle(ctx, idle)
	if now.Sub(s.lastTrim) >= trimEvery {
		s.lastTrim = now
		before := now.Add(-trimAfter).UnixMilli()
		if _, err := s.st.Q.TrimSandboxes(ctx, &before); err != nil {
			slog.Warn("sandboxes: 裁剪旧行失败", "err", err)
		}
	}
}

// reconcileOne 推进一台沙箱的销毁、级联与到期（只读库、不向沙箱发请求）；返回 true 表示它已空闲到期，
// 要在探测阶段确认没有在跑的后台作业后再回收。
func (s *Service) reconcileOne(ctx context.Context, sb db.Sandbox, now time.Time) bool {
	destroy := func(reason string) {
		if err := s.destroy(ctx, sb, reason); err != nil {
			slog.Warn("sandboxes: 销毁沙箱失败", "sandbox", sb.ID, "reason", reason, "err", err)
		}
	}
	o, err := s.orbs.Get(ctx, sb.OrbID)
	orbMissing := errors.Is(err, orbs.ErrNotFound)
	if err != nil && !orbMissing {
		slog.Warn("sandboxes: 读取沙箱 orb 失败", "sandbox", sb.ID, "err", err)
		return false
	}
	nowMs := now.UnixMilli()
	if sb.State == stateDestroying {
		switch {
		case orbMissing || o.State == orbs.StateDeleted:
			s.markDestroyed(ctx, sb)
		case o.State != orbs.StateDeleting:
			// 上一次删除失败（provider 清理出错、删除任务用尽重试）：按持久化的退避重试，不每轮都重新提交（D5）。
			// 行在 provider 确认删除之前一直是 destroying、照样占配额。
			if sb.DestroyRetryAt != nil && nowMs < *sb.DestroyRetryAt {
				return false
			}
			if err := s.orbs.Delete(ctx, sb.OrbID); err != nil && !errors.Is(err, orbs.ErrNotFound) {
				slog.Warn("sandboxes: 重试删除沙箱 orb 失败", "sandbox", sb.ID, "err", err)
			}
			next := nowMs + destroyRetryDelay(sb.DestroyAttempts+1).Milliseconds()
			if err := s.st.Q.NoteSandboxDestroyRetry(ctx, db.NoteSandboxDestroyRetryParams{RetryAt: &next, ID: sb.ID}); err != nil {
				slog.Warn("sandboxes: 记录销毁重试失败", "sandbox", sb.ID, "err", err)
			}
		}
		return false
	}

	// 级联：归属线程与 owner orb。验收沙箱不属于任何线程，只随 owner orb 离场。
	probe := sb.Purpose == PurposeRestoreCheck
	if !probe {
		t, err := s.st.Q.GetThread(ctx, sb.OwnerThreadID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			destroy(ReasonThreadDeleted)
			return false
		case err != nil:
			slog.Warn("sandboxes: 读取归属线程失败", "sandbox", sb.ID, "err", err)
			return false
		case store.ArchivedAndDone(t):
			destroy(ReasonThreadArchived)
			return false
		}
	}
	owner, err := s.st.Q.GetOrb(ctx, sb.OwnerOrbID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		destroy(ReasonOwnerOrbGone)
		return false
	case err != nil:
		slog.Warn("sandboxes: 读取 owner orb 失败", "sandbox", sb.ID, "err", err)
		return false
	case slices.Contains(ownerGone, owner.State):
		destroy(ReasonOwnerOrbGone)
		return false
	}

	if sb.State == stateCreating {
		// 创建它的进程已不在（重启）：等待流程不会再推进它
		if now.Sub(time.UnixMilli(sb.CreatedAt)) > s.cfg.CreateTimeout+30*time.Second {
			destroy(ReasonCreateTimeout)
		}
		return false
	}
	switch {
	case nowMs >= sb.HardDeadline:
		destroy(ReasonMaxLifetime)
		return false
	case sb.TtlDeadline != nil && nowMs >= *sb.TtlDeadline:
		destroy(ReasonTTL)
		return false
	case orbMissing:
		destroy(ReasonLost)
		return false
	}
	if s.lost(ctx, sb, o, now) {
		destroy(ReasonLost)
		return false
	}
	// 验收沙箱不按空闲回收：导入大归档时它没有 exec / cp 记活动，期限只看硬寿命与 TTL。
	return !probe && !s.isBusy(sb.ID) && nowMs-sb.LastActiveAt >= sb.IdleSec*1000
}

// probeIdle 对空闲到期的沙箱并发探测（至多 probeConcurrency 台在途），整个阶段共用 Config.ProbeTimeout 期限；到期未应答的
// 本轮跳过，下一轮再探。探测只问是否有在跑的后台作业：有则续上活动时间，没有则按 idle 销毁。
func (s *Service) probeIdle(ctx context.Context, idle []db.Sandbox) {
	if len(idle) == 0 {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, s.cfg.ProbeTimeout)
	defer cancel()
	sem := make(chan struct{}, probeConcurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, sb := range idle {
		select {
		case sem <- struct{}{}:
		case <-pctx.Done():
			return
		}
		wg.Go(func() {
			defer func() { <-sem }()
			running, err := s.hasRunningJobs(pctx, sb.OrbID)
			if err != nil {
				slog.Debug("sandboxes: 查询后台作业失败，本轮跳过空闲回收", "sandbox", sb.ID, "err", err)
				return
			}
			// 探测期间可能有了新活动（exec / cp）或已被别处销毁：按最新的行复核
			cur, err := s.st.Q.GetSandbox(ctx, sb.ID)
			if err != nil || cur.State != stateReady || s.isBusy(cur.ID) ||
				s.now().UnixMilli()-cur.LastActiveAt < cur.IdleSec*1000 {
				return
			}
			if running {
				s.touch(ctx, cur)
				return
			}
			if err := s.destroy(ctx, cur, ReasonIdle); err != nil {
				slog.Warn("sandboxes: 销毁沙箱失败", "sandbox", cur.ID, "reason", ReasonIdle, "err", err)
			}
		})
	}
}

// hasRunningJobs 报告沙箱里是否有在跑的后台作业。带 state=running 只要在跑的那几条（orbd 侧过滤）；不认识这个参数的
// 旧 orbd 返回完整列表，这里照样按状态过滤——旧行为的回退。
func (s *Service) hasRunningJobs(ctx context.Context, orbID string) (bool, error) {
	var jobs apigen.OrbSandboxJobList
	if err := s.orbJSON(ctx, orbID, "GET", "/sandbox/jobs?state="+string(apigen.OrbSandboxJobRunning), &jobs); err != nil {
		return false, err
	}
	return slices.ContainsFunc(jobs.Jobs, func(j apigen.OrbSandboxJob) bool { return j.State == apigen.OrbSandboxJobRunning }), nil
}

// lost 报告 ready 的沙箱是否失联：provider 在线而 link 连续 LostAfter 不在。provider 离线期间不计时。
func (s *Service) lost(ctx context.Context, sb db.Sandbox, o db.Orb, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.orbs.Connected(sb.OrbID) {
		delete(s.lostSince, sb.ID)
		return false
	}
	p, err := s.st.Q.GetProvider(ctx, o.ProviderID)
	if err != nil || !providerOnline(p, now.UnixMilli()) {
		delete(s.lostSince, sb.ID)
		return false
	}
	since, ok := s.lostSince[sb.ID]
	if !ok {
		s.lostSince[sb.ID] = now
		return false
	}
	return now.Sub(since) >= s.cfg.LostAfter
}
