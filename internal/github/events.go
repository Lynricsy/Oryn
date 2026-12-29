package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// WebhookMaxBody 是 webhook 请求体上限（REST 层用）。
const WebhookMaxBody = webhookMaxBody

// WebhookReadTimeout 是读一个 webhook 请求体的期限（REST 层用）：慢速上传不能无限期占着读体预算。
const WebhookReadTimeout = 30 * time.Second

const (
	// jobQueueSize 是后台任务队列的缓冲。
	jobQueueSize = 256
	// maxQueuedDeliveries 是队列中与处理中的投递数上限（队列与其他后台任务共用，投递最多占这么多）；
	// 恢复只领取这么多空位的投递 id，队列里只放 id，正文由 worker 处理时逐条读取。
	maxQueuedDeliveries = 64
	// recoverPage 是恢复时按游标分页读 pending 投递 id 的每页条数。
	recoverPage = 100
	// deliveryRetryBase 是可重试失败后同一投递下次处理的最短间隔，按失败次数翻倍。
	deliveryRetryBase = 30 * time.Second
	// webhookMaxInflight / webhookInflightBytes 是同时读体的 webhook 请求数与按声明长度（未声明按上限）计的在途字节预算：
	// 公开入口在验签前必须先读体，没有总量上限时并发大投递会在鉴权前累加堆内存。超出时立即 503，
	// 漏掉的投递由 hook 投递日志轮询补回。
	webhookMaxInflight   = 8
	webhookInflightBytes = 64 << 20
)

// ReserveWebhookBody 在读 webhook 请求体之前占用在途预算；n 是要读的字节上限。预算或并发已满时返回 false（调用方应
// 不读体直接拒绝）；成功时调用方读完体、处理完后调用 release。
func (s *Service) ReserveWebhookBody(n int64) (release func(), ok bool) {
	s.whMu.Lock()
	defer s.whMu.Unlock()
	if s.whN >= webhookMaxInflight || s.whBytes+n > webhookInflightBytes {
		return nil, false
	}
	s.whN++
	s.whBytes += n
	var once sync.Once
	return func() {
		once.Do(func() {
			s.whMu.Lock()
			s.whN--
			s.whBytes -= n
			s.whMu.Unlock()
		})
	}, true
}

// handler 处理一条投递。outcome 形如 "handled" / "ignored:<reason>"；err 非 nil 且 retryable(err) 时该投递稍后重试。
type handler func(ctx context.Context, action string, body []byte) (outcome string, err error)

// eventHandlers 是按事件名登记的处理器；各文件在 init 里用 on 登记，New 时绑定到服务实例。
var eventHandlers = map[string]func(s *Service, ctx context.Context, action string, body []byte) (string, error){}

// on 登记一个事件处理器（只在 init 里调用）。
func on(event string, h func(s *Service, ctx context.Context, action string, body []byte) (string, error)) {
	eventHandlers[event] = h
}

// bindHandlers 把登记的处理器绑定到 s。
func (s *Service) bindHandlers() map[string]handler {
	out := make(map[string]handler, len(eventHandlers))
	for ev, h := range eventHandlers {
		out[ev] = func(ctx context.Context, action string, body []byte) (string, error) { return h(s, ctx, action, body) }
	}
	return out
}

func init() {
	on("ping", func(*Service, context.Context, string, []byte) (string, error) { return "ignored:ping", nil })
	on("repository", (*Service).onRepository)
}

// WebhookTarget 是一次 webhook 请求按请求头认出的仓库 hook（尚未验签）。
type WebhookTarget struct{ row db.GithubHook }

// HandleWebhook 校验并受理一次投递；返回 HTTP 状态码（M15 步骤 1.3）。等同 LookupWebhook + AcceptWebhook。
func (s *Service) HandleWebhook(ctx context.Context, h http.Header, body []byte) int {
	t, code := s.LookupWebhook(ctx, h)
	if t == nil {
		return code
	}
	return s.AcceptWebhook(ctx, t, h, body)
}

// LookupWebhook 只凭请求头按 X-GitHub-Hook-ID（十进制）查 Oryn 管理的仓库 hook：不存在时返回 nil 与 401，
// REST 层据此在读体之前排除伪造或过期的投递；读库失败返回 nil 与 500。
func (s *Service) LookupWebhook(ctx context.Context, h http.Header) (*WebhookTarget, int) {
	row, found, err := s.hookOfRequest(ctx, h)
	switch {
	case err != nil:
		slog.Warn("github: 读取仓库 hook 失败", "err", err)
		return nil, http.StatusInternalServerError
	case !found:
		return nil, http.StatusUnauthorized
	}
	return &WebhookTarget{row: row}, 0
}

// AcceptWebhook 对 LookupWebhook 认出的 hook 验签并受理投递；返回 HTTP 状态码。
// 用该行的 secret 验 X-Hub-Signature-256，再要求 X-GitHub-Hook-Installation-Target-ID 等于该行的 repo_id；
// 任一不满足返回 401。验签通过后记 last_webhook_at。
func (s *Service) AcceptWebhook(ctx context.Context, t *WebhookTarget, h http.Header, body []byte) int {
	row := t.row
	secret, err := s.cfg.Box.Open(aadHookSecret(row.RepoID), row.SecretEnc)
	if err != nil {
		slog.Warn("github: 解密 hook secret 失败", "repo", row.FullName, "err", err)
		return http.StatusInternalServerError
	}
	if !validSignature(secret, h.Get("X-Hub-Signature-256"), body) ||
		h.Get("X-GitHub-Hook-Installation-Target-ID") != strconv.FormatInt(row.RepoID, 10) {
		return http.StatusUnauthorized
	}
	guid, event := h.Get("X-GitHub-Delivery"), h.Get("X-GitHub-Event")
	if guid == "" || event == "" {
		return http.StatusBadRequest
	}
	now := s.nowMs()
	if err := s.st.Q.TouchGithubHookWebhook(ctx, db.TouchGithubHookWebhookParams{LastWebhookAt: &now, RepoID: row.RepoID}); err != nil {
		slog.Warn("github: 记录 webhook 到达时间失败", "err", err)
	}
	s.ingest(ctx, guid, event, body, "webhook", row.RepoID)
	return http.StatusAccepted
}

// hookOfRequest 按 X-GitHub-Hook-ID 查 Oryn 管理的仓库 hook；头缺失、不是十进制或查不到时 found 为假。
func (s *Service) hookOfRequest(ctx context.Context, h http.Header) (row db.GithubHook, found bool, err error) {
	id, perr := strconv.ParseInt(h.Get("X-GitHub-Hook-ID"), 10, 64)
	if perr != nil || id <= 0 {
		return row, false, nil
	}
	row, err = s.st.Q.GetGithubHookByHookID(ctx, &id)
	if err != nil {
		if isNoRows(err) {
			return row, false, nil
		}
		return row, false, err
	}
	return row, len(row.SecretEnc) > 0, nil
}

// validSignature 校验 `sha256=<hex>` 形式的 HMAC-SHA256 签名。
func validSignature(secret []byte, header string, body []byte) bool {
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// ingest 是 webhook 与轮询共用的入口：按 guid 去重、落库、入队。repoID 非 0 时把最近投递记到该仓库的 hook 行。
func (s *Service) ingest(ctx context.Context, guid, event string, body []byte, src string, repoID int64) {
	now := s.nowMs()
	n, err := s.st.Q.InsertGithubDelivery(ctx, db.InsertGithubDeliveryParams{
		Guid: guid, Event: event, Source: src, Payload: body, ReceivedAt: now,
	})
	if err != nil {
		slog.Warn("github: 记录投递失败", "guid", guid, "err", err)
		return
	}
	if n == 0 {
		return // 重复投递
	}
	if repoID != 0 {
		if err := s.st.Q.TouchGithubHookDelivery(ctx, db.TouchGithubHookDeliveryParams{
			LastDeliveryAt: &now, LastDeliverySrc: &src, RepoID: repoID,
		}); err != nil {
			slog.Warn("github: 记录最近投递失败", "err", err)
		}
	}
	s.enqueueDelivery(guid, event)
}

// enqueue 把任务推进队列；队列满时放弃并返回 false（不阻塞）。
func (s *Service) enqueue(job func(ctx context.Context)) bool {
	select {
	case s.jobs <- job:
		return true
	default:
		return false
	}
}

// enqueueDelivery 把一条投递的处理推进队列（只带 guid 与事件名，正文由 process 处理时从库里读）；已在队列或处理中的
// guid 不重复入队。队列满、或投递已占满 maxQueuedDeliveries 时放弃：该行仍是 pending，留给下个恢复周期。
func (s *Service) enqueueDelivery(guid, event string) bool {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	if s.inflight[guid] || len(s.inflight) >= maxQueuedDeliveries {
		return false
	}
	s.inflight[guid] = true
	if !s.enqueue(func(ctx context.Context) { s.process(ctx, guid, event) }) {
		delete(s.inflight, guid)
		slog.Warn("github: 任务队列已满，投递留待恢复", "guid", guid)
		return false
	}
	return true
}

// recoverPending 把库里未结清、不在队列中、也不在重试退避期的投递重新入队：按 (received_at, rowid) 游标分页
// 只读 id，领满可用空位即停；正文不在这里读，内存与占用 SQLite 连接的时间都与空位数成正比，而不是与积压量成正比。
func (s *Service) recoverPending(ctx context.Context) {
	now := s.now()
	s.qmu.Lock()
	free := maxQueuedDeliveries - len(s.inflight)
	for guid, at := range s.retryAt {
		if !now.Before(at.Add(deliveryRetention)) {
			delete(s.retryAt, guid) // 行早已被保留期清理删掉
			s.leaveLocked(guid)
		}
	}
	s.qmu.Unlock()
	afterAt, afterSeq := int64(math.MinInt64), int64(0)
	for free > 0 {
		rows, err := s.st.Q.ListPendingGithubDeliveryRefs(ctx, db.ListPendingGithubDeliveryRefsParams{
			AfterAt: afterAt, AfterSeq: afterSeq, Lim: recoverPage,
		})
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("github: 读取待处理投递失败", "err", err)
			}
			return
		}
		for _, r := range rows {
			afterAt, afterSeq = r.ReceivedAt, r.Seq
			s.qmu.Lock()
			at, waiting := s.retryAt[r.Guid]
			busy := s.inflight[r.Guid]
			s.qmu.Unlock()
			if busy || (waiting && now.Before(at)) {
				continue
			}
			if !s.enqueueDelivery(r.Guid, r.Event) {
				return // 队列已满
			}
			if free--; free == 0 {
				return
			}
		}
		if len(rows) < recoverPage {
			return
		}
	}
}

// process 读出一条 pending 投递的正文，处理并写回结果。行已不是 pending（别处处理完、被清理）时什么也不做。
func (s *Service) process(ctx context.Context, guid, event string) {
	defer func() {
		s.qmu.Lock()
		delete(s.inflight, guid)
		s.qmu.Unlock()
	}()
	row, err := s.st.Q.GetGithubDelivery(ctx, guid)
	if isNoRows(err) {
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("github: 读取投递正文失败", "guid", guid, "err", err)
		}
		return // 保持 pending，下个恢复周期再来
	}
	state := row.Outcome
	reset, quota := strings.CutPrefix(state, quotaPrefix)
	if quota {
		reset, state, _ = strings.Cut(reset, ":")
	}
	if id, replay := strings.CutPrefix(state, replayPrefix); replay {
		ctx = context.WithValue(ctx, replayKey{}, id)
	} else if !quota && state != "pending" {
		return
	}
	body := row.Payload
	h, ok := s.handlers[event]
	if !ok {
		s.finish(ctx, guid, "ignored:event")
		return
	}
	var head struct {
		Action      string      `json:"action"`
		Repository  repoPayload `json:"repository"`
		Issue       struct{ Number int64 }
		PullRequest struct{ Number int64 } `json:"pull_request"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		s.finish(ctx, guid, "error:"+clip("invalid payload: "+err.Error(), 200))
		return
	}
	subject := subjectKey{head.Repository.ID, max(head.Issue.Number, head.PullRequest.Number)}
	if !orderedEvents[event] {
		subject = subjectKey{}
	}
	if behind, full := s.behind(subject, guid, event); behind {
		if full {
			s.dropIntake(ctx, row, subject, intakeFull)
		}
		return
	}
	if quota {
		ms, _ := strconv.ParseInt(reset, 10, 64)
		if s.now().Before(time.UnixMilli(ms)) {
			s.deferDelivery(subject, guid, event, time.UnixMilli(ms), true)
			return
		}
		if s.now().Sub(time.UnixMilli(row.ReceivedAt)) >= outboxMaxAge {
			s.dropIntake(ctx, row, subject, intakeExpired)
			return
		}
	}
	outcome, err := h(ctx, head.Action, body)
	if err == nil {
		s.finish(ctx, guid, outcome)
		return
	}
	if ctx.Err() != nil {
		return // 停机中：保持 pending，重启后恢复
	}
	if s.deferQuota(ctx, row, subject, err) {
		return
	}
	if retryable(err) || errors.Is(err, errUnverified) || subject.number != 0 && intakeReadFailed(err) {
		n, berr := s.st.Q.BumpGithubDeliveryAttempts(ctx, guid)
		if berr != nil {
			slog.Warn("github: 记录投递重试次数失败", "guid", guid, "err", berr)
			return
		}
		if n < maxDeliveryAttempts {
			wait := deliveryRetryBase << min(n-1, 10)
			s.deferDelivery(subject, guid, event, s.now().Add(wait), false)
			slog.Info("github: 投递处理失败，稍后重试", "guid", guid, "event", event, "attempts", n, "wait", wait, "err", err)
			return
		}
		if errors.Is(err, errUnverified) { // 一直查不到作者的权限：按外部处理，不丢掉事件
			if outcome, err = h(withLastTry(ctx), head.Action, body); err == nil {
				s.finish(ctx, guid, outcome)
				return
			}
			if ctx.Err() != nil || s.deferQuota(ctx, row, subject, err) {
				return
			}
		}
	}
	slog.Warn("github: 投递处理失败", "guid", guid, "event", event, "err", err)
	if subject.number != 0 && intakeReadFailed(err) {
		s.dropIntake(ctx, row, subject, intakeStore)
		return
	}
	s.finish(ctx, guid, "error:"+clip(err.Error(), 200))
}

func (s *Service) finish(ctx context.Context, guid, outcome string) {
	if err := s.st.Q.FinishGithubDelivery(ctx, db.FinishGithubDeliveryParams{Outcome: outcome, Guid: guid}); err != nil && ctx.Err() == nil {
		slog.Warn("github: 写回投递结果失败", "guid", guid, "err", err)
	}
	s.qmu.Lock()
	delete(s.retryAt, guid)
	next, ok := s.leaveLocked(guid)
	s.qmu.Unlock()
	if ok {
		s.enqueueDelivery(next.guid, next.event)
	}
}

// orderedEvents 是同一个 issue / PR 上必须按先后处理的事件：前一条还在重试时，后一条（如「刚才那条不做了」）不能先生效。
var orderedEvents = map[string]bool{"issues": true, "issue_comment": true, "pull_request_review": true, "pull_request_review_comment": true}

// subjectKey 是事件所在的 issue / PR；number 为 0 表示不排队。
type subjectKey struct{ repoID, number int64 }

type waitingDelivery struct {
	guid, event string
	quota       bool
}

// 未完成状态：pending、replay:<重放编号>、quota:<毫秒>[:replay:<重放编号>]。
const (
	quotaPrefix  = "quota:"
	replayPrefix = "replay:"
)

type replayKey struct{}

func (s *Service) deferQuota(ctx context.Context, row db.GithubDelivery, k subjectKey, err error) bool {
	at, ok := s.quotaReset(err)
	if !ok {
		return false
	}
	deadline := time.UnixMilli(row.ReceivedAt).Add(outboxMaxAge)
	if !s.now().Before(deadline) {
		s.dropIntake(ctx, row, k, intakeExpired)
		return true
	}
	if at.After(deadline) {
		at = deadline
	}
	state := quotaPrefix + strconv.FormatInt(at.UnixMilli(), 10)
	if id, replay := ctx.Value(replayKey{}).(string); replay {
		state += ":" + replayPrefix + id
	}
	if err := s.st.Q.FinishGithubDelivery(ctx, db.FinishGithubDeliveryParams{Guid: row.Guid, Outcome: state}); err != nil {
		slog.Warn("github: 记录额度恢复时间失败", "guid", row.Guid, "err", err)
	}
	s.deferDelivery(k, row.Guid, row.Event, at, true)
	return true
}

func (s *Service) deferDelivery(k subjectKey, guid, event string, at time.Time, quota bool) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	s.retryAt[guid] = at
	if k.number == 0 {
		return
	}
	if s.waiting == nil {
		s.waiting = map[subjectKey][]waitingDelivery{}
	}
	if len(s.waiting[k]) == 0 {
		s.waiting[k] = []waitingDelivery{{guid: guid, event: event}}
	}
	s.waiting[k][0].quota = quota
}

// behind 报告同一个 issue / PR 前面还有没处理完的事件；有时把这条排到它后面。
func (s *Service) behind(k subjectKey, guid, event string) (behind, full bool) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	line := s.waiting[k]
	if k.number == 0 || len(line) == 0 || line[0].guid == guid {
		return false, false
	}
	if !slices.ContainsFunc(line, func(w waitingDelivery) bool { return w.guid == guid }) {
		if line[0].quota && len(line) >= maxPerLinkPerHour {
			return true, true
		}
		s.waiting[k] = append(line, waitingDelivery{guid: guid, event: event})
	}
	s.retryAt[guid] = s.retryAt[line[0].guid]
	return true, false
}

// leaveLocked 把处理完的（或行已被清理的）事件移出排队；它原来排在最前时返回接着处理的一条。调用方持有 s.qmu。
func (s *Service) leaveLocked(guid string) (next waitingDelivery, ok bool) {
	for k, line := range s.waiting {
		i := slices.IndexFunc(line, func(w waitingDelivery) bool { return w.guid == guid })
		if i < 0 {
			continue
		}
		if line = slices.Delete(line, i, i+1); len(line) == 0 {
			delete(s.waiting, k)
			return next, false
		}
		s.waiting[k] = line
		delete(s.retryAt, line[0].guid)
		return line[0], i == 0
	}
	return next, false
}

// clip 把字符串截到至多 n 个字符。
func clip(v string, n int) string {
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	r := []rune(v)
	return string(r[:n])
}

// Run 运行后台循环直到 ctx 结束：任务队列、恢复待处理投递与轮询 hook 投递日志、每 hookSyncInterval 校正仓库 hook 并补登记
// 对象级 watch、每 restPollInterval 做一轮 REST 轮询、每 pullRecheckInterval 核对 PR 状态、回流、每 scanInterval 扫描任务时限与到期的自动关闭、每小时清理。
func (s *Service) Run(ctx context.Context) {
	const loops = 8
	done := make(chan struct{}, loops)
	loop := func(every time.Duration, now bool, f func(ctx context.Context)) {
		defer func() { done <- struct{}{} }()
		t := time.NewTicker(every)
		defer t.Stop()
		if now {
			f(ctx)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				f(ctx)
			}
		}
	}
	s.recoverPending(ctx) // 上次没处理完的先入队，排在启动后新来的前面
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-s.jobs:
				job(ctx)
			}
		}
	}()
	go loop(s.cfg.PollInterval, true, func(ctx context.Context) {
		s.recoverPending(ctx)
		s.pollHooks(ctx)
	})
	go loop(hookSyncInterval, true, func(ctx context.Context) {
		// 先按仓库地址重新绑定（跟随改名、重试此前读不到的仓库），再校正 hook，最后为 hook 不可用的仓库补登记对象级 watch
		if err := errors.Join(s.BindProjects(ctx), s.ResyncHooks(ctx), s.backfillWatches(ctx)); err != nil && ctx.Err() == nil {
			slog.Warn("github: 同步项目绑定、仓库 hook 与对象 watch 失败", "err", err)
		}
	})
	go loop(restPollInterval, false, s.pollWatches)
	go loop(pullRecheckInterval, false, s.recheckPulls) // 不在启动时跑：停机期间的事件先由 pollHooks 补上
	go loop(s.cfg.FlushInterval, false, func(ctx context.Context) {
		s.flush(ctx)
		s.tellHeldOver(ctx, false)
	})
	go loop(time.Hour, true, s.cleanup)
	go loop(scanInterval, false, s.scan)
	for range loops {
		<-done
	}
	s.tellHeldOver(context.WithoutCancel(ctx), true) // 还没说的总数只在内存里
}

// cleanup 是每小时的清理：过期的一次性 state、超过保留期的投递记录、已投递的回流行、自身写入记录与审计、按人限流记录、
// 终态的发布行（进行中的版本不删，见 DeleteGithubReleasesBefore 的 WHERE）。
func (s *Service) cleanup(ctx context.Context) {
	now := s.now()
	if err := s.st.Q.DeleteExpiredGithubStates(ctx, now.UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("github: 清理过期 state 失败", "err", err)
	}
	if err := s.st.Q.DeleteGithubDeliveriesBefore(ctx, now.Add(-deliveryRetention).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("github: 清理投递记录失败", "err", err)
	}
	before := now.Add(-deliveryRetention).UnixMilli()
	if err := s.st.Q.DeleteGithubOutboxBefore(ctx, &before); err != nil && ctx.Err() == nil {
		slog.Warn("github: 清理回流记录失败", "err", err)
	}
	s.cleanupSelfWrites(ctx, now)
	s.cleanupSenderRuns(ctx, now)
	if err := s.st.Q.DeleteGithubReleasesBefore(ctx, now.Add(-releaseRetention).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("github: 清理发布记录失败", "err", err)
	}
}

// ---------- 本步的处理器 ----------

type senderPayload struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (s *Service) onRepository(ctx context.Context, action string, body []byte) (string, error) {
	if action != "renamed" && action != "transferred" {
		return "ignored:action", nil
	}
	var p struct {
		Repository repoPayload `json:"repository"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return "", err
	}
	if p.Repository.ID == 0 || p.Repository.FullName == "" {
		return "ignored:payload", nil
	}
	// 通知可能迟到或乱序，只用编号触发刷新，不把载荷里的旧名字写回项目。
	prjs, err := s.st.Q.ListProjectsByGithubRepoAny(ctx, &p.Repository.ID)
	if err != nil {
		return "", err
	}
	for _, prj := range prjs {
		if err := s.BindProject(ctx, prj.ID); err != nil {
			return "", err
		}
	}
	return "handled", nil
}
