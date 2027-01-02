package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// Message 是交给发送方的一条消息。
type Message struct {
	// Kind 为 done / input / error / budget，渠道测试为 test。
	NotificationID, DeliveryID, Kind, ThreadID string
	// Link 是没有线程的通知的站内路径（如 /stats/usage、/settings/automations）；有线程时为空。
	Link string
	// Path 是点击的站内落点：线程通知见 threadPath（专职 Bot 的对话落到助手页），没有线程的为 Link（空时 "/"）。
	// 空串（测试消息、单测直接构造的消息）时 pushTag 按 ThreadID / Link 回落。
	Path string
	// URL = PublicURL + Path（测试消息为 PublicURL）。
	Title, Body, URL string
	// Request 是 input 时的请求帧（extension_ui_request 或 plan_proposal）。
	Request json.RawMessage
	// Locale 是渠道语言（推送订阅为主人的界面语言）。
	Locale string
	// CreatedAt 是通知创建时间（毫秒）。
	CreatedAt int64
	// Resolved 表示 input 的请求已作答 / 取消：推送不再带操作按钮。
	Resolved bool
	// Unclear 表示推送上看不出它和同一线程里另一件待批的有什么不同：不带操作按钮。
	Unclear bool
	// Question 表示这是 Space 提问卡的通知：没有按钮，解决后同样撤回。
	Question bool
	// Withdraw 表示这是撤回消息（推送订阅专用，见 withdrawPayload）：只撤掉设备上仍显示的该条通知。
	Withdraw bool
	// Avatar 是通知发送者的头像元数据（推送与移动客户端 MessagingStyle / 通信通知使用）。
	Avatar *apigen.NotificationAvatar
}

// Result 是一次发送的结果。
type Result struct {
	// Ref 是渠道侧引用（telegram 的 "<chat>:<message>"）。
	Ref string
	// Retry 表示可重试的失败。
	Retry      bool
	RetryAfter time.Duration
	// Gone 表示目标已失效（webpush 404 / 410）：删除订阅。
	Gone bool
	Err  error
}

// Sender 发送一条消息。
type Sender interface {
	Send(ctx context.Context, m Message) Result
}

const (
	statusPending = "pending"
	statusSent    = "sent"
	statusFailed  = "failed"

	maxAttempts  = 4
	expireAfter  = time.Hour
	maxErrorLen  = 500
	fallbackWake = 30 * time.Second
	batchSize    = 50

	// stallMin / stallMax 是一轮投递没有任何进展（读库或写投递结果失败）时的退避区间：从 1 秒起翻倍，
	// 封顶为常规的兜底唤醒间隔。期间不响应新通知的唤醒，否则持续写库失败时每条新通知都会触发一轮空转。
	stallMin = time.Second
	stallMax = fallbackWake
	// maxUnsaved 是「已发出、结果尚未写进库」的投递在内存里最多记多少条；超出后不再记（退回为重发），
	// 避免数据库长期故障时内存随待投递数无界增长。
	maxUnsaved = 1024
)

// backoff 是第 1 / 2 / 3 次失败后的重试间隔。
var backoff = []time.Duration{10 * time.Second, 60 * time.Second, 5 * time.Minute}

func (s *Service) registerSenders() {
	s.senders = map[string]func(db.NotificationChannel, []byte) (Sender, error){
		"webhook":  s.webhookSender,
		"ntfy":     s.ntfySender,
		"bark":     s.barkSender,
		"telegram": s.telegramSender,
	}
	s.pushSenders = map[string]func(db.PushSubscription) Sender{
		"webpush": s.webpushSender,
	}
	if s.gatewayEnabled() {
		s.pushSenders[kindGateway] = s.gatewaySender
	}
}

func (s *Service) deliverLoop(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var stall time.Duration
	for {
		due, progressed, err := s.deliverDue(ctx)
		if ctx.Err() != nil {
			return
		}
		wait, stalled := nextDeliverWait(due, progressed, err, stall)
		if stalled {
			stall = wait
			slog.Warn("notify: 投递无进展，退避后重试", "due", due, "wait", wait, "err", err)
		} else {
			stall = 0
			if due >= batchSize {
				continue
			}
			if next, err := s.st.Q.GetNextNotificationDeliveryAt(ctx); err == nil && next > 0 {
				wait = min(wait, max(time.Duration(next-s.now())*time.Millisecond, 0))
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
		wake := s.deliverWake
		if stalled {
			wake = nil // 退避期间新通知不提前唤醒
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-timer.C:
		}
	}
}

// nextDeliverWait 按一轮投递的结果决定下一轮：读库失败，或有到期投递却一条也没推进（结果写不进库），
// 视为卡住，按 stall 翻倍退避（stalled = true）；否则返回常规的兜底间隔，由调用方再按最早到期时间收紧。
// 只看「查到几条」会在写库失败时零延迟重读同一批（行的到期时间没变），把数据库故障放大成热循环。
func nextDeliverWait(due, progressed int, err error, stall time.Duration) (wait time.Duration, stalled bool) {
	if err != nil || (due > 0 && progressed == 0) {
		return min(max(stall*2, stallMin), stallMax), true
	}
	return fallbackWake, false
}

// DeliverDue 处理一批到期的待投递（≤50 条），返回其中状态已落库（或行已不在）的条数与第一个数据库错误。
func (s *Service) DeliverDue(ctx context.Context) (int, error) {
	_, progressed, err := s.deliverDue(ctx)
	return progressed, err
}

// maxDeliverWorkers 是单轮投递跨不同渠道 / 订阅的最大并发数（NT1-02）：
// 同一目标仍串行保序，避免单个慢目标队头阻塞其他渠道与推送设备。
const maxDeliverWorkers = 8

func deliveryTargetKey(d db.NotificationDelivery) string {
	switch {
	case d.ChannelID != nil:
		return "ch:" + *d.ChannelID
	case d.SubscriptionID != nil:
		return "sub:" + *d.SubscriptionID
	default:
		return "id:" + d.ID
	}
}

// deliverDue 是 DeliverDue 的实现，另返回查到的到期条数（满批时调用方立即再取下一批）。
// 发送在写投递结果之前：结果写库失败时把它记在 unsaved 里，下一轮只重试写库、不再重发，
// 本地记账失败不会变成对推送端的重复发送。整轮持 deliverMu，同一投递不会被并发的两轮各发一次。
func (s *Service) deliverDue(ctx context.Context) (due, progressed int, firstErr error) {
	s.deliverMu.Lock()
	defer s.deliverMu.Unlock()
	var resMu sync.Mutex
	fail := func(err error) {
		resMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		resMu.Unlock()
	}
	now := s.now()
	rows, err := s.st.Reader().ListDueNotificationDeliveries(ctx, now)
	if err != nil {
		slog.Warn("notify: 读取待投递失败", "err", err)
		return 0, 0, err
	}
	if len(rows) <= 1 {
		for _, d := range rows {
			if ctx.Err() != nil {
				return len(rows), progressed, ctx.Err()
			}
			ok, err := s.deliverOne(ctx, now, d)
			if err != nil {
				fail(err)
			}
			if ok {
				progressed++
			}
		}
		return len(rows), progressed, firstErr
	}
	// 按投递目标分组：同目标内保持 FIFO 顺序，不同目标有限并发。
	order := make([]string, 0, len(rows))
	groups := make(map[string][]db.NotificationDelivery, len(rows))
	for _, d := range rows {
		k := deliveryTargetKey(d)
		if _, exists := groups[k]; !exists {
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
	}
	if len(order) == 1 {
		for _, d := range rows {
			if ctx.Err() != nil {
				return len(rows), progressed, ctx.Err()
			}
			ok, err := s.deliverOne(ctx, now, d)
			if err != nil {
				fail(err)
			}
			if ok {
				progressed++
			}
		}
		return len(rows), progressed, firstErr
	}
	workers := min(len(order), maxDeliverWorkers)
	ch := make(chan []db.NotificationDelivery, len(order))
	for _, k := range order {
		ch <- groups[k]
	}
	close(ch)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for batch := range ch {
				for _, d := range batch {
					if ctx.Err() != nil {
						fail(ctx.Err())
						return
					}
					ok, err := s.deliverOne(ctx, now, d)
					if err != nil {
						fail(err)
					}
					if ok {
						resMu.Lock()
						progressed++
						resMu.Unlock()
					}
				}
			}
		}()
	}
	wg.Wait()
	return len(rows), progressed, firstErr
}

// deliverOne 投递一条；ok 表示这条已离开待投递集合（结果已落库，或行已随通知 / 渠道删除）。
func (s *Service) deliverOne(ctx context.Context, now int64, d db.NotificationDelivery) (ok bool, err error) {
	s.unsavedMu.Lock()
	r, saved := s.unsaved[d.ID]
	s.unsavedMu.Unlock()
	if saved {
		// 上一轮已经发出、只是结果没写进库：只补写结果
		return s.settle(d, func() error { return s.applyResult(ctx, d, r) })
	}
	rq := s.st.Reader()
	n, err := rq.GetNotification(ctx, d.NotificationID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil // 通知已被删除（投递行随之级联删除）
	}
	if err != nil {
		return false, err
	}
	if now-n.CreatedAt > expireAfter.Milliseconds() {
		return s.settle(d, func() error { return s.finish(ctx, d, statusFailed, d.Attempts, "expired", "") })
	}
	m := s.message(ctx, n, d)
	if m.Question && m.Resolved {
		// 还没发出（渠道暂时失败、等着重试）就已经答完或撤回：不再打扰
		return s.settle(d, func() error { return s.finish(ctx, d, statusFailed, d.Attempts, "resolved", "") })
	}
	var sender Sender
	switch {
	case d.ChannelID != nil:
		ch, err := rq.GetNotificationChannel(ctx, *d.ChannelID)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil // 渠道已删除（投递行随之级联删除）
		}
		if err != nil {
			return false, err
		}
		if !ch.Enabled {
			return s.settle(d, func() error { return s.finish(ctx, d, statusFailed, d.Attempts, "channel disabled", "") })
		}
		m.Locale = ch.Locale
		sender, err = s.channelSender(ch)
		if err != nil {
			return s.settle(d, func() error { return s.applyResult(ctx, d, Result{Err: err}) })
		}
	case d.SubscriptionID != nil:
		sub, err := rq.GetDeliverablePushSubscription(ctx, *d.SubscriptionID)
		if errors.Is(err, sql.ErrNoRows) {
			// 订阅仍在却查不到 = 所属设备已吊销（订阅被删时投递行已级联删除）：取消，不再发送
			return s.settle(d, func() error { return s.finish(ctx, d, statusFailed, d.Attempts, "subscription owner revoked", "") })
		}
		if err != nil {
			slog.Warn("notify: 读取推送订阅失败", "subscription", *d.SubscriptionID, "err", err)
			return false, err
		}
		m.Locale = s.st.OwnerText(ctx, "zh-CN", "en")
		if c, ok := quickChoice(m.Request); ok && c.Approval() && n.ThreadID != nil {
			same, err := s.unclear(ctx, n, c, pushWindow(c), func(_ json.RawMessage, c uiprompt.Choice) string {
				return approvalText(m.Locale, c, maxPushBody)
			})
			m.Unclear = same || err != nil
		}
		mk := s.pushSenders[sub.Kind]
		if mk == nil {
			return s.settle(d, func() error { return s.finish(ctx, d, statusFailed, d.Attempts, "unsupported subscription", "") })
		}
		sender = mk(sub)
	default:
		// 两个目标都为空的行永远发不出去：记失败，否则它每轮都留在到期集合里
		return s.settle(d, func() error { return s.finish(ctx, d, statusFailed, d.Attempts, "no target", "") })
	}
	renderRecoveryMessage(&m, n, s.now())
	r = sender.Send(ctx, m)
	ok, err = s.settle(d, func() error { return s.applyResult(ctx, d, r) })
	if err != nil {
		s.unsavedMu.Lock()
		if len(s.unsaved) < maxUnsaved {
			s.unsaved[d.ID] = r
		}
		s.unsavedMu.Unlock()
	}
	if r.Err == nil && d.SubscriptionID != nil {
		s.withdrawIfResolved(ctx, sender, m)
	}
	// 发送期间才认出 ask 或更新额度时，编辑事件还没有 Telegram 消息号。
	if r.Err == nil && err == nil && d.Target == "telegram" && n.Request != nil {
		ask := n.Kind == KindInput && !uiprompt.IsQuestion(m.Request) && omprpc.FormHTML(m.Request) != ""
		if ask || n.Kind == KindError {
			if fresh, err := rq.GetNotification(ctx, n.ID); err == nil && fresh.ResolvedAt == nil && (fresh.Request == nil && n.Kind == KindError || fresh.Request != nil && *fresh.Request != *n.Request) {
				s.scheduleTelegramEdit(ctx, d.ID)
			}
		}
	}
	return ok, err
}

// settle 执行一次写投递结果；成功即清掉该投递的未落库记录。
func (s *Service) settle(d db.NotificationDelivery, write func() error) (bool, error) {
	if err := write(); err != nil {
		slog.Warn("notify: 写入投递结果失败", "delivery", d.ID, "err", err)
		return false, err
	}
	s.unsavedMu.Lock()
	delete(s.unsaved, d.ID)
	s.unsavedMu.Unlock()
	return true, nil
}

// pathOnly 去掉站内地址的参数与片段。
func pathOnly(link string) string {
	if i := strings.IndexAny(link, "?#"); i >= 0 {
		return link[:i]
	}
	return link
}

func (s *Service) message(ctx context.Context, n db.Notification, d db.NotificationDelivery) Message {
	m := Message{NotificationID: n.ID, DeliveryID: d.ID, Kind: n.Kind, Title: n.Title, Body: n.Body, CreatedAt: n.CreatedAt, Resolved: n.ResolvedAt != nil, Question: questionIDs(n) != nil}
	avatars := s.newAvatarResolver()
	if n.ThreadID != nil {
		m.ThreadID = *n.ThreadID
	} else if n.Link != nil && *n.Link != "" {
		m.Link = *n.Link
	}
	if m.ThreadID != "" || m.Link != "" {
		m.Path = avatars.path(ctx, n.ThreadID, n.Link)
		m.URL = strings.TrimRight(s.cfg.PublicURL, "/") + m.Path
	}
	if m.ThreadID == "" { // 手机客户端只认不带参数的站内路径，否则点开只到首页
		m.Link, m.Path = pathOnly(m.Link), pathOnly(m.Path)
	}
	if n.Kind == KindInput && n.Request != nil {
		m.Request = json.RawMessage(*n.Request)
	}
	m.Avatar = avatars.resolve(ctx, n)
	return m
}

// channelSender 解密渠道配置并构造发送方。
func (s *Service) channelSender(ch db.NotificationChannel) (Sender, error) {
	mk := s.senders[ch.Kind]
	if mk == nil {
		return nil, fmt.Errorf("unknown channel kind %q", ch.Kind)
	}
	cfg, err := s.openConfig(ch)
	if err != nil {
		return nil, err
	}
	return mk(ch, cfg)
}

// applyResult 按发送结果推进投递：成功 → sent；可重试且未用尽 → 按退避重排；否则 → failed。
// 返回写投递行的错误（渠道 / 订阅上的最近错误只是展示用，写失败不算）。
func (s *Service) applyResult(ctx context.Context, d db.NotificationDelivery, r Result) error {
	attempts := d.Attempts + 1
	now := s.now()
	if r.Err == nil {
		if err := s.finish(ctx, d, statusSent, attempts, "", r.Ref); err != nil {
			return err
		}
		if d.ChannelID != nil {
			_ = s.st.Q.SetNotificationChannelError(ctx, db.SetNotificationChannelErrorParams{ID: *d.ChannelID})
		}
		if d.SubscriptionID != nil {
			_ = s.st.Q.SetPushSubscriptionResult(ctx, db.SetPushSubscriptionResultParams{LastSuccessAt: &now, ID: *d.SubscriptionID})
		}
		return nil
	}
	msg := errorText(r.Err)
	if d.ChannelID != nil {
		_ = s.st.Q.SetNotificationChannelError(ctx, db.SetNotificationChannelErrorParams{LastError: &msg, ID: *d.ChannelID})
	}
	if d.SubscriptionID != nil {
		if r.Gone {
			ferr := s.finish(ctx, d, statusFailed, attempts, msg, "")
			// 订阅已失效：删除（其投递行随外键级联删除）。行已记失败或已随订阅删掉，都不需要再补写
			if _, err := s.st.Q.DeletePushSubscription(ctx, *d.SubscriptionID); err != nil {
				slog.Warn("notify: 删除失效推送订阅失败", "subscription", *d.SubscriptionID, "err", err)
				return ferr
			}
			return nil
		}
		_ = s.st.Q.SetPushSubscriptionResult(ctx, db.SetPushSubscriptionResultParams{LastError: &msg, ID: *d.SubscriptionID})
	}
	if r.Retry && attempts < maxAttempts {
		delay := backoff[attempts-1]
		if r.RetryAfter > delay {
			delay = min(r.RetryAfter, backoff[len(backoff)-1])
		}
		return s.st.Q.RescheduleNotificationDelivery(ctx, db.RescheduleNotificationDeliveryParams{
			Attempts: attempts, NextAttemptAt: now + delay.Milliseconds(), LastError: &msg, ID: d.ID,
		})
	}
	return s.finish(ctx, d, statusFailed, attempts, msg, "")
}

func (s *Service) finish(ctx context.Context, d db.NotificationDelivery, status string, attempts int64, errMsg, ref string) error {
	p := db.FinishNotificationDeliveryParams{Status: status, Attempts: attempts, FinishedAt: s.now(), ID: d.ID}
	if errMsg != "" {
		p.LastError = &errMsg
	}
	if ref != "" {
		p.ExternalRef = &ref
	}
	return s.st.Q.FinishNotificationDelivery(ctx, p)
}

// httpResult 按 HTTP 状态归类：2xx 成功；408、429、5xx 可重试（429 / 503 采信 Retry-After 秒数）；其余 4xx 不重试。
func httpResult(resp *http.Response, body []byte) Result {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return Result{}
	}
	err := fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(body)), 200))
	r := Result{Err: err}
	switch {
	case resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
		r.Retry = true
		r.RetryAfter = retryAfter(resp.Header)
	}
	return r
}

// retryAfter 读取 Retry-After 的秒数（HTTP 日期形式与非法值按 0 处理）。
func retryAfter(h http.Header) time.Duration {
	if sec, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && sec > 0 {
		return time.Duration(sec) * time.Second
	}
	return 0
}

// netResult 是请求未得到响应（网络错误 / 超时）的结果：可重试。错误里的 URL 已脱敏（见 redactURLError）。
func netResult(err error) Result {
	err = redactURLError(err)
	if errors.Is(err, context.Canceled) {
		return Result{Err: err}
	}
	return Result{Err: err, Retry: true}
}

// errorText 是写入 last_error 并回显给客户端的错误文本：URL 脱敏后截断。
func errorText(err error) string {
	return truncate(redactURLError(err).Error(), maxErrorLen)
}

// redactURLError 把错误链里 *url.Error 携带的 URL 换成只有 scheme + host 的形式：Webhook / ntfy / Bark /
// Web Push 的 URL 路径与查询串本身就是凭据（Go 只去掉 userinfo 里的密码）。错误链保留（errors.Is / As 仍可用）。
func redactURLError(err error) error {
	var ue *url.Error
	if err == nil || !errors.As(err, &ue) || ue.URL == "" {
		return err
	}
	msg := strings.ReplaceAll(err.Error(), strconv.Quote(ue.URL), strconv.Quote(schemeHost(ue.URL)))
	// 兜底：URL 未经引号出现在消息里（外层包装自行拼接）
	msg = strings.ReplaceAll(msg, ue.URL, schemeHost(ue.URL))
	return &redactedError{msg: msg, err: err}
}

// schemeHost 返回 URL 的 "scheme://host"；无法解析时返回占位符。
func schemeHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "[redacted-url]"
	}
	return u.Scheme + "://" + u.Host
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// truncate 按字符截断到 n 个字符（超出时以 "…" 结尾）。
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
