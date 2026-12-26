package coord

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// M55：「我在盯」必须有真实的盯守。tell_owner 的文本说助手在盯某件事、或有变化会告诉主人时，消息必须带 watch.scheduleId，
// 且那条定时是本对话上真实启用、挂在这个 Bot 未关闭事项上的提醒；否则消息不落库、不推送，错误回给 Bot。

// 错误码。
const (
	CodeWatchRequired = "watch_required"
	CodeWatchNotReady = "watch_not_ready"
)

// watchClaimRes 认出「我在盯 / 有变化告诉你」类的说法。
var watchClaimRes = []*regexp.Regexp{
	regexp.MustCompile(`(我|我会|我来|我先|帮你|替你|给你|为你)[^。！？\n]{0,12}(盯着|盯住|盯紧|盯一下|盯好|留意着|留意一下|关注着|看着点)`),
	regexp.MustCompile(`(帮你|替你|给你|为你)(盯|留意|关注|跟进|看着)`),
	regexp.MustCompile(`(继续|接着|一直|持续)(盯|留意|关注|跟进)`),
	regexp.MustCompile(`我(会|在|正在|还在|来|先|去|就)盯`),
	regexp.MustCompile(`(一有|只要有|有了?)(变化|消息|动静|进展|结果|货|库存)[^。！？\n]{0,12}(告诉|通知|提醒|叫)(你|您|主人)`),
	regexp.MustCompile(`(?i)\b(i'?ll|i will|i'?m|i am)\b[^.!?\n]{0,30}\b(keep(ing)? an eye on|watch(ing)?|monitor(ing)?|keep(ing)? track of)\b`),
	regexp.MustCompile(`(?i)\b(i'?ll|i will)\b[^.!?\n]{0,30}\b(let you know|tell you|notify you|ping you|alert you)\b[^.!?\n]{0,20}\b(if|when|once|as soon as)\b`),
}

// watchClaimExcludes 是不算承诺的说法：定语（「盯着的那个」）、否定、询问。先从文本里去掉，再认。
var watchClaimExcludes = regexp.MustCompile(`(?i)((盯着|盯住|盯紧|留意着|关注着)的|(没法|没办法|无法|不能|不会|不再|不用|别|停止|没在|没有在)[^。！？，,、；\n]{0,6}(盯|留意|关注|跟进)|(要不要|需不需要|需要|要|想让)我[^。！？\n]{0,12}(盯|留意|关注|跟进)[^。！？\n]{0,12}[吗？?]|\b(should i|shall i|do you want me to|want me to|would you like me to)\b[^.!?\n]{0,40}|\b(not|no longer|stopped|can'?t|cannot|won'?t)\b[^.!?\n]{0,15}\b(watch(ing)?|monitor(ing)?|keep(ing)? an eye)\b)`)

// claimsWatch 报告文本是否在说助手会盯着某件事、或有变化会告诉主人。
func claimsWatch(text string) bool {
	text = watchClaimExcludes.ReplaceAllString(text, "")
	for _, re := range watchClaimRes {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// watchInfo 是核验通过的盯守（写进 tell_owner 的结果）。
type watchInfo struct {
	ScheduleID string `json:"scheduleId"`
	Name       string `json:"name"`
	EndsAt     *int64 `json:"endsAt,omitempty"`
}

// checkWatch 核验 tell_owner 的 watch.scheduleId：本对话上的线程内定时、仍在跑、挂在这个 Bot 的未关闭事项上。
func (s *Service) checkWatch(ctx context.Context, c toolCtx, scheduleID string) (watchInfo, error) {
	if s.sched == nil || s.items == nil {
		return watchInfo{}, errf(CodeCoordinatorUnavailable, "schedules or work items are not available")
	}
	sc, err := s.sched.Get(ctx, scheduleID)
	if err != nil || sc.Mode != apigen.ScheduleModeThread || sc.ThreadID == nil || *sc.ThreadID != c.ThreadID {
		return watchInfo{}, errf(CodeWatchNotReady, "watch.scheduleId %s is not a schedule on this conversation", scheduleID)
	}
	if !sc.Enabled || sc.NextRunAt == nil {
		return watchInfo{}, errf(CodeWatchNotReady, "schedule %s is not running (paused or finished); set it again with set_schedule before saying you are watching", scheduleID)
	}
	items, err := s.items.ByLink(ctx, workitems.LinkSchedule, scheduleID)
	if err != nil {
		return watchInfo{}, err
	}
	botID := s.threadBotID(ctx, c.ThreadID)
	for _, it := range items {
		if it.BotID == botID && !workitems.Closed(it.Status) {
			return watchInfo{ScheduleID: sc.ID, Name: sc.Name, EndsAt: sc.EndsAt}, nil
		}
	}
	return watchInfo{}, errf(CodeWatchNotReady, "schedule %s is not linked to an open item of yours; pass item to set_schedule (or item_update addLinks) so the watch has a baseline the owner can see", scheduleID)
}

// basisRef 是一条消息的来源或依据；Title 是网页标题，只有 url 带。
type basisRef struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Title string `json:"title,omitempty"`
}

// basisMax 是一条消息至多带几条依据：容得下一条研究发现的全部来源（至多 10 个）加它关联的对话与事项；basisTitleMax 是网页
// 标题的字符上限，超出截断。
const (
	basisMax      = 12
	basisTitleMax = 200
)

var (
	basisItemRe     = regexp.MustCompile(`^#?\d{1,9}$`)
	basisScheduleRe = regexp.MustCompile(`^sch_[0-9A-Za-z]{1,40}$`)
	basisFindingRe  = regexp.MustCompile(`^rsr_[0-9A-Za-z]{1,40}$`)
	basisURLRe      = regexp.MustCompile(`^https?://\S+$`)
)

// cleanBasis 校验并规范化 tell_owner 的 basis（至多 basisMax 条），同一引用只留第一条。只校验格式，不查库。
func cleanBasis(in []basisRef) ([]basisRef, error) {
	if len(in) > basisMax {
		return nil, errf(CodeInvalid, "basis has %d entries; the limit is %d", len(in), basisMax)
	}
	out := make([]basisRef, 0, len(in))
	for i, b := range in {
		ref := strings.TrimSpace(b.Ref)
		ok := false
		switch b.Kind {
		case "thread":
			ok = ref != "" && utf8.RuneCountInString(ref) <= 100 && !strings.ContainsFunc(ref, unicode.IsSpace)
		case "item":
			if ok = basisItemRe.MatchString(ref); ok {
				ref = strings.TrimPrefix(ref, "#")
			}
		case "schedule":
			ok = basisScheduleRe.MatchString(ref)
		case "finding":
			ok = basisFindingRe.MatchString(ref)
		case "url":
			ok = len(ref) <= 1000 && basisURLRe.MatchString(ref)
		default:
			return nil, errf(CodeInvalid, "basis[%d].kind must be thread, item, schedule, finding or url", i)
		}
		if !ok {
			return nil, errf(CodeInvalid, "basis[%d].ref %q is not a valid %s reference", i, truncRunes(ref, 100), b.Kind)
		}
		if slices.ContainsFunc(out, func(x basisRef) bool { return x.Kind == b.Kind && x.Ref == ref }) {
			continue
		}
		c := basisRef{Kind: b.Kind, Ref: ref}
		if b.Kind == "url" {
			c.Title = truncRunes(strings.Join(strings.Fields(b.Title), " "), basisTitleMax)
		}
		out = append(out, c)
	}
	return out, nil
}

// markMainSeen 记下主人看到了主线（Seen 回调，持线程锁：不能同步写库）：此刻之前写入的主线消息记为已看。
func (s *Service) markMainSeen(threadID string) {
	s.mu.Lock()
	bm := s.mainOfLocked(threadID)
	s.mu.Unlock()
	if bm == nil {
		return
	}
	ms := s.nowMs() // 看到的时刻在回调里取：写库排到后面也不会把之后才到的消息算成已看
	go func() {
		if _, err := s.st.Q.MarkMainMessagesSeen(context.Background(), db.MarkMainMessagesSeenParams{SeenAt: &ms, ThreadID: threadID}); err != nil {
			slog.Warn("coord: 记录主线消息已看失败", "thread", threadID, "err", err)
		}
	}()
}
