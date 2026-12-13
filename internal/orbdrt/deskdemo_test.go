package orbdrt

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// M47 演示录制（deskdemo.go）：start 代主人接管（已持有时续期）并开录，已在录时不碰控制，开录失败只收回本次新接管的控制；
// 接管 / 续期 / ask 不结束它；交还、自动交还、park、上限结束它并把结果留给 POST /desktop/demo/stop；演示中普通录制被拒；
// 取走后 POST /desktop/demo/delete 删除文件。

const demoThread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ae"

// demoOf 返回快照里的 control.demo（没有为 nil）。
func demoOf(s apigen.LinkCtlDesktopStateParams) *apigen.OrbDesktopDemo { return controlOf(s).Demo }

func demoIs(state apigen.OrbDesktopDemoState) func(apigen.LinkCtlDesktopStateParams) bool {
	return func(s apigen.LinkCtlDesktopStateParams) bool { d := demoOf(s); return d != nil && d.State == state }
}

func demoGone(s apigen.LinkCtlDesktopStateParams) bool { return demoOf(s) == nil }

// assertDemoFile 断言 rec 是 dir 下的演示录制文件（demo- 前缀）且内容完整。
func assertDemoFile(t *testing.T, dir string, rec orbsock.DesktopRecording) {
	t.Helper()
	assert.Equal(t, dir, filepath.Dir(rec.Path))
	assert.Regexp(t, demoNameRe, filepath.Base(rec.Path))
	assert.NotRegexp(t, recordNameRe, filepath.Base(rec.Path), "demonstrations are invisible to the normal retention")
	assertRecordingFile(t, rec)
}

// TestDeskDemoTakesOver：主人没有持有这块屏（agent）时 start 代主人接管并开录，接管与演示在同一次上报里出现；
// 没有演示时 stop 回 not_recording。
func TestDeskDemoTakesOver(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)

	resp, b := o.do(http.MethodPost, "/desktop/demo/stop", nil, nil, nil)
	assert.Equal(t, orbsock.CodeNotRecording, o.errCode(resp, b, http.StatusConflict))

	e.rt.desk.observeAgentFrame(demoThread, "agent_start", []byte(`{"type":"agent_start"}`))
	e.wait("agent", controlIs(apigen.OrbDesktopControlStateAgent, false))
	var started orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &started)
	st := e.wait("taken over", func(s apigen.LinkCtlDesktopStateParams) bool { return controlOf(s).UserHeld })
	assert.Equal(t, apigen.OrbDesktopControlStateUser, controlOf(st).State)
	require.NotNil(t, demoOf(st), "the takeover is reported together with the demonstration")
	assert.Equal(t, apigen.OrbDesktopDemoStateRecording, demoOf(st).State)
	assert.True(t, e.rt.desk.recorder().active())
}

// 显示关闭时即使 ffmpeg 的收尾较慢，运行时也不能先返回，把日志写入留到 HOME 清理之后。
func TestDeskDemoRuntimeExit(t *testing.T) {
	t.Setenv("FAKEDESK_FFMPEG_QUIT_DELAY", ffmpegQuitDelay.String())
	var rr *deskRecorder
	if t.Run("recording", func(t *testing.T) {
		e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
		e.wait("display ready", displayIs(true))
		rr = e.rt.desk.recorder()
		_, err := rr.startDemo(t.Context())
		require.NoError(t, err)
	}) {
		assert.False(t, rr.active(), "运行时退出时演示录制应已收尾")
	}
}

// TestDeskDemoConcurrentStart：两次并发的 start 只有一次开录（代主人接管），另一次回 already_recording 且不碰控制；
// 之后再 start 同样如此。先开始的演示照常在录、控制仍由主人持有，主人 stop 取到的是它。
func TestDeskDemoConcurrentStart(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	d := e.rt.desk
	rr := d.recorder()
	o := newOrbHTTP(t, e.cp, e.rt)
	holdOf := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.ctl.hold
	}
	hold0 := holdOf()

	var wg sync.WaitGroup
	gate := make(chan struct{})
	paths, errs := make([]string, 2), make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			<-gate
			res, err := rr.startDemo(t.Context())
			paths[i], errs[i] = res.Path, err
		})
	}
	close(gate)
	wg.Wait()
	won := slices.IndexFunc(errs, func(err error) bool { return err == nil })
	require.NotEqual(t, -1, won, "one start wins: %v", errs)
	assert.ErrorIs(t, errs[1-won], errAlreadyRecording)
	assert.Equal(t, hold0+1, holdOf(), "only the winning start takes over; the losing one leaves the control alone")

	resp, b := o.do(http.MethodPost, "/desktop/demo/start", nil, nil, nil)
	assert.Equal(t, orbsock.CodeAlreadyRecording, o.errCode(resp, b, http.StatusConflict))
	assert.Equal(t, hold0+1, holdOf(), "a later start neither renews nor releases")
	st := d.snapshot()
	assert.True(t, controlOf(st).UserHeld)
	require.NotNil(t, demoOf(st))
	assert.Equal(t, apigen.OrbDesktopDemoStateRecording, demoOf(st).State)
	assert.True(t, rr.active())

	var rec orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/demo/stop", nil, nil, http.StatusOK, &rec)
	assert.Equal(t, paths[won], rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByOwner, rec.StoppedBy)
	assertDemoFile(t, filepath.Join(e.home("recordings"), "demos"), rec)
	assert.True(t, controlOf(d.snapshot()).UserHeld)
}

// brokenFFmpeg 让此后创建的 Runtime 找到一个启动即失败（exec format error）的 ffmpeg。
func brokenFFmpeg(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("not an executable\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestDeskDemoStartFailure：ffmpeg 启动失败时 start 回 500 failed、不留 control.demo；本次新接管的控制收回，
// 主人原本就持有的保持。
func TestDeskDemoStartFailure(t *testing.T) {
	brokenFFmpeg(t)
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	d := e.rt.desk
	o := newOrbHTTP(t, e.cp, e.rt)

	resp, b := o.do(http.MethodPost, "/desktop/demo/start", nil, nil, nil)
	assert.Equal(t, "failed", o.errCode(resp, b, http.StatusInternalServerError))
	st := d.snapshot()
	assert.False(t, controlOf(st).UserHeld, "the takeover made by this start is taken back")
	assert.Equal(t, apigen.OrbDesktopControlStateIdle, controlOf(st).State)
	assert.Nil(t, demoOf(st))
	assert.False(t, d.recorder().active())

	d.takeControl()
	resp, b = o.do(http.MethodPost, "/desktop/demo/start", nil, nil, nil)
	assert.Equal(t, "failed", o.errCode(resp, b, http.StatusInternalServerError))
	st = d.snapshot()
	assert.True(t, controlOf(st).UserHeld, "the owner's own takeover stays")
	assert.Equal(t, apigen.OrbDesktopControlStateUser, controlOf(st).State)
	assert.Nil(t, demoOf(st))
}

// TestDeskDemoDuringNormalRecording：助手的普通录制进行中开始演示回 already_recording，不接管、不结束普通录制。
func TestDeskDemoDuringNormalRecording(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	d := e.rt.desk
	rr := d.recorder()
	o := newOrbHTTP(t, e.cp, e.rt)

	normal, err := rr.start(t.Context())
	require.NoError(t, err)
	resp, b := o.do(http.MethodPost, "/desktop/demo/start", nil, nil, nil)
	assert.Equal(t, orbsock.CodeAlreadyRecording, o.errCode(resp, b, http.StatusConflict))
	st := d.snapshot()
	assert.False(t, controlOf(st).UserHeld, "no takeover while recording")
	assert.Nil(t, demoOf(st))
	assert.True(t, rr.active(), "the normal recording goes on")

	rec, err := rr.stop(t.Context())
	require.NoError(t, err)
	assert.Equal(t, normal.Path, rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByAgent, rec.StoppedBy)
}

// TestDeskDemoLifecycle：接管会结束普通录制、不结束演示录制；演示中续期、ask、回合开始 / 结束都不结束它，普通录制的
// start 回 demo_recording、stop 看不到它；交还先结束演示再上报交还，结果留给 demo/stop 取走一次，删除后文件不在。
func TestDeskDemoLifecycle(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	d := e.rt.desk
	rr := d.recorder()
	o := newOrbHTTP(t, e.cp, e.rt)

	// 普通录制在进行时接管：普通录制以 control 结束
	normal, err := rr.start(t.Context())
	require.NoError(t, err)
	d.takeControl()
	e.wait("user", controlIs(apigen.OrbDesktopControlStateUser, true))
	assert.False(t, rr.active(), "taking over ends a normal recording")

	var started orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &started)
	st := e.wait("demo recording", demoIs(apigen.OrbDesktopDemoStateRecording))
	assert.Positive(t, demoOf(st).StartedAt)
	assert.Nil(t, demoOf(st).DurationMs)
	assert.Equal(t, filepath.Join(e.home("recordings"), "demos"), filepath.Dir(started.Path))

	resp, b := o.do(http.MethodPost, "/desktop/demo/start", nil, nil, nil)
	assert.Equal(t, orbsock.CodeAlreadyRecording, o.errCode(resp, b, http.StatusConflict))

	// 续期、ask、作答、回合开始 / 结束：演示录制照旧
	d.takeControl()
	d.observeAgentFrame(demoThread, "agent_start", []byte(`{"type":"agent_start"}`))
	d.observeAgentFrame(demoThread, "extension_ui_request", []byte(`{"type":"extension_ui_request","id":"q1","method":"select","title":"需要你操作桌面：确认","options":["完成","跳过"]}`))
	e.wait("ask", controlIs(apigen.OrbDesktopControlStateAsk, true))
	d.observeAgentCommand([]byte(`{"type":"extension_ui_response","id":"q1","value":"完成"}`))
	d.observeAgentFrame(demoThread, "agent_end", []byte(`{"type":"agent_end"}`))
	e.wait("back to user", controlIs(apigen.OrbDesktopControlStateUser, true))
	assert.True(t, rr.active(), "renewals, asks and turns keep the demonstration")

	// 演示中：普通录制 start 回 demo_recording（本机路由与 sock 同码），stop 取走的是接管时结束的那次普通录制
	resp, b = o.do(http.MethodPost, "/desktop/record/start", nil, nil, nil)
	assert.Equal(t, orbsock.CodeDemoRecording, o.errCode(resp, b, http.StatusConflict))
	_, err = sockCall(t, e.rt, orbsock.MethodDesktopRecordStart, nil, nil)
	assert.Equal(t, orbsock.CodeDemoRecording, sockErrCode(err))
	var prev orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/record/stop", nil, nil, http.StatusOK, &prev)
	assert.Equal(t, normal.Path, prev.Path)
	assert.Equal(t, orbsock.RecordStoppedByControl, prev.StoppedBy)
	resp, b = o.do(http.MethodPost, "/desktop/record/stop", nil, nil, nil)
	assert.Equal(t, orbsock.CodeNotRecording, o.errCode(resp, b, http.StatusConflict), "an agent stop never ends the demonstration")
	assert.True(t, rr.active())

	// 交还：先结束演示录制（control），交还后的快照已是 stopped
	d.releaseControl(false)
	st = e.wait("released", controlIs(apigen.OrbDesktopControlStateIdle, false))
	require.NotNil(t, demoOf(st), "the release is reported with the demonstration already stopped")
	assert.Equal(t, apigen.OrbDesktopDemoStateStopped, demoOf(st).State)
	assert.Equal(t, orbsock.RecordStoppedByControl, *demoOf(st).StoppedBy)
	assert.False(t, rr.active())

	var rec orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/demo/stop", nil, nil, http.StatusOK, &rec)
	assert.Equal(t, started.Path, rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByControl, rec.StoppedBy)
	assertDemoFile(t, filepath.Join(e.home("recordings"), "demos"), rec)
	e.wait("demo collected", demoGone)
	resp, b = o.do(http.MethodPost, "/desktop/demo/stop", nil, nil, nil)
	assert.Equal(t, orbsock.CodeNotRecording, o.errCode(resp, b, http.StatusConflict), "the result is handed out once")

	// 取走后删除：只认这块屏 demos/ 下的演示文件
	for _, bad := range []string{normal.Path, filepath.Join(e.home("recordings"), "demos", "notes.txt"), "demos/x.mp4", rec.Path + "/.."} {
		resp, b = o.do(http.MethodPost, "/desktop/demo/delete", url.Values{"path": {bad}}, nil, nil)
		assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest), bad)
	}
	o.json(http.MethodPost, "/desktop/demo/delete", url.Values{"path": {rec.Path}}, nil, http.StatusOK, nil)
	_, err = os.Stat(rec.Path)
	assert.ErrorIs(t, err, os.ErrNotExist)
	o.json(http.MethodPost, "/desktop/demo/delete", url.Values{"path": {rec.Path}}, nil, http.StatusOK, nil)
	_, err = os.Stat(normal.Path)
	assert.NoError(t, err, "normal recordings are untouched")
}

// TestDeskDemoOwnerStop：主人 stop 以 owner 结束演示，控制仍由主人持有，不留待取走的结果。
func TestDeskDemoOwnerStop(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	d := e.rt.desk
	o := newOrbHTTP(t, e.cp, e.rt)
	d.takeControl()
	var started orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &started)

	var rec orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/demo/stop", nil, nil, http.StatusOK, &rec)
	assert.Equal(t, started.Path, rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByOwner, rec.StoppedBy)
	assertDemoFile(t, filepath.Join(e.home("recordings"), "demos"), rec)
	st := e.wait("demo gone", demoGone)
	assert.True(t, controlOf(st).UserHeld)
	resp, b := o.do(http.MethodPost, "/desktop/demo/stop", nil, nil, nil)
	assert.Equal(t, orbsock.CodeNotRecording, o.errCode(resp, b, http.StatusConflict))

	// 主人仍持有：可以再录一段；没被取走的上一段在新一段开始时作废
	d.releaseControl(false)
	d.takeControl()
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &started)
	d.releaseControl(false)
	e.wait("stopped", demoIs(apigen.OrbDesktopDemoStateStopped))
	d.takeControl()
	var next orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &next)
	_, err := os.Stat(started.Path)
	assert.ErrorIs(t, err, os.ErrNotExist, "an uncollected demonstration is dropped when the next one starts")
	o.json(http.MethodPost, "/desktop/demo/stop", nil, nil, http.StatusOK, &rec)
	assert.Equal(t, next.Path, rec.Path)
}

// TestDeskDemoAutoRelease：主人长时间无续期被自动交还时，演示录制先以 control 结束，结果留给 demo/stop。
func TestDeskDemoAutoRelease(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) {
		c.DesktopControlTimings = &DeskControlTimings{UserIdle: 400 * time.Millisecond, ViewerGrace: time.Hour, CDPHold: time.Second}
	})
	e.wait("display ready", displayIs(true))
	d := e.rt.desk
	o := newOrbHTTP(t, e.cp, e.rt)
	d.takeControl()
	var started orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &started)

	st := e.wait("auto released", controlIs(apigen.OrbDesktopControlStateIdle, false))
	require.NotNil(t, demoOf(st))
	assert.Equal(t, apigen.OrbDesktopDemoStateStopped, demoOf(st).State)
	var rec orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/demo/stop", nil, nil, http.StatusOK, &rec)
	assert.Equal(t, started.Path, rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByControl, rec.StoppedBy)
	assertRecordingFile(t, rec)
}

// TestDeskDemoLimit：到上限自动结束（limit），主人仍持有控制，结果留给 demo/stop。
func TestDeskDemoLimit(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	rr := tuneRecorder(e, 200*time.Millisecond, 0, 0)
	o := newOrbHTTP(t, e.cp, e.rt)
	e.rt.desk.takeControl()
	var started orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", nil, nil, http.StatusOK, &started)
	st := e.wait("limit", demoIs(apigen.OrbDesktopDemoStateStopped))
	assert.Equal(t, orbsock.RecordStoppedByLimit, *demoOf(st).StoppedBy)
	assert.GreaterOrEqual(t, *demoOf(st).DurationMs, int64(200))
	assert.True(t, controlOf(st).UserHeld)
	assert.False(t, rr.active())

	var rec orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/demo/stop", nil, nil, http.StatusOK, &rec)
	assert.Equal(t, started.Path, rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByLimit, rec.StoppedBy)
	assertRecordingFile(t, rec)
}

// TestDeskDemoPark：非 main 屏上的演示录制随 park（强制交还）以 control 结束，文件在这块屏的 demos/ 下，结果留给 demo/stop。
func TestDeskDemoPark(t *testing.T) {
	e := newScreensEnv(t, func(c *Config) { c.DesktopControlTimings = longTimings() })
	e.wait("display ready", displayIs(true))
	a := e.ensureScreen("a")
	o := newOrbHTTP(t, e.cp, e.rt)
	q := url.Values{"screen": {"a"}}

	var started orbsock.DesktopRecordStartResult
	o.json(http.MethodPost, "/desktop/demo/start", q, nil, http.StatusOK, &started)
	require.NotNil(t, a.screen().Control)
	assert.True(t, a.screen().Control.UserHeld, "start takes over this screen")
	assert.True(t, a.screen().Recording, "the screen reports a recording while demonstrating")
	assert.False(t, e.rt.desk.recorder().active(), "main is not recording")

	require.NoError(t, e.rt.desk.set.park("a", ""))
	scr := a.screen()
	require.NotNil(t, scr.Control)
	assert.False(t, scr.Control.UserHeld)
	require.NotNil(t, scr.Control.Demo)
	assert.Equal(t, apigen.OrbDesktopDemoStateStopped, scr.Control.Demo.State)
	assert.False(t, scr.Recording)

	var rec orbsock.DesktopRecording
	o.json(http.MethodPost, "/desktop/demo/stop", q, nil, http.StatusOK, &rec)
	assert.Equal(t, started.Path, rec.Path)
	assert.Equal(t, orbsock.RecordStoppedByControl, rec.StoppedBy)
	assertDemoFile(t, filepath.Join(e.home("recordings"), "a", "demos"), rec)
	assert.Nil(t, a.screen().Control.Demo)
	o.json(http.MethodPost, "/desktop/demo/delete", url.Values{"screen": {"a"}, "path": {rec.Path}}, nil, http.StatusOK, nil)
	_, err := os.Stat(rec.Path)
	assert.ErrorIs(t, err, os.ErrNotExist)
}
