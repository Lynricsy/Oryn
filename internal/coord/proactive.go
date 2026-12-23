package coord

import (
	"context"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/proactive"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M55：主动设置。三个每日上限只有主人能改（REST）；主动偏好文字全局一份，主人（REST）与助手（update_proactive_prefs，
// 只在主人亲发的回合里）都能整体改写，被覆盖的旧文字留最近 10 版。

// ToolUpdateProactivePrefs 是主线改写主动偏好的工具。
const ToolUpdateProactivePrefs = "update_proactive_prefs"

// 主动偏好版本的改写方（proactive_prefs_versions.actor）。
const (
	prefsByOwner = "owner"
	prefsByBot   = "bot"
)

func updateProactivePrefsDef() apigen.OmpFrame {
	return essentialTool(ToolUpdateProactivePrefs, "Rewrite, as a whole, the owner's preferences for messages you send without being asked (at most 1500 characters): what they want to hear about, what never to raise, and in what form. Only in a turn the owner started, and only to record what the owner told you.", obj{
		"text": str("The complete new preferences."),
	}, "text")
}

// checkPrefsText 校验偏好文字的长度。
func checkPrefsText(text string) error {
	if n := utf8.RuneCountInString(text); n > proactive.PrefsMax {
		return errf(CodeInvalid, "the preferences have %d characters; the limit is %d", n, proactive.PrefsMax)
	}
	return nil
}

// ProactiveSettings 返回主动设置、过去 24 小时的用量与偏好文字的更新时间。
func (s *Service) ProactiveSettings(ctx context.Context) (apigen.ProactiveSettingsEnvelope, error) {
	set, err := proactive.Load(ctx, s.st.Q)
	if err != nil {
		return apigen.ProactiveSettingsEnvelope{}, err
	}
	return s.proactiveEnvelope(ctx, set)
}

func (s *Service) proactiveEnvelope(ctx context.Context, set db.ProactiveSetting) (apigen.ProactiveSettingsEnvelope, error) {
	u, err := s.proactiveUsage(ctx)
	if err != nil {
		return apigen.ProactiveSettingsEnvelope{}, err
	}
	return apigen.ProactiveSettingsEnvelope{
		Settings: proactiveSettingsAPI(set), Usage: u, PreferencesUpdatedAt: set.PreferencesUpdatedAt,
	}, nil
}

// proactiveUsage 是过去 24 小时的用量：两份推送配额与对话跟进条数。
func (s *Service) proactiveUsage(ctx context.Context) (apigen.ProactiveUsage, error) {
	since := s.nowMs() - proactive.Window.Milliseconds()
	pushes, err := s.st.Q.CountMainPushesSince(ctx, &since)
	if err != nil {
		return apigen.ProactiveUsage{}, err
	}
	fu, err := s.st.Q.SumResearchFollowupsSince(ctx, since)
	if err != nil {
		return apigen.ProactiveUsage{}, err
	}
	return apigen.ProactiveUsage{Normal: int(pushes.Normal), Urgent: int(pushes.Urgent), Followups: int(fu)}, nil
}

func proactiveSettingsAPI(set db.ProactiveSetting) apigen.ProactiveSettings {
	return apigen.ProactiveSettings{NormalDaily: int(set.NormalDaily), UrgentDaily: int(set.UrgentDaily),
		FollowupDaily: int(set.FollowupDaily), Preferences: set.Preferences}
}

func checkProactiveSettings(in apigen.ProactiveSettings) error {
	switch {
	case in.NormalDaily < 0 || in.NormalDaily > proactive.MaxDaily:
		return errf(CodeInvalid, "normalDaily must be between 0 and %d", proactive.MaxDaily)
	case in.UrgentDaily < 0 || in.UrgentDaily > proactive.MaxDaily:
		return errf(CodeInvalid, "urgentDaily must be between 0 and %d", proactive.MaxDaily)
	case in.FollowupDaily < 0 || in.FollowupDaily > proactive.MaxFollowupDaily:
		return errf(CodeInvalid, "followupDaily must be between 0 and %d", proactive.MaxFollowupDaily)
	}
	return checkPrefsText(in.Preferences)
}

// PutProactiveSettings 是主人的整体替换（REST）。
func (s *Service) PutProactiveSettings(ctx context.Context, in apigen.ProactiveSettings) (apigen.ProactiveSettingsEnvelope, error) {
	return s.EditProactiveSettings(ctx, func(set *apigen.ProactiveSettings) error {
		*set = in
		return nil
	})
}

// EditProactiveSettings 在一个事务里读出现值、交给 edit 修改并写回，别处（另一台设备、助手）同时改的其它字段不受影响。
func (s *Service) EditProactiveSettings(ctx context.Context, edit func(*apigen.ProactiveSettings) error) (apigen.ProactiveSettingsEnvelope, error) {
	now := s.nowMs()
	var out db.ProactiveSetting
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := proactive.Load(ctx, q)
		if err != nil {
			return err
		}
		in := proactiveSettingsAPI(cur)
		if err := edit(&in); err != nil {
			return err
		}
		if err := checkProactiveSettings(in); err != nil {
			return err
		}
		next := cur
		next.NormalDaily, next.UrgentDaily, next.FollowupDaily = int64(in.NormalDaily), int64(in.UrgentDaily), int64(in.FollowupDaily)
		if in.Preferences != cur.Preferences {
			if err := s.setProactivePrefs(ctx, q, cur, in.Preferences, prefsByOwner, "", "", now); err != nil {
				return err
			}
			next.Preferences, next.PreferencesUpdatedAt = in.Preferences, &now
		}
		next.UpdatedAt = now
		out = next
		return upsertProactive(ctx, q, next)
	})
	if err != nil {
		return apigen.ProactiveSettingsEnvelope{}, err
	}
	return s.proactiveEnvelope(ctx, out)
}

func upsertProactive(ctx context.Context, q *db.Queries, set db.ProactiveSetting) error {
	return q.UpsertProactiveSettings(ctx, db.UpsertProactiveSettingsParams{NormalDaily: set.NormalDaily, UrgentDaily: set.UrgentDaily,
		FollowupDaily: set.FollowupDaily, Preferences: set.Preferences, PreferencesUpdatedAt: set.PreferencesUpdatedAt, UpdatedAt: set.UpdatedAt})
}

// ProactivePrefsVersions 返回偏好文字被覆盖前的最近 10 版（新的在前）。
func (s *Service) ProactivePrefsVersions(ctx context.Context) (apigen.ProactivePrefsVersionList, error) {
	rows, err := s.st.Q.ListProactivePrefsVersions(ctx)
	if err != nil {
		return apigen.ProactivePrefsVersionList{}, err
	}
	out := apigen.ProactivePrefsVersionList{Items: make([]apigen.ProactivePrefsVersion, 0, len(rows))}
	for _, r := range rows {
		out.Items = append(out.Items, apigen.ProactivePrefsVersion{ID: r.ID, Text: r.Text, SavedAt: r.SavedAt,
			By: apigen.ProactivePrefsVersionBy(r.Actor), BotID: r.BotID, ThreadID: r.ThreadID})
	}
	return out, nil
}

// setProactivePrefs 改写偏好文字前的存档：旧文字非空且与新文字不同时先存一版并修剪到 10 版。actor 为 "owner" 或 "bot"。
// 调用方随后写入新文字。
func (s *Service) setProactivePrefs(ctx context.Context, q *db.Queries, cur db.ProactiveSetting, text, actor, botID, threadID string, now int64) error {
	if cur.Preferences == "" || cur.Preferences == text {
		return nil
	}
	if err := q.InsertProactivePrefsVersion(ctx, db.InsertProactivePrefsVersionParams{Text: cur.Preferences, PrefsUpdatedAt: cur.PreferencesUpdatedAt,
		SavedAt: now, Actor: actor, BotID: optStr(botID), ThreadID: optStr(threadID)}); err != nil {
		return err
	}
	return q.PruneProactivePrefsVersions(ctx)
}

// toolUpdateProactivePrefs 是主线的 update_proactive_prefs：只在主人亲发的回合里改写主动偏好（数字沿用现值）。
func (s *Service) toolUpdateProactivePrefs(ctx context.Context, c toolCtx) (any, error) {
	if c.Kind != threads.KindAssistant || !s.isMain(ctx, c.ThreadID) {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	if !c.OwnerTurn || c.TurnTag != "" {
		return nil, errf(CodeNotAvailable, "update_proactive_prefs is only available in a turn the owner started")
	}
	var a struct {
		Text *string `json:"text"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	if a.Text == nil {
		return nil, errf(CodeInvalid, "text is required")
	}
	text := *a.Text
	if err := checkPrefsText(text); err != nil {
		return nil, err
	}
	botID, now := s.threadBotID(ctx, c.ThreadID), s.nowMs()
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := proactive.Load(ctx, q)
		if err != nil {
			return err
		}
		if cur.Preferences == text {
			return nil
		}
		if err := s.setProactivePrefs(ctx, q, cur, text, prefsByBot, botID, c.ThreadID, now); err != nil {
			return err
		}
		cur.Preferences, cur.PreferencesUpdatedAt, cur.UpdatedAt = text, &now, now
		return upsertProactive(ctx, q, cur)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "characters": utf8.RuneCountInString(text)}, nil
}
