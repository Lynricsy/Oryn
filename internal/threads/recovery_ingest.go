package threads

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

type recoveryBatch struct {
	last                       *ParsedEntry
	input, answered, completed bool
}

// ingestRecovery 与主文件的游标、叶子一起提交。普通消息开启新活动；自动接续中的退叶、
// 工具调用和顾问回音都不是结束。不能因为重试后的失败换了消息 ID 而重新获得整份等待预算。
func ingestRecovery(ctx context.Context, q *db.Queries, t *thread, file string, batch recoveryBatch, jumped bool, now int64, groupStopped *[]string, automatic bool) (*db.RegisterThreadRecoveryParams, error) {
	last, input, answered := batch.last, batch.input, batch.answered
	old, err := q.GetThreadRecovery(ctx, t.id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	resuming := old.SentAt != nil && old.Phase == "resuming" && old.File == file && !input
	// 主人接管已在受理时撤销。余下的自动来信不能因为另写了 user 或工具步骤就换一份预算。
	carry := old.Phase == "stopped" && old.File == file && !batch.completed
	if carry && (last == nil || last.stopReason != "error") {
		return nil, nil
	}
	if jumped && !resuming && last == nil {
		return nil, q.ForgetThreadRecovery(ctx, t.id)
	}
	if jumped && resuming {
		// 自动 retry 先移走失败边界。手动切换在 switchLeafLocked 撤销；这里不猜成功，更不能补发。
		if err := q.MarkRecoveryActivity(ctx, t.id); err != nil {
			return nil, err
		}
	}
	if last == nil {
		return nil, nil
	}
	if resuming && answered && old.Progress != "answered" {
		if err := q.MarkRecoveryAnswered(ctx, t.id); err != nil {
			return nil, err
		}
	}
	if last.stopReason != "error" {
		if resuming && last.stopReason == "toolUse" && t.state != StateAwaitingInput {
			return nil, nil
		}
		if old.ID != "" {
			// 终态帧先到时，活动一直留在原起点。仅凭退叶、工具步骤和撤销登记都不能补结论。
			if old.DueAt != nil && !input && last.Assistant && (last.stopReason == "stop" || last.stopReason == "length" || last.stopReason == "aborted") &&
				(t.state == StateIdle || t.cardsOnlyLocked()) {
				_, err := q.EndResultActivity(ctx, db.EndResultActivityParams{ThreadID: t.id, At: now, Expected: &last.EntryID, Recovering: 1})
				if err != nil {
					return nil, err
				}
			}
			return nil, q.ForgetThreadRecovery(ctx, t.id)
		}
		return nil, nil
	}
	if !automatic {
		if old.DueAt != nil {
			return nil, q.ForgetThreadRecovery(ctx, t.id)
		}
		return nil, nil
	}
	p := recoveryFailureParams(t, file, last, now)
	if p == nil {
		return nil, q.ForgetThreadRecovery(ctx, t.id)
	}
	// 一次自动接续内部可以连续退避多次，新的失败消息不能重置尚在核实的预算。
	if carry || !input && !batch.completed && old.File == file && old.Phase == "checking" && old.Attempt > 0 {
		p.Attempt, p.Since, p.Serial = old.Attempt, old.Since, old.Serial
		if p.Phase == "checking" {
			switch {
			case now-p.Since >= recoveryHorizon.Milliseconds():
				p.Phase, p.Reason, p.DueAt = "stopped", "timeout", nil
			case p.Attempt >= recoveryLimit || old.Reason == "attempt_limit":
				p.Phase, p.Reason, p.DueAt = "stopped", "attempt_limit", nil
			}
		}
	}
	if resuming && p.Phase == "checking" && (now-*old.SentAt < (30*time.Minute).Milliseconds() || old.Progress != "answered" && !answered) {
		p.Attempt, p.Since, p.Serial = old.Attempt, old.Since, true
		if err := q.SlowRecoveryGroup(ctx, db.SlowRecoveryGroupParams{Provider: old.Provider, WindowScope: old.WindowScope}); err != nil {
			return nil, err
		}
		if p.Attempt >= recoveryLimit {
			p.Phase, p.Reason, p.DueAt = "stopped", "attempt_limit", nil
			*groupStopped, err = q.StopRecoveryGroup(ctx, db.StopRecoveryGroupParams{Provider: old.Provider, WindowScope: old.WindowScope, Now: now})
			if err != nil {
				return nil, err
			}
		}
		if now-p.Since >= recoveryHorizon.Milliseconds() {
			p.Phase, p.Reason, p.DueAt = "stopped", "timeout", nil
		}
	}
	n, err := q.RegisterThreadRecovery(ctx, *p)
	if err != nil || n == 0 || p.Phase != "checking" {
		return nil, err
	}
	return p, nil
}
