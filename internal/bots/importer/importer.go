package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Coordinator 是导入用到的协调服务能力（*coord.Service 满足）：建 Bot 并确保主线，Bot 的技能、备忘变了之后刷新它的对话。
type Coordinator interface {
	CreateBot(ctx context.Context, p bots.CreateParams) (bots.Created, string, error)
	OnBotChanged(ctx context.Context, botID string)
}

// BotMemory 是专职 Bot 的私有记忆（*ownermem.Service 满足）。
type BotMemory interface {
	Available(ctx context.Context) bool
	WriteBotJournal(ctx context.Context, shortID, threadID, text string) (string, error)
	BotJournalEntries(ctx context.Context, shortID string, limit int) ([]string, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Store *store.Store
	Bots  *bots.Service
	// Schedules 为 nil 时例程不导入（报告里写明），导出不带例程。
	Schedules *schedule.Service
	// Coord 为 nil 时直接经 Bots 建 Bot（不确保主线、不刷新对话）。
	Coord Coordinator
	// Memory 为 nil 时记忆不可用：导入时报告里写明未导入，导出带记忆时报错。
	Memory BotMemory
	// Changed 在导入改动了 Bot 之后调用（广播 bots.changed）；nil = 不通知。
	Changed func()
	Now     func() time.Time
}

// Service 预览、导入与导出 Bot 包。同一来源同时只能有一次导入（进程内互斥）。
type Service struct {
	cfg  Config
	mu   sync.Mutex
	busy map[string]bool
}

// New 构造 Service。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, busy: map[string]bool{}}
}

// 预览里每个 Bot 的状态。
const (
	StatusNew          = string(apigen.BotImportNew)
	StatusImported     = string(apigen.BotImportImported)
	StatusNameConflict = string(apigen.BotImportNameConflict)
)

// ErrBusy：同一来源正在导入。
var ErrBusy = &Error{Status: http.StatusConflict, Code: "import_in_progress", Message: "这个来源的 Bot 正在导入，请稍后再试"}

// errMemoryUnavailable：导出带记忆，但记忆不可用（与 ownermem 的 bot_memory_unavailable 同码）。
var errMemoryUnavailable = &Error{Status: http.StatusConflict, Code: "bot_memory_unavailable",
	Message: "Bot 私有记忆不可用：记忆未启用或尚未配置 Hindsight"}

// ledger 是台账 digests 列的内容：导入过的技能、例程、记忆的摘要（含主人后来删掉的）。
type ledger struct {
	Skills   []string `json:"skills,omitempty"`
	Routines []string `json:"routines,omitempty"`
	Memory   []string `json:"memory,omitempty"`
}

func parseLedger(s string) ledger {
	var l ledger
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		slog.Warn("importer: 台账摘要不是有效 JSON，按空处理", "err", err)
	}
	return l
}

func add(list *[]string, key string) {
	if !slices.Contains(*list, key) {
		*list = append(*list, key)
	}
}

// target 是一个 Bot 在当前库里的去向。
type target struct {
	status string
	// bot 是合并目标（imported）或同名的现有 Bot（name_conflict）。
	bot *db.Bot
	// generation 是写台账时用的代数；seen 是合并目标已导入过的摘要（新建时为空）。
	generation int64
	seen       ledger
	warning    string
}

// resolve 判断一个 Bot 的去向：台账指向未归档的 Bot → 合并；台账指向的 Bot 已归档或不见了 → 代数 + 1 新建；
// 否则与未归档的 Bot（含主 Bot）同名（忽略大小写）→ 冲突；其余新建。
func (s *Service) resolve(ctx context.Context, b Bot, active []db.Bot) (target, error) {
	t := target{status: StatusNew, generation: 1}
	row, err := s.cfg.Store.Q.GetBotImport(ctx, b.Key)
	switch {
	case err == nil:
		cur, err := s.cfg.Bots.Get(ctx, row.BotID)
		if err != nil && !errors.Is(err, bots.ErrNotFound) {
			return target{}, err
		}
		if err == nil && cur.ArchivedAt == nil {
			return target{status: StatusImported, bot: &cur, generation: row.Generation, seen: parseLedger(row.Digests)}, nil
		}
		t.generation = row.Generation + 1
		t.warning = "之前从这个来源导入的 Bot 已归档，将新建一个（第 " + strconv.FormatInt(t.generation, 10) + " 代）"
	case !errors.Is(err, sql.ErrNoRows):
		return target{}, err
	}
	if i := slices.IndexFunc(active, func(o db.Bot) bool { return sameName(o, b.Name) }); i >= 0 {
		t.status, t.bot = StatusNameConflict, &active[i]
	}
	return t, nil
}

func sameName(b db.Bot, name string) bool {
	return b.Name != nil && strings.EqualFold(strings.TrimSpace(*b.Name), name)
}

// Preview 归一化包并判断每个 Bot 的去向；不写库。
func (s *Service) Preview(ctx context.Context, raw []byte) (apigen.BotImportPreview, error) {
	p, err := Normalize(raw, s.cfg.Now())
	if err != nil {
		return apigen.BotImportPreview{}, err
	}
	active, err := s.cfg.Bots.List(ctx, false)
	if err != nil {
		return apigen.BotImportPreview{}, err
	}
	out := apigen.BotImportPreview{Bots: make([]apigen.BotImportPreviewBot, 0, len(p.Bots)), Warnings: p.Warnings, Source: source(p)}
	for _, b := range p.Bots {
		t, err := s.resolve(ctx, b, active)
		if err != nil {
			return apigen.BotImportPreview{}, err
		}
		pb := apigen.BotImportPreviewBot{
			Key: b.Key, Status: apigen.BotImportPreviewBotStatus(t.status), Name: b.Name, Title: opt(b.Title), Duties: opt(b.Duties), Persona: b.Persona,
			AvatarIcon: opt(b.AvatarIcon), Notes: opt(b.Notes), MemoryCount: len(b.Memory), Secrets: secretsAPI(b.Secrets),
			Skills: make([]apigen.BotImportSkill, 0, len(b.Skills)), Routines: make([]apigen.BotImportRoutine, 0, len(b.Routines)),
			Warnings: b.Warnings, Onboarding: b.Onboarding.API(),
		}
		if t.bot != nil {
			pb.ExistingBotID = &t.bot.ID
		}
		if t.warning != "" {
			pb.Warnings = append(pb.Warnings, t.warning)
		}
		for _, sk := range b.Skills {
			pb.Skills = append(pb.Skills, apigen.BotImportSkill{Key: sk.Key, Name: sk.Name, Description: sk.Description,
				Content: sk.Content, Imported: slices.Contains(t.seen.Skills, sk.Key)})
		}
		for _, r := range b.Routines {
			pb.Routines = append(pb.Routines, apigen.BotImportRoutine{Key: r.Key, Name: r.Name, Prompt: r.Prompt,
				Kind: apigen.BotImportRoutineKind(r.Kind), Cron: opt(r.Cron), Every: opt(r.Every), Timezone: r.Timezone,
				Description: opt(r.Description), Imported: slices.Contains(t.seen.Routines, r.Key)})
		}
		out.Bots = append(out.Bots, pb)
	}
	return out, nil
}

// acquire 占住一组来源键；任何一个正在导入 → ErrBusy。返回释放函数。
func (s *Service) acquire(keys []string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		if s.busy[k] {
			return nil, ErrBusy
		}
	}
	for _, k := range keys {
		s.busy[k] = true
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, k := range keys {
			delete(s.busy, k)
		}
	}, nil
}

// Import 重新归一化包并按选择写入，返回导入报告。选择里没列出或 include 为假的 Bot 不导入。
// 每个 Bot 的写入顺序：Bot → 技能 → 例程（暂停）→ 记忆 → 备忘；台账在建好 Bot 后先记一次，最后补齐摘要。
func (s *Service) Import(ctx context.Context, raw []byte, sel apigen.BotImportSelection) (apigen.BotImportReport, error) {
	p, err := Normalize(raw, s.cfg.Now())
	if err != nil {
		return apigen.BotImportReport{}, err
	}
	rep := apigen.BotImportReport{Bots: make([]apigen.BotImportReportBot, 0, len(p.Bots)), Warnings: p.Warnings}
	var keys []string
	for _, k := range sortedSelKeys(sel) {
		if !slices.ContainsFunc(p.Bots, func(b Bot) bool { return b.Key == k }) {
			rep.Warnings = append(rep.Warnings, "选择里的「"+k+"」不在包里，已忽略")
		} else if sel.Bots[k].Include {
			keys = append(keys, k)
		}
	}
	release, err := s.acquire(keys)
	if err != nil {
		return apigen.BotImportReport{}, err
	}
	defer release()
	active, err := s.cfg.Bots.List(ctx, false)
	if err != nil {
		return apigen.BotImportReport{}, err
	}
	var touched []string
	for _, b := range p.Bots {
		bs, ok := sel.Bots[b.Key]
		if !ok || !bs.Include {
			rep.Bots = append(rep.Bots, skippedBot(b, "未选择导入"))
			continue
		}
		rb, created, err := s.importBot(ctx, b, bs, active)
		// 新建了 Bot 或写了技能时才刷新：只补了例程 / 记忆的合并不必重启它的对话
		if rb.BotID != nil && (created != nil || len(rb.SkillsWritten) > 0) {
			touched = append(touched, *rb.BotID)
		}
		if created != nil {
			active = append(active, *created)
		}
		if err != nil {
			s.notify(ctx, touched)
			return apigen.BotImportReport{}, err
		}
		rep.Bots = append(rep.Bots, rb)
	}
	s.notify(ctx, touched)
	return rep, nil
}

func sortedSelKeys(sel apigen.BotImportSelection) []string {
	keys := make([]string, 0, len(sel.Bots))
	for k := range sel.Bots {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// notify 在导入改动了 Bot 之后广播 bots.changed，并让这些 Bot 的对话在静止后刷新提示词与技能。
func (s *Service) notify(ctx context.Context, botIDs []string) {
	if len(botIDs) == 0 {
		return
	}
	if s.cfg.Changed != nil {
		s.cfg.Changed()
	}
	if s.cfg.Coord != nil {
		for _, id := range botIDs {
			s.cfg.Coord.OnBotChanged(context.WithoutCancel(ctx), id)
		}
	}
}

func skippedBot(b Bot, reason string) apigen.BotImportReportBot {
	rb := newReportBot(b, apigen.BotImportSkippedBot)
	rb.Warnings = append(rb.Warnings, reason)
	return rb
}

func newReportBot(b Bot, outcome apigen.BotImportReportBotOutcome) apigen.BotImportReportBot {
	return apigen.BotImportReportBot{
		Key: b.Key, Name: b.Name, Outcome: outcome, SkillsWritten: []string{}, SkillsSkipped: []apigen.BotImportSkipped{},
		RoutinesCreated: []apigen.BotImportReportRoutine{}, RoutinesSkipped: []apigen.BotImportSkipped{},
		Secrets: secretsAPI(b.Secrets), Warnings: slices.Clone(b.Warnings),
	}
}

// importBot 导入一个 Bot；created 是新建的 Bot（供后续同名判断）。出错时 rb.BotID 仍指向已改动的 Bot。
func (s *Service) importBot(ctx context.Context, b Bot, bs apigen.BotImportBotSelection, active []db.Bot) (rb apigen.BotImportReportBot, created *db.Bot, err error) {
	t, err := s.resolve(ctx, b, active)
	if err != nil {
		return rb, nil, err
	}
	var bot db.Bot
	if t.status == StatusImported {
		bot = *t.bot
		rb = newReportBot(b, apigen.BotImportMerged)
		rb.Name = name(bot)
		if bot.Persona != b.Persona || bot.Duties != b.Duties || deref(bot.Title) != b.Title {
			rb.Warnings = append(rb.Warnings, "合并只补新增的技能、例程与记忆，不改现有的身份与备忘")
		}
	} else {
		rb = newReportBot(b, apigen.BotImportCreated)
		if t.warning != "" {
			rb.Warnings = append(rb.Warnings, t.warning)
		}
		botName := b.Name
		if t.status == StatusNameConflict {
			if bs.Conflict == nil || *bs.Conflict != apigen.BotImportConflictRename {
				return skippedBot(b, "与现有 Bot「"+name(*t.bot)+"」同名，已跳过"), nil, nil
			}
			botName = uniqueName(b.Name, active)
			rb.Name = botName
		}
		if bot, err = s.createBot(ctx, b, botName); err != nil {
			return rb, nil, err
		}
		created = &bot
		t.seen = ledger{}
	}
	rb.BotID, rb.Generation = &bot.ID, new(int(t.generation))
	seen := t.seen
	if err := s.saveLedger(ctx, b.Key, bot.ID, t.generation, seen); err != nil {
		return rb, created, err
	}
	defer func() {
		if lerr := s.saveLedger(context.WithoutCancel(ctx), b.Key, bot.ID, t.generation, seen); lerr != nil && err == nil {
			err = lerr
		}
	}()

	s.importSkills(ctx, bot, b, bs, &seen, &rb)
	s.importRoutines(ctx, bot, b, bs, &seen, &rb)
	s.importMemory(ctx, bot, b, bs, &seen, &rb)
	if b.Notes != "" {
		if created != nil {
			if _, err := s.cfg.Bots.SetNotes(ctx, bot.ID, b.Notes, bots.NotesByImport, ""); err != nil {
				rb.Warnings = append(rb.Warnings, "备忘没有写入："+err.Error())
			}
		}
	}
	return rb, created, nil
}

// createBot 建 Bot；来自内置模板（来源键是某个内置模板的 id:oryn-template:<id>）的带首轮标志（M49），别的导入不带。
func (s *Service) createBot(ctx context.Context, b Bot, botName string) (db.Bot, error) {
	_, fromTemplate := TemplateIDOfKey(b.Key)
	p := bots.CreateParams{Name: &botName, Title: opt(b.Title), Duties: b.Duties, Persona: b.Persona, AvatarIcon: opt(b.AvatarIcon),
		CreatedBy: bots.CreatedByOwner, FirstRun: fromTemplate}
	var c bots.Created
	var err error
	if s.cfg.Coord != nil {
		c, _, err = s.cfg.Coord.CreateBot(ctx, p)
	} else {
		c, err = s.cfg.Bots.Create(ctx, p)
	}
	return c.Bot, err
}

func (s *Service) saveLedger(ctx context.Context, key, botID string, gen int64, l ledger) error {
	d, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return s.cfg.Store.Q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: key, BotID: botID, Generation: gen,
		Digests: string(d), Now: s.cfg.Now().UnixMilli()})
}

// selected 报告 key 是否被选中：list 为 nil = 全选。
func selected(list []string, key string) bool { return list == nil || slices.Contains(list, key) }

// importSkills 写技能：台账里有的（导入过，含主人后来删掉的）跳过；与现行版本相同的不写、只记台账。
func (s *Service) importSkills(ctx context.Context, bot db.Bot, b Bot, bs apigen.BotImportBotSelection, seen *ledger, rb *apigen.BotImportReportBot) {
	for _, sk := range b.Skills {
		skip := func(reason string) {
			rb.SkillsSkipped = append(rb.SkillsSkipped, apigen.BotImportSkipped{Name: sk.Name, Reason: reason})
		}
		switch {
		case slices.Contains(seen.Skills, sk.Key):
			skip("已导入过")
			continue
		case !selected(bs.Skills, sk.Key):
			skip("未选择")
			continue
		}
		cur, err := s.cfg.Bots.SkillVersion(ctx, bot.ID, sk.Name, 0)
		if err == nil && cur.Content == sk.Content && cur.Description == sk.Description {
			add(&seen.Skills, sk.Key)
			skip("与现行版本相同")
			continue
		}
		if _, err := s.cfg.Bots.WriteSkill(ctx, bot.ID, sk.Name, sk.Description, sk.Content, bots.ByOwner); err != nil {
			skip("写入失败：" + err.Error())
			continue
		}
		add(&seen.Skills, sk.Key)
		rb.SkillsWritten = append(rb.SkillsWritten, sk.Name)
	}
}

// maxNameAttempts 是例程重名时加序号的尝试次数。
const maxNameAttempts = 20

// importRoutines 建例程：归这个 Bot、结果交给它主线的 new_thread 定时，一律暂停，不带项目、模型、orb 类型与闸门；
// 台账里有的跳过；重名时名字带序号。
func (s *Service) importRoutines(ctx context.Context, bot db.Bot, b Bot, bs apigen.BotImportBotSelection, seen *ledger, rb *apigen.BotImportReportBot) {
	for _, r := range b.Routines {
		skip := func(reason string) {
			rb.RoutinesSkipped = append(rb.RoutinesSkipped, apigen.BotImportSkipped{Name: r.Name, Reason: reason})
		}
		switch {
		case slices.Contains(seen.Routines, r.Key):
			skip("已导入过")
			continue
		case !selected(bs.Routines, r.Key):
			skip("未选择")
			continue
		case s.cfg.Schedules == nil:
			skip("定时服务不可用")
			continue
		}
		in := schedule.Input{Mode: schedule.ModeNewThread, Kind: r.Kind, Cron: r.Cron, Every: r.Every, Timezone: r.Timezone,
			Prompt: r.Prompt, Enabled: new(false), HandToAssistant: new(true), BotID: &bot.ID}
		var sc apigen.Schedule
		var err error
		for n := 1; n <= maxNameAttempts; n++ {
			in.Name = r.Name
			if n > 1 {
				suffix := " (" + strconv.Itoa(n) + ")"
				in.Name = strings.TrimSpace(clip(r.Name, MaxRoutineNameRunes-utf8.RuneCountInString(suffix))) + suffix
			}
			sc, err = s.cfg.Schedules.Put(ctx, "", in, "user")
			var se *schedule.Error
			if !errors.As(err, &se) || se.Code != schedule.CodeNameTaken {
				break
			}
		}
		if err != nil {
			skip("建定时失败：" + err.Error())
			continue
		}
		add(&seen.Routines, r.Key)
		rb.RoutinesCreated = append(rb.RoutinesCreated, apigen.BotImportReportRoutine{Name: sc.Name, ScheduleID: sc.ID})
	}
}

// importMemory 把记忆写进专职 Bot 的私有记忆（工作日志）；台账里有的跳过。记忆不可用或写入失败时在报告里写明。
func (s *Service) importMemory(ctx context.Context, bot db.Bot, b Bot, bs apigen.BotImportBotSelection, seen *ledger, rb *apigen.BotImportReportBot) {
	if bs.Memory == nil || !*bs.Memory || len(b.Memory) == 0 {
		return
	}
	var todo []Memory
	for _, m := range b.Memory {
		if !slices.Contains(seen.Memory, m.Key) {
			todo = append(todo, m)
		}
	}
	if len(todo) == 0 {
		return
	}
	if bots.IsPrimary(bot) {
		rb.MemoryNote = new("主 Bot 不支持导入记忆")
		return
	}
	if s.cfg.Memory == nil || !s.cfg.Memory.Available(ctx) {
		rb.MemoryNote = new(fmt.Sprintf("记忆不可用（未启用或没有配置 Hindsight），%d 条记忆未导入", len(todo)))
		return
	}
	for i, m := range todo {
		if _, err := s.cfg.Memory.WriteBotJournal(ctx, bots.ShortID(bot), "", stripJournalDate(m.Content)); err != nil {
			rb.MemoryNote = new(fmt.Sprintf("写入记忆失败（%v），%d 条未导入", err, len(todo)-i))
			return
		}
		add(&seen.Memory, m.Key)
		rb.MemoryWritten++
	}
}

// stripJournalDate 去掉导出的日志原文自带的 `[YYYY-MM-DD] ` 前缀（Export 经 BotJournalEntries 带出的就是它）：
// WriteBotJournal 会按导入当天再加一次，不去掉就成了 `[今天] [原日期] 内容`（M49 修双前缀）。去掉后为空时原样返回。
func stripJournalDate(s string) string {
	if len(s) > 13 && s[0] == '[' && s[11] == ']' && s[12] == ' ' && strings.TrimSpace(s[13:]) != "" {
		if _, err := time.Parse(time.DateOnly, s[1:11]); err == nil {
			return s[13:]
		}
	}
	return s
}

// uniqueName 给同名的 Bot 找一个不冲突的名字：`名字 (2)`、`名字 (3)`…，总长不超过 identity.MaxNameRunes。
func uniqueName(base string, active []db.Bot) string {
	for n := 2; ; n++ {
		suffix := " (" + strconv.Itoa(n) + ")"
		cand := strings.TrimSpace(clip(base, identity.MaxNameRunes-utf8.RuneCountInString(suffix))) + suffix
		if !slices.ContainsFunc(active, func(o db.Bot) bool { return sameName(o, cand) }) {
			return cand
		}
	}
}

// Export 把 Bot 导出成 `oryn.bot` v1 包：身份（不含头像图片）、现行技能、归它的定时（cron / every / manual）、备忘；
// withMemory 时带私有记忆的工作日志（主 Bot 没有私有记忆，忽略）。不存在 → bots.ErrNotFound。
func (s *Service) Export(ctx context.Context, botID string, withMemory bool) (apigen.BotPackage, error) {
	b, err := s.cfg.Bots.Get(ctx, botID)
	if err != nil {
		return apigen.BotPackage{}, err
	}
	pb := apigen.BotPackageBot{SourceID: &b.ID, Name: name(b), Title: b.Title, AvatarIcon: b.AvatarIcon}
	if b.Duties != "" {
		pb.Duties = &b.Duties
	}
	if b.Persona != "" {
		pb.Persona = &b.Persona
	}
	skills, err := s.cfg.Bots.Skills(ctx, b.ID)
	if err != nil {
		return apigen.BotPackage{}, err
	}
	for _, sk := range skills {
		pb.Skills = append(pb.Skills, apigen.BotPackageSkill{Name: sk.Name, Description: sk.Description, Content: sk.Content})
	}
	if s.cfg.Schedules != nil {
		list, err := s.cfg.Schedules.List(ctx, schedule.Filter{})
		if err != nil {
			return apigen.BotPackage{}, err
		}
		for _, sc := range list {
			if sc.BotID != b.ID || sc.Kind == apigen.ScheduleKindOnce {
				continue
			}
			pb.Routines = append(pb.Routines, apigen.BotPackageRoutine{Name: sc.Name, Prompt: sc.Prompt, Cron: sc.Cron,
				Every: sc.Every, Timezone: &sc.Timezone})
		}
	}
	notes, err := s.cfg.Bots.Notes(ctx, b.ID)
	if err != nil {
		return apigen.BotPackage{}, err
	}
	pb.Notes = opt(notes.Text)
	if withMemory && !bots.IsPrimary(b) {
		if s.cfg.Memory == nil || !s.cfg.Memory.Available(ctx) {
			return apigen.BotPackage{}, errMemoryUnavailable
		}
		entries, err := s.cfg.Memory.BotJournalEntries(ctx, bots.ShortID(b), MaxMemory)
		if err != nil {
			return apigen.BotPackage{}, err
		}
		for _, e := range entries {
			pb.Memory = append(pb.Memory, apigen.BotPackageMemory{Content: clip(e, MaxMemoryRunes)})
		}
	}
	return apigen.BotPackage{
		Schema: apigen.BotPackageSchemaOrynBot, Version: Version,
		Source: &apigen.BotPackageSource{Product: new("Oryn"), ExportedAt: new(s.cfg.Now().UTC().Format(time.RFC3339))},
		Bots:   []apigen.BotPackageBot{pb},
	}, nil
}

// name 返回 Bot 的显示名；主 Bot 没设名字时为「助手」。
func name(b db.Bot) string {
	if b.Name != nil && *b.Name != "" {
		return *b.Name
	}
	return "助手"
}

func source(p *Package) *apigen.BotPackageSource {
	if p.Product == "" && p.ExportedAt == "" {
		return nil
	}
	return &apigen.BotPackageSource{Product: opt(p.Product), ExportedAt: opt(p.ExportedAt)}
}

func secretsAPI(list []Secret) []apigen.BotPackageSecret {
	out := make([]apigen.BotPackageSecret, 0, len(list))
	for _, s := range list {
		out = append(out, apigen.BotPackageSecret{Name: s.Name, Description: opt(s.Description)})
	}
	return out
}

func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
