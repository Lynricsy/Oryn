// Package bots 管理 Bot：主 Bot 即全局助手（M41），其余是主人或 Bot 建的专职 Bot（M44）。每个 Bot 有自己的身份、
// 主线备忘、技能与电脑绑定。REST 与全局助手的自管理工具都经这里读写 Bot，写入后通知客户端刷新。
package bots

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

const (
	// PrimaryID / PrimaryShortID 是主 Bot 的 id 与短 id（迁移固定）。
	PrimaryID      = "bot_primary"
	PrimaryShortID = "primary"
	// MaxSpecialBots 是未归档专职 Bot 的提醒线：超过时只提醒、不拦截。
	MaxSpecialBots = 20
	// MaxNotesRunes 是主线备忘的字数上限（Unicode 字符）。
	MaxNotesRunes = 1500

	// 电脑绑定的取值（bots.computer_binding）：共享的助手电脑、不用电脑；其余取值是独立电脑的 orb id。
	ComputerShared = "shared"
	ComputerNone   = "none"

	// CreatedByOwner 是主人建的 Bot 的 created_by；Bot 建的为 CreatedByBot(id)。
	CreatedByOwner = "owner"

	// shortIDAttempts 是短 id 撞车时的重试次数（40 位随机，实际几乎不会撞）。
	shortIDAttempts = 5
)

var (
	// ErrNotFound 表示 Bot 不存在。
	ErrNotFound = errors.New("bots: bot not found")
	// ErrPrimary 表示操作不适用于主 Bot（主 Bot 不能归档、取消归档）。
	ErrPrimary = errors.New("bots: the primary bot cannot be archived")
	// ErrNoBot 表示线程不属于任何 Bot（不是助手对话）。
	ErrNoBot = errors.New("bots: the thread has no bot")

	orbID = regexp.MustCompile(`^orb-[0-9a-z]{26}$`)
)

// CreatedByBot 返回由 Bot botID 建的 Bot 的 created_by。
func CreatedByBot(botID string) string { return "bot:" + botID }

// Config 是 Service 的可选参数。
type Config struct {
	// Now 缺省 time.Now。
	Now func() time.Time
	// IdentityChanged 在 Bot 的身份写入后调用（广播带 botId 的 assistant.identity.changed）；nil = 不通知。
	IdentityChanged func(botID string)
	// CharacterStill 返回角色库里一个角色的静态小头像（data URL）；没有时第二个返回值为假。nil = 只认自带的角色。
	CharacterStill func(ctx context.Context, id string) (string, bool)
	// SkillsChanged 在 Bot botID 的技能写入或删除后调用（让它的对话下次启动时带上新技能）；nil = 不通知。
	SkillsChanged func(botID string)
	// Changed 在 Bot 列表或归档状态变化后调用（新建、归档、取消归档；广播 bots.changed）；nil = 不通知。
	Changed func()
	// OnArchived 在专职 Bot 归档（archived = true）或取消归档后调用，由集成方接上主线归档与定时暂停 / 恢复；
	// 本包只改 bots 行。nil = 不处理。
	OnArchived func(botID string, archived bool)
}

// Service 读写 Bot。
type Service struct {
	cfg Config
	st  *store.Store
	// newShortID 生成专职 Bot 的短 id（测试可替换以制造撞车）。
	newShortID func() string
}

// New 构造 Service。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st, newShortID: NewShortID}
}

// NewShortID 生成专职 Bot 的短 id：8 位小写 base32（[a-z2-7]{8}，40 位随机）。
func NewShortID() string {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return strings.ToLower(base32.StdEncoding.EncodeToString(b[:]))
}

// Primary 返回主 Bot（迁移保证恰有一行）。
func (s *Service) Primary(ctx context.Context) (db.Bot, error) {
	return s.st.Q.GetPrimaryBot(ctx)
}

// Get 返回一个 Bot（含已归档的）；不存在 → ErrNotFound。
func (s *Service) Get(ctx context.Context, id string) (db.Bot, error) {
	b, err := s.st.Q.GetBot(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Bot{}, ErrNotFound
	}
	return b, err
}

// List 返回 Bot：主 Bot 在前，专职 Bot 按创建先后；includeArchived 为假时不含已归档的。
func (s *Service) List(ctx context.Context, includeArchived bool) ([]db.Bot, error) {
	return s.st.Q.ListBots(ctx, includeArchived)
}

// OfThread 返回线程所属的 Bot（threads.bot_id）；线程没有 bot_id（不是助手对话）→ ErrNoBot。
func (s *Service) OfThread(ctx context.Context, threadID string) (db.Bot, error) {
	id, err := s.st.Q.GetThreadBotID(ctx, threadID)
	if err != nil {
		return db.Bot{}, err
	}
	if id == nil {
		return db.Bot{}, ErrNoBot
	}
	return s.Get(ctx, *id)
}

// IsPrimary 报告 b 是否主 Bot。
func IsPrimary(b db.Bot) bool { return b.IsPrimary == 1 }

// ShortID 返回 Bot 的短 id（主 Bot 为 primary）。
func ShortID(b db.Bot) string {
	if b.ShortID != nil {
		return *b.ShortID
	}
	if IsPrimary(b) {
		return PrimaryShortID
	}
	return ""
}

// WithDefaultAvatar 给没设过头像的主 Bot 补上缺省角色（见 identity.Profile.WithDefaultAvatar）；专职 Bot 原样返回。
func WithDefaultAvatar(b db.Bot) db.Bot {
	if IsPrimary(b) {
		p := Profile(b).WithDefaultAvatar()
		b.AvatarImage, b.AvatarCharacter = p.AvatarImage, p.AvatarCharacter
	}
	return b
}

// Profile 返回 Bot 的身份。
func Profile(b db.Bot) identity.Profile {
	return identity.Profile{Name: b.Name, Title: b.Title, Duties: b.Duties, Persona: b.Persona, AvatarIcon: b.AvatarIcon, AvatarImage: b.AvatarImage, AvatarCharacter: b.AvatarCharacter}
}

// CreateParams 是新建专职 Bot 的参数。身份字段的校验同 identity.Profile.Normalize，另外名字必填。
type CreateParams struct {
	Name, Title             *string
	Duties, Persona         string
	AvatarIcon, AvatarImage *string
	AvatarCharacter         *string
	// CreatedBy 是 CreatedByOwner 或 CreatedByBot(id)。
	CreatedBy string
	// FirstRun 为真时新 Bot 带首轮标志（M49）：只有 Web「新建 Bot」与模板创建传真。
	FirstRun bool
}

// Created 是 Create 的结果。
type Created struct {
	Bot db.Bot
	// Active 是建完之后未归档的专职 Bot 数。
	Active int64
}

// Crowded 报告未归档的专职 Bot 是否超过 MaxSpecialBots（只提醒、不拦截）。
func (c Created) Crowded() bool { return c.Active > MaxSpecialBots }

// Create 校验并新建一个专职 Bot（id 为 bot_<ULID>，短 id 撞车时重试），成功后通知 Changed。
func (s *Service) Create(ctx context.Context, p CreateParams) (Created, error) {
	prof, err := identity.Profile{Name: p.Name, Title: p.Title, Duties: p.Duties, Persona: p.Persona, AvatarIcon: p.AvatarIcon, AvatarImage: p.AvatarImage, AvatarCharacter: p.AvatarCharacter}.Normalize(s.still(ctx))
	if err != nil {
		return Created{}, err
	}
	if prof.Name == nil {
		return Created{}, invalid("name is required")
	}
	if p.CreatedBy != CreatedByOwner && (!strings.HasPrefix(p.CreatedBy, "bot:") || len(p.CreatedBy) == len("bot:")) {
		return Created{}, fmt.Errorf("bots: invalid created_by %q", p.CreatedBy)
	}
	now := s.cfg.Now().UnixMilli()
	id := ids.New("bot")
	var firstRun int64
	if p.FirstRun {
		firstRun = 1
	}
	for attempt := 0; ; attempt++ {
		err = s.st.Q.InsertBot(ctx, db.InsertBotParams{
			ID: id, Name: prof.Name, Title: prof.Title, Duties: prof.Duties, Persona: prof.Persona, AvatarIcon: prof.AvatarIcon,
			AvatarImage: prof.AvatarImage, AvatarCharacter: prof.AvatarCharacter, SpeechSince: now, CreatedAt: now, UpdatedAt: now, CreatedBy: p.CreatedBy,
			ComputerBinding: ComputerShared, ShortID: s.newShortID(), FirstRun: firstRun,
		})
		if err == nil {
			break
		}
		if attempt+1 >= shortIDAttempts || !strings.Contains(err.Error(), "UNIQUE constraint failed: bots.short_id") {
			return Created{}, err
		}
	}
	b, err := s.Get(ctx, id)
	if err != nil {
		return Created{}, err
	}
	n, err := s.st.Q.CountActiveSpecialBots(ctx)
	if err != nil {
		return Created{}, err
	}
	s.changed()
	return Created{Bot: b, Active: n}, nil
}

// EndFirstRun 清掉 Bot 的首轮标志（M49），返回是否真的清了（不在首轮 → false）；清了才通知 Changed。
func (s *Service) EndFirstRun(ctx context.Context, id string) (bool, error) {
	n, err := s.st.Q.EndBotFirstRun(ctx, db.EndBotFirstRunParams{ID: id, UpdatedAt: s.cfg.Now().UnixMilli()})
	if err != nil || n == 0 {
		return false, err
	}
	s.changed()
	return true, nil
}

// Archive 归档专职 Bot：主 Bot → ErrPrimary，不存在 → ErrNotFound，已归档时原样返回、不通知。
// 本包只改 bots 行；成功后调用 OnArchived(id, true) 与 Changed。
func (s *Service) Archive(ctx context.Context, id string) (db.Bot, error) {
	return s.setArchived(ctx, id, true)
}

// Unarchive 取消归档专职 Bot，规则同 Archive；成功后调用 OnArchived(id, false) 与 Changed。
func (s *Service) Unarchive(ctx context.Context, id string) (db.Bot, error) {
	return s.setArchived(ctx, id, false)
}

func (s *Service) setArchived(ctx context.Context, id string, archived bool) (db.Bot, error) {
	b, err := s.Get(ctx, id)
	if err != nil {
		return db.Bot{}, err
	}
	if IsPrimary(b) {
		return db.Bot{}, ErrPrimary
	}
	if (b.ArchivedAt != nil) == archived {
		return b, nil
	}
	now := s.cfg.Now().UnixMilli()
	var n int64
	if archived {
		n, err = s.st.Q.ArchiveBot(ctx, db.ArchiveBotParams{ID: id, ArchivedAt: now})
	} else {
		n, err = s.st.Q.UnarchiveBot(ctx, db.UnarchiveBotParams{ID: id, UpdatedAt: now})
	}
	if err != nil {
		return db.Bot{}, err
	}
	if b, err = s.Get(ctx, id); err != nil {
		return db.Bot{}, err
	}
	if n == 0 { // 并发的另一次请求已经改过
		return b, nil
	}
	if s.cfg.OnArchived != nil {
		s.cfg.OnArchived(id, archived)
	}
	s.changed()
	return b, nil
}

// Normalize 校验并规范化身份；角色可以是自带的，也可以是角色库里的。
func (s *Service) Normalize(ctx context.Context, p identity.Profile) (identity.Profile, error) {
	return p.Normalize(s.still(ctx))
}

func (s *Service) still(ctx context.Context) func(string) (string, bool) {
	if s.cfg.CharacterStill == nil {
		return nil
	}
	return func(id string) (string, bool) { return s.cfg.CharacterStill(ctx, id) }
}

// SetIdentity 校验并整体替换 Bot 的身份，返回规范化后的值；不存在 → ErrNotFound。写入后通知 IdentityChanged(id)。
func (s *Service) SetIdentity(ctx context.Context, id string, p identity.Profile) (identity.Profile, error) {
	p, err := s.Normalize(ctx, p)
	if err != nil {
		return identity.Profile{}, err
	}
	b, err := s.Get(ctx, id)
	if err != nil {
		return identity.Profile{}, err
	}
	if !IsPrimary(b) && p.Name == nil {
		return identity.Profile{}, invalid("name is required")
	}
	if IsPrimary(b) {
		p = p.WithoutDefaultAvatar()
	}
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		if p.AvatarIcon != nil || p.AvatarImage != nil {
			// 自己选了头像：之后恢复删掉的角色不再换回来
			if err := q.ForgetWornCharacters(ctx, b.ID); err != nil {
				return err
			}
		}
		return q.UpdateBotIdentity(ctx, db.UpdateBotIdentityParams{
			ID: b.ID, Name: p.Name, Title: p.Title, Duties: p.Duties, Persona: p.Persona, AvatarIcon: p.AvatarIcon, AvatarImage: p.AvatarImage,
			AvatarCharacter: p.AvatarCharacter, UpdatedAt: s.cfg.Now().UnixMilli(),
		})
	}); err != nil {
		return identity.Profile{}, err
	}
	if s.cfg.IdentityChanged != nil {
		s.cfg.IdentityChanged(b.ID)
	}
	return p, nil
}

// SetPrimaryIdentity 校验并整体替换主 Bot 的身份，返回规范化后的值。
func (s *Service) SetPrimaryIdentity(ctx context.Context, p identity.Profile) (identity.Profile, error) {
	b, err := s.Primary(ctx)
	if err != nil {
		return identity.Profile{}, err
	}
	return s.SetIdentity(ctx, b.ID, p)
}

// Notes 是一个 Bot 的主线备忘。
type Notes struct {
	Text string
	// UpdatedAt 是最后改写的时刻（毫秒）；nil = 从未写过。
	UpdatedAt *int64
}

// Notes 返回 Bot 的主线备忘；不存在 → ErrNotFound。
func (s *Service) Notes(ctx context.Context, id string) (Notes, error) {
	row, err := s.st.Q.GetBotNotes(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Notes{}, ErrNotFound
	}
	if err != nil {
		return Notes{}, err
	}
	return Notes{Text: row.MainNotes, UpdatedAt: row.MainNotesUpdatedAt}, nil
}

// NotesBy 是覆盖备忘的一方（bot_notes_versions.actor，M49）。
type NotesBy string

const (
	NotesByOwner   NotesBy = "owner"
	NotesByBot     NotesBy = "bot"
	NotesByImport  NotesBy = "import"
	NotesByRestore NotesBy = "restore"
)

// ErrNotesVersionNotFound 表示备忘旧版不存在或不属于这个 Bot。
var ErrNotesVersionNotFound = errors.New("bots: notes version not found")

// SetNotes 整体改写 Bot 的主线备忘（上限 MaxNotesRunes 字，超出为 identity 的 invalid_request）；不存在 → ErrNotFound。
// M49：同一事务里先把被覆盖的旧文本存为旧版（旧文本非空且与新文本不同时；by 是覆盖它的一方，threadID 是 Bot 的对话，
// 可空），再改写，再修剪到最近 10 版。
func (s *Service) SetNotes(ctx context.Context, id, text string, by NotesBy, threadID string) (Notes, error) {
	if n := utf8.RuneCountInString(text); n > MaxNotesRunes {
		return Notes{}, invalid(fmt.Sprintf("the notes have %d characters; the limit is %d — compress them", n, MaxNotesRunes))
	}
	now := s.cfg.Now().UnixMilli()
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		old, err := q.GetBotNotes(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if old.MainNotes != "" && old.MainNotes != text {
			var thread *string
			if threadID != "" {
				thread = &threadID
			}
			if err := q.InsertBotNotesVersion(ctx, db.InsertBotNotesVersionParams{
				BotID: id, Text: old.MainNotes, NotesUpdatedAt: old.MainNotesUpdatedAt, SavedAt: now, Actor: string(by), ThreadID: thread,
			}); err != nil {
				return err
			}
			if err := q.PruneBotNotesVersions(ctx, id); err != nil {
				return err
			}
		}
		n, err := q.SetBotNotes(ctx, db.SetBotNotesParams{ID: id, MainNotes: text, MainNotesUpdatedAt: now})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return Notes{}, err
	}
	return Notes{Text: text, UpdatedAt: &now}, nil
}

// NotesVersions 返回 Bot 备忘的旧版（新的在前，至多 10 版）；Bot 不存在 → ErrNotFound。
func (s *Service) NotesVersions(ctx context.Context, id string) ([]db.BotNotesVersion, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	return s.st.Q.ListBotNotesVersions(ctx, id)
}

// RestoreNotes 把备忘恢复成一个旧版：经 SetNotes（by = restore），当前文本也存为旧版，所以恢复可以再撤。
// 旧版不存在或不属于这个 Bot → ErrNotesVersionNotFound。
func (s *Service) RestoreNotes(ctx context.Context, id string, versionID int64) (Notes, error) {
	v, err := s.st.Q.GetBotNotesVersion(ctx, db.GetBotNotesVersionParams{ID: versionID, BotID: id})
	if errors.Is(err, sql.ErrNoRows) {
		if _, gerr := s.Get(ctx, id); gerr != nil {
			return Notes{}, gerr
		}
		return Notes{}, ErrNotesVersionNotFound
	}
	if err != nil {
		return Notes{}, err
	}
	return s.SetNotes(ctx, id, v.Text, NotesByRestore, "")
}

// ValidComputerBinding 校验电脑绑定的格式：shared、none 或 orb id（orb-<26 位小写 ULID>）；不查 orb 是否存在。
func ValidComputerBinding(binding string) error {
	if binding == ComputerShared || binding == ComputerNone || orbID.MatchString(binding) {
		return nil
	}
	return invalid("computer binding must be shared, none or an orb id")
}

// SetComputerBinding 设置 Bot 的电脑绑定（只校验格式）；不存在 → ErrNotFound。
func (s *Service) SetComputerBinding(ctx context.Context, id, binding string) error {
	if err := ValidComputerBinding(binding); err != nil {
		return err
	}
	n, err := s.st.Q.SetBotComputerBinding(ctx, db.SetBotComputerBindingParams{ID: id, ComputerBinding: binding, UpdatedAt: s.cfg.Now().UnixMilli()})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) changed() {
	if s.cfg.Changed != nil {
		s.cfg.Changed()
	}
}

// Speech 返回线程的发言口径（transcript.Speech）：主线以所属 Bot 的 speech_since（没有 bot_id 的主线按主 Bot）与
// 已落库的主线消息构造，其它线程为 nil。
func Speech(ctx context.Context, q *db.Queries, t db.Thread) (*transcript.Speech, error) {
	if t.Main != 1 {
		return nil, nil
	}
	var b db.Bot
	var err error
	if t.BotID != nil {
		b, err = q.GetBot(ctx, *t.BotID)
	} else {
		b, err = q.GetPrimaryBot(ctx)
	}
	if err != nil {
		return nil, err
	}
	rows, err := q.ListMainSpeech(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	sp := &transcript.Speech{Since: b.SpeechSince, Said: map[string]string{}, Anchors: map[string]string{}}
	for _, r := range rows {
		switch {
		case r.Source == "tool" && r.ToolCallID != nil:
			sp.Said[*r.ToolCallID] = r.Text
		case r.Source == "fallback" && r.AnchorEntryID != nil:
			sp.Anchors[*r.AnchorEntryID] = r.Text
		}
	}
	return sp, nil
}
