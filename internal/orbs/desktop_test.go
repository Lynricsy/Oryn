package orbs

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ---- 假钩子：记录调用顺序与调用当时的外部状态 ----

type fakeHooks struct {
	h   *harness
	drv *fakeDriver

	needs atomic.Bool
	// onReady 非 nil 时在 BeforeReady 里调用（模拟同步期间 link 断开）。
	onReady func(orbID string)

	mu  sync.Mutex
	log []string
	// reported 是 DesktopReported 收到的 (orbID, profileMode) 序列（不进 log，免得打乱时机断言）。
	reported []string
}

func (f *fakeHooks) DesktopReported(orbID, _ string, st apigen.LinkCtlDesktopStateParams) {
	mode := ""
	if st.ProfileMode != nil {
		mode = string(*st.ProfileMode)
	}
	f.mu.Lock()
	f.reported = append(f.reported, orbID+" "+mode)
	f.mu.Unlock()
}

func (f *fakeHooks) reports() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reported...)
}

func (f *fakeHooks) add(s string) {
	f.mu.Lock()
	f.log = append(f.log, s)
	f.mu.Unlock()
}

func (f *fakeHooks) entries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

func (f *fakeHooks) BeforeReady(_ context.Context, orbID string) {
	orb, _ := f.h.st.Q.GetOrb(context.Background(), orbID)
	f.add("ready@" + orb.State)
	if f.onReady != nil {
		f.onReady(orbID)
	}
}

func (f *fakeHooks) NeedsFreezeSave(context.Context, string) bool {
	f.add("needs")
	return f.needs.Load()
}

func (f *fakeHooks) BeforeFreeze(_ context.Context, orbID string) {
	js, _ := f.h.st.Q.ListUnfinishedJobsByOrb(context.Background(), &orbID)
	queued := false
	for _, j := range js {
		queued = queued || (j.Op == "pause" && jobPauseMode(j) == PauseFreeze)
	}
	orb, _ := f.h.st.Q.GetOrb(context.Background(), orbID)
	f.add("freeze@" + orb.State + map[bool]string{true: "+queued", false: ""}[queued])
}

func (f *fakeHooks) BeforeShutdown(_ context.Context, orbID string) {
	sent := slices.Contains(f.drv.orbd(orbID).methods(), "shutdown")
	f.add("shutdown" + map[bool]string{true: "+sent", false: ""}[sent])
}

func newDesktopHarness(t *testing.T, features []string, mod ...func(*Config)) (*harness, *fakeDriver, *fakeHooks) {
	drv := newFakeDriver()
	drv.features = features
	var m func(*Config)
	if len(mod) > 0 {
		m = mod[0]
	}
	h := newHarness(t, drv, nil, m)
	hooks := &fakeHooks{h: h, drv: drv}
	h.svc.SetDesktopHooks(hooks)
	return h, drv, hooks
}

// 三个钩子的调用时机：BeforeReady 先于 ready；preFreeze 只在静止且 NeedsFreezeSave 为真时调用 BeforeFreeze，
// 且先于 pause 任务入队；BeforeShutdown 先于 shutdown 请求。
func TestDesktopHooksTiming(t *testing.T) {
	h, drv, hooks := newDesktopHarness(t, []string{FeatureDesktop})
	ctx := context.Background()

	orb, _ := h.readyOrb(drv, "")
	assert.Equal(t, []string{"ready@setting_up"}, hooks.entries(), "BeforeReady 在 setting_up 中调用，此时尚未 ready")

	// 无东西可存：不调 BeforeFreeze
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 5*time.Second)
	assert.Equal(t, []string{"ready@setting_up", "needs"}, hooks.entries())

	// 有东西可存但线程不静止：闸门拒绝，不调 BeforeFreeze（手动冻结本身不经闸门）
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 5*time.Second)
	hooks.needs.Store(true)
	h.quiet.Store(false)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 5*time.Second)
	assert.Equal(t, []string{"ready@setting_up", "needs", "ready@resuming", "needs"}, hooks.entries())

	// 静止且有东西可存：BeforeFreeze 在 ready 中、pause 任务入队之前调用
	h.quiet.Store(true)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 5*time.Second)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 5*time.Second)
	assert.Equal(t, []string{"ready@setting_up", "needs", "ready@resuming", "needs", "ready@resuming", "needs", "freeze@ready"}, hooks.entries())

	// 删除：BeforeShutdown 先于 shutdown 请求
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 5*time.Second)
	require.NoError(t, h.svc.Delete(ctx, orb.ID))
	h.waitState(orb.ID, StateDeleted, 5*time.Second)
	got := hooks.entries()
	assert.Equal(t, "shutdown", got[len(got)-1])
	assert.Contains(t, drv.orbd(orb.ID).methods(), "shutdown")
}

// 空闲评估的冻结同样先经 preFreeze（静止且有东西可存时在 ready 中调用 BeforeFreeze）。
func TestDesktopIdleFreezeSaves(t *testing.T) {
	h, _, hooks := newDesktopHarness(t, []string{FeatureDesktop}, func(c *Config) {
		c.Idle.AgentIdle, c.Idle.UserIdle = config.Duration(time.Millisecond), config.Duration(time.Millisecond)
	})
	hooks.needs.Store(true)
	orb, err := h.svc.Create(context.Background(), CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateFrozen, 10*time.Second)
	assert.Equal(t, []string{"ready@setting_up", "needs", "freeze@ready"}, hooks.entries())
}

// BeforeReady 期间 link 断开：orb 回到 connecting 而不是 ready，新 link 重跑本阶段。
func TestDesktopBeforeReadyLinkLost(t *testing.T) {
	h, drv, hooks := newDesktopHarness(t, []string{FeatureDesktop})
	var dropped atomic.Bool
	hooks.onReady = func(orbID string) {
		if dropped.Swap(true) {
			return
		}
		ctl, ok := h.svc.Ctl(orbID)
		require.True(t, ok)
		drv.orbd(orbID).disconnect()
		<-ctl.Done()
	}
	orb, err := h.svc.Create(context.Background(), CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateConnecting, 5*time.Second)
	require.Eventually(t, func() bool { return slices.Contains(h.eventSeq(orb.ID), "setting_up>connecting") }, 5*time.Second, 10*time.Millisecond)
	assert.NotContains(t, h.eventSeq(orb.ID), "setting_up>ready")

	require.NoError(t, drv.orbd(orb.ID).connect())
	h.waitState(orb.ID, StateReady, 5*time.Second)
	assert.Equal(t, []string{"ready@setting_up", "ready@setting_up"}, hooks.entries())
}

// hello 不带 desktop：三个钩子都不调用。
func TestDesktopHooksSkippedWithoutFeature(t *testing.T) {
	h, drv, hooks := newDesktopHarness(t, []string{FeatureFS})
	hooks.needs.Store(true)
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 5*time.Second)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 5*time.Second)
	require.NoError(t, h.svc.Delete(ctx, orb.ID))
	h.waitState(orb.ID, StateDeleted, 5*time.Second)
	assert.Empty(t, hooks.entries())
}

// desktop.state 写镜像并发出 EventDesktop；browser 不合法丢弃；orb 已删除时不写；View 带 desktop。
func TestDesktopStateMirror(t *testing.T) {
	h, drv, hooks := newDesktopHarness(t, []string{FeatureDesktop})
	ctx := context.Background()
	orb, ctl := h.readyOrb(drv, "")
	v, err := View(ctx, h.st.Q, orb)
	require.NoError(t, err)
	assert.Nil(t, v.Desktop, "从未上报过 desktop.state")

	before := h.countEvents(orb.ID, EventDesktop)
	require.NoError(t, ctl.Notify("desktop.state", map[string]any{"displayReady": true, "browser": "bogus", "dirty": true}))
	ro := apigen.BrowserProfileAccessReadonly
	require.NoError(t, ctl.Notify("desktop.state", apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, Dirty: true, ProfileMode: &ro}))
	require.Eventually(t, func() bool {
		d, err := h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
		return err == nil && d.Browser == "running"
	}, 5*time.Second, 10*time.Millisecond)
	d, err := h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, d.Reported)
	assert.EqualValues(t, 1, d.DisplayReady)
	assert.EqualValues(t, 1, d.Dirty)
	require.Eventually(t, func() bool { return h.countEvents(orb.ID, EventDesktop) == before+1 }, 5*time.Second, 10*time.Millisecond)

	cur, err := h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	v, err = View(ctx, h.st.Q, cur)
	require.NoError(t, err)
	require.NotNil(t, v.Desktop)
	// 出口（M36）：没有覆盖与绑定 → 跟随、直连；这个 orbd 没上报 browser-proxy → 不支持
	assert.Equal(t, apigen.OrbDesktop{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, Proxy: &apigen.OrbDesktopProxy{
		Choice:    apigen.OrbDesktopProxyChoiceFollow,
		Effective: apigen.OrbDesktopProxyEffective{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault},
	}}, *v.Desktop)

	// 已删除：不写
	require.NoError(t, h.st.Q.SetOrbState(ctx, db.SetOrbStateParams{State: StateDeleting, StateChangedAt: 1, ID: orb.ID}))
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{Browser: apigen.OrbBrowserStatusStopped})
	d, err = h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
	require.NoError(t, err)
	assert.Equal(t, "running", d.Browser)
	assert.Equal(t, before+1, h.countEvents(orb.ID, EventDesktop))
	// 写进镜像的报告（且只有它）原样交给 DesktopReported：无效的与已删除的都不交
	require.Eventually(t, func() bool { return len(hooks.reports()) > 0 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{orb.ID + " readonly"}, hooks.reports())
}

// Create 带 Profile 时同一事务写 orb_desktops：readonly → 只读副本（requested）；takeover → 独占 + 接管标记。
func TestCreateBindsBrowserProfile(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	ctx := context.Background()
	pid := ids.BrowserProfile()
	require.NoError(t, h.st.Q.CreateBrowserProfile(ctx, db.CreateBrowserProfileParams{ID: pid, Name: "work", Now: 1}))

	for _, tc := range []struct {
		mode, access string
		takeover     int64
		reason       bool
	}{{"", "exclusive", 0, false}, {"readonly", "readonly", 0, true}, {"takeover", "exclusive", 1, false}} {
		orb, err := h.svc.Create(ctx, CreateParams{BrowserProfileID: pid, ProfileMode: tc.mode})
		require.NoError(t, err)
		d, err := h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
		require.NoError(t, err, tc.mode)
		require.NotNil(t, d.ProfileID)
		assert.Equal(t, pid, *d.ProfileID)
		assert.Equal(t, tc.access, d.ProfileMode, tc.mode)
		assert.Equal(t, tc.takeover, d.Takeover, tc.mode)
		assert.Equal(t, tc.reason, d.ReadonlyReason != nil, tc.mode)
		assert.EqualValues(t, -1, d.LocalRev)
		assert.EqualValues(t, 0, d.Reported)
	}
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	_, err = h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
	assert.Error(t, err, "不带 Profile 不建行")
}

// DesktopView 的各种 status。
func TestDesktopViewStatuses(t *testing.T) {
	b := newBare(t, nil)
	ctx := context.Background()
	q := b.st.Q
	pid := ids.BrowserProfile()
	require.NoError(t, q.CreateBrowserProfile(ctx, db.CreateBrowserProfileParams{ID: pid, Name: "work", Now: 1}))
	mk := func(mode string) string {
		o := b.orb(StateReady, 1)
		require.NoError(t, q.UpsertOrbDesktopProfile(ctx, ProfileBinding(o.ID, pid, apigen.BrowserProfileMode(mode), 5)))
		require.NoError(t, q.UpsertOrbDesktopState(ctx, db.UpsertOrbDesktopStateParams{OrbID: o.ID, DisplayReady: 1, Browser: "stopped", Now: 5, Screen: "main"}))
		return o.ID
	}
	view := func(orbID string) *apigen.OrbDesktopProfile {
		d, err := DesktopView(ctx, q, orbID)
		require.NoError(t, err)
		require.NotNil(t, d)
		require.NotNil(t, d.Profile)
		return d.Profile
	}
	holder, other, released, broken, reader := mk(""), mk(""), mk(""), mk(""), mk("readonly")
	require.NoError(t, q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: "T-1", OrbID: &holder, Title: "持有者", TitleSource: "user", State: "idle", SessionDir: "/s", CreatedAt: 3, UpdatedAt: 3}))
	_, err := q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{OrbID: holder, Now: 7, ID: pid, Screen: "main"})
	require.NoError(t, err)
	require.NoError(t, q.SetOrbDesktopLocal(ctx, db.SetOrbDesktopLocalParams{LocalRev: 2, OrbID: holder, Now: 8, Screen: "main"}))
	code := "invalid_archive"
	require.NoError(t, q.SetOrbDesktopLocal(ctx, db.SetOrbDesktopLocalParams{LocalRev: -1, ProfileError: &code, OrbID: broken, Now: 8, Screen: "main"}))

	p := view(holder)
	assert.Equal(t, apigen.OrbDesktopProfileStatusAttached, p.Status)
	assert.EqualValues(t, 2, p.Revision)
	assert.Equal(t, apigen.BrowserProfileAccessExclusive, p.Mode)

	p = view(other)
	assert.Equal(t, apigen.OrbDesktopProfileStatusInUse, p.Status)
	assert.EqualValues(t, 0, p.Revision, "未装载为 0")
	require.NotNil(t, p.HeldBy)
	assert.Equal(t, holder, p.HeldBy.OrbID)
	assert.EqualValues(t, 7, p.HeldBy.Since)
	assert.Equal(t, []string{"T-1"}, p.HeldBy.ThreadIds)
	require.NotNil(t, p.HeldBy.ThreadTitle)
	assert.Equal(t, "持有者", *p.HeldBy.ThreadTitle)

	assert.Equal(t, apigen.OrbDesktopProfileStatusError, view(broken).Status)
	assert.Equal(t, code, *view(broken).Error)

	p = view(reader)
	assert.Equal(t, apigen.OrbDesktopProfileStatusReadonly, p.Status)
	assert.Equal(t, apigen.BrowserProfileReadonlyReasonRequested, *p.ReadonlyReason)
	assert.Nil(t, p.TakenOverBy)

	// 被接管降级
	title, tid := "接管方", "T-2"
	n, err := q.DemoteOrbDesktopReadonly(ctx, db.DemoteOrbDesktopReadonlyParams{ReadonlyBy: &title, ReadonlyByThreadID: &tid, Now: 9, OrbID: holder, ProfileID: pid, Screen: "main"})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	p = view(holder)
	assert.Equal(t, apigen.OrbDesktopProfileStatusReadonly, p.Status)
	assert.Equal(t, apigen.BrowserProfileAccessReadonly, p.Mode)
	require.NotNil(t, p.TakenOverBy)
	assert.Equal(t, apigen.OrbDesktopTakenOver{At: 9, ThreadID: &tid, ThreadTitle: &title}, *p.TakenOverBy)

	_, err = q.ReleaseBrowserProfileByOrb(ctx, holder)
	require.NoError(t, err)
	assert.Equal(t, apigen.OrbDesktopProfileStatusReleased, view(released).Status)

	// 没有上报：nil；没有行：nil
	o := b.orb(StateReady, 1)
	require.NoError(t, q.UpsertOrbDesktopProfile(ctx, ProfileBinding(o.ID, pid, "", 1)))
	d, err := DesktopView(ctx, q, o.ID)
	require.NoError(t, err)
	assert.Nil(t, d)
	d, err = DesktopView(ctx, q, "orb-none")
	require.NoError(t, err)
	assert.Nil(t, d)
}

// DialDesk：ok 后流上是原始字节；orbd 的拒绝映射为 DeskDialError；应答超时 → timeout；无 link / 旧 orbd。
func TestDialDesk(t *testing.T) {
	old := deskDialTimeout
	deskDialTimeout = 300 * time.Millisecond
	t.Cleanup(func() { deskDialTimeout = old })

	var mode atomic.Value
	mode.Store("ok")
	drv := newFakeDriver()
	drv.features = []string{FeatureDesktop}
	drv.desk = func(st *link.Stream) {
		defer st.Close()
		switch mode.Load().(string) {
		case "ok":
			_, _ = io.WriteString(st, `{"ok":true}`+"\nRFB 003.008\n")
			_, _ = io.Copy(st, st)
		case "unavailable":
			_, _ = io.WriteString(st, `{"ok":false,"code":"display_unavailable","message":"display not ready"}`+"\n")
		case "bare":
			_, _ = io.WriteString(st, `{"ok":false}`+"\n")
		default:
			_, _ = io.Copy(io.Discard, st)
		}
	}
	h := newHarness(t, drv, nil, nil)
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")

	conn, err := h.svc.DialDesk(ctx, orb.ID, "", true)
	require.NoError(t, err)
	assert.False(t, conn.Clipboard, "旧 orbd 未确认时保持原始 RFB")
	banner := make([]byte, 12)
	_, err = io.ReadFull(conn, banner)
	require.NoError(t, err)
	assert.Equal(t, "RFB 003.008\n", string(banner))
	payload := strings.Repeat("rfb;", 1<<16)
	go func() { _, _ = io.WriteString(conn, payload) }()
	echo := make([]byte, len(payload))
	_, err = io.ReadFull(conn, echo)
	require.NoError(t, err)
	assert.Equal(t, payload, string(echo))
	require.NoError(t, conn.Close())

	for m, code := range map[string]string{"unavailable": "display_unavailable", "bare": "failed", "silent": "timeout"} {
		mode.Store(m)
		_, err := h.svc.DialDesk(ctx, orb.ID, "", false)
		var de *DeskDialError
		require.ErrorAs(t, err, &de, m)
		assert.Equal(t, code, de.Code, m)
	}
	_, err = h.svc.DialDesk(ctx, "orb-missing", "", false)
	assert.ErrorIs(t, err, ErrOrbNotReady)

	drv.mu.Lock()
	drv.features = []string{FeatureFS}
	drv.mu.Unlock()
	oldOrb, _ := h.readyOrb(drv, "")
	_, err = h.svc.DialDesk(ctx, oldOrb.ID, "", false)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	assert.ErrorIs(t, h.svc.SendProfileMode(ctx, oldOrb.ID, apigen.LinkCtlProfileModeParams{}), ErrOrbdOutdated)

	// profile.mode 经 ctl 送达
	require.NoError(t, h.svc.SendProfileMode(ctx, orb.ID, apigen.LinkCtlProfileModeParams{ProfileID: "bpf_X", Mode: apigen.BrowserProfileAccessReadonly, Reason: apigen.BrowserProfileReadonlyReasonTakenOver}))
	raw, ok := drv.orbd(orb.ID).call("profile.mode")
	require.True(t, ok)
	var pm apigen.LinkCtlProfileModeParams
	require.NoError(t, json.Unmarshal(raw, &pm))
	assert.Equal(t, "bpf_X", pm.ProfileID)
}

// 迟到的 profile.mode 落地时 orbd 报「只读、dirty=false」：库里同一 Profile 仍是独占绑定时，镜像里的 dirty
// 不被这份报告清掉（否则纠正完成之前的冻结 / 停机保存会因没东西可存被跳过）；库里确是只读时照常写。
func TestDesktopStateLateReadonlyKeepsDirty(t *testing.T) {
	h, drv, _ := newDesktopHarness(t, []string{FeatureDesktop})
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")
	pid := "bpf_01JCZ8M3W4X5Y6Z7A8B9C0D1E2"
	require.NoError(t, h.st.Q.CreateBrowserProfile(ctx, db.CreateBrowserProfileParams{ID: pid, Name: "work", Now: 1}))
	require.NoError(t, h.st.Q.UpsertOrbDesktopProfile(ctx, ProfileBinding(orb.ID, pid, "", 1)))
	ro := apigen.BrowserProfileAccessReadonly
	dirty := func() int64 {
		d, err := h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
		require.NoError(t, err)
		return d.Dirty
	}
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, Dirty: true})
	require.EqualValues(t, 1, dirty())
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, ProfileID: &pid, ProfileMode: &ro})
	assert.EqualValues(t, 1, dirty(), "与库里独占绑定矛盾的只读报告不清 dirty")
	other := "bpf_01JCZ8M3W4X5Y6Z7A8B9C0D1E3"
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, ProfileID: &other, ProfileMode: &ro})
	assert.EqualValues(t, 0, dirty(), "别的 Profile 的报告照常写")

	require.NoError(t, h.st.Q.UpsertOrbDesktopProfile(ctx, ProfileBinding(orb.ID, pid, apigen.BrowserProfileModeReadonly, 2)))
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, Dirty: true})
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, ProfileID: &pid, ProfileMode: &ro})
	assert.EqualValues(t, 0, dirty(), "库里确是只读：照常写")
}

// M25：desktop.state 的 apps / windows 写进镜像列并在视图里读出；nil（旧 orbd 不发）→ NULL，空列表照存；
// 超过上限的截掉；orb 不在 ready 时视图不给出（镜像保留）。
func TestDesktopAppsMirror(t *testing.T) {
	h, drv, _ := newDesktopHarness(t, []string{FeatureDesktop, FeatureDesktopApps})
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")
	view := func() *apigen.OrbDesktop {
		t.Helper()
		cur, err := h.svc.Get(ctx, orb.ID)
		require.NoError(t, err)
		v, err := View(ctx, h.st.Q, cur)
		require.NoError(t, err)
		require.NotNil(t, v.Desktop)
		return v.Desktop
	}
	app := "vscode"
	apps := []apigen.OrbDesktopApp{{ID: "chromium", Name: "Chromium"}, {ID: app, Name: "VS Code", Running: true}}
	wins := []apigen.OrbDesktopWindow{{ID: "4194307", AppID: &app, Title: "main.go", Active: true}, {ID: "8388611", Title: "xterm", Minimized: true}}
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped, Apps: apps, Windows: wins})
	d := view()
	assert.Equal(t, apps, d.Apps)
	assert.Equal(t, wins, d.Windows)

	// 空列表照存（[]），视图里为空
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{Browser: apigen.OrbBrowserStatusStopped, Apps: apps, Windows: []apigen.OrbDesktopWindow{}})
	row, err := h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
	require.NoError(t, err)
	require.NotNil(t, row.Windows)
	assert.Equal(t, "[]", *row.Windows)
	assert.Empty(t, view().Windows)

	// 旧 orbd 不发：NULL
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{Browser: apigen.OrbBrowserStatusStopped})
	row, err = h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
	require.NoError(t, err)
	assert.Nil(t, row.Apps)
	assert.Nil(t, row.Windows)
	d = view()
	assert.Nil(t, d.Apps)
	assert.Nil(t, d.Windows)

	// 超过上限：截到 16 / 32
	many := make([]apigen.OrbDesktopWindow, 40)
	for i := range many {
		many[i] = apigen.OrbDesktopWindow{ID: strconv.Itoa(i + 1), Title: "w"}
	}
	manyApps := slices.Repeat(apps[:1], 20)
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{Browser: apigen.OrbBrowserStatusStopped, Apps: manyApps, Windows: many})
	d = view()
	assert.Len(t, d.Apps, maxDesktopApps)
	assert.Equal(t, many[:maxDesktopWindows], d.Windows)

	// 冻结：视图不给出 control / apps / windows，镜像保留
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{Browser: apigen.OrbBrowserStatusStopped, Apps: apps, Windows: wins,
		Control: &apigen.OrbDesktopControl{State: apigen.OrbDesktopControlStateUser}})
	require.NotNil(t, view().Control)
	require.NoError(t, h.st.Q.SetOrbState(ctx, db.SetOrbStateParams{State: StateFrozen, StateChangedAt: 2, ID: orb.ID}))
	d = view()
	assert.Nil(t, d.Control)
	assert.Nil(t, d.Apps)
	assert.Nil(t, d.Windows)
	row, err = h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "main"})
	require.NoError(t, err)
	assert.NotNil(t, row.Apps)
	assert.NotNil(t, row.Windows)
}

// 竞态：apps / windows 只认 desktop.state。先应用一条带新窗口的通知，再应用一份不含它的较旧 HTTP 回包快照：
// 视图里窗口仍在，而回包里的其余字段照常写入。
func TestDesktopReplyKeepsWindows(t *testing.T) {
	h, drv, _ := newDesktopHarness(t, []string{FeatureDesktop, FeatureDesktopApps})
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")
	app := "vscode"
	fresh := []apigen.OrbDesktopWindow{{ID: "4194307", AppID: &app, Title: "main.go", Active: true}}
	apps := []apigen.OrbDesktopApp{{ID: app, Name: "VS Code", Running: true}}
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped, Apps: apps, Windows: fresh})
	h.svc.ApplyDesktopReply(ctx, orb.ID, "", apigen.LinkCtlDesktopStateParams{
		DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning,
		Apps: []apigen.OrbDesktopApp{{ID: app, Name: "VS Code", Launching: true}}, Windows: []apigen.OrbDesktopWindow{},
	})
	cur, err := h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	v, err := View(ctx, h.st.Q, cur)
	require.NoError(t, err)
	require.NotNil(t, v.Desktop)
	assert.Equal(t, fresh, v.Desktop.Windows)
	assert.Equal(t, apps, v.Desktop.Apps)
	assert.Equal(t, apigen.OrbBrowserStatusRunning, v.Desktop.Browser, "回包的其余字段照常写")

	// 镜像还没有行时，回包照样建行（apps / windows 为 NULL）
	other, _ := h.readyOrb(drv, "")
	h.svc.ApplyDesktopReply(ctx, other.ID, "", apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, Windows: fresh})
	row, err := h.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: other.ID, Screen: "main"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, row.Reported)
	assert.Nil(t, row.Windows)
}
