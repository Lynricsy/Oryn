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
	h.svc.SetDesktopProxyResolver(nil)

	// box 的 orb 不下发。
	box, err := h.svc.Create(ctx, CreateParams{Box: true})
	require.NoError(t, err)
	h.waitState(box.ID, StateReady, 10*time.Second)
	assert.Empty(t, drv.orbd(box.ID).callsOf("desktop.proxy"), "box 不下发")

	// 旧 orbd：hello 不含 browser-proxy，不下发，SendDesktopProxy 回 ErrOrbdOutdated。
	drv.mu.Lock()
	drv.features = []string{FeatureServices, FeaturePortal}
	drv.mu.Unlock()
	oldOrb, _ := h.readyOrb(drv, "")
	assert.Empty(t, drv.orbd(oldOrb.ID).callsOf("desktop.proxy"))
	assert.ErrorIs(t, h.svc.SendDesktopProxy(ctx, oldOrb.ID, want), ErrOrbdOutdated)
}

// 只有普通 orb 下发出口：协调 orb、runner、沙箱、助手的电脑与 box 都不下发。
func TestHelloDesktopProxyEligible(t *testing.T) {
	l := &orbLink{hello: apigen.LinkCtlHelloParams{Features: []string{FeatureBrowserProxy}}}
	assert.True(t, desktopProxyEligible(db.Orb{}, l))
	for name, o := range map[string]db.Orb{
		"coordinator": {Coordinator: true},
		"computer":    {Computer: 1},
		"box":         {Box: 1},
		"runner":      {Kind: KindRunner},
		"sandbox":     {SandboxNetwork: new("none")},
	} {
		assert.False(t, desktopProxyEligible(o, l), name)
	}
	assert.False(t, desktopProxyEligible(db.Orb{}, &orbLink{runner: true, hello: l.hello}))
	assert.False(t, desktopProxyEligible(db.Orb{}, &orbLink{sandbox: true, hello: l.hello}))
	assert.False(t, desktopProxyEligible(db.Orb{}, &orbLink{hello: apigen.LinkCtlHelloParams{Features: []string{FeatureDesktop}}}))
}
