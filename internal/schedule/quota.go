package schedule

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 恢复可能提前结束（主人接手），也可能在预计恢复时间之后仍在核实。只复查登记，不主动唤醒线程。
const quotaRecheck = time.Minute

const reasonOwnerCompleted = "owner_completed"

// quotaNotice 的 next 仅用于清理失效记录，不参与推送比较。读写都由 loopMu 串行。
type quotaNotice struct {
	id, reason     string
	resumeAt, next int64
}

func (s *Service) rememberQuota(threadID, id string, next int64, wait *apigen.ScheduleQuotaWait) bool {
	n := quotaNotice{id: id, reason: wait.Reason, next: next}
	if wait.ResumeAt != nil {
		n.resumeAt = *wait.ResumeAt
	}
	old := s.quotaNotices[threadID]
	s.quotaNotices[threadID] = n
	return old.id != id || old.reason != n.reason || old.resumeAt != n.resumeAt
}

// 重启时先记下现有投影，避免第一次复查或重复通知被当作新变化。
func (s *Service) restoreQuotaNotices(ctx context.Context) {
	rows, err := s.st.Reader().ListScheduleSummaries(ctx)
	if err != nil {
		slog.Warn("schedule: 读取待补定时失败", "err", err)
		return
	}
	now := s.cfg.Now().UnixMilli()
	for _, r := range rows {
		if r.QuotaPending {
			s.rememberQuota(r.ThreadID, r.ID, *r.NextRunAt, threads.ScheduleWait(true, r.QuotaResumeAt, r.QuotaReason, now))
		}
	}
}

// RecoveryChanged 可能在持线程锁时调用，只入队，不取 loopMu、不读库。
func (s *Service) RecoveryChanged(threadID string) {
	if s.life.Err() == nil {
		s.enqueue(event{kind: evRecovery, threadID: threadID})
	}
}

// 恢复流程已经发布线程摘要，只需在待补信息确实变化时刷新定时页面。
func (s *Service) onRecoveryChanged(ctx context.Context, threadID string) {
	if _, ok := s.quotaNotices[threadID]; !ok {
		return
	}
	r, err := s.st.Reader().GetScheduleSummary(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !r.QuotaPending {
		delete(s.quotaNotices, threadID)
		return
	}
	if err != nil {
		slog.Warn("schedule: 读取待补定时失败", "thread", threadID, "err", err)
		return
	}
	wait := threads.ScheduleWait(true, r.QuotaResumeAt, r.QuotaReason, s.cfg.Now().UnixMilli())
	if s.rememberQuota(threadID, r.ID, *r.NextRunAt, wait) {
		s.notifyChanged(r.ID)
	}
}

func threadRecovery(ctx context.Context, q *db.Queries, id string) (db.ThreadRecovery, error) {
	r, err := q.GetRecoveryCard(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.ThreadRecovery{}, nil
	}
	return r, err
}

// quotaDecision 只处理到期的线程内定时。返回上次因等额度而推迟的一次性运行和现在的跳过原因；
// 没有上次运行时，已经停止的旧登记不干涉新定时。
func quotaDecision(ctx context.Context, q *db.Queries, sc db.Schedule, archived bool, recovery *db.ThreadRecovery) (previous, reason string, err error) {
	var since int64
	var manualDone, manualOpen bool
	if sc.Kind == KindOnce && sc.RunAt != nil && *sc.NextRunAt > *sc.RunAt {
		// 推迟后可能穿插手动运行；只追溯到最近一次自动触发，不把改定义前的跳过当成这一次。
		p := db.ListScheduleRunsParams{ScheduleID: sc.ID, Limit: 1}
		runs, err := q.ListScheduleRuns(ctx, p)
		if err != nil {
			return "", "", err
		}
		if len(runs) > 0 && runs[0].Trigger == triggerManual {
			p.Limit = keepRuns
			if runs, err = q.ListScheduleRuns(ctx, p); err != nil {
				return "", "", err
			}
		}
		for _, r := range runs {
			if r.Trigger != triggerManual {
				if r.Status == runSkipped && deref(r.Error) == threads.CodeQuotaWaiting {
					previous, since = r.ID, r.StartedAt
				}
				break
			}
			manualDone = manualDone || r.Status == runCompleted
			manualOpen = manualOpen || r.FinishedAt == nil
		}
	}
	if archived {
		return previous, CodeThreadArchived, nil
	}
	if previous != "" && manualDone {
		return previous, reasonOwnerCompleted, nil
	}
	id := deref(sc.ThreadID)
	switch {
	case recovery.DueAt != nil:
		return previous, threads.CodeQuotaWaiting, nil
	case previous == "":
		return "", "", nil
	case recovery.Phase == "stopped" && recovery.Reason != "owner_took_over":
		return previous, recovery.Reason, nil
	}
	// 正常恢复和主人接手都会清掉登记；主人刚发的新消息还没做完时，不能抢在结果之前补跑。
	t, err := q.GetThread(ctx, id)
	if err != nil {
		return "", "", err
	}
	if manualOpen || t.State == string(apigen.ThreadStateWorking) || t.State == string(apigen.ThreadStateAwaitingInput) {
		return previous, threads.CodeQuotaWaiting, nil
	}
	if t.LastPromptAt != nil && *t.LastPromptAt > since {
		u, err := q.LastUserMessage(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", "", err
		}
		if msg, ok := transcript.TalkOf(transcript.Entry{Payload: u.Payload}); ok && msg.Owner && u.Ts != nil && *u.Ts > since {
			a, err := store.ReadActivity(ctx, q, id, u.Seq-1, t.LastSeq, t.LeafEntryID)
			if err != nil {
				return "", "", err
			}
			if a.LastUserSeq == u.Seq && a.LastFinished && !a.Aborted {
				return previous, reasonOwnerCompleted, nil
			}
		}
	}
	return previous, "", nil
}

// quotaRejected 处理到期判定（可能还跑了闸门）到实际投递之间才开始的等待。运行和再次调度一起落库，
// 不覆盖闸门期间主人改过的定义，也不把手动试跑变成新的定时。
func (s *Service) quotaRejected(ctx context.Context, fp fireParams) {
	s.forgetRun(fp.runID)
	now := s.cfg.Now().UnixMilli()
	var wait *apigen.ScheduleQuotaWait
	next := now + quotaRecheck.Milliseconds()
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetScheduleRunStatus(ctx, db.SetScheduleRunStatusParams{ID: fp.runID, Status: runSkipped,
			FinishedAt: &now, Error: new(threads.CodeQuotaWaiting)}); err != nil {
			return err
		}
		if fp.sc.Kind != KindOnce || fp.trigger == triggerManual {
			return nil
		}
		sc, err := q.GetSchedule(ctx, fp.sc.ID)
		if err != nil {
			return err
		}
		rev := fp.sc.Rev
		if fp.sc.Enabled {
			rev++ // 正常到期会从启用变成已结束；重启重投拿到的已是推进后的定义。
		}
		if sc.Rev != rev || deref(sc.PausedReason) != pausedDone {
			return nil
		}
		r, err := threadRecovery(ctx, q, deref(sc.ThreadID))
		if err != nil {
			return err
		}
		// 投递被拒到这里之间，登记可能已停止。和待补摘要一样，只展示仍有效的登记。
		if r.DueAt != nil {
			wait = threads.ScheduleWait(true, r.ResumeAt, &r.Reason, now)
		} else {
			wait = threads.ScheduleWait(true, nil, nil, now)
		}
		return q.AdvanceSchedule(ctx, db.AdvanceScheduleParams{ID: sc.ID, NextRunAt: &next,
			LastRunAt: sc.LastRunAt, RunCount: sc.RunCount, Enabled: true, UpdatedAt: now})
	})
	if err != nil {
		slog.Warn("schedule: 记录额度等待失败", "run", fp.runID, "err", err)
		return
	}
	if wait != nil {
		s.rememberQuota(deref(fp.sc.ThreadID), fp.sc.ID, next, wait)
		s.changed(ctx, fp.sc.ID, deref(fp.sc.ThreadID))
	} else {
		s.notifyChanged(fp.sc.ID)
	}
}
