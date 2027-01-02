package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// AskRecognized 只补来源，不重启去抖，也不重开已取消的计时器。回调时仍持有线程锁。
func (s *Service) AskRecognized(ev threads.InputEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pt := s.timers[ev.ThreadID][timerKey{kind: KindInput, request: ev.RequestID}]; pt != nil && sameForm(pt.frame, ev.Frame) {
		pt.frame = uiprompt.MarkAskTool(pt.frame)
	}
	s.queueAskLocked(ev)
}

func sameForm(a, b json.RawMessage) bool {
	html := omprpc.FormHTML(a)
	return html != "" && html == omprpc.FormHTML(b)
}

// 即使定时器还在，重启前的同一张卡也可能已经落库。
func (s *Service) queueAskLocked(ev threads.InputEvent) {
	s.queue = append(s.queue, event{kind: evAsk, threadID: ev.ThreadID, requestID: ev.RequestID, frame: ev.Frame})
	signal(s.wake)
}

// 与 emit、resolve 串行。只更新同一未决请求的原文，不经过 record 的投递分支。
func (s *Service) upgradeAsk(ctx context.Context, ev event) {
	q := s.st.Reader()
	n, err := q.GetOpenNotificationRequest(ctx, db.GetOpenNotificationRequestParams{ThreadID: ev.threadID, RequestID: ev.requestID})
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		slog.Warn("notify: 读取待补全提问失败", "err", err)
		return
	}
	if n.Kind != KindInput || n.Request == nil {
		return
	}
	old := json.RawMessage(*n.Request)
	if !sameForm(old, ev.frame) || uiprompt.IsQuestion(old) {
		return
	}
	marked := string(uiprompt.MarkAskTool(old))
	changed, err := s.st.Q.MarkAskNotification(ctx, db.MarkAskNotificationParams{ID: n.ID, Original: n.Request, Marked: &marked})
	if err != nil {
		slog.Warn("notify: 补全提问失败", "id", n.ID, "err", err)
		return
	}
	if changed == 0 {
		return
	}
	n.Request = &marked
	s.broadcastEdit(ctx, n, false)
}

// 原地更新只广播已有通知、编辑已有 Telegram 消息，绝不再进投递队列。
func (s *Service) broadcastEdit(ctx context.Context, n db.Notification, silent bool) {
	dels, err := s.st.Reader().ListDeliveriesByNotifications(ctx, []string{n.ID})
	if err != nil {
		slog.Warn("notify: 投递记录读取失败", "id", n.ID, "err", err)
	}
	names, _ := s.channelNames(ctx)
	avatars := s.newAvatarResolver()
	out := notificationAPI(n, dels, names, avatars.resolve(ctx, n), avatars.path(ctx, n.ThreadID, n.Link))
	if silent {
		out.SilentUpdate = new(true)
	}
	s.out.Notification(out)
	for _, d := range dels {
		if d.Target == "telegram" && d.ExternalRef != nil {
			s.scheduleTelegramEdit(ctx, d.ID)
		}
	}
}

type notificationEdit struct{ id, deliveryID string }

func (s *Service) scheduleTelegramEdit(ctx context.Context, id string) {
	if !s.runActive.Load() {
		s.editTelegram(ctx, id)
		return
	}
	select {
	case s.revokeCh <- notificationEdit{deliveryID: id}:
	default:
		slog.Warn("notify: Telegram 编辑队列已满", "delivery", id)
	}
}

// 仅编辑原绑定里的原消息。手机与 Web Push 没有可靠的静默编辑，不能重发。
func (s *Service) editTelegram(ctx context.Context, id string) {
	q := s.st.Reader()
	d, err := q.GetNotificationDelivery(ctx, id)
	if err != nil || d.Target != "telegram" || d.ExternalRef == nil || d.ChannelID == nil {
		return
	}
	chat, msg, ok := parseRef(*d.ExternalRef)
	if !ok {
		return
	}
	ch, err := q.GetNotificationChannel(ctx, *d.ChannelID)
	if err != nil || !ch.Enabled || parseTgState(ch.State).ChatID != chat {
		return
	}
	raw, err := s.openConfig(ch)
	var cfg tgConfig
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return
	}
	n, err := q.GetNotification(ctx, d.NotificationID)
	if err != nil || n.ResolvedAt != nil || n.ThreadID == nil {
		return
	}
	if n.Kind != KindError && (n.Kind != KindInput || n.Request == nil || !uiprompt.IsQuestion(json.RawMessage(*n.Request))) {
		return
	}
	m := s.message(ctx, n, d)
	m.Locale = ch.Locale
	if d.FinishedAt != nil {
		renderRecoveryMessage(&m, n, *d.FinishedAt)
	}
	txt, markup := telegramText(m)
	body := map[string]any{"chat_id": chat, "message_id": msg, "text": txt, "link_preview_options": map[string]bool{"is_disabled": true}}
	if n.Kind == KindInput {
		if markup == nil {
			return
		}
		body["reply_markup"] = markup
	}
	if err := tgCall(ctx, s.cfg.HTTP, cfg, "editMessageText", body, nil); err != nil {
		slog.Debug("notify: 原地更新 Telegram 消息失败", "id", n.ID)
	}
}
