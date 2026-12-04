package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M45：/orbs/{id}/desktop/* 的 screen 查询参数。旧 orbd（hello 不含 desktop-screens）上的非 main 屏 → 409 orbd_outdated，
// 格式不对 → 400；main（显式或缺省）照旧。
func TestDesktopScreensAPIOldOrbd(t *testing.T) {
	e := newDeskAppsEnv(t)
	orb, _ := e.readyOrb("fs", orbs.FeatureDesktop, orbs.FeatureDesktopApps)
	base := "/api/v1/orbs/" + orb + "/desktop/"
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "windows/1/close?screen=bot1"}, {http.MethodPost, "apps/vscode/launch?screen=bot1"},
		{http.MethodGet, "apps/vscode/icon?screen=bot1"}, {http.MethodPost, "browser/stop?screen=bot1"},
		{http.MethodPost, "profile/save?screen=bot1"},
	} {
		res, body := e.do(c.method, base+c.path)
		assert.Equal(t, http.StatusConflict, res.StatusCode, c.path)
		assert.Equal(t, "orbd_outdated", errCode(t, body), c.path)
	}
	res, body := e.do(http.MethodPost, base+"windows/1/close?screen=Bad!")
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)
	assert.Equal(t, "invalid_request", errCode(t, body))
	for _, q := range []string{"", "?screen=main"} {
		res, body := e.do(http.MethodPost, base+"windows/1/minimize"+q)
		assert.Equal(t, http.StatusOK, res.StatusCode, q+" "+string(body))
	}
}

// 新 orbd：desktop.state 的 screens[] 写进镜像，Orb.screens 给出每块屏；非 main 屏的窗口操作经 ?screen= 转给 orbd。
func TestDesktopScreensAPI(t *testing.T) {
	e := newDeskAppsEnv(t)
	orb, ctl := e.readyOrb("fs", orbs.FeatureDesktop, orbs.FeatureDesktopApps, orbs.FeatureDesktopScreens)
	app := "vscode"
	wins := []apigen.OrbDesktopWindow{{ID: "1", AppID: &app, Title: "bot1.go", Active: true}}
	require.NoError(t, ctl.Notify("desktop.state", apigen.LinkCtlDesktopStateParams{
		DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped,
		Screens: []apigen.LinkDesktopScreen{
			{ID: "main", Display: ":1", State: apigen.LinkDesktopScreenStateReady, DisplayReady: true, Browser: apigen.OrbBrowserStatusStopped, LastActiveAt: 1},
			{ID: "bot1", Display: ":2", State: apigen.LinkDesktopScreenStateReady, DisplayReady: true, Browser: apigen.OrbBrowserStatusRunning, LastActiveAt: 2, Windows: wins},
		},
	}))
	require.Eventually(t, func() bool {
		d, err := e.st.Q.GetOrbDesktop(context.Background(), db.GetOrbDesktopParams{OrbID: orb, Screen: "bot1"})
		return err == nil && d.Windows != nil
	}, 5*time.Second, 10*time.Millisecond)

	res, body := e.do(http.MethodPost, "/api/v1/orbs/"+orb+"/desktop/windows/1/minimize?screen=bot1")
	require.Equal(t, http.StatusOK, res.StatusCode, string(body))
	var o apigen.Orb
	require.NoError(t, json.Unmarshal(body, &o))
	require.Len(t, o.Screens, 2)
	assert.Equal(t, "main", o.Screens[0].ID)
	assert.Equal(t, "bot1", o.Screens[1].ID)
	assert.Equal(t, apigen.OrbScreenStateReady, o.Screens[1].State)
	require.NotNil(t, o.Screens[1].Desktop)
	assert.Equal(t, wins, o.Screens[1].Desktop.Windows, "窗口列表只认通知")
	require.NotNil(t, o.Desktop)
	assert.Nil(t, o.Desktop.Windows, "main 的镜像不受 bot1 影响")
}
