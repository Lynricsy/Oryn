package orbs

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M45：desk 流头带屏（main 省略）；旧 orbd 上的非 main 屏 → ErrOrbdOutdated。
func TestDialDeskScreen(t *testing.T) {
	screens := make(chan string, 4)
	drv := newFakeDriver()
	drv.features = []string{FeatureDesktop, FeatureDesktopScreens}
	drv.desk = func(st *link.Stream) {
		defer st.Close()
		screens <- st.Header.Screen
		_, _ = io.WriteString(st, `{"ok":true}`+"\n")
		_, _ = io.Copy(io.Discard, st)
	}
	h := newHarness(t, drv, nil, nil)
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")

	for _, c := range []struct{ arg, want string }{{"", ""}, {MainScreen, ""}, {"bot1", "bot1"}} {
		conn, err := h.svc.DialDesk(ctx, orb.ID, c.arg, false)
		require.NoError(t, err, c.arg)
		assert.Equal(t, c.want, <-screens, c.arg)
		_ = conn.Close()
	}

	drv.mu.Lock()
	drv.features = []string{FeatureDesktop}
	drv.mu.Unlock()
	oldOrb, _ := h.readyOrb(drv, "")
	_, err := h.svc.DialDesk(ctx, oldOrb.ID, "bot1", false)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	assert.ErrorIs(t, h.svc.SendProfileMode(ctx, oldOrb.ID, apigen.LinkCtlProfileModeParams{Screen: new("bot1")}), ErrOrbdOutdated)
	conn, err := h.svc.DialDesk(ctx, oldOrb.ID, "", false)
	require.NoError(t, err, "旧 orbd 的 main 照旧")
	_ = conn.Close()
}

// desktop.state 的 screens[]：每块屏写镜像与 state / lastActiveAt；上报里消失的非 main 屏标 parked（不删行，绑定与租约保留）；
// Orb.screens 只在有上报过的非 main 屏时给出；旧 orbd 发来的 screens[] 不认。
func TestApplyDesktopScreens(t *testing.T) {
	h, drv, hooks := newDesktopHarness(t, []string{FeatureDesktop, FeatureDesktopScreens})
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")
	q := h.st.Q

	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning})
	v, err := View(ctx, q, screenOrb(t, h, orb.ID))
	require.NoError(t, err)
	assert.Nil(t, v.Screens, "只有 main：不给 screens")

	app := "vscode"
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning,
		Screens: []apigen.LinkDesktopScreen{
			{ID: MainScreen, Display: ":1", State: apigen.LinkDesktopScreenStateReady, DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, LastActiveAt: 100},
			{ID: "bot1", Display: ":2", State: apigen.LinkDesktopScreenStateReady, DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped, LastActiveAt: 200,
				Windows: []apigen.OrbDesktopWindow{{ID: "7", AppID: &app, Title: "x"}}},
			{ID: "BAD", State: apigen.LinkDesktopScreenStateReady, Browser: apigen.OrbBrowserStatusStopped},
		}})
	d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "bot1"})
	require.NoError(t, err)
	assert.Equal(t, "ready", d.State)
	require.NotNil(t, d.LastActiveAt)
	assert.EqualValues(t, 200, *d.LastActiveAt)
	m, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: MainScreen})
	require.NoError(t, err)
	require.NotNil(t, m.LastActiveAt)
	assert.EqualValues(t, 100, *m.LastActiveAt)
	_, err = q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "BAD"})
	assert.Error(t, err, "非法屏 id 不写")

	v, err = View(ctx, q, screenOrb(t, h, orb.ID))
	require.NoError(t, err)
	require.Len(t, v.Screens, 2)
	assert.Equal(t, MainScreen, v.Screens[0].ID)
	assert.Equal(t, v.Desktop, v.Screens[0].Desktop)
	assert.Equal(t, "bot1", v.Screens[1].ID)
	assert.Equal(t, apigen.OrbScreenStateReady, v.Screens[1].State)
	require.NotNil(t, v.Screens[1].Desktop)
	assert.Equal(t, apigen.OrbBrowserStatusStopped, v.Screens[1].Desktop.Browser)
	require.Len(t, v.Screens[1].Desktop.Windows, 1)

	// bot1 从上报里消失 → parked，行保留
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning})
	d, err = q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "bot1"})
	require.NoError(t, err)
	assert.Equal(t, "parked", d.State)

	// 回包写到请求的那块屏，钩子收到屏
	h.svc.ApplyDesktopReply(ctx, orb.ID, "bot1", apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning})
	d, err = q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orb.ID, Screen: "bot1"})
	require.NoError(t, err)
	assert.Equal(t, string(apigen.OrbBrowserStatusRunning), d.Browser)
	assert.NotEmpty(t, hooks.reports())
}

// 旧 orbd（hello 不含 desktop-screens）发来的 screens[] 不写镜像。
func TestApplyDesktopScreensOldOrbd(t *testing.T) {
	h, drv, _ := newDesktopHarness(t, []string{FeatureDesktop})
	ctx := context.Background()
	orb, _ := h.readyOrb(drv, "")
	h.svc.ApplyDesktopState(ctx, orb.ID, apigen.LinkCtlDesktopStateParams{DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning,
		Screens: []apigen.LinkDesktopScreen{{ID: "bot1", State: apigen.LinkDesktopScreenStateReady, Browser: apigen.OrbBrowserStatusStopped}}})
	rows, err := h.st.Q.ListOrbDesktops(ctx, orb.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, MainScreen, rows[0].Screen)
}

func screenOrb(t *testing.T, h *harness, id string) db.Orb {
	t.Helper()
	o, err := h.svc.Get(context.Background(), id)
	require.NoError(t, err)
	return o
}
