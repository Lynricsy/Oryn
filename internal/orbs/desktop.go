package orbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Desktop 与浏览器 Profile（M8 §3.1）：orbd 经 desktop.state 上报桌面全量状态，控制面只存镜像（orb_desktops）；
// Profile 的同步与保存由 internal/desktop 经 DesktopHooks 插在生命周期的三个点上（进入 ready 之前、冻结之前、shutdown 之前）。

const (
	// FeatureDesktop 是 M8 orbd 的 hello 特性：有 X11 桌面、desk 流与 /desktop/* 本机 API。
	FeatureDesktop = "desktop"
	// FeatureDesktopApps 是 M25 orbd 的 hello 特性：desktop.state 带 apps / windows，有应用启动、窗口操作与图标本机路由。
	FeatureDesktopApps = "desktop-apps"
	// FeatureDesktopScreens 是 M45 orbd 的 hello 特性：一台 orb 上可有多块屏（`main` 之外按需拉起、可 park）；desk 流头、
	// computer.call / computer.cancel、profile.mode 与 /desktop/* 本机 API 认识 screen，desktop.state 带 screens[]。
	FeatureDesktopScreens = "desktop-screens"
	// FeatureDesktopDemo 是 M47 orbd 的 hello 特性：本机路由 /desktop/demo/start|stop|delete（主人持有控制时的演示录制），
	// 控制状态带 demo。
	FeatureDesktopDemo = "desktop-demo"
	// EventDesktop 表示桌面镜像或 Profile 绑定变化（From == To == 当前状态）。
	EventDesktop = "desktop"
)

// MainScreen 是每台 orb 原有的那块屏（M45；X 显示 :1）。线程 orb、独立电脑与旧 orbd 只有它。
const MainScreen = "main"

// screenIDRe 是屏幕 id 的格式（与 orbd、库里的 CHECK 约束一致）。
var screenIDRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// ValidScreenID 报告 id 是否为合法的屏幕 id。
func ValidScreenID(id string) bool { return screenIDRe.MatchString(id) }

// ScreenOr 把空串规范成 MainScreen（各接口的 screen 参数缺省即 main）。
func ScreenOr(screen string) string {
	if screen == "" {
		return MainScreen
	}
	return screen
}

// 镜像里 apps / windows 的条数上限（与契约一致；超出的截掉，不让 orb 撑大镜像）。
const (
	maxDesktopApps    = 16
	maxDesktopWindows = 32
)

// profileModeTimeout 是 profile.mode 请求的应答超时。
const profileModeTimeout = 10 * time.Second

// deskDialTimeout 是开 desk 流加读到应答行的上限（变量仅为测试可缩短；生产代码不修改）。
var deskDialTimeout = 10 * time.Second

// DeskDialError 是 orbd 对 desk 流的拒绝；Code ∈ display_unavailable | failed | timeout。
type DeskDialError struct{ Code, Message string }

func (e *DeskDialError) Error() string {
	if e.Message == "" {
		return "orbs: desk dial rejected: " + e.Code
	}
	return "orbs: desk dial rejected: " + e.Code + ": " + e.Message
}

// DesktopHooks 由 internal/desktop 实现；每个方法自带超时，失败只记日志，不阻断生命周期。
// 只对 hello 声明了 desktop 的 link 调用。
type DesktopHooks interface {
	// BeforeReady 在 setup / resume 成功之后、进入 ready 之前调用（定下 orb 本地的 Profile 目录）。
	BeforeReady(ctx context.Context, orbID string)
	// NeedsFreezeSave 只读库：该 orb 独占持有 Profile 且有东西可存。
	NeedsFreezeSave(ctx context.Context, orbID string) bool
	// BeforeFreeze 在提交冻结之前调用（活体保存）。
	BeforeFreeze(ctx context.Context, orbID string)
	// BeforeShutdown 在向 orbd 发 shutdown 之前调用（关闭式保存）。
	BeforeShutdown(ctx context.Context, orbID string)
	// DesktopReported 在 orbd 报告的桌面状态写进镜像之后调用（不得阻塞）：报告里 orbd 本地的 Profile 使用方式
	// 与库里的绑定不一致时（例如迟到的 profile.mode 把当前持有者降成了只读），由实现方以库为准纠正。
	// st 的顶层字段属于 screen 这块屏（desktop.state 通知恒为 main，另在 screens[] 里带其余屏；本机 API 回包为请求的那块屏）。
	DesktopReported(orbID, screen string, st apigen.LinkCtlDesktopStateParams)
}

// SetDesktopHooks 设置 Profile 生命周期钩子；须在 orb link 接入之前调用。
func (s *Service) SetDesktopHooks(h DesktopHooks) {
	s.hmu.Lock()
	s.deskHooks = h
	s.hmu.Unlock()
}

// desktopHooksFor 返回 l 适用的钩子：已设置钩子且 l 的 hello 含 desktop；否则 nil。
func (s *Service) desktopHooksFor(l *orbLink) DesktopHooks {
	if l == nil || !l.helloSeen() || !slices.Contains(l.hello.Features, FeatureDesktop) {
		return nil
	}
	s.hmu.RLock()
	defer s.hmu.RUnlock()
	return s.deskHooks
}

// currentLink 返回 orb 当前的活动 link（可能尚未 hello）。
func (s *Service) currentLink(orbID string) *orbLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.links[orbID]
}

// preFreeze 在冻结提交之前给 Profile 一次活体保存的机会：钩子判定有东西可存，且闸门确认线程静止
// （commit 返回 false，不提交任何变化）之后才调用 BeforeFreeze。冻结本身之后仍由 freezeTx 复核空闲条件。
func (s *Service) preFreeze(ctx context.Context, orbID string) {
	h := s.desktopHooksFor(s.currentLink(orbID))
	if h == nil || !h.NeedsFreezeSave(ctx, orbID) {
		return
	}
	quiet := false
	s.tryQuiesce(orbID, func() bool { quiet = true; return false })
	if !quiet {
		return
	}
	h.BeforeFreeze(ctx, orbID)
}

// ApplyDesktopState 把 desktop.state 通知写进镜像（含 apps / windows）并发出 EventDesktop。顶层字段是 main 屏；
// M45：orbd 声明了 desktop-screens 时同一事务里再按 screens[] 写每块屏（含 state / lastActiveAt），见 applyScreens。
// browser 不合法则丢弃；orb 为 deleting / deleted 时不写。
func (s *Service) ApplyDesktopState(ctx context.Context, orbID string, st apigen.LinkCtlDesktopStateParams) {
	s.applyDesktop(ctx, orbID, MainScreen, st, true)
}

// ApplyDesktopReply 把 orbd 本机 API 回包里的状态快照写进 screen 这块屏的镜像（REST 的浏览器启停、控制接管、应用启动、
// 窗口操作；orbd 按 `?screen=` 应答，顶层字段就是那块屏），但不碰 apps / windows：回包与 desktop.state 通知走两条链路，
// 迟到的旧回包会把更新的窗口列表覆盖回去，而 orbd 每次状态变化都会发 desktop.state，两列只认通知不会丢更新。
// screen 为空 = main。其余同 ApplyDesktopState。
func (s *Service) ApplyDesktopReply(ctx context.Context, orbID, screen string, st apigen.LinkCtlDesktopStateParams) {
	s.applyDesktop(ctx, orbID, ScreenOr(screen), st, false)
}

// applyDesktop 写镜像；lists 为真（desktop.state 通知）时连同 apps / windows、转发器状态与 screens[] 一起写。
func (s *Service) applyDesktop(ctx context.Context, orbID, screen string, st apigen.LinkCtlDesktopStateParams, lists bool) {
	if !st.Browser.Valid() {
		slog.Warn("desktop.state 的 browser 无效，丢弃", "orb", orbID, "browser", truncUTF8(string(st.Browser), 32))
		return
	}
	// 旧 orbd 不发 screens[]；只认声明了 desktop-screens 的 orbd 上报的屏，Orb.screens 因此只出现在支持多屏的 orb 上
	multi := lists && s.linkHasFeature(orbID, FeatureDesktopScreens)
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		orb, err := q.GetOrb(ctx, orbID)
		if err != nil {
			return err
		}
		if orb.State == StateDeleting || orb.State == StateDeleted {
			return errOrbDeletedTx
		}
		now := s.nowMs()
		if err := writeDesktopScreen(ctx, q, orbID, screen, st, lists, now); err != nil {
			return err
		}
		if !lists {
			return nil
		}
		// 转发器状态（M36）同 apps / windows 只认通知；只在 hello 含 browser-proxy 时记下（非 NULL 即 OrbDesktop.proxy.supported），
		// 跑着转发器但镜像策略不指向它的 orbd（旧镜像、process provider 宿主机）记 NULL。转发器按 orb，记在 main 上
		var proxyState *string
		if st.Proxy != nil && s.linkHasFeature(orbID, FeatureBrowserProxy) {
			b, _ := json.Marshal(st.Proxy)
			proxyState = new(string(b))
		}
		if err := q.SetOrbDesktopProxyState(ctx, db.SetOrbDesktopProxyStateParams{OrbID: orbID, ProxyState: proxyState, Now: now, Screen: MainScreen}); err != nil {
			return err
		}
		if multi {
			return applyScreens(ctx, q, orbID, st.Screens, now)
		}
		return nil
	})
	if errors.Is(err, errOrbDeletedTx) {
		return
	}
	if err != nil {
		slog.Warn("写入桌面镜像失败", "orb", orbID, "err", err)
		return
	}
	if multi && len(st.Screens) > 0 {
		// 一次上报涉及多块屏
		s.RefreshDesktopScreen(ctx, orbID, "")
	} else {
		s.RefreshDesktopScreen(ctx, orbID, screen)
	}
	s.hmu.RLock()
	h := s.deskHooks
	s.hmu.RUnlock()
	if h != nil {
		h.DesktopReported(orbID, screen, st)
	}
}

// writeDesktopScreen 把 st 的顶层字段写进 (orbID, screen) 的镜像行；lists 为真时连同 apps / windows。
func writeDesktopScreen(ctx context.Context, q *db.Queries, orbID, screen string, st apigen.LinkCtlDesktopStateParams, lists bool, now int64) error {
	dirty := b2i(st.Dirty)
	if d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: screen}); err == nil && d.Dirty == 1 && dirty == 0 && reportsLateReadonly(st, d) {
		// orbd 把库里仍是独占的绑定报成了只读（迟到的 profile.mode 落地时 orbd 同时清了 dirty）：这份 dirty=false
		// 不可信，保留镜像里的 dirty，否则纠正完成之前的冻结 / 停机保存会因「没东西可存」被跳过
		dirty = 1
	}
	var control *string
	if st.Control != nil {
		b, _ := json.Marshal(st.Control)
		control = new(string(b))
	}
	if !lists {
		return q.UpsertOrbDesktopReply(ctx, db.UpsertOrbDesktopReplyParams{
			OrbID: orbID, Screen: screen, DisplayReady: b2i(st.DisplayReady), Browser: string(st.Browser), Dirty: dirty, Control: control, Now: now,
		})
	}
	return q.UpsertOrbDesktopState(ctx, db.UpsertOrbDesktopStateParams{
		OrbID: orbID, Screen: screen, DisplayReady: b2i(st.DisplayReady), Browser: string(st.Browser), Dirty: dirty, Control: control,
		Apps: desktopList(st.Apps, maxDesktopApps), Windows: desktopList(st.Windows, maxDesktopWindows), Now: now,
	})
}

// ScreenState 把 screens[] 的一项转成与 desktop.state 顶层同形的状态（顶层字段即这块屏）。
func ScreenState(sc apigen.LinkDesktopScreen) apigen.LinkCtlDesktopStateParams {
	return apigen.LinkCtlDesktopStateParams{
		DisplayReady: sc.DisplayReady, Browser: sc.Browser, Dirty: sc.Dirty, Control: sc.Control, Apps: sc.Apps, Windows: sc.Windows,
		ProfileID: sc.ProfileID, ProfileMode: sc.ProfileMode, ReadonlyReason: sc.ReadonlyReason,
	}
}

// applyScreens 按 screens[] 写每块屏：非 main 屏写镜像（main 的镜像已由顶层写过），每块屏都写 state / lastActiveAt。
// 上报里没有的非 main 屏标为 parked 而不删行：行上有这块屏的 Profile 绑定、本地修订与围栏代数，租约（holder_screen）
// 也跟着它；删行会让绑定丢失、租约悬空。orbd 对 park 过的屏照样上报 parked，只有它从磁盘上消失（电脑重置）时才会缺席。
func applyScreens(ctx context.Context, q *db.Queries, orbID string, screens []apigen.LinkDesktopScreen, now int64) error {
	seen := map[string]bool{MainScreen: true}
	for _, sc := range screens {
		if !ValidScreenID(sc.ID) || !sc.Browser.Valid() || !sc.State.Valid() {
			slog.Warn("desktop.state 的 screens[] 项无效，跳过", "orb", orbID, "screen", truncUTF8(sc.ID, 32))
			continue
		}
		if sc.ID != MainScreen {
			if err := writeDesktopScreen(ctx, q, orbID, sc.ID, ScreenState(sc), true, now); err != nil {
				return err
			}
		}
		seen[sc.ID] = true
		var last *int64
		if sc.LastActiveAt > 0 {
			last = new(sc.LastActiveAt)
		}
		if _, err := q.SetOrbDesktopActivity(ctx, db.SetOrbDesktopActivityParams{
			State: string(sc.State), LastActiveAt: last, OrbID: orbID, Screen: sc.ID,
		}); err != nil {
			return err
		}
	}
	rows, err := q.ListOrbDesktops(ctx, orbID)
	if err != nil {
		return err
	}
	for _, d := range rows {
		if seen[d.Screen] || d.State == string(apigen.LinkDesktopScreenStateParked) {
			continue
		}
		if _, err := q.SetOrbDesktopActivity(ctx, db.SetOrbDesktopActivityParams{
			State: string(apigen.LinkDesktopScreenStateParked), OrbID: orbID, Screen: d.Screen,
		}); err != nil {
			return err
		}
	}
	return nil
}

// desktopList 把 apps / windows 编成镜像列的 JSON：nil（旧 orbd 不发该字段）→ NULL；超过 limit 条的截掉。
func desktopList[T any](v []T, limit int) *string {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v[:min(len(v), limit)])
	return new(string(b))
}

// desktopListOf 读出镜像列：NULL 或解不开（不该出现）→ nil。
func desktopListOf[T any](col *string) []T {
	if col == nil {
		return nil
	}
	var v []T
	if json.Unmarshal([]byte(*col), &v) != nil {
		return nil
	}
	return v
}

// reportsLateReadonly 报告 desktop.state 是否把库里同一 Profile 的独占绑定报成了只读。
func reportsLateReadonly(st apigen.LinkCtlDesktopStateParams, d db.OrbDesktop) bool {
	return st.ProfileMode != nil && *st.ProfileMode == apigen.BrowserProfileAccessReadonly &&
		st.ProfileID != nil && d.ProfileID != nil && *st.ProfileID == *d.ProfileID &&
		d.ProfileMode == string(apigen.BrowserProfileAccessExclusive)
}

// onDesktopState 处理 desktop.state 通知。
func (s *Service) onDesktopState(ctx context.Context, orbID string, params json.RawMessage) {
	var p apigen.LinkCtlDesktopStateParams
	if err := json.Unmarshal(params, &p); err != nil {
		slog.Warn("desktop.state 参数无效", "orb", orbID, "err", err)
		return
	}
	s.ApplyDesktopState(ctx, orbID, p)
}

// RefreshDesktop 读取 orb 并发出 EventDesktop（桌面镜像或 Profile 绑定变化后推送 orb 更新；不指明屏）。
func (s *Service) RefreshDesktop(ctx context.Context, orbID string) {
	s.RefreshDesktopScreen(ctx, orbID, "")
}

// RefreshDesktopScreen 同 RefreshDesktop，事件的 Screen 为变化的那块屏（空 = 不限于一块屏）。
func (s *Service) RefreshDesktopScreen(ctx context.Context, orbID, screen string) {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		slog.Warn("刷新 orb 失败", "orb", orbID, "err", err)
		return
	}
	seq, err := s.st.Q.MaxOrbEventID(ctx, orb.ID)
	if err != nil {
		slog.Warn("读取 orb 事件序号失败", "orb", orb.ID, "err", err)
	}
	s.emit(Event{OrbID: orb.ID, Kind: EventDesktop, From: orb.State, To: orb.State, Orb: orb, Seq: seq, Screen: screen})
}

// SendProfileMode 经 ctl 向 orbd 发 profile.mode（10s）。无 link 或 orbd 不支持桌面时返回 ErrOrbNotReady / ErrOrbdOutdated；
// p.Screen 是非 main 屏而 orbd 未声明 desktop-screens 时同样 ErrOrbdOutdated。
func (s *Service) SendProfileMode(ctx context.Context, orbID string, p apigen.LinkCtlProfileModeParams) error {
	l := s.currentLink(orbID)
	if l == nil || !l.helloSeen() {
		return fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeatureDesktop) {
		return ErrOrbdOutdated
	}
	if p.Screen != nil && *p.Screen != MainScreen && !slices.Contains(l.hello.Features, FeatureDesktopScreens) {
		return ErrOrbdOutdated
	}
	cctx, cancel := context.WithTimeout(ctx, profileModeTimeout)
	defer cancel()
	var res apigen.LinkCtlOkResult
	return l.ctl.Call(cctx, string(apigen.MethodProfileMode), p, &res)
}

// DeskConn 是已握手的桌面流。Clipboard 为真时，写方向须按帧发送。
type DeskConn struct {
	net.Conn
	Clipboard bool
	DisplayID string
}

// DialDesk 在 orb 当前 link 上打开一条对接 screen 这块屏（空 = main）的 desk 流，读出 orbd 的应答行后返回该流。
// 无已 hello 的 link → ErrOrbNotReady；hello 未声明 desktop、或 screen 不是 main 而未声明
// desktop-screens → ErrOrbdOutdated；orbd 拒绝或应答超时 → *DeskDialError（目标屏拉起失败为 screen_unavailable）。
// 不检查 orb 状态（调用方先 EnsureUsable）。
func (s *Service) DialDesk(ctx context.Context, orbID, screen string, clipboard bool) (*DeskConn, error) {
	l := s.currentLink(orbID)
	if l == nil || !l.helloSeen() {
		return nil, fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeatureDesktop) {
		return nil, ErrOrbdOutdated
	}
	hdr := link.StreamHeader{T: link.StreamDesk, Clipboard: clipboard}
	if screen = ScreenOr(screen); screen != MainScreen {
		if !slices.Contains(l.hello.Features, FeatureDesktopScreens) {
			return nil, ErrOrbdOutdated
		}
		// main 省略 screen：旧 orbd 的流头与此前逐字节相同
		hdr.Screen = screen
	}
	deadline := time.Now().Add(deskDialTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	octx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	st, err := l.sess.Open(octx, hdr)
	if err != nil {
		if ctx.Err() == nil && octx.Err() != nil {
			return nil, &DeskDialError{Code: "timeout", Message: "opening the desk stream timed out"}
		}
		return nil, err
	}
	_ = st.SetReadDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = st.SetReadDeadline(time.Now()) })
	line, err := st.ReadLine(portalReplyMax)
	if !stop() {
		_ = st.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		_ = st.Close()
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, &DeskDialError{Code: "timeout", Message: "orbd did not answer the desk stream in time"}
		}
		return nil, fmt.Errorf("orbs: read desk reply: %w", err)
	}
	var rep apigen.LinkDeskReply
	if err := json.Unmarshal(line, &rep); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("orbs: invalid desk reply: %w", err)
	}
	if !rep.Ok {
		_ = st.Close()
		e := &DeskDialError{Code: "failed"}
		if rep.Code != nil && *rep.Code != "" {
			e.Code = *rep.Code
		}
		if rep.Message != nil {
			e.Message = *rep.Message
		}
		return nil, e
	}
	_ = st.SetReadDeadline(time.Time{})
	conn := &DeskConn{Conn: st, Clipboard: clipboard && rep.Clipboard != nil && *rep.Clipboard}
	if conn.Clipboard && rep.DisplayID != nil {
		conn.DisplayID = *rep.DisplayID
	}
	return conn, nil
}

// HolderView 返回使用 Profile 的 orb 的展示形态：线程（按创建时间）、代表线程（最早创建）及其标题、开始使用的时间。
func HolderView(ctx context.Context, q *db.Queries, orbID string, since int64) (apigen.BrowserProfileHolder, error) {
	ids, err := q.ListThreadIDsByOrb(ctx, &orbID)
	if err != nil {
		return apigen.BrowserProfileHolder{}, err
	}
	if ids == nil {
		ids = []string{}
	}
	h := apigen.BrowserProfileHolder{OrbID: orbID, ThreadIds: ids, Since: since}
	rep, err := q.GetOrbRepresentativeThread(ctx, orbID)
	switch {
	case err == nil:
		h.ThreadID, h.ThreadTitle = &rep.ID, new(store.DisplayTitle(rep.Title))
	case !errors.Is(err, sql.ErrNoRows):
		return apigen.BrowserProfileHolder{}, err
	}
	return h, nil
}

// DesktopView 返回 orb main 屏的桌面形态（Orb.desktop）；orbd 从未上报过 desktop.state（没有行或 reported=0）时为 nil。
func DesktopView(ctx context.Context, q *db.Queries, orbID string) (*apigen.OrbDesktop, error) {
	d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: MainScreen})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return desktopView(ctx, q, d)
}

// ScreensView 返回 Orb.screens（M45）：只在有上报过的非 main 屏时给出（只有声明了 desktop-screens 的 orbd 会上报，
// 见 applyDesktop），main 在前。main 一项的 desktop 取 mainView（View 里已按 orb 状态裁剪过的 Orb.desktop）；
// 其余屏的 desktop 不带 proxy（出口转发器按 orb，记在 main 上），orb 不在 ready 时同样去掉控制状态与应用 / 窗口。
func ScreensView(ctx context.Context, q *db.Queries, o db.Orb, mainView *apigen.OrbDesktop) ([]apigen.OrbScreen, error) {
	rows, err := q.ListOrbDesktops(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	return screenViews(ctx, q, o, mainView, rows)
}

func screenViews(ctx context.Context, q *db.Queries, o db.Orb, mainView *apigen.OrbDesktop, rows []db.OrbDesktop) ([]apigen.OrbScreen, error) {
	if !slices.ContainsFunc(rows, func(d db.OrbDesktop) bool { return d.Screen != MainScreen && d.Reported != 0 }) {
		return nil, nil
	}
	out := make([]apigen.OrbScreen, 0, len(rows))
	for _, d := range rows {
		if d.Screen != MainScreen && d.Reported == 0 {
			// 只有绑定、orbd 还没上报过的屏（先借 Profile、后第一次使用）
			continue
		}
		sc := apigen.OrbScreen{ID: d.Screen, State: apigen.OrbScreenState(d.State), LastActiveAt: d.LastActiveAt}
		if d.Screen == MainScreen {
			sc.Desktop = mainView
		} else {
			var err error
			if sc.Desktop, err = desktopView(ctx, q, d); err != nil {
				return nil, err
			}
			if sc.Desktop != nil {
				sc.Desktop.Proxy = nil
				if o.State != StateReady {
					sc.Desktop.Control, sc.Desktop.Apps, sc.Desktop.Windows = nil, nil, nil
				}
			}
		}
		out = append(out, sc)
	}
	return out, nil
}

// desktopView 返回一块屏的桌面形态；reported=0 时为 nil。
//
// profile.status：profile_error 非空 → error；只读绑定 → readonly；持有者是这块屏 → attached；
// 持有者是别的屏（本 orb 或别的 orb 上）→ in_use（带 heldBy）；否则 released。revision = local_rev（未装载为 0）。
func desktopView(ctx context.Context, q *db.Queries, d db.OrbDesktop) (*apigen.OrbDesktop, error) {
	if d.Reported == 0 {
		return nil, nil
	}
	var err error
	out := &apigen.OrbDesktop{DisplayReady: d.DisplayReady != 0, Browser: apigen.OrbBrowserStatus(d.Browser)}
	if d.Control != nil {
		var c apigen.OrbDesktopControl
		if json.Unmarshal([]byte(*d.Control), &c) == nil {
			out.Control = &c
		}
	}
	out.Apps = desktopListOf[apigen.OrbDesktopApp](d.Apps)
	out.Windows = desktopListOf[apigen.OrbDesktopWindow](d.Windows)
	if out.Proxy, err = desktopProxyView(ctx, q, d); err != nil {
		return nil, err
	}
	if d.ProfileID == nil {
		return out, nil
	}
	p, err := q.GetBrowserProfile(ctx, *d.ProfileID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	v := &apigen.OrbDesktopProfile{
		ID: p.ID, Name: p.Name, Mode: apigen.BrowserProfileAccess(d.ProfileMode), Revision: max(d.LocalRev, 0),
	}
	switch {
	case d.ProfileError != nil:
		v.Status, v.Error = apigen.OrbDesktopProfileStatusError, d.ProfileError
	case d.ProfileMode == string(apigen.BrowserProfileAccessReadonly):
		v.Status = apigen.OrbDesktopProfileStatusReadonly
		if d.ReadonlyReason != nil {
			reason := apigen.BrowserProfileReadonlyReason(*d.ReadonlyReason)
			v.ReadonlyReason = &reason
			if reason == apigen.BrowserProfileReadonlyReasonTakenOver {
				v.TakenOverBy = &apigen.OrbDesktopTakenOver{At: deref64(d.ReadonlyAt), ThreadID: d.ReadonlyByThreadID, ThreadTitle: d.ReadonlyBy}
			}
		}
	case HoldsProfile(p, d.OrbID, d.Screen):
		v.Status = apigen.OrbDesktopProfileStatusAttached
	case p.HolderOrbID != nil:
		v.Status = apigen.OrbDesktopProfileStatusInUse
		h, err := HolderView(ctx, q, *p.HolderOrbID, deref64(p.HeldAt))
		if err != nil {
			return nil, err
		}
		v.HeldBy = &h
	default:
		v.Status = apigen.OrbDesktopProfileStatusReleased
	}
	out.Profile = v
	return out, nil
}

// HoldsProfile 报告 Profile 的独占租约是否在 (orbID, screen) 这块屏手里（holder_screen 为 NULL 的旧行视为 main）。
func HoldsProfile(p db.BrowserProfile, orbID, screen string) bool {
	return p.HolderOrbID != nil && *p.HolderOrbID == orbID && ScreenOr(derefStr(p.HolderScreen)) == ScreenOr(screen)
}

// bindProfileIn 在事务内把 Profile 绑定到新 orb（mode 为 apigen.BrowserProfileMode，空 = exclusive）。
func bindProfileIn(ctx context.Context, q *db.Queries, orbID, profileID, mode string, now int64) error {
	return q.UpsertOrbDesktopProfile(ctx, ProfileBinding(orbID, profileID, apigen.BrowserProfileMode(mode), now))
}

// ProfileBinding 返回把 profileID（空 = 不用 Profile）以 mode 绑定到 orb main 屏的参数（别的屏由调用方改 Screen）：
// readonly → 只读副本（原因 requested）；takeover → 独占并在下次同步时接管；其余 → 独占。
func ProfileBinding(orbID, profileID string, mode apigen.BrowserProfileMode, now int64) db.UpsertOrbDesktopProfileParams {
	p := db.UpsertOrbDesktopProfileParams{OrbID: orbID, ProfileMode: string(apigen.BrowserProfileAccessExclusive), Now: now, Screen: MainScreen}
	if profileID == "" {
		return p
	}
	p.ProfileID = &profileID
	switch mode {
	case apigen.BrowserProfileModeReadonly:
		reason := string(apigen.BrowserProfileReadonlyReasonRequested)
		p.ProfileMode, p.ReadonlyReason, p.ReadonlyAt = string(apigen.BrowserProfileAccessReadonly), &reason, &now
	case apigen.BrowserProfileModeTakeover:
		p.Takeover = 1
	}
	return p
}
