package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/desktop"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M45 端到端（计划步骤 7，S7）：真实的 orynd、协调宿主（沙箱里的 fakeomp）、process 驱动的真实 orbd（桌面启用，
// Xvnc / openbox / chromium / dbus-daemon 换成 fakedesk，X 锁目录在临时目录，不碰宿主的 :1 / :2），助手电脑的执行器
// 是 fakeomp（bash 真实执行）。主 Bot 与一个专职 Bot 共用一台助手电脑：
//
//  1. 分到不同的屏（main 与专职 Bot 的 short_id），两边 computer_bash 看到的 DISPLAY 不同；
//  2. 两个 Bot 并发调用互不阻塞；
//  3. 同一 Bot 的第二个对话在自己的屏上排队，第一个回合结束后拿到；
//  4. Orb.screens 有两块屏，桌面 WS ?screen=<short> 对接到那块屏；
//  5. 给专职 Bot 的屏借一个 Profile（独占），写回后存档修订 +1；
//  6. 空闲 park（真实的空闲判定与 park 循环）后再次调用恢复，Profile 目录仍在；
//  7. 归档专职 Bot → 它的屏 parked。
//
// park 循环：deskParkConfig 把周期调到 100ms、空闲门槛调到 1 秒，并给桌面服务换一个可拨动的时钟（m45Env.skew）。
// 平时拨慢 1 小时，镜像筛选（ListIdleOrbScreens）不会误伤前面的步骤；第 6 步拨回真实时钟，镜像与 orbd 的预留
// （orbd 按自己的时钟复核最近活动早于 idleMs）都判为空闲。

// m45Env 是一套 M45 栈。
type m45Env struct {
	*stack
	// skew 是桌面服务时钟相对真实时钟拨动的量（纳秒）。
	skew *atomic.Int64
	// marks 是放行等待中的 shell 的标记文件目录（助手电脑与测试进程在同一台宿主上）。
	marks string
	bot   apigen.Bot // 专职 Bot
	short string     // 专职 Bot 的屏幕 id（short_id 小写）
	orbID string     // 共享的助手电脑
	// convA 是主 Bot 的对话；convB、convB2 是专职 Bot 的两个对话。
	convA, convB, convB2 string
	// dispMain / dispB 是两块屏的 X 显示号（第 1 步从 computer_bash 读出）。
	dispMain, dispB string
	profile         apigen.BrowserProfile
	mark            string // 第 5 步写进专职 Bot 屏的 Profile 目录的标记串
}

func TestE2EM45(t *testing.T) {
	enableDesktop(t)
	skew := &atomic.Int64{}
	skew.Store(int64(-time.Hour))
	deskParkConfig = func(c *desktop.Config) {
		c.ParkInterval = 100 * time.Millisecond
		c.ParkIdle = time.Second
		c.Now = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	}
	t.Cleanup(func() { deskParkConfig = nil })
	// 用 newM9Stack 的长根目录（t.TempDir()）：非 main 屏的 unix socket 不随 HOME 变长，这里同时是它的回归。
	s, _ := newM9Stack(t)
	dumpOrbdLogsOnFailure(s)
	e := &m45Env{stack: s, skew: skew, marks: t.TempDir()}
	e.setup(t)

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"两个Bot分到不同的屏", e.stepScreens},
		{"两个Bot并发互不阻塞", e.stepConcurrent},
		{"同一Bot第二个对话排队", e.stepQueue},
		{"Orb.screens与按屏的桌面WS", e.stepOrbScreensWS},
		{"给专职Bot的屏借Profile并写回", e.stepProfile},
		{"空闲park后再用恢复", e.stepIdlePark},
		{"归档专职Bot时park它的屏", e.stepArchive},
	}
	for _, st := range steps {
		ok := t.Run(st.name, func(sub *testing.T) {
			e.stack.t = sub
			defer func() { e.stack.t = t }()
			st.fn(sub)
		})
		if !ok {
			t.Fatalf("%s 失败，后续步骤依赖它，停止", st.name)
		}
	}
}

// setup：建专职 Bot 与三个对话（主 Bot 一个、专职 Bot 两个）。
func (e *m45Env) setup(t *testing.T) {
	var created apigen.BotCreated
	e.rest("POST", "/api/v1/bots", map[string]any{"name": "画师", "title": "设计", "persona": "只画图。"}, &created, 201)
	e.bot = created.Bot
	e.short = strings.ToLower(e.bot.ShortID)
	require.Regexp(t, `^[a-z0-9]{1,16}$`, e.short, "short_id 可以直接作屏幕 id")
	require.NotEqual(t, "main", e.short)
	var env apigen.ThreadEnvelope
	e.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
	e.convA = env.Thread.ID
	e.rest("POST", "/api/v1/assistant/conversations", map[string]any{"botId": e.bot.ID}, &env, 201)
	e.convB = env.Thread.ID
	e.rest("POST", "/api/v1/assistant/conversations", map[string]any{"botId": e.bot.ID}, &env, 201)
	e.convB2 = env.Thread.ID
	require.NotNil(t, env.Thread.BotID)
	assert.Equal(t, e.bot.ID, *env.Thread.BotID)
	t.Cleanup(e.releaseAll)
}

// ---------------------------------------------------------------- 步骤

// 1. 主 Bot 与专职 Bot 都用共享电脑：computer_status 与 GET /bots/{id}/computer 的 screen 分别是 main 与 short_id，
// 同一台 orb；两边 computer_bash 看到的 DISPLAY 不同，且就是 orbd 上那两块屏的显示号。
func (e *m45Env) stepScreens(t *testing.T) {
	stA := e.status(t, e.convA)
	assert.Equal(t, "main", stA["screen"], "主 Bot 用 main")
	assert.Equal(t, true, stA["shared"])
	stB := e.status(t, e.convB)
	assert.Equal(t, e.short, stB["screen"], "专职 Bot 用它的 short_id")
	assert.Equal(t, true, stB["shared"])
	require.NotEmpty(t, stA["orbId"])
	assert.Equal(t, stA["orbId"], stB["orbId"], "共用一台电脑")
	e.orbID, _ = stA["orbId"].(string)

	ca, cb := e.computer(t, "bot_primary"), e.computer(t, e.bot.ID)
	require.NotNil(t, ca.Screen)
	require.NotNil(t, cb.Screen)
	assert.Equal(t, "main", *ca.Screen)
	assert.Equal(t, e.short, *cb.Screen)
	require.NotNil(t, ca.Shared)
	assert.True(t, *ca.Shared)
	require.NotNil(t, cb.Shared)
	assert.True(t, *cb.Shared)
	require.NotNil(t, cb.OrbID)
	assert.Equal(t, e.orbID, *cb.OrbID)
	assert.Equal(t, e.orbID, *ca.OrbID)
	assert.Contains(t, e.orb(e.orbID).Features, "desktop-screens", "orbd 声明了多屏")

	e.dispMain = e.display(t, e.convA)
	e.dispB = e.display(t, e.convB)
	assert.NotEqual(t, e.dispMain, e.dispB, "两块屏的 DISPLAY 不同")
	scr := e.orbdScreens(t)
	require.Contains(t, scr, "main")
	require.Contains(t, scr, e.short, "专职 Bot 第一次调用时建出了它的屏")
	assert.Equal(t, e.dispMain, scr["main"].Display, "主 Bot 的执行器在 main 屏上")
	assert.Equal(t, e.dispB, scr[e.short].Display, "专职 Bot 的执行器在它自己的屏上")
	assert.Equal(t, apigen.LinkDesktopScreenStateReady, scr[e.short].State)
}

// 2. 两个 Bot 并发：一边的 shell 停在等标记文件上（持有自己屏的锁）时，另一边的调用照常完成；反过来亦然。
func (e *m45Env) stepConcurrent(t *testing.T) {
	releaseA := e.block(t, e.convA, "a1")
	start := time.Now()
	assert.Equal(t, "D="+e.dispB, e.bash(t, e.convB, "echo D=$DISPLAY"), "主 Bot 占着 main 时专职 Bot 照常调用")
	assert.Less(t, time.Since(start), 30*time.Second, "没有排队等主 Bot")
	assert.True(t, e.working(e.convA), "主 Bot 的调用仍在进行")
	releaseA()

	releaseB := e.block(t, e.convB, "b1")
	start = time.Now()
	assert.Equal(t, "D="+e.dispMain, e.bash(t, e.convA, "echo D=$DISPLAY"), "专职 Bot 占着它的屏时主 Bot 照常调用")
	assert.Less(t, time.Since(start), 30*time.Second)
	assert.True(t, e.working(e.convB), "专职 Bot 的调用仍在进行")
	releaseB()
}

// 3. 同一 Bot 的第二个对话：第一个对话的 shell 停住、持有这块屏的锁 → 第二个对话的调用排队（命令没有执行）；
// 第一个回合结束（锁随回合释放）后第二个拿到锁，命令执行完毕。
func (e *m45Env) stepQueue(t *testing.T) {
	release := e.block(t, e.convB, "q1")
	ran := filepath.Join(e.marks, "q2-ran")
	after := e.lastSeq(t, e.convB2)
	e.send(e.convB2, `hosttool computer_bash {"command":"touch '`+ran+`'; echo second"}`)
	require.Eventually(t, func() bool {
		p, ok := e.srv.Threads.Progress(e.convB2)
		return ok && p.HostCalls > 0
	}, 60*time.Second, 20*time.Millisecond, "第二个对话发起了调用")
	time.Sleep(2 * time.Second)
	_, err := os.Stat(ran)
	assert.ErrorIs(t, err, os.ErrNotExist, "第一个对话持有屏时第二个对话的命令没有执行")
	assert.True(t, e.working(e.convB2), "第二个对话在排队")
	assert.True(t, e.working(e.convB), "第一个对话仍在用屏")

	release()
	reply := e.replyAfter(t, e.convB2, after)
	assert.Equal(t, "host:computer_bash:ok:second\n", reply, "第一个回合结束后第二个对话拿到屏")
	_, err = os.Stat(ran)
	assert.NoError(t, err)
}

// 4. Orb.screens 有 main 与专职 Bot 的屏两块，都 ready；Orb.desktop 仍是 main。桌面 WS ?screen=<short> 与假 Xvnc
// 回显往返，期间 orbd 上这块屏有一个观看者，main 没有；断开后观看者回到 0。
func (e *m45Env) stepOrbScreensWS(t *testing.T) {
	o := e.waitOrb(e.orbID, func(o apigen.Orb) bool {
		m, b := m45Screen(o, "main"), m45Screen(o, e.short)
		return m != nil && b != nil && b.State == apigen.OrbScreenStateReady && b.Desktop != nil && b.Desktop.DisplayReady
	}, "Orb.screens 出现两块屏")
	require.Len(t, o.Screens, 2)
	assert.Equal(t, "main", o.Screens[0].ID, "main 在前")
	assert.Equal(t, e.short, o.Screens[1].ID)
	require.NotNil(t, o.Desktop, "Orb.desktop 仍是 main 屏")
	assert.True(t, o.Desktop.DisplayReady)

	var tk struct {
		Ticket string `json:"ticket"`
	}
	e.rest("POST", "/api/v1/ws-ticket", nil, &tk, 200)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, strings.Replace(e.http.URL, "http", "ws", 1)+
		"/api/v1/orbs/"+e.orbID+"/desktop/ws?screen="+e.short+"&ticket="+tk.Ticket, nil)
	require.NoError(t, err)
	defer c.CloseNow()
	payload := []byte("RFB 003.008\n" + e.short)
	require.NoError(t, c.Write(ctx, websocket.MessageBinary, payload))
	var echo []byte
	for len(echo) < len(payload) {
		_, b, err := c.Read(ctx)
		require.NoError(t, err)
		echo = append(echo, b...)
	}
	assert.Equal(t, payload, echo)
	require.Eventually(t, func() bool {
		scr := e.orbdScreens(t)
		return scr[e.short].Viewers == 1 && scr["main"].Viewers == 0
	}, 10*time.Second, 50*time.Millisecond, "观看者落在专职 Bot 的屏上，不在 main 上")
	require.NoError(t, c.Close(websocket.StatusNormalClosure, ""))
	require.Eventually(t, func() bool { return e.orbdScreens(t)[e.short].Viewers == 0 }, 10*time.Second, 50*time.Millisecond,
		"断开后观看者回到 0（否则第 6 步的空闲判定会跳过这块屏）")
}

// 5. 给专职 Bot 的屏借 Profile（独占）：绑定落在 (电脑, short) 上、本地标记在这块屏的目录里；主 Bot 的 main 屏再要独占
// 同一个 Profile → 409 profile_in_use；往这块屏的 Profile 目录写标记、起浏览器、活体保存 → 存档修订 +1。
func (e *m45Env) stepProfile(t *testing.T) {
	ctx := context.Background()
	e.rest("POST", "/api/v1/browser-profiles", apigen.BrowserProfileCreate{Name: "画师的登录态"}, &e.profile, 201)
	before := e.browserProfile(e.profile.ID).Revision

	var comp apigen.AssistantComputer
	e.rest("PUT", "/api/v1/bots/"+e.bot.ID+"/computer/profile",
		apigen.BotComputerProfileInput{ProfileID: e.profile.ID, Mode: apigen.BrowserProfileAccessExclusive}, &comp, 200)
	require.NotNil(t, comp.ProfileID)
	assert.Equal(t, e.profile.ID, *comp.ProfileID)
	require.NotNil(t, comp.ProfileMode)
	assert.Equal(t, apigen.BrowserProfileAccessExclusive, *comp.ProfileMode)
	require.NotNil(t, comp.Screen)
	assert.Equal(t, e.short, *comp.Screen)
	assert.Nil(t, e.computer(t, "bot_primary").ProfileID, "主 Bot 的 main 屏没有借用")

	o := e.waitOrb(e.orbID, func(o apigen.Orb) bool {
		b := m45Screen(o, e.short)
		return b != nil && b.Desktop != nil && b.Desktop.DisplayReady && b.Desktop.Profile != nil &&
			b.Desktop.Profile.Status == apigen.OrbDesktopProfileStatusAttached
	}, "专职 Bot 的屏 attached")
	assert.Nil(t, o.Desktop.Profile, "main 屏不受影响")
	row, err := e.srv.Store.Q.GetBrowserProfile(ctx, e.profile.ID)
	require.NoError(t, err)
	require.NotNil(t, row.HolderOrbID)
	assert.Equal(t, e.orbID, *row.HolderOrbID)
	require.NotNil(t, row.HolderScreen)
	assert.Equal(t, e.short, *row.HolderScreen, "租约的持有者是这块屏")
	raw, err := os.ReadFile(filepath.Join(e.screenDir(), "profile.json"))
	require.NoError(t, err)
	var marker struct{ ProfileID string }
	require.NoError(t, json.Unmarshal(raw, &marker))
	assert.Equal(t, e.profile.ID, marker.ProfileID, "本地标记在这块屏的目录里")

	// 同一个 Profile 同一时间只能被一块屏独占
	var conflict apigen.ProfileInUseConflict
	e.rest("PUT", "/api/v1/bots/bot_primary/computer/profile",
		apigen.BotComputerProfileInput{ProfileID: e.profile.ID, Mode: apigen.BrowserProfileAccessExclusive}, &conflict, 409)
	assert.Equal(t, apigen.ProfileInUseConflictCodeProfileInUse, conflict.Code)
	assert.Equal(t, e.orbID, conflict.Holder.OrbID)
	assert.Nil(t, e.computer(t, "bot_primary").ProfileID, "冲突时不做任何改动")

	e.mark = "M45-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	require.NoError(t, os.MkdirAll(filepath.Join(e.screenProfileDir(), "Default"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.screenProfileDir(), "Default", "marker.txt"), []byte(e.mark), 0o600))
	e.rest("POST", "/api/v1/orbs/"+e.orbID+"/desktop/browser/start?screen="+e.short, nil, nil, 200)
	require.NotZero(t, e.screenBrowserPid(), "这块屏的浏览器用它自己的 Profile 目录")

	var saved apigen.BrowserProfile
	e.rest("POST", "/api/v1/orbs/"+e.orbID+"/desktop/profile/save?screen="+e.short, nil, &saved, 200)
	assert.Equal(t, before+1, saved.Revision, "写回后存档修订 +1")
	assert.Equal(t, before+1, e.browserProfile(e.profile.ID).Revision)
	assert.Positive(t, e.browserProfile(e.profile.ID).SizeBytes)
}

// 6. 空闲 park：把桌面服务的时钟拨回真实时钟，park 循环（真实的镜像筛选 + orbd 预留与带令牌 park）把专职 Bot 的屏
// park：Orb.screens 里是 parked，浏览器停了，Profile 目录与绑定都在；main 不受影响。再拨慢时钟后专职 Bot 再调用 →
// 屏恢复 ready、DISPLAY 可用，Profile 目录里的标记仍在。
func (e *m45Env) stepIdlePark(t *testing.T) {
	ctx := context.Background()
	rev := e.browserProfile(e.profile.ID).Revision
	e.skew.Store(0)
	o := e.waitOrb(e.orbID, func(o apigen.Orb) bool {
		b := m45Screen(o, e.short)
		return b != nil && b.State == apigen.OrbScreenStateParked
	}, "空闲的屏被 park")
	e.skew.Store(int64(-time.Hour))
	assert.Equal(t, apigen.OrbScreenStateReady, m45Screen(o, "main").State, "main 从不 park")
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, e.orbdScreens(t)[e.short].State)
	require.Eventually(t, func() bool { return e.screenBrowserPid() == 0 }, 10*time.Second, 50*time.Millisecond, "park 停掉这块屏的浏览器")
	got, err := os.ReadFile(filepath.Join(e.screenProfileDir(), "Default", "marker.txt"))
	require.NoError(t, err, "park 保留 Profile 目录")
	assert.Equal(t, e.mark, string(got))
	assert.GreaterOrEqual(t, e.browserProfile(e.profile.ID).Revision, rev, "park 前的写回不会让修订倒退")
	d, err := e.srv.Store.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: e.orbID, Screen: e.short})
	require.NoError(t, err)
	require.NotNil(t, d.ProfileID)
	assert.Equal(t, e.profile.ID, *d.ProfileID, "park 后绑定仍在这块屏上")

	disp := e.display(t, e.convB)
	o = e.waitOrb(e.orbID, func(o apigen.Orb) bool {
		b := m45Screen(o, e.short)
		return b != nil && b.State == apigen.OrbScreenStateReady && b.Desktop != nil && b.Desktop.Profile != nil &&
			b.Desktop.Profile.Status == apigen.OrbDesktopProfileStatusAttached
	}, "再次调用时屏被重新拉起、恢复 ready，仍借用着 Profile")
	scr := e.orbdScreens(t)
	assert.Equal(t, apigen.LinkDesktopScreenStateReady, scr[e.short].State)
	assert.Equal(t, scr[e.short].Display, disp, "执行器随屏重新拉起，DISPLAY 指向它")
	assert.NotEqual(t, scr["main"].Display, disp)
	got, err = os.ReadFile(filepath.Join(e.screenProfileDir(), "Default", "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, e.mark, string(got), "恢复后 Profile 目录仍在")
	b := m45Screen(o, e.short)
	require.NotNil(t, b.Desktop)
	require.NotNil(t, b.Desktop.Profile, "恢复后仍借用着 Profile")
	assert.Equal(t, apigen.OrbDesktopProfileStatusAttached, b.Desktop.Profile.Status)
}

// 7. 归档专职 Bot → 它的屏 parked（Profile 目录保留）；main 不受影响。
func (e *m45Env) stepArchive(t *testing.T) {
	require.Equal(t, apigen.LinkDesktopScreenStateReady, e.orbdScreens(t)[e.short].State, "归档前屏在运行")
	var b apigen.Bot
	e.rest("POST", "/api/v1/bots/"+e.bot.ID+"/archive", nil, &b, 200)
	o := e.waitOrb(e.orbID, func(o apigen.Orb) bool {
		b := m45Screen(o, e.short)
		return b != nil && b.State == apigen.OrbScreenStateParked
	}, "归档 Bot 的屏 parked")
	assert.Equal(t, apigen.OrbScreenStateReady, m45Screen(o, "main").State)
	assert.Equal(t, apigen.LinkDesktopScreenStateParked, e.orbdScreens(t)[e.short].State)
	_, err := os.Stat(filepath.Join(e.screenProfileDir(), "Default", "marker.txt"))
	assert.NoError(t, err, "归档 park 保留 Profile 目录")
}

// ---------------------------------------------------------------- 辅助

// m45Screen 返回 Orb.screens 里 id 那块屏；没有时为 nil。
func m45Screen(o apigen.Orb, id string) *apigen.OrbScreen {
	for i := range o.Screens {
		if o.Screens[i].ID == id {
			return &o.Screens[i]
		}
	}
	return nil
}

// computer 取 GET /bots/{id}/computer。
func (e *m45Env) computer(t *testing.T, botID string) apigen.AssistantComputer {
	t.Helper()
	var c apigen.AssistantComputer
	e.rest("GET", "/api/v1/bots/"+botID+"/computer", nil, &c, 200)
	return c
}

// screenDir 是专职 Bot 的屏在电脑 HOME 下的状态目录。
func (e *m45Env) screenDir() string {
	return filepath.Join(e.drv.HomeDir(e.orbID), ".oryn", "desktop", "screens", e.short)
}

// screenProfileDir 是专职 Bot 的屏的 Chromium user-data-dir。
func (e *m45Env) screenProfileDir() string { return filepath.Join(e.screenDir(), "profile") }

// screenBrowserPid 在 /proc 里找 user-data-dir 为专职 Bot 的屏的假 chromium 进程；没有时为 0。
func (e *m45Env) screenBrowserPid() int {
	want := "--user-data-dir=" + e.screenProfileDir() + "\x00"
	ents, _ := os.ReadDir("/proc")
	for _, ent := range ents {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.SplitN(string(raw), "\x00", 2)
		if filepath.Base(args[0]) == "chromium" && strings.Contains(string(raw), want) {
			return pid
		}
	}
	return 0
}

// orbdScreens 经 link 读电脑 orbd 的本机 API GET /desktop/screens（每块屏的显示号、状态、观看者数）。
func (e *m45Env) orbdScreens(t *testing.T) map[string]apigen.LinkDesktopScreen {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://orbd/desktop/screens", nil)
	require.NoError(t, err)
	resp, err := e.srv.Orbs.Do(ctx, e.orbID, req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	var body struct {
		Screens []apigen.LinkDesktopScreen `json:"screens"`
	}
	require.NoError(t, json.Unmarshal(b, &body))
	out := map[string]apigen.LinkDesktopScreen{}
	for _, sc := range body.Screens {
		out[sc.ID] = sc
	}
	return out
}

// lastSeq 返回对话当前最大的条目 seq。
func (e *m45Env) lastSeq(t *testing.T, conv string) int64 {
	t.Helper()
	rows, err := e.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: conv, AfterSeq: 0, Limit: 5000})
	require.NoError(t, err)
	if len(rows) == 0 {
		return 0
	}
	return rows[len(rows)-1].Seq
}

// m45Msg 是一条已入库的 message 条目。
type m45Msg struct {
	Role       string `json:"role"`
	ToolName   string `json:"toolName"`
	StopReason string `json:"stopReason"`
	IsError    bool   `json:"isError"`
	Content    []struct {
		Type, Text string
	} `json:"content"`
}

func (m m45Msg) text() string {
	var parts []string
	for _, c := range m.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// messagesAfter 返回对话里 seq 大于 after 的 message 条目。
func (e *m45Env) messagesAfter(t *testing.T, conv string, after int64) []m45Msg {
	t.Helper()
	rows, err := e.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: conv, AfterSeq: after, Limit: 5000})
	require.NoError(t, err)
	var out []m45Msg
	for _, r := range rows {
		var p struct {
			Message *m45Msg `json:"message"`
		}
		if r.Type == "message" && json.Unmarshal(r.Payload, &p) == nil && p.Message != nil {
			out = append(out, *p.Message)
		}
	}
	return out
}

// replyAfter 等对话回到 idle、且 seq 大于 after 的条目里有结束回合的 assistant 回复，返回它的文本。
func (e *m45Env) replyAfter(t *testing.T, conv string, after int64) string {
	t.Helper()
	var reply string
	e.waitThread(conv, 90*time.Second, func(v threadView) bool {
		if v.State != threads.StateIdle {
			return false
		}
		msgs := e.messagesAfter(t, conv, after)
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" {
				reply = msgs[i].text()
				return msgs[i].StopReason != "toolUse"
			}
		}
		return false
	})
	return reply
}

// run 以主人身份发一行 hosttool 并等回合结束，返回回合的回复与这次工具调用的结果条目。
func (e *m45Env) run(t *testing.T, conv, line string) (string, m45Msg) {
	t.Helper()
	after := e.lastSeq(t, conv)
	e.send(conv, line)
	reply := e.replyAfter(t, conv, after)
	for _, m := range e.messagesAfter(t, conv, after) {
		if m.Role == "toolResult" {
			return reply, m
		}
	}
	t.Fatalf("对话 %s 没有工具结果：%s", conv, reply)
	return "", m45Msg{}
}

// status 在对话里调 computer_status，返回它的结果（JSON 对象）。
func (e *m45Env) status(t *testing.T, conv string) map[string]any {
	t.Helper()
	reply, res := e.run(t, conv, `hosttool computer_status {}`)
	require.True(t, strings.HasPrefix(reply, "host:computer_status:ok:"), reply)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.text()), &out), res.text())
	return out
}

// bash 在对话里调 computer_bash 跑 command，返回去掉末尾换行的输出（调用必须成功）。
func (e *m45Env) bash(t *testing.T, conv, command string) string {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"command": command})
	reply, res := e.run(t, conv, "hosttool computer_bash "+string(args))
	require.True(t, strings.HasPrefix(reply, "host:computer_bash:ok:"), reply)
	require.False(t, res.IsError, res.text())
	return strings.TrimRight(res.text(), "\n")
}

// display 读对话所在 Bot 的执行器的 DISPLAY。
func (e *m45Env) display(t *testing.T, conv string) string {
	t.Helper()
	out := e.bash(t, conv, "echo D=$DISPLAY")
	d, ok := strings.CutPrefix(out, "D=")
	require.True(t, ok, out)
	require.NotEmpty(t, d, "执行器有 DISPLAY")
	return d
}

// working 报告对话当前是否在回合中、且有在途的宿主工具调用。
func (e *m45Env) working(conv string) bool {
	p, ok := e.srv.Threads.Progress(conv)
	return ok && p.HostCalls > 0
}

// block 让对话的 computer_bash 停在等标记文件的 shell 上（命令已在执行器里运行，持有这块屏的锁），返回放行函数：
// 建出标记文件并等回合结束、结果为 released。
func (e *m45Env) block(t *testing.T, conv, name string) (release func()) {
	t.Helper()
	started := filepath.Join(e.marks, name+"-started")
	mark := filepath.Join(e.marks, name+"-release")
	after := e.lastSeq(t, conv)
	args, _ := json.Marshal(map[string]string{
		"command": "touch '" + started + "'; while [ ! -e '" + mark + "' ]; do sleep 0.05; done; echo released",
	})
	e.send(conv, "hosttool computer_bash "+string(args))
	require.Eventually(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	}, 60*time.Second, 20*time.Millisecond, "对话 %s 的 shell 在执行器里跑起来", conv)
	require.True(t, e.working(conv))
	return func() {
		t.Helper()
		require.NoError(t, os.WriteFile(mark, nil, 0o644))
		assert.Equal(t, "host:computer_bash:ok:released\n", e.replyAfter(t, conv, after))
	}
}

// releaseAll 在测试结束时建出全部放行标记（失败时不让 shell 一直挂着）。
func (e *m45Env) releaseAll() {
	starts, _ := filepath.Glob(filepath.Join(e.marks, "*-started"))
	for _, s := range starts {
		_ = os.WriteFile(strings.TrimSuffix(s, "-started")+"-release", nil, 0o644)
	}
}
