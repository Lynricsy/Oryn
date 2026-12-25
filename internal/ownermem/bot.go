package ownermem

// bot.go：专职 Bot 的私有记忆（M44 方案 6）。每个专职 Bot 一个 bank `oryn-bot-<短 id>`，首次写入时惰性创建；
// 只存 Bot 用工具写的工作日志（不抽取转录、不经 owner_memory_explicit），每条一个 document `journal:<日期>:<ULID>`。
// 主 Bot（短 id primary）没有私有 bank：它的私有记忆就是主人记忆。每日整理（主题、画像）只碰 `oryn-owner`，不覆盖这里。
// 私有记忆只要求 M16 记忆可用（已启用且已配置），不看助手记忆开关：它是 Bot 自己的笔记，不是关于主人的记忆。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/memory"
)

const (
	// PrimaryShortID 是主 Bot 的短 id；它没有私有 bank。
	PrimaryShortID = "primary"
	// BotBankPrefix 是专职 Bot 私有 bank 的前缀。
	BotBankPrefix = "oryn-bot-"
	// BotRecallTokens 是专职 Bot 对话合并检索时每个 bank 的召回预算（主人记忆与私有记忆各取一半）。
	BotRecallTokens = recallTokens / 2
	// BotJournalLimit、BotJournalChars 是注入「你的近期工作日志」的条数与字数上限。
	BotJournalLimit = 5
	BotJournalChars = 1500
	// maxJournalRunes 是一条工作日志的长度上限。
	maxJournalRunes = 2000
	tagBotJournal   = "src:bot-journal"
	journalDocPfx   = "journal:"
	// botJournalSource 是私有记忆召回结果的出处。
	botJournalSource = "这个 Bot 的工作日志（私有记忆，不是关于主人的事实）"
)

// botRetainMission、botReflectMission 是私有 bank 的口径：职责与工作日志，不是关于主人的事实。
const (
	botRetainMission = `这个记忆库是 Oryn 一个专职 Bot 的私有记忆，只记录这个 Bot 的职责与工作日志：它做了什么、得出的结论、踩过的坑、` +
		`待跟进的事项、与职责相关的约定。输入是这个 Bot 自己写的带日期的日志条目。
这里不是关于主人的记忆：不要把日志内容写成"主人是 / 主人决定 / 主人偏好"一类关于主人的事实；关于主人的信息由另一个记忆库负责。
写法：每条事实自成一体，指代词换成具体名称；时间敏感的状态（"打算""正在""已完成"）带上日志的日期；不记录账号、邮箱、密钥、令牌。`
	botReflectMission = `你在为 Oryn 的一个专职 Bot 整理它自己的职责与工作日志。只依据记忆库里的日志；新的状态覆盖旧的状态并带日期；` +
		`这里的内容不是关于主人的事实，不要写成主人的属性。用%s。`
)

var botShortIDRe = regexp.MustCompile(`^[a-z2-7]{8}$`)

var (
	// ErrBotMemoryUnavailable：M16 记忆未启用或没有配置 Hindsight，私有记忆不可用。
	ErrBotMemoryUnavailable = &Error{Status: http.StatusConflict, Code: "bot_memory_unavailable",
		Message: "Bot 私有记忆不可用：记忆未启用或尚未配置 Hindsight"}
	// ErrPrimaryBotNoBank：主 Bot 没有私有 bank，它的私有记忆就是主人记忆（remember 用 scope=owner）。
	ErrPrimaryBotNoBank = &Error{Status: http.StatusBadRequest, Code: "primary_bot_no_private_memory",
		Message: "主 Bot 没有私有记忆：它的私有记忆就是主人记忆，请用 scope=owner"}
)

// BotBankID 是专职 Bot 的私有 bank `oryn-bot-<短 id>`；主 Bot（primary）与不合法的短 id 返回空串，表示没有私有 bank。
func BotBankID(shortID string) string {
	if !botShortIDRe.MatchString(shortID) {
		return ""
	}
	return BotBankPrefix + shortID
}

// botBankConfig 是私有 bank 的配置：不做 observation 整理（日志按原样召回），Hindsight 自带重排关闭（与主人记忆一致）。
func botBankConfig(lang string) map[string]any {
	return map[string]any{
		"retain_mission":      botRetainMission,
		"reflect_mission":     fmt.Sprintf(botReflectMission, lang),
		"enable_observations": false,
		"enable_reranking":    false,
	}
}

// botBankHandle 返回专职 Bot 私有 bank 的句柄（不保证 bank 已创建）。
func (s *Service) botBankHandle(ctx context.Context, shortID string) (*memory.Bank, error) {
	if shortID == PrimaryShortID {
		return nil, ErrPrimaryBotNoBank
	}
	id := BotBankID(shortID)
	if id == "" {
		return nil, errInvalid("Bot 短 id 不合法：" + shortID)
	}
	if !s.Available(ctx) {
		return nil, ErrBotMemoryUnavailable
	}
	b, err := s.cfg.Memory.Bank(ctx, id)
	if errors.Is(err, memory.ErrNotConfigured) {
		return nil, ErrBotMemoryUnavailable
	}
	return b, err
}

// ensureBotBank 惰性创建私有 bank 并写入配置；同一进程里每个 bank 每种输出语言只做一次（按 bank 分别缓存，不影响 `oryn-owner`）。
func (s *Service) ensureBotBank(ctx context.Context, b *memory.Bank) error {
	lang, err := s.cfg.Memory.Language(ctx)
	if err != nil {
		return err
	}
	s.botMu.Lock()
	defer s.botMu.Unlock()
	if s.botBanks[b.ID()] == lang.Label {
		return nil
	}
	if err := b.Ensure(ctx, botBankConfig(lang.Label)); err != nil {
		return upstream("配置 bank "+b.ID(), err)
	}
	if s.botBanks == nil {
		s.botBanks = map[string]string{}
	}
	s.botBanks[b.ID()] = lang.Label
	return nil
}

// WriteBotJournal 把一条带日期的工作日志写进专职 Bot 的私有 bank（首次写入时建 bank），返回 document id
// `journal:<YYYY-MM-DD>:<ULID>`。threadID 是写日志的对话（可空），记在 metadata 里供追溯。
// 内容去首尾空白后不能为空、不超过 2000 字；写入前脱敏。
func (s *Service) WriteBotJournal(ctx context.Context, shortID, threadID, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > maxJournalRunes {
		return "", errInvalid("日志内容不能为空，且不超过 2000 字")
	}
	b, err := s.botBankHandle(ctx, shortID)
	if err != nil {
		return "", err
	}
	if err := s.ensureBotBank(ctx, b); err != nil {
		return "", err
	}
	at := s.cfg.Now()
	day := at.Format(time.DateOnly)
	docID := journalDocPfx + day + ":" + ids.New("bj")
	md := map[string]string{"bot": shortID}
	if threadID != "" {
		md["thread_id"] = threadID
	}
	item := retainItem{RetainItem: RetainItem{
		Content: "[" + day + "] " + s.redact(ctx)(text), Timestamp: at.UTC().Format(time.RFC3339),
		Context: "Bot 工作日志", Metadata: md, DocumentID: docID, Tags: []string{tagBotJournal},
	}, UpdateMode: "replace"}
	if err := b.Call(ctx, http.MethodPost, "/memories", map[string]any{"items": []retainItem{item}, "async": true}, nil); err != nil {
		return "", upstream("写入工作日志", err)
	}
	return docID, nil
}

// RecallBot 只在专职 Bot 的私有 bank 召回（budget 是召回的 token 预算，≤0 时取 BotRecallTokens），按召回顺序给出，
// 每条的 Source 标明出自这个 Bot 的工作日志。bank 还没建（从未写过）时返回空结果。
func (s *Service) RecallBot(ctx context.Context, shortID, query string, budget int) ([]RecallHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errInvalid("query 不能为空")
	}
	if budget <= 0 {
		budget = BotRecallTokens
	}
	b, err := s.botBankHandle(ctx, shortID)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Results []hsFact `json:"results"`
	}
	if err := b.Call(ctx, http.MethodPost, "/memories/recall", map[string]any{
		"query": query, "types": []string{"world", "experience"}, "max_tokens": budget, "budget": "mid",
	}, &resp); err != nil {
		if hsStatus(err) == http.StatusNotFound {
			return []RecallHit{}, nil
		}
		return nil, upstream("召回工作日志", err)
	}
	out := make([]RecallHit, 0, len(resp.Results))
	for _, f := range resp.Results {
		h := RecallHit{Text: f.Text, Type: f.kind(), Source: botJournalSource}
		if t := f.meta("thread_id"); t != "" {
			h.Source += "，记于对话 " + t
		}
		if f.MentionedAt != nil {
			h.When = *f.MentionedAt
		}
		out = append(out, h)
	}
	return out, nil
}

// RecentBotJournal 给出私有 bank 最近 limit 条工作日志（≤0 时取 BotJournalLimit），按时间先后每条一行 `- [日期] 内容`，
// 总长不超过 maxChars 字（≤0 时取 BotJournalChars）：放不下时丢掉较旧的，最新一条单独超长时截断。
// 没有日志时返回空串；不含段标题，由调用方加「你的近期工作日志」。
func (s *Service) RecentBotJournal(ctx context.Context, shortID string, limit, maxChars int) (string, error) {
	if limit <= 0 {
		limit = BotJournalLimit
	}
	if maxChars <= 0 {
		maxChars = BotJournalChars
	}
	b, err := s.botBankHandle(ctx, shortID)
	if err != nil {
		return "", err
	}
	var lines []string
	used := 0
	err = eachBotJournal(ctx, b, limit, func(text string) bool {
		line := "- " + text
		n := utf8.RuneCountInString(line)
		if len(lines) > 0 {
			n++ // 换行
		}
		if used+n > maxChars {
			if len(lines) == 0 {
				lines = append(lines, truncate(line, maxChars-1))
			}
			return false
		}
		lines = append(lines, line)
		used += n
		return true
	})
	if err != nil {
		return "", err
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n"), nil
}

// BotJournalEntries 给出私有 bank 最近 limit 条工作日志的原文（`[日期] 内容`），按时间先后；bank 还没建时为空（M47 导出用）。
func (s *Service) BotJournalEntries(ctx context.Context, shortID string, limit int) ([]string, error) {
	b, err := s.botBankHandle(ctx, shortID)
	if err != nil {
		return nil, err
	}
	var out []string
	if err := eachBotJournal(ctx, b, limit, func(text string) bool {
		out = append(out, text)
		return true
	}); err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}

// eachBotJournal 按更新时间倒序（最新在前）逐条读出最多 limit 条工作日志的原文（去首尾空白、非空），交给 yield；
// yield 返回假时停下。bank 还没建时什么也不做。
func eachBotJournal(ctx context.Context, b *memory.Bank, limit int, yield func(text string) bool) error {
	q := url.Values{"tags": {tagBotJournal}, "tags_match": {"any_strict"}, "offset": {"0"}, "limit": {strconv.Itoa(limit)}}
	var list struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := b.Call(ctx, http.MethodGet, "/documents?"+q.Encode(), nil, &list); err != nil {
		if hsStatus(err) == http.StatusNotFound {
			return nil
		}
		return upstream("列出工作日志", err)
	}
	// 列表不含原文，逐条读取；列出之后被删掉的略去
	n := 0
	for _, d := range list.Items {
		if n == limit {
			break
		}
		var doc struct {
			OriginalText string `json:"original_text"`
		}
		if err := b.Call(ctx, http.MethodGet, "/documents/"+url.PathEscape(d.ID), nil, &doc); err != nil {
			if hsStatus(err) == http.StatusNotFound {
				continue
			}
			return upstream("读取工作日志", err)
		}
		text := strings.TrimSpace(doc.OriginalText)
		if text == "" {
			continue
		}
		n++
		if !yield(text) {
			return nil
		}
	}
	return nil
}

const (
	// maxJournalPage 是日志列表每页的上限（每条要再读一次原文）。
	maxJournalPage = 20
)

// BotJournalList 分页列出专职 Bot 的工作日志（新的在前，每页至多 20 条）。列表接口不含原文，逐条读取；
// 列出之后被删掉的略去。bank 还没建时为空。
func (s *Service) BotJournalList(ctx context.Context, shortID string, offset, limit int) (apigen.BotJournalList, error) {
	out := apigen.BotJournalList{Items: []apigen.BotJournalEntry{}}
	if limit <= 0 || limit > maxJournalPage {
		limit = maxJournalPage
	}
	offset = max(offset, 0)
	b, err := s.botBankHandle(ctx, shortID)
	if err != nil {
		return out, err
	}
	q := url.Values{"tags": {tagBotJournal}, "tags_match": {"any_strict"}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)}}
	var list struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := b.Call(ctx, http.MethodGet, "/documents?"+q.Encode(), nil, &list); err != nil {
		if hsStatus(err) == http.StatusNotFound {
			return out, nil
		}
		return out, upstream("列出工作日志", err)
	}
	out.Total = list.Total
	out.HasMore = offset+len(list.Items) < list.Total
	for _, d := range list.Items {
		doc, err := getJournalDoc(ctx, b, d.ID)
		if errors.Is(err, errJournalGone) {
			continue
		}
		if err != nil {
			return out, err
		}
		e := apigen.BotJournalEntry{ID: d.ID, Text: strings.TrimSpace(doc.OriginalText), Date: journalDate(d.ID)}
		if t, _ := doc.Metadata["thread_id"].(string); t != "" {
			e.ThreadID = &t
		}
		if doc.CreatedAt != "" {
			e.CreatedAt = &doc.CreatedAt
		}
		out.Items = append(out.Items, e)
	}
	return out, nil
}

// DeleteBotJournal 删除专职 Bot 的一条工作日志（不可恢复）。只删 id 以 `journal:` 开头、tag 含 `src:bot-journal` 的
// document，防止经这个口子删别的文档；不是日志或不存在 → 404。删除失败进入 M16 的重试队列。
func (s *Service) DeleteBotJournal(ctx context.Context, shortID, docID string) error {
	if !strings.HasPrefix(docID, journalDocPfx) {
		return errNotFound("没有这条工作日志")
	}
	b, err := s.botBankHandle(ctx, shortID)
	if err != nil {
		return err
	}
	doc, err := getJournalDoc(ctx, b, docID)
	if errors.Is(err, errJournalGone) {
		return errNotFound("没有这条工作日志")
	}
	if err != nil {
		return err
	}
	if !slices.Contains(doc.Tags, tagBotJournal) {
		return errNotFound("没有这条工作日志")
	}
	_, _, err = b.DeleteDocuments(ctx, []string{docID})
	return err
}

// journalDoc 是 Hindsight document 里日志用到的字段。
type journalDoc struct {
	OriginalText string         `json:"original_text"`
	CreatedAt    string         `json:"created_at"`
	Tags         []string       `json:"tags"`
	Metadata     map[string]any `json:"document_metadata"`
}

var errJournalGone = errors.New("ownermem: journal document gone")

// getJournalDoc 读一条日志 document；bank 或 document 不存在时返回 errJournalGone。
func getJournalDoc(ctx context.Context, b *memory.Bank, id string) (journalDoc, error) {
	var doc journalDoc
	if err := b.Call(ctx, http.MethodGet, "/documents/"+url.PathEscape(id), nil, &doc); err != nil {
		if hsStatus(err) == http.StatusNotFound {
			return doc, errJournalGone
		}
		return doc, upstream("读取工作日志", err)
	}
	return doc, nil
}

// journalDate 从 document id `journal:<YYYY-MM-DD>:<ULID>` 取日期；格式不对时为空串。
func journalDate(id string) string {
	rest, ok := strings.CutPrefix(id, journalDocPfx)
	if !ok {
		return ""
	}
	day, _, _ := strings.Cut(rest, ":")
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return ""
	}
	return day
}
