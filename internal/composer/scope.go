package composer

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ScopeOwner 是没有项目的工作线程与 Space 的习惯分组。
const ScopeOwner = "owner"

// BotScope / ProjectScope 是 Bot 与项目的习惯分组。
func BotScope(botID string) string         { return "bot:" + botID }
func ProjectScope(projectID string) string { return "project:" + projectID }

// ScopeOf 返回线程的习惯分组：助手对话（主线与非主线）按所属 Bot（没有 bot_id 的是主 Bot）；工作线程按项目、
// Space 按它绑定的项目，没有项目时为 owner。隐藏对话（未认领的备用对话、研究员）与其它种类不学也不给习惯：ok 为假。
// 线程不存在 → ErrThreadNotFound。
func (s *Service) ScopeOf(ctx context.Context, threadID string) (scope string, ok bool, err error) {
	return scopeOf(ctx, s.st.Q, threadID)
}

func scopeOf(ctx context.Context, q *db.Queries, threadID string) (string, bool, error) {
	t, err := q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrThreadNotFound
	}
	if err != nil {
		return "", false, err
	}
	if t.Hidden != 0 {
		return "", false, nil
	}
	switch t.Kind {
	case "assistant":
		if t.BotID != nil && *t.BotID != "" {
			return BotScope(*t.BotID), true, nil
		}
		b, err := q.GetPrimaryBot(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return BotScope(b.ID), true, nil
	case "work":
		if t.ProjectID != nil && *t.ProjectID != "" {
			return ProjectScope(*t.ProjectID), true, nil
		}
		return ScopeOwner, true, nil
	case "space":
		sp, err := q.GetSpaceByThread(ctx, t.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return ScopeOwner, true, nil
		}
		if err != nil {
			return "", false, err
		}
		if sp.ProjectID != nil && *sp.ProjectID != "" {
			return ProjectScope(*sp.ProjectID), true, nil
		}
		return ScopeOwner, true, nil
	}
	return "", false, nil
}
