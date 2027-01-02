// Package notify 是通知服务（M5 计划 3.2–3.6）：把线程事件（Observer）去抖成通知，落库后按渠道与推送订阅投递，
// 失败重试并留记录；Telegram 渠道另做长轮询，支持在 Telegram 里作答 ask 与回复即发消息（忙时 steer、否则 prompt）。
//
// 并发约定：
//   - Observer 回调在线程服务持有线程锁时同步调用：只操作内存（定时器、未读集合）并入队，不碰库、不回调线程服务。
//   - 入队的事件由单个 goroutine 顺序处理（生成通知、解决待答、标记已读）；投递由另一个 goroutine 推进，
//     二者都可由测试同步驱动（export_test.go），测试不 sleep。
package notify

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/pushproto"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
	"github.com/Lynricsy/Oryn/internal/webpush"
)

// Threads 是通知服务需要的线程能力（threads.Service 实现）。
type Threads interface {
	Get(ctx context.Context, id string) (apigen.Thread, error)
	TelegramCommand(ctx context.Context, threadID, key string, frame json.RawMessage, reply func(json.RawMessage)) error
	UIResponse(ctx context.Context, threadID string, frame json.RawMessage) error
	// UIExpired 报告请求是不是没有人作答就结束了。
	UIExpired(ctx context.Context, threadID, requestID string) bool
}

// Broadcaster 把应用内通知推给已登录的客户端（realtime hub 实现）。
type Broadcaster interface {
	Notification(n apigen.Notification)
	// NotificationsRead 广播已读：id 非空 = 只这一条；threadID 非空 = 该线程；都为空 = 全部。
	NotificationsRead(threadID, id string)
	// NotificationsResolved 广播 input 通知对应的请求已解决（作答 / 取消 / 随 agent 重启消失）。
	NotificationsResolved(ids []string, at int64, reason apigen.WsServerNotificationsResolvedReason)
}

// Config 是通知服务参数。
type Config struct {
	// PublicURL 是主站地址：渠道消息里的线程链接 = PublicURL + "/t/" + 线程 id。
	PublicURL string
	// DataDir 存放 vapid.key 与（启用网关时）push-gateway.key。
	DataDir string
	// Box 加解密渠道配置（与密钥库同一把主密钥）。
	Box *secrets.Box
	// Now 默认 time.Now。
	Now func() time.Time
	// AfterFunc 默认 time.AfterFunc；测试注入以手动触发。
	AfterFunc func(d time.Duration, f func()) (stop func())
	// HTTP 是渠道请求的客户端（默认超时 15s）。
	HTTP *http.Client
	// PollHTTP 是 Telegram getUpdates 的客户端（默认超时 70s）。
	PollHTTP *http.Client
	// DoneDelay / InputDelay 是去抖时长（默认 3s / 2s）；TitleWait 是首轮无标题线程等待自动命名的最长时间（默认 8s）；
	// AdvisorWait 是完成通知等待 advisor 全部表态的最长时间（默认 90s，见 threads/advisor.go）。
	DoneDelay, InputDelay, TitleWait, AdvisorWait time.Duration
	// Presence 与线程服务共用。活跃信号默认 60 秒失效，仅手机前台在看时待答最多缓推 30 秒。
	Presence                            *threads.Presence
	PresenceIdle, MobileForegroundGrace time.Duration
	// Gateway 是官方推送网关参数；Gateway.Origin 为空 = 关闭网关（不登记、不投递 gateway 订阅）。
	Gateway GatewayConfig
	// RoomWatched 报告主人是否正打开着房间（realtime Hub 的 room.watch，M46）；为真时不发该房间的通知。可为 nil。
	RoomWatched func(roomID string) bool
	// Summary 是通知摘要的模型入口（见 summary.go）；nil = 不提供该功能。开关与超时存在 owner 表里，每次现读。
	Summary SummaryModel
}

const (
	defaultDoneDelay   = 3 * time.Second
	defaultInputDelay  = 2 * time.Second
	defaultTitleWait   = 8 * time.Second
	defaultAdvisorWait = 90 * time.Second
	httpTimeout        = 15 * time.Second
	pollTimeout        = 70 * time.Second
	retention          = 30 * 24 * time.Hour
	cleanupEvery       = time.Hour
)

// 通知种类。
const (
	KindDone  = "done"
	KindInput = "input"
	KindError = "error"
	// KindBudget 是预算告警（没有线程）。
	KindBudget = "budget"
	// KindTest 是渠道「测试」的内部种类（不落库）。
	KindTest = "test"
)

// Error 是带 HTTP 状态与错误码的业务错误，API 层原样转成 {code, message}。
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errInvalidChannel(format string, a ...any) error {
	return &Error{Status: http.StatusBadRequest, Code: "invalid_channel", Message: fmt.Sprintf(format, a...)}
}

// ErrNotFound 表示渠道 / 订阅不存在。
var ErrNotFound = &Error{Status: http.StatusNotFound, Code: "not_found", Message: "not found"}

// Service 是通知服务。
type Service struct {
	cfg  Config
	st   *store.Store
	th   Threads
	out  Broadcaster
	keys *webpush.Keys

	// senders / pushSenders 是发送方注册表：渠道 kind → 构造器；订阅 kind → 构造器（webpush，启用网关时另有 gateway）。
	senders     map[string]func(ch db.NotificationChannel, cfg []byte) (Sender, error)
	pushSenders map[string]func(sub db.PushSubscription) Sender
	// hostKey 是推送网关的主机签名密钥（网关关闭时为 nil）。
	hostKey ed25519.PrivateKey
	// gatewayHTTP 是发往网关的客户端：不跟随重定向（签名只覆盖原 origin 与路径）。
	gatewayHTTP *http.Client

	mu sync.Mutex
	// timers 是线程 → 待通知项（按 kind / 请求区分），含有人在看时暂缓的待答项。
	timers map[string]map[timerKey]*pendingTimer
	// threadGen 在线程发生 Seen 或 StateChanged 时递增，避免等待自动标题重排期覆盖并发到达的取消；
	// reviewing 报告线程做完是不是还要接着查（见 review.go）；nil = 没有。
	reviewing func(threadID string) bool
	// titleGen 在线程自动标题写入库后递增，避免 emit 读库与 TitleUpdated 之间的窗口丢失唤醒。
	threadGen map[string]uint64
	titleGen  map[string]uint64
	// unread 是有未读通知的线程（Seen 的 O(1) 快速路径）。
	unread map[string]bool
	// owed 是欠着一条完成通知的线程（见 noteOwedLocked）。
	owed map[string]bool
	// held 是完成通知还没发出、agent 又开始工作的线程（见 noteHeldLocked）。
	held map[string]bool
	// roomBatches 是去抖中的房间通知（M46，见 rooms.go）。
	roomBatches map[roomKey]*roomBatch
	// emitGen 在每次 emit 预登记未读时递增；emitting 是已预登记、尚未结束的 emit 数。REST 的 MarkRead 据此判断
	// 它的 SQL 是否可能早于某条新通知落库：可能时不清内存未读（宁可多一次 Seen 标读，不能让库里的未读失去登记）。
	emitGen     uint64
	emitting    int
	queue       []event
	wake        chan struct{}
	deliverWake chan struct{}
	// deliverMu 串行化投递轮次；unsaved 是已发出、结果还没写进库的投递（投递 ID → 发送结果），由 unsavedMu 保护。
	deliverMu sync.Mutex
	unsavedMu sync.Mutex
	unsaved   map[string]Result

	// 编辑与撤回同队列，避免先撤完按钮又被较慢的编辑补回。
	revokeCh  chan notificationEdit
	runActive atomic.Bool

	// stateMu 串行化渠道 state 的读改写（Telegram offset / 绑定码 / 绑定结果）。
	stateMu sync.Mutex

	tgMu    sync.Mutex
	runCtx  context.Context
	pollers map[string]*poller
}

type timerKey struct {
	kind    string // done | error | input
	request string // input：请求 id
}

// pendingTimer 是一个去抖定时器；触发后仍留在 timers 里直到被处理，期间的取消（Seen / 回到 working）仍然生效。
type pendingTimer struct {
	stop   func()
	reason string          // error
	frame  json.RawMessage // input
	since  time.Time       // input：首次请求时间，重放和活跃续期都不重置
	watch  threads.Watch   // input：排期时的在场状态
	plan   bool
	// auto（done）：这段活动只由自动化投递引起；emit 时若线程是“交给助手”的运行则不发（由助手在主线里决定）
	auto bool
	// owed（done）：前一个回合是主人发起的，它的通知被这段自动活动取消了（只影响 Space 协调对话，见 space.go）
	owed bool
	// quiet：这次活动只说了 [SILENT]，通知的是它之前说完、还没发出的结论（见 noteHeldLocked）。
	quiet bool
	// questions（questionKey）：这一批提问卡；inTurn：挂卡的回合还没结束
	questions []string
	inTurn    bool
	// waitedTitle / waitingTitle（done）：首轮无标题线程是否已等待过自动标题、当前定时器是否正在等标题。
	waitedTitle  bool
	waitingTitle bool
	gen          uint64
	titleGen     uint64
	// recoveryOnly 只核对登记，不能凭它补发普通通知。recoveryID 非空时在等待这次核对或接续的结果。
	recoveryOnly bool
	recoveryID   string
	answered     bool
	// waitingAdvisor（done）：本轮还有 advisor 没表态，定时器是等待上限；AdvisorsSettled 时改为普通去抖。
	waitingAdvisor bool
	// sum（done）：去抖期间的后台总结；awaitingSummary：定时器已到点、在等总结结束（见 summary.go）。
	sum             *summaryJob
	awaitingSummary bool
}

// release 停掉定时器并取消它的后台总结。
func (pt *pendingTimer) release() {
	if pt.stop != nil {
		pt.stop()
	}
	if pt.sum != nil {
		pt.sum.cancel()
	}
}

type eventKind int

const (
	evEmit eventKind = iota
	evRecovery
	evSettled
	evResolve
	evAsk
	evRead
	// evQuestionSettled：Space 协调者的一张提问卡结掉了（requestID 是卡片 id）
	evQuestionSettled
	// evRoomPost：房间新写入一行（读行、过滤、并入去抖批次）；evRoomEmit：房间去抖到期，生成通知。
	evRoomPost
	evRoomEmit
)

type event struct {
	kind      eventKind
	threadID  string
	key       timerKey
	timer     *pendingTimer
	requestID string
	frame     json.RawMessage // evAsk
	reason    apigen.WsServerNotificationsResolvedReason
	// 房间事件（evRoomPost 用 room.room 与 seq；evRoomEmit 用 room、batch 与 gen）。
	room  roomKey
	seq   int64
	batch *roomBatch
	gen   uint64
}

// New 创建通知服务：加载（必要时生成）VAPID 密钥、装载未读线程集合。
func New(cfg Config, st *store.Store, th Threads, out Broadcaster) (*Service, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: httpTimeout}
	}
	if cfg.PollHTTP == nil {
		cfg.PollHTTP = &http.Client{Timeout: pollTimeout}
	}
	if cfg.DoneDelay <= 0 {
		cfg.DoneDelay = defaultDoneDelay
	}
	if cfg.InputDelay <= 0 {
		cfg.InputDelay = defaultInputDelay
	}
	if cfg.PresenceIdle <= 0 {
		cfg.PresenceIdle = time.Minute
	}
	if cfg.MobileForegroundGrace <= 0 {
		cfg.MobileForegroundGrace = 30 * time.Second
	}
	if cfg.TitleWait <= 0 {
		cfg.TitleWait = defaultTitleWait
	}
	if cfg.AdvisorWait <= 0 {
		cfg.AdvisorWait = defaultAdvisorWait
	}
	if cfg.Box == nil {
		return nil, errors.New("notify: Config.Box is required")
	}
	keys, err := webpush.LoadOrCreateKeys(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg: cfg, st: st, th: th, out: out, keys: keys,
		gatewayHTTP: &http.Client{Transport: cfg.HTTP.Transport, Timeout: cfg.HTTP.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		timers:      map[string]map[timerKey]*pendingTimer{},
		threadGen:   map[string]uint64{},
		titleGen:    map[string]uint64{},
		unread:      map[string]bool{},
		owed:        map[string]bool{},
		held:        map[string]bool{},
		roomBatches: map[roomKey]*roomBatch{},
		wake:        make(chan struct{}, 1),
		deliverWake: make(chan struct{}, 1),
		revokeCh:    make(chan notificationEdit, 256),
		unsaved:     map[string]Result{},
		pollers:     map[string]*poller{},
	}
	s.registerSenders()
	if s.gatewayEnabled() {
		if s.hostKey, err = pushproto.LoadOrCreateHostKey(cfg.DataDir); err != nil {
			return nil, err
		}
	}
	if err := s.loadUnread(context.Background()); err != nil {
		return nil, err
	}
	if cfg.Presence != nil {
		cfg.Presence.Changed = s.presenceChanged
	}
	return s, nil
}

func (s *Service) now() int64 { return s.cfg.Now().UnixMilli() }

func (s *Service) loadUnread(ctx context.Context) error {
	ts, err := s.st.Reader().ListUnreadNotificationThreads(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.unread = make(map[string]bool, len(ts))
	for _, t := range ts {
		s.unread[t] = true
	}
	s.mu.Unlock()
	return nil
}

// Run 启动事件处理、投递、保留期清理与 Telegram 轮询，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	s.tgMu.Lock()
	s.runCtx = ctx
	s.tgMu.Unlock()
	s.runActive.Store(true)
	s.reloadTelegram(ctx)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		s.eventLoop(ctx)
	}()
	go func() {
		defer wg.Done()
		s.deliverLoop(ctx)
	}()
	go func() {
		defer wg.Done()
		s.revokeLoop(ctx)
	}()
	wg.Wait()
	s.runActive.Store(false)
	s.tgMu.Lock()
	for id, p := range s.pollers {
		p.cancel()
		delete(s.pollers, id)
	}
	s.runCtx = nil
	s.tgMu.Unlock()
}

func (s *Service) revokeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case edit := <-s.revokeCh:
			rctx, cancel := context.WithTimeout(ctx, httpTimeout)
			if edit.deliveryID != "" {
				s.editTelegram(rctx, edit.deliveryID)
			} else {
				s.revokeButtons(rctx, edit.id)
				s.withdraw(rctx, edit.id)
			}
			cancel()
		}
	}
}

func (s *Service) eventLoop(ctx context.Context) {
	cleanup := time.NewTicker(cleanupEvery)
	defer cleanup.Stop()
	s.cleanup(ctx)
	for {
		s.processEvents(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-cleanup.C:
			s.cleanup(ctx)
		}
	}
}

// cleanup 删除超过保留期的通知，并重新装载未读集合。
func (s *Service) cleanup(ctx context.Context) {
	if err := s.st.Q.PruneThreadResults(ctx, s.cfg.Now().Add(-retention).UnixMilli()); err != nil {
		slog.Warn("清理过期工作结论失败", "err", err)
	}
	n, err := s.st.Q.DeleteNotificationsBefore(ctx, s.cfg.Now().Add(-retention).UnixMilli())
	if err != nil {
		slog.Warn("notify: 清理过期通知失败", "err", err)
		return
	}
	if n > 0 {
		if err := s.loadUnread(ctx); err != nil {
			slog.Warn("notify: 装载未读线程失败", "err", err)
		}
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// ---- Observer（持线程锁调用：只操作内存并入队）----

var (
	_ threads.Observer        = (*Service)(nil)
	_ threads.TitleObserver   = (*Service)(nil)
	_ threads.AdvisorObserver = (*Service)(nil)
)

// StateChanged 实现 threads.Observer：完成 / 出错排去抖定时器，其余状态变化取消它们。
func (s *Service) StateChanged(ev threads.StateEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threadGen[ev.ThreadID]++
	gen := s.threadGen[ev.ThreadID]
	tgen := s.titleGen[ev.ThreadID]
	done, errk := timerKey{kind: KindDone}, timerKey{kind: KindError}
	owed := s.noteOwedLocked(ev)
	held := s.noteHeldLocked(ev)
	asked := ev.State != threads.StateWorking && s.questionTurnOverLocked(ev.ThreadID)
	switch {
	case ev.State == threads.StateIdle && (ev.Prev == threads.StateWorking || ev.Prev == threads.StateAwaitingInput) && !s.Watching(ev.ThreadID):
		s.cancelLocked(ev.ThreadID, errk)
		if ev.Quiet && !held {
			// 不算有话要说：工作线程的自动化回合以 [SILENT] 收尾，或主线（M41：它的每条消息在写入时单独推送）
			s.cancelLocked(ev.ThreadID, done)
			return
		}
		if asked {
			// 这个回合挂出的提问卡马上要通知，点开就是这个对话：不再另发一条完成
			s.cancelLocked(ev.ThreadID, done)
			return
		}
		if s.reviewing != nil && s.reviewing(ev.ThreadID) {
			s.cancelLocked(ev.ThreadID, done) // 接着换人查：查过了再说（ReviewDone）
			return
		}
		pt := &pendingTimer{auto: ev.Auto, owed: owed, quiet: ev.Quiet, gen: gen, titleGen: tgen}
		if ev.AdvisorWait {
			// advisor 可能还会提出意见并唤醒 agent：等它们全部表态（AdvisorsSettled）再去抖，最多等 AdvisorWait
			pt.waitingAdvisor = true
			s.armLocked(ev.ThreadID, done, s.cfg.AdvisorWait, pt)
			return
		}
		s.armLocked(ev.ThreadID, done, s.cfg.DoneDelay, pt)
		s.startSummaryLocked(ev.ThreadID, pt)
	case ev.State == threads.StateError && ev.Prev != threads.StateError && !s.Watching(ev.ThreadID):
		s.cancelLocked(ev.ThreadID, done)
		s.armLocked(ev.ThreadID, errk, s.cfg.DoneDelay, &pendingTimer{reason: ev.Reason, gen: gen, titleGen: tgen})
	default:
		s.cancelLocked(ev.ThreadID, done)
		s.cancelLocked(ev.ThreadID, errk)
	}
}

// InputRequested 先登记待答项。查看线程只改变排期，作答或取消才撤销。
func (s *Service) InputRequested(ev threads.InputEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := timerKey{kind: KindInput, request: ev.RequestID}
	now := s.cfg.Now()
	frame := append(json.RawMessage(nil), ev.Frame...)
	if ev.Ask {
		frame = uiprompt.MarkAskTool(frame)
		s.queueAskLocked(ev)
	}
	pt := &pendingTimer{frame: frame, plan: ev.Plan, since: now}
	if old := s.timers[ev.ThreadID][key]; old != nil {
		pt.since = old.since
	}
	s.scheduleInputLocked(ev.ThreadID, key, pt, now, s.cfg.Presence.Watch(ev.ThreadID, now, s.cfg.PresenceIdle))
}

// InputResolved 实现 threads.Observer：取消对应定时器，并在后台把已发出的通知标为已解决、撤回 Telegram 按钮与推送按钮。
func (s *Service) InputResolved(threadID, requestID string) {
	s.InputResolvedWithReason(threadID, requestID, "")
}

// InputResolvedWithReason 把本次撤卡的原因随事件交给后台，不根据之后的状态反推。
func (s *Service) InputResolvedWithReason(threadID, requestID string, reason apigen.WsServerNotificationsResolvedReason) {
	s.mu.Lock()
	s.cancelLocked(threadID, timerKey{kind: KindInput, request: requestID})
	s.queue = append(s.queue, event{kind: evResolve, threadID: threadID, requestID: requestID, reason: reason})
	s.mu.Unlock()
	signal(s.wake)
}

// Seen 实现 threads.Observer（热路径）：线程没有定时器、也没有未读通知时直接返回。
func (s *Service) Seen(threadID string) {
	s.mu.Lock()
	s.threadGen[threadID]++
	delete(s.owed, threadID)
	delete(s.held, threadID)
	tm := s.timers[threadID]
	unread := s.unread[threadID]
	if len(tm) == 0 && !unread {
		s.mu.Unlock()
		return
	}
	s.reconsiderLocked(threadID, true)
	if unread {
		delete(s.unread, threadID)
		s.queue = append(s.queue, event{kind: evRead, threadID: threadID})
	}
	s.mu.Unlock()
	if unread {
		signal(s.wake)
	}
}

// titlePending 报告线程的标题是不是用第一条消息顶上的、正式标题还没到。
func (s *Service) titlePending(threadID string) bool {
	p, ok := s.th.(interface{ TitlePending(threadID string) bool })
	return ok && p.TitlePending(threadID)
}

// TitleUpdated 实现 threads.TitleObserver：线程自动标题落库后，若正在等待标题则立即发出完成通知。
func (s *Service) TitleUpdated(threadID string) {
	s.mu.Lock()
	s.titleGen[threadID]++
	done := timerKey{kind: KindDone}
	pt := s.timers[threadID][done]
	if pt == nil || !pt.waitingTitle {
		s.mu.Unlock()
		return
	}
	pt.stop()
	pt.waitingTitle = false
	s.queue = append(s.queue, event{kind: evEmit, threadID: threadID, key: done, timer: pt})
	s.mu.Unlock()
	signal(s.wake)
}

// AdvisorsSettled 实现 threads.AdvisorObserver：正在等 advisor 表态的完成通知改为普通去抖（被唤醒的 agent 回到 working
// 时由 StateChanged 取消它）。
func (s *Service) AdvisorsSettled(threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	done := timerKey{kind: KindDone}
	pt := s.timers[threadID][done]
	if pt == nil || !pt.waitingAdvisor {
		return
	}
	next := *pt
	next.waitingAdvisor = false
	s.armLocked(threadID, done, s.cfg.DoneDelay, &next)
	s.startSummaryLocked(threadID, &next)
}

// TurnEnded 实现 threads.Observer（不关心）。
func (s *Service) TurnEnded(threads.TurnEvent) {}

// EntriesAppended 实现 threads.Observer（不关心）。
func (s *Service) EntriesAppended(string) {}

// armLocked 排（或重置）一个定时器。调用方持有 s.mu。
func (s *Service) armLocked(threadID string, key timerKey, d time.Duration, pt *pendingTimer) {
	tm := s.timers[threadID]
	if tm == nil {
		tm = map[timerKey]*pendingTimer{}
		s.timers[threadID] = tm
	}
	if old := tm[key]; old != nil {
		old.release()
	}
	tm[key] = pt
	if pt.recoveryID != "" && d == 0 {
		// 等本轮接续结清或 Core 静止，只由对应事件唤醒。
		pt.stop = nil
		return
	}
	if pt.watch.Active && pt.watch.Until.IsZero() {
		// 旧客户端没有活跃期限，等焦点变化或断开即可。
		pt.stop = nil
		return
	}
	pt.stop = s.cfg.AfterFunc(d, func() { s.fire(threadID, key, pt) })
}

// cancelLocked 取消一个定时器（含已触发、尚未处理的）。调用方持有 s.mu。
func (s *Service) cancelLocked(threadID string, key timerKey) {
	tm := s.timers[threadID]
	pt := tm[key]
	if pt == nil {
		return
	}
	pt.release()
	delete(tm, key)
	if len(tm) == 0 {
		delete(s.timers, threadID)
	}
}

func (s *Service) fire(threadID string, key timerKey, pt *pendingTimer) {
	s.mu.Lock()
	if s.timers[threadID][key] != pt {
		s.mu.Unlock()
		return
	}
	if pt.sum != nil && !pt.sum.finished() {
		// 总结还没结束：等它（至多单次超时），由 summaryFinished 入队，不在 emit 里等模型
		pt.awaitingSummary = true
		s.mu.Unlock()
		return
	}
	s.queue = append(s.queue, event{kind: evEmit, threadID: threadID, key: key, timer: pt})
	s.mu.Unlock()
	signal(s.wake)
}

// processEvents 顺序处理已入队的事件，直到队列为空。
func (s *Service) processEvents(ctx context.Context) {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.mu.Unlock()
			return
		}
		ev := s.queue[0]
		s.queue = s.queue[1:]
		if ev.kind == evRecovery || ev.kind == evSettled {
			s.recheckRecoveryLocked(ev)
			s.mu.Unlock()
			continue
		}
		if ev.kind == evEmit {
			// 触发后被取消（Seen / 状态回到 working / 请求已作答）：放弃
			if s.timers[ev.threadID][ev.key] != ev.timer {
				s.mu.Unlock()
				continue
			}
			if !s.readyLocked(ev) {
				s.mu.Unlock()
				continue
			}
			s.cancelLocked(ev.threadID, ev.key)
			// 先登记未读：此后到达的 Seen 会在本通知落库之后把它标为已读
			s.unread[ev.threadID] = true
			s.emitGen++
			s.emitting++
		}
		s.mu.Unlock()
		switch ev.kind {
		case evEmit:
			s.emit(ctx, ev.threadID, ev.key, ev.timer)
			s.mu.Lock()
			s.emitting--
			s.mu.Unlock()
		case evResolve:
			s.resolve(ctx, ev.threadID, ev.requestID, ev.reason)
		case evAsk:
			s.upgradeAsk(ctx, ev)
		case evRead:
			s.markThreadRead(ctx, ev.threadID)
		case evQuestionSettled:
			s.resolveQuestion(ctx, ev.threadID, ev.requestID)
		case evRoomPost:
			s.roomPosted(ctx, ev.room.room, ev.seq)
		case evRoomEmit:
			s.emitRoom(ctx, ev.room, ev.batch, ev.gen)
		}
	}
}

// ---- 生成 ----

// emit 生成一条通知：落库、为每个匹配的渠道与推送订阅排一条待投递，然后广播并唤醒投递循环。
func (s *Service) emit(ctx context.Context, threadID string, key timerKey, pt *pendingTimer) {
	// 先于读线程：读到「不是顶替的」时，下面读出的标题一定已是正式的
	standIn := s.titlePending(threadID)
	th, err := s.th.Get(ctx, threadID)
	if err != nil {
		if !errors.Is(err, threads.ErrNotFound) {
			slog.Warn("notify: 读取线程失败", "thread", threadID, "err", err)
		}
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	// 去抖期间线程被归档：用户已明确不再关心它，不再发通知（归档线程也不计入未读与托盘状态）。隐藏对话（备用助手对话、
	// M26 的研究员对话）对主人不可见，同样不通知；apigen.Thread 没有 hidden 字段，读库里的行。
	if th.ArchivedAt != nil {
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	if row, err := s.st.Q.GetThread(ctx, threadID); err == nil && row.Hidden == 1 {
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	// 静音线程（缺省是 Space 与 Bot 派出的）：完成与出错不留通知；待答请求仍落库，供收件箱与「等你的」就地作答，
	// 但直接记为已读、不投递（见 record）
	silent := muted(th)
	if silent && key.kind != KindInput {
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	var noticeID string
	var expected *db.ThreadRecovery
	enabled, hasSwitch := s.th.(interface{ RecoveryEnabled() bool })
	if key.kind != KindInput && (th.Kind == nil || *th.Kind == apigen.ThreadKindWork) && (!hasSwitch || enabled.RecoveryEnabled()) {
		r, err := currentRecovery(ctx, s.st.Reader(), threadID)
		if err != nil {
			slog.Warn("notify: 读取线程额度恢复失败", "thread", threadID, "err", err)
			s.dropUnreadIfNone(ctx, threadID)
			return
		}
		var send bool
		noticeID, send = s.recoveryNotice(ctx, &th, key, pt, &r)
		if !send {
			s.dropUnreadIfNone(ctx, threadID)
			return
		}
		expected = &r
		if noticeID != "" {
			key.kind = KindError
		}
	} else if pt.recoveryOnly || pt.recoveryID != "" && !pt.answered {
		// 关掉开关且最后一张卡已清除，不能把旧复查事件变成空的普通错误。
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	// Space 协调对话按主人选的档位（见 space.go）；off 时待答与出错同样只写进列表、直接记为已读
	space := s.spaceOf(ctx, th)
	if key.kind == KindDone && pt.doneWithheld(space.NotifyLevel) {
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	silent = silent || space.NotifyLevel == levelOff
	// 交给助手的定时 / 触发规则运行：完成由助手在主线里决定说不说（M19 步骤 3.3）；主人亲自发过消息的回合照常通知
	if key.kind == KindDone && pt.auto {
		if handed, err := s.st.Q.IsThreadHandedToAssistant(ctx, threadID); err == nil && handed {
			s.dropUnreadIfNone(ctx, threadID)
			return
		}
	}
	// 首轮新对话的自动标题（omp session_info_update）通常比 3s 去抖晚到几秒：
	// 若此时仍无标题且处于自动命名状态，最多再等 TitleWait，标题一到即刻由 TitleUpdated 唤醒发出。
	if key.kind == KindDone && !pt.waitedTitle && s.cfg.TitleWait > 0 &&
		(strings.TrimSpace(th.Title) == "" || standIn) && th.TitleSource == apigen.ThreadTitleSourceAuto &&
		(th.Main == nil || !*th.Main) && th.State == apigen.ThreadStateIdle {
		s.mu.Lock()
		if s.threadGen[threadID] != pt.gen {
			s.mu.Unlock()
			s.dropUnreadIfNone(ctx, threadID)
			return
		}
		if s.titleGen[threadID] != pt.titleGen {
			// 在读库期间自动标题刚好落库：直接重读一次，不再等待。
			s.mu.Unlock()
			if fresh, ferr := s.th.Get(ctx, threadID); ferr == nil {
				th = fresh
			}
		} else {
			s.armLocked(threadID, key, s.cfg.TitleWait, &pendingTimer{
				auto: pt.auto, owed: pt.owed, quiet: pt.quiet, waitedTitle: true, waitingTitle: true, gen: pt.gen, titleGen: pt.titleGen, sum: pt.sum,
			})
			s.mu.Unlock()
			s.dropUnreadIfNone(ctx, threadID)
			return
		}
	}
	title := s.threadTitle(ctx, th)
	if noticeID == "" {
		noticeID = ids.New("ntf")
	}
	p := db.InsertNotificationParams{ID: noticeID, ThreadID: &threadID, Kind: key.kind, Title: title, CreatedAt: s.now()}
	switch key.kind {
	case KindDone:
		answers, nothing := s.lastAnswers(ctx, threadID)
		if nothing && pt.quiet {
			s.dropUnreadIfNone(ctx, threadID) // 欠着的是上一轮的，这一轮没什么要说
			return
		}
		p.Body = s.doneBody(ctx, answers, pt.sum)
	case KindError:
		p.Body = pt.reason
	case KindInput:
		if key == questionKey {
			ok, err := s.questionNotice(ctx, threadID, pt.questions, &p)
			if err != nil {
				slog.Warn("notify: 读取提问卡失败", "thread", threadID, "err", err)
			}
			if !ok {
				s.dropUnreadIfNone(ctx, threadID)
				return
			}
			break
		}
		p.RequestID, p.Request = new(key.request), new(string(pt.frame))
		if !pt.plan {
			d := uiprompt.Describe(pt.frame, uiprompt.Labels{})
			p.Body = d.Title
			if d.Markdown {
				p.Body = Plain(d.Title)
			}
		} else {
			s.supersedeStalePlan(ctx, threadID, key.request, pt.frame)
		}
	}
	if silent {
		p.ReadAt = &p.CreatedAt
	}
	err = s.recordCurrent(ctx, p, expected)
	if errors.Is(err, errDuplicate) || errors.Is(err, errRecoveryMoved) {
		// 同一未决请求或额度恢复事件已经通知过，或写入时原判断已失效。
		s.dropUnreadIfNone(ctx, threadID)
		return
	}
	if err != nil {
		slog.Warn("notify: 写入通知失败", "thread", threadID, "kind", key.kind, "err", err)
	}
	if err != nil || silent {
		s.dropUnreadIfNone(ctx, threadID)
	}
}

// muted 报告线程是否静音（threads.muted）。
func muted(th apigen.Thread) bool { return th.Muted != nil && *th.Muted }

// threadTitle 返回写入通知行的标题：主线始终用所属 Bot 的名字；无标题的助手子对话也回落到所属 Bot 的名字，避免推送空标题。
func (s *Service) threadTitle(ctx context.Context, th apigen.Thread) string {
	botID := ""
	if th.BotID != nil {
		botID = *th.BotID
	}
	if th.Main != nil && *th.Main {
		return s.assistantName(ctx, botID)
	}
	if strings.TrimSpace(th.Title) != "" {
		return th.Title
	}
	if th.Kind != nil && *th.Kind == apigen.ThreadKindAssistant {
		return s.assistantName(ctx, botID)
	}
	return ""
}

// assistantName 是助手对话通知的标题：对话所属 Bot（M44；botID 空 = 主 Bot）的显示名（见 BotName）；读不到 Bot 时按主 Bot。
func (s *Service) assistantName(ctx context.Context, botID string) string {
	var b db.Bot
	var err error
	if botID != "" {
		b, err = s.st.Q.GetBot(ctx, botID)
	} else {
		b, err = s.st.Q.GetPrimaryBot(ctx)
	}
	if err != nil {
		b = db.Bot{IsPrimary: 1}
	}
	return BotName(b, func() string {
		if g, err := s.st.Q.GetOwnerAgentIdentity(ctx); err == nil && g.AgentName != nil {
			return *g.AgentName
		}
		return ""
	})
}

// BotName 是 Bot 的显示名：Bot 自己的名字；主 Bot 未设置名字时跟随 agent 身份（agentName 只在这时才调用，与客户端的
// 回落一致）；都没有则为 Assistant。通知与分享进来的落点列表（M52）共用。
func BotName(b db.Bot, agentName func() string) string {
	if b.Name != nil && *b.Name != "" {
		return *b.Name
	}
	if b.IsPrimary != 0 {
		if n := agentName(); n != "" {
			return n
		}
	}
	return "Assistant"
}

// supersedeStalePlan：计划提案共用请求 id（threads.PlanRequestID），未决唯一键只容一条。同线程已有内容不同的未决计划
// 通知时，它属于旧计划（控制面与旧 agent 一起重启后既不会被重放、也不会再收到 InputResolved）：新计划取代它，先标为
// 已解决并撤回按钮与推送。内容相同的是 orbd 的重放，交给 record 按重复丢弃。
func (s *Service) supersedeStalePlan(ctx context.Context, threadID, requestID string, frame json.RawMessage) {
	old, err := s.st.Q.GetOpenNotificationRequest(ctx, db.GetOpenNotificationRequestParams{ThreadID: threadID, RequestID: requestID})
	if err != nil || old.Request == nil || sameJSON([]byte(*old.Request), frame) {
		return
	}
	s.resolve(ctx, threadID, requestID, "")
}

// sameJSON 比较两段 JSON 的值（与键序、空白无关）；任一段解析失败时按原文比较。
func sameJSON(a, b []byte) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(va, vb)
}

// errDuplicate 表示同一通知已存在（InsertNotification 忽略了重复行）。
var errDuplicate = errors.New("notify: duplicate notification")

// record 落库一条通知、为每个匹配的渠道与推送订阅排一条待投递，然后广播并唤醒投递循环（emit 与 Post 共用）。
// p.ReadAt 非空（静音线程的待答请求）时只落库与广播，不排投递；客户端对已读的通知不弹提示。
func (s *Service) record(ctx context.Context, p db.InsertNotificationParams) error {
	return s.recordCurrent(ctx, p, nil)
}

var errRecoveryMoved = errors.New("notify: recovery changed")

// 核对 Core 或生成正文时，登记可能已经新建、改变或撤销。写入通知与最后一次核对处在同一事务。
func (s *Service) recordCurrent(ctx context.Context, p db.InsertNotificationParams, expected *db.ThreadRecovery) error {
	now := p.CreatedAt
	var dels []db.NotificationDelivery
	var edits []db.Notification
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if expected != nil {
			r, err := currentRecovery(ctx, q, *p.ThreadID)
			if err != nil {
				return err
			}
			if r.ID != expected.ID || r.Revision != expected.Revision {
				return errRecoveryMoved
			}
			if r.ID != "" && (r.Reason != "model_error" || p.ID == checkingID(r.ThreadID, r.Since)) {
				edits, err = s.prepareRecoveryNotice(ctx, q, &p, &r)
				if err != nil || len(edits) > 0 {
					return err
				}
			}
		}
		n, err := q.InsertNotification(ctx, p)
		if err != nil {
			return err
		}
		if n == 0 {
			return errDuplicate
		}
		if p.ReadAt != nil {
			return nil
		}
		chs, err := q.ListNotificationChannels(ctx)
		if err != nil {
			return err
		}
		for _, ch := range chs {
			if !ch.Enabled || !hasEvent(ch.Events, p.Kind) {
				continue
			}
			d := db.InsertNotificationDeliveryParams{ID: ids.New("ndl"), NotificationID: p.ID, ChannelID: new(ch.ID), Target: ch.Kind, NextAttemptAt: now, CreatedAt: now}
			if err := q.InsertNotificationDelivery(ctx, d); err != nil {
				return err
			}
			dels = append(dels, pendingRow(d))
		}
		subs, err := q.ListDeliverablePushSubscriptions(ctx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if s.pushSenders[sub.Kind] == nil {
				continue
			}
			d := db.InsertNotificationDeliveryParams{ID: ids.New("ndl"), NotificationID: p.ID, SubscriptionID: new(sub.ID), Target: sub.Kind, NextAttemptAt: now, CreatedAt: now}
			if err := q.InsertNotificationDelivery(ctx, d); err != nil {
				return err
			}
			dels = append(dels, pendingRow(d))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(edits) > 0 {
		for _, n := range edits {
			s.broadcastEdit(ctx, n, true)
		}
		s.dropUnreadIfNone(ctx, *p.ThreadID)
		return nil
	}
	names, _ := s.channelNames(ctx)
	avatars := s.newAvatarResolver()
	n := db.Notification{
		ID: p.ID, ThreadID: p.ThreadID, Kind: p.Kind, Title: p.Title, Body: p.Body, Link: p.Link, RequestID: p.RequestID, Request: p.Request,
		BotID: p.BotID, CreatedAt: now, ReadAt: p.ReadAt,
	}
	s.out.Notification(notificationAPI(n, dels, names, avatars.resolve(ctx, n), avatars.path(ctx, p.ThreadID, p.Link)))
	if len(dels) > 0 {
		signal(s.deliverWake)
	}
	return nil
}

// AutomationsPath 是定时相关的无线程通知（定时无法建出线程、定时被自动暂停）在 Web 上的落点。
const AutomationsPath = "/settings/automations"

// maxLinkBytes 是站内路径的长度上限，与桌面壳 `valid_app_path`（web/src-tauri/src/session.rs）一致。
const maxLinkBytes = 2048

// sitePath 判断 link 是否为站内路径，规则与桌面壳 `valid_app_path` 相同：以 "/" 开头、不以 "//" 开头、
// 不超过 2048 字节、是合法 UTF-8、不含反斜杠与控制字符。URL 标准把 "\" 当成 "/"，"/\evil.example" 会被
// Service Worker 的 openWindow 解析成外站（sec F7）。
func sitePath(link string) bool {
	return strings.HasPrefix(link, "/") && !strings.HasPrefix(link, "//") && len(link) <= maxLinkBytes &&
		utf8.ValidString(link) && strings.IndexFunc(link, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }) < 0
}

// PostSystem 立即生成一条不属于任何线程的通知（不去抖、不登记线程未读）。kind 只接受 error / budget；
// title 不能为空；link 必须是站内路径（见 sitePath）。落库与排投递在同一个事务里：返回错误时没有写入任何行。
func (s *Service) PostSystem(ctx context.Context, kind, title, body, link string) error {
	if kind != KindError && kind != KindBudget {
		return fmt.Errorf("notify: system notification kind %q not allowed", kind)
	}
	if title == "" {
		return errors.New("notify: system notification title is empty")
	}
	if !sitePath(link) {
		return fmt.Errorf("notify: system notification link %q is not a site path", link)
	}
	return s.record(ctx, db.InsertNotificationParams{ID: ids.New("ntf"), Kind: kind, Title: title, Body: body, Link: &link, CreatedAt: s.now()})
}

// Post 立即生成一条 kind = error 的通知（M9 定时补「线程状态机看不到」的失败，不去抖）。
// threadID 非空时等同 PostThread(ctx, threadID, KindError, body)（标题取线程标题，忽略 title）；threadID 为空时等同
// PostSystem(ctx, KindError, title, body, AutomationsPath)。
func (s *Service) Post(ctx context.Context, threadID, title, body string) error {
	if threadID == "" {
		return s.PostSystem(ctx, KindError, title, body, AutomationsPath)
	}
	return s.PostThread(ctx, threadID, KindError, body)
}

// PostThread 立即为线程生成一条通知（不去抖）：标题取线程标题，正文为 body；kind 只能是 done / input / error。
// done 的正文按 Markdown 转成纯文本摘要（主线消息原文经它推送）；input / error 原样保留。
// 线程不存在、已归档或静音则不发。M14 的 GitHub 事件（PR 合并、回流暂停、CI 仍失败）经它送达。
func (s *Service) PostThread(ctx context.Context, threadID, kind, body string) error {
	return s.postThread(ctx, threadID, kind, body, false)
}

// PostThreadDecision 发一条需要主人决定的线程通知：静音的线程（缺省是 Space 与 Bot 派出的）也写进通知列表，只是不弹、不推送，
// 与它的待答提问同一规则；其余照常推送。
func (s *Service) PostThreadDecision(ctx context.Context, threadID, body string) error {
	return s.postThread(ctx, threadID, KindInput, body, true)
}

// postThread 同 PostThread；keep 为真时，静音与归档的线程也写进通知列表，但直接记为已读，不弹、不响、不推送（见 record）。
// 档位为 off 的 Space 对话同样记为已读；其中出错与待答总是写进列表。
func (s *Service) postThread(ctx context.Context, threadID, kind, body string, keep bool) error {
	if kind != KindDone && kind != KindInput && kind != KindError {
		return fmt.Errorf("notify: thread notification kind %q is invalid", kind)
	}
	if kind == KindDone {
		body = plainSummary(body, maxPushBody)
	}
	p := db.InsertNotificationParams{ID: ids.New("ntf"), Kind: kind, Body: body}
	th, err := s.th.Get(ctx, threadID)
	if err != nil {
		if errors.Is(err, threads.ErrNotFound) {
			return nil
		}
		return err
	}
	p.ThreadID, p.Title = &threadID, s.threadTitle(ctx, th)
	hushed := th.ArchivedAt != nil || muted(th)
	if hushed || s.spaceOf(ctx, th).NotifyLevel == levelOff {
		if !keep && (hushed || kind == KindDone) {
			return nil
		}
		p.CreatedAt = s.now()
		p.ReadAt = &p.CreatedAt
		return s.record(ctx, p)
	}
	// 与 processEvents 相同：先登记未读，此后到达的 Seen 会在本通知落库之后把它标为已读
	s.mu.Lock()
	s.unread[threadID] = true
	s.emitGen++
	s.emitting++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.emitting--
		s.mu.Unlock()
	}()
	p.CreatedAt = s.now()
	if err := s.record(ctx, p); err != nil {
		s.dropUnreadIfNone(ctx, threadID)
		return err
	}
	return nil
}

// dropUnreadIfNone 在预先登记的未读没有落成通知时，按库里的实际情况更正未读集合。
func (s *Service) dropUnreadIfNone(ctx context.Context, threadID string) {
	ts, err := s.st.Reader().ListUnreadNotificationThreads(ctx)
	if err != nil {
		return
	}
	for _, t := range ts {
		if t == threadID {
			return
		}
	}
	s.mu.Lock()
	delete(s.unread, threadID)
	s.mu.Unlock()
}

func pendingRow(d db.InsertNotificationDeliveryParams) db.NotificationDelivery {
	next := d.NextAttemptAt
	return db.NotificationDelivery{ID: d.ID, NotificationID: d.NotificationID, ChannelID: d.ChannelID, SubscriptionID: d.SubscriptionID,
		Target: d.Target, Status: statusPending, NextAttemptAt: &next, CreatedAt: d.CreatedAt}
}

// resolve 把该请求的未决通知标为已解决，撤回它们在 Telegram 里的按钮与推送通知上的操作按钮。
func (s *Service) resolve(ctx context.Context, threadID, requestID string, reason apigen.WsServerNotificationsResolvedReason) {
	nids, err := s.st.Q.ResolveNotificationRequest(ctx, db.ResolveNotificationRequestParams{Now: s.now(), ThreadID: threadID, RequestID: requestID})
	if err != nil {
		slog.Warn("notify: 标记请求已解决失败", "thread", threadID, "err", err)
		return
	}
	if len(nids) > 0 {
		s.out.NotificationsResolved(nids, s.now(), reason)
	}
	if s.runActive.Load() {
		for _, id := range nids {
			select {
			case s.revokeCh <- notificationEdit{id: id}:
			default:
				// 队列满时跳过同步阻塞，避免拖慢站内事件循环
				slog.Warn("notify: 撤回队列已满，跳过异步撤回", "notification", id)
			}
		}
		return
	}
	for _, id := range nids {
		s.revokeButtons(ctx, id)
		s.withdraw(ctx, id)
	}
}

func (s *Service) markThreadRead(ctx context.Context, threadID string) {
	n, err := s.st.Q.MarkThreadNotificationsRead(ctx, db.MarkThreadNotificationsReadParams{Now: s.now(), ThreadID: threadID})
	if err != nil {
		slog.Warn("notify: 标记已读失败", "thread", threadID, "err", err)
		return
	}
	if n > 0 {
		s.out.NotificationsRead(threadID, "")
	}
}

// ---- 查询与已读（REST）----

// List 返回最近的通知（createdAt < before，按时间倒序；unreadOnly 时只含未读）与全部未读数。
func (s *Service) List(ctx context.Context, limit int, before int64, unreadOnly bool) (apigen.NotificationList, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	if before <= 0 {
		before = math.MaxInt64
	}
	onlyUnread := int64(0)
	if unreadOnly {
		onlyUnread = 1
	}
	q := s.st.Reader()
	rows, err := q.ListNotifications(ctx, db.ListNotificationsParams{Before: before, UnreadOnly: onlyUnread, Limit: int64(limit)})
	if err != nil {
		return apigen.NotificationList{}, err
	}
	byN := map[string][]db.NotificationDelivery{}
	if len(rows) > 0 {
		nids := make([]string, len(rows))
		for i, r := range rows {
			nids[i] = r.ID
		}
		dels, err := q.ListDeliveriesByNotifications(ctx, nids)
		if err != nil {
			return apigen.NotificationList{}, err
		}
		for _, d := range dels {
			byN[d.NotificationID] = append(byN[d.NotificationID], d)
		}
	}
	names, err := s.channelNames(ctx)
	if err != nil {
		return apigen.NotificationList{}, err
	}
	unread, err := q.CountUnreadNotifications(ctx)
	if err != nil {
		return apigen.NotificationList{}, err
	}
	avatars := s.newAvatarResolver()
	out := apigen.NotificationList{Notifications: make([]apigen.Notification, 0, len(rows)), Unread: int(unread)}
	for _, r := range rows {
		av := avatars.resolve(ctx, r)
		out.Notifications = append(out.Notifications, notificationAPI(r, byN[r.ID], names, av, avatars.path(ctx, r.ThreadID, r.Link)))
	}
	return out, nil
}

// MarkRead 标记已读：id 非空 = 只这一条；threadID 非空 = 该线程；都为空 = 全部。随后广播。
// 按 id 已读不动内存未读集合（库里该线程可能还有别的未读；之后的 Seen 多标一次无害）。
//
// 与 emit 交错时（emit 已预登记未读、尚未落库，或在本次 SQL 与清集合之间落库），SQL 可能没标到那条新通知：
// 这时保留内存未读登记，之后的 Seen 会把它读掉，库与集合不失配。
func (s *Service) MarkRead(ctx context.Context, threadID, id string) error {
	if id != "" {
		if _, err := s.st.Q.MarkNotificationRead(ctx, db.MarkNotificationReadParams{Now: s.now(), ID: id}); err != nil {
			return err
		}
		s.out.NotificationsRead(threadID, id)
		return nil
	}
	s.mu.Lock()
	gen, busy := s.emitGen, s.emitting > 0
	s.mu.Unlock()
	var err error
	if threadID == "" {
		_, err = s.st.Q.MarkAllNotificationsRead(ctx, s.now())
	} else {
		_, err = s.st.Q.MarkThreadNotificationsRead(ctx, db.MarkThreadNotificationsReadParams{Now: s.now(), ThreadID: threadID})
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	if !busy && gen == s.emitGen {
		if threadID == "" {
			clear(s.unread)
		} else {
			delete(s.unread, threadID)
		}
	}
	s.mu.Unlock()
	s.out.NotificationsRead(threadID, "")
	return nil
}

func (s *Service) channelNames(ctx context.Context) (map[string]string, error) {
	chs, err := s.st.Q.ListNotificationChannels(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(chs))
	for _, c := range chs {
		m[c.ID] = c.Name
	}
	return m, nil
}

// notificationAPI 把通知行与其投递行转换成 API 形态；url 是站内落点（avatarResolver.path）。
func notificationAPI(n db.Notification, dels []db.NotificationDelivery, names map[string]string, avatar *apigen.NotificationAvatar, url string) apigen.Notification {
	out := apigen.Notification{
		ID: n.ID, Kind: apigen.NotificationKind(n.Kind), Title: n.Title, Body: n.Body, CreatedAt: n.CreatedAt,
		ThreadID: n.ThreadID, ReadAt: n.ReadAt, ResolvedAt: n.ResolvedAt, Deliveries: make([]apigen.NotificationDelivery, 0, len(dels)),
		QuickAnswer: QuickAnswer(n), Request: questionFrame(n), Avatar: avatar, URL: url,
	}
	if n.Kind == KindError && n.Request != nil {
		var meta apigen.RecoveryNotice
		if json.Unmarshal([]byte(*n.Request), &meta) == nil && meta.Count > 0 && meta.Reason != "" {
			out.Recovery = &meta
			out.Body = ""
		}
	}
	out.QuestionIds = questionIDs(n)
	for _, d := range dels {
		at := d.CreatedAt
		switch {
		case d.FinishedAt != nil:
			at = *d.FinishedAt
		case d.NextAttemptAt != nil:
			at = *d.NextAttemptAt
		}
		ad := apigen.NotificationDelivery{Target: apigen.NotificationDeliveryTarget(d.Target), Status: apigen.NotificationDeliveryStatus(d.Status),
			Attempts: int(d.Attempts), At: at, ChannelID: d.ChannelID, Error: d.LastError}
		if d.ChannelID != nil {
			if name, ok := names[*d.ChannelID]; ok {
				ad.ChannelName = new(name)
			}
		}
		out.Deliveries = append(out.Deliveries, ad)
	}
	return out
}

// linkPath 返回没有线程的通知的站内落点：该行的 link，空时回落到 "/"。线程通知见 threadPath。
func linkPath(link *string) string {
	if link != nil && *link != "" {
		return *link
	}
	return "/"
}

func hasEvent(eventsJSON, kind string) bool {
	var evs []string
	if json.Unmarshal([]byte(eventsJSON), &evs) != nil {
		return false
	}
	for _, e := range evs {
		if e == kind {
			return true
		}
	}
	return false
}
