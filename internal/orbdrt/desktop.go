package orbdrt

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 桌面（M8 计划 2.1–2.3、2.8）：常驻的显示栈（Xvnc + openbox）、按需启动且只此一个的 Chromium，
// 以及 desktop.state 上报。Xvnc 只开 unix socket（$HOME/.oryn/vnc.sock），不监听 TCP；
// Chromium 用固定的 user-data-dir（$HOME/.oryn/desktop/profile），DevTools 端口每次启动由 orbd 选一个空闲端口，
// 以本次子进程 stderr 打出的 `DevTools listening on` 端点为准（devtoolsWatch），对 agent 只经 CDP 前门（cdpfront.go）暴露。
// 冻结（docker pause）原样保留浏览器；进程退出后不自动重启。
// M25：显示栈里还有 session dbus（$HOME/.oryn/desktop/run/bus），给 GTK 应用与 agent 提供 AT-SPI 无障碍总线。

const (
	// DefaultDesktopCDPAddr 是 CDP 前门的默认监听地址。
	DefaultDesktopCDPAddr = "127.0.0.1:7822"

	desktopDisplay  = ":1"
	desktopGeometry = "1280x800"

	displayReadyTimeout  = 15 * time.Second
	displayProbeInterval = 50 * time.Millisecond
	// displayStableAfter：显示栈单次存活这么久之后，重启退避清零。
	displayStableAfter = 60 * time.Second
	// dbusReadyTimeout 是 dbus-daemon 启动后等它的套接字可连的上限；超时照常继续（只是没有无障碍树）。
	dbusReadyTimeout = 5 * time.Second
	// desktopBackground 是根窗口的底色，由 xsetroot 在每次显示就绪时设置。取网页浅色 --panel（oklch(0.992 0.003 235)），
	// 让远端桌面的空白处与网页里包着它的面板同色，两者只靠舞台的细边框分隔。
	desktopBackground = "#fbfdfe"
	// xsetrootTimeout 是 xsetroot 这个一次性命令的上限。
	xsetrootTimeout = 5 * time.Second

	// browserStartWait 是「显示就绪 + Profile 已定 + DevTools 就绪」的合计等待。
	browserStartWait = 30 * time.Second
	// browserReadyTimeout 是进程启动后等 DevTools 就绪的上限。
	browserReadyTimeout = 20 * time.Second
	// browserStopGrace 是 SIGTERM 之后到进程组 SIGKILL 的等待。
	browserStopGrace = 10 * time.Second
)

// errNotReady 是显示未就绪或 Profile 未定时 startBrowser 的错误（本机 API 映射为 409 not_ready）。
var errNotReady = errors.New("desktop: display or browser profile not ready")

// desktopBinaries 是启用桌面所需的三个可执行文件（缺任一则桌面整体禁用）。
var desktopBinaries = []string{"Xvnc", "openbox", "chromium"}

// defaultDesktopBackoff 是显示栈第 n 次（从 1 起）连续失败后的重启等待：1s、2s、4s、8s、16s、30s 封顶。
func defaultDesktopBackoff(n int) time.Duration {
	d := time.Second << min(n-1, 5)
	return min(d, 30*time.Second)
}

// desktopProc 的 pid 只用于展示和识别；停止必须经由启动时取得的组。
type desktopProc struct {
	pid   int
	group *procgroup.Group
}

// browserProc 是一个已启动的 Chromium 主进程（同时是进程组组长）。
type browserProc struct {
	desktopProc
	// exited 在进程被回收、状态已改回 stopped 之后关闭。
	exited chan struct{}
}

// desktop 是一块屏（M45）：`main` 是原有的 `:1`（r.desk），其余屏由 screenSet（deskscreens.go）按需拉起、可 park。
// 每块屏各有显示栈、session dbus、窗口监视、Chromium、CDP 前门、控制状态、观看者计数与录制器；
// 应用清单、图标目录、沙箱探测与出口转发器在屏之间共用。
type desktop struct {
	r       *Runtime
	log     *slog.Logger
	cdpLn   net.Listener
	tmpDir  string // X 锁与 X socket 所在目录（/tmp）
	backoff func(int) time.Duration
	onState func(apigen.LinkCtlDesktopStateParams)

	// id 是屏幕 id（main = 原有的 :1）；set 是这台 orb 的全部屏（各屏共用同一个）。
	id  string
	set *screenSet

	// opMu 串行化「启动浏览器进程」「装载」「清空」「导出」与 profile.mode（计划 2.6）。
	opMu sync.Mutex

	mu sync.Mutex
	// display 是这块屏的 X 显示（main 恒为 :1；其余屏每次从 park 拉起时重新分配）。
	display      string
	displayReady bool
	displayID    string // 每次 Xvnc 启动都不同，包括 orbd 自己重启的情况
	xvncPid      int
	browser      apigen.OrbBrowserStatus
	proc         *browserProc
	devPort      int
	// devWS 是本次浏览器的浏览器级 DevTools 端点（ws://127.0.0.1:<devPort>/devtools/browser/<id>），取自它自己的 stderr；
	// orbd 自己的 CDP 调用（Cookie、Browser.close）只拨它，不信 /json/version 的应答。未运行为空。
	devWS   string
	dirty   bool
	marker  *profileMarker // nil = Profile 未定（还没收到控制面的 PUT / DELETE）
	changed chan struct{}  // 任何状态变化时关闭并替换
	ctl     deskControl    // 控制状态（deskcontrol.go）
	// exitedAt 是浏览器最近一次退出（被回收）的时刻：之后 browserUnsettledAfterExit 内是出口转发器来源归属的
	// 不稳定窗口（M36）。
	exitedAt time.Time

	// 屏幕的运行状态（M45，deskscreens.go；受 mu 保护）。
	parked   bool // 进程已停（非 main 屏从磁盘认出或 park 之后；main 从不）
	failing  bool // 显示栈刚失败、正按退避重启；显示就绪时清除
	inflight int  // 这块屏的执行器上进行中的调用数（computer.go）
	// lastActive 是最近一次活动（拉起、观看者进出、接管 / 交还、录制开始 / 结束、执行器调用开始 / 结束、CDP 前门新连接、
	// 应用启动与窗口操作、显式 ensure），一律经 activeLocked 记。
	lastActive time.Time
	// resvToken / resvUntil：控制面为空闲 park 取得的预留（POST /desktop/screens/{id}/reserve 登记，park?token= 消费）。
	// 任何新活动（activeLocked）或控制状态变化都清掉它；控制面写回用的导出 / 关闭式保存不算活动。空串 = 没有预留。
	resvToken string
	resvUntil time.Time
	// runCancel / runDone：非 main 屏显示栈的运行（ensure 起、park 停）；只在 lifeMu 下读写，nil = 没在运行。
	lifeMu    sync.Mutex
	runCancel context.CancelFunc
	runDone   chan struct{}

	// 桌面 resume 脚本（M25，deskresume.go）。
	displayGen uint64 // runDisplayOnce 每次走到 openbox 起来加 1
	resumedGen uint64 // 最近一次已执行 resume 脚本的显示代数
	wsReady    bool   // 本进程里 runSetupLocked 返回过（工作区已就绪）
	wsDir      string // workspaceReady 记下的工作目录

	// 窗口监视（M25，deskwin.go）。
	newWM     func(sock string) wmClient  // 缺省 newXWM
	wm        wmClient                    // 当前显示代的窗口管理器客户端；显示失效时为 nil
	wins      []winInfo                   // 最新的顶层窗口列表（_NET_CLIENT_LIST 顺序）；显示失效时清空
	appOf     func(class []string) string // WM_CLASS → 应用 id（按清单的 wmClass）；返回空串 = 不属于任何应用
	winsAt    time.Time                   // 上一次窗口上报的时间
	winsTimer *time.Timer                 // 已排定的合并上报；nil = 没有

	// 桌面应用（M25，deskapps.go）。apps 与 iconDir 在 newDesktop 里定下后不再改。
	apps     []deskApp
	iconDir  string
	launches map[string]*appLaunch // 应用 id → 未完成的启动（launching）

	ctlT DeskControlTimings

	clipMu sync.Mutex
	loan   *clipLoan  // 软键盘临时借用的 CLIPBOARD（按屏）
	held   *selection // 当前由 orbd 提供的原件，下一轮输入时可直接借用

	rec *deskRecorder // 录制器（deskrecord.go）

	// emitMu 让 OnDesktopState 回调按状态修改的顺序发生；last 是上一次交出的快照（JSON），相同则不重复交出。
	emitMu sync.Mutex
	last   []byte
	report chan struct{} // 容量 1：唤醒上报 goroutine

	cdpSem chan struct{}

	// sandbox：容器允许建立 user namespace（docker 驱动给 orb 的 seccomp 配置放行），Chromium 用自己的
	// 命名空间沙箱；否则只能 --no-sandbox。启动时探测一次。
	sandbox bool

	logsMu sync.Mutex
	logs   map[string]*serviceLog
}

// newDesktop 按配置与可执行文件判定是否启用桌面；未启用返回 nil（hello 不带 desktop，其余行为不变）。
func newDesktop(r *Runtime) *desktop {
	if !r.cfg.Desktop {
		return nil
	}
	for _, b := range desktopBinaries {
		if _, err := r.bins.look(b); err != nil {
			r.log.Warn("desktop disabled: executable not found", "bin", b)
			return nil
		}
	}
	ln, err := net.Listen("tcp", r.cfg.DesktopCDPAddr)
	if err != nil {
		r.log.Warn("desktop disabled: CDP front door listen failed", "addr", r.cfg.DesktopCDPAddr, "err", err)
		return nil
	}
	d := &desktop{
		r:       r,
		log:     r.log.With("part", "desktop"),
		cdpLn:   ln,
		tmpDir:  r.cfg.DesktopTmpDir,
		backoff: r.cfg.DesktopBackoff,
		onState: r.cfg.OnDesktopState,
		id:      mainScreen,
		display: desktopDisplay,
		browser: apigen.OrbBrowserStatusStopped,
		changed: make(chan struct{}),
		report:  make(chan struct{}, 1),
		cdpSem:  make(chan struct{}, maxCDPConns),
		logs:    map[string]*serviceLog{},
	}
	if d.tmpDir == "" {
		d.tmpDir = "/tmp"
	}
	if d.backoff == nil {
		d.backoff = defaultDesktopBackoff
	}
	d.sandbox = r.cfg.DesktopUserNS()
	d.rec = newDeskRecorder(d)
	d.newWM = r.cfg.DesktopWM
	if d.newWM == nil {
		d.newWM = newXWM
	}
	appsPath := deskAppsPath()
	d.apps = loadDeskApps(d.log, appsPath)
	d.iconDir = filepath.Join(filepath.Dir(appsPath), deskIconsDirName)
	d.appOf = appMatcher(d.apps)
	d.ctlT = defaultDeskControlTimings
	if t := r.cfg.DesktopControlTimings; t != nil {
		d.ctlT = *t
		if d.ctlT.AgentUse == 0 {
			d.ctlT.AgentUse = defaultDeskControlTimings.AgentUse
		}
	}
	d.lastActive = time.Now()
	if !d.sandbox {
		d.log.Warn("user namespaces unavailable; Chromium will run with --no-sandbox")
	}
	d.loadMarker()
	// 旧版 orbd 把磁盘缓存放在 Profile 目录之外（快照分叉、换 Profile 时不会被清掉）：删掉。
	_ = os.RemoveAll(filepath.Join(d.r.home, ".cache", "oryn", "chromium-cache"))
	// 上次装载中断留下的半成品。
	_ = os.RemoveAll(d.profileNewDir())
	d.set = newScreenSet(d)
	// 上次运行留下的非 main 屏：登记为已 park（进程不起，目录与 Profile 保留），控制面因此看得到它们。
	d.set.loadParked()
	return d
}

// ---- 路径 ----

// dir 是这块屏的状态目录：main 为 ~/.oryn/desktop，其余为 ~/.oryn/desktop/screens/<id>。
func (d *desktop) dir() string {
	if d.id != mainScreen {
		return filepath.Join(screensRoot(d.r.home), d.id)
	}
	return filepath.Join(d.r.home, ".oryn", "desktop")
}

// sockPath 是 Xvnc 的 RFB socket：main 为 ~/.oryn/vnc.sock，其余在屏的短路径目录里（见 sockDir）。
func (d *desktop) sockPath() string {
	if d.id != mainScreen {
		return filepath.Join(d.sockDir(), "vnc.sock")
	}
	return filepath.Join(d.r.home, ".oryn", "vnc.sock")
}
func (d *desktop) profileDir() string    { return filepath.Join(d.dir(), "profile") }
func (d *desktop) profileNewDir() string { return filepath.Join(d.dir(), "profile.new") }
func (d *desktop) markerPath() string    { return filepath.Join(d.dir(), "profile.json") }

// runtimeDir 是这块屏的 XDG_RUNTIME_DIR（dbus socket 等）：main 在 ~/.oryn/desktop/run，其余在短路径目录里。
func (d *desktop) runtimeDir() string {
	if d.id != mainScreen {
		return filepath.Join(d.sockDir(), "run")
	}
	return filepath.Join(d.dir(), "run")
}
func (d *desktop) busPath() string { return filepath.Join(d.runtimeDir(), "bus") }

// sockDir 是非 main 屏放 unix socket 的目录：<TMPDIR>/oryn-scr-<HOME 摘要>/<屏>。unix socket 路径上限 107 字节，
// 放在 HOME 下（process provider 的 HOME 可以很长）会让 Xvnc / dbus 绑不上；HOME 摘要区分同一宿主上的多个 orbd。
func (d *desktop) sockDir() string {
	sum := sha256.Sum256([]byte(d.r.home))
	return filepath.Join(os.TempDir(), "oryn-scr-"+hex.EncodeToString(sum[:4]), d.id)
}

// ensureSockDir 建出 sockDir 并确认它与上一级都是本用户独占的真实目录（/tmp 里别人可以抢先建同名目录或放符号链接）。
func (d *desktop) ensureSockDir() error {
	dir := d.sockDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, p := range []string{filepath.Dir(dir), dir} {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.IsDir() || !ownedByMe(fi) {
			return fmt.Errorf("screen socket dir %s is not a directory owned by this user", p)
		}
		if fi.Mode().Perm() != 0o700 {
			if err := os.Chmod(p, 0o700); err != nil {
				return err
			}
		}
	}
	return nil
}

// rcPath 是 openbox 配置（各屏共用 main 目录里的那一份，由 writeAgentAssets 写出）。
func (d *desktop) rcPath() string {
	return filepath.Join(d.r.home, ".oryn", "desktop", "openbox-rc.xml")
}

// themeDir 是 openbox 主题 Oryn 的目录：openbox 按主题名先找 ~/.themes/<名字>/openbox-3/，与 XDG_DATA_HOME 无关。
func (d *desktop) themeDir() string { return filepath.Join(d.r.home, ".themes", "Oryn", "openbox-3") }

func (d *desktop) logPath(n string) string {
	if d.id != mainScreen {
		return filepath.Join(d.r.home, ".cache", "oryn", "logs", "desktop", "screens", d.id, n+".log")
	}
	return filepath.Join(d.r.home, ".cache", "oryn", "logs", "desktop", n+".log")
}

// recordDir 是录制文件的目录：main 为 ~/recordings，其余为 ~/recordings/<id>（各保留 recordKeep 个）。
func (d *desktop) recordDir() string {
	if d.id != mainScreen {
		return filepath.Join(d.r.home, "recordings", d.id)
	}
	return filepath.Join(d.r.home, "recordings")
}

// disp 返回这块屏当前的 X 显示。
func (d *desktop) disp() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.display
}

// env 是这块屏上子进程的基础环境：baseEnv（DISPLAY 与 session dbus 指向 main）换成这块屏的显示、总线与运行时目录。
// main 屏与 baseEnv 完全相同。
func (d *desktop) env() map[string]string {
	env := d.r.baseEnv()
	if d.id != mainScreen {
		env["DISPLAY"] = d.disp()
		env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + d.busPath()
		env["XDG_RUNTIME_DIR"] = d.runtimeDir()
	}
	return env
}

// desktopOverlayPath 是给 omp 的设置覆盖层（`--config`）。桌面未启用时它不存在。
func (r *Runtime) desktopOverlayPath() string {
	return filepath.Join(r.home, ".oryn", "core", "desktop.yml")
}

// desktopOverlay 返回覆盖层内容：browser 工具附着到 CDP 前门，启用 computer 工具。
func desktopOverlay(cdpAddr string) []byte {
	return fmt.Appendf(nil, `# 由 orbd 生成：让 omp 的 browser 工具附着到 Oryn 桌面上的 Chromium，并启用 computer 工具。
browser:
  cdpUrl: "http://%s"
computer:
  enabled: true
`, cdpAddr)
}

// cdpAddr 返回 CDP 前门的实际监听地址。
func (d *desktop) cdpAddr() string { return d.cdpLn.Addr().String() }

func (d *desktop) cdpPort() int {
	if a, ok := d.cdpLn.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}

// devtoolsPort 返回 Chromium 自己的 DevTools 端口；未运行为 0。
func (d *desktop) devtoolsPort() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.browser != apigen.OrbBrowserStatusRunning {
		return 0
	}
	return d.devPort
}

// devtoolsWS 返回本次浏览器的浏览器级 DevTools 端点（见 desktop.devWS）；未运行为空。
func (d *desktop) devtoolsWS() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.browser != apigen.OrbBrowserStatusRunning {
		return ""
	}
	return d.devWS
}

func (d *desktop) isDisplayReady() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.displayReady
}

// ---- 状态与上报 ----

func (d *desktop) bumpLocked() {
	close(d.changed)
	d.changed = make(chan struct{})
}

// snapshot 返回当前的全量桌面状态（desktop.state 的参数）。
func (d *desktop) snapshot() apigen.LinkCtlDesktopStateParams {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshotLocked()
}

// snapshotLocked 返回这块屏的状态（顶层字段）；main 屏在这台 orb 上存在过非 main 屏时另带 screens[]（main 在前）。
// 调用方持有 mu。
func (d *desktop) snapshotLocked() apigen.LinkCtlDesktopStateParams {
	st := apigen.LinkCtlDesktopStateParams{DisplayReady: d.displayReady, Browser: d.browser, Dirty: d.dirty, Control: new(d.controlLocked())}
	if m := d.marker; m != nil && m.ProfileID != "" {
		mode := m.access()
		st.ProfileID = new(m.ProfileID)
		st.ProfileMode = new(mode)
		if mode == apigen.BrowserProfileAccessReadonly {
			st.Dirty = false // 只读副本从不回写
			st.ReadonlyReason = new(m.readonlyReason())
		}
	}
	st.Windows = d.windowsLocked()
	st.Apps = d.appsLocked()
	if bp := d.r.browserProxy; bp != nil {
		st.Proxy = new(bp.state())
	}
	if d.id == mainScreen {
		if others := d.set.snaps(); len(others) > 0 {
			st.Screens = append([]apigen.LinkDesktopScreen{d.screenLocked()}, others...)
		}
	}
	return st
}

// unlockAndEmit 释放 mu，并在快照与上一次交出的不同时同步回调 OnDesktopState、唤醒上报 goroutine。
// emitMu 在释放 mu 之前取得，因此回调顺序与状态修改顺序一致。调用方持有 mu。
// 非 main 屏：自己的 LinkDesktopScreen 变了就记进 screenSet，再让 main 发一次（screens[] 随 main 的快照上报）。
func (d *desktop) unlockAndEmit() {
	if d.id != mainScreen {
		d.emitMu.Lock()
		scr := d.screenLocked()
		d.mu.Unlock()
		b, _ := json.Marshal(scr)
		changed := string(b) != string(d.last)
		if changed {
			d.last = b
			d.set.putSnap(scr)
		}
		d.emitMu.Unlock()
		if changed {
			d.set.main.proxyChanged()
		}
		return
	}
	d.emitMu.Lock()
	snap := d.snapshotLocked()
	d.mu.Unlock()
	defer d.emitMu.Unlock()
	b, _ := json.Marshal(snap)
	if string(b) == string(d.last) {
		return
	}
	d.last = b
	if d.onState != nil {
		d.onState(snap)
	}
	d.markDirty()
}

// proxyChanged 在出口转发器需要上报的状态变化后发一次 desktop.state（快照与上次相同时不发）。
// 出口转发器的状态是整台 orb 的，只经 main 上报。
func (d *desktop) proxyChanged() {
	if d.id != mainScreen {
		d = d.set.main
	}
	d.mu.Lock()
	d.unlockAndEmit()
}

// proxyBrowser 返回桌面浏览器的进程组号（等于主进程 pid；未运行为 0），以及是否处在来源归属的不稳定窗口：
// 正在启动（置为 starting 到 DevTools 就绪之间）或退出后 browserUnsettledAfterExit 之内。
func (d *desktop) proxyBrowser() (pgid int, unsettled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.proc != nil {
		pgid = d.proc.pid
	}
	unsettled = d.browser == apigen.OrbBrowserStatusStarting ||
		(!d.exitedAt.IsZero() && time.Since(d.exitedAt) < browserUnsettledAfterExit)
	return pgid, unsettled
}

func (d *desktop) markDirty() {
	if d.id != mainScreen {
		d = d.set.main
	}
	select {
	case d.report <- struct{}{}:
	default:
	}
}

// reportLoop 是 desktop.state 的单个发送 goroutine：每次被唤醒时发最新的全量快照（断连时丢弃，link 建立后补发）。
func (d *desktop) reportLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.report:
		}
		d.r.notify(string(apigen.MethodDesktopState), d.snapshot())
	}
}

// ---- 进程与日志 ----

func (d *desktop) logFor(name string) *serviceLog {
	d.logsMu.Lock()
	defer d.logsMu.Unlock()
	l := d.logs[name]
	if l == nil {
		l = &serviceLog{path: d.logPath(name)}
		d.logs[name] = l
	}
	return l
}

func (d *desktop) closeLogs() {
	d.logsMu.Lock()
	defer d.logsMu.Unlock()
	for _, l := range d.logs {
		l.close()
	}
}

// spawn 以独立进程组启动 bin（工作目录 $HOME），输出追加到 `<logName>.log`；返回的 done 在进程被回收后关闭。
func (d *desktop) spawn(logName, bin string, args []string, env map[string]string) (desktopProc, <-chan struct{}, error) {
	return d.spawnWith(d.r.home, logName, bin, args, env, nil, true)
}

// spawnIn 只用于启动桌面应用。启动器可以先退出，不能随它清掉用户的窗口。
func (d *desktop) spawnIn(dir, logName, bin string, args []string, env map[string]string) (desktopProc, <-chan struct{}, error) {
	return d.spawnWith(dir, logName, bin, args, env, nil, false)
}

// spawnWith 同 spawnIn；stderr 非 nil 时子进程的 stderr 除了进日志还交给它（不能出错、不能阻塞）。子进程带 Pdeathsig：
// orbd 被 SIGKILL 或崩溃、来不及走停止流程时，桌面进程随之被杀，不会成为孤儿占着进程数与显示号（新 orbd 的显示栈也就
// 不会与旧 Xvnc 冲突）。
func (d *desktop) spawnWith(dir, logName, bin string, args []string, env map[string]string, stderr io.Writer, managed bool) (desktopProc, <-chan struct{}, error) {
	lg := d.logFor(logName)
	_, _ = fmt.Fprintf(lg, "[orbd] starting %s %s\n", bin, strings.Join(args, " "))
	cmd := d.r.bins.command(context.Background(), bin, args...)
	cmd.Dir = dir
	cmd.Env = envList(env)
	cmd.Stdout, cmd.Stderr = lg, lg
	if stderr != nil {
		cmd.Stderr = io.MultiWriter(stderr, lg)
	}
	cmd.WaitDelay = 2 * time.Second
	var group *procgroup.Group
	var waited <-chan error
	var err error
	if managed {
		group, waited, err = childproc.StartGroup(cmd, nil)
	} else {
		procgroup.Set(cmd)
		waited, err = childproc.Start(cmd)
	}
	if err != nil {
		_, _ = fmt.Fprintf(lg, "[orbd] start failed: %v\n", err)
		return desktopProc{}, nil, err
	}
	done := make(chan struct{})
	go func() {
		err := <-waited
		_, _ = fmt.Fprintf(lg, "[orbd] %s exited: %v\n", bin, err)
		close(done)
	}()
	return desktopProc{pid: cmd.Process.Pid, group: group}, done, nil
}

// killWait 对进程组 SIGKILL 并等它的组长被回收。
func killWait(group *procgroup.Group, done <-chan struct{}) {
	_ = group.Kill()
	<-done
}

// ---- 显示栈 ----

// run 监督 Xvnc 与 openbox 直到 ctx 结束：任一退出即视为显示失效，杀掉另一个、dbus 与浏览器，按退避重启。
// ctx 结束时它们的进程组都被 SIGKILL。
func (d *desktop) run(ctx context.Context) {
	defer d.closeLogs()
	defer d.recorder().waitForExit()
	defer d.killBrowser()
	failures := 0
	for ctx.Err() == nil {
		start := time.Now()
		d.runDisplayOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) >= displayStableAfter {
			failures = 0
		}
		failures++
		d.setFailing()
		t := time.NewTimer(d.backoff(failures))
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return
		}
	}
}

// cleanStale 删除残留的 X 锁、X socket 与 RFB socket：容器停机再启动后 /tmp 仍在而 pid 会被复用，
// 不能靠 X 自己判断锁是否过期；orbd 是它们唯一的管理者（非 main 屏的显示号是分配时确认空闲的，同样归 orbd 管）。
func (d *desktop) cleanStale() {
	n := strings.TrimPrefix(d.disp(), ":")
	for _, p := range []string{
		filepath.Join(d.tmpDir, ".X"+n+"-lock"),
		filepath.Join(d.tmpDir, ".X11-unix", "X"+n),
		d.sockPath(),
	} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			d.log.Warn("remove stale X file", "path", p, "err", err)
		}
	}
}

func (d *desktop) xvncArgs() []string {
	return []string{
		d.disp(), "-geometry", desktopGeometry, "-depth", "24",
		"-rfbunixpath", d.sockPath(), "-rfbunixmode", "0600", "-rfbport", "-1",
		"-SecurityTypes", "None", "-AlwaysShared", "-AcceptSetDesktopSize=1",
		"-SendPrimary=0", "-SetPrimary=0", "-desktop", "Oryn", "-nolisten", "tcp",
	}
}

func (d *desktop) runDisplayOnce(ctx context.Context) {
	d.cleanStale()
	env := d.env()
	delete(env, "DISPLAY")
	x, xdone, err := d.spawn("xvnc", "Xvnc", d.xvncArgs(), env)
	if err != nil {
		d.log.Warn("start Xvnc failed", "err", err)
		return
	}
	defer killWait(x.group, xdone)
	d.mu.Lock()
	d.xvncPid = x.pid
	d.mu.Unlock()
	if !d.waitUnix(ctx, d.sockPath(), displayReadyTimeout, xdone) {
		if ctx.Err() == nil {
			d.log.Warn("Xvnc did not become ready", "timeout", displayReadyTimeout)
		}
		return
	}
	env = d.env()
	env["DISPLAY"] = d.disp()
	// dbus 随显示一起重启；它自己退出不算显示失效（下面的 select 只记警告）。
	var dbusDone <-chan struct{}
	if dbus, ddone := d.startDbus(ctx, env); ddone != nil {
		defer killWait(dbus, ddone)
		dbusDone = ddone
	}
	ob, odone, err := d.spawn("openbox", "openbox", []string{"--config-file", d.rcPath()}, env)
	if err != nil {
		d.log.Warn("start openbox failed", "err", err)
		return
	}
	defer killWait(ob.group, odone)
	// 窗口管理器就绪闸门：openbox 刚接管根窗口的几百毫秒里会丢 MapRequest（这时映射的窗口永远不被管理），
	// resume 脚本正好在显示就绪时运行。等它确实接管了一个探针窗口再报就绪；超时只记警告。
	wm := d.newWM(d.xSocket())
	gctx, gcancel := context.WithTimeout(ctx, wmGateTimeout)
	if err := wm.WaitManaged(gctx); err != nil && ctx.Err() == nil {
		d.log.Warn("window manager readiness not confirmed; continuing", "err", err)
	}
	gcancel()
	d.setBackground(ctx, env)
	d.mu.Lock()
	d.displayGen++
	d.displayID = rand.Text()
	d.mu.Unlock()
	d.setDisplayReady(true)
	d.maybeResume()
	// 窗口监视随显示代启停：显示失效时先停掉它，再清空窗口列表（setDisplayReady(false)）。
	d.mu.Lock()
	d.wm = wm
	d.mu.Unlock()
	wctx, wcancel := context.WithCancel(ctx)
	wdone := make(chan struct{})
	go func() {
		defer close(wdone)
		d.watchWindows(wctx, wm)
	}()
wait:
	for {
		select {
		case <-xdone:
			d.log.Warn("Xvnc exited; restarting display")
		case <-odone:
			d.log.Warn("openbox exited; restarting display")
		case <-dbusDone:
			d.log.Warn("dbus-daemon exited; accessibility unavailable until the display restarts")
			dbusDone = nil
			continue
		case <-ctx.Done():
		}
		break wait
	}
	wcancel()
	<-wdone
	d.setDisplayReady(false)
	// 显示没了，浏览器跟着走（下次按需重新启动）。
	d.killBrowser()
}

// startDbus 建 runtimeDir（0700）、删掉残留的 bus 套接字，起 session dbus 并等套接字可连（至多 dbusReadyTimeout）。
// 找不到 dbus-daemon 或启动失败时只记警告，返回的 done 为 nil；等待超时时进程照常保留。
func (d *desktop) startDbus(ctx context.Context, env map[string]string) (*procgroup.Group, <-chan struct{}) {
	if _, err := d.r.bins.look("dbus-daemon"); err != nil {
		d.log.Warn("dbus-daemon not found; desktop runs without accessibility bus", "err", err)
		return nil, nil
	}
	dir := d.runtimeDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		d.log.Warn("create desktop runtime dir failed", "dir", dir, "err", err)
		return nil, nil
	}
	// MkdirAll 不改已存在目录的权限；XDG_RUNTIME_DIR 必须只属于本用户。
	if err := os.Chmod(dir, 0o700); err != nil {
		d.log.Warn("chmod desktop runtime dir failed", "dir", dir, "err", err)
	}
	if err := os.Remove(d.busPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		d.log.Warn("remove stale dbus socket", "path", d.busPath(), "err", err)
	}
	args := []string{"--session", "--address=unix:path=" + d.busPath(), "--nofork", "--nopidfile"}
	if d.id != mainScreen {
		// 镜像里的密钥环由各条总线按需拉起（images/orb/keyring-daemon.sh）。多个守护进程写同一个文件会丢条目，
		// 所以非 main 屏各用自己状态目录下的一份；main 用默认的 ~/.local/share/keyrings。
		env = maps.Clone(env)
		env["ORYN_KEYRING_DATA_HOME"] = filepath.Join(d.dir(), "share")
	}
	bus, done, err := d.spawn("dbus", "dbus-daemon", args, env)
	if err != nil {
		d.log.Warn("start dbus-daemon failed", "err", err)
		return nil, nil
	}
	if !d.waitUnix(ctx, d.busPath(), dbusReadyTimeout, done) && ctx.Err() == nil {
		d.log.Warn("dbus-daemon did not become ready", "timeout", dbusReadyTimeout)
	}
	return bus.group, done
}

// setBackground 用 xsetroot 设根窗口底色。一次性命令，失败（含找不到 xsetroot）只记日志。
func (d *desktop) setBackground(ctx context.Context, env map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, xsetrootTimeout)
	defer cancel()
	cmd := d.r.bins.command(ctx, "xsetroot", "-solid", desktopBackground)
	cmd.Dir = d.r.home
	cmd.Env = envList(env)
	if out, err := cmd.CombinedOutput(); err != nil {
		d.log.Info("xsetroot failed; desktop keeps the default background", "err", err, "output", strings.TrimSpace(string(out)))
	}
}

// waitUnix 每 50ms 试连 unix 套接字 path，至多 timeout；进程先退出（done 关闭）或 ctx 结束时返回 false。
func (d *desktop) waitUnix(ctx context.Context, path string, timeout time.Duration, done <-chan struct{}) bool {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(displayProbeInterval)
	defer tick.Stop()
	for {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return true
		}
		select {
		case <-tick.C:
		case <-done:
			return false
		case <-deadline.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

func (d *desktop) setDisplayReady(v bool) {
	d.mu.Lock()
	if d.displayReady != v {
		d.displayReady = v
		d.bumpLocked()
	}
	if v && d.failing {
		d.failing = false
		d.bumpLocked()
	}
	if !v {
		d.wm, d.wins = nil, nil
		if d.winsTimer != nil {
			d.winsTimer.Stop()
			d.winsTimer = nil
		}
	}
	d.unlockAndEmit()
}

// ---- 浏览器 ----

// startBrowser 幂等地启动浏览器，返回时 DevTools 已就绪。显示未就绪或 Profile 未定时等待，
// 到 ctx 截止仍不满足返回 errNotReady。
func (d *desktop) startBrowser(ctx context.Context) error {
	for {
		d.mu.Lock()
		ch := d.changed
		switch {
		case d.browser == apigen.OrbBrowserStatusRunning:
			d.mu.Unlock()
			return nil
		case d.parked:
			// 已 park（或正在 park）的屏不起浏览器：拉起屏幕是 ensure 的事。
			d.mu.Unlock()
			return errNotReady
		case d.browser == apigen.OrbBrowserStatusStopped && d.displayReady && d.marker != nil:
			d.browser = apigen.OrbBrowserStatusStarting
			d.bumpLocked()
			d.unlockAndEmit()
			err := d.launchBrowser(ctx)
			if !errors.Is(err, errRetryStart) {
				return err
			}
			continue
		}
		d.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return errNotReady
		}
	}
}

// errRetryStart：取得 opMu 之后发现条件已不满足（期间显示掉了或 Profile 被清空），回到等待。
var errRetryStart = errors.New("desktop: retry browser start")

// browserArgs 是 Chromium 的启动参数，devPort 是 DevTools 端口（devtoolsPortArg）。没有 --disk-cache-dir：
// user-data-dir 不在 ~/.config 下时，HTTP 缓存默认就在 profile/Default/Cache 里——不进归档，清空或替换 Profile 时随目录一起删除。
//
// WebGL：orb 没有 GPU，Chromium 默认把 Mesa llvmpipe 列进 GPU 黑名单，又不再自动退回 SwiftShader，网页拿不到 WebGL，
// 检测站据此把桌面浏览器判成无头 / 机器人。--use-angle=gl + --ignore-gpu-blocklist 让 WebGL / WebGL2 跑在 llvmpipe 上
// （渲染器报 `ANGLE (Mesa, llvmpipe ...)`，和没有独显的 Linux 机器一样，不是 SwiftShader）；--disable-gpu-compositing
// 让页面合成仍走软件：否则整页合成也压到 llvmpipe 上，实测同一页动画 CPU 是原来的 5 倍多，加上之后与不开 WebGL 持平。
// 三个开关都不在 Chromium 的 kBadFlags 里，不出「不受支持的命令行标志」警告条。
func (d *desktop) browserArgs(devPort int) []string {
	args := []string{
		"--user-data-dir=" + d.profileDir(), "--remote-debugging-port=" + strconv.Itoa(devPort),
		"--no-first-run", "--no-default-browser-check", "--password-store=basic",
		"--use-angle=gl", "--ignore-gpu-blocklist", "--disable-gpu-compositing",
	}
	if !d.sandbox {
		// 没有可用的命名空间沙箱。不加 --test-type：保留 Chromium 自己「不受支持的命令行标志」警告条。
		args = append(args, "--no-sandbox")
	}
	return append(args, "--hide-crash-restore-bubble", "--start-maximized", "about:blank")
}

// launchBrowser 在 opMu 下启动 Chromium 并等到 DevTools 就绪（20s）。调用方已把状态置为 starting。
func (d *desktop) launchBrowser(ctx context.Context) error {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	fail := func(err error) error {
		d.mu.Lock()
		if d.proc == nil {
			d.browser = apigen.OrbBrowserStatusStopped
			d.bumpLocked()
		}
		d.unlockAndEmit()
		return err
	}
	d.mu.Lock()
	ok := d.displayReady && d.marker != nil
	d.mu.Unlock()
	if !ok {
		return fail(errRetryStart)
	}
	dir := d.profileDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	// 单例锁里编码了主机名与 pid（快照分叉、换机器、崩溃后都会残留）。旧版本以 --remote-debugging-port=0 启动时
	// 写的 DevToolsActivePort 也删掉：现在指定端口号，Chromium 不再写它，留着的那份指向过时的端口。
	if des, err := os.ReadDir(dir); err == nil {
		for _, de := range des {
			if strings.HasPrefix(de.Name(), "Singleton") || de.Name() == "DevToolsActivePort" {
				_ = os.RemoveAll(filepath.Join(dir, de.Name()))
			}
		}
	}
	env := d.env()
	env["DISPLAY"] = d.disp()
	// 出口时区（desktop.proxy 的 timezone）只在这里生效：出口热切换不重启浏览器，新时区等下次启动。没有时沿用镜像的 TZ。
	if bp := d.r.browserProxy; bp != nil {
		if tz := bp.timezone(); tz != "" {
			env["TZ"] = tz
		}
	}
	// 先把 dirty 落进标记再起浏览器：之后浏览器写进 Profile 的改动，orbd 重启后仍算未保存
	d.persistDirty(true)
	pick := devtoolsPortArg
	if d.r.cfg.DesktopDevtoolsPort != nil {
		pick = d.r.cfg.DesktopDevtoolsPort
	}
	devPort, err := pick()
	if err != nil {
		return fail(err)
	}
	watch := newDevtoolsWatch()
	browser, done, err := d.spawnWith(d.r.home, "chromium", "chromium", d.browserArgs(devPort), env, watch, true)
	if err != nil {
		return fail(err)
	}
	p := &browserProc{desktopProc: browser, exited: make(chan struct{})}
	d.mu.Lock()
	d.proc = p
	d.dirty = true
	d.bumpLocked()
	d.unlockAndEmit()
	go func() {
		<-done
		d.onBrowserExit(p)
	}()

	rctx, cancel := context.WithTimeout(ctx, browserReadyTimeout)
	defer cancel()
	ws, err := d.waitDevTools(rctx, p, watch, devPort)
	if err != nil {
		d.log.Warn("browser did not become ready; killing", "err", err)
		_ = p.group.Kill()
		<-p.exited
		return err
	}
	// 活体保存带来的 Cookie 快照：在任何人用上这个浏览器之前回灌。
	d.restoreCookies(rctx, ws)
	d.mu.Lock()
	if d.proc != p {
		d.mu.Unlock()
		return errors.New("desktop: browser exited during start")
	}
	d.devPort, d.devWS = devPort, ws
	d.browser = apigen.OrbBrowserStatusRunning
	d.bumpLocked()
	d.unlockAndEmit()
	d.log.Info("browser running", "pid", p.pid, "devtoolsPort", devPort)
	return nil
}

// waitDevTools 等本次 Chromium 在自己的 stderr 打出 `DevTools listening on <端点>`，返回校验过的端点
// （devtoolsEndpoint）。不探测端口、不读 /json/version：选端口后释放监听到 Chromium 绑定之间，别的进程可能抢先占住
// 127.0.0.1:port 并冒充浏览器应答，orbd 随即会把 Cookie 快照写给它。被占时 Chromium 不失败，而是改在 [::1]:port 上
// 监听并照样打出这一行，所以地址必须精确是 127.0.0.1:port，否则判为未就绪（调用方杀掉浏览器，下次启动另选端口）。
func (d *desktop) waitDevTools(ctx context.Context, p *browserProc, w *devtoolsWatch, port int) (string, error) {
	select {
	case raw := <-w.ch:
		return devtoolsEndpoint(raw, port)
	case <-p.exited:
		return "", errors.New("browser exited before DevTools was ready")
	case <-ctx.Done():
		return "", fmt.Errorf("DevTools not listening: %w", ctx.Err())
	}
}

// devtoolsEndpoint 校验 Chromium 打出的端点：必须是 ws://127.0.0.1:<port>/devtools/browser/<id>，不带查询与片段。
func devtoolsEndpoint(raw string, port int) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ws" || u.Host != "127.0.0.1:"+strconv.Itoa(port) || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("DevTools listening on %q, not 127.0.0.1:%d (the port was taken by another process?)", raw, port)
	}
	id, ok := strings.CutPrefix(u.Path, "/devtools/browser/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return "", fmt.Errorf("DevTools listening on %q: not a browser endpoint", raw)
	}
	return raw, nil
}

// devtoolsWatch 从 Chromium 的 stderr 认出第一行 `DevTools listening on <端点>`，把端点送进 ch（缓冲 1，只送一次），
// 之后的输出只进日志。Write 从不出错、不阻塞（它与日志一起挂在 stderr 上）。超长的行（> devtoolsLineMax）整行跳过。
type devtoolsWatch struct {
	ch   chan string
	mu   sync.Mutex
	buf  []byte
	skip bool // 当前行已超长，跳到下一个换行
	done bool
}

const devtoolsLineMax = 4096

func newDevtoolsWatch() *devtoolsWatch { return &devtoolsWatch{ch: make(chan string, 1)} }

func (w *devtoolsWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return len(p), nil
	}
	rest := p
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			if !w.skip {
				w.buf = append(w.buf, rest...)
				if len(w.buf) > devtoolsLineMax {
					w.buf, w.skip = w.buf[:0], true
				}
			}
			break
		}
		if !w.skip {
			w.buf = append(w.buf, rest[:i]...)
			if len(w.buf) <= devtoolsLineMax {
				line := strings.TrimSuffix(string(w.buf), "\r")
				if ep, ok := strings.CutPrefix(line, "DevTools listening on "); ok {
					w.done, w.buf = true, nil
					w.ch <- ep
					return len(p), nil
				}
			}
		}
		w.buf, w.skip = w.buf[:0], false
		rest = rest[i+1:]
	}
	return len(p), nil
}

// devtoolsPortArg 选一个本机空闲端口作为 --remote-debugging-port 的值。不能传 0：Chromium 把临时端口当作
// ChromeDriver 式启动，打开 Blink 的 AutomationControlled（content/child/runtime_features.cc），页面里
// navigator.webdriver 为 true，站点据此把桌面浏览器判成机器人；指定端口号则不打开。也不能用
// --disable-blink-features=AutomationControlled：它在 Chromium 的 kBadFlags 里，会弹「不受支持的命令行标志」警告条。
// 关闭监听到 Chromium 绑定之间端口可能被别的进程占去：waitDevTools 只认浏览器自己在 stderr 报出的 127.0.0.1:port 端点。
func devtoolsPortArg() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("desktop: pick devtools port: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		return 0, fmt.Errorf("desktop: pick devtools port: %w", err)
	}
	return port, nil
}

// onBrowserExit 在进程组清理、主进程回收后置 stopped（不自动重启）。
func (d *desktop) onBrowserExit(p *browserProc) {
	d.mu.Lock()
	if d.proc == p {
		d.proc = nil
		d.devPort, d.devWS = 0, ""
		d.exitedAt = time.Now()
		d.browser = apigen.OrbBrowserStatusStopped
		d.bumpLocked()
	}
	d.unlockAndEmit()
	close(p.exited)
}

// stopBrowser 优雅停止浏览器（见 stopBrowserLocked）；已停止则无操作。
func (d *desktop) stopBrowser(grace time.Duration) {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	d.stopBrowserLocked(grace)
}

// stopBrowserLocked 同 stopBrowser，调用方持有 opMu。grace > 0 时先经 CDP `Browser.close` 让 Chromium
// 走完整的关闭流程（Cookie、Local State 落盘），等主进程退出；拿不到 DevTools 时只对主进程 SIGTERM。
// 不对进程组发 SIGTERM：那会让网络服务进程先于主进程死掉，还没写盘的 Cookie 就丢了（见 desktopcdp.go）。
// grace 到期仍未退出，或 grace == 0，对进程组 SIGKILL。
func (d *desktop) stopBrowserLocked(grace time.Duration) {
	d.mu.Lock()
	p := d.proc
	ws := d.devWS
	d.mu.Unlock()
	if p == nil {
		return
	}
	if grace > 0 {
		// 浏览器还在运行：先刷新站点数，之后的导出（关闭式保存、换 Profile 前的保存）带上最新的计数
		d.refreshSites(ws)
		ctx, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		d.requestClose(ctx, p, ws)
		select {
		case <-p.exited:
			return
		case <-ctx.Done():
			d.log.Warn("browser did not exit in time; killing", "grace", grace)
		}
	}
	_ = p.group.Kill()
	<-p.exited
}

// requestClose 请浏览器自行关闭：优先 CDP `Browser.close`；命令没能发出去（DevTools 不可用）时对主进程 SIGTERM。
// 命令已发出但应答前连接断开，说明浏览器正在退出，不再补发信号（以免打断落盘）。
func (d *desktop) requestClose(ctx context.Context, p *browserProc, ws string) {
	if ws != "" {
		err := cdpCall(ctx, ws, "Browser.close", nil, nil)
		if err == nil || errors.Is(err, errCDPNoReply) {
			return
		}
		select {
		case <-p.exited:
			return
		default:
		}
		d.log.Warn("Browser.close failed; sending SIGTERM", "err", err)
	}
	_ = p.group.TerminateOne()
}

// killBrowser 立即 SIGKILL 浏览器进程组并等它被回收（显示失效、运行时结束时用；不取 opMu）。
func (d *desktop) killBrowser() {
	d.mu.Lock()
	p := d.proc
	d.mu.Unlock()
	if p != nil {
		_ = p.group.Kill()
		<-p.exited
	}
}

// browserPid 返回浏览器主进程 pid；未运行为 0。
func (d *desktop) browserPid() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.proc == nil {
		return 0
	}
	return d.proc.pid
}
