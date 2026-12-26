package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/envtest"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// M45 每 Bot 一块屏（deskscreens.go）：fakedesk 扮演每块屏的 Xvnc / dbus / openbox / chromium / ffmpeg。
// 显示号的占用判断只看 DesktopTmpDir（测试里是临时目录），宿主上的 :1 与其它显示不受影响。

// quietWM 是不做任何事的窗口管理器客户端（多块屏共用；Watch 阻塞到 ctx 结束）。
type quietWM struct{}

func (quietWM) Watch(ctx context.Context, _ func([]winInfo)) error { <-ctx.Done(); return ctx.Err() }
func (quietWM) WaitManaged(context.Context) error                  { return nil }
func (quietWM) Activate(uint32) error                              { return nil }
func (quietWM) Minimize(uint32) error                              { return nil }
func (quietWM) Close(uint32) error                                 { return nil }

func newScreensEnv(t *testing.T, mutate func(*Config)) *deskEnv {
	t.Helper()
	return newDeskEnv(t, func(c *Config) {
		c.DesktopWM = func(string) wmClient { return quietWM{} }
		if mutate != nil {
			mutate(c)
		}
	})
}

// ensureScreen 拉起屏 id 并等它就绪。
func (e *deskEnv) ensureScreen(id string) *desktop {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d, err := e.rt.desk.set.ensure(ctx, id)
	require.NoError(e.t, err)
	return d
}

func screenXvncPid(d *desktop) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.xvncPid
}

func pidAlive(pid int) bool {
	return pid > 0 && procgroup.Alive(pid)
}

// openDeskOn 开一条流头带 screen 的 desk 流。
func openDeskOn(t *testing.T, cp *fakeCP, screen string) (*link.Stream, apigen.LinkDeskReply) {
	t.Helper()
	cp.ctlNow(t)
	cp.mu.Lock()
	sess := cp.sess
	cp.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	st, err := sess.Open(ctx, link.StreamHeader{T: link.StreamDesk, Screen: screen})
	require.NoError(t, err)
	_ = st.SetReadDeadline(time.Now().Add(40 * time.Second))
	line, err := st.ReadLine(4096)
	require.NoError(t, err)
	_ = st.SetReadDeadline(time.Time{})
	var rep apigen.LinkDeskReply
	require.NoError(t, json.Unmarshal(line, &rep))
	return st, rep
}

// dbusPid 按监听地址在 /proc 里找这块屏的 dbus-daemon。
func dbusPid(t *testing.T, d *desktop) int {
	t.Helper()
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	require.NoError(t, err)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || !slices.Contains(strings.Split(string(b), "\x00"), "--address=unix:path="+d.busPath()) {
			continue
		}
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(f)))
		require.NoError(t, err)
		return pid
	}
	require.Fail(t, "找不到 dbus-daemon", d.busPath())
	return 0
}

// 显示号从 :2 起取第一个空闲的：跳过 tmpDir 里已有 X 锁或 X socket 的号，以及别的屏占着的号；park 后号还回去。
// 每块屏的 Xvnc、RFB socket、dbus 都在自己的目录里；hello 带 desktop-screens，desktop.state 带 screens[]。
func TestScreensDisplayAllocation(t *testing.T) {
	var x11 string
	e := newScreensEnv(t, func(c *Config) {
		x11 = c.DesktopTmpDir
		require.NoError(t, os.WriteFile(filepath.Join(x11, ".X2-lock"), []byte("  4242\n"), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(x11, ".X11-unix"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(x11, ".X11-unix", "X3"), nil, 0o644))
	})
	e.wait("main display ready", displayIs(true))
	_, raw := e.cp.waitNotif(t, 0, "hello", nil)
	var h apigen.LinkCtlHelloParams
	require.NoError(t, json.Unmarshal(raw, &h))
	assert.Contains(t, h.Features, "desktop-screens")
	assert.Nil(t, e.rt.desk.snapshot().Screens, "只有 main 时快照与旧版相同，不带 screens")

	a := e.ensureScreen("a")
	b := e.ensureScreen("b")
	assert.Equal(t, ":4", a.disp(), "跳过 :2（X 锁）与 :3（X socket）")
	assert.Equal(t, ":5", b.disp(), "跳过别的屏占着的 :4")
	for _, p := range []string{filepath.Join(x11, ".X2-lock"), filepath.Join(x11, ".X11-unix", "X3")} {
		_, err := os.Stat(p)
		require.NoError(t, err, "别人的 X 文件不动：%s", p)
	}

	args := procArgs(t, screenXvncPid(a))
	assert.Equal(t, ":4", args[1])
	sock := a.sockPath()
	assert.False(t, strings.HasPrefix(sock, e.home()), "非 main 屏的 socket 不放在 HOME 下")
	assert.Contains(t, args, sock)
	fi, err := os.Stat(sock)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	bus := a.busPath()
	fi, err = os.Stat(bus)
	require.NoError(t, err, "每块屏一个 session dbus")
	assert.Equal(t, os.ModeSocket, fi.Mode().Type())
	// 密钥环由总线拉起、继承它的环境：各屏目录不同（同写一个文件会丢条目），main 用默认目录。
	const keyringDir = "ORYN_KEYRING_DATA_HOME"
	assert.Equal(t, e.home(".oryn", "desktop", "screens", "a", "share"), procEnv(t, dbusPid(t, a))[keyringDir])
	assert.Equal(t, e.home(".oryn", "desktop", "screens", "b", "share"), procEnv(t, dbusPid(t, b))[keyringDir])
	assert.NotContains(t, procEnv(t, dbusPid(t, e.rt.desk)), keyringDir)
	assert.Equal(t, ":1", e.rt.desk.disp())
	assert.True(t, e.rt.desk.isDisplayReady())

	// 新屏没有 Profile 标记时定为「不用 Profile」，浏览器可以直接起。
	b2, err := os.ReadFile(e.home(".oryn", "desktop", "screens", "a", "profile.json"))
	require.NoError(t, err)
	var m profileMarker
	require.NoError(t, json.Unmarshal(b2, &m))
	assert.Equal(t, profileMarker{OrbID: "orb-test"}, m)

	// desktop.state：main 在前，其余按 id；顶层仍是 main。
	st := e.wait("screens reported", func(s apigen.LinkCtlDesktopStateParams) bool {
		return len(s.Screens) == 3 && s.Screens[1].State == apigen.LinkDesktopScreenStateReady && s.Screens[2].State == apigen.LinkDesktopScreenStateReady
	})
	assert.Equal(t, []string{"main", "a", "b"}, []string{st.Screens[0].ID, st.Screens[1].ID, st.Screens[2].ID})
	assert.Equal(t, ":1", st.Screens[0].Display)
	assert.Equal(t, ":4", st.Screens[1].Display)
	assert.True(t, st.DisplayReady)

	// park a：:4 还回去，下一块新屏拿到它。
	require.NoError(t, e.rt.desk.set.park("a", ""))
	c := e.ensureScreen("c")
	assert.Equal(t, ":4", c.disp())
	a = e.ensureScreen("a")
	assert.Equal(t, ":6", a.disp())
}

// 两块屏的控制状态互不影响：A 屏接管不停 B 屏的录制、不挂起 B 屏的 CDP 前门；A 屏自己的前门挂起。
func TestScreensControlIndependent(t *testing.T) {
	e := newScreensEnv(t, func(c *Config) {
		c.DesktopControlTimings = &DeskControlTimings{UserIdle: time.Hour, ViewerGrace: time.Hour, CDPHold: 300 * time.Millisecond}
	})
	e.wait("main display ready", displayIs(true))
	a := e.ensureScreen("a")
	b := e.ensureScreen("b")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	recB, err := b.recorder().start(ctx)
	require.NoError(t, err)
	assert.Equal(t, e.home("recordings", "b"), filepath.Dir(recB.Path), "录屏按屏分目录")
	recA, err := a.recorder().start(ctx)
	require.NoError(t, err)
	assert.Equal(t, e.home("recordings", "a"), filepath.Dir(recA.Path))

	o := newOrbHTTP(t, e.cp, e.rt)
	var snap apigen.LinkCtlDesktopStateParams
	o.json(http.MethodPost, "/desktop/control/take", url.Values{"screen": {"a"}}, nil, http.StatusOK, &snap)
	assert.True(t, snap.Control.UserHeld)
	assert.Equal(t, apigen.OrbDesktopControlStateUser, snap.Control.State)

	assert.False(t, a.recorder().active(), "A 屏接管先停 A 屏的录制")
	assert.True(t, b.recorder().active(), "B 屏的录制不受影响")
	assert.True(t, a.userHeld())
	assert.False(t, b.userHeld())
	assert.False(t, e.rt.desk.userHeld(), "main 不受影响")
	main := e.rt.desk.snapshot()
	assert.Equal(t, apigen.OrbDesktopControlStateIdle, main.Control.State)
	for _, s := range main.Screens {
		switch s.ID {
		case "a":
			assert.True(t, s.Control.UserHeld)
			assert.False(t, s.Recording)
		case "b":
			assert.False(t, s.Control.UserHeld)
			assert.True(t, s.Recording)
		}
	}

	get := func(d *desktop) (int, time.Duration) {
		c := &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		start := time.Now()
		resp, err := c.Get("http://" + d.cdpAddr() + "/json/version")
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, time.Since(start)
	}
	code, took := get(b)
	assert.Equal(t, http.StatusOK, code, "B 屏的 CDP 前门照常对接（浏览器按需启动）")
	assert.Less(t, took, 10*time.Second)
	code, took = get(a)
	assert.Equal(t, http.StatusServiceUnavailable, code, "A 屏的 CDP 前门挂起后回 503")
	assert.GreaterOrEqual(t, took, 300*time.Millisecond)
	assert.NotEqual(t, a.cdpAddr(), b.cdpAddr())
	assert.NotEqual(t, a.cdpAddr(), e.rt.desk.cdpAddr())
	assert.Positive(t, b.browserPid())
	assert.Zero(t, a.browserPid())
	assert.Zero(t, e.rt.desk.browserPid())
	envtest.Equal(t, procEnv(t, b.browserPid()), "DISPLAY", b.disp())
	assert.Contains(t, procArgs(t, b.browserPid()), "--user-data-dir="+e.home(".oryn", "desktop", "screens", "b", "profile"))

	// 出口转发器的来源归属认得 B 屏的浏览器进程组。
	pgids, _ := e.rt.desktopBrowser()
	assert.Contains(t, pgids, b.browserPid())

	o.json(http.MethodPost, "/desktop/control/release", url.Values{"screen": {"a"}}, nil, http.StatusOK, &snap)
	assert.False(t, snap.Control.UserHeld)
	res, err := b.recorder().stop(ctx)
	require.NoError(t, err)
	assert.Equal(t, "agent", res.StoppedBy)
}

// desk 流按流头的 screen 对接：观看者记在那块屏上；屏不存在先拉起；不合法或拉起失败回 screen_unavailable，不退回 main。
func TestScreensDeskStream(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))

	st, rep := openDeskOn(t, e.cp, "a")
	require.True(t, rep.Ok, "%+v", rep)
	a := e.rt.desk.set.get("a")
	require.NotNil(t, a, "desk 流拉起了不存在的屏")
	require.Eventually(t, func() bool { return a.screen().Viewers == 1 }, 10*time.Second, 20*time.Millisecond)
	assert.Zero(t, e.rt.desk.screen().Viewers, "main 没有观看者")
	go func() {
		_, _ = st.Write([]byte("rfb-a"))
		_ = st.Close()
	}()
	got, err := io.ReadAll(st)
	require.NoError(t, err)
	assert.Equal(t, "rfb-a", string(got), "经 A 屏的 RFB socket 回显")
	require.Eventually(t, func() bool { return a.screen().Viewers == 0 }, 10*time.Second, 20*time.Millisecond)

	// 不合法的 id。
	_, rep = openDeskOn(t, e.cp, "Bad!")
	assert.False(t, rep.Ok)
	require.NotNil(t, rep.Code)
	assert.Equal(t, "screen_unavailable", *rep.Code)

	// 拉起失败（屏目录建不出来）：回错误行，绝不对接 main。
	require.NoError(t, os.MkdirAll(screensRoot(e.rt.home), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(screensRoot(e.rt.home), "broken"), []byte("not a dir"), 0o644))
	_, rep = openDeskOn(t, e.cp, "broken")
	assert.False(t, rep.Ok)
	require.NotNil(t, rep.Code)
	assert.Equal(t, "screen_unavailable", *rep.Code)
	assert.Zero(t, e.rt.desk.screen().Viewers)

	// park 着的屏：desk 流把它重新拉起，而不是对接 main。
	require.NoError(t, e.rt.desk.set.park("a", ""))
	st, rep = openDeskOn(t, e.cp, "a")
	require.True(t, rep.Ok, "%+v", rep)
	assert.Equal(t, apigen.LinkDesktopScreenStateReady, a.screen().State)
	_ = st.Close()
}

// park 停掉这块屏的全部进程（浏览器、执行器、显示栈）并保留目录；再 ensure 恢复，Profile 目录与其中的文件还在。
// 本机 API：GET /desktop/screens、POST /desktop/screens/{id}/ensure|park、/desktop/*?screen=。
func TestScreensParkAndEnsure(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)

	var scr apigen.LinkDesktopScreen
	o.json(http.MethodPost, "/desktop/screens/a/ensure", nil, nil, http.StatusOK, &scr)
	assert.Equal(t, apigen.LinkDesktopScreenStateReady, scr.State)
	assert.True(t, scr.DisplayReady)
	a := e.rt.desk.set.get("a")
	require.NotNil(t, a)

	var snap apigen.LinkCtlDesktopStateParams
	o.json(http.MethodPost, "/desktop/browser/start", url.Values{"screen": {"a"}}, nil, http.StatusOK, &snap)
	assert.Equal(t, apigen.OrbBrowserStatusRunning, snap.Browser)
	assert.Nil(t, snap.Screens, "非 main 屏的快照只有它自己的顶层字段")
	assert.Equal(t, apigen.OrbBrowserStatusStopped, e.rt.desk.snapshot().Browser, "main 的浏览器没动")
	keep := e.home(".oryn", "desktop", "screens", "a", "profile", "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("x"), 0o600))
	xpid, bpid := screenXvncPid(a), a.browserPid()
	require.True(t, pidAlive(xpid))
	require.True(t, pidAlive(bpid))

	o.json(http.MethodPost, "/desktop/screens/a/park", nil, nil, http.StatusOK, &scr)
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, scr.State)
	assert.Empty(t, scr.Display)
	assert.Equal(t, apigen.OrbBrowserStatusStopped, scr.Browser)
	require.Eventually(t, func() bool { return !pidAlive(xpid) && !pidAlive(bpid) }, 10*time.Second, 20*time.Millisecond)
	_, err := os.Stat(keep)
	require.NoError(t, err, "park 保留 Profile 目录")
	_, err = os.Stat(e.rt.desk.set.get("a").sockPath())
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(e.home(".oryn", "desktop", "profile"))
	assert.ErrorIs(t, err, os.ErrNotExist, "main 的 Profile 目录没被碰")

	// park 着的屏不起浏览器。
	resp, b := o.do(http.MethodPost, "/desktop/browser/start", url.Values{"screen": {"a"}}, nil, nil)
	assert.Equal(t, "not_ready", o.errCode(resp, b, http.StatusConflict))

	var list struct {
		Screens []apigen.LinkDesktopScreen `json:"screens"`
	}
	o.json(http.MethodGet, "/desktop/screens", nil, nil, http.StatusOK, &list)
	require.Len(t, list.Screens, 2)
	assert.Equal(t, "main", list.Screens[0].ID)
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, list.Screens[1].State)

	o.json(http.MethodPost, "/desktop/screens/a/ensure", nil, nil, http.StatusOK, &scr)
	assert.Equal(t, apigen.LinkDesktopScreenStateReady, scr.State)
	assert.NotEqual(t, xpid, screenXvncPid(a))
	o.json(http.MethodPost, "/desktop/browser/start", url.Values{"screen": {"a"}}, nil, http.StatusOK, &snap)
	assert.Equal(t, apigen.OrbBrowserStatusRunning, snap.Browser)
	_, err = os.Stat(keep)
	require.NoError(t, err, "恢复后 Profile 还在")

	// 错误。
	resp, b = o.do(http.MethodPost, "/desktop/screens/main/park", nil, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodPost, "/desktop/screens/zz/park", nil, nil, nil)
	assert.Equal(t, "screen_not_found", o.errCode(resp, b, http.StatusNotFound))
	resp, b = o.do(http.MethodGet, "/desktop/state", url.Values{"screen": {"zz"}}, nil, nil)
	assert.Equal(t, "screen_not_found", o.errCode(resp, b, http.StatusNotFound))
	resp, b = o.do(http.MethodGet, "/desktop/state", url.Values{"screen": {"Bad!"}}, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodPost, "/desktop/screens/Bad!/ensure", nil, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))

	// 屏的标记独立：给 a 定 Profile 不影响 main。
	resp, b = putProfile(o, testProfileA, "A", url.Values{"screen": {"a"}}, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	assert.Equal(t, testProfileA, *a.snapshot().ProfileID)
	assert.Nil(t, e.rt.desk.snapshot().ProfileID)
}

// orbd 重启后 screens/ 下的屏登记为已 park，按需再拉起。
func TestScreensLoadedParked(t *testing.T) {
	e := newScreensEnv(t, func(c *Config) {
		require.NoError(t, os.MkdirAll(filepath.Join(c.Home, ".oryn", "desktop", "screens", "old1"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(c.Home, ".oryn", "desktop", "screens", "Not_Valid"), 0o700))
	})
	st := e.wait("parked screen reported", func(s apigen.LinkCtlDesktopStateParams) bool { return len(s.Screens) == 2 })
	assert.Equal(t, "old1", st.Screens[1].ID)
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, st.Screens[1].State)
	d := e.ensureScreen("old1")
	assert.True(t, d.isDisplayReady())
}

// computer.call{screen} 到达这块屏自己的执行器：每块屏一个进程，env 里的 DISPLAY 与 session dbus 按屏，
// 覆盖层的 browser.cdpUrl 指向这块屏的 CDP 前门；park 停这块屏的执行器，main 的不动。
func TestScreensComputerCallPerScreen(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))
	call := func(id, screen, cmd string) (string, error) {
		var res apigen.LinkCtlComputerCallResult
		p := apigen.LinkCtlComputerCallParams{CallID: id, Tool: "bash", Args: map[string]any{"command": cmd}, TimeoutSec: 30}
		if screen != "" {
			p.Screen = new(screen)
		}
		if err := e.cp.call(t, string(apigen.MethodComputerCall), p, &res); err != nil {
			return "", err
		}
		return resultText(t, res.Result), nil
	}
	out, err := call("m1", "", `echo "$DISPLAY|$DBUS_SESSION_BUS_ADDRESS"`)
	require.NoError(t, err)
	assert.Equal(t, ":1|unix:path="+e.home(".oryn", "desktop", "run", "bus")+"\n", out)

	out, err = call("a1", "a", `echo "$DISPLAY|$DBUS_SESSION_BUS_ADDRESS"`)
	require.NoError(t, err)
	a := e.rt.desk.set.get("a")
	require.NotNil(t, a, "computer.call 拉起了不存在的屏")
	assert.Equal(t, a.disp()+"|unix:path="+a.busPath()+"\n", out)
	assert.NotEqual(t, ":1", a.disp())

	pm, pa := e.rt.comp.procOn(mainScreen), e.rt.comp.procOn("a")
	require.NotNil(t, pm)
	require.NotNil(t, pa)
	assert.NotEqual(t, pm.pid, pa.pid, "每块屏一个执行器进程")
	envtest.Equal(t, procEnv(t, pa.pid), "DISPLAY", a.disp())
	envtest.Equal(t, procEnv(t, pm.pid), "DISPLAY", ":1")
	argsA := procArgs(t, pa.pid)
	overlay := e.home(".oryn", "desktop", "screens", "a", "omp-desktop.yml")
	assert.Equal(t, overlay, argsA[len(argsA)-1])
	ov, err := os.ReadFile(overlay)
	require.NoError(t, err)
	assert.Contains(t, string(ov), `cdpUrl: "http://`+a.cdpAddr()+`"`)
	argsM := procArgs(t, pm.pid)
	assert.Equal(t, e.rt.desktopOverlayPath(), argsM[len(argsM)-1])

	// 同一块屏复用同一个进程；在途数随 screens[] 上报后归零。
	_, err = call("a2", "a", "true")
	require.NoError(t, err)
	assert.Equal(t, pa.pid, e.rt.comp.procOn("a").pid)
	assert.Zero(t, a.screen().Inflight)

	// cancel 带 screen：找这块屏的执行器（调用已结束时同样成功）。
	require.NoError(t, e.cp.call(t, string(apigen.MethodComputerCancel), apigen.LinkCtlComputerCancelParams{CallID: "a2", Screen: new("a")}, nil))

	// 不合法的屏。
	_, err = call("x1", "Bad!", "true")
	assert.Equal(t, "invalid_params", ctlCode(err), "%v", err)

	// park：这块屏的执行器停掉，main 的照旧。
	require.NoError(t, e.rt.desk.set.park("a", ""))
	assert.False(t, e.rt.comp.runningOn("a"))
	assert.True(t, e.rt.comp.running())
	require.Eventually(t, func() bool { return !pidAlive(pa.pid) }, 10*time.Second, 20*time.Millisecond)
	// 再调用：屏与执行器一起重新拉起。
	out, err = call("a3", "a", `echo "$DISPLAY"`)
	require.NoError(t, err)
	assert.Equal(t, a.disp()+"\n", out)
	assert.NotEqual(t, pa.pid, e.rt.comp.procOn("a").pid)
}

// 桌面未启用时 computer.call 只认 main。
func TestScreensComputerWithoutDesktop(t *testing.T) {
	cp := newFakeCP(t)
	startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	err := cp.call(t, string(apigen.MethodComputerCall), apigen.LinkCtlComputerCallParams{
		CallID: "x", Tool: "bash", Args: map[string]any{"command": "true"}, TimeoutSec: 10, Screen: new("a"),
	}, nil)
	assert.Equal(t, CodeNotSupported, ctlCode(err), "%v", err)
	var res apigen.LinkCtlComputerCallResult
	require.NoError(t, cp.call(t, string(apigen.MethodComputerCall), apigen.LinkCtlComputerCallParams{
		CallID: "y", Tool: "bash", Args: map[string]any{"command": "echo ok"}, TimeoutSec: 10, Screen: new("main"),
	}, &res))
	assert.Equal(t, "ok\n", resultText(t, res.Result))
}

// 并发 ensure 同一块屏只拉起一次（单飞）；park 与 ensure 交错时各自完整。
func TestScreensEnsureSingleFlight(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))
	const n = 8
	errs := make(chan error, n)
	for range n {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, err := e.rt.desk.set.ensure(ctx, "s")
			errs <- err
		}()
	}
	for range n {
		require.NoError(t, <-errs)
	}
	s := e.rt.desk.set.get("s")
	pid := screenXvncPid(s)
	assert.True(t, pidAlive(pid))
	// Xvnc 只起过一次：日志里只有一行启动记录。
	log, err := os.ReadFile(e.home(".cache", "oryn", "logs", "desktop", "screens", "s", "xvnc.log"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(log), "[orbd] starting Xvnc"))

	// 一块屏崩溃不牵连别的屏：杀掉 s 的 Xvnc，s 退避后恢复，main 一直就绪。
	other := e.ensureScreen("t")
	tpid := screenXvncPid(other)
	require.NoError(t, killProcess(pid))
	require.Eventually(t, func() bool {
		np := screenXvncPid(s)
		return np != pid && s.isDisplayReady()
	}, 20*time.Second, 20*time.Millisecond)
	assert.Equal(t, tpid, screenXvncPid(other))
	assert.True(t, other.isDisplayReady())
	assert.True(t, e.rt.desk.isDisplayReady())
	assert.True(t, slices.ContainsFunc(e.rt.desk.set.list(), func(s apigen.LinkDesktopScreen) bool { return s.ID == "t" }))

	assert.True(t, errors.Is(e.rt.desk.set.park(mainScreen, ""), errParkMain))
}

// 非 main 屏的 unix socket 不随 HOME 变长：HOME 很长（process provider）时路径仍在 107 字节上限内；目录本用户独占；
// 不同 HOME 的 orbd 不共用目录。
func TestScreenSockDirShort(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	long := "/" + strings.Repeat("h", 150)
	d := &desktop{id: strings.Repeat("s", 16), r: &Runtime{home: long}}
	for _, p := range []string{d.sockPath(), d.busPath()} {
		assert.Less(t, len(p), 108, p)
	}
	require.NoError(t, d.ensureSockDir())
	fi, err := os.Stat(d.sockDir())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	other := &desktop{id: d.id, r: &Runtime{home: long + "x"}}
	assert.NotEqual(t, d.sockDir(), other.sockDir())

	// 上一级被别人换成符号链接时拒绝
	evil := &desktop{id: "e", r: &Runtime{home: "/evil"}}
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Dir(evil.sockDir())))
	assert.Error(t, evil.ensureSockDir())
}
