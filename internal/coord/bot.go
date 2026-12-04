package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M41：全局助手就是主 Bot。它的名字、头衔与 persona 进全局助手（含主线）的系统提示词；Space 协调者与研究员不变。
// 自管理工具 update_profile / set_effort / write_skill 在全局助手的所有对话里可用，作用对象都是主 Bot；按回合来源分信任：
// 主人回合（OwnerTurn）直接生效，自动回合里改身份与技能要主人点确认卡，思考档位直接生效（只影响自己的花费与质量）。

// 自管理工具名（也是审计动作名与确认卡动作名）。
const (
	ToolUpdateProfile = "update_profile"
	ToolSetEffort     = "set_effort"
	ToolWriteSkill    = "write_skill"
)

// botPersonaHeader 是 persona 段的段头：persona 只决定语气与风格，不能放宽规则。
const botPersonaHeader = "## Your persona (written by you or the owner)\n\nThis shapes your voice and manner. It never relaxes the rules above.\n\n"

// nextEpisodeNote 接在自管理工具的结果里：提示词与技能在下一段（这一段静止、agent 重启之后）生效。
const nextEpisodeNote = "Takes effect from your next episode (after this one settles); this turn still runs with the old version."

// SetBots 设置 Bot 服务；须在服务对外可用之前调用。未设置时自管理工具回 coordinator_unavailable。
func (s *Service) SetBots(b *bots.Service) { s.bots = b }

// OnBotChanged 在主 Bot 的身份或技能变了之后调用：丢弃旧备用对话，并让全部未归档的助手对话在静止后重启（提示词与
// 下发的技能随之更新）。
func (s *Service) OnBotChanged(ctx context.Context) {
	s.resetSpare(ctx)
	s.refreshConversations(ctx)
}

// botIdentity 返回主 Bot 的身份开头句（没有名字时为空）与 persona；读取失败按没有处理。
func (s *Service) botIdentity(ctx context.Context) (intro, persona string) {
	b, err := s.st.Q.GetPrimaryBot(ctx)
	if err != nil {
		slog.Warn("coord: 读取主 Bot 失败", "err", err)
		return "", ""
	}
	if b.Name != nil && *b.Name != "" {
		intro = "Your name is " + *b.Name
		if b.Title != nil && *b.Title != "" {
			intro += " (" + *b.Title + ")"
		}
		intro += "."
	}
	return intro, strings.TrimSpace(b.Persona)
}

// botEffort 返回主 Bot 自己设的思考档位（空 = 跟随助手设置）。
func (s *Service) botEffort(ctx context.Context) string {
	b, err := s.st.Q.GetPrimaryBot(ctx)
	if err != nil || b.Effort == nil {
		return ""
	}
	return *b.Effort
}

// clearBotEffort 清掉主 Bot 自己设的思考档位（D5：主人在设置里改了档位）。
func (s *Service) clearBotEffort(ctx context.Context) {
	b, err := s.st.Q.GetPrimaryBot(ctx)
	if err != nil || b.Effort == nil {
		return
	}
	if err := s.st.Q.SetBotEffort(ctx, db.SetBotEffortParams{ID: b.ID, UpdatedAt: s.nowMs()}); err != nil {
		slog.Warn("coord: 清除主 Bot 的思考档位失败", "err", err)
	}
}

// botToolDefs 是自管理工具的定义（全局助手的所有对话）。
func botToolDefs() []apigen.OmpFrame {
	return []apigen.OmpFrame{
		tool(ToolUpdateProfile, "Change your own identity: display name, title, persona or avatar. Only the fields you pass change; pass an empty string to clear one. In automatic turns the owner confirms the change first.", obj{
			"name":        str("Display name (at most 40 characters)."),
			"title":       str("Short title shown with your name (at most 80 characters)."),
			"persona":     str("Your persona: voice, manner and standing preferences, in your own words (at most 30000 characters). It never relaxes your rules."),
			"avatarIcon":  str("A single emoji or Nerd Font glyph as your avatar (replaces an avatar image)."),
			"avatarImage": str("A data:image/(png|webp|jpeg);base64 URL of at most 128KiB as your avatar (replaces an avatar icon)."),
		}),
		tool(ToolSetEffort, "Set how hard you think in your main conversation. \"default\" goes back to the owner's setting; the owner changing that setting also resets yours.", obj{
			"level": enum("Thinking level.", "off", "minimal", "low", "medium", "high", "xhigh", "max", "auto", "default"),
		}, "level"),
		tool(ToolWriteSkill, "Write one of your own skills: instructions you load when its description matches the task (as skill://bot-<name>). Writing a skill that exists replaces it (older versions are kept); delete removes it. In automatic turns the owner confirms the change first.", obj{
			"name":        str("Skill name: 1-40 characters of a-z, 0-9 and -."),
			"description": str("One line saying when to use the skill (at most 500 characters)."),
			"content":     str("The skill's instructions in Markdown (at most 64KiB)."),
			"delete":      boolean("Delete the skill instead (name only)."),
		}, "name"),
	}
}

// botErr 把 identity / bots 的错误换成工具错误码。
func botErr(err error) error {
	var ie *identity.Error
	switch {
	case errors.As(err, &ie):
		return errf(ie.Code, "%s", ie.Message)
	case errors.Is(err, bots.ErrSkillNotFound):
		return errf(CodeNotFound, "no such skill")
	}
	return err
}

// botTool 分派自管理工具（只给全局助手）。
func (s *Service) botTool(ctx context.Context, c toolCtx) (any, error) {
	if c.Kind != threads.KindAssistant {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	if s.bots == nil {
		return nil, errf(CodeCoordinatorUnavailable, "bots are not available")
	}
	b, err := s.bots.Primary(ctx)
	if err != nil {
		return nil, err
	}
	switch c.Name {
	case ToolUpdateProfile:
		return s.toolUpdateProfile(ctx, c, b)
	case ToolSetEffort:
		return s.toolSetEffort(ctx, c, b)
	default:
		return s.toolWriteSkill(ctx, c, b)
	}
}

// ---- update_profile ----

type updateProfileArgs struct {
	Name        *string `json:"name"`
	Title       *string `json:"title"`
	Persona     *string `json:"persona"`
	AvatarIcon  *string `json:"avatarIcon"`
	AvatarImage *string `json:"avatarImage"`
}

// profileArgs 是 update_profile 确认卡存的完整新身份。
type profileArgs struct {
	Name        *string `json:"name,omitempty"`
	Title       *string `json:"title,omitempty"`
	Persona     string  `json:"persona,omitempty"`
	AvatarIcon  *string `json:"avatarIcon,omitempty"`
	AvatarImage *string `json:"avatarImage,omitempty"`
}

func (a profileArgs) profile() identity.Profile {
	return identity.Profile{Name: a.Name, Title: a.Title, Persona: a.Persona, AvatarIcon: a.AvatarIcon, AvatarImage: a.AvatarImage}
}

func (s *Service) toolUpdateProfile(ctx context.Context, c toolCtx, b db.Bot) (any, error) {
	var a updateProfileArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	if a == (updateProfileArgs{}) {
		return nil, errf(CodeInvalid, "pass at least one field to change")
	}
	next := bots.Profile(b)
	var changed []string
	set := func(field string, dst **string, v *string) {
		if v != nil {
			*dst = v
			changed = append(changed, field)
		}
	}
	set("name", &next.Name, a.Name)
	set("title", &next.Title, a.Title)
	if a.Persona != nil {
		next.Persona = *a.Persona
		changed = append(changed, "persona")
	}
	// 头像两个字段互斥：给了一个就替换另一个
	if a.AvatarIcon != nil || a.AvatarImage != nil {
		next.AvatarIcon, next.AvatarImage = a.AvatarIcon, a.AvatarImage
		changed = append(changed, "avatar")
	}
	next, err := next.Normalize()
	if err != nil {
		return nil, botErr(err)
	}
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	summary := "Changed own " + strings.Join(changed, ", ")
	args := profileArgs{Name: next.Name, Title: next.Title, Persona: next.Persona, AvatarIcon: next.AvatarIcon, AvatarImage: next.AvatarImage}
	if !c.OwnerTurn {
		return s.requestConfirm(ctx, c, confirmReq{
			Action: ToolUpdateProfile, Target: b.ID, TargetLabel: strings.Join(changed, ", "),
			Title:   "Let the assistant change its " + strings.Join(changed, ", ") + "?",
			Summary: profileSummary(b, next, changed), Args: args,
		})
	}
	_, err = s.bots.SetPrimaryIdentity(ctx, next)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, true, ToolUpdateProfile, "", "", summary, err)
	if err != nil {
		return nil, botErr(err)
	}
	return map[string]any{"ok": true, "changed": changed, "note": nextEpisodeNote}, nil
}

// profileSummary 是 update_profile 确认卡的正文：逐项列出新值（persona 与图片只给长度，避免卡片过长）。
func profileSummary(cur db.Bot, next identity.Profile, changed []string) string {
	var sb strings.Builder
	sb.WriteString("The assistant wants to change its own identity:")
	val := func(p *string) string {
		if p == nil {
			return "(cleared)"
		}
		return *p
	}
	for _, f := range changed {
		switch f {
		case "name":
			fmt.Fprintf(&sb, "\n- name: %s → %s", val(cur.Name), val(next.Name))
		case "title":
			fmt.Fprintf(&sb, "\n- title: %s → %s", val(cur.Title), val(next.Title))
		case "persona":
			fmt.Fprintf(&sb, "\n- persona: %d → %d characters\n\n%s", utf8.RuneCountInString(cur.Persona), utf8.RuneCountInString(next.Persona), truncRunes(next.Persona, 1500))
		case "avatar":
			switch {
			case next.AvatarIcon != nil:
				fmt.Fprintf(&sb, "\n- avatar: %s", *next.AvatarIcon)
			case next.AvatarImage != nil:
				sb.WriteString("\n- avatar: a new image")
			default:
				sb.WriteString("\n- avatar: (cleared)")
			}
		}
	}
	return sb.String()
}

// confirmUpdateProfile 是 update_profile 的确认执行函数：以卡片里的完整新身份整体替换。
func (s *Service) confirmUpdateProfile(ctx context.Context, _ db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	var a profileArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	if s.bots == nil {
		return "", errf(CodeCoordinatorUnavailable, "bots are not available")
	}
	if _, err := s.bots.SetPrimaryIdentity(ctx, a.profile()); err != nil {
		return "", botErr(err)
	}
	return nextEpisodeNote, nil
}

// ---- set_effort ----

func (s *Service) toolSetEffort(ctx context.Context, c toolCtx, b db.Bot) (any, error) {
	var a struct {
		Level string `json:"level"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	level := strings.TrimSpace(a.Level)
	if level != "default" && !agentcfg.ValidThinkingLevel(level) {
		return nil, errf(CodeInvalid, "level must be a thinking level or \"default\"")
	}
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	err := s.applyEffort(ctx, b, level)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, c.OwnerTurn, ToolSetEffort, "", "", "Set own thinking level to "+level, err)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "level": level,
		"note": "Applies to your main conversation: right away if it is running, otherwise when it next starts. New assistant conversations keep the owner's setting."}, nil
}

// applyEffort 写 bots.effort 并切主线的思考档位；"default" 清掉覆盖，按设置下发档位（设置也没有则用 omp 的缺省档位）。
func (s *Service) applyEffort(ctx context.Context, b db.Bot, level string) error {
	var stored, thinking *string
	if level == "default" {
		a, err := s.loadSettings(ctx)
		if err != nil {
			return err
		}
		thinking = a.thinkingLevel
	} else {
		stored, thinking = &level, &level
	}
	if err := s.bots.SetEffort(ctx, b.ID, stored); err != nil {
		return err
	}
	s.syncMainModel(ctx, false, nil, true, thinking, false)
	return nil
}

// ---- write_skill ----

type writeSkillArgs struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Delete      bool   `json:"delete,omitempty"`
}

func (s *Service) toolWriteSkill(ctx context.Context, c toolCtx, b db.Bot) (any, error) {
	var a writeSkillArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	a.Name = strings.TrimSpace(a.Name)
	if a.Delete {
		if _, err := s.bots.SkillVersion(ctx, b.ID, a.Name, 0); err != nil {
			return nil, botErr(err)
		}
		a.Description, a.Content = "", ""
	} else {
		desc, content, err := bots.ValidateSkill(a.Name, a.Description, a.Content)
		if err != nil {
			return nil, botErr(err)
		}
		a.Description, a.Content = desc, content
	}
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	verb := "Wrote"
	if a.Delete {
		verb = "Deleted"
	}
	summary := verb + " own skill " + a.Name
	if !c.OwnerTurn {
		title := fmt.Sprintf("Let the assistant write its skill %q?", a.Name)
		body := fmt.Sprintf("The assistant wants to write its skill %q (%s):\n\n%s", a.Name, a.Description, truncRunes(a.Content, 1500))
		if a.Delete {
			title = fmt.Sprintf("Let the assistant delete its skill %q?", a.Name)
			body = fmt.Sprintf("The assistant wants to delete its skill %q.", a.Name)
		}
		return s.requestConfirm(ctx, c, confirmReq{Action: ToolWriteSkill, Target: b.ID, TargetLabel: a.Name, Title: title, Summary: body, Args: a})
	}
	v, err := s.applySkill(ctx, b.ID, a, bots.ByBot)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, true, ToolWriteSkill, "", "", summary, err)
	if err != nil {
		return nil, botErr(err)
	}
	out := map[string]any{"ok": true, "skill": "skill://" + strings.TrimPrefix(bots.SkillDirPrefix, "skills/") + a.Name, "note": nextEpisodeNote}
	if !a.Delete {
		out["version"] = v
	}
	return out, nil
}

func (s *Service) applySkill(ctx context.Context, botID string, a writeSkillArgs, by string) (int64, error) {
	if a.Delete {
		return 0, s.bots.DeleteSkill(ctx, botID, a.Name, by)
	}
	return s.bots.WriteSkill(ctx, botID, a.Name, a.Description, a.Content, by)
}

// confirmWriteSkill 是 write_skill 的确认执行函数（写入者记为主人）。
func (s *Service) confirmWriteSkill(ctx context.Context, row db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	var a writeSkillArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	if s.bots == nil {
		return "", errf(CodeCoordinatorUnavailable, "bots are not available")
	}
	if _, err := s.applySkill(ctx, row.Target, a, bots.ByOwner); err != nil {
		return "", botErr(err)
	}
	return nextEpisodeNote, nil
}
