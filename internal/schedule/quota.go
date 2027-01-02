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

// quotaDecision 只处理到期的线程内定时。返回上次因等额度而推迟的一次性运行和现在的跳过原因；
// 没有上次运行时，已经停止的旧登记不干涉新定时。
func quotaDecision(ctx context.Context, q *db.Queries, sc db.Schedule, archived bool) (previous, reason string, err error) {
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
	r, err := q.GetThreadRecovery(ctx, id)
	switch {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return "", "", err
	case r.DueAt != nil:
		return previous, threads.CodeQuotaWaiting, nil
	case previous == "":
		return "", "", nil
	case r.Phase == "stopped":
		return previous, r.Reason, nil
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
	rearmed := false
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
		rearmed = true
		return q.AdvanceSchedule(ctx, db.AdvanceScheduleParams{ID: sc.ID, NextRunAt: new(now + quotaRecheck.Milliseconds()),
			LastRunAt: sc.LastRunAt, RunCount: sc.RunCount, Enabled: true, UpdatedAt: now})
	})
	if err != nil {
		slog.Warn("schedule: 记录额度等待失败", "run", fp.runID, "err", err)
		return
	}
	if rearmed {
		s.changed(ctx, fp.sc.ID, deref(fp.sc.ThreadID))
	} else {
		s.notifyChanged(fp.sc.ID)
	}
}
