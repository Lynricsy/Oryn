package coord

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M45 方案 5：共享电脑上每个 Bot 一块屏（选屏、调用带屏、每屏一把以对话为持有者的锁、旧 orbd 降级、归档 park、借 Profile）。

// fakeScreens 记下 ComputerScreens 的调用（"<orb>/<screen>" 与 "<orb>/<screen>/<profile>/<mode>"）。
type fakeScreens struct {
	mu    sync.Mutex
	parks []string
	sets  []string
	err   error
}

func (f *fakeScreens) ParkScreen(_ context.Context, orbID, screen string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parks = append(f.parks, orbID+"/"+screen)
	return nil
}

func (f *fakeScreens) SetOrbProfile(_ context.Context, orbID, screen, profileID string, mode apigen.BrowserProfileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, orbID+"/"+screen+"/"+profileID+"/"+string(mode))
	return f.err
}

// screenEnv 起一套用新 orbd（multi）或旧 orbd 的共享电脑，带一个专职 Bot；返回专职 Bot 与它的屏幕 id（short_id 小写）。
func screenEnv(t *testing.T, multi bool) (*env, *compMachines, db.Bot, string) {
	e := newEnv(t, true)
	m := newCompMachines()
	m.multi = multi
	e.c.SetMachines(m)
	b, _ := e.specialBot("Scout", bots.CreatedByOwner)
	_, err := e.c.useComputer(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	return e, m, b, strings.ToLower(bots.ShortID(b))
}

// callScreens 返回 computer.call 的 screen（省略记为空串）。
func (m *compMachines) callScreens() []string {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	out := make([]string, 0, len(m.calls))
	for _, c := range m.calls {
		out = append(out, deref(c.Screen))
	}
	return out
}

// 选屏：共享电脑 + 新 orbd 时主 Bot 用 main、专职 Bot 用 short_id（小写）；独立电脑与旧 orbd 只有 main；short_id 不合法
// 或撞上 main → computer_unavailable 并写明。
func TestComputerScreenOf(t *testing.T) {
	multi := apigen.Orb{Features: []string{"computer", orbs.FeatureDesktopScreens}}
	old := apigen.Orb{Features: []string{"computer"}}
	special := func(short string) db.Bot { return db.Bot{ID: "bot_x", ShortID: &short} }
	cases := []struct {
		name   string
		t      compTarget
		o      apigen.Orb
		screen string
		multi  bool
	}{
		{"主 Bot", compTarget{bot: db.Bot{ID: bots.PrimaryID, IsPrimary: 1}, key: compShared}, multi, "main", true},
		{"专职 Bot", compTarget{bot: special("abc234xy"), key: compShared}, multi, "abc234xy", true},
		{"大写转小写", compTarget{bot: special("ABC234XY"), key: compShared}, multi, "abc234xy", true},
		{"独立电脑", compTarget{bot: special("abc234xy"), key: ownOrbID(1)}, multi, "main", true},
		{"旧 orbd", compTarget{bot: special("abc234xy"), key: compShared}, old, "main", false},
		{"离线但上报过屏", compTarget{bot: special("abc234xy"), key: compShared}, apigen.Orb{Screens: []apigen.OrbScreen{{ID: "main"}}}, "abc234xy", true},
		{"离线且没上报过", compTarget{bot: special("abc234xy"), key: compShared}, apigen.Orb{}, "main", false},
	}
	for _, c := range cases {
		got, err := c.t.withScreen(c.o)
		require.NoError(t, err, c.name)
		assert.Equal(t, c.screen, got.screen, c.name)
		assert.Equal(t, c.multi, got.multi, c.name)
	}
	for _, bad := range []string{"bad_id", "main", "", "abcdefghijklmnopq"} {
		_, err := compTarget{bot: special(bad), key: compShared}.withScreen(multi)
		assert.Equal(t, CodeComputerUnavailable, errCode(err), bad)
		assert.Contains(t, errMessage(err), "^[a-z0-9]{1,16}$", bad)
	}
}

// 两个 Bot 同时用共享电脑：各走自己的屏、互不等待；computer.call 的 screen 主 Bot 省略、专职 Bot 是它的 short_id；
// 锁各在自己的屏上、持有者是对话，没有 M44 的整机租约；computer_status 与 REST 状态带屏。
func TestComputerScreensPerBot(t *testing.T) {
	e, m, b, short := screenEnv(t, true)
	a := e.assistant()
	conv := e.compConv(b.ID)

	hold, entered := make(chan struct{}), make(chan struct{}, 1)
	m.callFn = func(ctx context.Context, p computerCallParams) (json.RawMessage, error) {
		if p.Screen == nil {
			entered <- struct{}{}
			select {
			case <-hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
	}
	done := make(chan threads.HostToolResult, 1)
	go func() { done <- e.bashCall(e.ctx, a) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("主 Bot 的调用没有到达执行器")
	}
	start := time.Now()
	r := e.bashCall(e.ctx, conv)
	require.False(t, r.IsError, r.Text)
	assert.Less(t, time.Since(start), time.Second, "专职 Bot 不等主 Bot 的在途调用")
	close(hold)
	r = <-done
	require.False(t, r.IsError, r.Text)

	assert.Equal(t, []string{"", short}, m.callScreens())
	assert.Equal(t, a.ID, e.c.comp.leases.holder(compShared+"/main"))
	assert.Equal(t, conv.ID, e.c.comp.leases.holder(compShared+"/"+short))
	assert.Empty(t, e.c.comp.leases.holder(compShared), "新 orbd 上没有整机租约")

	r = e.call(conv, ToolComputerStatus, `{}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, `"screen":"`+short+`"`)
	st, err := e.c.ComputerStatus(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, short, deref(st.Screen))
	assert.Equal(t, new(true), st.Shared)
	assert.Nil(t, st.ProfileID)
	st, err = e.c.ComputerStatus(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	assert.Equal(t, "main", deref(st.Screen))

	// 取消带屏
	ctx, cancel := context.WithCancel(e.ctx)
	m.callFn = func(ctx context.Context, _ computerCallParams) (json.RawMessage, error) {
		cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	assert.True(t, e.bashCall(ctx, conv).IsError)
	m.cmu.Lock()
	assert.Equal(t, []string{short}, m.cancelScreens)
	m.cmu.Unlock()

	// orbd 拉起屏失败：screen_unavailable 换成说给助手听的话
	m.callFn = func(context.Context, computerCallParams) (json.RawMessage, error) {
		return nil, &link.CtlError{Code: CodeScreenUnavailable, Message: "screen abc: Xvnc exited"}
	}
	r = e.bashCall(e.ctx, conv)
	assert.Equal(t, CodeScreenUnavailable, errCodeOf(t, r))
	assert.Contains(t, r.Text, "could not start")
}

// 同一 Bot 的两个对话：第二个在同一块屏上排队，等不到回 screen_busy（写明持有对话的标题）；第一个回合结束后拿到。
// 同一对话连续调用直接续期。独立电脑（新 orbd）同样按屏加锁。
func TestComputerScreenLockPerConversation(t *testing.T) {
	e, _, b, _ := screenEnv(t, true)
	a := e.assistant()
	a2 := e.compConv(bots.PrimaryID)
	e.c.comp.leases.wait = 300 * time.Millisecond
	key := compShared + "/main"

	require.False(t, e.bashCall(e.ctx, a).IsError)
	start := time.Now()
	require.False(t, e.bashCall(e.ctx, a).IsError)
	assert.Less(t, time.Since(start), 200*time.Millisecond, "同一对话直接续期")
	assert.Equal(t, a.ID, e.c.comp.leases.holder(key))

	r := e.bashCall(e.ctx, a2)
	assert.Equal(t, CodeScreenBusy, errCodeOf(t, r))
	assert.Contains(t, r.Text, e.c.conversationTitle(e.ctx, a.ID))
	assert.Equal(t, a.ID, e.c.comp.leases.holder(key))

	e.c.comp.leases.wait = 5 * time.Second
	done := make(chan threads.HostToolResult, 1)
	go func() { done <- e.bashCall(e.ctx, a2) }()
	select {
	case r := <-done:
		t.Fatalf("别的对话持有时应排队：%s", r.Text)
	case <-time.After(100 * time.Millisecond):
	}
	e.c.StateChanged(threads.StateEvent{ThreadID: a.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	select {
	case r := <-done:
		require.False(t, r.IsError, r.Text)
	case <-time.After(5 * time.Second):
		t.Fatal("持有对话回合结束后排队者没有拿到锁")
	}
	assert.Equal(t, a2.ID, e.c.comp.leases.holder(key))

	// 独立电脑：锁在 <orb>/main 上，持有者是对话
	st, err := e.c.SetComputerBinding(e.ctx, b.ID, computerBindingOwn)
	require.NoError(t, err)
	_, err = e.c.useComputer(e.ctx, b.ID)
	require.NoError(t, err)
	conv := e.compConv(b.ID)
	require.False(t, e.bashCall(e.ctx, conv).IsError)
	assert.Equal(t, conv.ID, e.c.comp.leases.holder(deref(st.OrbID)+"/main"))
	e.c.comp.leases.wait = 100 * time.Millisecond
	assert.Equal(t, CodeScreenBusy, errCodeOf(t, e.bashCall(e.ctx, e.compConv(b.ID))))
}

// 旧 orbd（hello 没有 desktop-screens）：回到 M44——computer.call 不带 screen，跨 Bot 的整机租约（computer_busy），
// 状态里的屏是 main。
func TestComputerOldOrbdFallsBackToM44(t *testing.T) {
	e, m, b, _ := screenEnv(t, false)
	a := e.assistant()
	conv := e.compConv(b.ID)
	e.c.comp.leases.wait = 200 * time.Millisecond

	require.False(t, e.bashCall(e.ctx, a).IsError)
	r := e.bashCall(e.ctx, conv)
	assert.Equal(t, CodeComputerBusy, errCodeOf(t, r))
	assert.Contains(t, r.Text, "is using the shared computer")
	assert.Equal(t, bots.PrimaryID, e.c.comp.leases.holder(compShared))
	assert.Empty(t, e.c.comp.leases.holder(compShared+"/main"))
	assert.Equal(t, []string{""}, m.callScreens())
	// 同一 Bot 的另一个对话照 M44 不等
	require.False(t, e.bashCall(e.ctx, e.assistant()).IsError)

	st, err := e.c.ComputerStatus(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, "main", deref(st.Screen))
}

// 录屏按屏：专职 Bot 先让 orbd 拉起它的屏，start / stop 都带 ?screen=；主 Bot 的不带；拉起失败回 screen_unavailable；
// 还没建过的屏上 stop 回 not_recording。
func TestComputerRecordPerScreen(t *testing.T) {
	e, m, b, short := screenEnv(t, true)
	e.withLibrary()
	conv := e.compConv(b.ID)
	rec := &fakeRecorder{video: "v", next: orbsock.DesktopRecording{Path: "/home/u/recordings/" + short + "/r.mp4", Bytes: 1,
		StoppedBy: orbsock.RecordStoppedByAgent}}
	rec.install(m)
	var ensureFail bool
	m.mux.HandleFunc("POST /desktop/screens/{id}/ensure", func(w http.ResponseWriter, r *http.Request) {
		if ensureFail {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(apigen.Error{Code: CodeScreenUnavailable, Message: "Xvnc exited"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": r.PathValue("id"), "state": "ready"})
	})
	reqsFrom := func(n int) []fsReq {
		m.mu.Lock()
		defer m.mu.Unlock()
		return append([]fsReq(nil), m.reqs[n:]...)
	}
	m.mu.Lock()
	n := len(m.reqs)
	m.mu.Unlock()

	recordDetails(t, e.call(conv, ToolComputerRecord, `{"action":"start"}`, true))
	assert.Equal(t, []fsReq{
		{orb: "orb_comp", method: "POST", path: "/desktop/screens/" + short + "/ensure", query: map[string]string{}},
		{orb: "orb_comp", method: "POST", path: "/desktop/record/start", query: map[string]string{"screen": short}},
	}, reqsFrom(n))
	assert.Equal(t, conv.ID, e.c.comp.leases.holder(compShared+"/"+short), "录屏开始取这块屏的锁")
	recordDetails(t, e.call(conv, ToolComputerRecord, `{"action":"stop"}`, true))
	stop := reqsFrom(n)[2]
	assert.Equal(t, fsReq{orb: "orb_comp", method: "POST", path: "/desktop/record/stop", query: map[string]string{"screen": short}}, stop)

	ensureFail = true
	r := e.call(conv, ToolComputerRecord, `{"action":"start"}`, true)
	assert.Equal(t, CodeScreenUnavailable, errCodeOf(t, r))
	assert.Contains(t, r.Text, "could not start")

	assert.Equal(t, "not_recording", recordErr(errf("screen_not_found", "no screen")).(*Error).Code)

	a := e.assistant()
	recordDetails(t, e.call(a, ToolComputerRecord, `{"action":"start"}`, true))
	assert.Equal(t, fsReq{orb: "orb_comp", method: "POST", path: "/desktop/record/start", query: map[string]string{}}, m.last())
}

// Bot 归档时 park 它在共享电脑上的屏；主 Bot 的 main、独立电脑、旧 orbd 都不 park。
func TestComputerArchivedBotParksScreen(t *testing.T) {
	e, m, b, short := screenEnv(t, true)
	fs := &fakeScreens{}
	e.c.SetScreens(fs)

	e.c.OnBotArchived(e.ctx, b.ID, true)
	assert.Equal(t, []string{"orb_comp/" + short}, fs.parks)

	own, _ := e.specialBot("Builder", bots.CreatedByOwner)
	_, err := e.c.SetComputerBinding(e.ctx, own.ID, computerBindingOwn)
	require.NoError(t, err)
	e.c.OnBotArchived(e.ctx, own.ID, true)
	assert.Len(t, fs.parks, 1, "独立电脑没有要 park 的屏")

	m.cmu.Lock()
	m.orb.Features = []string{"fs", "computer"}
	m.cmu.Unlock()
	e.c.OnBotArchived(e.ctx, b.ID, true)
	assert.Len(t, fs.parks, 1, "旧 orbd 没有 Bot 的屏")
}

// 借 Profile 的三种绑定：共享电脑作用于 Bot 的屏，独立电脑作用于 main，不用电脑 → invalid_request；归还传空 Profile；
// mode 只认 exclusive / readonly；桌面服务没接上 → coordinator_unavailable。
func TestComputerProfileBranches(t *testing.T) {
	e, _, b, short := screenEnv(t, true)
	const pid = "bpf_01HZZZZZZZZZZZZZZZZZZZZZZZ"
	_, err := e.c.SetComputerProfile(e.ctx, b.ID, pid, apigen.BrowserProfileAccessExclusive)
	assert.Equal(t, CodeCoordinatorUnavailable, errCode(err))
	fs := &fakeScreens{}
	e.c.SetScreens(fs)

	st, err := e.c.SetComputerProfile(e.ctx, b.ID, pid, apigen.BrowserProfileAccessReadonly)
	require.NoError(t, err)
	assert.Equal(t, short, deref(st.Screen))
	_, err = e.c.SetComputerProfile(e.ctx, bots.PrimaryID, pid, apigen.BrowserProfileAccessExclusive)
	require.NoError(t, err)
	_, err = e.c.SetComputerProfile(e.ctx, b.ID, "", "")
	require.NoError(t, err)

	st, err = e.c.SetComputerBinding(e.ctx, b.ID, computerBindingOwn)
	require.NoError(t, err)
	own := deref(st.OrbID)
	_, err = e.c.SetComputerProfile(e.ctx, b.ID, pid, apigen.BrowserProfileAccessExclusive)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"orb_comp/" + short + "/" + pid + "/readonly",
		"orb_comp/main/" + pid + "/exclusive",
		"orb_comp/" + short + "//exclusive",
		own + "/main/" + pid + "/exclusive",
	}, fs.sets)

	_, err = e.c.SetComputerProfile(e.ctx, b.ID, pid, "takeover")
	assert.Equal(t, CodeInvalid, errCode(err))
	_, err = e.c.SetComputerBinding(e.ctx, b.ID, bots.ComputerNone)
	require.NoError(t, err)
	_, err = e.c.SetComputerProfile(e.ctx, b.ID, pid, apigen.BrowserProfileAccessExclusive)
	assert.Equal(t, CodeInvalid, errCode(err))
	assert.Len(t, fs.sets, 4)
}

// 旧 orbd（没有 desktop-screens）上专职 Bot 没有自己的屏：借 Profile 回 orbd_outdated，绝不改主 Bot 那块 main 屏；
// 主 Bot 照常作用于 main。
func TestComputerProfileOldOrbd(t *testing.T) {
	e, _, b, _ := screenEnv(t, false)
	fs := &fakeScreens{}
	e.c.SetScreens(fs)
	const pid = "bpf_01HZZZZZZZZZZZZZZZZZZZZZZZ"
	_, err := e.c.SetComputerProfile(e.ctx, b.ID, pid, apigen.BrowserProfileAccessExclusive)
	assert.Equal(t, "orbd_outdated", errCode(err))
	assert.Empty(t, fs.sets)
	_, err = e.c.SetComputerProfile(e.ctx, bots.PrimaryID, pid, apigen.BrowserProfileAccessExclusive)
	require.NoError(t, err)
	assert.Equal(t, []string{"orb_comp/main/" + pid + "/exclusive"}, fs.sets)
}
