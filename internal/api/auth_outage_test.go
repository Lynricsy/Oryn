package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 读不到凭据记录时既不放行、也不说成凭据无效：App 换取会话收到 401 会删除配对，必须只在令牌确实无效时才给。
func TestAuthReadFailureIsNotUnauthorized(t *testing.T) {
	e := newGateEnv(t)
	ctx := context.Background()
	dev, tok, err := auth.CreateDevice(ctx, e.st, "phone", "mobile", "")
	require.NoError(t, err)

	// 没装线程服务：通过鉴权之后是 501
	const external = "/api/v1/external/threads/T-00000000-0000-7000-8000-000000000000"

	for _, tc := range []struct {
		name, table, method, path string
		cred                      h2Cred
		ok                        int
	}{
		{"设备令牌", "devices", "POST", "/api/v1/auth/app-session", bearer(tok), http.StatusOK},
		{"访问令牌", "access_tokens", "GET", external, bearer(e.token), http.StatusNotImplemented},
		{"网页会话", "web_sessions", "GET", "/api/v1/me", web(e.webSession()), http.StatusOK},
		// 没装仓库服务：通过鉴权后是 503「没有可用的 git」，与鉴权失败靠正文区分
		{"git", "devices", "GET", "/git/prj_01HZZZZZZZZZZZZZZZZZZZZZZZ.git/info/refs", bearer(tok), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := storetest.Break(t, e.st, tc.table)
			r := e.do(tc.method, tc.path, tc.cred, nil)
			restore()
			assert.Equal(t, http.StatusServiceUnavailable, r.status, string(r.body))
			assert.NotEmpty(t, r.header.Get("Retry-After"))
			assert.Empty(t, r.header.Get("WWW-Authenticate"))

			r = e.do(tc.method, tc.path, tc.cred, nil)
			assert.Equal(t, tc.ok, r.status, string(r.body))
			assert.Empty(t, r.header.Get("Retry-After"))
		})
	}

	// 确实吊销的仍是 401
	require.NoError(t, e.svc.RevokeDevice(ctx, dev.ID))
	r := e.do("POST", "/api/v1/auth/app-session", bearer(tok), nil)
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, "unauthorized", r.code(t))
	require.NoError(t, e.svc.RevokeAccessToken(ctx, e.tokenID, "test"))
	assert.Equal(t, http.StatusUnauthorized, e.do("GET", external, bearer(e.token), nil).status)
}
