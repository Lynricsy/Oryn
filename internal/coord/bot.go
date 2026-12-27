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

// M41：全局助手就是主 Bot；M44：主人还可以有专职 Bot。每个助手对话（含主线）属于一个 Bot（threads.bot_id），用它的名字、
// 头衔与 persona；Space 协调者与研究员不变。自管理工具 update_profile / set_effort / write_skill 在全局助手的所有对话里
// 可用，作用对象都是对话所属的 Bot；create_bot / archive_bot 建专职 Bot、归档自己建的 Bot。按回合来源分信任：主人回合
// （OwnerTurn）直接生效，自动回合里改身份与技能、建与归档 Bot 要主人点确认卡，思考档位直接生效（只影响自己的花费与质量）。

// 自管理工具名（也是审计动作名与确认卡动作名）。
const (
	ToolUpdateProfile = "update_profile"
	ToolSetEffort     = "set_effort"
	ToolWriteSkill    = "write_skill"
	ToolCreateBot     = "create_bot"
	ToolArchiveBot    = "archive_bot"
)

// botDutiesHeader 是工作内容段的段头：写它负责什么、怎么做这份工作，同样不能放宽规则。
const botDutiesHeader = "## Your job (written by you or the owner)\n\nWhat you are responsible for and how the owner wants this work done. Work within the rules above; this never relaxes them.\n\n"

// botPersonaHeader 是 persona 段的段头：persona 只决定语气与风格，不能放宽规则。
const botPersonaHeader = "## Your persona (written by you or the owner)\n\nThis shapes your voice and manner. It never relaxes the rules above.\n\n"

// nextEpisodeNote 接在自管理工具的结果里：提示词与技能在下一段（这一段静止、agent 重启之后）生效。
const nextEpisodeNote = "Takes effect from your next episode (after this one settles); this turn still runs with the old version."

// SetBots 设置 Bot 服务（带身份、技能与列表变化的通知）；须在服务对外可用之前调用。未设置时用 New 里建的、不通知的那份。
func (s *Service) SetBots(b *bots.Service) { s.bots = b }

// OnBotChanged 在 Bot botID 的身份或技能变了之后调用：只让这个 Bot 未归档的对话在静止后重启（提示词与下发的技能随之
// 更新）；主 Bot 另丢弃旧备用对话。
func (s *Service) OnBotChanged(ctx context.Context, botID string) {
	if botID == "" {
		botID = bots.PrimaryID
	}
	if botID == bots.PrimaryID {
		s.resetSpare(ctx)
	}
	kind, archived := threads.KindAssistant, false
	rows, err := s.st.Q.ListThreads(ctx, db.ListThreadsParams{Kind: &kind, Archived: &archived})
	if err != nil {
		slog.Warn("coord: 列出助手对话失败", "err", err)
		return
	}
	for _, t := range rows {
		owner := bots.PrimaryID
		if t.BotID != nil && *t.BotID != "" {
			owner = *t.BotID
		}
		if owner == botID {
			s.th.RefreshAgent(ctx, t.ID)
		}
	}
}

// botIdentity 返回 Bot 的身份开头句（没有名字时为空）、工作内容与 persona。
func botIdentity(b db.Bot) (intro, duties, persona string) {
	if name := botName(b); name != "" {
		intro = "Your name is " + name
		if b.Title != nil && *b.Title != "" {
			intro += " (" + *b.Title + ")"
		}
		intro += "."
	}
	return intro, strings.TrimSpace(b.Duties), strings.TrimSpace(b.Persona)
}

func botName(b db.Bot) string {
	if b.Name == nil {
		return ""
	}
	return strings.TrimSpace(*b.Name)
}

// colleaguesPrompt 是「同事」段：其它未归档 Bot 的名字、头衔与 id（M44；id 给 create_room 用）。专职 Bot 的对话总有这一段；
// 主 Bot 的对话只在有专职 Bot 时有。M46 起 Bot 之间可以在共同的房间里交流，房间之外仍不能直接联系；要协作可以用
// create_room 提议建房间（主人确认）。读取失败按没有处理。
func (s *Service) colleaguesPrompt(ctx context.Context, self db.Bot) string {
	list, err := s.bots.List(ctx, false)
	if err != nil {
		slog.Warn("coord: 列出 Bot 失败", "err", err)
		return ""
	}
	var lines []string
	for _, b := range list {
		if b.ID == self.ID {
			continue
		}
		name := botName(b)
		switch {
		case name == "" && bots.IsPrimary(b):
			name = "The owner's main assistant"
		case name == "":
			name = "(unnamed)"
		}
		line := "- " + name
		if b.Title != nil && *b.Title != "" {
			line += " — " + *b.Title
		}
		if bots.IsPrimary(b) {
			line += " (the owner's main assistant)"
		}
		line += " [id " + b.ID + "]"
		lines = append(lines, line)
	}
	if bots.IsPrimary(self) {
		if len(lines) == 0 {
			return ""
		}
		return "## Your colleagues\n\nThe owner also works with these specialist bots, each with its own conversations, notes, skills and memory:\n" +
			strings.Join(lines, "\n") +
			"\n\n" + colleaguesContact + " When something is clearly one of their jobs, tell the owner and suggest handing it over."
	}
	out := "## Your colleagues\n\nYou are one of the owner's specialist bots. You have your own conversations, notes, skills and memory."
	if len(lines) > 0 {
		out += " The owner also works with:\n" + strings.Join(lines, "\n")
	}
	return out + "\n\n" + colleaguesContact + " When something belongs to another bot, tell the owner and ask them to hand it over."
}

// colleaguesContact 是同事段里 Bot 之间怎么联系的说明（M46）。
const colleaguesContact = "You can talk with other bots in the group chat rooms you share with them. Outside a room you cannot contact them directly; " +
	"when working together would help, you can propose a room with create_room (the owner approves it first)."

// clearBotEffort 清掉各 Bot 自己设的思考档位（D5：主人在设置里改了档位）。
func (s *Service) clearBotEffort(ctx context.Context) {
	list, err := s.bots.List(ctx, true)
	if err != nil {
		slog.Warn("coord: 列出 Bot 失败", "err", err)
		return
	}
	for _, b := range list {
		if b.Effort == nil {
			continue
		}
		if err := s.st.Q.SetBotEffort(ctx, db.SetBotEffortParams{ID: b.ID, UpdatedAt: s.nowMs()}); err != nil {
			slog.Warn("coord: 清除 Bot 的思考档位失败", "bot", b.ID, "err", err)
		}
	}
}

// botToolDefs 是自管理工具的定义（全局助手的所有对话）。
func botToolDefs() []apigen.OmpFrame {
	return []apigen.OmpFrame{
		tool(ToolUpdateProfile, "Change your own identity: display name, title, job, persona or avatar. Only the fields you pass change; pass an empty string to clear one. In automatic turns the owner confirms the change first.", obj{
			"name":            str("Display name (at most 40 characters)."),
			"title":           str("Short title shown with your name (at most 80 characters)."),
			"duties":          str("Your job: what you are responsible for and how the owner wants it done, in the second person (at most 30000 characters). It never relaxes your rules."),
			"persona":         str("Your persona: voice, manner and standing preferences, in your own words (at most 30000 characters). It never relaxes your rules."),
			"avatarIcon":      str("A single emoji or Nerd Font glyph as your avatar (replaces an avatar image)."),
			"avatarImage":     str("A data:image/(png|webp|jpeg);base64 URL of at most 128KiB as your avatar (replaces an avatar icon)."),
			"avatarCharacter": str("An animated character as your avatar (replaces an avatar icon or image): fox (white), redfox, owl, snowowl, cat (orange) or blackcat, or the id of a character the owner made (chr_…, see listCharacters)."),
		}),
		tool(ToolSetEffort, "Set how hard you think in your main conversation. \"default\" goes back to the owner's setting; the owner changing that setting also resets yours.", obj{
			"level": enum("Thinking level.", "off", "minimal", "low", "medium", "high", "xhigh", "max", "persistent", "auto", "default"),
		}, "level"),
		tool(ToolWriteSkill, "Write one of your own skills: instructions you load when its description matches the task (the result gives its skill:// URL; only you see your skills). Writing a skill that exists replaces it (older versions are kept); delete removes it. In automatic turns the owner confirms the change first. "+
			"A skill learned from a recording or demonstration video MUST be written with source: \"demonstration\"; the owner then always reviews its full text on a confirmation card first, even in their own turn.", obj{
			"name":        str("Skill name: 1-40 characters of a-z, 0-9 and -."),
			"description": str("One line saying when to use the skill (at most 500 characters)."),
			"content":     str("The skill's instructions in Markdown (at most 64KiB)."),
			"delete":      boolean("Delete the skill instead (name only)."),
			"source":      enum("Where the skill came from. Required as \"demonstration\" when it was learned from a recording (see skill://learn-from-demonstration); omit otherwise.", skillSourceDemonstration),
		}, "name"),
		tool(ToolCreateBot, "Create a specialist bot: a colleague of yours with its own main conversation, notes, skills and memory, for a recurring area of work the owner wants handed off. Only do this when the owner asked for it or clearly agreed. In automatic turns the owner confirms first.", obj{
			"name":            str("Its display name (at most 40 characters)."),
			"title":           str("Short title shown with its name (at most 80 characters), e.g. its area of work."),
			"duties":          str("Its job: role, responsibilities and how to do the work, in the second person (at most 30000 characters). It never relaxes its rules."),
			"persona":         str("Its voice and manner, in the second person (at most 30000 characters). Optional."),
			"avatarIcon":      str("A single emoji or Nerd Font glyph as its avatar."),
			"avatarCharacter": str("An animated character as its avatar, instead of avatarIcon: fox (white), redfox, owl, snowowl, cat (orange) or blackcat, or the id of a character the owner made (chr_…, see listCharacters)."),
		}, "name", "duties"),
		tool(ToolArchiveBot, "Archive a specialist bot you created (its main conversation is archived and its schedules pause; the owner can restore it). You cannot archive bots the owner or other bots created. In automatic turns the owner confirms first.", obj{
			"botId": str("The bot's id (bot_…)."),
		}, "botId"),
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
	case errors.Is(err, bots.ErrNotFound):
		return errf(CodeNotFound, "no such bot")
	case errors.Is(err, bots.ErrPrimary):
		return errf(CodeForbidden, "the main assistant cannot be archived")
	}
	return err
}

// botTool 分派自管理工具（只给全局助手），作用对象是对话所属的 Bot。
func (s *Service) botTool(ctx context.Context, c toolCtx) (any, error) {
	if c.Kind != threads.KindAssistant {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	b, err := s.threadBot(ctx, c.ThreadID)
	if err != nil {
		return nil, err
	}
	switch c.Name {
	case ToolUpdateProfile:
		return s.toolUpdateProfile(ctx, c, b)
	case ToolSetEffort:
		return s.toolSetEffort(ctx, c, b)
	case ToolCreateBot:
		return s.toolCreateBot(ctx, c, b)
	case ToolArchiveBot:
		return s.toolArchiveBot(ctx, c, b)
	default:
		return s.toolWriteSkill(ctx, c, b)
	}
}

// ---- update_profile ----

type updateProfileArgs struct {
	Name            *string `json:"name"`
	Title           *string `json:"title"`
	Duties          *string `json:"duties"`
	Persona         *string `json:"persona"`
	AvatarIcon      *string `json:"avatarIcon"`
	AvatarImage     *string `json:"avatarImage"`
	AvatarCharacter *string `json:"avatarCharacter"`
}

// profileArgs 是 update_profile 确认卡存的完整新身份。
type profileArgs struct {
	Name            *string `json:"name,omitempty"`
	Title           *string `json:"title,omitempty"`
	Duties          string  `json:"duties,omitempty"`
	Persona         string  `json:"persona,omitempty"`
	AvatarIcon      *string `json:"avatarIcon,omitempty"`
	AvatarImage     *string `json:"avatarImage,omitempty"`
	AvatarCharacter *string `json:"avatarCharacter,omitempty"`
}

func (a profileArgs) profile() identity.Profile {
	return identity.Profile{Name: a.Name, Title: a.Title, Duties: a.Duties, Persona: a.Persona, AvatarIcon: a.AvatarIcon, AvatarImage: a.AvatarImage, AvatarCharacter: a.AvatarCharacter}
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
	if a.Duties != nil {
		next.Duties = *a.Duties
		changed = append(changed, "duties")
	}
	if a.Persona != nil {
		next.Persona = *a.Persona
		changed = append(changed, "persona")
	}
	// 头像几个字段互斥：给了一个就替换其余的
	if a.AvatarIcon != nil || a.AvatarImage != nil || a.AvatarCharacter != nil {
		next.AvatarIcon, next.AvatarImage, next.AvatarCharacter = a.AvatarIcon, a.AvatarImage, a.AvatarCharacter
		changed = append(changed, "avatar")
	}
	next, err := s.bots.Normalize(ctx, next)
	if err != nil {
		return nil, botErr(err)
	}
	if !bots.IsPrimary(b) && next.Name == nil {
		return nil, errf(CodeInvalid, "a specialist bot needs a name")
	}
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	summary := "Changed own " + strings.Join(changed, ", ")
	args := profileArgs{Name: next.Name, Title: next.Title, Duties: next.Duties, Persona: next.Persona, AvatarIcon: next.AvatarIcon, AvatarImage: next.AvatarImage, AvatarCharacter: next.AvatarCharacter}
	if !c.OwnerTurn {
		return s.requestConfirm(ctx, c, confirmReq{
			Action: ToolUpdateProfile, Target: b.ID, TargetLabel: strings.Join(changed, ", "),
			Title:   "Let the assistant change its " + strings.Join(changed, ", ") + "?",
			Summary: profileSummary(b, next, changed, s.st.OwnerEnglish(ctx)), Args: args,
			Card: profileCard(b, next, changed),
		})
	}
	_, err = s.bots.SetIdentity(ctx, b.ID, next)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, true, ToolUpdateProfile, "", "", summary, err)
	if err != nil {
		return nil, botErr(err)
	}
	return map[string]any{"ok": true, "changed": changed, "note": nextEpisodeNote}, nil
}

// profileSummary 是 update_profile 确认卡的正文：逐项列出新值（工作内容与 persona 给长度与截断的全文，图片只说换了）。
func profileSummary(cur db.Bot, next identity.Profile, changed []string, en bool) string {
	w := profileWordsZH
	if en {
		w = profileWordsEN
	}
	var sb strings.Builder
	sb.WriteString(w.head)
	val := func(p *string) string {
		if p == nil {
			return w.cleared
		}
		return *p
	}
	for _, f := range changed {
		switch f {
		case "name":
			fmt.Fprintf(&sb, "\n- %s%s → %s", w.name, val(cur.Name), val(next.Name))
		case "title":
			fmt.Fprintf(&sb, "\n- %s%s → %s", w.title, val(cur.Title), val(next.Title))
		case "duties":
			fmt.Fprintf(&sb, "\n- %s%d → %d%s\n\n%s", w.duties, utf8.RuneCountInString(cur.Duties), utf8.RuneCountInString(next.Duties), w.chars, truncRunes(next.Duties, 1500))
		case "persona":
			fmt.Fprintf(&sb, "\n- %s%d → %d%s\n\n%s", w.persona, utf8.RuneCountInString(cur.Persona), utf8.RuneCountInString(next.Persona), w.chars, truncRunes(next.Persona, 1500))
		case "avatar":
			switch {
			case next.AvatarIcon != nil:
				sb.WriteString("\n- " + w.avatar + *next.AvatarIcon)
			case next.AvatarCharacter != nil:
				sb.WriteString("\n- " + w.avatar + w.character + *next.AvatarCharacter)
			case next.AvatarImage != nil:
				sb.WriteString("\n- " + w.avatar + w.image)
			default:
				sb.WriteString("\n- " + w.avatar + w.cleared)
			}
		}
	}
	return sb.String()
}

// profileWords 是改身份说明里的固定字样。
type profileWords struct{ head, name, title, duties, persona, avatar, chars, image, character, cleared string }

var (
	profileWordsZH = profileWords{"助手想修改自己的身份：", "名字：", "头衔：", "工作内容：", "persona：", "头像：", " 字", "换成一张新图片", "换成角色 ", "（清除）"}
	profileWordsEN = profileWords{"The assistant wants to change its own identity:", "name: ", "title: ", "job: ", "persona: ", "avatar: ", " characters", "a new image", "the character ", "(cleared)"}
)

// profileCard 是 update_profile 确认卡的卡面：对象是 Bot 的名字，逐项列出改动（名字与头衔写「旧 → 新」，工作内容与
// persona 给新全文，头像给图标名，或代码 image / cleared / 角色 id）。
func profileCard(cur db.Bot, next identity.Profile, changed []string) *confirmCard {
	val := func(p *string) string {
		if p == nil || *p == "" {
			return "—"
		}
		return *p
	}
	card := &confirmCard{Kind: cardUpdateProfile, Object: botName(cur), Reason: reasonUnattended}
	if card.Object == "" && next.Name != nil {
		card.Object = oneLineText(*next.Name)
	}
	for _, f := range changed {
		switch f {
		case "name":
			card.Facts = append(card.Facts, confirmFact{Key: "name", Value: val(cur.Name) + " → " + val(next.Name)})
		case "title":
			card.Facts = append(card.Facts, confirmFact{Key: "title", Value: val(cur.Title) + " → " + val(next.Title)})
		case "duties":
			card.Facts = append(card.Facts, confirmFact{Key: "duties", Value: truncRunes(val(&next.Duties), 1500)})
		case "persona":
			card.Facts = append(card.Facts, confirmFact{Key: "persona", Value: truncRunes(val(&next.Persona), 1500)})
		case "avatar":
			switch {
			case next.AvatarIcon != nil:
				card.Facts = append(card.Facts, confirmFact{Key: "avatar", Value: *next.AvatarIcon})
			case next.AvatarCharacter != nil:
				card.Facts = append(card.Facts, confirmFact{Key: "avatar", Value: *next.AvatarCharacter, Code: *next.AvatarCharacter})
			case next.AvatarImage != nil:
				card.Facts = append(card.Facts, confirmFact{Key: "avatar", Value: "a new image", Code: "image"})
			default:
				card.Facts = append(card.Facts, confirmFact{Key: "avatar", Value: "(cleared)", Code: "cleared"})
			}
		}
	}
	return card
}

// confirmUpdateProfile 是 update_profile 的确认执行函数：以卡片里的完整新身份整体替换卡片目标（发起对话所属的 Bot）。
func (s *Service) confirmUpdateProfile(ctx context.Context, row db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	var a profileArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	if _, err := s.bots.SetIdentity(ctx, row.Target, a.profile()); err != nil {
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

// applyEffort 写 bots.effort 并切这个 Bot 主线的思考档位；"default" 清掉覆盖，按设置下发档位（设置也没有则用 omp 的缺省档位）。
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
	s.syncMainModel(ctx, b.ID, false, nil, true, thinking, false)
	return nil
}

// ---- write_skill ----

// skillSourceDemonstration 是 write_skill 的 source：草稿从一段演示录像学来（M47 C，learn-from-demonstration）。这类草稿
// 不论是不是主人回合一律出确认卡，卡面是技能全文（录像里的文字可能混进草稿，主人看过才落地）。
const skillSourceDemonstration = "demonstration"

// demoSkillSummaryMax 是演示来源确认卡正文的字数上限：技能正文（≤64 KiB，字数不超过字节数）、描述与说明一句都放得下。
const demoSkillSummaryMax = bots.MaxSkillContentBytes + bots.MaxSkillDescriptionRunes + 1024

type writeSkillArgs struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Delete      bool   `json:"delete,omitempty"`
	Source      string `json:"source,omitempty"`
}

func (s *Service) toolWriteSkill(ctx context.Context, c toolCtx, b db.Bot) (any, error) {
	var a writeSkillArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	a.Name = strings.TrimSpace(a.Name)
	switch a.Source {
	case "", skillSourceDemonstration:
	default:
		return nil, errf(CodeInvalid, "source must be %q or omitted", skillSourceDemonstration)
	}
	if a.Delete && a.Source != "" {
		return nil, errf(CodeInvalid, "source only applies when writing a skill, not deleting one")
	}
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
	if a.Source == skillSourceDemonstration {
		// 全文上卡：正文受 ValidateSkill 的 64 KiB、描述 500 字约束，卡面上限按这两项放宽
		title := fmt.Sprintf("Save the skill %q learned from a demonstration?", a.Name)
		body := fmt.Sprintf("助手从演示录像里学到了技能「%s」（%s）。批准前请读完全文：录像里出现的文字也可能进到技能里。\n\n%s", a.Name, a.Description, a.Content)
		if s.st.OwnerEnglish(ctx) {
			body = fmt.Sprintf("The assistant learned the skill %q (%s) from a demonstration video. Read all of it before approving: "+
				"text inside a recording can end up in the skill.\n\n%s", a.Name, a.Description, a.Content)
		}
		return s.requestConfirm(ctx, c, confirmReq{
			Action: ToolWriteSkill, Target: b.ID, TargetLabel: a.Name, Title: title, Summary: body, Args: a,
			SummaryMax: demoSkillSummaryMax, Extra: map[string]string{"source": skillSourceDemonstration},
			// 全文上卡，不截断（同 SummaryMax 放宽的理由）
			Card: &confirmCard{Kind: cardWriteSkill, Object: a.Name, Reason: reasonDemonstration, Facts: fact("description", a.Description), Params: a.Content},
		})
	}
	if !c.OwnerTurn {
		title := fmt.Sprintf("Let the assistant write its skill %q?", a.Name)
		en := s.st.OwnerEnglish(ctx)
		body := fmt.Sprintf("助手想保存自己的技能「%s」（%s）：\n\n%s", a.Name, a.Description, truncRunes(a.Content, 1500))
		if en {
			body = fmt.Sprintf("The assistant wants to write its skill %q (%s):\n\n%s", a.Name, a.Description, truncRunes(a.Content, 1500))
		}
		card := &confirmCard{Kind: cardWriteSkill, Object: a.Name, Reason: reasonUnattended, Facts: fact("description", a.Description),
			Params: truncRunes(a.Content, confirmParamsMax)}
		if a.Delete {
			title = fmt.Sprintf("Let the assistant delete its skill %q?", a.Name)
			body = fmt.Sprintf("助手想删除自己的技能「%s」。", a.Name)
			if en {
				body = fmt.Sprintf("The assistant wants to delete its skill %q.", a.Name)
			}
			card.Kind, card.Facts, card.Params = cardDeleteSkill, nil, ""
		}
		return s.requestConfirm(ctx, c, confirmReq{Action: ToolWriteSkill, Target: b.ID, TargetLabel: a.Name, Title: title, Summary: body, Args: a, Card: card})
	}
	v, err := s.applySkill(ctx, b.ID, a, bots.ByBot)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, true, ToolWriteSkill, "", "", summary, err)
	if err != nil {
		return nil, botErr(err)
	}
	out := map[string]any{"ok": true, "skill": "skill://" + bots.SkillName(b, a.Name), "note": nextEpisodeNote}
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
	if _, err := s.applySkill(ctx, row.Target, a, bots.ByOwner); err != nil {
		return "", botErr(err)
	}
	return nextEpisodeNote, nil
}

// ---- create_bot / archive_bot ----

// createBotArgs 是 create_bot 的参数，也是确认卡存的执行参数（By = 发起的 Bot，记进 created_by）。
type createBotArgs struct {
	Name            string  `json:"name"`
	Title           *string `json:"title,omitempty"`
	Duties          string  `json:"duties,omitempty"`
	Persona         string  `json:"persona,omitempty"`
	AvatarIcon      *string `json:"avatarIcon,omitempty"`
	AvatarCharacter *string `json:"avatarCharacter,omitempty"`
	By              string  `json:"by,omitempty"`
}

// CreateBot 建一个专职 Bot 并确保它的主线（M44：REST 与 create_bot 同一入口）。主线建不出来（如协调宿主不可用）不算
// 失败：mainID 为空，第一次来料或主人打开时再建。
func (s *Service) CreateBot(ctx context.Context, p bots.CreateParams) (created bots.Created, mainID string, err error) {
	created, err = s.bots.Create(ctx, p)
	if err != nil {
		return bots.Created{}, "", err
	}
	if t, err := s.EnsureMain(ctx, created.Bot.ID); err != nil {
		slog.Warn("coord: 新 Bot 的主线暂时建不出来，稍后按需再建", "bot", created.Bot.ID, "err", err)
	} else {
		mainID = t.ID
	}
	return created, mainID, nil
}

func (s *Service) toolCreateBot(ctx context.Context, c toolCtx, b db.Bot) (any, error) {
	var a createBotArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	a.Name, a.Duties, a.Persona, a.By = strings.TrimSpace(a.Name), strings.TrimSpace(a.Duties), strings.TrimSpace(a.Persona), b.ID
	switch {
	case a.Name == "":
		return nil, errf(CodeInvalid, "name is required")
	case a.Duties == "":
		return nil, errf(CodeInvalid, "duties is required: describe its role and responsibilities")
	}
	if _, err := s.bots.Normalize(ctx, identity.Profile{Name: &a.Name, Title: a.Title, Duties: a.Duties, Persona: a.Persona, AvatarIcon: a.AvatarIcon, AvatarCharacter: a.AvatarCharacter}); err != nil {
		return nil, botErr(err)
	}
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	if !c.OwnerTurn {
		title := ""
		if a.Title != nil && *a.Title != "" {
			title = " (" + *a.Title + ")"
		}
		return s.requestConfirm(ctx, c, confirmReq{
			Action: ToolCreateBot, Target: a.Name, TargetLabel: a.Name,
			Title:   fmt.Sprintf("Let the assistant create a bot named %q?", a.Name),
			Summary: createBotSummary(a, title, s.st.OwnerEnglish(ctx)),
			Args:    a,
			Card: &confirmCard{Kind: cardCreateBot, Object: a.Name, Reason: reasonUnattended,
				Facts: append(append(fact("title", derefStr(a.Title)), fact("duties", truncRunes(a.Duties, 1500))...), fact("persona", truncRunes(a.Persona, 1500))...)},
		})
	}
	out, err := s.execCreateBot(ctx, a)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, true, ToolCreateBot, "", "", "Created bot "+a.Name, err)
	if err != nil {
		return nil, botErr(err)
	}
	return out, nil
}

// createBotSummary 是 create_bot 确认卡的正文：工作内容与 persona（有才列）各截到 1500 字。
func createBotSummary(a createBotArgs, title string, en bool) string {
	s := fmt.Sprintf("助手想新建一个专职 Bot %s%s，有自己的主对话、备忘、技能和记忆。", a.Name, title)
	job, persona := "\n\n工作内容：\n\n", "\n\npersona：\n\n"
	if en {
		s = fmt.Sprintf("The assistant wants to create a specialist bot %s%s with its own main conversation, notes, skills and memory.", a.Name, title)
		job, persona = "\n\nIts job:\n\n", "\n\nIts persona:\n\n"
	}
	if a.Duties != "" {
		s += job + truncRunes(a.Duties, 1500)
	}
	if a.Persona != "" {
		s += persona + truncRunes(a.Persona, 1500)
	}
	return s
}

// execCreateBot 建 Bot（created_by = bot:<发起者>）并确保主线，返回工具结果。
func (s *Service) execCreateBot(ctx context.Context, a createBotArgs) (map[string]any, error) {
	if a.By == "" {
		return nil, errf(CodeInvalid, "missing creator")
	}
	created, mainID, err := s.CreateBot(ctx, bots.CreateParams{
		Name: &a.Name, Title: a.Title, Duties: a.Duties, Persona: a.Persona, AvatarIcon: a.AvatarIcon, AvatarCharacter: a.AvatarCharacter, CreatedBy: bots.CreatedByBot(a.By),
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": true, "botId": created.Bot.ID, "name": a.Name,
		"note": "It has its own main conversation, notes, skills and memory. You cannot talk to it directly: tell the owner it is ready."}
	if mainID != "" {
		out["mainThreadId"] = mainID
	}
	if created.Crowded() {
		out["warning"] = fmt.Sprintf("The owner now has %d specialist bots, more than the suggested %d. Suggest archiving the ones no longer used.", created.Active, bots.MaxSpecialBots)
	}
	return out, nil
}

// confirmCreateBot 是 create_bot 的确认执行函数。
func (s *Service) confirmCreateBot(ctx context.Context, _ db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	var a createBotArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	out, err := s.execCreateBot(ctx, a)
	if err != nil {
		return "", botErr(err)
	}
	return jsonText(out), nil
}

// archiveBotArgs 是 archive_bot 确认卡存的执行参数（By = 发起的 Bot：执行时再核对一次是它建的）。
type archiveBotArgs struct {
	BotID string `json:"botId"`
	By    string `json:"by"`
}

func (s *Service) toolArchiveBot(ctx context.Context, c toolCtx, b db.Bot) (any, error) {
	var a archiveBotArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	a.BotID, a.By = strings.TrimSpace(a.BotID), b.ID
	target, err := s.ownBot(ctx, a)
	if err != nil {
		return nil, err
	}
	if target.ArchivedAt != nil {
		return map[string]any{"ok": true, "botId": target.ID, "note": "It is already archived."}, nil
	}
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	name := botName(target)
	if !c.OwnerTurn {
		summary := fmt.Sprintf("助手想归档它建的专职 Bot %s。它的主对话会归档，定时会暂停；可以在设置里恢复。", name)
		if s.st.OwnerEnglish(ctx) {
			summary = fmt.Sprintf("The assistant wants to archive the specialist bot %s it created. Its main conversation is archived and its schedules pause; you can restore it in Settings.", name)
		}
		return s.requestConfirm(ctx, c, confirmReq{
			Action: ToolArchiveBot, Target: target.ID, TargetLabel: name,
			Title:   fmt.Sprintf("Let the assistant archive the bot %q?", name),
			Summary: summary,
			Args:    a,
			Card: &confirmCard{Kind: cardArchiveBot, Object: name, Reason: reasonUnattended,
				Facts: []confirmFact{{Key: "note", Value: "Its main conversation is archived and its schedules pause; you can restore it in Settings.", Code: ToolArchiveBot}}},
		})
	}
	err = s.execArchiveBot(ctx, a)
	s.audit(ctx, threads.KindAssistant, c.ThreadID, true, ToolArchiveBot, "", "", "Archived bot "+name, err)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "botId": target.ID, "note": "Archived. The owner can restore it in Settings."}, nil
}

// ownBot 返回 a.By 建的 Bot a.BotID：不存在 → not_found；不是它建的 → forbidden。
func (s *Service) ownBot(ctx context.Context, a archiveBotArgs) (db.Bot, error) {
	if a.BotID == "" {
		return db.Bot{}, errf(CodeInvalid, "botId is required")
	}
	target, err := s.bots.Get(ctx, a.BotID)
	if err != nil {
		return db.Bot{}, botErr(err)
	}
	if target.CreatedBy != bots.CreatedByBot(a.By) {
		return db.Bot{}, errf(CodeForbidden, "you can only archive bots you created; ask the owner to archive this one in Settings")
	}
	return target, nil
}

func (s *Service) execArchiveBot(ctx context.Context, a archiveBotArgs) error {
	target, err := s.ownBot(ctx, a)
	if err != nil {
		return err
	}
	_, err = s.bots.Archive(ctx, target.ID)
	return botErr(err)
}

// confirmArchiveBot 是 archive_bot 的确认执行函数。
func (s *Service) confirmArchiveBot(ctx context.Context, _ db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	var a archiveBotArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	return "", s.execArchiveBot(ctx, a)
}
