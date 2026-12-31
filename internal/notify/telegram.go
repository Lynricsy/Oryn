package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

const (
	defaultTelegramAPI = "https://api.telegram.org"
	linkCodeAlphabet   = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	linkCodeTTL        = 10 * time.Minute
	pollWaitSeconds    = 50
	maxButtons         = 8
	maxButtonText      = 40
	maxTelegramText    = 3500
	pollBackoffMin     = 5 * time.Second
	pollBackoffMax     = 60 * time.Second
)

// tgConfig 是 Telegram 渠道的机密配置。
type tgConfig struct {
	BotToken string `json:"botToken"`
	APIBase  string `json:"apiBase"`
}

// tgState 是 Telegram 渠道的非机密运行状态（notification_channels.state）。
type tgState struct {
	BotUsername string `json:"botUsername"`
	ChatID      int64  `json:"chatId,omitempty"`
	ChatTitle   string `json:"chatTitle,omitempty"`
	Offset      int64  `json:"offset,omitempty"`
	LinkCode    string `json:"linkCode,omitempty"`
	LinkExpires int64  `json:"linkExpires,omitempty"`
}

func parseTgState(s string) tgState {
	var st tgState
	_ = json.Unmarshal([]byte(s), &st)
	return st
}

func validTelegram(in *apigen.TelegramChannelConfig) (tgConfig, error) {
	cfg := tgConfig{BotToken: strings.TrimSpace(in.BotToken), APIBase: defaultTelegramAPI}
	if cfg.BotToken == "" || strings.ContainsAny(cfg.BotToken, "/ ?#") {
		return tgConfig{}, errInvalidChannel("telegram.botToken is required")
	}
	if in.APIBase != nil && strings.TrimSpace(*in.APIBase) != "" {
		u, err := httpURL("telegram.apiBase", *in.APIBase)
		if err != nil {
			return tgConfig{}, err
		}
		cfg.APIBase = u
	}
	return cfg, nil
}

// ---- Bot API 调用 ----

type tgError struct {
	Status      int
	Description string
	RetryAfter  int
}

func (e *tgError) Error() string {
	return fmt.Sprintf("telegram: HTTP %d: %s", e.Status, e.Description)
}

// tgCall 调用 `POST <apiBase>/bot<token>/<method>`，把 result 解到 out（可为 nil）。
func tgCall(ctx context.Context, hc *http.Client, cfg tgConfig, method string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.APIBase+"/bot"+cfg.BotToken+"/"+method, bytes.NewReader(b))
	if err != nil {
		// URL 含 token：解析错误同样脱敏
		return redactURLError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		// 错误信息里的 URL 含 token：只保留方法名与底层原因
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) && ue.Unwrap() != nil {
			return fmt.Errorf("telegram %s: %w", method, ue.Unwrap())
		}
		return fmt.Errorf("telegram %s: request failed", method)
	}
	defer func() { _ = resp.Body.Close() }()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(rb, &env); err != nil || !env.OK || resp.StatusCode != http.StatusOK {
		desc := env.Description
		if desc == "" {
			desc = truncate(strings.TrimSpace(string(rb)), 200)
		}
		return &tgError{Status: resp.StatusCode, Description: desc, RetryAfter: env.Parameters.RetryAfter}
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// tgResult 把一次 Bot API 调用的错误归类为投递结果。
func tgResult(err error) Result {
	var te *tgError
	if errors.As(err, &te) {
		r := Result{Err: te}
		if te.Status == http.StatusTooManyRequests || te.Status >= 500 {
			r.Retry = true
			r.RetryAfter = time.Duration(te.RetryAfter) * time.Second
		}
		return r
	}
	return netResult(err)
}

// telegramGetMe 校验 token，返回 bot 用户名。
func (s *Service) telegramGetMe(ctx context.Context, cfg tgConfig) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	if err := tgCall(ctx, s.cfg.HTTP, cfg, "getMe", struct{}{}, &me); err != nil {
		var te *tgError
		if errors.As(err, &te) {
			return "", errInvalidChannel("telegram getMe failed: %s", te.Description)
		}
		return "", errInvalidChannel("telegram getMe failed: %v", err)
	}
	if me.Username == "" {
		return "", errInvalidChannel("telegram getMe returned no username")
	}
	return me.Username, nil
}

type tgChat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type tgMessage struct {
	MessageID int64      `json:"message_id"`
	Chat      tgChat     `json:"chat"`
	Text      string     `json:"text"`
	ReplyTo   *tgMessage `json:"reply_to_message"`
}

type tgCallback struct {
	ID      string     `json:"id"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
	From    struct {
		ID int64 `json:"id"`
	} `json:"from"`
}

type tgUpdate struct {
	UpdateID      int64       `json:"update_id"`
	Message       *tgMessage  `json:"message"`
	CallbackQuery *tgCallback `json:"callback_query"`
}

type tgButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type tgMarkup struct {
	InlineKeyboard [][]tgButton `json:"inline_keyboard"`
}

// tgSend 发一条纯文本消息，返回 message_id。
func (s *Service) tgSend(ctx context.Context, cfg tgConfig, chatID int64, txt string, markup *tgMarkup) (int64, error) {
	body := map[string]any{"chat_id": chatID, "text": txt, "link_preview_options": map[string]bool{"is_disabled": true}}
	if markup != nil {
		body["reply_markup"] = markup
	}
	var m tgMessage
	if err := tgCall(ctx, s.cfg.HTTP, cfg, "sendMessage", body, &m); err != nil {
		return 0, err
	}
	return m.MessageID, nil
}

// tgClearButtons 去掉一条消息的内联按钮（尽力而为）。
func (s *Service) tgClearButtons(ctx context.Context, cfg tgConfig, chatID, messageID int64) {
	err := tgCall(ctx, s.cfg.HTTP, cfg, "editMessageReplyMarkup", map[string]any{
		"chat_id": chatID, "message_id": messageID, "reply_markup": tgMarkup{InlineKeyboard: [][]tgButton{}},
	}, nil)
	if err != nil {
		slog.Debug("notify: 撤回 Telegram 按钮失败", "chat", chatID, "message", messageID, "err", err)
	}
}

// ---- 发送方 ----

type telegramSender struct {
	s     *Service
	cfg   tgConfig
	state tgState
}

func (s *Service) telegramSender(ch db.NotificationChannel, raw []byte) (Sender, error) {
	var cfg tgConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	return telegramSender{s, cfg, parseTgState(ch.State)}, nil
}

var kindEmoji = map[string]string{KindDone: "✅", KindInput: "❓", KindError: "⚠️", KindBudget: "💰", KindTest: "🔔"}

func labelsFor(locale string) uiprompt.Labels {
	return uiprompt.Labels{Yes: text(locale, "yes"), No: text(locale, "no")}
}

// telegramNeedsThread 返回不能在 Telegram 里作答时要回的那句文案的键：要在桌面上操作，或分不清是哪一件；能作答时为空。
func (s *Service) telegramNeedsThread(ctx context.Context, n db.Notification, locale string) string {
	req := json.RawMessage(*n.Request)
	if telegramDesktopAsk(req) {
		return "needDesktop"
	}
	c, ok := uiprompt.SingleChoice(req, uiprompt.Labels{})
	if !ok || !c.Approval() {
		return ""
	}
	m := s.message(ctx, n, db.NotificationDelivery{})
	m.Locale = locale
	if same, err := s.unclear(ctx, n, c, requestWindow, func(req json.RawMessage, _ uiprompt.Choice) string {
		m.Request = req
		txt, _ := telegramText(m)
		return txt
	}); err != nil {
		slog.Warn("notify: 读取同时等待的请求失败", "notification", n.ID, "err", err)
		return "needPick"
	} else if same {
		return "needPick"
	}
	return ""
}

// Telegram 还支持长选项、表单和自由文本，只复用桌面判定，不套用推送的 quickChoice 限制。
func telegramDesktopAsk(frame json.RawMessage) bool {
	c, _ := uiprompt.SingleChoice(frame, uiprompt.Labels{})
	return uiprompt.IsDesktopAsk(frame, c)
}

// telegramText 组装消息正文与（input 且可点选时的）按钮。
func telegramText(m Message) (string, *tgMarkup) {
	head := kindEmoji[m.Kind] + " " + displayTitle(m)
	body := displayBody(m)
	var tail []string
	var markup *tgMarkup
	var review *uiprompt.Choice // 审批：正文写全，放不下时标明
	switch m.Kind {
	case KindInput:
		if telegramDesktopAsk(m.Request) {
			tail = append(tail, text(m.Locale, "needDesktop"))
			break
		}
		p := uiprompt.Describe(m.Request, labelsFor(m.Locale))
		choice, ok := uiprompt.SingleChoice(m.Request, uiprompt.Labels{})
		if ok && choice.Approval() {
			review = &choice
		} else if p.Body != "" {
			body = strings.TrimSpace(body + "\n" + p.Body)
		}
		if p.Supported && len(p.Options) > 0 {
			var opts []string
			markup = &tgMarkup{}
			for i, o := range p.Options {
				if choice.Grants(i) {
					continue
				}
				opts = append(opts, fmt.Sprintf("%d. %s", i+1, o))
				if i < maxButtons {
					markup.InlineKeyboard = append(markup.InlineKeyboard, []tgButton{{Text: truncate(o, maxButtonText), CallbackData: fmt.Sprintf("o:%s:%d", m.DeliveryID, i)}})
				}
			}
			tail = append(tail, "", strings.Join(opts, "\n"))
		}
		if p.Supported {
			tail = append(tail, text(m.Locale, "answerHint"))
		} else {
			tail = append(tail, text(m.Locale, "needWeb"))
		}
	case KindTest:
	default:
		// 只有属于线程的通知能回复（回复即把文字发给该线程）
		if m.ThreadID != "" {
			tail = append(tail, "", text(m.Locale, "replyHint"))
		}
	}
	if m.URL != "" {
		tail = append(tail, m.URL)
	}
	rest := strings.Join(tail, "\n")
	budget := maxTelegramText - utf8Len(head) - utf8Len(rest) - 2
	if budget < 0 {
		budget = 0
	}
	if review != nil {
		body = approvalText(m.Locale, *review, max(budget, 1))
	} else if utf8Len(body) > budget {
		body = truncate(body, max(budget, 1))
	}
	parts := []string{head}
	if body != "" {
		parts = append(parts, body)
	}
	if rest != "" {
		parts = append(parts, rest)
	}
	return truncate(strings.Join(parts, "\n"), maxTelegramText), markup
}

// errNotLinked 是未绑定私聊时的投递失败（不可重试）。
var errNotLinked = errors.New("telegram: not linked")

func (t telegramSender) Send(ctx context.Context, m Message) Result {
	if t.state.ChatID == 0 {
		return Result{Err: errNotLinked}
	}
	txt, markup := telegramText(m)
	id, err := t.s.tgSend(ctx, t.cfg, t.state.ChatID, txt, markup)
	if err != nil {
		return tgResult(err)
	}
	return Result{Ref: fmt.Sprintf("%d:%d", t.state.ChatID, id)}
}

// ---- 绑定 ----

// LinkTelegram 为 Telegram 渠道生成一次性绑定码（10 分钟有效）；在 Telegram 里向 bot 发 `/start <码>` 完成绑定。
func (s *Service) LinkTelegram(ctx context.Context, id string) (apigen.TelegramLink, error) {
	ch, err := s.getChannelRow(ctx, id)
	if err != nil {
		return apigen.TelegramLink{}, err
	}
	if ch.Kind != "telegram" {
		return apigen.TelegramLink{}, errInvalidChannel("channel %s is not a Telegram channel", id)
	}
	code, err := newLinkCode()
	if err != nil {
		return apigen.TelegramLink{}, err
	}
	exp := s.cfg.Now().Add(linkCodeTTL).UnixMilli()
	st, err := s.updateState(ctx, id, func(st *tgState) { st.LinkCode, st.LinkExpires = code, exp })
	if err != nil {
		return apigen.TelegramLink{}, err
	}
	return apigen.TelegramLink{Code: code[:4] + "-" + code[4:], BotUsername: st.BotUsername, ExpiresAt: exp}, nil
}

func newLinkCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = linkCodeAlphabet[int(b[i])%len(linkCodeAlphabet)]
	}
	return string(b), nil
}

// updateState 串行地读改写渠道的 tgState，返回写入后的值。
func (s *Service) updateState(ctx context.Context, id string, fn func(*tgState)) (tgState, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	ch, err := s.st.Q.GetNotificationChannel(ctx, id)
	if err != nil {
		return tgState{}, err
	}
	st := parseTgState(ch.State)
	fn(&st)
	b, _ := json.Marshal(st)
	return st, s.st.Q.SetNotificationChannelState(ctx, db.SetNotificationChannelStateParams{State: string(b), ID: id})
}

// ---- 轮询 ----

type poller struct {
	cancel context.CancelFunc
	sig    string
}

// reloadTelegram 让轮询 goroutine 与渠道配置一致：启用的 Telegram 渠道各一个；停用、删除或换了 token 的取消并重建。
// Run 之前调用时只记录，不启动。
func (s *Service) reloadTelegram(ctx context.Context) {
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
	if s.runCtx == nil {
		return
	}
	chs, err := s.st.Q.ListNotificationChannels(ctx)
	if err != nil {
		slog.Warn("notify: 读取渠道失败", "err", err)
		return
	}
	want := map[string]string{}
	for _, ch := range chs {
		if ch.Kind != "telegram" || !ch.Enabled {
			continue
		}
		cfg, err := s.openConfig(ch)
		if err != nil {
			slog.Warn("notify: 解密 Telegram 配置失败", "channel", ch.ID, "err", err)
			continue
		}
		want[ch.ID] = string(cfg)
	}
	for id, p := range s.pollers {
		if want[id] != p.sig {
			p.cancel()
			delete(s.pollers, id)
		}
	}
	for id, sig := range want {
		if s.pollers[id] != nil {
			continue
		}
		pctx, cancel := context.WithCancel(s.runCtx)
		s.pollers[id] = &poller{cancel: cancel, sig: sig}
		go s.pollLoop(pctx, id)
	}
}

func (s *Service) pollLoop(ctx context.Context, id string) {
	wait := pollBackoffMin
	for ctx.Err() == nil {
		err := s.pollOnce(ctx, id)
		if err == nil {
			wait = pollBackoffMin
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			return
		}
		msg := truncate("getUpdates: "+err.Error(), maxErrorLen)
		_ = s.st.Q.SetNotificationChannelError(ctx, db.SetNotificationChannelErrorParams{LastError: &msg, ID: id})
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, pollBackoffMax)
	}
}

// pollOnce 执行一次 getUpdates（长轮询），逐条处理后把 offset 写回渠道状态。
func (s *Service) pollOnce(ctx context.Context, id string) error {
	ch, err := s.st.Q.GetNotificationChannel(ctx, id)
	if err != nil {
		return err
	}
	raw, err := s.openConfig(ch)
	if err != nil {
		return err
	}
	var cfg tgConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	st := parseTgState(ch.State)
	body := map[string]any{"timeout": pollWaitSeconds, "allowed_updates": []string{"message", "callback_query"}}
	if st.Offset > 0 {
		body["offset"] = st.Offset
	}
	var ups []tgUpdate
	if err := tgCall(ctx, s.cfg.PollHTTP, cfg, "getUpdates", body, &ups); err != nil {
		return err
	}
	if len(ups) == 0 {
		return nil
	}
	for _, u := range ups {
		s.handleUpdate(ctx, id, cfg, ch.Locale, u)
		// 逐条记下：中途退出时，处理过的不再取一次。正好退出在这一步之前的那条会再来，由键认出（tgKeyPrefix）
		if _, err = s.updateState(ctx, id, func(st *tgState) { st.Offset = u.UpdateID + 1 }); err != nil {
			return err
		}
	}
	return nil
}

// tgKeyPrefix 是一个机器人在一个聊天里收到的消息的幂等键前缀，后面是 update_id。update_id 只在同一个机器人里唯一；机器人 id 是
// token 冒号之前的部分，换 token 不变。只留摘要：键会随排着的消息交给页面，不带聊天号。
func tgKeyPrefix(cfg tgConfig, chat int64) string {
	bot, _, _ := strings.Cut(cfg.BotToken, ":")
	sum := sha256.Sum256([]byte(bot + "/" + strconv.FormatInt(chat, 10)))
	return threads.TelegramKeyPrefix + hex.EncodeToString(sum[:12]) + "_"
}

// SendOutcomes 把消息的结局告诉不看网页的发送方（threads.SetSendOutcomes）：Telegram 发来的回到原来的聊天，渠道已删除、停用或换绑的
// 不回；命令行发来的、自动发来的、给子 agent 的，每个线程合成一条通知，按主人的通知设置送出（线程静音或归档时只进通知列表）。
func (s *Service) SendOutcomes(ctx context.Context, en bool, batch []threads.SendOutcome) {
	lost := map[string]map[string]int{} // 线程 → 说明 → 条数
	var telegram []threads.SendOutcome
	for _, o := range batch {
		format := "从命令行发来的 %d 条消息没有确认 agent 读到（当时可能已经显示发送成功），也没有自动重发。内容在这个线程的输入框上方。"
		if en {
			format = "The agent was not confirmed to have read %d message(s) sent from the command line (the command may have reported success). They were not sent again. The text is above this thread's message box."
		}
		switch {
		case o.Keyless():
		case o.OwnerReply:
			format = "你在提问卡上的 %d 个回答没有确认送达，也没有自动重发。回答的内容在这个对话的输入框上方，可以取回重发或丢弃。"
			if en {
				format = "%d of your answers to question cards were not confirmed as delivered and were not sent again. They are above this conversation's message box, to take back and send again or discard."
			}
		case o.Auto:
			format = "自动发来的 %d 条消息没有确认送达，也没有自动重发。内容在这个线程的输入框上方，只能复制或丢弃；没看到就刷新页面。"
			if en {
				format = "%d automatic message(s) were not confirmed as delivered and were not sent again. The text is above this thread's message box, to copy or discard; refresh the page if you don't see it."
			}
		case o.Subagent != "":
			format = "发给子 agent " + strings.ReplaceAll(o.Subagent, "%", "%%") + " 的 %d 条消息没有确认读到，没有重发。可以在这个子 agent 的页面取回或丢弃。"
			if en {
				format = "%d message(s) to subagent " + strings.ReplaceAll(o.Subagent, "%", "%%") + " were not confirmed as read and were not sent again. Take them back or discard them on that subagent's page."
			}
		default:
			telegram = append(telegram, o)
			continue
		}
		if lost[o.ThreadID] == nil {
			lost[o.ThreadID] = map[string]int{}
		}
		lost[o.ThreadID][format]++
	}
	for id, notes := range lost {
		var lines []string
		for format, n := range notes {
			lines = append(lines, fmt.Sprintf(format, n))
		}
		slices.Sort(lines)
		if err := s.postThread(ctx, id, KindError, strings.Join(lines, "\n"), true); err != nil {
			slog.Warn("notify: 发送没送达的通知失败", "thread", id, "err", err)
		}
	}
	if len(telegram) == 0 {
		return
	}
	chs, err := s.st.Q.ListNotificationChannels(ctx)
	if err != nil {
		slog.Warn("notify: 读取渠道失败", "err", err)
		return
	}
	for _, ch := range chs {
		st := parseTgState(ch.State)
		if ch.Kind != "telegram" || !ch.Enabled || st.ChatID == 0 {
			continue
		}
		raw, err := s.openConfig(ch)
		var cfg tgConfig
		if err != nil || json.Unmarshal(raw, &cfg) != nil {
			continue
		}
		prefix := tgKeyPrefix(cfg, st.ChatID)
		count := map[string]int{}
		for _, o := range telegram {
			switch {
			case !strings.HasPrefix(o.Key, prefix):
			case o.Delivered:
				count["sent"]++
			default:
				count["notSent"]++
			}
		}
		for _, key := range []string{"sent", "notSent"} {
			n := count[key]
			if n == 0 {
				continue
			}
			txt := text(ch.Locale, key)
			if n > 1 {
				txt = fmt.Sprintf("(%d) ", n) + txt
			}
			if _, err := s.tgSend(ctx, cfg, st.ChatID, txt, nil); err != nil {
				slog.Warn("notify: 补回 Telegram 消息的结局失败", "channel", ch.ID, "err", err)
			}
		}
	}
}

// ---- 入站 ----

// 回调提示不能点击链接，和文字回复一样另发一条可打开线程的消息。
func (s *Service) tgThreadHint(ctx context.Context, cfg tgConfig, chatID int64, locale, key string, n db.Notification) {
	path := s.newAvatarResolver().path(ctx, n.ThreadID, n.Link)
	txt := text(locale, key) + "\n" + strings.TrimRight(s.cfg.PublicURL, "/") + path
	if _, err := s.tgSend(ctx, cfg, chatID, txt, nil); err != nil {
		slog.Debug("notify: 回复 Telegram 打开对话的提示失败", "err", err)
	}
}

func (s *Service) handleUpdate(ctx context.Context, id string, cfg tgConfig, locale string, u tgUpdate) {
	ch, err := s.st.Q.GetNotificationChannel(ctx, id)
	if err != nil {
		return
	}
	st := parseTgState(ch.State)
	reply := func(chat int64, key string, extra ...string) {
		txt := text(locale, key)
		if len(extra) > 0 {
			txt += ": " + strings.Join(extra, " ")
		}
		if _, err := s.tgSend(ctx, cfg, chat, txt, nil); err != nil {
			slog.Debug("notify: 回复 Telegram 消息失败", "err", err)
		}
	}
	if cb := u.CallbackQuery; cb != nil {
		if cb.Message == nil || st.ChatID == 0 || cb.Message.Chat.ID != st.ChatID {
			return
		}
		s.handleCallback(ctx, id, cfg, locale, cb)
		return
	}
	m := u.Message
	if m == nil {
		return
	}
	txt := strings.TrimSpace(m.Text)
	if cmd, arg, _ := strings.Cut(txt, " "); cmd == "/start" || strings.HasPrefix(cmd, "/start@") {
		s.handleStart(ctx, id, cfg, locale, st, m, strings.TrimSpace(arg))
		return
	}
	if st.ChatID == 0 || m.Chat.ID != st.ChatID {
		return // 只接受已绑定的私聊
	}
	if m.ReplyTo == nil {
		reply(m.Chat.ID, "replyHint")
		return
	}
	d, err := s.st.Q.GetNotificationDeliveryByRef(ctx, db.GetNotificationDeliveryByRefParams{Target: "telegram", Ref: fmt.Sprintf("%d:%d", m.Chat.ID, m.ReplyTo.MessageID)})
	if err != nil {
		reply(m.Chat.ID, "replyHint")
		return
	}
	n, err := s.st.Q.GetNotification(ctx, d.NotificationID)
	if err != nil {
		reply(m.Chat.ID, "replyHint")
		return
	}
	if n.ThreadID == nil {
		reply(m.Chat.ID, "noThread")
		return
	}
	threadID := *n.ThreadID
	// 回复待答通知只用于作答（与按钮一致），不会变成发给线程的消息
	if n.Kind == KindInput {
		switch {
		case n.ResolvedAt != nil:
			reply(m.Chat.ID, s.goneText(ctx, n))
			return
		case n.Request == nil:
			reply(m.Chat.ID, "needWeb")
			return
		}
		req := json.RawMessage(*n.Request)
		if key := s.telegramNeedsThread(ctx, n, locale); key != "" {
			s.tgThreadHint(ctx, cfg, m.Chat.ID, locale, key, n)
			return
		}
		frame, err := uiprompt.AnswerText(req, txt)
		if err == nil && uiprompt.AnswerGrants(req, frame) {
			err = uiprompt.ErrNeedOption
		}
		switch {
		case errors.Is(err, uiprompt.ErrNeedOption):
			reply(m.Chat.ID, "answerHint")
			return
		case errors.Is(err, uiprompt.ErrUnsupported):
			reply(m.Chat.ID, "needWeb")
			return
		case err != nil:
			reply(m.Chat.ID, "failed", err.Error())
			return
		}
		switch err := s.th.UIResponse(ctx, threadID, frame); {
		case err == nil:
			reply(m.Chat.ID, "answered")
		case errors.Is(err, threads.ErrUIResolved):
			reply(m.Chat.ID, "answeredElsewhere")
		case errors.Is(err, threads.ErrUIExpired):
			reply(m.Chat.ID, "expired")
		default:
			reply(m.Chat.ID, "failed", err.Error())
		}
		return
	}
	// 与 Web 输入区一致：线程正在跑回合时 steer（插入当前回合），否则 prompt 开启新回合——
	// 回合已结束时带 streamingBehavior 的消息可能被排进队列而不开启回合，线程里看不到它。
	th, err := s.th.Get(ctx, threadID)
	if err != nil {
		reply(m.Chat.ID, "failed", err.Error())
		return
	}
	cmdType := "prompt"
	if th.State == apigen.ThreadStateWorking {
		cmdType = "steer"
	}
	frame, _ := json.Marshal(map[string]string{"type": cmdType, "message": txt})
	chat := m.Chat.ID
	// 应答回调在线程锁内调用：只起 goroutine 回消息，不在回调里做网络请求
	onReply := func(resp json.RawMessage) {
		var r struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
			Code    string `json:"code"`
		}
		_ = json.Unmarshal(resp, &r)
		go func() {
			rctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
			defer cancel()
			txt := text(locale, "sent")
			switch {
			case r.Code == threads.CodeSendReturned:
				txt = text(locale, "notSent")
			case !r.Success:
				txt = text(locale, "failed") + ": " + r.Error
			}
			if _, err := s.tgSend(rctx, cfg, chat, txt, nil); err != nil {
				slog.Debug("notify: 回复 Telegram 消息失败", "err", err)
			}
		}()
	}
	err = s.th.TelegramCommand(ctx, threadID, tgKeyPrefix(cfg, chat)+strconv.FormatInt(u.UpdateID, 10), frame, onReply)
	var te *threads.Error
	switch {
	case errors.As(err, &te) && te.Code == threads.CodeSendReturned: // 同一条又取到一次，而它已经还给主人了
		reply(chat, "notSent")
	case err != nil:
		reply(chat, "failed", err.Error())
	}
}

// handleStart 处理 `/start <码>`：私聊里码有效（未过期、常数时间比较）即绑定（含换绑）；已绑定的聊天发来回 linked；
// 其余聊天在已绑定时静默丢弃。
func (s *Service) handleStart(ctx context.Context, id string, cfg tgConfig, locale string, st tgState, m *tgMessage, arg string) {
	code := strings.ToUpper(strings.ReplaceAll(arg, "-", ""))
	valid := m.Chat.Type == "private" && st.LinkCode != "" && s.now() < st.LinkExpires &&
		subtle.ConstantTimeCompare([]byte(code), []byte(st.LinkCode)) == 1
	switch {
	case valid:
		title := m.Chat.FirstName
		if title == "" {
			title = m.Chat.Username
		}
		if _, err := s.updateState(ctx, id, func(st *tgState) {
			st.ChatID, st.ChatTitle, st.LinkCode, st.LinkExpires = m.Chat.ID, title, "", 0
		}); err != nil {
			slog.Warn("notify: 写入 Telegram 绑定失败", "channel", id, "err", err)
			return
		}
		if _, err := s.tgSend(ctx, cfg, m.Chat.ID, text(locale, "linked"), nil); err != nil {
			slog.Debug("notify: 回复 Telegram 消息失败", "err", err)
		}
	case st.ChatID != 0 && m.Chat.ID == st.ChatID:
		_, _ = s.tgSend(ctx, cfg, m.Chat.ID, text(locale, "linked"), nil)
	case st.ChatID == 0 && m.Chat.Type == "private":
		_, _ = s.tgSend(ctx, cfg, m.Chat.ID, text(locale, "notLinked"), nil)
	}
}

// handleCallback 处理选项按钮：`o:<deliveryID>:<序号>` → 作答对应的待答请求。
func (s *Service) handleCallback(ctx context.Context, id string, cfg tgConfig, locale string, cb *tgCallback) {
	answer := func(key string) {
		_ = tgCall(ctx, s.cfg.HTTP, cfg, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID, "text": text(locale, key)}, nil)
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) != 3 || parts[0] != "o" {
		answer("failed")
		return
	}
	idx, err := strconv.Atoi(parts[2])
	if err != nil || idx < 0 {
		answer("failed")
		return
	}
	d, err := s.st.Q.GetNotificationDelivery(ctx, parts[1])
	if err != nil || d.ChannelID == nil || *d.ChannelID != id {
		answer("failed")
		return
	}
	n, err := s.st.Q.GetNotification(ctx, d.NotificationID)
	if err != nil || n.Kind != KindInput || n.Request == nil || n.ThreadID == nil {
		answer("failed")
		return
	}
	dropButtons := func() { s.tgClearButtons(ctx, cfg, cb.Message.Chat.ID, cb.Message.MessageID) }
	if n.ResolvedAt != nil {
		answer(s.goneText(ctx, n))
		dropButtons()
		return
	}
	req := json.RawMessage(*n.Request)
	if key := s.telegramNeedsThread(ctx, n, locale); key != "" {
		answer(key)
		s.tgThreadHint(ctx, cfg, cb.Message.Chat.ID, locale, key, n)
		if key == "needDesktop" && d.ExternalRef != nil && *d.ExternalRef == fmt.Sprintf("%d:%d", cb.Message.Chat.ID, cb.Message.MessageID) {
			dropButtons()
		}
		return
	}
	frame, err := uiprompt.AnswerOption(req, idx)
	if err != nil || uiprompt.AnswerGrants(req, frame) {
		answer("failed")
		return
	}
	switch err := s.th.UIResponse(ctx, *n.ThreadID, frame); {
	case err == nil:
		answer("answered")
		dropButtons()
	case errors.Is(err, threads.ErrUIResolved):
		answer("answeredElsewhere")
		dropButtons()
	case errors.Is(err, threads.ErrUIExpired):
		answer("expired")
		dropButtons()
	default:
		answer("failed")
	}
}

// revokeButtons 撤回一条通知在 Telegram 里的选项按钮（请求已在别处作答 / 取消）。
func (s *Service) revokeButtons(ctx context.Context, notificationID string) {
	refs, err := s.st.Q.ListDeliveryRefsByNotification(ctx, notificationID)
	if err != nil {
		return
	}
	for _, d := range refs {
		if d.Target != "telegram" || d.ChannelID == nil || d.ExternalRef == nil {
			continue
		}
		chat, msg, ok := parseRef(*d.ExternalRef)
		if !ok {
			continue
		}
		ch, err := s.st.Q.GetNotificationChannel(ctx, *d.ChannelID)
		if err != nil {
			continue
		}
		raw, err := s.openConfig(ch)
		if err != nil {
			continue
		}
		var cfg tgConfig
		if json.Unmarshal(raw, &cfg) != nil {
			continue
		}
		s.tgClearButtons(ctx, cfg, chat, msg)
	}
}

func parseRef(ref string) (chat, msg int64, ok bool) {
	a, b, found := strings.Cut(ref, ":")
	if !found {
		return 0, 0, false
	}
	c, err1 := strconv.ParseInt(a, 10, 64)
	m, err2 := strconv.ParseInt(b, 10, 64)
	return c, m, err1 == nil && err2 == nil
}
