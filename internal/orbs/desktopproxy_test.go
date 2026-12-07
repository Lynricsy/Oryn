package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M36 S3：hello 之后、prepared 放行 setup 之前同步下发 desktop.proxy；orbd 不支持（hello 不含 browser-proxy）时不发。
func TestHelloDesktopProxy(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	drv.features = []string{FeatureServices, FeaturePortal, FeatureBrowserProxy}
	h := newHarness(t, drv, nil, nil)

	// resolver 为 nil：下发直连，且在 setup.run 之前（portal.configure 之后）。
	orb, _ := h.readyOrb(drv, "")
	o := drv.orbd(orb.ID)
	methods := o.methods()
	require.GreaterOrEqual(t, len(methods), 3)
	assert.Equal(t, []string{"portal.configure", "desktop.proxy", "setup.run"}, methods[:3], "desktop.proxy 在 prepared 关闭之前发出")
	calls := o.callsOf("desktop.proxy")
	require.Len(t, calls, 1)
	var p apigen.LinkCtlDesktopProxyParams
	require.NoError(t, json.Unmarshal(calls[0], &p))
	assert.Equal(t, apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault}, p)

	// SendDesktopProxy 经同一条 link 发出。
	want := apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceOverride}
	require.NoError(t, h.svc.SendDesktopProxy(ctx, orb.ID, want))
	calls = o.callsOf("desktop.proxy")
	require.Len(t, calls, 2)
	require.NoError(t, json.Unmarshal(calls[1], &p))
	assert.Equal(t, want, p)
	assert.ErrorIs(t, h.svc.SendDesktopProxy(ctx, "orb-missing", want), ErrOrbNotReady)

	// link 的来源 IP（直连出口时区的依据）：测试里 orbd 经本机连入。
	ip, ok := h.svc.LinkRemoteIP(orb.ID)
	require.True(t, ok)
	assert.True(t, ip.IsLoopback(), "remote %v", ip)
	_, ok = h.svc.LinkRemoteIP("orb-missing")
	assert.False(t, ok)

	// resolver 的结果原样下发；重连后再发一次。
	var resolved atomic.Int32
	h.svc.SetDesktopProxyResolver(func(_ context.Context, orbID string) (apigen.LinkCtlDesktopProxyParams, error) {
		resolved.Add(1)
		return apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeProxy, ProxyName: new("home"), Source: apigen.OrbDesktopProxySourceProfile}, nil
	})
	o.disconnect()
	require.NoError(t, o.connect())
	require.Eventually(t, func() bool { return len(o.callsOf("desktop.proxy")) == 3 }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, json.Unmarshal(o.callsOf("desktop.proxy")[2], &p))
	assert.Equal(t, apigen.LinkCtlDesktopProxyModeProxy, p.Mode)
	require.NotNil(t, p.ProxyName)
	assert.Equal(t, "home", *p.ProxyName)
	assert.Equal(t, apigen.OrbDesktopProxySourceProfile, p.Source)
	assert.EqualValues(t, 1, resolved.Load())

	// resolver 出错：不下发（转发器保持 unconfigured，失败关闭），orb 照常进入 ready。
	h.svc.SetDesktopProxyResolver(func(context.Context, string) (apigen.LinkCtlDesktopProxyParams, error) {
		return apigen.LinkCtlDesktopProxyParams{}, errors.New("boom")
	})
	failOrb, _ := h.readyOrb(drv, "")
	assert.Empty(t, drv.orbd(failOrb.ID).callsOf("desktop.proxy"))

	// box 的 orb（以及助手的电脑）也跑转发器：同样问 resolver（由它固定为直连并带上时区），结果原样下发。
	resolved.Store(0)
	boxParams := apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault, Timezone: new("Asia/Tokyo")}
	h.svc.SetDesktopProxyResolver(func(context.Context, string) (apigen.LinkCtlDesktopProxyParams, error) {
		resolved.Add(1)
		return boxParams, nil
	})
	box, err := h.svc.Create(ctx, CreateParams{Box: true})
	require.NoError(t, err)
	h.waitState(box.ID, StateReady, 10*time.Second)
	boxCalls := drv.orbd(box.ID).callsOf("desktop.proxy")
	require.Len(t, boxCalls, 1, "box 下发一次")
	p = apigen.LinkCtlDesktopProxyParams{}
	require.NoError(t, json.Unmarshal(boxCalls[0], &p))
	assert.Equal(t, boxParams, p)
	assert.EqualValues(t, 1, resolved.Load(), "box 也问 resolver")
	h.svc.SetDesktopProxyResolver(nil)

	// 旧 orbd：hello 不含 browser-proxy，不下发，SendDesktopProxy 回 ErrOrbdOutdated。
	drv.mu.Lock()
	drv.features = []string{FeatureServices, FeaturePortal}
	drv.mu.Unlock()
	oldOrb, _ := h.readyOrb(drv, "")
	assert.Empty(t, drv.orbd(oldOrb.ID).callsOf("desktop.proxy"))
	assert.ErrorIs(t, h.svc.SendDesktopProxy(ctx, oldOrb.ID, want), ErrOrbdOutdated)
}

// 下发出口的 link：协调 orb、runner、沙箱不下发（不跑转发器）；助手的电脑与 box 下发（固定直连），只有普通 orb 能选出口。
func TestHelloDesktopProxyEligible(t *testing.T) {
	l := &orbLink{hello: apigen.LinkCtlHelloParams{Features: []string{FeatureBrowserProxy}}}
	assert.True(t, desktopProxyEligible(db.Orb{}, l))
	assert.True(t, DesktopProxyKind(db.Orb{}))
	for name, o := range map[string]db.Orb{
		"coordinator": {Coordinator: true},
		"runner":      {Kind: KindRunner},
		"sandbox":     {SandboxNetwork: new("none")},
	} {
		assert.False(t, desktopProxyEligible(o, l), name)
		assert.False(t, DesktopProxyKind(o), name)
	}
	for name, o := range map[string]db.Orb{"computer": {Computer: 1}, "box": {Box: 1}} {
		assert.True(t, desktopProxyEligible(o, l), name)
		assert.False(t, DesktopProxyKind(o), name)
	}
	assert.False(t, desktopProxyEligible(db.Orb{}, &orbLink{runner: true, hello: l.hello}))
	assert.False(t, desktopProxyEligible(db.Orb{}, &orbLink{sandbox: true, hello: l.hello}))
	assert.False(t, desktopProxyEligible(db.Orb{}, &orbLink{hello: apigen.LinkCtlHelloParams{Features: []string{FeatureDesktop}}}))
}

// M36 S5：OrbDesktop.proxy——有效出口按「临时覆盖 > Profile 绑定 > 直连」；desktop.state.proxy 只在 hello 含
// browser-proxy 时写进 proxy_state（据此 supported）；applied 比较 orbd 上报的 (mode, name) 与有效出口；error 原样带出。
func TestDesktopProxyView(t *testing.T) {
	ctx := context.Background()
	h, drv, _ := newDesktopHarness(t, []string{FeatureDesktop, FeatureBrowserProxy})
	orb, _ := h.readyOrb(drv, "")
	q := h.st.Q
	const bpx, bpf = "bpx_01JCZ8M3W4X5Y6Z7A8B9C0D1E2", "bpf_01JCZ8M3W4X5Y6Z7A8B9C0D1E2"
	require.NoError(t, q.CreateBrowserProxy(ctx, db.CreateBrowserProxyParams{ID: bpx, Name: "home", Scheme: "http", Host: "p.example", Port: 3128, Now: 1}))
	require.NoError(t, q.CreateBrowserProfile(ctx, db.CreateBrowserProfileParams{ID: bpf, Name: "work", Now: 1}))
	_, err := h.st.DB.ExecContext(ctx, "UPDATE browser_profiles SET proxy_id = ? WHERE id = ?", bpx, bpf)
	require.NoError(t, err)
	require.NoError(t, q.UpsertOrbDesktopProfile(ctx, ProfileBinding(orb.ID, bpf, "", 1)))

	view := func() *apigen.OrbDesktopProxy {
		t.Helper()
		d, err := DesktopView(ctx, q, orb.ID)
		require.NoError(t, err)
		require.NotNil(t, d)
		require.NotNil(t, d.Proxy)
		return d.Proxy
	}
	report := func(st apigen.OrbDesktopProxyState) {
		h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped, Proxy: &st})
	}
	name, profileSrc := "home", apigen.OrbDesktopProxySourceProfile
	report(apigen.OrbDesktopProxyState{
		Mode: apigen.OrbDesktopProxyModeProxy, ProxyName: &name, Source: &profileSrc,
		Error: &apigen.OrbDesktopProxyError{Code: "proxy_auth_failed", Message: "rejected", At: 5},
	})
	v := view()
	assert.Equal(t, apigen.OrbDesktopProxyChoiceFollow, v.Choice)
	assert.Nil(t, v.ProxyID)
	assert.Equal(t, apigen.LinkCtlDesktopProxyModeProxy, v.Effective.Mode)
	assert.Equal(t, apigen.OrbDesktopProxySourceProfile, v.Effective.Source)
	assert.Equal(t, bpx, *v.Effective.ProxyID)
	assert.Equal(t, "home", *v.Effective.ProxyName)
	assert.True(t, v.Supported)
	assert.True(t, v.Applied)
	require.NotNil(t, v.Error)
	assert.Equal(t, "proxy_auth_failed", v.Error.Code)

	// 临时覆盖为直连：orbd 还没确认前 applied=false。
	direct := ""
	require.NoError(t, q.SetOrbDesktopProxyOverride(ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: orb.ID, ProxyOverride: &direct, Now: 2, Screen: "main"}))
	v = view()
	assert.Equal(t, apigen.OrbDesktopProxyChoiceDirect, v.Choice)
	assert.Equal(t, apigen.LinkCtlDesktopProxyModeDirect, v.Effective.Mode)
	assert.Equal(t, apigen.OrbDesktopProxySourceOverride, v.Effective.Source)
	assert.Nil(t, v.Effective.ProxyName)
	assert.False(t, v.Applied)
	report(apigen.OrbDesktopProxyState{Mode: apigen.OrbDesktopProxyModeDirect})
	assert.True(t, view().Applied)
	assert.Nil(t, view().Error)

	// 覆盖为指定代理
	id := bpx
	require.NoError(t, q.SetOrbDesktopProxyOverride(ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: orb.ID, ProxyOverride: &id, Now: 3, Screen: "main"}))
	v = view()
	assert.Equal(t, apigen.OrbDesktopProxyChoiceProxy, v.Choice)
	assert.Equal(t, bpx, *v.ProxyID)
	assert.Equal(t, apigen.OrbDesktopProxySourceOverride, v.Effective.Source)

	// 旧镜像（hello 不含 browser-proxy）：上报的转发器状态不记，supported=false。
	drv.mu.Lock()
	drv.features = []string{FeatureDesktop}
	drv.mu.Unlock()
	old, _ := h.readyOrb(drv, "")
	h.svc.ApplyDesktopState(ctx, old.ID, apigen.LinkCtlDesktopStateParams{
		DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped, Proxy: &apigen.OrbDesktopProxyState{Mode: apigen.OrbDesktopProxyModeUnconfigured},
	})
	d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: old.ID, Screen: "main"})
	require.NoError(t, err)
	assert.Nil(t, d.ProxyState)
	dv, err := DesktopView(ctx, q, old.ID)
	require.NoError(t, err)
	require.NotNil(t, dv.Proxy)
	assert.False(t, dv.Proxy.Supported)
	assert.Equal(t, apigen.LinkCtlDesktopProxyModeDirect, dv.Proxy.Effective.Mode)
}
