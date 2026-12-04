package mcpauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

// TestAuthorizeURLAndExchange 覆盖授权地址带 PKCE S256、resource、scope 与回调，换令牌带 code_verifier，
// 授权后凭据状态为 ok 并调用 OnAuthorized。
func TestAuthorizeURLAndExchange(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.challengeScope = "mcp:read mcp:write" })
	var mu sync.Mutex
	var got []string
	e.s.OnAuthorized(func(key string) { mu.Lock(); got = append(got, key); mu.Unlock() })

	au, err := e.s.BeginAuthorize(e.ctx, ServerSpec{URL: e.f.mcpURL() + "/"})
	require.NoError(t, err)
	u, err := url.Parse(au)
	require.NoError(t, err)
	q := u.Query()
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Len(t, q.Get("code_challenge"), 43)
	assert.Equal(t, e.f.srv.URL+"/mcp", q.Get("resource"))
	assert.Equal(t, "mcp:read mcp:write", q.Get("scope"))
	assert.Equal(t, "https://oryn.example"+CallbackPath, q.Get("redirect_uri"))
	assert.True(t, strings.HasPrefix(q.Get("state"), "mos_"))

	code, state := e.f.approve(t, au)
	key, err := e.s.FinishAuthorize(e.ctx, code, state)
	require.NoError(t, err)
	assert.Equal(t, agentcfg.MCPRouteKey(e.canonical()), key)
	tr := e.f.lastTokenReq()
	assert.Equal(t, "authorization_code", tr.form.Get("grant_type"))
	assert.Len(t, tr.form.Get("code_verifier"), 43)
	assert.Equal(t, e.f.srv.URL+"/mcp", tr.form.Get("resource"))

	cred, ok, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "ok", cred.Status)
	assert.Equal(t, "mcp:all", cred.Scope)
	require.NotNil(t, cred.ExpiresAt)
	assert.Equal(t, e.clock.Now().UnixMilli()+3600_000, *cred.ExpiresAt)
	assert.Equal(t, e.canonical(), cred.ServerURL)
	mu.Lock()
	assert.Equal(t, []string{key}, got)
	mu.Unlock()

	// 令牌只以密文落库
	row := e.row()
	assert.NotContains(t, string(row.AccessEnc), "at-")
	tok, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(tok, "at-"))

	list, err := e.s.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, key, list[0].Key)
}

// TestAuthorizeScopePrecedence 覆盖 scope 取值顺序：oauth.scope > 挑战 scope > scopes_supported。
func TestAuthorizeScopePrecedence(t *testing.T) {
	scopeOf := func(e *testEnv, spec ServerSpec) string {
		au, err := e.s.BeginAuthorize(e.ctx, spec)
		require.NoError(t, err)
		u, _ := url.Parse(au)
		return u.Query().Get("scope")
	}
	e := newTestEnv(t, func(f *fakeAS) { f.challengeScope = "c"; f.scopesSupported = []string{"a", "b"} })
	spec := e.spec()
	spec.Scope = "explicit"
	assert.Equal(t, "explicit", scopeOf(e, spec))
	assert.Equal(t, "c", scopeOf(e, e.spec()))
	e.f.set(func(f *fakeAS) { f.challengeScope = "" })
	assert.Equal(t, "a b", scopeOf(e, e.spec()))
}

func TestAuthorizePublicURLRequired(t *testing.T) {
	e := newTestEnv(t)
	s := New(Config{Store: e.st, Box: e.box, HTTP: e.f.srv.Client()})
	_, err := s.BeginAuthorize(e.ctx, e.spec())
	requireCode(t, err, "public_url_required", http.StatusConflict)
	assert.Zero(t, e.f.hitCount("/mcp"))
}

// TestAuthorizePKCEUnsupported 覆盖 D5：声明了 code_challenge_methods_supported 却不含 S256 才拒绝。
func TestAuthorizePKCEUnsupported(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.challengeMethods = []string{"plain"} })
	_, err := e.s.BeginAuthorize(e.ctx, e.spec())
	requireCode(t, err, "discovery_failed", http.StatusBadGateway)
	e.f.set(func(f *fakeAS) { f.challengeMethods = []string{"plain", "S256"} })
	_, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
}

// TestAuthorizeOwnerClientPreferred 覆盖主人登记的客户端优先于 oauth.clientId，secret 按 basic / post 出现在令牌请求里。
func TestAuthorizeOwnerClientPreferred(t *testing.T) {
	for _, c := range []struct {
		name    string
		methods []string
	}{{"basic", nil}, {"post", []string{"client_secret_post"}}} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t, func(f *fakeAS) { f.authMethods = c.methods })
			secret := "s3cret/+"
			require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "owner-id", &secret))
			spec := e.spec()
			spec.ClientID = "cfg-id"
			au, err := e.s.BeginAuthorize(e.ctx, spec)
			require.NoError(t, err)
			u, _ := url.Parse(au)
			assert.Equal(t, "owner-id", u.Query().Get("client_id"))
			code, state := e.f.approve(t, au)
			key, err := e.s.FinishAuthorize(e.ctx, code, state)
			require.NoError(t, err)
			tr := e.f.lastTokenReq()
			if c.name == "basic" {
				assert.True(t, tr.basic)
				assert.Equal(t, "owner-id", tr.user)
				assert.Equal(t, secret, tr.pass)
				assert.Empty(t, tr.form.Get("client_secret"))
			} else {
				assert.False(t, tr.basic)
				assert.Equal(t, "owner-id", tr.form.Get("client_id"))
				assert.Equal(t, secret, tr.form.Get("client_secret"))
			}
			cred, _, err := e.s.Get(e.ctx, key)
			require.NoError(t, err)
			assert.Equal(t, "owner", cred.ClientSource)
			assert.Equal(t, "owner-id", cred.ClientID)
			assert.True(t, cred.HasSecret)
			assert.NotContains(t, string(e.row().ClientSecretEnc), secret)
			assert.Empty(t, e.f.registered())
		})
	}
}

// TestAuthorizeOwnerClientChange 覆盖 SetOwnerClient：clientId 不变且不给 secret 时保留密文与令牌；换 clientId 清空令牌；
// 空 clientId 清除主人登记的客户端。
func TestAuthorizeOwnerClientChange(t *testing.T) {
	e := newTestEnv(t)
	secret := "s1"
	require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "a", &secret))
	key := e.authorize(e.spec())

	require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "a", nil))
	cred, _, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.True(t, cred.HasSecret)
	assert.Equal(t, "ok", cred.Status)

	require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "b", nil))
	cred, _, err = e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "unauthorized", cred.Status)
	assert.Equal(t, "b", cred.ClientID)
	assert.False(t, cred.HasSecret)
	assert.Empty(t, e.row().AccessEnc)
	assert.Empty(t, e.row().RefreshEnc)
	_, err = e.s.AccessToken(e.ctx, key)
	requireCode(t, err, "mcp_oauth_required", http.StatusUnauthorized)

	require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "", nil))
	cred, _, err = e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Empty(t, cred.ClientSource)
	assert.Empty(t, cred.ClientID)

	err = e.s.SetOwnerClient(e.ctx, "ftp://x", "a", nil)
	requireCode(t, err, "invalid_request", http.StatusBadRequest)
}

// TestAuthorizeStateInvalid 覆盖 state 重复使用、过期、未知，以及授权途中客户端被换掉都报 state_invalid。
func TestAuthorizeStateInvalid(t *testing.T) {
	e := newTestEnv(t)
	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	code, state := e.f.approve(t, au)
	_, err = e.s.FinishAuthorize(e.ctx, code, state)
	require.NoError(t, err)
	_, err = e.s.FinishAuthorize(e.ctx, code, state)
	requireCode(t, err, "state_invalid", http.StatusBadRequest)

	au, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	code, state = e.f.approve(t, au)
	e.clock.Add(stateTTL + time.Second)
	_, err = e.s.FinishAuthorize(e.ctx, code, state)
	requireCode(t, err, "state_invalid", http.StatusBadRequest)

	_, err = e.s.FinishAuthorize(e.ctx, "c", "mos_unknown")
	requireCode(t, err, "state_invalid", http.StatusBadRequest)
	_, err = e.s.FinishAuthorize(e.ctx, "c", "")
	requireCode(t, err, "state_invalid", http.StatusBadRequest)

	au, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	code, state = e.f.approve(t, au)
	require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "other", nil))
	_, err = e.s.FinishAuthorize(e.ctx, code, state)
	requireCode(t, err, "state_invalid", http.StatusBadRequest)
}

// TestAuthorizeConnectedAtStrictlyIncreasing 覆盖同一毫秒内重新授权，授权代际仍严格递增。
func TestAuthorizeConnectedAtStrictlyIncreasing(t *testing.T) {
	e := newTestEnv(t)
	e.authorize(e.spec())
	first := *e.row().ConnectedAt
	e.authorize(e.spec())
	second := *e.row().ConnectedAt
	assert.Greater(t, second, first)
}

// TestAuthorizeCrossHostHTTPRejected 覆盖 R9：跨主机的 http 端点（授权服务器、令牌端点）被拒，且不发请求。
func TestAuthorizeCrossHostHTTPRejected(t *testing.T) {
	t.Run("authorization_server", func(t *testing.T) {
		e := newTestEnv(t)
		// localhost 与 127.0.0.1 是不同主机
		other := strings.Replace(e.f.srv.URL, "127.0.0.1", "localhost", 1)
		e.f.set(func(f *fakeAS) { f.authServers = []string{other} })
		_, err := e.s.BeginAuthorize(e.ctx, e.spec())
		requireCode(t, err, "discovery_failed", http.StatusBadGateway)
		assert.Contains(t, err.Error(), "https")
		assert.Zero(t, e.f.hitCount("/.well-known/oauth-authorization-server"))
	})
	t.Run("token_endpoint", func(t *testing.T) {
		e := newTestEnv(t)
		other := strings.Replace(e.f.srv.URL, "127.0.0.1", "localhost", 1)
		e.f.set(func(f *fakeAS) { f.tokenEndpoint = other + "/token" })
		_, err := e.s.BeginAuthorize(e.ctx, e.spec())
		requireCode(t, err, "discovery_failed", http.StatusBadGateway)
		assert.Empty(t, e.f.registered())
	})
}

// TestAuthorizeDialGuardRejectsLoopback 用默认客户端（带拨号守卫）验证：配置的服务器主机照常连接，
// 跨主机的 https 授权服务器解析到回环地址时拒绝拨号。
func TestAuthorizeDialGuardRejectsLoopback(t *testing.T) {
	var hits int
	var mu sync.Mutex
	as := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		http.NotFound(w, r)
	}))
	defer as.Close()
	e := newTestEnv(t, func(f *fakeAS) { f.authServers = []string{as.URL} })
	s := New(Config{Store: e.st, Box: e.box, PublicURL: testPublicURL, Now: e.clock.Now})
	_, err := s.BeginAuthorize(e.ctx, e.spec())
	requireCode(t, err, "discovery_failed", http.StatusBadGateway)
	assert.Contains(t, err.Error(), errNotPublic.Error())
	assert.Equal(t, 1, e.f.hitCount("/mcp"), "配置的服务器主机不经公网守卫")
	assert.Equal(t, 1, e.f.hitCount("/.well-known/oauth-protected-resource/mcp"))
	mu.Lock()
	assert.Zero(t, hits)
	mu.Unlock()

	// 拨号守卫本身：回环地址拒绝，受信主机放行
	ctx := context.WithValue(context.Background(), trustedHostKey{}, "127.0.0.1:1")
	_, err = guardedDial(ctx, "tcp", strings.TrimPrefix(as.URL, "https://"))
	require.ErrorIs(t, err, errNotPublic)
	ctx = context.WithValue(context.Background(), trustedHostKey{}, strings.TrimPrefix(as.URL, "https://"))
	conn, err := guardedDial(ctx, "tcp", strings.TrimPrefix(as.URL, "https://"))
	require.NoError(t, err)
	_ = conn.Close()
}
