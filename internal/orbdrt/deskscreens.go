package orbdrt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 每 Bot 一块屏（M45 方案 1）：一台 orb 上除了原有的 `main`（:1）之外，可以按需拉起任意多块屏。
// orbd 只认不透明的屏幕 id（^[a-z0-9]{1,16}$），不知道 Bot。每块屏是一个 desktop（desktop.go），各有一套
// Xvnc + session dbus + openbox + 窗口监视 + Chromium + CDP 前门 + 控制状态 + 录制器；监督与退避按屏，
// 一块屏崩溃不牵连别的屏。
//
//   - ensure(id)：创建或从 park 恢复（同一块屏的并发 ensure 共用一次拉起），等显示就绪；
//   - park(id)：停 Chromium → 执行器 → openbox → dbus → Xvnc，保留目录（Profile、标记）；main 不能 park；
//   - 显示号从 :2 起取第一个空闲的（跳过 X 锁或 X socket 已存在的号与本进程里别的屏占着的号，判断用 DesktopTmpDir）；
//   - 目录 ~/.oryn/desktop/screens/<id>/{vnc.sock,profile,profile.json,run/,omp-desktop.yml}，录屏 ~/recordings/<id>/；
//   - CDP 前门监听 127.0.0.1:0，屏存在期间端口不变（park 后照常监听，但不再起浏览器），地址写进这块屏的执行器覆盖层。
//
// orbd 启动时把 screens/ 下已有的目录登记为已 park 的屏（不起进程），控制面经 desktop.state 的 screens[] 看到它们。
// 何时 park 由控制面决定（空闲判定用 screens[] 里的 lastActiveAt、viewers、inflight、recording）。

const (
	// mainScreen 是原有那块屏（:1、~/.oryn/vnc.sock、~/.oryn/desktop/profile、CDP 7822、~/recordings/）。
	mainScreen = "main"
	// screenEnsureWait 是 ensure 等新屏显示就绪的缺省上限（desk 流、computer.call 与本机 API 用）。
	screenEnsureWait = 30 * time.Second
	// firstScreenDisplay / maxScreenDisplay 是非 main 屏可分配的显示号范围。
	firstScreenDisplay = 2
	maxScreenDisplay   = 999
)

var screenIDRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// screenArg 取可选的 screen 参数（省略 = 空串 = main）。
func screenArg(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// validScreenID 报告 id 是否是合法的屏幕 id（main 也合法）。
func validScreenID(id string) bool { return screenIDRe.MatchString(id) }

// screensRoot 是非 main 屏的状态目录的父目录。
func screensRoot(home string) string { return filepath.Join(home, ".oryn", "desktop", "screens") }

var (
	errScreenNotFound = errors.New("desktop: no such screen")
	errParkMain       = errors.New("desktop: the main screen cannot be parked")
	errScreenParked   = errors.New("desktop: the screen was parked")
	errScreensClosed  = errors.New("desktop: orbd is shutting down")
)

// screenSet 是一台 orb 上的全部屏（main 由 r.desk 持有，其余在 screens 里）。
type screenSet struct {
	main *desktop

	// createMu 串行化新建屏（建目录、监听 CDP 前门、写覆盖层）。
	createMu sync.Mutex

	mu      sync.Mutex
	screens map[string]*desktop // 非 main 屏，建了就不删（park 只停进程）
	inUse   map[int]string      // 显示号 → 占用它的屏（运行中的非 main 屏）
	ctx     context.Context     // Run 开始后的运行时 ctx；之前为 nil
	closed  bool
	wg      sync.WaitGroup // 屏的后台 goroutine（显示栈、CDP 前门）

	// snapMu 保护 snaps：非 main 屏最近一次交出的 LinkDesktopScreen（main 的快照只读这里，不碰别的屏的 mu）。
	snapMu sync.Mutex
	snapsM map[string]apigen.LinkDesktopScreen
}

func newScreenSet(main *desktop) *screenSet {
	return &screenSet{main: main, screens: map[string]*desktop{}, inUse: map[int]string{}, snapsM: map[string]apigen.LinkDesktopScreen{}}
}

// loadParked 把 screens/ 下已有的屏目录登记为已 park 的屏。
func (s *screenSet) loadParked() {
	ents, err := os.ReadDir(screensRoot(s.main.r.home))
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() || e.Name() == mainScreen || !validScreenID(e.Name()) {
			continue
		}
		if _, err := s.getOrCreate(e.Name()); err != nil {
			s.main.log.Warn("register parked screen failed", "screen", e.Name(), "err", err)
		}
	}
}

// start 在 Run 里调用：记下运行时 ctx，给已登记的屏起 CDP 前门。之后新建的屏在 getOrCreate 里自己起。
func (s *screenSet) start(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	list := make([]*desktop, 0, len(s.screens))
	for _, d := range s.screens {
		list = append(list, d)
	}
	s.mu.Unlock()
	for _, d := range list {
		s.goroutine(func() { d.serveCDP(ctx) })
	}
}

// goroutine 在 wg 里起 fn；已关闭（Run 正在退出）时不起，返回 false。
func (s *screenSet) goroutine(fn func()) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		fn()
	}()
	return true
}

// wait 在运行时 ctx 结束后调用：不再起新的 goroutine，等已有的（显示栈的进程都已被杀、CDP 前门已关）退出。
func (s *screenSet) wait() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()
}

// all 返回全部屏：main 在前，其余按 id 排序。
func (s *screenSet) all() []*desktop {
	s.mu.Lock()
	ids := make([]string, 0, len(s.screens))
	for id := range s.screens {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := []*desktop{s.main}
	for _, id := range ids {
		out = append(out, s.screens[id])
	}
	s.mu.Unlock()
	return out
}

// get 返回屏 id（空串 = main）；不存在为 nil。
func (s *screenSet) get(id string) *desktop {
	if id == "" || id == mainScreen {
		return s.main
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screens[id]
}

// getOrCreate 返回屏 id，不存在时新建（已 park，不起进程）。
func (s *screenSet) getOrCreate(id string) (*desktop, error) {
	if d := s.get(id); d != nil {
		return d, nil
	}
	if !validScreenID(id) {
		return nil, fmt.Errorf("desktop: invalid screen id %q", id)
	}
	s.createMu.Lock()
	defer s.createMu.Unlock()
	if d := s.get(id); d != nil {
		return d, nil
	}
	d, err := newScreen(s, id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.screens[id] = d
	ctx := s.ctx
	s.mu.Unlock()
	if ctx != nil {
		s.goroutine(func() { d.serveCDP(ctx) })
	}
	// 交出这块屏的首个快照：screens[] 自此出现在 main 的 desktop.state 里。
	d.mu.Lock()
	d.unlockAndEmit()
	d.log.Info("screen registered", "cdp", d.cdpAddr())
	return d, nil
}

// newScreen 建一块非 main 屏（已 park）：建目录、监听 CDP 前门、写执行器覆盖层、读 Profile 标记。
// 标记不存在时定为「不用 Profile」（同 DELETE /desktop/profile）：控制面之后可以照常 PUT 一个 Profile 进来。
func newScreen(s *screenSet, id string) (*desktop, error) {
	m := s.main
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen CDP front door: %w", err)
	}
	d := &desktop{
		r:          m.r,
		log:        m.log.With("screen", id),
		cdpLn:      ln,
		tmpDir:     m.tmpDir,
		backoff:    m.backoff,
		id:         id,
		set:        s,
		browser:    apigen.OrbBrowserStatusStopped,
		changed:    make(chan struct{}),
		cdpSem:     make(chan struct{}, maxCDPConns),
		logs:       map[string]*serviceLog{},
		sandbox:    m.sandbox,
		newWM:      m.newWM,
		apps:       m.apps,
		iconDir:    m.iconDir,
		appOf:      m.appOf,
		ctlT:       m.ctlT,
		parked:     true,
		lastActive: time.Now(),
	}
	d.rec = newDeskRecorder(d)
	fail := func(err error) (*desktop, error) {
		_ = ln.Close()
		return nil, err
	}
	if err := os.MkdirAll(d.dir(), 0o700); err != nil {
		return fail(err)
	}
	if err := d.ensureSockDir(); err != nil {
		return fail(err)
	}
	if err := writeFileAtomic(d.overlayPath(), desktopOverlay(d.cdpAddr()), 0o644); err != nil {
		return fail(err)
	}
	d.loadMarker()
	_ = os.RemoveAll(d.profileNewDir())
	if d.marker == nil {
		d.opMu.Lock()
		err := d.commitMarker(profileMarker{OrbID: d.r.cfg.OrbID}, new(false))
		d.opMu.Unlock()
		if err != nil {
			return fail(err)
		}
	}
	return d, nil
}

// overlayPath 是这块屏的执行器用的 omp 设置覆盖层（browser.cdpUrl 指向这块屏的 CDP 前门）。
func (d *desktop) overlayPath() string {
	if d.id != mainScreen {
		return filepath.Join(d.dir(), "omp-desktop.yml")
	}
	return d.r.desktopOverlayPath()
}

// ensure 确保屏 id 在运行并等它的显示就绪（至多到 ctx 截止）；main 直接返回。显示栈启动失败（正在退避重启）时
// 立即返回错误，不等下一次重试。
func (s *screenSet) ensure(ctx context.Context, id string) (*desktop, error) {
	if id == "" || id == mainScreen {
		return s.main, nil
	}
	d, err := s.getOrCreate(id)
	if err != nil {
		return nil, err
	}
	if err := d.launch(); err != nil {
		return nil, err
	}
	if err := d.waitReady(ctx); err != nil {
		return nil, err
	}
	return d, nil
}

// launch 在这块屏没在运行时分配显示号并起显示栈；已在运行时什么都不做。lifeMu 让并发的 ensure 只起一次，
// 也让 ensure 与 park 串行。
func (d *desktop) launch() error {
	d.lifeMu.Lock()
	defer d.lifeMu.Unlock()
	if d.runDone != nil {
		return nil
	}
	s := d.set
	// 运行时 ctx 在 New 里就建好（Run 用的也是它）：Run 起来之前到达的 ensure 同样能拉起。
	base := d.r.ctx
	if base == nil || base.Err() != nil {
		return errScreensClosed
	}
	n, err := s.allocDisplay(d.id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(base)
	done := make(chan struct{})
	d.mu.Lock()
	d.display = ":" + strconv.Itoa(n)
	d.parked, d.failing = false, false
	d.lastActive = time.Now()
	d.bumpLocked()
	d.unlockAndEmit()
	if !s.goroutine(func() {
		defer close(done)
		d.run(ctx)
	}) {
		cancel()
		s.releaseDisplay(d.id)
		d.mu.Lock()
		d.display, d.parked = "", true
		d.bumpLocked()
		d.unlockAndEmit()
		return errScreensClosed
	}
	d.runCancel, d.runDone = cancel, done
	d.log.Info("screen starting", "display", ":"+strconv.Itoa(n))
	return nil
}

// waitReady 等显示就绪；屏被 park 或显示栈失败时返回错误。
func (d *desktop) waitReady(ctx context.Context) error {
	for {
		d.mu.Lock()
		ready, parked, failing, ch := d.displayReady, d.parked, d.failing, d.changed
		d.mu.Unlock()
		switch {
		case ready:
			return nil
		case parked:
			return errScreenParked
		case failing:
			return fmt.Errorf("desktop: the display of screen %s failed to start (see ~/.cache/oryn/logs/desktop/screens/%s/)", d.id, d.id)
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return fmt.Errorf("desktop: screen %s did not become ready: %w", d.id, ctx.Err())
		}
	}
}

// park 停掉屏 id 的全部进程（Chromium 优雅关闭 → 执行器 → openbox → dbus → Xvnc），保留目录；已 park 时什么都不做。
func (s *screenSet) park(id string) error {
	if id == "" || id == mainScreen {
		return errParkMain
	}
	d := s.get(id)
	if d == nil {
		return errScreenNotFound
	}
	d.lifeMu.Lock()
	defer d.lifeMu.Unlock()
	if d.runDone == nil {
		return nil
	}
	// 先置 parked：此后 CDP 前门与应用启动都不再起浏览器。
	d.mu.Lock()
	d.parked = true
	d.bumpLocked()
	d.unlockAndEmit()
	d.rec.stopForControl()
	d.stopBrowser(browserStopGrace)
	if c := d.r.comp; c != nil {
		c.stopScreen(d.id, computerStopGrace)
	}
	d.releaseControl(true)
	// 取消显示栈：runDisplayOnce 依次 SIGKILL openbox、dbus、Xvnc 的进程组并等它们被回收。
	d.runCancel()
	<-d.runDone
	d.runCancel, d.runDone = nil, nil
	d.cleanStale()
	s.releaseDisplay(d.id)
	d.mu.Lock()
	d.display, d.failing = "", false
	d.lastActive = time.Now()
	d.bumpLocked()
	d.unlockAndEmit()
	d.log.Info("screen parked")
	return nil
}

// allocDisplay 从 :2 起取第一个空闲的显示号登记给屏 id：跳过本进程里别的屏占着的号，以及 tmpDir 里已有
// X 锁（.X<n>-lock）或 X socket（.X11-unix/X<n>）的号（宿主上别的 X 服务、上一个 orbd 留下的残余都算占用）。
func (s *screenSet) allocDisplay(id string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n, owner := range s.inUse {
		if owner == id {
			delete(s.inUse, n)
		}
	}
	tmp := s.main.tmpDir
	for n := firstScreenDisplay; n <= maxScreenDisplay; n++ {
		if _, taken := s.inUse[n]; taken {
			continue
		}
		if displayOccupied(tmp, n) {
			continue
		}
		s.inUse[n] = id
		return n, nil
	}
	return 0, fmt.Errorf("desktop: no free X display in :%d–:%d", firstScreenDisplay, maxScreenDisplay)
}

// displayOccupied 报告 tmpDir 里显示 n 的 X 锁或 X socket 是否存在（含无法判断的情形）。
func displayOccupied(tmpDir string, n int) bool {
	for _, p := range []string{
		filepath.Join(tmpDir, ".X"+strconv.Itoa(n)+"-lock"),
		filepath.Join(tmpDir, ".X11-unix", "X"+strconv.Itoa(n)),
	} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// releaseDisplay 撤销屏 id 的显示号登记。
func (s *screenSet) releaseDisplay(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n, owner := range s.inUse {
		if owner == id {
			delete(s.inUse, n)
		}
	}
}

// ---- 状态 ----

// putSnap 记下非 main 屏最近一次交出的状态。
func (s *screenSet) putSnap(scr apigen.LinkDesktopScreen) {
	s.snapMu.Lock()
	s.snapsM[scr.ID] = scr
	s.snapMu.Unlock()
}

// snaps 返回非 main 屏最近交出的状态（按 id 排序）；没有非 main 屏时为空。
func (s *screenSet) snaps() []apigen.LinkDesktopScreen {
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	if len(s.snapsM) == 0 {
		return nil
	}
	out := make([]apigen.LinkDesktopScreen, 0, len(s.snapsM))
	for _, v := range s.snapsM {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b apigen.LinkDesktopScreen) int {
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		}
		return 0
	})
	return out
}

// list 返回全部屏的当前状态（main 在前）。
func (s *screenSet) list() []apigen.LinkDesktopScreen {
	all := s.all()
	out := make([]apigen.LinkDesktopScreen, 0, len(all))
	for _, d := range all {
		out = append(out, d.screen())
	}
	return out
}

// screen 返回这块屏的 LinkDesktopScreen。
func (d *desktop) screen() apigen.LinkDesktopScreen {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.screenLocked()
}

// screenLocked 同 screen，调用方持有 mu。
func (d *desktop) screenLocked() apigen.LinkDesktopScreen {
	st := apigen.LinkDesktopScreen{
		ID:           d.id,
		Display:      d.display,
		State:        d.stateLocked(),
		DisplayReady: d.displayReady,
		Browser:      d.browser,
		Control:      new(d.controlLocked()),
		Dirty:        d.dirty,
		Recording:    d.ctl.recording,
		Viewers:      d.ctl.viewers,
		Inflight:     d.inflight,
		LastActiveAt: d.lastActive.UnixMilli(),
		Windows:      d.windowsLocked(),
		Apps:         d.appsLocked(),
	}
	if m := d.marker; m != nil && m.ProfileID != "" {
		mode := m.access()
		st.ProfileID = new(m.ProfileID)
		st.ProfileMode = new(mode)
		if mode == apigen.BrowserProfileAccessReadonly {
			st.Dirty = false
			st.ReadonlyReason = new(m.readonlyReason())
		}
	}
	return st
}

// stateLocked 返回屏的运行状态。调用方持有 mu。
func (d *desktop) stateLocked() apigen.LinkDesktopScreenState {
	switch {
	case d.parked:
		return apigen.LinkDesktopScreenStateParked
	case d.displayReady:
		return apigen.LinkDesktopScreenStateReady
	case d.failing:
		return apigen.LinkDesktopScreenStateFailed
	}
	return apigen.LinkDesktopScreenStateStarting
}

// setFailing 标记显示栈刚失败（run 在退避前调用）；显示再次就绪时清除。
func (d *desktop) setFailing() {
	d.mu.Lock()
	if !d.failing {
		d.failing = true
		d.bumpLocked()
	}
	d.unlockAndEmit()
}

// noteCall 记一次执行器调用的开始（delta=+1）或结束（-1）：在途数与最近活动随 screens[] 上报。
func (d *desktop) noteCall(delta int) {
	d.mu.Lock()
	d.inflight += delta
	d.lastActive = time.Now()
	d.unlockAndEmit()
}

// ---- 整台 orb ----

// browserGroups 返回各屏正在运行的浏览器的进程组号，以及是否有屏处在来源归属的不稳定窗口。
func (s *screenSet) browserGroups() (pgids []int, unsettled bool) {
	for _, d := range s.all() {
		pg, u := d.proxyBrowser()
		if pg != 0 {
			pgids = append(pgids, pg)
		}
		unsettled = unsettled || u
	}
	return pgids, unsettled
}

// reservedPort 报告 port 是否是某块屏的 CDP 前门或其 Chromium 的 DevTools 端口。
func (s *screenSet) reservedPort(port int) bool {
	for _, d := range s.all() {
		if port == d.cdpPort() || port == d.devtoolsPort() {
			return true
		}
	}
	return false
}

// stopBrowsers 并行优雅停止各屏的浏览器（orbd 优雅退出时用）。
func (s *screenSet) stopBrowsers(grace time.Duration) {
	var wg sync.WaitGroup
	for _, d := range s.all() {
		wg.Go(func() { d.stopBrowser(grace) })
	}
	wg.Wait()
}

// ---- 本机 API ----

// screenOf 解析请求的 `?screen=`（缺省 main）：不合法回 400，不存在回 404 screen_not_found；create 时不存在就新建（已 park）。
func (s *screenSet) screenOf(req *http.Request, create bool) (*desktop, error) {
	id := req.URL.Query().Get("screen")
	if id == "" || id == mainScreen {
		return s.main, nil
	}
	if !validScreenID(id) {
		return nil, badRequest("invalid screen=%q", id)
	}
	if create {
		d, err := s.getOrCreate(id)
		if err != nil {
			return nil, errf(http.StatusInternalServerError, "failed", "%v", err)
		}
		return d, nil
	}
	if d := s.get(id); d != nil {
		return d, nil
	}
	return nil, errf(http.StatusNotFound, "screen_not_found", "no screen %q on this orb", id)
}

// screenRoutes 挂 GET /desktop/screens、POST /desktop/screens/{id}/ensure|park。
func (r *Runtime) screenRoutes(route func(string, func(*desktop, http.ResponseWriter, *http.Request))) {
	route("GET /desktop/screens", func(d *desktop, w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"screens": d.set.list()})
	})
	route("POST /desktop/screens/{id}/ensure", func(d *desktop, w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if !validScreenID(id) {
			writeErr(w, badRequest("invalid screen id %q", id))
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), screenEnsureWait)
		defer cancel()
		s, err := d.set.ensure(ctx, id)
		if err != nil {
			writeErr(w, errf(http.StatusServiceUnavailable, deskScreenUnavailable, "%v", err))
			return
		}
		writeJSON(w, http.StatusOK, s.screen())
	})
	route("POST /desktop/screens/{id}/park", func(d *desktop, w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		switch err := d.set.park(id); {
		case errors.Is(err, errParkMain):
			writeErr(w, badRequest("the main screen cannot be parked"))
		case errors.Is(err, errScreenNotFound):
			writeErr(w, errf(http.StatusNotFound, "screen_not_found", "no screen %q on this orb", id))
		case err != nil:
			writeErr(w, errf(http.StatusInternalServerError, "failed", "park screen %s: %v", id, err))
		default:
			writeJSON(w, http.StatusOK, d.set.get(id).screen())
		}
	})
}
