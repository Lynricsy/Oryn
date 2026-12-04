package bots

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Bot 自己写的技能（M41）：按版本保存，最新版本即现行；删除写一个空内容的墓碑版。现行技能以 skills/<技能名>/SKILL.md
// 并入协调宿主的 omp-home（SkillFiles），与内置技能同一下发机制。技能名带 Bot 前缀（M44 D4）：主 Bot 为 bot-<name>，
// 专职 Bot 为 b<短 id>-<name>，两套前缀互不匹配，按会话的技能白名单（SkillPattern）做硬隔离。
const (
	// MaxSkillDescriptionRunes / MaxSkillContentBytes 是技能描述与正文的上限。
	MaxSkillDescriptionRunes = 500
	MaxSkillContentBytes     = 64 << 10
	// KeepSkillVersions 是每个技能保留的版本数（含墓碑）。
	KeepSkillVersions = 20
	// SkillDirPrefix 是主 Bot 技能在 omp-home 里的目录前缀，与内置技能（oryn、oryn-docs）区分；专职 Bot 见 SkillName。
	SkillDirPrefix = "skills/bot-"
)

// 技能的写入者（bot_skills.created_by）。
const (
	ByBot   = "bot"   // 主人回合里 Bot 直接写入
	ByOwner = "owner" // 主人批准了确认卡，或在设置里操作
)

var skillName = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

func invalid(msg string) error { return &identity.Error{Code: identity.CodeInvalid, Message: msg} }

// ErrSkillNotFound 表示技能或版本不存在。
var ErrSkillNotFound = errors.New("bots: skill not found")

// ValidSkillName 校验技能名：1–40 个小写字母、数字或连字符。
func ValidSkillName(name string) error {
	if !skillName.MatchString(name) {
		return invalid("skill name must be 1-40 characters of a-z, 0-9 and -")
	}
	return nil
}

// ValidateSkill 校验并规范化一个技能（描述去首尾空白、单行；正文非空、≤64KiB）。
func ValidateSkill(name, description, content string) (string, string, error) {
	if err := ValidSkillName(name); err != nil {
		return "", "", err
	}
	description = strings.TrimSpace(description)
	switch {
	case description == "":
		return "", "", invalid("description is required: say when the skill should be used")
	case utf8.RuneCountInString(description) > MaxSkillDescriptionRunes:
		return "", "", invalid("description exceeds " + strconv.Itoa(MaxSkillDescriptionRunes) + " characters")
	case strings.IndexFunc(description, unicode.IsControl) >= 0:
		return "", "", invalid("description must be one line without control characters")
	}
	if strings.TrimSpace(content) == "" {
		return "", "", invalid("content is required")
	}
	if len(content) > MaxSkillContentBytes {
		return "", "", &identity.Error{Code: identity.CodeTooLarge, Message: "content exceeds 64KiB"}
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return "", "", invalid("content must be UTF-8 text")
	}
	return description, content, nil
}

// WriteSkill 写入技能的新版本（已校验），返回版本号；只保留最近 KeepSkillVersions 版。
func (s *Service) WriteSkill(ctx context.Context, botID, name, description, content, by string) (int64, error) {
	description, content, err := ValidateSkill(name, description, content)
	if err != nil {
		return 0, err
	}
	v, err := s.appendSkill(ctx, botID, name, description, content, by)
	if err == nil {
		s.skillsChanged()
	}
	return v, err
}

// DeleteSkill 给现行技能写一个墓碑版；技能不存在或已删除 → ErrSkillNotFound。
func (s *Service) DeleteSkill(ctx context.Context, botID, name, by string) error {
	if err := ValidSkillName(name); err != nil {
		return err
	}
	cur, err := s.currentSkill(ctx, botID, name)
	if err != nil {
		return err
	}
	if _, err := s.appendSkill(ctx, botID, name, cur.Description, "", by); err != nil {
		return err
	}
	s.skillsChanged()
	return nil
}

func (s *Service) appendSkill(ctx context.Context, botID, name, description, content, by string) (int64, error) {
	var v int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		max, err := q.MaxBotSkillVersion(ctx, db.MaxBotSkillVersionParams{BotID: botID, Name: name})
		if err != nil {
			return err
		}
		v = max + 1
		if err := q.InsertBotSkillVersion(ctx, db.InsertBotSkillVersionParams{
			BotID: botID, Name: name, Version: v, Description: description, Content: content, CreatedBy: by,
			CreatedAt: s.cfg.Now().UnixMilli(),
		}); err != nil {
			return err
		}
		return q.TrimBotSkillVersions(ctx, db.TrimBotSkillVersionsParams{BotID: botID, Name: name, Floor: v - KeepSkillVersions})
	})
	return v, err
}

// currentSkill 返回技能的现行版本；没有或已删除 → ErrSkillNotFound。
func (s *Service) currentSkill(ctx context.Context, botID, name string) (db.BotSkill, error) {
	vs, err := s.st.Q.ListBotSkillVersions(ctx, db.ListBotSkillVersionsParams{BotID: botID, Name: name})
	if err != nil {
		return db.BotSkill{}, err
	}
	if len(vs) == 0 || vs[0].Content == "" {
		return db.BotSkill{}, ErrSkillNotFound
	}
	return vs[0], nil
}

// Skills 返回 Bot 的现行技能（按名字）。
func (s *Service) Skills(ctx context.Context, botID string) ([]db.BotSkill, error) {
	return s.st.Q.ListCurrentBotSkills(ctx, botID)
}

// SkillVersions 返回一个技能的全部保留版本（新的在前，含墓碑）；没有任何版本 → ErrSkillNotFound。
func (s *Service) SkillVersions(ctx context.Context, botID, name string) ([]db.BotSkill, error) {
	vs, err := s.st.Q.ListBotSkillVersions(ctx, db.ListBotSkillVersionsParams{BotID: botID, Name: name})
	if err == nil && len(vs) == 0 {
		err = ErrSkillNotFound
	}
	return vs, err
}

// SkillVersion 返回技能的某一版；version ≤ 0 = 现行版本（已删除 → ErrSkillNotFound）。
func (s *Service) SkillVersion(ctx context.Context, botID, name string, version int64) (db.BotSkill, error) {
	if version <= 0 {
		return s.currentSkill(ctx, botID, name)
	}
	v, err := s.st.Q.GetBotSkillVersion(ctx, db.GetBotSkillVersionParams{BotID: botID, Name: name, Version: version})
	if errors.Is(err, sql.ErrNoRows) {
		return db.BotSkill{}, ErrSkillNotFound
	}
	return v, err
}

// SkillFiles 返回全部未归档 Bot 的现行技能下发到协调宿主的文件：omp-home 相对路径（skills/<技能名>/SKILL.md）→ 内容。
func (s *Service) SkillFiles(ctx context.Context) (map[string][]byte, error) {
	list, err := s.List(ctx, false)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, b := range list {
		skills, err := s.Skills(ctx, b.ID)
		if err != nil {
			return nil, err
		}
		for _, sk := range skills {
			full := SkillName(b, sk.Name)
			files["skills/"+full+"/SKILL.md"] = []byte(SkillMarkdown(full, sk))
		}
	}
	return files, nil
}

// skillPrefix 返回 Bot 技能名的前缀：主 Bot 为 bot-，专职 Bot 为 b<短 id>-。
func skillPrefix(b db.Bot) string {
	if IsPrimary(b) {
		return "bot-"
	}
	return "b" + ShortID(b) + "-"
}

// SkillName 返回 Bot 的技能 name 在 omp 里的全名（即目录名与 frontmatter 的 name，skill://<全名>）。
func SkillName(b db.Bot, name string) string { return skillPrefix(b) + name }

// SkillPattern 返回只匹配这个 Bot 自己技能的 omp --skills glob：主 Bot 为 bot-*，专职 Bot 为 b<短 id>-*。
func SkillPattern(b db.Bot) string { return skillPrefix(b) + "*" }

// SkillMarkdown 生成技能的 SKILL.md：frontmatter 的 name（全名 full，见 SkillName）与 description 用 JSON 字符串
// （合法的 YAML 双引号标量）。
func SkillMarkdown(full string, sk db.BotSkill) string {
	name, _ := json.Marshal(full)
	desc, _ := json.Marshal(sk.Description)
	return "---\nname: " + string(name) + "\ndescription: " + string(desc) + "\n---\n\n" + strings.TrimLeft(sk.Content, "\n")
}

func (s *Service) skillsChanged() {
	if s.cfg.SkillsChanged != nil {
		s.cfg.SkillsChanged()
	}
}

// SetEffort 设置或清除（nil）Bot 自己的思考档位（D5：覆盖设置里的档位）。
func (s *Service) SetEffort(ctx context.Context, botID string, level *string) error {
	return s.st.Q.SetBotEffort(ctx, db.SetBotEffortParams{Effort: level, UpdatedAt: s.cfg.Now().UnixMilli(), ID: botID})
}
