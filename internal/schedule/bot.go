package schedule

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M44：定时与 GitHub 触发规则的归属 Bot。库里 bot_id 为 NULL 表示主 Bot；写库前把主 Bot 的 id 规范成 NULL，
// 于是 HandOff.BotID 为空串即主 Bot（与 coord 的约定一致）。

var (
	// ErrBotNotFound / ErrBotArchived 是 BotRef 的校验错误：指向不存在或已归档的 Bot 的自动来料一律拒绝。
	ErrBotNotFound = errors.New("bot not found")
	ErrBotArchived = errors.New("bot is archived")
)

// lookupBot 返回规范后的 Bot id（空串与主 Bot 都为 ""）与它是否已归档；不存在回 ErrBotNotFound。
func lookupBot(ctx context.Context, q *db.Queries, botID string) (string, bool, error) {
	if botID == "" {
		return "", false, nil
	}
	b, err := q.GetBot(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrBotNotFound
	}
	if err != nil {
		return "", false, err
	}
	if b.IsPrimary == 1 {
		return "", false, nil
	}
	return b.ID, b.ArchivedAt != nil, nil
}

// BotRef 校验并规范一个自动来料的归属 Bot，返回要写进 bot_id 的值：空串或主 Bot 为 nil（NULL = 主 Bot）。
// Bot 不存在回 ErrBotNotFound，已归档回 ErrBotArchived（GitHub 触发规则共用）。
func BotRef(ctx context.Context, q *db.Queries, botID string) (*string, error) {
	id, archived, err := lookupBot(ctx, q, botID)
	if err != nil {
		return nil, err
	}
	if archived {
		return nil, ErrBotArchived
	}
	return optStr(id), nil
}

// resolveBotTx 算出定义写库时的 bot_id：in.BotID 为 nil = 沿用 keep（新建时 keep 为 nil，即主 Bot）。
// 主线上的提醒归该主线的 Bot：给出的 Bot 须与主线的 threads.bot_id 一致，没给时自动取它。
// Bot 不存在或已归档时回 invalid_request（新建与修改都拒绝；主人可以改指别的 Bot 或删除定时）。
func resolveBotTx(ctx context.Context, q *db.Queries, in Input, keep *string) (*string, error) {
	want := deref(keep)
	if in.BotID != nil {
		want = *in.BotID
	}
	if in.Mode == ModeThread {
		t, err := q.GetThread(ctx, in.ThreadID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && t.Main == 1 {
			own, _, err := lookupBot(ctx, q, deref(t.BotID))
			if err != nil {
				return nil, err
			}
			if in.BotID != nil {
				given, _, err := lookupBot(ctx, q, *in.BotID)
				if errors.Is(err, ErrBotNotFound) {
					return nil, errf(CodeInvalidRequest, "bot not found")
				}
				if err != nil {
					return nil, err
				}
				if given != own {
					return nil, invalid("reminders on a main conversation belong to its bot (botId must match the conversation)")
				}
			}
			want = own
		}
	}
	ref, err := BotRef(ctx, q, want)
	switch {
	case errors.Is(err, ErrBotNotFound):
		return nil, errf(CodeInvalidRequest, "bot not found")
	case errors.Is(err, ErrBotArchived):
		return nil, errf(CodeInvalidRequest, "bot is archived; unarchive it or pick another bot")
	}
	return ref, err
}

// botOrPrimary 是读出时的归属 Bot：库里 NULL（主 Bot）显式写成主 Bot 的 id。
func botOrPrimary(botID *string) string {
	if botID == nil || *botID == "" {
		return bots.PrimaryID
	}
	return *botID
}

// BotOf 返回定时的归属 Bot（"" = 主 Bot）。
func (s *Service) BotOf(ctx context.Context, id string) (string, error) {
	row, err := s.getRow(ctx, id)
	if err != nil {
		return "", err
	}
	return deref(row.BotID), nil
}

// BotArchived 在 Bot 归档后暂停它的定时（M44 D2）：bot_id 是它的、或在它主线（mainThreadID；"" = 没有）上的启用中
// 定时改为 paused_reason = bot_archived；已暂停的保留原有原因。之后刷新线程摘要、重上定时器并推送失效通知。
func (s *Service) BotArchived(ctx context.Context, botID, mainThreadID string) error {
	if botID == "" && mainThreadID == "" {
		return nil
	}
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	paused, err := s.st.Q.PauseSchedulesForBot(ctx, db.PauseSchedulesForBotParams{
		Now: s.cfg.Now().UnixMilli(), BotID: botID, MainThreadID: mainThreadID,
	})
	if err != nil {
		return err
	}
	s.changedMany(ctx, paused)
	return nil
}

// BotUnarchived 在 Bot 取消归档后恢复因它归档而暂停的定时（只恢复 paused_reason = bot_archived 的，主人自己暂停的不动）：
// 照 ProjectUnarchived 从当前时刻重算 next_run_at（不补跑归档期间错过的），保留失败计数。已结束、目标线程仍归档或超出
// 启用上限的保持停用并记日志。调用方须先取消归档 Bot 与它的主线。
func (s *Service) BotUnarchived(ctx context.Context, botID, mainThreadID string) error {
	if botID == "" && mainThreadID == "" {
		return nil
	}
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	rows, err := s.st.Q.ListSchedulesPausedForBot(ctx, db.ListSchedulesPausedForBotParams{BotID: botID, MainThreadID: mainThreadID})
	if err != nil {
		return err
	}
	now := s.cfg.Now()
	var resumed []string
	for _, row := range rows {
		if row.Mode == ModeThread {
			t, err := s.st.Q.GetThread(ctx, deref(row.ThreadID))
			if err != nil || t.ArchivedAt != nil {
				slog.Info("schedule: Bot 取消归档，定时的线程不可用，保持停用", "schedule", row.ID, "err", err)
				continue
			}
		}
		next, ok := s.resumeNext(row, now)
		if !ok {
			slog.Info("schedule: Bot 取消归档，定时已结束，保持停用", "schedule", row.ID)
			continue
		}
		var n int64
		err := s.st.Tx(ctx, func(q *db.Queries) error {
			if err := checkLimit(ctx, q, row.CreatedBy); err != nil {
				return err
			}
			var err error
			n, err = q.ResumeBotArchivedSchedule(ctx, db.ResumeBotArchivedScheduleParams{
				ID: row.ID, NextRunAt: next, UpdatedAt: now.UnixMilli(),
			})
			return err
		})
		if err != nil {
			slog.Warn("schedule: Bot 取消归档，恢复定时失败", "schedule", row.ID, "err", err)
			continue
		}
		if n > 0 {
			resumed = append(resumed, row.ID)
		}
	}
	s.changedMany(ctx, resumed)
	return nil
}

// changedMany 是成批的 changed：刷新涉及的线程摘要（每条线程一次）、重上一次定时器、逐个推送失效通知。调用方持有 loopMu。
func (s *Service) changedMany(ctx context.Context, scheduleIDs []string) {
	if len(scheduleIDs) == 0 {
		return
	}
	s.armLocked(ctx)
	s.publishMany(ctx, scheduleIDs)
}

// publishMany 刷新涉及的线程摘要（每条线程一次）并逐个推送失效通知。
func (s *Service) publishMany(ctx context.Context, scheduleIDs []string) {
	seen := map[string]bool{}
	for _, id := range scheduleIDs {
		row, err := s.st.Q.GetSchedule(ctx, id)
		if err != nil || row.ThreadID == nil || seen[*row.ThreadID] {
			continue
		}
		seen[*row.ThreadID] = true
		s.th.Publish(ctx, *row.ThreadID)
	}
	for _, id := range scheduleIDs {
		s.notifyChanged(id)
	}
}
