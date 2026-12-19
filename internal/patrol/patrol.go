// Package patrol 是 M49 的巡视：按规则从 Bot 负责的那摊事（它派出的线程、关联的 PR、它的定时、它的事项）里算出值得主人
// 看一眼的候选，生成建议卡（bot_suggestions）。不调模型、不占研究员，也不受后台研究总开关管：零成本，代码决定去重键，措辞用模板。
//
// 文本的信任边界：title 与 ask 只由代码拼出（id、编号、`owner/repo#n`、短 sha），「开始」时 ask 投进 Bot 主线；PR 标题、
// 作者、线程与事项标题、定时名与错误文本来自外部或模型，只进 why（截断、脱敏、只做展示），不进任何提示词。
// kind = bot 的建议（Bot 用 suggest_action 自己提的）三段文字都由模型写，按外部文本处理（截断、脱敏），主人在卡片上看得到
// 全文后才点「开始」。
//
// 包只依赖 store、apigen、ids，不引用 coord / threads，保持为叶子包；「开始」写主线收件后经 Config.Started 让 coord 排投递。
package patrol

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 巡视的固定值。
const (
	// Every 是同一个 Bot 两轮巡视的间隔；tickEvery 是 Run 循环检查到期的间隔。
	Every     = 30 * time.Minute
	tickEvery = time.Minute
	// OpenTTL 是 open 建议的寿命；DismissTTL 内被拒的同键不再提；KeepTTL 是已开始与已过期的保留期，期间已开始的与满
	// OpenTTL 才过期的同键也不再提（条件消失或巡视关掉而过期的不挡：条件回来、巡视重开时照常再提）。
	OpenTTL    = 3 * 24 * time.Hour
	DismissTTL = 30 * 24 * time.Hour
	KeepTTL    = 14 * 24 * time.Hour
	// MaxOpen 是每个 Bot 同时 open 的建议上限；maxRecent 是 Get 返回的近期建议条数。
	MaxOpen   = 5
	maxRecent = 20
	// stuckAfter：working 的线程这么久没有新消息算卡住；readyAfter：PR 已绿这么久没合并；scheduleWindow：只看这段时间内的定时失败；
	// itemStaleAfter：在做的事项这么久没有动静（且没有活着的线程）。
	stuckAfter     = 24 * time.Hour
	readyAfter     = 24 * time.Hour
	scheduleWindow = 7 * 24 * time.Hour
	itemStaleAfter = 3 * 24 * time.Hour
	// 卡片文本的长度上限（rune）。
	titleMax = 80
	whyMax   = 400
	askMax   = 2000
	// MaxBotOpen 是 Bot 自己提的建议同时 open 的上限（不占 MaxOpen）；DefaultSuggestDaily 是它每 24 小时新建的默认上限，
	// MaxSuggestDaily 是主人能设的最大值。
	MaxBotOpen          = 3
	DefaultSuggestDaily = 3
	MaxSuggestDaily     = 20
)

// InboxKind 是「开始」写进 assistant_inbox 的 kind（coord 的 flushBotInbox 按它渲染首行）。
const InboxKind = "suggestion"

// primaryID 是主 Bot 的 id（同 bots.PrimaryID；不引用 bots 包，免得叶子包往上依赖）。收件的 bot_id 对主 Bot 写 NULL。
const primaryID = "bot_primary"

// 错误码。
const (
	CodeNotFound = "not_found"
	CodeResolved = "suggestion_resolved"
	CodeOff      = "patrol_off"
	CodeArchived = "bot_archived"
	CodeLimit    = "suggestion_limit"
	CodeBlocked  = "suggestion_blocked"
	CodeInvalid  = "invalid"
)

// Error 是巡视的业务错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Config 是服务的配置。
type Config struct {
	// Now 缺省 time.Now。
	Now func() time.Time
	// Redact 给 why 里的外部文本脱敏；nil = 只截断。
	Redact func(ctx context.Context, text string) (string, int)
	// Changed 在 open 建议有增减时调用（server 接 attention.changed）；nil = 不通知。
	Changed func()
	// Started 在「开始」写进主线收件之后调用（coord 给这个 Bot 排一次投递）；nil = 只等 coord 的定期重试。
	Started func(botID string)
}

// Service 是巡视服务。mu 串行化各轮巡视（Run 循环与「现在看一眼」），open 建议的上限与去重才不被并发打穿。
type Service struct {
	cfg Config
	st  *store.Store
	mu  sync.Mutex
}

// New 创建服务。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st}
}

// Candidate 是一条候选：Key 是去重键（含版本，如 PR 的 head sha、线程进入该状态的时刻），其余是卡片内容。
type Candidate struct {
	Key, Kind           string
	Title, Why, Ask     string
	Link                string
	ThreadID, ProjectID string
}

// source 为一个 Bot 算一类候选。
type source func(s *Service, ctx context.Context, botID string, now time.Time) ([]Candidate, error)

// sources 是全部候选来源。
var sources = []source{(*Service).pullCandidates, (*Service).threadCandidates, (*Service).scheduleCandidates, (*Service).itemCandidates}

// kindRank 是候选的优先级（越小越先占用 MaxOpen 的名额）。
var kindRank = map[string]int{
	string(apigen.SuggestionCIFailed):       0,
	string(apigen.SuggestionThreadError):    1,
	string(apigen.SuggestionScheduleFailed): 2,
	string(apigen.SuggestionThreadStuck):    3,
	string(apigen.SuggestionItemStale):      4,
	string(apigen.SuggestionPRReady):        5,
}

// Run 每分钟一轮：清理过期与超出保留期的建议，再给到期的 Bot 跑巡视。阻塞到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick 是一轮维护：过期超过 OpenTTL 的 open 建议、删除超出保留期的；巡视关着、没有范围或已归档的 Bot 的 open 建议一并
// 过期（条件已不成立）；其余距上轮满 Every 的 Bot 跑一轮。open 建议有增减时通知一次。
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now()
	changed := s.sweep(ctx, now)
	rows, err := s.st.Q.ListPatrolBots(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("patrol: 读取 Bot 失败", "err", err)
		}
		return
	}
	for _, b := range rows {
		if ctx.Err() != nil {
			return
		}
		st := botState{
			ID: b.ID, IsPrimary: b.IsPrimary, Patrol: b.Patrol, ArchivedAt: b.ArchivedAt, LastRunAt: b.LastRunAt,
			SuggestDaily: b.SuggestDaily,
		}
		scope, err := s.scopeOf(ctx, b.ID)
		if err != nil {
			slog.Warn("patrol: 读取巡视范围失败", "bot", b.ID, "err", err)
			continue
		}
		if !st.on() || st.ArchivedAt != nil || scopeEmpty(scope) {
			if s.expireBot(ctx, b.ID, now, st.ArchivedAt != nil) {
				changed = true
			}
			continue
		}
		if b.LastRunAt != nil && now.Sub(time.UnixMilli(*b.LastRunAt)) < Every {
			continue
		}
		c, err := s.runBot(ctx, b.ID, now)
		if err != nil {
			slog.Warn("patrol: 巡视失败", "bot", b.ID, "err", err)
		}
		changed = changed || c
	}
	if changed {
		s.changed()
	}
}

// botState 是开关判断所需的 Bot 字段。
type botState struct {
	ID         string
	IsPrimary  int64
	Patrol     *int64
	ArchivedAt *int64
	LastRunAt  *int64
	// SuggestDaily 是 Bot 自己提建议每 24 小时的上限；nil = 默认。
	SuggestDaily *int64
}

// daily 是生效的 Bot 自提建议每日上限。
func (b botState) daily() int {
	if b.SuggestDaily != nil {
		return int(*b.SuggestDaily)
	}
	return DefaultSuggestDaily
}

// def 是这个 Bot 的默认开关：专职 Bot 开、主 Bot 关（主 Bot 已有后台研究的内部关联与 MCP 检查，视角重叠）。
func (b botState) def() bool { return b.IsPrimary == 0 }

// on 是生效的开关：主人设过就按设的，否则按默认。
func (b botState) on() bool {
	if b.Patrol != nil {
		return *b.Patrol == 1
	}
	return b.def()
}

func scopeEmpty(sc apigen.BotPatrolScope) bool {
	return sc.Threads == 0 && sc.Schedules == 0 && sc.Items == 0
}

// scopeOf 返回 Bot 的巡视范围：派出的工作线程、它的定时与没关的事项。
func (s *Service) scopeOf(ctx context.Context, botID string) (apigen.BotPatrolScope, error) {
	r, err := s.st.Q.GetPatrolScope(ctx, botID)
	if err != nil {
		return apigen.BotPatrolScope{}, err
	}
	return apigen.BotPatrolScope{Threads: int(r.Threads), Schedules: int(r.Schedules), Items: int(r.Items)}, nil
}

func (s *Service) changed() {
	if s.cfg.Changed != nil {
		s.cfg.Changed()
	}
}

// sweep 过期超过 OpenTTL 的 open 建议，删除超出保留期的已处理建议；返回是否有 open 建议过期。
func (s *Service) sweep(ctx context.Context, now time.Time) bool {
	ms := now.UnixMilli()
	n, err := s.st.Q.ExpireOldBotSuggestions(ctx, db.ExpireOldBotSuggestionsParams{ResolvedAt: &ms, Before: now.Add(-OpenTTL).UnixMilli()})
	if err != nil && ctx.Err() == nil {
		slog.Warn("patrol: 过期建议失败", "err", err)
	}
	dis, kept := now.Add(-DismissTTL).UnixMilli(), now.Add(-KeepTTL).UnixMilli()
	if _, err := s.st.Q.DeleteOldBotSuggestions(ctx, db.DeleteOldBotSuggestionsParams{DismissedBefore: &dis, KeptBefore: &kept}); err != nil && ctx.Err() == nil {
		slog.Warn("patrol: 清理旧建议失败", "err", err)
	}
	return n > 0
}

// expireBot 过期一个 Bot open 的建议：all 为真（Bot 已归档）连它自己提的一并过期，否则只过期规则生成的；返回是否有。
func (s *Service) expireBot(ctx context.Context, botID string, now time.Time, all bool) bool {
	ms := now.UnixMilli()
	var n int64
	var err error
	if all {
		n, err = s.st.Q.ExpireBotSuggestions(ctx, db.ExpireBotSuggestionsParams{ResolvedAt: &ms, BotID: botID})
	} else {
		n, err = s.st.Q.ExpirePatrolSuggestions(ctx, db.ExpirePatrolSuggestionsParams{ResolvedAt: &ms, BotID: botID})
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("patrol: 过期建议失败", "bot", botID, "err", err)
	}
	return n > 0
}

// runBot 给一个 Bot 跑一轮：算候选；open 建议里超过 OpenTTL 或条件不再成立（不在候选里）的过期；再按优先级补新的，
// 跳过已 open 的同键与保留期内被拒、已开始、满 OpenTTL 过期的同键，直到 MaxOpen。记下本轮时刻。返回 open 建议是否有增减。
// 调用方持 s.mu。
func (s *Service) runBot(ctx context.Context, botID string, now time.Time) (bool, error) {
	cands, err := s.candidates(ctx, botID, now)
	if err != nil {
		return false, err
	}
	want := make(map[string]bool, len(cands))
	for _, c := range cands {
		want[c.Key] = true
	}
	open, err := s.st.Q.ListOpenBotSuggestions(ctx, botID)
	if err != nil {
		return false, err
	}
	ms, cut := now.UnixMilli(), now.Add(-OpenTTL).UnixMilli()
	changed := false
	have := map[string]bool{}
	for _, o := range open {
		// Bot 自己提的与每日回顾的只按寿命过期，不因「不在候选里」过期，也不占 MaxOpen。
		if o.Kind == string(apigen.SuggestionBot) || o.Kind == string(apigen.SuggestionRecap) {
			if o.CreatedAt <= cut {
				n, err := s.st.Q.ExpireBotSuggestion(ctx, db.ExpireBotSuggestionParams{ResolvedAt: &ms, ID: o.ID})
				if err != nil {
					return changed, err
				}
				changed = changed || n > 0
			}
			continue
		}
		if o.CreatedAt <= cut || !want[o.Key] {
			n, err := s.st.Q.ExpireBotSuggestion(ctx, db.ExpireBotSuggestionParams{ResolvedAt: &ms, ID: o.ID})
			if err != nil {
				return changed, err
			}
			changed = changed || n > 0
			continue
		}
		have[o.Key] = true
	}
	dis, kept := now.Add(-DismissTTL).UnixMilli(), now.Add(-KeepTTL).UnixMilli()
	keys, err := s.st.Q.ListBlockedSuggestionKeys(ctx, db.ListBlockedSuggestionKeysParams{
		BotID: botID, DismissedSince: &dis, KeptSince: &kept, OpenTtl: OpenTTL.Milliseconds(),
	})
	if err != nil {
		return changed, err
	}
	blocked := make(map[string]bool, len(keys))
	for _, k := range keys {
		blocked[k] = true
	}
	count := len(have)
	for _, c := range cands {
		if count >= MaxOpen {
			break
		}
		if have[c.Key] || blocked[c.Key] {
			continue
		}
		n, err := s.st.Q.InsertBotSuggestion(ctx, db.InsertBotSuggestionParams{
			ID: ids.New("bsg"), BotID: botID, Key: c.Key, Kind: c.Kind, Title: clip(c.Title, titleMax), Why: s.clean(ctx, c.Why, whyMax),
			Ask: clip(c.Ask, askMax), Link: optional(c.Link), RefThreadID: optional(c.ThreadID), RefProjectID: optional(c.ProjectID),
			CreatedAt: ms,
		})
		if err != nil {
			return changed, err
		}
		if n > 0 {
			have[c.Key] = true
			count++
			changed = true
		}
	}
	if err := s.st.Q.SetBotPatrolRun(ctx, db.SetBotPatrolRunParams{BotID: botID, LastRunAt: &ms}); err != nil {
		return changed, err
	}
	return changed, nil
}

// candidates 汇总各来源的候选，同键只留第一条，按 kindRank 稳定排序。
func (s *Service) candidates(ctx context.Context, botID string, now time.Time) ([]Candidate, error) {
	var out []Candidate
	seen := map[string]bool{}
	for _, src := range sources {
		cs, err := src(s, ctx, botID, now)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			if !seen[c.Key] {
				seen[c.Key] = true
				out = append(out, c)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Candidate) int { return kindRank[a.Kind] - kindRank[b.Kind] })
	return out, nil
}

// repoName 是 GitHub `owner/repo` 的合法字符；不合法时卡片只写 `PR #n`（标题与 ask 只放代码可信的文本）。
var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)

// prRef 返回 PR 的展示引用 `owner/repo#n`。
func prRef(fullName string, number int64) string {
	if repoName.MatchString(fullName) {
		return fmt.Sprintf("%s#%d", fullName, number)
	}
	return fmt.Sprintf("PR #%d", number)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// pullCandidates：派出线程关联的 open PR，CI 失败（同一 head 只提一次）或已绿、非草稿且超过 readyAfter 没更新（没合并）。
func (s *Service) pullCandidates(ctx context.Context, botID string, now time.Time) ([]Candidate, error) {
	rows, err := s.st.Q.ListPatrolPulls(ctx, botID)
	if err != nil {
		return nil, err
	}
	var out []Candidate
	for _, r := range rows {
		ref := prRef(r.RepoFullName, r.Number)
		link := ""
		if strings.HasPrefix(r.HtmlUrl, "https://") {
			link = r.HtmlUrl
		}
		c := Candidate{Link: link, ThreadID: r.ThreadID, ProjectID: deref(r.ProjectID)}
		switch deref(r.Checks) {
		case "failure":
			sha := r.HeadSha
			if r.ChecksSha != nil && *r.ChecksSha != "" {
				sha = *r.ChecksSha
			}
			c.Kind = string(apigen.SuggestionCIFailed)
			c.Key = fmt.Sprintf("pr:%d#%d:ci:%s", r.RepoID, r.Number, sha)
			c.Title = ref + " 的 CI 没过"
			c.Why = fmt.Sprintf("PR「%s」（作者 %s）在提交 %s 上的检查失败了；它来自这个 Bot 派出的线程。", r.Title, r.AuthorLogin, short(sha))
			c.Ask = fmt.Sprintf("巡视发现 %s 的 CI 在提交 %s 上失败了，这个 PR 来自你派出的线程 %s。请查一下失败原因，告诉我打算怎么处理；改代码或重跑之前先等我同意。",
				ref, short(sha), r.ThreadID)
		case "success":
			if r.Draft || now.Sub(time.UnixMilli(r.UpdatedAt)) < readyAfter {
				continue
			}
			c.Kind = string(apigen.SuggestionPRReady)
			c.Key = fmt.Sprintf("pr:%d#%d:ready:%s", r.RepoID, r.Number, r.HeadSha)
			c.Title = ref + " 已绿，超过 1 天没合并"
			c.Why = fmt.Sprintf("PR「%s」（作者 %s）检查全部通过，已经 %s没有更新；它来自这个 Bot 派出的线程。", r.Title, r.AuthorLogin, span(now, r.UpdatedAt))
			c.Ask = fmt.Sprintf("巡视发现 %s 检查已全部通过，但超过 1 天还没合并（来自你派出的线程 %s）。请看看它还差什么（评审、冲突，还是在等我），告诉我下一步；合并之前先问我。",
				ref, r.ThreadID)
		default:
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// threadCandidates：派出的工作线程出错，或一直在 working 却超过 stuckAfter 没有新消息。键带进入该状态的时刻，
// 恢复后再出错是新的一件事。
func (s *Service) threadCandidates(ctx context.Context, botID string, now time.Time) ([]Candidate, error) {
	rows, err := s.st.Q.ListPatrolThreads(ctx, botID)
	if err != nil {
		return nil, err
	}
	var out []Candidate
	for _, r := range rows {
		c := Candidate{ThreadID: r.ID, ProjectID: deref(r.ProjectID)}
		switch r.State {
		case "error":
			c.Kind = string(apigen.SuggestionThreadError)
			c.Key = fmt.Sprintf("thread:%s:error:%d", r.ID, r.StateChangedAt)
			c.Title = "派出的线程出错了"
			c.Why = fmt.Sprintf("线程「%s」%s出错，停在那里没人接手。", r.Title, ago(now, r.StateChangedAt))
			c.Ask = fmt.Sprintf("巡视发现你派出的线程 %s 出错了。请读一下它的情况，告诉我出了什么问题、建议怎么处理；重试或改动之前先等我同意。", r.ID)
		case "working":
			last := r.StateChangedAt
			if r.LastMessageAt != nil && *r.LastMessageAt > last {
				last = *r.LastMessageAt
			}
			if now.Sub(time.UnixMilli(last)) < stuckAfter {
				continue
			}
			c.Kind = string(apigen.SuggestionThreadStuck)
			c.Key = fmt.Sprintf("thread:%s:stuck:%d", r.ID, r.StateChangedAt)
			c.Title = "派出的线程超过 24 小时没有动静"
			c.Why = fmt.Sprintf("线程「%s」一直在 working，但已经 %s没有新消息。", r.Title, span(now, last))
			c.Ask = fmt.Sprintf("巡视发现你派出的线程 %s 一直在 working，但超过 24 小时没有新消息。请看看它是不是卡住了，告诉我情况和建议；停掉或重启之前先等我同意。", r.ID)
		default:
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// itemCandidates：这个 Bot 在做（working / waiting）的事项超过 itemStaleAfter 没有动静，且链接里没有活着的线程
// （provisioning / working / awaiting_input）。键带最近一次动静的时刻，有了新动静后再停滞是新的一件事。
func (s *Service) itemCandidates(ctx context.Context, botID string, now time.Time) ([]Candidate, error) {
	rows, err := s.st.Q.ListPatrolStaleItems(ctx, db.ListPatrolStaleItemsParams{BotID: botID, Before: now.Add(-itemStaleAfter).UnixMilli()})
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(rows))
	for _, r := range rows {
		out = append(out, Candidate{
			Kind: string(apigen.SuggestionItemStale), Key: fmt.Sprintf("item:%s:stale:%d", r.ID, r.LastActivityAt),
			Title: fmt.Sprintf("事项 #%d 超过 3 天没动静", r.Number),
			Why:   fmt.Sprintf("事项「%s」在 %s，已经 %s没有动静，也没有在跑的线程。", r.Title, r.Status, span(now, r.LastActivityAt)),
			Ask: fmt.Sprintf("巡视发现事项 #%d 已经超过 3 天没有动静，也没有在跑的线程。请对照它的完成标准看看现在卡在哪，告诉我下一步打算；派新线程或关闭它之前先等我同意。",
				r.Number),
			Link: fmt.Sprintf("/items/%d", r.Number),
		})
	}
	return out, nil
}

// scheduleCandidates：这个 Bot 的定时最近一次跑完的运行失败了（scheduleWindow 之内）。键带运行 id，下一次成功即条件消失。
func (s *Service) scheduleCandidates(ctx context.Context, botID string, now time.Time) ([]Candidate, error) {
	rows, err := s.st.Q.ListPatrolFailedSchedules(ctx, db.ListPatrolFailedSchedulesParams{BotID: botID, Since: now.Add(-scheduleWindow).UnixMilli()})
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(rows))
	for _, r := range rows {
		why := fmt.Sprintf("定时「%s」最近一次运行（%s）失败了。", r.Name, ago(now, r.StartedAt))
		if e := strings.TrimSpace(deref(r.Error)); e != "" {
			why = fmt.Sprintf("定时「%s」最近一次运行（%s）失败了：%s", r.Name, ago(now, r.StartedAt), e)
		}
		out = append(out, Candidate{
			Kind: string(apigen.SuggestionScheduleFailed), Key: fmt.Sprintf("schedule:%s:run:%s", r.ID, r.RunID),
			Title: "定时最近一次运行失败", Why: why,
			Ask:      fmt.Sprintf("巡视发现你的定时 %s 最近一次运行（%s）失败了。请查一下原因，告诉我要不要调整；改定时之前先等我同意。", r.ID, r.RunID),
			ThreadID: deref(r.RunThreadID), ProjectID: deref(r.ProjectID),
		})
	}
	return out, nil
}

// ago 把时刻写成「N 小时前」「N 天前」。
func ago(now time.Time, ms int64) string {
	if now.Sub(time.UnixMilli(ms)) < time.Hour {
		return "刚刚"
	}
	return span(now, ms) + "前"
}

// span 把距今的时长写成「N 小时」「N 天」（不足 1 小时按 1 小时）。
func span(now time.Time, ms int64) string {
	d := now.Sub(time.UnixMilli(ms))
	if d < 48*time.Hour {
		return fmt.Sprintf("%d 小时", max(1, int(d/time.Hour)))
	}
	return fmt.Sprintf("%d 天", int(d/(24*time.Hour)))
}

// clean 截断并脱敏 why（含外部文本）：先脱敏再截断，截断不会切开要遮的片段。
func (s *Service) clean(ctx context.Context, text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if s.cfg.Redact != nil {
		text, _ = s.cfg.Redact(ctx, text)
	}
	return clip(text, n)
}

// clip 按 rune 截断到 n，超出时末尾为「…」。
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func optional(s string) *string {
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

// ---- REST ----

// bot 读一个 Bot 的巡视行；不存在 → not_found。
func (s *Service) bot(ctx context.Context, botID string) (botState, error) {
	r, err := s.st.Q.GetBotPatrol(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return botState{}, errf(CodeNotFound, "no bot %q", botID)
	}
	if err != nil {
		return botState{}, err
	}
	return botState{
		ID: r.ID, IsPrimary: r.IsPrimary, Patrol: r.Patrol, ArchivedAt: r.ArchivedAt, LastRunAt: r.LastRunAt,
		SuggestDaily: r.SuggestDaily,
	}, nil
}

// Get 返回 Bot 的巡视状态（`GET bots/{id}/patrol`）。
func (s *Service) Get(ctx context.Context, botID string) (apigen.BotPatrol, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	return s.view(ctx, b)
}

// view 拼出巡视状态：下一轮 = 上轮 + Every（还没跑过 = 现在；关着、没有范围或已归档时省略）。
func (s *Service) view(ctx context.Context, b botState) (apigen.BotPatrol, error) {
	scope, err := s.scopeOf(ctx, b.ID)
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	out := apigen.BotPatrol{
		On: b.on(), Default: b.def(), LastRunAt: b.LastRunAt, Scope: scope, Recent: []apigen.BotSuggestion{},
		SuggestDaily: b.daily(), SuggestDailyDefault: DefaultSuggestDaily,
	}
	if b.Patrol != nil {
		custom := true
		out.Custom = &custom
	}
	out.NextAt = s.nextAt(b, scope)
	rows, err := s.st.Q.ListRecentBotSuggestions(ctx, db.ListRecentBotSuggestionsParams{BotID: b.ID, Lim: maxRecent})
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	for _, r := range rows {
		out.Recent = append(out.Recent, ToAPI(r))
	}
	return out, nil
}

// nextAt 是下一轮巡视的时刻：开着、未归档且范围非空时为 max(现在, 上轮 + Every)，否则 nil（不会再跑）。
func (s *Service) nextAt(b botState, scope apigen.BotPatrolScope) *int64 {
	if !b.on() || b.ArchivedAt != nil || scopeEmpty(scope) {
		return nil
	}
	next := s.cfg.Now().UnixMilli()
	if b.LastRunAt != nil {
		next = max(next, time.UnixMilli(*b.LastRunAt).Add(Every).UnixMilli())
	}
	return &next
}

// Jobs 返回每个未归档 Bot 的巡视作业概况（M55 系统后台作业总览）。只读；巡视不落库每轮的结果，故没有 lastStatus。
func (s *Service) Jobs(ctx context.Context) ([]apigen.SystemJob, error) {
	rows, err := s.st.Q.ListPatrolBots(ctx)
	if err != nil {
		return nil, err
	}
	out := []apigen.SystemJob{}
	for _, r := range rows {
		if r.ArchivedAt != nil {
			continue
		}
		b := botState{
			ID: r.ID, IsPrimary: r.IsPrimary, Patrol: r.Patrol, ArchivedAt: r.ArchivedAt, LastRunAt: r.LastRunAt,
			SuggestDaily: r.SuggestDaily,
		}
		scope, err := s.scopeOf(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		next := s.nextAt(b, scope)
		out = append(out, apigen.SystemJob{
			ID: "patrol:" + r.ID, Kind: apigen.SystemJobPatrol, BotID: new(r.ID), Enabled: next != nil,
			EverySeconds: new(int(Every.Seconds())), LastRunAt: r.LastRunAt, NextRunAt: next,
		})
	}
	return out, nil
}

// ToAPI 把一行建议转成接口形状；open 的带过期时刻。
func ToAPI(r db.BotSuggestion) apigen.BotSuggestion {
	out := apigen.BotSuggestion{
		ID: r.ID, BotID: r.BotID, Kind: apigen.BotSuggestionKind(r.Kind), Title: r.Title, Why: r.Why, Ask: r.Ask, Link: r.Link,
		ThreadID: r.RefThreadID, ProjectID: r.RefProjectID, Status: apigen.BotSuggestionStatus(r.Status), CreatedAt: r.CreatedAt,
		ResolvedAt: r.ResolvedAt,
	}
	if r.Status == string(apigen.SuggestionOpen) {
		exp := ExpiresAt(r.CreatedAt)
		out.ExpiresAt = &exp
	}
	return out
}

// ExpiresAt 是建在 createdAt 的建议过期的时刻（毫秒）。
func ExpiresAt(createdAt int64) int64 { return createdAt + OpenTTL.Milliseconds() }

// Set 开关 Bot 的巡视（`PUT bots/{id}/patrol`）：on 为 nil 回到默认。关掉时它开着的建议一并过期；打开后由下一次 Tick 跑。
func (s *Service) Set(ctx context.Context, botID string, on *bool) (apigen.BotPatrol, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	if b.ArchivedAt != nil {
		return apigen.BotPatrol{}, errf(CodeArchived, "bot %q is archived", botID)
	}
	b.Patrol = nil
	if on != nil {
		v := int64(0)
		if *on {
			v = 1
		}
		b.Patrol = &v
	}
	if _, err := s.st.Q.SetBotPatrol(ctx, db.SetBotPatrolParams{Patrol: b.Patrol, ID: botID}); err != nil {
		return apigen.BotPatrol{}, err
	}
	if !b.on() {
		s.mu.Lock()
		expired := s.expireBot(ctx, botID, s.cfg.Now(), false)
		s.mu.Unlock()
		if expired {
			s.changed()
		}
	}
	return s.view(ctx, b)
}

// SetSuggestDaily 设 Bot 自己提建议每 24 小时的新建上限（`PUT bots/{id}/patrol/suggest-limit`）：daily 为 nil 回到默认，
// 0 = 不许提。不改已有的建议。
func (s *Service) SetSuggestDaily(ctx context.Context, botID string, daily *int) (apigen.BotPatrol, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	if b.ArchivedAt != nil {
		return apigen.BotPatrol{}, errf(CodeArchived, "bot %q is archived", botID)
	}
	b.SuggestDaily = nil
	if daily != nil {
		if *daily < 0 || *daily > MaxSuggestDaily {
			return apigen.BotPatrol{}, errf(CodeInvalid, "daily must be between 0 and %d", MaxSuggestDaily)
		}
		v := int64(*daily)
		b.SuggestDaily = &v
	}
	if _, err := s.st.Q.SetBotSuggestDaily(ctx, db.SetBotSuggestDailyParams{SuggestDaily: b.SuggestDaily, ID: botID}); err != nil {
		return apigen.BotPatrol{}, err
	}
	return s.view(ctx, b)
}

// Proposal 是 Bot 自己提的一条建议（kind = bot）。
type Proposal struct{ Title, Why, Ask, Link string }

// itemLink 是站内事项或线程链接。
var itemLink = regexp.MustCompile(`^/items/[0-9]+$|^/t/T-[0-9a-f-]{36}$`)

// MaxRecapSuggestions 是一次每日回顾至多写出的建议卡数（M54：与 Bot 自提的额度分开）。
const MaxRecapSuggestions = 3

// RecapProposal 是每日回顾里的一条下一步（kind = recap）。ThreadID 非空时记为建议关联的线程。
type RecapProposal struct{ Title, Why, Ask, Link, ThreadID string }

// ProposeRecap 写出一次每日回顾的建议卡（M54）：先让这个 Bot 之前回顾留下、仍 open 的 recap 建议过期（新回顾取代旧的），
// 再按顺序写入至多 MaxRecapSuggestions 条。返回与 ps 同下标的建议 id：没有 ask、保留期内处理过的同键（30 天内不要过、
// 14 天内开始过）或超出条数的为空串。文字同 Propose 截断并脱敏；已归档 → bot_archived。不占 MaxOpen，也不计入
// suggest_action 的每日上限。
func (s *Service) ProposeRecap(ctx context.Context, botID string, ps []RecapProposal) ([]string, error) {
	s.mu.Lock()
	out, err := s.proposeRecap(ctx, botID, ps)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.changed()
	return out, nil
}

func (s *Service) proposeRecap(ctx context.Context, botID string, ps []RecapProposal) ([]string, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return nil, err
	}
	if b.ArchivedAt != nil {
		return nil, errf(CodeArchived, "bot %q is archived", botID)
	}
	now := s.cfg.Now()
	ms := now.UnixMilli()
	if _, err := s.st.Q.ExpireRecapSuggestions(ctx, db.ExpireRecapSuggestionsParams{ResolvedAt: &ms, BotID: botID}); err != nil {
		return nil, err
	}
	dis, kept := now.Add(-DismissTTL).UnixMilli(), now.Add(-KeepTTL).UnixMilli()
	keys, err := s.st.Q.ListBlockedSuggestionKeys(ctx, db.ListBlockedSuggestionKeysParams{
		BotID: botID, DismissedSince: &dis, KeptSince: &kept, OpenTtl: OpenTTL.Milliseconds(),
	})
	if err != nil {
		return nil, err
	}
	out := make([]string, len(ps))
	made := 0
	for i, p := range ps {
		if made >= MaxRecapSuggestions {
			break
		}
		title, why := s.clean(ctx, p.Title, titleMax), s.clean(ctx, p.Why, whyMax)
		ask := strings.TrimSpace(p.Ask)
		if s.cfg.Redact != nil {
			ask, _ = s.cfg.Redact(ctx, ask)
		}
		ask = clip(ask, askMax)
		if title == "" || ask == "" {
			continue
		}
		link := strings.TrimSpace(p.Link)
		if link != "" && !validLink(link) {
			link = ""
		}
		sum := sha256.Sum256([]byte(strings.ToLower(title)))
		key := "recap:" + hex.EncodeToString(sum[:8])
		if slices.Contains(keys, key) {
			continue
		}
		id := ids.New("bsg")
		n, err := s.st.Q.InsertBotSuggestion(ctx, db.InsertBotSuggestionParams{
			ID: id, BotID: botID, Key: key, Kind: string(apigen.SuggestionRecap), Title: title, Why: why, Ask: ask,
			Link: optional(link), RefThreadID: optional(p.ThreadID), CreatedAt: ms,
		})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue // 同一次回顾里重复的标题
		}
		out[i] = id
		made++
	}
	return out, nil
}

// validLink 报告建议的链接是否可用：站内事项或线程，或 https 地址。
func validLink(link string) bool {
	if itemLink.MatchString(link) {
		return true
	}
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// Propose 记下 Bot 自己提的一条建议（宿主工具 suggest_action）：三段文字截断并脱敏；去重键由标题（不分大小写）算出。
// 每 24 小时最多 daily 条、同时最多 MaxBotOpen 条 open → suggestion_limit；保留期内处理过的同键或已 open 的同键 →
// suggestion_blocked。与巡视开关无关；已归档 → bot_archived。
func (s *Service) Propose(ctx context.Context, botID string, p Proposal) (apigen.BotSuggestion, error) {
	s.mu.Lock()
	id, err := s.propose(ctx, botID, p)
	s.mu.Unlock()
	if err != nil {
		return apigen.BotSuggestion{}, err
	}
	s.changed()
	row, err := s.st.Q.GetBotSuggestion(ctx, id)
	if err != nil {
		return apigen.BotSuggestion{}, err
	}
	return ToAPI(row), nil
}

// propose 是 Propose 持 s.mu 的部分，返回新建议的 id。
func (s *Service) propose(ctx context.Context, botID string, p Proposal) (string, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return "", err
	}
	if b.ArchivedAt != nil {
		return "", errf(CodeArchived, "bot %q is archived", botID)
	}
	title, why := s.clean(ctx, p.Title, titleMax), s.clean(ctx, p.Why, whyMax)
	ask := strings.TrimSpace(p.Ask)
	if s.cfg.Redact != nil {
		ask, _ = s.cfg.Redact(ctx, ask)
	}
	ask = clip(ask, askMax)
	if title == "" || ask == "" {
		return "", errf(CodeInvalid, "title and ask are required")
	}
	link := strings.TrimSpace(p.Link)
	if link != "" && !validLink(link) {
		return "", errf(CodeInvalid, "link must be /items/<n>, /t/<threadId> or an https URL")
	}
	sum := sha256.Sum256([]byte(strings.ToLower(title)))
	key := "bot:" + hex.EncodeToString(sum[:8])
	daily := b.daily()
	if daily == 0 {
		return "", errf(CodeLimit, "suggestions are turned off for this bot")
	}
	now := s.cfg.Now()
	n, err := s.st.Q.CountBotAuthoredSuggestions(ctx, db.CountBotAuthoredSuggestionsParams{
		BotID: botID, Since: now.Add(-24 * time.Hour).UnixMilli(),
	})
	if err != nil {
		return "", err
	}
	if n >= int64(daily) {
		return "", errf(CodeLimit, "daily limit of %d suggestions reached; tell the owner directly if it cannot wait", daily)
	}
	n, err = s.st.Q.CountOpenBotAuthoredSuggestions(ctx, botID)
	if err != nil {
		return "", err
	}
	if n >= MaxBotOpen {
		return "", errf(CodeLimit, "%d suggestions are already waiting for the owner; add no more until one is handled", MaxBotOpen)
	}
	dis, kept := now.Add(-DismissTTL).UnixMilli(), now.Add(-KeepTTL).UnixMilli()
	keys, err := s.st.Q.ListBlockedSuggestionKeys(ctx, db.ListBlockedSuggestionKeysParams{
		BotID: botID, DismissedSince: &dis, KeptSince: &kept, OpenTtl: OpenTTL.Milliseconds(),
	})
	if err != nil {
		return "", err
	}
	if slices.Contains(keys, key) {
		return "", errf(CodeBlocked, "the owner already handled this suggestion recently; do not raise it again")
	}
	id := ids.New("bsg")
	n, err = s.st.Q.InsertBotSuggestion(ctx, db.InsertBotSuggestionParams{
		ID: id, BotID: botID, Key: key, Kind: string(apigen.SuggestionBot), Title: title, Why: why, Ask: ask,
		Link: optional(link), CreatedAt: now.UnixMilli(),
	})
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", errf(CodeBlocked, "this suggestion is already open")
	}
	return id, nil
}

// RunNow 立即给 Bot 跑一轮（`POST bots/{id}/patrol/run`，「现在看一眼」）：巡视关着 → patrol_off；已归档 → bot_archived。
// 没有范围时照常跑（候选为空，open 的建议过期）。
func (s *Service) RunNow(ctx context.Context, botID string) (apigen.BotPatrol, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	if b.ArchivedAt != nil {
		return apigen.BotPatrol{}, errf(CodeArchived, "bot %q is archived", botID)
	}
	if !b.on() {
		return apigen.BotPatrol{}, errf(CodeOff, "patrol is off for bot %q", botID)
	}
	s.mu.Lock()
	now := s.cfg.Now()
	changed, err := s.runBot(ctx, botID, now)
	s.mu.Unlock()
	if changed {
		s.changed()
	}
	if err != nil {
		return apigen.BotPatrol{}, err
	}
	ms := now.UnixMilli()
	b.LastRunAt = &ms
	return s.view(ctx, b)
}

// Start 开始一条建议（`POST bots/{id}/suggestions/{sid}/start`）：open → accepted（只能一次），同一事务里把 ask 写进这个
// Bot 的主线收件（kind = suggestion），之后经 Started 排投递。投递时首行是 `[Oryn suggestion · started by owner]`，
// 它是自动消息，不算主人原话。
func (s *Service) Start(ctx context.Context, botID, sid string) (apigen.BotSuggestion, error) {
	return s.resolve(ctx, botID, sid, apigen.SuggestionAccepted)
}

// Dismiss 不要一条建议（`POST bots/{id}/suggestions/{sid}/dismiss`）：open → dismissed（只能一次），同键 DismissTTL 内不再提。
func (s *Service) Dismiss(ctx context.Context, botID, sid string) (apigen.BotSuggestion, error) {
	return s.resolve(ctx, botID, sid, apigen.SuggestionDismissed)
}

// resolve 把 open 的建议转成 to：不存在或不属于这个 Bot → not_found；已处理或已满 OpenTTL → suggestion_resolved；
// Bot 已归档 → bot_archived。to = accepted 时同一事务写主线收件。
func (s *Service) resolve(ctx context.Context, botID, sid string, to apigen.BotSuggestionStatus) (apigen.BotSuggestion, error) {
	b, err := s.bot(ctx, botID)
	if err != nil {
		return apigen.BotSuggestion{}, err
	}
	if b.ArchivedAt != nil {
		return apigen.BotSuggestion{}, errf(CodeArchived, "bot %q is archived", botID)
	}
	now := s.cfg.Now()
	ms := now.UnixMilli()
	var row db.BotSuggestion
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		r, err := q.GetBotSuggestion(ctx, sid)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && r.BotID != botID) {
			return errf(CodeNotFound, "no suggestion %q for bot %q", sid, botID)
		}
		if err != nil {
			return err
		}
		n, err := q.ResolveBotSuggestion(ctx, db.ResolveBotSuggestionParams{
			Status: string(to), ResolvedAt: &ms, ID: sid, BotID: botID, CreatedAfter: now.Add(-OpenTTL).UnixMilli(),
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return errf(CodeResolved, "suggestion %q is no longer open", sid)
		}
		r.Status, r.ResolvedAt = string(to), &ms
		row = r
		if to != apigen.SuggestionAccepted {
			return nil
		}
		p := db.InsertAssistantInboxParams{
			ID: ids.New("inb"), Kind: InboxKind, SourceID: r.ID, SourceName: r.Title, ThreadID: deref(r.RefThreadID),
			Outcome: "started", Body: r.Ask, CreatedAt: ms,
		}
		if botID != primaryID {
			p.BotID = &r.BotID
		}
		return q.InsertAssistantInbox(ctx, p)
	})
	if err != nil {
		return apigen.BotSuggestion{}, err
	}
	if to == apigen.SuggestionAccepted && s.cfg.Started != nil {
		s.cfg.Started(botID)
	}
	s.changed()
	return ToAPI(row), nil
}
