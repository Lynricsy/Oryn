package notify

// 推送通知上的一触作答：可点一个选项作答的 input（单选 select / confirm / 单题单选 ask，2–3 个短选项）在
// Web Push 与 FCM 载荷里带 `actions`，设备点按钮后调 `POST /api/v1/notifications/{id}/answer`（Answer）。
// 请求在别处作答或取消后，向已收到带按钮推送的订阅发撤回消息（withdrawPayload），设备据此撤掉过期按钮。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

const (
	minPushActions = 2
	maxPushActions = 3
	// maxActionLabel 是按钮文字的字符上限：更长的选项在通知按钮上会被系统截断，宁可不给按钮。
	maxActionLabel = 24
)

// pushAction 是推送载荷里的一个操作按钮：I 是选项序号（作答时原样回传），Role 只用于 confirm（yes / no），
// 客户端据此按界面语言显示「是 / 否」，其余按钮显示 Label 原文。
type pushAction struct {
	I     int    `json:"i"`
	Label string `json:"label"`
	Role  string `json:"role,omitempty"`
}

var (
	// errNotAnswerable 是 422 not_answerable：通知不是能用按钮作答的待答请求。
	errNotAnswerable = &Error{Status: http.StatusUnprocessableEntity, Code: "not_answerable", Message: "notification is not a question answerable with one tap"}
	// errInputResolved 是 409 input_resolved：请求已在别处作答或已取消。
	errInputResolved = &Error{Status: http.StatusConflict, Code: "input_resolved", Message: "request already answered elsewhere"}
	// errInputExpired 是 409 input_expired：没有人作答，请求已过期或被撤回，什么都没执行。
	errInputExpired = &Error{Status: http.StatusConflict, Code: "input_expired", Message: "request expired or was withdrawn; nothing was executed"}
	// errInvalidOption 是 400 invalid_option：选项序号越界。
	errInvalidOption = &Error{Status: http.StatusBadRequest, Code: "invalid_option", Message: "option out of range"}
	// errInvalidText 是 400 invalid_text：没写字，或超过 maxWritten。
	errInvalidText = &Error{Status: http.StatusBadRequest, Code: "invalid_text", Message: "answer text is empty or too long"}
)

// quickChoice 判断请求能否用通知按钮作答：uiprompt.SingleChoice 认可、2–3 个选项、每个选项是不超过
// maxActionLabel 个字符的单行文字（不止批这一次的选项不给，不算在内）。桌面请求必须进线程操作，旧通知的按钮也不能直接作答。
// 审批不论轻重、长短都能在这里直接批（主人定的），高风险与没显示全的由界面标明。
func quickChoice(frame json.RawMessage) (uiprompt.Choice, bool) {
	c, ok := uiprompt.SingleChoice(frame, uiprompt.Labels{})
	if !ok || c.Text == "" || uiprompt.IsDesktopAsk(frame, c) {
		return uiprompt.Choice{}, false
	}
	shown := 0
	for i, o := range c.Options {
		if c.Grants(i) {
			continue
		}
		shown++
		if strings.TrimSpace(o) == "" || utf8Len(o) > maxActionLabel || strings.ContainsAny(o, "\r\n") {
			return uiprompt.Choice{}, false
		}
	}
	return c, shown >= minPushActions && shown <= maxPushActions
}

// approvalText 是按钮旁的审批正文，不超过 limit 个字符：高风险写在最前；放不下的截断，没显示全的在末尾写明。
func approvalText(locale string, c uiprompt.Choice, limit int) string {
	var head, tail string
	if c.High {
		head = text(locale, "highRisk") + "\n"
	}
	content := c.DisplayText()
	if c.Partial || utf8Len(head+content) > limit {
		tail = "\n" + text(locale, "partial")
	}
	// 先按原文截断再换语言：露出多少内容不随语言变，`unclear` 要靠它分辨两件是不是写得一样
	body := gateText(locale, truncate(content, max(limit-utf8Len(head+tail), 1)))
	if tail != "" && c.Cut {
		tail = "\n" + text(locale, "incomplete")
	}
	return head + body + tail
}

// pushActions 返回推送应带的按钮与随按钮一起显示的问题。只有未解决、属于线程、可一触作答时才给按钮。提问超过推送
// 正文上限（maxPushBody）时只发普通通知、点按打开线程；审批截断并写明（见 approvalText），照样给，只有分不清是哪一件
// （Unclear）时按钮为空、正文不变。
func pushActions(m Message) ([]pushAction, string, bool) {
	if m.Kind != KindInput || m.Resolved || m.ThreadID == "" || len(m.Request) == 0 {
		return nil, "", false
	}
	c, ok := quickChoice(m.Request)
	if !ok {
		return nil, "", false
	}
	if c.Approval() {
		body := approvalText(m.Locale, c, maxPushBody)
		if m.Unclear {
			return nil, body, true
		}
		return choiceActions(c), body, true
	}
	if utf8Len(c.Text) > maxPushBody {
		return nil, "", false
	}
	if c.Markdown {
		if text, whole := plainWhole(c.Text); whole { // 按钮旁的问题必须完整：会丢内容时用原文
			return choiceActions(c), text, true
		}
	}
	return choiceActions(c), c.Text, true
}

// choiceActions 把可一触作答的选项转成按钮（不止批这一次的不给）：序号即作答时的 option；confirm 的两项带 yes / no 角色。
func choiceActions(c uiprompt.Choice) []pushAction {
	acts := make([]pushAction, 0, len(c.Options))
	for i, o := range c.Options {
		if c.Grants(i) {
			continue
		}
		a := pushAction{I: i, Label: o}
		if c.Confirm {
			a.Role = "yes"
			if i == 1 {
				a.Role = "no"
			}
		}
		acts = append(acts, a)
	}
	return acts
}

// QuickAnswer 是 API 通知上的 `quickAnswer`：判定与 Answer 相同（未解决、属于线程、quickChoice 认可），
// 不受推送正文上限约束——站内能显示完整问题。不满足时为 nil。M48 的 attention 聚合同样用它给卡片补一触作答。
func QuickAnswer(n db.Notification) *apigen.NotificationQuickAnswer {
	if n.Kind != KindInput || n.ResolvedAt != nil || n.ThreadID == nil || n.Request == nil {
		return nil
	}
	c, ok := quickChoice(json.RawMessage(*n.Request))
	if !ok {
		return nil
	}
	acts := choiceActions(c)
	opts := make([]apigen.NotificationQuickOption, len(acts))
	for i, a := range acts {
		opts[i] = apigen.NotificationQuickOption{I: a.I, Label: a.Label}
		if a.Role != "" {
			opts[i].Role = new(apigen.NotificationQuickOptionRole(a.Role))
		}
	}
	q := &apigen.NotificationQuickAnswer{Question: c.Text, Options: opts}
	if c.Markdown {
		q.Markdown = new(true)
	}
	if c.Ask {
		q.Ask = new(true)
	}
	if c.High {
		q.High = new(true)
	}
	if c.Partial {
		q.Partial = new(true)
	}
	if c.Cut {
		q.FullTextUnavailable = new(true)
	}
	return q
}

// maxQuestionFrame 是随通知带出去的提问原文上限；更长的（表单里嵌了图）只能打开对话答。
const maxQuestionFrame = 64 << 10

// questionFrame 是 API 通知上的 `request`：没答的提问原文，几题连着问、多选、选项很多的也能在对话以外答。审批不带，它的内容在 quickAnswer 里。
func questionFrame(n db.Notification) *apigen.OmpFrame {
	if n.Kind != KindInput || n.ResolvedAt != nil || n.ThreadID == nil || n.Request == nil || len(*n.Request) > maxQuestionFrame {
		return nil
	}
	raw := json.RawMessage(*n.Request)
	var f apigen.OmpFrame
	if !uiprompt.IsQuestion(raw) || json.Unmarshal(raw, &f) != nil {
		return nil
	}
	return &f
}

// withdrawPayload 是撤回消息 `{"v":1,"kind":"withdraw","id","tag"}`：设备只在 tag 上仍显示着同一 id 的通知时撤掉它，
// 同一线程后来的通知不受影响。
func withdrawPayload(notificationID, tag string) ([]byte, error) {
	return json.Marshal(map[string]any{"v": 1, "kind": "withdraw", "id": notificationID, "tag": tag})
}

// applePush 判断 Web Push 端点是否属于 Apple（Safari）：Safari 不显示操作按钮，且每条推送都必须弹出通知。
func applePush(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "push.apple.com" || strings.HasSuffix(h, ".push.apple.com")
}

// unclear 报告 n 是不是和同一线程里另一件待批的看上去一模一样、又都没显示全（例如改同一个文件的两处，或两条长命令只有末尾
// 不同），或字面相同而原始请求不同（例如两条同名的线程），或原始请求很长、前 window 个字又都一样（见 sameHead）：分不清批的是哪一件，
// 要打开对话处理。seen 给出一件在那里实际显示的文字。内容全在、只是相同的不算：批哪一件都一样。
// 网页的 lib/inbox.ts 按同样的规则不列按钮。
func (s *Service) unclear(ctx context.Context, n db.Notification, c uiprompt.Choice, window int, seen func(json.RawMessage, uiprompt.Choice) string) (bool, error) {
	mine := seen(json.RawMessage(*n.Request), c)
	partial := c.Partial || !strings.Contains(mine, strings.TrimPrefix(c.DisplayText(), uiprompt.GateTitle))
	if !partial && c.Request == "" {
		return false, nil
	}
	open, err := s.st.Q.ListOpenNotificationRequests(ctx, *n.ThreadID)
	if err != nil {
		return false, err
	}
	for _, o := range open {
		other, ok := uiprompt.SingleChoice(json.RawMessage(o.Request), uiprompt.Labels{})
		if !ok || o.ID == n.ID {
			continue
		}
		if sameHead(c, other, window) || (partial || other.Request != c.Request) && seen(json.RawMessage(o.Request), other) == mine {
			return true, nil
		}
	}
	return false, nil
}

// requestWindow 是站内与 Telegram 比较两件原始请求时看的字数，pushWindow 是推送的：确认卡正文最多 2000 字、推送最多 maxPushBody 字，
// 各减去标题、开头与末尾说明占的。
const requestWindow = 2000 - 64

func pushWindow(c uiprompt.Choice) int {
	return maxPushBody - 128 - utf8Len(firstLine(c.Text))
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// sameHead 报告两张标题相同的确认卡，原始请求是不是都超过 window 个字、而前 window 个字又一样：差别在很后面，不在对话以外批。
func sameHead(a, b uiprompt.Choice, window int) bool {
	window = max(window, 0)
	ra, rb := []rune(a.Request), []rune(b.Request)
	return len(ra) > window && len(rb) >= window && string(ra[:window]) == string(rb[:window]) && firstLine(a.Text) == firstLine(b.Text)
}

// wholeText：站内显示全文。
func wholeText(_ json.RawMessage, c uiprompt.Choice) string { return c.Text }

// openInput 取一条还没答的 input 通知。不存在 → 404 not_found；不是待答请求 → 422 not_answerable；已在别处作答或取消 → 409 input_resolved，
// 没人答就过期 → 409 input_expired。
func (s *Service) openInput(ctx context.Context, id string, answerable func(json.RawMessage) bool) (db.Notification, error) {
	n, err := s.st.Q.GetNotification(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrNotFound
	}
	if err != nil {
		return n, err
	}
	if n.Kind != KindInput || n.ThreadID == nil || n.Request == nil || !answerable(json.RawMessage(*n.Request)) {
		return n, errNotAnswerable
	}
	if n.ResolvedAt != nil {
		if s.expired(ctx, n) {
			return n, errInputExpired
		}
		return n, errInputResolved
	}
	return n, nil
}

// Answer 以第 option 个选项（从 0 起）作答一条 input 通知对应的待答请求（推送通知上的操作按钮）。
// 通知的状态见 openInput；不是可一触作答的 → 422 not_answerable；序号越界 → 400 invalid_option；
// 线程服务的其它错误原样返回。成功时返回请求所在的线程 id。
func (s *Service) Answer(ctx context.Context, id string, option int) (string, error) {
	threadID, resp, err := s.prepareOption(ctx, id, option, false)
	if err != nil {
		return "", err
	}
	return s.respond(ctx, threadID, resp)
}

// PrepareHeldNotification 只把通知作答转成线程应答帧，不送出。与直接作答不同，能一触批准的审批也不能暂存。
func (s *Service) PrepareHeldNotification(ctx context.Context, id string, option *int, text *string) (string, json.RawMessage, error) {
	if (option == nil) == (text == nil) {
		return "", nil, &threads.Error{Code: "invalid_request", Message: "option 与 text 要恰好给一个"}
	}
	if text != nil {
		return s.prepareWritten(ctx, id, *text)
	}
	return s.prepareOption(ctx, id, *option, true)
}

func (s *Service) prepareOption(ctx context.Context, id string, option int, questionsOnly bool) (string, json.RawMessage, error) {
	var c uiprompt.Choice
	n, err := s.openInput(ctx, id, func(f json.RawMessage) bool {
		if questionsOnly && !uiprompt.IsQuestion(f) {
			return false
		}
		var ok bool
		c, ok = quickChoice(f)
		return ok
	})
	if err != nil {
		return "", nil, err
	}
	if option < 0 || option >= len(c.Options) || c.Grants(option) {
		return "", nil, errInvalidOption
	}
	if same, err := s.unclear(ctx, n, c, requestWindow, wholeText); err != nil {
		return "", nil, err
	} else if same {
		return "", nil, errNotAnswerable
	}
	resp, err := uiprompt.AnswerOption(json.RawMessage(*n.Request), option)
	if err != nil {
		return "", nil, errNotAnswerable
	}
	return *n.ThreadID, resp, nil
}

// maxWritten 是自己写的回答的字数上限，和提问卡一样。
const maxWritten = 4000

// AnswerWritten 以主人写的一段文字作答 agent 的提问（只有一题、能写字的）：选项多于三个、选项太长的也能这样答。
// 审批与确认不收文字 → 422 not_answerable；空白或过长 → 400 invalid_text；其余同 Answer。
func (s *Service) AnswerWritten(ctx context.Context, id, text string) (string, error) {
	threadID, resp, err := s.prepareWritten(ctx, id, text)
	if err != nil {
		return "", err
	}
	return s.respond(ctx, threadID, resp)
}

func (s *Service) prepareWritten(ctx context.Context, id, text string) (string, json.RawMessage, error) {
	if strings.TrimSpace(text) == "" || utf8Len(text) > maxWritten {
		return "", nil, errInvalidText
	}
	n, err := s.openInput(ctx, id, uiprompt.IsQuestion)
	if err != nil {
		return "", nil, err
	}
	resp, err := uiprompt.AnswerWritten(json.RawMessage(*n.Request), text)
	if err != nil {
		return "", nil, errNotAnswerable
	}
	return *n.ThreadID, resp, nil
}

// respond 把应答交给线程服务，成功时返回线程 id。
func (s *Service) respond(ctx context.Context, threadID string, resp json.RawMessage) (string, error) {
	switch err := s.th.UIResponse(ctx, threadID, resp); {
	case err == nil:
		return threadID, nil
	case errors.Is(err, threads.ErrUIResolved):
		return "", errInputResolved
	case errors.Is(err, threads.ErrUIExpired):
		return "", errInputExpired
	default:
		return "", err
	}
}

// expired 报告通知对应的请求是不是没有人作答就结束了。
func (s *Service) expired(ctx context.Context, n db.Notification) bool {
	return n.ThreadID != nil && n.RequestID != nil && s.th.UIExpired(ctx, *n.ThreadID, *n.RequestID)
}

// goneText 是已经结束的请求在渠道里的回话。
func (s *Service) goneText(ctx context.Context, n db.Notification) string {
	if s.expired(ctx, n) {
		return "expired"
	}
	return "answeredElsewhere"
}

// withdraw 向已收到某条带按钮推送或提问卡推送的订阅发撤回消息（请求已作答 / 取消）。尽力而为、不重试：撤回没送到时，
// 设备上过期的按钮作答会得到 409，提示「已在别处作答」。其余没带按钮的推送不撤回（Web Push 的静默推送有配额）。
func (s *Service) withdraw(ctx context.Context, notificationID string) {
	n, err := s.st.Q.GetNotification(ctx, notificationID)
	if err != nil {
		return
	}
	m := s.message(ctx, n, db.NotificationDelivery{})
	m.Resolved = false // 按发送时的样子判断那条推送是否带了按钮
	if _, _, ok := pushActions(m); !ok && !m.Question {
		return
	}
	dels, err := s.st.Q.ListDeliveriesByNotifications(ctx, []string{notificationID})
	if err != nil {
		slog.Warn("notify: 读取投递失败", "notification", notificationID, "err", err)
		return
	}
	m.Withdraw = true
	for _, d := range dels {
		if d.SubscriptionID == nil || d.Status != statusSent {
			continue
		}
		sub, err := s.st.Q.GetDeliverablePushSubscription(ctx, *d.SubscriptionID)
		if err != nil {
			continue
		}
		mk := s.pushSenders[sub.Kind]
		if mk == nil {
			continue
		}
		m.DeliveryID = d.ID
		s.sendWithdraw(ctx, mk(sub), m, sub.ID)
	}
}

// withdrawIfResolved 在一条带按钮或提问卡的推送刚送出后复查请求：发送期间已作答 / 取消（resolve 那时投递还没记成 sent，
// 不会撤回它）则补发撤回。
func (s *Service) withdrawIfResolved(ctx context.Context, sender Sender, m Message) {
	if _, _, ok := pushActions(m); !ok && !m.Question {
		return
	}
	n, err := s.st.Q.GetNotification(ctx, m.NotificationID)
	if err != nil || n.ResolvedAt == nil {
		return
	}
	m.Withdraw = true
	s.sendWithdraw(ctx, sender, m, "")
}

func (s *Service) sendWithdraw(ctx context.Context, sender Sender, m Message, subID string) {
	r := sender.Send(ctx, m)
	if r.Err == nil {
		return
	}
	if r.Gone && subID != "" {
		if _, err := s.st.Q.DeletePushSubscription(ctx, subID); err != nil {
			slog.Warn("notify: 删除失效推送订阅失败", "subscription", subID, "err", err)
		}
		return
	}
	slog.Info("notify: 撤回推送失败", "notification", m.NotificationID, "err", errorText(r.Err))
}
