package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ---- M45：共享电脑上每块屏一份 Profile 绑定、租约与观看者名额 ----

const bot1 = "bot1"

// bindOn 把 Profile 以 mode 绑到 orb 的 screen 这块屏，并写一行已上报的镜像。
func (e *env) bindOn(orbID, screen, profileID string, mode apigen.BrowserProfileMode) {
	e.t.Helper()
	p := orbs.ProfileBinding(orbID, profileID, mode, 1)
	p.Screen = screen
	require.NoError(e.t, e.st.Q.UpsertOrbDesktopProfile(e.ctx, p))
	require.NoError(e.t, e.st.Q.UpsertOrbDesktopState(e.ctx, db.UpsertOrbDesktopStateParams{OrbID: orbID, Screen: screen, DisplayReady: 1, Browser: "stopped", Now: 1}))
}

// dirtyOn 模拟这块屏的浏览器改了 Profile：这块屏的假 orbd 目录内容变为 content，镜像 dirty=1。
func (e *env) dirtyOn(orbID, screen, content string) {
	e.t.Helper()
	o := e.fo.orbd(fakeKey(orbID, screen))
	o.mu.Lock()
	o.content = []byte(content)
	o.mu.Unlock()
	require.NoError(e.t, e.st.Q.UpsertOrbDesktopState(e.ctx, db.UpsertOrbDesktopStateParams{OrbID: orbID, Screen: screen, DisplayReady: 1, Browser: "running", Dirty: 1, Now: 2}))
}

func (e *env) deskOn(orbID, screen string) db.OrbDesktop {
	e.t.Helper()
	d, err := e.st.Q.GetOrbDesktop(e.ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: screen})
	require.NoError(e.t, err)
	return d
}

func holderScreen(p db.BrowserProfile) string {
	if p.HolderScreen == nil {
		return ""
	}
	return *p.HolderScreen
}

// 两块屏各借一个 Profile：进入 ready 时各自取得租约、装进各自的目录；冻结钩子遍历所有屏，各自写回。
func TestScreensBorrowAndSaveEach(t *testing.T) {
	e := newEnv(t)
	o := e.orb("共享电脑")
	p1, p2 := e.profile("主屏"), e.profile("专职")
	e.bindOn(o, orbs.MainScreen, p1, "")
	e.bindOn(o, bot1, p2, "")
	e.svc.BeforeReady(e.ctx, o)

	g1, g2 := e.get(p1), e.get(p2)
	require.NotNil(t, g1.HolderOrbID)
	require.NotNil(t, g2.HolderOrbID)
	assert.Equal(t, o, *g1.HolderOrbID)
	assert.Equal(t, orbs.MainScreen, holderScreen(g1))
	assert.Equal(t, o, *g2.HolderOrbID)
	assert.Equal(t, bot1, holderScreen(g2))
	assert.EqualValues(t, 1, e.deskOn(o, orbs.MainScreen).Fence)
	assert.EqualValues(t, 1, e.deskOn(o, bot1).Fence)
	// main 的请求不带 screen（旧 orbd 照旧可用），bot1 的都带
	for _, r := range e.fo.orbd(o).requests() {
		assert.NotContains(t, r, "screen=", r)
	}
	for _, r := range e.fo.orbd(fakeKey(o, bot1)).requests() {
		assert.Contains(t, r, "screen="+bot1, r)
	}
	assert.Equal(t, p1, e.fo.orbd(o).markerID)
	assert.Equal(t, p2, e.fo.orbd(fakeKey(o, bot1)).markerID)

	e.dirtyOn(o, orbs.MainScreen, "main-cookies")
	e.dirtyOn(o, bot1, "bot1-cookies")
	require.True(t, e.svc.NeedsFreezeSave(e.ctx, o))
	e.svc.BeforeFreeze(e.ctx, o)
	assert.EqualValues(t, 1, e.get(p1).Revision, "main 写回")
	assert.EqualValues(t, 1, e.get(p2).Revision, "bot1 写回")
	assert.Equal(t, "GET /desktop/profile/export?mode=live", last(e.fo.orbd(o).requests()))
	assert.Equal(t, "GET /desktop/profile/export?mode=live&screen="+bot1, last(e.fo.orbd(fakeKey(o, bot1)).requests()))
	assert.EqualValues(t, 1, e.deskOn(o, bot1).LocalRev)

	// 写回的内容各归各的：另一台 orb 只读装载 p2，拿到的是 bot1 的目录
	r := e.orb("读者")
	e.bind(r, p2, apigen.BrowserProfileModeReadonly)
	e.svc.BeforeReady(e.ctx, r)
	assert.Equal(t, "bot1-cookies", string(e.fo.orbd(r).lastPut()))

	// 停机钩子同样遍历所有屏（关闭式）
	e.dirtyOn(o, orbs.MainScreen, "main-2")
	e.dirtyOn(o, bot1, "bot1-2")
	e.svc.BeforeShutdown(e.ctx, o)
	assert.EqualValues(t, 2, e.get(p1).Revision)
	assert.EqualValues(t, 2, e.get(p2).Revision)
	assert.Equal(t, "GET /desktop/profile/export?mode=closed&screen="+bot1, last(e.fo.orbd(fakeKey(o, bot1)).requests()))
}

// 同一 Profile 独占地被第二块屏借用：普通选用 → profile_in_use；takeover → 先写回前一块屏、围栏 +1、
// 前一块屏降为只读并收到带屏的 profile.mode；反向接管时 profile.mode 不带 screen（main）。
func TestScreenTakeoverSameOrb(t *testing.T) {
	e := newEnv(t)
	o := e.orb("共享电脑")
	p := e.profile("work")
	e.bindOn(o, orbs.MainScreen, p, "")
	e.svc.BeforeReady(e.ctx, o)
	e.dirtyOn(o, orbs.MainScreen, "main-login")
	require.EqualValues(t, 1, e.get(p).Fence)

	err := e.svc.SetOrbProfile(e.ctx, o, bot1, p, "")
	var de *Error
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "profile_in_use", de.Code)
	assert.Equal(t, orbs.MainScreen, holderScreen(e.get(p)), "不做任何改动")

	require.NoError(t, e.svc.SetOrbProfile(e.ctx, o, bot1, p, apigen.BrowserProfileModeTakeover))
	g := e.get(p)
	assert.Equal(t, bot1, holderScreen(g))
	assert.EqualValues(t, 2, g.Fence, "围栏 +1")
	assert.EqualValues(t, 1, g.Revision, "前一块屏先写回")
	assert.Equal(t, "main-login", string(e.fo.orbd(fakeKey(o, bot1)).lastPut()), "接管方装载的正是写回的修订")
	// main 先导出，bot1 后装载
	order := e.fo.orderOf()
	iExport, iPut := -1, -1
	for i, r := range order {
		if r == o+" GET /desktop/profile/export?mode=live" && iExport < 0 {
			iExport = i
		}
		if strings.HasPrefix(r, o+" PUT /desktop/profile?") && strings.Contains(r, "screen="+bot1) && iPut < 0 {
			iPut = i
		}
	}
	require.GreaterOrEqual(t, iExport, 0)
	assert.Less(t, iExport, iPut)
	dm := e.deskOn(o, orbs.MainScreen)
	assert.Equal(t, accessReadonly, dm.ProfileMode)
	require.NotNil(t, dm.ReadonlyReason)
	assert.Equal(t, string(apigen.BrowserProfileReadonlyReasonTakenOver), *dm.ReadonlyReason)
	require.Len(t, e.fo.modes, 1)
	assert.Equal(t, o, e.fo.modes[0].orbID)
	assert.Nil(t, e.fo.modes[0].p.Screen, "降级的是 main：不带 screen")

	// bot1 上报过镜像（浏览器在用）之后才出现在 Orb.screens 里
	e.dirtyOn(o, bot1, "bot1-login")
	// 视图：bot1 attached，main 只读
	v, err := orbs.ScreensView(e.ctx, e.st.Q, db.Orb{ID: o, State: orbs.StateReady}, nil)
	require.NoError(t, err)
	require.Len(t, v, 2)
	assert.Equal(t, bot1, v[1].ID)
	require.NotNil(t, v[1].Desktop)
	require.NotNil(t, v[1].Desktop.Profile)
	assert.Equal(t, apigen.OrbDesktopProfileStatusAttached, v[1].Desktop.Profile.Status)
	assert.Nil(t, v[1].Desktop.Proxy, "出口按 orb，只在 main 上给出")
	assert.Equal(t, apigen.OrbDesktopProfileStatusReadonly, e.view(o).Status)

	// main 再接管回来：bot1 被降级，profile.mode 带 screen=bot1
	require.NoError(t, e.svc.SetOrbProfile(e.ctx, o, orbs.MainScreen, p, apigen.BrowserProfileModeTakeover))
	g = e.get(p)
	assert.Equal(t, orbs.MainScreen, holderScreen(g))
	assert.EqualValues(t, 3, g.Fence)
	assert.EqualValues(t, 2, g.Revision, "bot1 先写回")
	require.Len(t, e.fo.modes, 2)
	require.NotNil(t, e.fo.modes[1].p.Screen)
	assert.Equal(t, bot1, *e.fo.modes[1].p.Screen)
	assert.Equal(t, accessReadonly, e.deskOn(o, bot1).ProfileMode)
}

// 旧 orbd（hello 不含 desktop-screens）：非 main 屏的操作回 ErrOrbdOutdated，请求不发出（旧 orbd 会把它落到 main 上）；
// 生命周期钩子只处理 main。
func TestScreensOldOrbd(t *testing.T) {
	e := newEnv(t)
	o := e.orb("旧电脑")
	p1, p2 := e.profile("主屏"), e.profile("专职")
	e.bindOn(o, orbs.MainScreen, p1, "")
	e.bindOn(o, bot1, p2, "")
	e.fo.mu.Lock()
	e.fo.lacks = map[string]string{o: orbs.FeatureDesktopScreens}
	e.fo.mu.Unlock()

	e.svc.BeforeReady(e.ctx, o)
	assert.Equal(t, o, *e.get(p1).HolderOrbID)
	assert.Nil(t, e.get(p2).HolderOrbID, "非 main 屏不同步")
	assert.Empty(t, e.fo.orbd(fakeKey(o, bot1)).requests())

	assert.ErrorIs(t, e.svc.SetBrowser(e.ctx, o, bot1, true), orbs.ErrOrbdOutdated)
	assert.ErrorIs(t, e.svc.SetControl(e.ctx, o, bot1, true), orbs.ErrOrbdOutdated)
	assert.ErrorIs(t, e.svc.SetOrbProfile(e.ctx, o, bot1, p2, ""), orbs.ErrOrbdOutdated)
	assert.Empty(t, e.fo.orbd(fakeKey(o, bot1)).requests())
	// main 不受影响
	require.NoError(t, e.svc.SetBrowser(e.ctx, o, "", true))
}

// screensOrbd 给 orb 的 main 假 orbd 装上 /desktop/screens* 路由：reserve 在 busy() 时回 409 screen_busy，否则发令牌
// "tok-<id>"；带令牌的 park 在 raced() 时回 409 screen_busy（模拟预留之后到达的新活动），令牌不符同样 409；
// GET /desktop/screens 记为 "list"。每个请求以「路径?查询」记进 calls。
func (e *env) screensOrbd(orbID string, busy, raced func() bool) *[]string {
	calls := &[]string{}
	o := e.fo.orbd(orbID)
	o.mu.Lock()
	o.extra = func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/desktop/screens":
			*calls = append(*calls, "list")
			return jsonResp(200, map[string]any{"screens": []apigen.LinkDesktopScreen{}})
		case req.Method == http.MethodPost && strings.HasPrefix(req.URL.Path, "/desktop/screens/"):
			c := req.URL.Path
			if req.URL.RawQuery != "" {
				c += "?" + req.URL.RawQuery
			}
			*calls = append(*calls, c)
			id := strings.Split(strings.TrimPrefix(req.URL.Path, "/desktop/screens/"), "/")[0]
			switch {
			case strings.HasSuffix(req.URL.Path, "/reserve"):
				if busy() {
					return errResp(409, "screen_busy")
				}
				return jsonResp(200, map[string]string{"token": "tok-" + id})
			case strings.HasSuffix(req.URL.Path, "/park"):
				if tok := req.URL.Query().Get("token"); tok != "" && (tok != "tok-"+id || raced()) {
					return errResp(409, "screen_busy")
				}
			}
			st := apigen.LinkDesktopScreenStateParked
			if strings.HasSuffix(req.URL.Path, "/ensure") {
				st = apigen.LinkDesktopScreenStateReady
			}
			return jsonResp(200, apigen.LinkDesktopScreen{ID: id, Display: ":2", State: st, DisplayReady: st == apigen.LinkDesktopScreenStateReady,
				Browser: apigen.OrbBrowserStatusStopped, LastActiveAt: 5})
		}
		return nil
	}
	o.mu.Unlock()
	return calls
}

// park：空闲满 15 分钟的非 main 屏先向 orbd 预留，再关闭式写回、带令牌 park、镜像标 parked，租约留在这块屏；镜像里
// 在用或控制面自己有观看者时不问 orbd；预留被拒（orbd 看到在用）时不写回、不 park；预留之后有新活动（带令牌的 park
// 回 409）时放弃、镜像不标 parked、不报错；main 不 park；归档强停不带令牌。
func TestParkIdleScreen(t *testing.T) {
	e := newEnv(t)
	now := time.UnixMilli(10_000_000_000)
	e.svc.cfg.Now = func() time.Time { return now }
	o := e.orb("共享电脑")
	p := e.profile("专职")
	e.bindOn(o, orbs.MainScreen, "", "")
	e.bindOn(o, bot1, p, "")
	e.svc.BeforeReady(e.ctx, o)
	e.dirtyOn(o, bot1, "bot1-login")
	idleAt := now.Add(-20 * time.Minute).UnixMilli()
	for _, sc := range []string{orbs.MainScreen, bot1} {
		_, err := e.st.Q.SetOrbDesktopActivity(e.ctx, db.SetOrbDesktopActivityParams{State: "ready", LastActiveAt: &idleAt, OrbID: o, Screen: sc})
		require.NoError(t, err)
	}
	busy, raced := true, false
	calls := e.screensOrbd(o, func() bool { return busy }, func() bool { return raced })
	exports := func() int {
		n := 0
		for _, r := range e.fo.orbd(fakeKey(o, bot1)).requests() {
			if strings.Contains(r, "/desktop/profile/export") {
				n++
			}
		}
		return n
	}
	reserve := "/desktop/screens/" + bot1 + "/reserve?idleMs=900000"
	parkTok := "/desktop/screens/" + bot1 + "/park?token=tok-" + bot1

	// 镜像里最近一次上报有在途调用：不问 orbd
	e.svc.DesktopReported(o, orbs.MainScreen, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning,
		Screens: []apigen.LinkDesktopScreen{{ID: orbs.MainScreen, State: "ready", Browser: "running"}, {ID: bot1, State: "ready", Browser: "running", Inflight: 1}}})
	e.svc.parkIdle(e.ctx)
	assert.Empty(t, *calls)
	assert.Zero(t, exports())
	assert.NotContains(t, strings.Join(e.fo.orbd(o).requests(), "\n"), "/desktop/screens")

	// 控制面自己有观看者：同样跳过
	e.svc.noteActivity(deskKey{o, bot1}, apigen.LinkDesktopScreen{ID: bot1, State: "ready"})
	e.svc.wmu.Lock()
	e.svc.viewers[deskKey{o, bot1}] = 1
	e.svc.wmu.Unlock()
	e.svc.parkIdle(e.ctx)
	assert.Empty(t, *calls)
	e.svc.wmu.Lock()
	delete(e.svc.viewers, deskKey{o, bot1})
	e.svc.wmu.Unlock()

	// orbd 预留时屏在用（409 screen_busy）：不写回、不 park
	e.svc.parkIdle(e.ctx)
	assert.Equal(t, []string{reserve}, *calls, "只预留，不 park；不再用旧的 GET 复核")
	assert.Zero(t, exports())
	assert.Equal(t, "ready", e.deskOn(o, bot1).State)

	// 预留之后、park 之前有新活动：带令牌的 park 回 409 → 放弃。不写回（浏览器不能被关闭式导出关掉），镜像不标
	// parked，不报错
	busy, raced = false, true
	*calls = nil
	require.NoError(t, e.svc.park(e.ctx, deskKey{o, bot1}, true))
	assert.Equal(t, []string{reserve, parkTok}, *calls)
	assert.Zero(t, exports(), "park 被拒时不导出、不碰浏览器")
	assert.EqualValues(t, 0, e.get(p).Revision)
	assert.EqualValues(t, 1, e.deskOn(o, bot1).Dirty, "dirty 保留")
	assert.Equal(t, "ready", e.deskOn(o, bot1).State, "orbd 没停这块屏，镜像不标 parked")

	// 真的空闲了：预留 → 带令牌 park → park 之后从磁盘写回（mode=stopped）→ 镜像标 parked
	raced = false
	*calls = nil
	e.svc.parkIdle(e.ctx)
	require.Equal(t, []string{reserve, parkTok}, *calls, "main 不 park")
	assert.Equal(t, 1, exports())
	assert.Equal(t, "GET /desktop/profile/export?mode=stopped&screen="+bot1, last(e.fo.orbd(fakeKey(o, bot1)).requests()))
	iPark, iExport := -1, -1
	for i, r := range e.fo.orderOf() {
		if strings.Contains(r, parkTok) {
			iPark = i
		}
		if strings.Contains(r, "/desktop/profile/export?mode=stopped") {
			iExport = i
		}
	}
	require.GreaterOrEqual(t, iPark, 0)
	assert.Less(t, iPark, iExport, "先 park（orbd 优雅关闭浏览器），再写回")
	assert.EqualValues(t, 1, e.get(p).Revision, "park 后写回")
	assert.Equal(t, bot1, holderScreen(e.get(p)), "租约留在这块屏")
	assert.Equal(t, "parked", e.deskOn(o, bot1).State)
	assert.Equal(t, "ready", e.deskOn(o, orbs.MainScreen).State)
	// 已 park 的屏不再是候选
	e.svc.parkIdle(e.ctx)
	assert.Len(t, *calls, 2)

	// park 之后屏已被新活动重新拉起、浏览器又在跑（orbd 回 browser_running）：不写回、不报错，镜像照样标 parked
	_, err := e.st.Q.SetOrbDesktopActivity(e.ctx, db.SetOrbDesktopActivityParams{State: "ready", LastActiveAt: &idleAt, OrbID: o, Screen: bot1})
	require.NoError(t, err)
	e.dirtyOn(o, bot1, "bot1-login-2")
	so := e.fo.orbd(fakeKey(o, bot1))
	so.mu.Lock()
	so.extra = func(req *http.Request) *http.Response {
		if req.URL.Path == "/desktop/profile/export" {
			return errResp(409, "browser_running")
		}
		return nil
	}
	so.mu.Unlock()
	*calls = nil
	require.NoError(t, e.svc.park(e.ctx, deskKey{o, bot1}, true))
	assert.Equal(t, []string{reserve, parkTok}, *calls)
	assert.EqualValues(t, 1, e.get(p).Revision, "这次不写回")
	assert.Equal(t, "parked", e.deskOn(o, bot1).State)
	so.mu.Lock()
	so.extra = nil
	so.mu.Unlock()

	// ParkScreen：main 拒绝；非 main 不看空闲、不预留，不带令牌直接 park（强停）
	var de *Error
	require.ErrorAs(t, e.svc.ParkScreen(e.ctx, o, orbs.MainScreen), &de)
	assert.Equal(t, "invalid_request", de.Code)
	busy = true
	require.NoError(t, e.svc.ParkScreen(e.ctx, o, "bot2"))
	assert.Equal(t, "/desktop/screens/bot2/park", (*calls)[len(*calls)-1], "强停不带令牌")
	assert.NotContains(t, strings.Join(*calls, "\n"), "bot2/reserve")
	// orb 不在运行：什么都不做
	e.fo.usable[o] = orbs.ErrOrbNotReady
	n := len(*calls)
	require.NoError(t, e.svc.ParkScreen(e.ctx, o, bot1))
	assert.Len(t, *calls, n)
}

// 桌面 WS 按屏：?screen= 对接那块屏；观看者上限按屏（bot1 满 8 个时 main 仍可连）；格式不对 → 400；
// 旧 orbd 上的非 main 屏 → 4409。
func TestDesktopWSScreens(t *testing.T) {
	w := newWSEnv(t)
	o := w.orb("")
	dialScreen := func(orbID, screen string) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.Dial(w.ctx, w.url(orbID, w.ticket(web("s")))+"&screen="+screen, nil)
		require.NoError(t, err)
		return c
	}
	roundTrip := func(c *websocket.Conn) {
		t.Helper()
		require.NoError(t, c.Write(w.ctx, websocket.MessageBinary, []byte("x")))
		_, _, err := c.Read(w.ctx)
		require.NoError(t, err)
	}
	var conns []*websocket.Conn
	for range maxViewers {
		c := dialScreen(o, bot1)
		roundTrip(c)
		conns = append(conns, c)
	}
	w.fo.mu.Lock()
	assert.Contains(t, w.fo.dialed, o+" "+bot1)
	w.fo.mu.Unlock()
	assert.Equal(t, websocket.StatusCode(4429), closeCode(t, dialScreen(o, bot1)), "bot1 满了")
	m := w.dial(o, web("s"))
	roundTrip(m)
	m.CloseNow()
	other := dialScreen(o, "bot2")
	roundTrip(other)
	other.CloseNow()
	for _, c := range conns {
		c.CloseNow()
	}

	_, resp, err := websocket.Dial(w.ctx, w.url(o, w.ticket(web("s")))+"&screen=Bad!", nil)
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	old := w.orb("")
	w.fo.mu.Lock()
	w.fo.lacks = map[string]string{old: orbs.FeatureDesktopScreens}
	w.fo.mu.Unlock()
	c := dialScreen(old, bot1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	var ce websocket.CloseError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, websocket.StatusCode(4409), ce.Code)
	assert.Equal(t, "orbd_outdated", ce.Reason)
	roundTrip(w.dial(old, web("s")))
}

// DesktopReported 的 screens[]：每块屏各自排入纠正队列（迟到的 profile.mode 把 bot1 的独占报成只读 → 以库为准改回）。
func TestScreenModeFix(t *testing.T) {
	e := newEnv(t)
	o := e.orb("共享电脑")
	p := e.profile("专职")
	e.bindOn(o, bot1, p, "")
	e.svc.BeforeReady(e.ctx, o)
	bo := e.fo.orbd(fakeKey(o, bot1))
	bo.mu.Lock()
	bo.mode = accessReadonly
	bo.mu.Unlock()
	ro := apigen.BrowserProfileAccessReadonly
	raw, _ := json.Marshal(apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: "running", Screens: []apigen.LinkDesktopScreen{
		{ID: orbs.MainScreen, State: "ready", Browser: "running"},
		{ID: bot1, State: "ready", Browser: "running", ProfileID: &p, ProfileMode: &ro},
	}})
	var st apigen.LinkCtlDesktopStateParams
	require.NoError(t, json.Unmarshal(raw, &st))
	e.svc.DesktopReported(o, orbs.MainScreen, st)
	require.Equal(t, o+"/"+bot1, <-e.fixed)
	bo.mu.Lock()
	assert.Equal(t, accessExclusive, bo.mode, "以库为准改回独占")
	bo.mu.Unlock()
}
