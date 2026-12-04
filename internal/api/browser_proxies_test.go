package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/browserproxy"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

// M36：出口代理接口的往返；响应里绝不出现凭据，删除被引用的代理回 ProxyInUseConflict。
func TestBrowserProxiesAPI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{5}, 32))
	require.NoError(t, err)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = "https://oryn.test", dir
	bp, err := browserproxy.New(browserproxy.Config{Box: box, Settings: cfg.BrowserProxy}, st, nil)
	require.NoError(t, err)
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.BrowserProxies = &api.BrowserProxiesDeps{Service: bp}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(srv.Close)
	_, dev, err := auth.CreateDevice(ctx, st, "t", "cli", "")
	require.NoError(t, err)
	do := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		req.Header.Set("Authorization", "Bearer "+dev)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		assert.NotContains(t, string(raw), "hunter2-secret", "%s %s 的响应里出现凭据", method, path)
		return resp.StatusCode, raw
	}

	code, raw := do("POST", "/api/v1/browser-proxies", apigen.BrowserProxyCreate{Name: "家里", URL: "socks5h://bob:hunter2-secret@10.0.0.2:1080"})
	require.Equal(t, 201, code, string(raw))
	var p apigen.BrowserProxy
	require.NoError(t, json.Unmarshal(raw, &p))
	assert.Equal(t, "socks5h://10.0.0.2:1080", p.URL)
	assert.True(t, p.HasCredentials)
	assert.NotContains(t, string(raw), "bob")

	code, raw = do("POST", "/api/v1/browser-proxies", apigen.BrowserProxyCreate{Name: "x", URL: "socks5://bob:hunter2-secret@h:1080"})
	assert.Equal(t, 400, code)
	assert.Equal(t, "invalid_request", codeOf(raw))
	code, raw = do("POST", "/api/v1/browser-proxies", apigen.BrowserProxyCreate{Name: "家里", URL: "http://h:1"})
	assert.Equal(t, 409, code)
	assert.Equal(t, "proxy_name_taken", codeOf(raw))

	code, raw = do("PATCH", "/api/v1/browser-proxies/"+p.ID, apigen.BrowserProxyPatch{URL: new("https://proxy.test:8443")})
	require.Equal(t, 200, code, string(raw))
	require.NoError(t, json.Unmarshal(raw, &p))
	assert.Equal(t, "https://proxy.test:8443", p.URL)
	assert.True(t, p.HasCredentials, "不带 userinfo 时保留凭据")

	code, raw = do("GET", "/api/v1/browser-proxies", nil)
	require.Equal(t, 200, code)
	var list apigen.BrowserProxyList
	require.NoError(t, json.Unmarshal(raw, &list))
	require.Len(t, list.Proxies, 1)

	missing := ids.BrowserProxy()
	code, raw = do("POST", "/api/v1/browser-proxies/"+missing+"/test", nil)
	assert.Equal(t, 404, code)
	assert.Equal(t, "proxy_not_found", codeOf(raw))

	// 被 Profile 绑定：409 ProxyInUseConflict
	_, err = st.DB.ExecContext(ctx, "INSERT INTO browser_profiles (id, name, proxy_id, created_at, updated_at) VALUES (?, '工作', ?, 1, 1)", ids.BrowserProfile(), p.ID)
	require.NoError(t, err)
	code, raw = do("DELETE", "/api/v1/browser-proxies/"+p.ID, nil)
	require.Equal(t, 409, code, string(raw))
	var conflict apigen.ProxyInUseConflict
	require.NoError(t, json.Unmarshal(raw, &conflict))
	assert.Equal(t, apigen.ProxyInUseConflictCodeProxyInUse, conflict.Code)
	require.Len(t, conflict.Profiles, 1)
	assert.Equal(t, "工作", conflict.Profiles[0].Name)
	assert.NotNil(t, conflict.Orbs)

	_, err = st.DB.ExecContext(ctx, "UPDATE browser_profiles SET proxy_id = NULL")
	require.NoError(t, err)
	code, _ = do("DELETE", "/api/v1/browser-proxies/"+p.ID, nil)
	assert.Equal(t, 204, code)
	code, raw = do("DELETE", "/api/v1/browser-proxies/"+p.ID, nil)
	assert.Equal(t, 404, code)
	assert.Equal(t, "proxy_not_found", codeOf(raw))
}
