package mcpauth

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegisterDCR 覆盖没有主人登记、也没有 oauth.clientId 时做 RFC 7591 动态注册，回调不变时复用注册结果。
func TestRegisterDCR(t *testing.T) {
	e := newTestEnv(t)
	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	regs := e.f.registered()
	require.Len(t, regs, 1)
	body := regs[0]
	assert.Equal(t, "Oryn", body["client_name"])
	assert.Equal(t, "none", body["token_endpoint_auth_method"])
	assert.Equal(t, []any{"https://oryn.example" + CallbackPath}, body["redirect_uris"])
	assert.Equal(t, []any{"authorization_code", "refresh_token"}, body["grant_types"])
	u, _ := url.Parse(au.URL)
	assert.Equal(t, "dcr-1", u.Query().Get("client_id"))
	assert.False(t, au.Manual, "授权服务器接受公网回调时用自动回调")
	assert.Equal(t, "https://oryn.example"+CallbackPath, au.RedirectURI)
	row := e.row()
	assert.Equal(t, "dcr", deref(row.ClientSource))
	assert.Equal(t, "https://oryn.example"+CallbackPath, deref(row.RedirectUri))

	// 同一回调再次授权：复用已存的 DCR 注册
	key := e.authorize(e.spec())
	assert.Len(t, e.f.registered(), 1)
	tr := e.f.lastTokenReq()
	assert.False(t, tr.basic)
	assert.Equal(t, "dcr-1", tr.form.Get("client_id"))
	assert.Empty(t, tr.form.Get("client_secret"))
	cred, ok, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "dcr", cred.ClientSource)
	assert.Equal(t, "ok", cred.Status)
	assert.False(t, cred.HasSecret)
}

// TestRegisterMissing 覆盖授权服务器不支持 DCR 且没有任何客户端时回 409 oauth_client_required。
func TestRegisterMissing(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.noDCR = true })
	_, err := e.s.BeginAuthorize(e.ctx, e.spec())
	requireCode(t, err, "oauth_client_required", http.StatusConflict)

	// mcp.json 给了 oauth.clientId：当作公开客户端
	spec := e.spec()
	spec.ClientID = "cfg-client"
	au, err := e.s.BeginAuthorize(e.ctx, spec)
	require.NoError(t, err)
	u, _ := url.Parse(au.URL)
	assert.Equal(t, "cfg-client", u.Query().Get("client_id"))
	assert.Equal(t, "config", deref(e.row().ClientSource))
	assert.Empty(t, e.f.registered())
}
