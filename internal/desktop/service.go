// Package desktop 是控制面的浏览器 Profile 与桌面服务（M8 §3.2–3.3）：命名 Profile 的增删改查与加密归档
// （<data_dir>/browser-profiles/<id>/<revision>.oss），orb 进入 ready 之前的 Profile 同步、冻结 / 停机前的保存、
// 独占租约与围栏代数、接管与只读副本，以及桌面 WebSocket（noVNC ↔ orb link 上的 desk 流）。
package desktop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 限额（protocol.md「M8 → 限额」）；变量仅为测试可调小，生产代码不修改。
var (
	// maxArchiveBytes 是 gzip 后归档的上限。
	maxArchiveBytes int64 = 256 << 20
	// maxProfiles 是 Profile 数量上限。
	maxProfiles int64 = 50
	// transferTimeout 是单次导出 / 装载的上限。
	transferTimeout = 120 * time.Second
	// hookTimeout 是一个生命周期钩子（含等锁）的整体上限。
	hookTimeout = 150 * time.Second
	// takeoverSaveTimeout 是接管前对原持有者活体保存的上限（含等它的 orb 锁）。
	takeoverSaveTimeout = 15 * time.Second
	// wakeWait 是桌面类接口唤醒 orb 后等待可用的上限。
	wakeWait = 25 * time.Second
	// browserTimeout 是浏览器启停请求的上限。
	browserTimeout = 45 * time.Second
	// maxViewers 是每块屏的桌面观看者上限（M45 起按屏计；线程 orb 只有 main，等同每台 orb）。
	maxViewers = 8
	// wsWriteTimeout 是桌面 WS 每次写的截止时间。
	wsWriteTimeout = 30 * time.Second
	// wsReadLimit 是桌面 WS 客户端单条消息上限。
	wsReadLimit int64 = 1 << 20
)

// maxNameRunes 是 Profile 名字的字符数上限。
const maxNameRunes = 40

// Orbs 是本包依赖的 orb 服务（*orbs.Service 实现）。
type Orbs interface {
	Get(ctx context.Context, orbID string) (db.Orb, error)
	EnsureUsable(ctx context.Context, orbID, feature string, wake bool, wait time.Duration) error
	Do(ctx context.Context, orbID string, req *http.Request) (*http.Response, error)
	// DialDesk 打开对接 screen 这块屏（空 = main）的 desk 流（M45）。
	DialDesk(ctx context.Context, orbID, screen string, clipboard bool) (*orbs.DeskConn, error)
	TouchUserCoalesced(ctx context.Context, orbID string)
	// CancelReclaim 取消 orb 正在进行的闲置回收（主人在用桌面）；BeginWrite 登记一次改动，见 orbs.Service.BeginWrite。
	CancelReclaim(ctx context.Context, orbID string)
	BeginWrite(ctx context.Context, orbID string) (done func(), err error)
	// ApplyDesktopReply 把 orbd 本机 API 回包（顶层字段即 screen 这块屏）写进镜像。
	ApplyDesktopReply(ctx context.Context, orbID, screen string, st apigen.LinkCtlDesktopStateParams)
	// RefreshDesktopScreen 推送 orb 更新（EventDesktop 带屏；空 = 不限于一块屏）。
	RefreshDesktopScreen(ctx context.Context, orbID, screen string)
	// HasFeature 报告 orb 当前已 hello 的 link 是否声明了 feature（非 main 屏的请求只发给声明了 desktop-screens 的 orbd）。
	HasFeature(orbID, feature string) bool
	SendProfileMode(ctx context.Context, orbID string, p apigen.LinkCtlProfileModeParams) error
	Subscribe(fn func(orbs.Event))
	SetDesktopHooks(h orbs.DesktopHooks)
}

// TicketRedeemer 兑换一次性 WS 票据（*auth.Tickets 实现）。
type TicketRedeemer interface {
	Redeem(ticket string) (auth.Principal, bool)
}

// PrincipalChecker 复核主体当前是否仍有效（*auth.Service 实现）。
type PrincipalChecker interface {
	PrincipalValid(ctx context.Context, p auth.Principal) (bool, error)
}

// Config 是服务配置。
type Config struct {
	DataDir string
	Box     *secrets.Box
	// Now 默认 time.Now。
	Now func() time.Time
	// Valid 非 nil 时，桌面 WS 登记连接之后再向库复核一次主体（与 /api/v1/ws 相同）。
	Valid PrincipalChecker
	// BindingChanged 在 orb 的 Profile 绑定变了之后调用（SetOrbProfile 写了新绑定、删除 Profile 清掉了 orb 的绑定）：
	// 有效出口可能随之改变，由 server 接到 browserproxy.Apply（M36）。nil = 不通知。
	BindingChanged func(ctx context.Context, orbID string)
	// ProfileProxyChanged 在 Profile 绑定的出口代理变了之后调用，由 server 接到 browserproxy.ApplyProfile（M36）。nil = 不通知。
	ProfileProxyChanged func(ctx context.Context, profileID string)
	// ParkIdle 是非 main 屏空闲多久后被 park（M45 D1；默认 15 分钟）。
	ParkIdle time.Duration
	// ParkInterval 是 park 循环的周期（默认 1 分钟）；负值 = 不跑循环（测试直接调用 parkIdle）。
	ParkInterval time.Duration
}

// bindingChanged 通知 orb 的 Profile 绑定变了（Config.BindingChanged）。
func (s *Service) bindingChanged(ctx context.Context, orbID string) {
	if s.cfg.BindingChanged != nil {
		s.cfg.BindingChanged(ctx, orbID)
	}
}

// Error 是带 HTTP 状态的业务错误；Conflict 非 nil 时（profile_in_use）API 以它作为响应体。
type Error struct {
	Code     string
	Status   int
	Message  string
	Conflict *apigen.ProfileInUseConflict
}

func (e *Error) Error() string { return "desktop: " + e.Code + ": " + e.Message }

// Coded 返回错误码与消息（threads 据此转成线程错误）。
func (e *Error) Coded() (code, message string) { return e.Code, e.Message }

// ErrorBody 返回要替代 {code, message} 的响应体；没有时为 nil。
func (e *Error) ErrorBody() any {
	if e.Conflict == nil {
		return nil
	}
	return e.Conflict
}

func errf(status int, code, msg string) *Error {
	return &Error{Code: code, Status: status, Message: msg}
}

var (
	errNotFound  = errf(http.StatusNotFound, "profile_not_found", "Profile 不存在")
	errNoProfile = errf(http.StatusConflict, "no_profile", "该 orb 没有独占持有 Profile")
	errReadonly  = errf(http.StatusConflict, "profile_readonly", "该 orb 以只读副本使用 Profile，不回写")
	// errSwapping 是 orb 正在搬迁（M37 热换）时拒绝改 Profile 绑定的错误（与 threads.CodeOrbSwapping 同码）。
	errSwapping = errf(http.StatusConflict, "orb_swapping", "这台 orb 正在更换规格；完成或取消后再改浏览器 Profile")
)

// Service 是 Profile 与桌面服务。
type Service struct {
	cfg     Config
	st      *store.Store
	o       Orbs
	tickets TicketRedeemer
	dir     string

	orbLocks  keyLocks
	profLocks keyLocks
	releases  queue[string]
	// modeFixes 是待纠正 Profile 使用方式的屏（DesktopReported 排入）；fixes 存每块屏最新上报的标记。
	modeFixes queue[deskKey]
	fixMu     sync.Mutex
	fixes     map[deskKey]reportedMode

	// activity 是 desktop.state 的 screens[] 里每块屏最近一次上报（park 判定的第一道筛选，见 screens.go）。
	actMu    sync.Mutex
	activity map[deskKey]apigen.LinkDesktopScreen

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	wmu     sync.Mutex
	viewers map[deskKey]int
	conns   map[*deskConn]struct{}

	// 测试钩子（生产为 nil）：onReleased 在释放队列处理完一个 orb 之后调用；beforeSave 在导出体写完、
	// 提交新修订之前调用；onWSDone 在一个桌面 WS 处理器完全退出（观看者名额已回收）后调用；
	// beforeLease 在保存读完绑定、复核租约之前调用；beforeSteal 在接管的每次 CAS 之前调用；
	// onModeFixed 在纠正队列处理完一块屏之后调用（参数为 deskKey.String()，main 屏即 orb id）。
	onReleased  func(orbID string)
	beforeSave  func(orbID string)
	onWSDone    func(orbID string)
	beforeLease func(orbID string)
	beforeSteal func(orbID string, attempt int)
	onModeFixed func(orbID string)
}

// New 创建服务：建 <data_dir>/browser-profiles/（0700）并清掉残留的 .tmp-*，注册生命周期钩子与 orb 事件订阅，
// 并补做启动前未完成的租约释放。
func New(cfg Config, st *store.Store, o Orbs, tickets TicketRedeemer) (*Service, error) {
	return newService(cfg, st, o, tickets, nil)
}

// newService 是 New 的实现；init 非 nil 时在任何后台循环启动之前调用（测试据此安装钩子）。
func newService(cfg Config, st *store.Store, o Orbs, tickets TicketRedeemer, init func(*Service)) (*Service, error) {
	if cfg.Box == nil {
		return nil, errors.New("desktop: Box 未配置")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ParkIdle <= 0 {
		cfg.ParkIdle = defaultParkIdle
	}
	if cfg.ParkInterval == 0 {
		cfg.ParkInterval = defaultParkInterval
	}
	dir := filepath.Join(cfg.DataDir, "browser-profiles")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("desktop: 创建 %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if tmps, err := filepath.Glob(filepath.Join(dir, "*", ".tmp-*")); err == nil {
		for _, p := range tmps {
			_ = os.Remove(p)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		cfg: cfg, st: st, o: o, tickets: tickets, dir: dir, ctx: ctx, cancel: cancel,
		orbLocks: keyLocks{m: map[string]*keyLock{}}, profLocks: keyLocks{m: map[string]*keyLock{}},
		viewers: map[deskKey]int{}, conns: map[*deskConn]struct{}{}, fixes: map[deskKey]reportedMode{},
		activity: map[deskKey]apigen.LinkDesktopScreen{},
	}
	s.releases.init()
	s.modeFixes.init()
	if init != nil {
		init(s)
	}
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.releaseLoop()
	}()
	go func() {
		defer s.wg.Done()
		s.modeFixLoop()
	}()
	if cfg.ParkInterval > 0 {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.parkLoop()
		}()
	}
	o.SetDesktopHooks(s)
	o.Subscribe(s.onOrbEvent)
	s.recoverReleases(ctx)
	return s, nil
}

// recoverReleases 把启动时仍持有租约的 orb 全部排入释放队列：释放任务只在内存里，orynd 在 orb 已进入
// frozen / stopped / failed / deleted 之后、释放完成之前重启（或关闭时队列里还有未处理的）会让租约一直挂着。
// releaseIfDown 在事务里按 orb 当前状态重新判定，运行中的持有者不受影响。
func (s *Service) recoverReleases(ctx context.Context) {
	ps, err := s.st.Q.ListBrowserProfiles(ctx)
	if err != nil {
		slog.Warn("启动时列出浏览器 Profile 失败，跳过租约补偿", "err", err)
		return
	}
	for _, p := range ps {
		if p.HolderOrbID != nil {
			s.releases.push(*p.HolderOrbID)
		}
	}
}

// Close 停止释放队列并断开全部桌面 WS。
func (s *Service) Close() {
	s.cancel()
	s.wmu.Lock()
	conns := make([]*deskConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.wmu.Unlock()
	for _, c := range conns {
		c.closeWith(websocket.StatusGoingAway, "server shutting down")
	}
	s.wg.Wait()
}

func (s *Service) nowMs() int64 { return s.cfg.Now().UnixMilli() }

// profileDir 是 Profile 的归档目录。
func (s *Service) profileDir(id string) string { return filepath.Join(s.dir, id) }

// archivePath 是 Profile 某个修订的归档文件。
func (s *Service) archivePath(id string, rev int64) string {
	return filepath.Join(s.profileDir(id), fmt.Sprintf("%d.oss", rev))
}

// archiveName 是归档加密时的关联数据（绑定 Profile 与修订，文件不能被挪作他用）。
func archiveName(id string, rev int64) string { return fmt.Sprintf("browser-profile/%s/%d", id, rev) }

// ---- orb 离开运行态时释放租约 ----

// onOrbEvent 是 orb 事件回调（同步、不得阻塞）：状态进入 frozen / stopped / failed / deleted 时排入释放队列。
func (s *Service) onOrbEvent(ev orbs.Event) {
	if ev.Kind != orbs.EventState || !orbDown(ev.To) {
		return
	}
	s.releases.push(ev.OrbID)
}

func orbDown(state string) bool {
	switch state {
	case orbs.StateFrozen, orbs.StateStopped, orbs.StateFailed, orbs.StateDeleted:
		return true
	}
	return false
}

func (s *Service) releaseLoop() {
	for {
		orbID, ok := s.releases.pop(s.ctx)
		if !ok {
			return
		}
		s.releaseIfDown(s.ctx, orbID)
		if s.onReleased != nil {
			s.onReleased(orbID)
		}
	}
}

// releaseIfDown 在 orb 仍处于非运行态时（同一事务内判断）释放它持有的租约：事件可能晚到，
// 期间 orb 已被唤醒并重新取得租约时不能误放。
func (s *Service) releaseIfDown(ctx context.Context, orbID string) {
	var n int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		orb, err := q.GetOrb(ctx, orbID)
		if err != nil || !orbDown(orb.State) {
			return err
		}
		n, err = q.ReleaseBrowserProfileByOrb(ctx, orbID)
		return err
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("释放浏览器 Profile 租约失败", "orb", orbID, "err", err)
		}
		return
	}
	if n > 0 {
		slog.Info("orb 离开运行态，释放浏览器 Profile 租约", "orb", orbID)
		s.o.RefreshDesktopScreen(ctx, orbID, "")
	}
}

// ---- 小工具 ----

// queue 是无界 FIFO（推入不阻塞），由单个消费者取出。
type queue[T any] struct {
	mu   sync.Mutex
	q    []T
	wake chan struct{}
}

func (q *queue[T]) init() { q.wake = make(chan struct{}, 1) }

func (q *queue[T]) push(v T) {
	q.mu.Lock()
	q.q = append(q.q, v)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *queue[T]) pop(ctx context.Context) (T, bool) {
	for {
		q.mu.Lock()
		if len(q.q) > 0 {
			v := q.q[0]
			q.q = q.q[1:]
			q.mu.Unlock()
			return v, true
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			var zero T
			return zero, false
		case <-q.wake:
		}
	}
}

// keyLocks 是按键的互斥锁，等锁可被 ctx 取消；不再使用的键随即回收。
type keyLocks struct {
	mu sync.Mutex
	m  map[string]*keyLock
}

type keyLock struct {
	ch   chan struct{}
	refs int
}

func (k *keyLocks) lock(ctx context.Context, key string) (func(), error) {
	k.mu.Lock()
	l := k.m[key]
	if l == nil {
		l = &keyLock{ch: make(chan struct{}, 1)}
		k.m[key] = l
	}
	l.refs++
	k.mu.Unlock()
	select {
	case l.ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-l.ch
				k.drop(key, l)
			})
		}, nil
	case <-ctx.Done():
		k.drop(key, l)
		return nil, ctx.Err()
	}
}

func (k *keyLocks) drop(key string, l *keyLock) {
	k.mu.Lock()
	l.refs--
	if l.refs == 0 {
		delete(k.m, key)
	}
	k.mu.Unlock()
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func strOr(p *string, def string) string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return def
	}
	return *p
}
