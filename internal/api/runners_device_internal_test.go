package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/runnerdist"
	"github.com/Lynricsy/Oryn/internal/version"
)

// ensureAs 以给定主体调 POST /api/v1/devices/self/runner（runnerEnv 的路由不带鉴权中间件，主体直接注入）。
func (e *runnerEnv) ensureAs(p auth.Principal) (int, []byte) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/self/runner", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), p))
	rec := httptest.NewRecorder()
	NewRouter(e.s).ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestEnsureDeviceRunnerAPI(t *testing.T) {
	e := newRunnerEnv(t)
	ctx := context.Background()
	desk, _, err := auth.CreateDevice(ctx, e.st, "Work Laptop", "desktop", "linux")
	require.NoError(t, err)
	cli, _, err := auth.CreateDevice(ctx, e.st, "cli", "cli", "")
	require.NoError(t, err)

	code, body := e.ensureAs(auth.Principal{Kind: auth.KindDevice, ID: desk.ID})
	require.Equal(t, http.StatusOK, code, string(body))
	var first apigen.RunnerCreated
	require.NoError(t, json.Unmarshal(body, &first))
	assert.Equal(t, "work-laptop", first.Runner.Name)
	require.NotNil(t, first.Runner.DeviceID)
	assert.Equal(t, desk.ID, *first.Runner.DeviceID)
	assert.NotEmpty(t, first.Token)

	// 再调一次：同一台 runner，新令牌
	code, body = e.ensureAs(auth.Principal{Kind: auth.KindDevice, ID: desk.ID})
	require.Equal(t, http.StatusOK, code, string(body))
	var second apigen.RunnerCreated
	require.NoError(t, json.Unmarshal(body, &second))
	assert.Equal(t, first.Runner.ID, second.Runner.ID)
	assert.NotEqual(t, first.Token, second.Token)

	// 网页会话（含桌面 App 换来的会话）、cli 设备 → 403
	for _, p := range []auth.Principal{
		{Kind: auth.KindWeb, ID: "ws_1"},
		{Kind: auth.KindWeb, ID: "ws_2", DeviceID: desk.ID},
		{Kind: auth.KindDevice, ID: cli.ID},
	} {
		code, body = e.ensureAs(p)
		assert.Equal(t, http.StatusForbidden, code, string(body))
		assert.Contains(t, string(body), `"forbidden"`)
	}
	list, err := e.svc.ListRunners(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestRunnerDistAPI(t *testing.T) {
	e := newRunnerEnv(t)
	bin := []byte("\x7fELF fake orbd")
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(bin)
	require.NoError(t, zw.Close())
	sum := sha256.Sum256(bin)
	wantSum := hex.EncodeToString(sum[:])

	// 没有内嵌任何平台：空数组
	code, body := e.do(http.MethodGet, "/api/v1/runner-dist", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	assert.JSONEq(t, `{"version":"`+version.Version+`","platforms":[]}`, string(body))

	e.s.RunnerDist = runnerdist.FromFS(fstest.MapFS{"orbd-linux-x64.gz": {Data: gz.Bytes()}})
	code, body = e.do(http.MethodGet, "/api/v1/runner-dist", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var dist apigen.RunnerDist
	require.NoError(t, json.Unmarshal(body, &dist))
	assert.Equal(t, []apigen.RunnerDistPlatform{{Platform: "linux-x64", Sha256: wantSum, Size: int64(len(bin))}}, dist.Platforms)

	res, err := http.Get(e.srv.URL + "/api/v1/runner-dist/linux-x64")
	require.NoError(t, err)
	got, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, bin, got)
	assert.Equal(t, wantSum, res.Header.Get("X-Oryn-Sha256"))
	assert.Equal(t, "application/octet-stream", res.Header.Get("Content-Type"))

	code, body = e.do(http.MethodGet, "/api/v1/runner-dist/windows-x64", nil)
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, string(body), `"not_found"`)
}
