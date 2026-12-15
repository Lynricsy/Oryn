package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 桌面 App 本机 Agent 端到端：桌面设备令牌取得绑定的 runner → 吊销该设备 → 它的 runner 随之删除（令牌失效、不再列出）。
func TestE2EDeviceRunnerRevoke(t *testing.T) {
	cfg := config.DefaultOrynd()
	cfg.DataDir = t.TempDir()
	cfg.PublicURL = "http://localhost"
	ctx := context.Background()
	srv, err := New(ctx, cfg)
	require.NoError(t, err)
	hs := serve(t, srv.Handler, "")
	t.Cleanup(func() { hs.Close(); srv.Close() })

	dev, devTok, err := auth.CreateDevice(ctx, srv.Store, "laptop", "desktop", "linux")
	require.NoError(t, err)
	_, cliTok, err := auth.CreateDevice(ctx, srv.Store, "cli", "cli", "")
	require.NoError(t, err)

	do := func(method, path, tok string, out any) int {
		t.Helper()
		req, err := http.NewRequest(method, hs.URL+path, strings.NewReader(""))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		if out != nil && resp.StatusCode < 300 {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
		}
		return resp.StatusCode
	}
	listed := func() []apigen.Runner {
		t.Helper()
		var list apigen.RunnerList
		require.Equal(t, http.StatusOK, do("GET", "/api/v1/runners", cliTok, &list))
		return list.Runners
	}

	var created apigen.RunnerCreated
	require.Equal(t, http.StatusOK, do("POST", "/api/v1/devices/self/runner", devTok, &created))
	require.NotNil(t, created.Runner.DeviceID)
	assert.Equal(t, dev.ID, *created.Runner.DeviceID)
	// cli 设备不能托管本机 runner
	assert.Equal(t, http.StatusForbidden, do("POST", "/api/v1/devices/self/runner", cliTok, nil))
	require.Len(t, listed(), 1)

	require.Equal(t, http.StatusNoContent, do("DELETE", "/api/v1/devices/"+dev.ID, devTok, nil))
	require.Eventually(t, func() bool { return len(listed()) == 0 }, 5*time.Second, 20*time.Millisecond, "吊销设备后它的 runner 仍在列表里")

	req, err := http.NewRequest("GET", hs.URL+"/orb/v1/whoami", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
}
