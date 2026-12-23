package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 迟到的收件：主线起不来（或一直忙）时，交给助手的结果可能超过 inboxMaxAge 还没送到。它们一直留着、照原来的通道投，
// 只是放慢重试、送到时带上原来的时间，并提醒主人一次。每日回顾的收件是给当天那一回合的指令，过期作废。
const (
	// inboxLateEvery 是迟到收件的重试间隔。
	inboxLateEvery = time.Hour
	// inboxLateWindow 是每次重试持续多久：受限收件要先停掉完整的 agent 再以受限变体启动，跨好几次 flushBotInbox。
	inboxLateWindow = 5 * time.Minute
)

func (s *Service) isLate(r db.AssistantInbox) bool {
	return r.CreatedAt < s.cfg.Now().Add(-inboxMaxAge).UnixMilli()
}

// scanInbox 读出一个 Bot 至多 inboxScan 条待投收件。迟到的只在重试窗口里读，排在没迟到的后面：送不出去的旧收件既不占
// 新收件的名额，也不让主线一直停在受限的一段。调用方持 bm.sendMu。
func (s *Service) scanInbox(ctx context.Context, bm *botMain) ([]db.AssistantInbox, error) {
	now := s.cfg.Now()
	fresh := now.Add(-inboxMaxAge).UnixMilli()
	rows, err := s.st.Q.ListPendingAssistantInboxForBot(ctx, db.ListPendingAssistantInboxForBotParams{
		BotID: bm.botID, Since: fresh, Until: math.MaxInt64, Lim: inboxScan})
	if err != nil {
		return nil, err
	}
	if now.Sub(bm.inbox.lateSince) >= inboxLateEvery {
		bm.inbox.lateSince = now
	}
	if now.Sub(bm.inbox.lateSince) >= inboxLateWindow || len(rows) == inboxScan {
		return rows, nil
	}
	late, err := s.st.Q.ListPendingAssistantInboxForBot(ctx, db.ListPendingAssistantInboxForBotParams{
		BotID: bm.botID, Until: fresh, Lim: int64(inboxScan - len(rows))})
	return append(rows, late...), err
}

// lateMark 是迟到的一项在自动消息里多出的字段；没迟到的不带。
type lateMark struct {
	Late       bool   `json:"late,omitempty"`
	ReceivedAt string `json:"receivedAt,omitempty"`
}

func (s *Service) lateMark(r db.AssistantInbox) lateMark {
	if !s.isLate(r) {
		return lateMark{}
	}
	return lateMark{Late: true, ReceivedAt: time.UnixMilli(r.CreatedAt).UTC().Format(time.RFC3339)}
}

// lateFinding 返回一条研究发现的 JSON（调用方已确认合法），迟到的加上 lateMark 的字段。
func (s *Service) lateFinding(r db.AssistantInbox) json.RawMessage {
	raw := json.RawMessage(r.Body)
	m := s.lateMark(r)
	if !m.Late {
		return raw
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return raw
	}
	fields["late"], fields["receivedAt"] = true, m.ReceivedAt
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

// lateNote 是迟到的建议在消息末尾的说明；没迟到时为空。
func (s *Service) lateNote(r db.AssistantInbox) string {
	m := s.lateMark(r)
	if !m.Late {
		return ""
	}
	return "\n\n(Delivered late: the owner pressed Start at " + m.ReceivedAt + ".)"
}

// noticeLate 在第一次发现有迟到的收件时提醒主人一次；全部送到之后再有才再提醒。只在内存里去重，控制面重启后可能多提醒
// 一次。通知不带来源名称与正文。只由 Run 循环的 retryInbox 调用。
func (s *Service) noticeLate(ctx context.Context, before int64) {
	rows, err := s.st.Q.CountLateAssistantInbox(ctx, before)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取迟到的收件失败", "err", err)
		}
		return
	}
	if len(rows) == 0 {
		s.lateNoticed = false
		return
	}
	if s.lateNoticed || s.cfg.PostSystem == nil {
		return
	}
	en := s.ownerEnglish(ctx)
	title, body := lateNotice(rows, en)
	if err := s.cfg.PostSystem(ctx, notify.KindError, title, body, "/assistant"); err != nil {
		slog.Warn("coord: 发送收件迟到的提醒失败", "err", err)
		return
	}
	s.lateNoticed = true
	slog.Warn("coord: 有收件超过 24 小时没有送到主线", "kinds", len(rows))
}

// ownerEnglish 报告主人的界面语言是不是英文（读不到时按中文）。
func (s *Service) ownerEnglish(ctx context.Context) bool {
	v, err := s.st.Q.GetOwnerLanguage(ctx)
	return err == nil && apigen.LanguageCode(v) == apigen.En
}

// lateKinds 是收件种类 → 通知里的名称（中文、英文）。
var lateKinds = map[string][2]string{
	"schedule":      {"定时与 Webhook 的运行结果", "schedule and webhook results"},
	"trigger":       {"GitHub 触发规则的运行结果", "GitHub trigger results"},
	"research":      {"后台研究的发现", "background research findings"},
	inboxSuggestion: {"你点了开始的建议", "suggestions you started"},
}

func lateNotice(rows []db.CountLateAssistantInboxRow, en bool) (title, body string) {
	parts := make([]string, 0, len(rows))
	oldest := rows[0].Oldest
	for _, r := range rows {
		oldest = min(oldest, r.Oldest)
		name, ok := lateKinds[r.Kind]
		if !ok {
			name = [2]string{r.Kind, r.Kind}
		}
		if en {
			parts = append(parts, fmt.Sprintf("%s: %d", name[1], r.N))
		} else {
			parts = append(parts, fmt.Sprintf("%s %d 条", name[0], r.N))
		}
	}
	at := time.UnixMilli(oldest).UTC().Format("2006-01-02 15:04 UTC")
	if en {
		return "Results have not reached your assistant",
			"Waiting for more than 24 hours: " + strings.Join(parts, "; ") + ". Oldest: " + at +
				". They are kept and will be delivered within an hour after the assistant is running again. If its conversation shows an error, press Retry there."
	}
	return "有结果一直没有送到助手",
		"超过 24 小时没有送到：" + strings.Join(parts, "，") + "。最早的是 " + at +
			"。内容都还在，助手恢复后一小时内会送到。助手对话里如果显示出错，请点「重试」。"
}
