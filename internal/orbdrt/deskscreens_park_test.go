package orbdrt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 自动 park 的竞态（M45 执行记录「自动 park 的竞态」）：控制面先 reserve、再带令牌 park，park 成功后才从磁盘写回；
// 预留之后的任何新活动都让带令牌的 park 回 409 screen_busy、什么都不停（浏览器也不碰）；置 parked 之后到达的
// computer.call 等 park 拆完在新拉起的屏上执行。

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

	// 预留之后没有新活动：带令牌的 park 照常成功
	tok = reserveScreen(o, "a")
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

// idlePark 按控制面的空闲 park 顺序走一遍：带令牌 park；成功后才从磁盘写回（GET /desktop/profile/export?mode=stopped）。
// 返回 park 的状态码与写回得到的归档（park 被拒时为 nil，不导出）。
func idlePark(o *orbHTTP, id, tok string) (int, []byte) {
	o.t.Helper()
	code, _ := parkWith(o, id, tok)
	if code != http.StatusOK {
		return code, nil
	}
	resp, b := o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"stopped"}, "screen": {id}}, nil, nil)
	require.Equal(o.t, http.StatusOK, resp.StatusCode, string(b))
	return code, b
}

// 独占且 dirty 的 Profile、浏览器在跑、经 CDP 前门开着一条浏览器级 CDP 连接：预留之后插入一次 CDP 新连接或一次
// computer.call，再走空闲 park：park 回 409，原 Chromium 仍活着（没被优雅关闭）、CDP 连接还通、dirty 仍为 true、
// 没有导出。正常路径：park 优雅关闭浏览器，之后 mode=stopped 导出得到有效归档并清掉 dirty；mode=stopped 绝不关浏览器。
// park 之后被新活动重新拉起的屏要起浏览器时，与持 opMu 的导出互斥。
func TestScreenIdleParkKeepsBrowser(t *testing.T) {
	e := newScreensEnv(t, nil)
	e.wait("main display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	o.json(http.MethodPost, "/desktop/screens/a/ensure", nil, nil, http.StatusOK, nil)
	a := e.rt.desk.set.get("a")
	resp, b := putProfile(o, testProfileA, "A", url.Values{"screen": {"a"}}, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	o.json(http.MethodPost, "/desktop/browser/start", url.Values{"screen": {"a"}}, nil, http.StatusOK, nil)
	bpid := a.browserPid()
	require.Positive(t, bpid)
	require.True(t, a.snapshot().Dirty, "浏览器起来后 Profile 是 dirty")
	clean := filepath.Join(a.profileDir(), "Default", "exit-clean") // fakedesk 在 Browser.close 时写它

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://"+a.cdpAddr()+"/devtools/browser/fake", nil)
	require.NoError(t, err)
	defer ws.CloseNow()
	seq := 0
	cdpOK := func() bool {
		seq++
		if ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":%d,"method":"Storage.getCookies"}`, seq)) != nil {
			return false
		}
		_, msg, err := ws.Read(ctx)
		var r struct {
			ID int `json:"id"`
		}
		return err == nil && json.Unmarshal(msg, &r) == nil && r.ID == seq
	}
	require.True(t, cdpOK())

	cdpGet := &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for _, act := range []struct {
		name string
		fn   func()
	}{
		{"CDP 新连接", func() {
			r, err := cdpGet.Get("http://" + a.cdpAddr() + "/json/version")
			require.NoError(t, err)
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			require.Equal(t, http.StatusOK, r.StatusCode)
		}},
		{"computer.call", func() {
			_, err := screenCall(t, e, "k-"+fmt.Sprint(seq), "a", "true")
			require.NoError(t, err)
		}},
	} {
		tok := reserveScreen(o, "a")
		act.fn()
		code, arch := idlePark(o, "a", tok)
		assert.Equal(t, http.StatusConflict, code, act.name)
		assert.Nil(t, arch, "%s：park 被拒时不导出", act.name)
		assert.True(t, pidAlive(bpid), "%s：原 Chromium 还活着", act.name)
		assert.Equal(t, bpid, a.browserPid(), act.name)
		assert.True(t, cdpOK(), "%s：CDP 连接还通", act.name)
		assert.True(t, a.snapshot().Dirty, "%s：dirty 仍为 true", act.name)
		assert.NoFileExists(t, clean, "%s：浏览器没被关闭", act.name)
		assert.Equal(t, apigen.LinkDesktopScreenStateReady, a.screen().State, act.name)
	}

	// mode=stopped 绝不关浏览器：浏览器在跑时回 409 browser_running，什么都不做（也不作废预留）。
	tok := reserveScreen(o, "a")
	resp, b = o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"stopped"}, "screen": {"a"}}, nil, nil)
	assert.Equal(t, "browser_running", o.errCode(resp, b, http.StatusConflict))
	assert.True(t, pidAlive(bpid))
	assert.True(t, cdpOK())
	assert.True(t, a.snapshot().Dirty)

	// 正常路径：park 优雅关闭浏览器（Cookie 落盘），之后从磁盘导出：归档有效，dirty 清掉。
	code, arch := idlePark(o, "a", tok)
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, archiveNames(t, arch), "Default/Cookies")
	assert.FileExists(t, clean, "park 经 Browser.close 优雅关闭")
	assert.False(t, pidAlive(bpid))
	assert.False(t, a.snapshot().Dirty, "park 后的导出清掉 dirty")
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, a.screen().State)

	// park 之后、导出进行中（导出全程持 opMu）有新活动把屏重新拉起并要起浏览器：等导出结束才起，Chromium 不会
	// 写到正在归档的目录。
	a.opMu.Lock()
	started := make(chan error, 1)
	go func() {
		_, err := e.rt.desk.set.ensureActive(ctx, "a", (*desktop).touch)
		if err == nil {
			err = a.startBrowser(ctx)
		}
		started <- err
	}()
	require.Eventually(t, func() bool { return a.screen().State == apigen.LinkDesktopScreenStateReady }, 20*time.Second, 10*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	assert.Zero(t, a.browserPid(), "导出持有 opMu 时浏览器起不来")
	select {
	case err := <-started:
		t.Fatalf("导出还没结束浏览器就起来了：%v", err)
	default:
	}
	a.opMu.Unlock()
	require.NoError(t, <-started)
	assert.Positive(t, a.browserPid())
}
