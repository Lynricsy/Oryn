package portal

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/auth"
)

// accessToken 签发一个三种作用域齐全、不限项目的访问令牌（M38）。
func (e *env) accessToken() string {
	e.t.Helper()
	svc, err := auth.NewService(e.st, e.t.TempDir(), "https://oryn.test")
	require.NoError(e.t, err)
	_, tok, err := svc.CreateAccessToken(e.ctx, auth.AccessTokenInput{Name: "ci",
		Scopes: auth.ScopeThreadsWrite | auth.ScopeThreadsMetaRead | auth.ScopeThreadsContentsRead, ExpiresIn: auth.AccessTokenDefaultTTL})
	require.NoError(e.t, err)
	return tok
}

// M38：portal 主机上带 `Bearer oat_…` 一律 403 token_not_allowed，不当作应用的 Authorization 透传：
// 有所有者 Cookie、portal 公开中、WebSocket 与步骤 E 都一样；上游应用收不到请求。主站握手 B 遇令牌主体同样 403。
func TestPortalAccessTokenForbidden(t *testing.T) {
	e := newEnv(t)
	tok := e.accessToken()
	bearer := "Bearer " + tok

	resp := e.get(portA, "/echo", "Authorization", bearer, "Accept", "application/json")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Equal(t, "token_not_allowed", errCode(t, resp))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))

	resp = e.get(portA, "/echo", "Authorization", bearer, "Accept", "text/html")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "导航请求同样 403，不跳去登录")

	cookie := e.login(portA)
	resp = e.get(portA, "/echo", "Authorization", bearer, "Cookie", CookieName+"="+cookie, "Accept", "application/json")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "带所有者 Cookie 也不透传令牌")

	_, err := e.svc.SetShare(e.ctx, e.orbID, portA, time.Hour)
	require.NoError(t, err)
	resp = e.get(portA, "/echo", "Authorization", bearer, "Accept", "application/json")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "公开中的 portal 也不透传令牌")

	_, wsResp, err := e.dialWS(portA, http.Header{"Authorization": {bearer}})
	require.Error(t, err)
	require.NotNil(t, wsResp)
	assert.Equal(t, http.StatusForbidden, wsResp.StatusCode)

	resp = e.get(portA, "/__oryn/login?next=%2Fecho", "Authorization", bearer)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "步骤 E")

	calls, touches, _ := e.orbs.snapshot()
	assert.Zero(t, touches, "上游应用收不到带令牌的请求")
	assert.Empty(t, calls)

	// 同一个 portal 上，应用自己的 Bearer 仍原样透传
	ec := readEcho(t, e.get(portA, "/echo", "Authorization", "Bearer app-token"))
	assert.Equal(t, "Bearer app-token", ec.Header.Get("Authorization"))

	req := httptestReq("https://oryn.test/portal/auth?t=" + e.code + "&p=3000")
	req.Header.Set("Authorization", bearer)
	rr := serve(e.svc.AuthHandler(), req)
	assert.Equal(t, http.StatusForbidden, rr.Code, "令牌主体不能换 portal 码")
}
