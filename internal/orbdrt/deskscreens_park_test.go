package orbdrt

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 自动 park 的竞态（M45 执行记录「自动 park 的竞态」）：控制面先 reserve、写回、再带令牌 park；预留之后的任何新活动
// 都让带令牌的 park 回 409 screen_busy、什么都不停；置 parked 之后到达的 computer.call 等 park 拆完在新拉起的屏上执行。

type callResult struct {
	out string
	err error
}

// screenCall 在屏 screen 上执行 bash 命令（computer.call）。
func screenCall(t *testing.T, e *deskEnv, id, screen, cmd string) (string, error) {
	var res apigen.LinkCtlComputerCallResult
	p := apigen.LinkCtlComputerCallParams{CallID: id, Tool: "bash", Args: map[string]any{"command": cmd}, TimeoutSec: 60, Screen: new(screen)}
	if err := e.cp.call(t, string(apigen.MethodComputerCall), p, &res); err != nil {
		return "", err
	}
	return resultText(t, res.Result), nil
}

// reserveScreen 经本机 API 预留屏 id（idleMs=0）并返回令牌。
func reserveScreen(o *orbHTTP, id string) string {
	o.t.Helper()
	var body struct {
		Token string `json:"token"`
	}
	o.json(http.MethodPost, "/desktop/screens/"+id+"/reserve", url.Values{"idleMs": {"0"}}, nil, http.StatusOK, &body)
	require.NotEmpty(o.t, body.Token)
	return body.Token
}

// parkWith 经本机 API 带令牌 park 屏 id，返回状态码与错误码（成功时为空串）。
func parkWith(o *orbHTTP, id, token string) (int, string) {
	o.t.Helper()
	resp, b := o.do(http.MethodPost, "/desktop/screens/"+id+"/park", url.Values{"token": {token}}, nil, nil)
	if resp.StatusCode == http.StatusOK {
		return resp.StatusCode, ""
	}
	return resp.StatusCode, o.errCode(resp, b, resp.StatusCode)
}

// 预留之后插入一次新活动（阻塞中的 computer.call、desk 流观看者、录屏、用户接管、CDP 前门新连接）：带令牌的 park 回
// 409 screen_busy，执行器与显示栈都还活着；放行后调用正常完成。控制面写回（关闭式导出、keep=1 改写标记）不作废预留。
func TestScreenReserveBarrier(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	_, err := screenCall(t, e, "a0", "a", "true")
	require.NoError(t, err)
	a := e.rt.desk.set.get("a")
	require.NotNil(t, a)
	xpid, epid := screenXvncPid(a), e.rt.comp.procOn("a").pid
	alive := func(what string) {
		t.Helper()
		assert.Equal(t, apigen.LinkDesktopScreenStateReady, a.screen().State, what)
		assert.True(t, pidAlive(xpid), "%s：显示栈还活着", what)
		assert.True(t, e.rt.comp.runningOn("a"), "%s：执行器还在", what)
		assert.Equal(t, epid, e.rt.comp.procOn("a").pid, what)
	}

	// 错误与复核
	resp, b := o.do(http.MethodPost, "/desktop/screens/main/reserve", nil, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodPost, "/desktop/screens/zz/reserve", nil, nil, nil)
	assert.Equal(t, "screen_not_found", o.errCode(resp, b, http.StatusNotFound))
	resp, b = o.do(http.MethodPost, "/desktop/screens/a/reserve", url.Values{"idleMs": {"-1"}}, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodPost, "/desktop/screens/a/reserve", url.Values{"idleMs": {"3600000"}}, nil, nil)
	assert.Equal(t, "screen_busy", o.errCode(resp, b, http.StatusConflict), "最近活动不早于 idleMs")
	tok := reserveScreen(o, "a")
	code, ec := parkWith(o, "a", "wrong")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "screen_busy", ec, "令牌不符")
	alive("令牌不符")
	// 过期
	ttl := screenReserveTTL
	screenReserveTTL = 50 * time.Millisecond
	tok2, err := e.rt.desk.set.reserve("a", 0)
	screenReserveTTL = ttl
	require.NoError(t, err)
	time.Sleep(100 * time.Millisecond)
	assert.ErrorIs(t, e.rt.desk.set.park("a", tok2), errScreenBusy, "预留过期")
	alive("预留过期")

	// 1. 阻塞中的 computer.call
	mark := filepath.Join(t.TempDir(), "go")
	tok = reserveScreen(o, "a")
	done := make(chan callResult, 1)
	go func() {
		out, err := screenCall(t, e, "a1", "a", fmt.Sprintf(`while [ ! -e %q ]; do sleep 0.05; done; echo released`, mark))
		done <- callResult{out, err}
	}()
	require.Eventually(t, func() bool { return a.screen().Inflight == 1 }, 20*time.Second, 10*time.Millisecond)
	code, ec = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "screen_busy", ec)
	alive("在途调用")
	require.NoError(t, os.WriteFile(mark, nil, 0o600))
	r := <-done
	require.NoError(t, r.err)
	assert.Equal(t, "released\n", r.out, "放行后调用在原执行器上正常完成")
	code, _ = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusConflict, code, "预留已作废，调用结束后也不复活")
	alive("调用结束后")

	// 2. desk 流观看者加入
	tok = reserveScreen(o, "a")
	st, rep := openDeskOn(t, e.cp, "a")
	require.True(t, rep.Ok, "%+v", rep)
	assert.Equal(t, 1, a.screen().Viewers, "观看者在回 ok 之前登记")
	code, ec = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "screen_busy", ec)
	alive("观看者")
	_ = st.Close()
	require.Eventually(t, func() bool { return a.screen().Viewers == 0 }, 10*time.Second, 10*time.Millisecond)

	// 3. 录屏开始
	tok = reserveScreen(o, "a")
	o.json(http.MethodPost, "/desktop/record/start", url.Values{"screen": {"a"}}, nil, http.StatusOK, nil)
	code, ec = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "screen_busy", ec)
	alive("录屏")
	o.json(http.MethodPost, "/desktop/record/stop", url.Values{"screen": {"a"}}, nil, http.StatusOK, nil)

	// 4. 用户接管
	tok = reserveScreen(o, "a")
	o.json(http.MethodPost, "/desktop/control/take", url.Values{"screen": {"a"}}, nil, http.StatusOK, nil)
	o.json(http.MethodPost, "/desktop/control/release", url.Values{"screen": {"a"}}, nil, http.StatusOK, nil)
	code, _ = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusConflict, code, "接管（即便已交还）作废预留")
	alive("接管")

	// 5. CDP 前门新连接
	tok = reserveScreen(o, "a")
	c := &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	cr, err := c.Get("http://" + a.cdpAddr() + "/json/version")
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, cr.Body)
	_ = cr.Body.Close()
	assert.Equal(t, http.StatusOK, cr.StatusCode)
	code, _ = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusConflict, code, "CDP 新连接作废预留")
	alive("CDP")

	// 控制面写回不算活动：装 Profile、浏览器在跑，预留后 keep=1 改写标记 + 关闭式导出，带令牌 park 照常成功。
	resp, b = putProfile(o, testProfileA, "A", url.Values{"screen": {"a"}}, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	o.json(http.MethodPost, "/desktop/browser/start", url.Values{"screen": {"a"}}, nil, http.StatusOK, nil)
	bpid := a.browserPid()
	require.Positive(t, bpid)
	tok = reserveScreen(o, "a")
	resp, b = putProfile(o, testProfileA, "A", url.Values{"screen": {"a"}, "keep": {"1"}}, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	resp, b = o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"closed"}, "screen": {"a"}}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	assert.Zero(t, a.browserPid(), "关闭式导出停了浏览器")
	code, ec = parkWith(o, "a", tok)
	assert.Equal(t, http.StatusOK, code, ec)
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, a.screen().State)
	require.Eventually(t, func() bool { return !pidAlive(xpid) && !pidAlive(epid) }, 10*time.Second, 20*time.Millisecond)
	assert.False(t, e.rt.comp.runningOn("a"))

	// 已 park 的屏不能预留
	resp, b = o.do(http.MethodPost, "/desktop/screens/a/reserve", nil, nil, nil)
	assert.Equal(t, "screen_busy", o.errCode(resp, b, http.StatusConflict))
}

// 带令牌的 park 已置 parked、还在拆进程时到达的 computer.call：不登记到旧屏、不发给将被杀的执行器，等 park 拆完后
// 在重新拉起的屏与执行器上成功。
func TestScreenCallDuringPark(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	_, err := screenCall(t, e, "a0", "a", "true")
	require.NoError(t, err)
	a := e.rt.desk.set.get("a")
	oldX, oldP := screenXvncPid(a), e.rt.comp.procOn("a").pid

	tok := reserveScreen(o, "a")
	hookIn, release := make(chan struct{}), make(chan struct{})
	e.rt.desk.set.parkedHook = func(string) {
		close(hookIn)
		<-release
	}
	parked := make(chan error, 1)
	go func() { parked <- e.rt.desk.set.park("a", tok) }()
	<-hookIn
	require.Equal(t, apigen.LinkDesktopScreenStateParked, a.screen().State)

	done := make(chan callResult, 1)
	go func() {
		out, err := screenCall(t, e, "a1", "a", `echo "$DISPLAY"`)
		done <- callResult{out, err}
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("park 还没拆完，调用就返回了：%+v", r)
	default:
	}
	assert.Zero(t, a.screen().Inflight, "已置 parked 的屏不登记在途调用")
	assert.Equal(t, oldP, e.rt.comp.procOn("a").pid, "没有在旧屏上另起执行器")

	close(release)
	require.NoError(t, <-parked)
	e.rt.desk.set.parkedHook = nil
	r := <-done
	require.NoError(t, r.err)
	assert.Equal(t, apigen.LinkDesktopScreenStateReady, a.screen().State, "调用把屏重新拉起")
	newP := e.rt.comp.procOn("a")
	require.NotNil(t, newP)
	assert.NotEqual(t, oldP, newP.pid, "调用落在新拉起的执行器上")
	assert.NotEqual(t, oldX, screenXvncPid(a))
	assert.Equal(t, a.disp()+"\n", r.out)
	assert.False(t, pidAlive(oldP))
	assert.False(t, pidAlive(oldX))
}
