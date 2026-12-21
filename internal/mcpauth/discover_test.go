package mcpauth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDiscoverResourceMetadataPaths 覆盖 RFC 9728 元数据的三种取法：挑战头给的地址、插入路径、根路径。
func TestDiscoverResourceMetadataPaths(t *testing.T) {
	cases := []struct {
		mode string
		hits map[string]int
	}{
		{"header", map[string]int{"/custom/prm": 1, "/.well-known/oauth-protected-resource/mcp": 0, "/.well-known/oauth-protected-resource": 0}},
		{"insert", map[string]int{"/custom/prm": 0, "/.well-known/oauth-protected-resource/mcp": 1, "/.well-known/oauth-protected-resource": 0}},
		{"root", map[string]int{"/custom/prm": 0, "/.well-known/oauth-protected-resource/mcp": 1, "/.well-known/oauth-protected-resource": 1}},
	}
	for _, c := range cases {
		t.Run(c.mode, func(t *testing.T) {
			e := newTestEnv(t, func(f *fakeAS) { f.prmMode = c.mode })
			au, err := e.s.BeginAuthorize(e.ctx, e.spec())
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(au.URL, e.f.srv.URL+"/authorize?"), au)
			assert.Equal(t, 1, e.f.hitCount("/mcp"), "匿名 initialize 探测")
			for p, n := range c.hits {
				assert.Equal(t, n, e.f.hitCount(p), p)
			}
			row := e.row()
			assert.Equal(t, e.f.srv.URL+"/token", deref(row.TokenEndpoint))
			assert.Equal(t, e.f.srv.URL+"/mcp", deref(row.Resource))
			assert.Equal(t, e.f.srv.URL, deref(row.Issuer))
		})
	}
}

// TestDiscoverAuthServerOIDCFallback 覆盖 RFC 8414 元数据缺失时回落到 OIDC 元数据。
func TestDiscoverAuthServerOIDCFallback(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.asMode = "oidc" })
	_, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.Equal(t, 1, e.f.hitCount("/.well-known/oauth-authorization-server"))
	assert.Equal(t, 1, e.f.hitCount("/.well-known/openid-configuration"))
}

func TestDiscoverParseChallenge(t *testing.T) {
	c := parseChallenge([]string{
		`Basic realm="x"`,
		`Bearer error="invalid_token", resource_metadata="https://mcp.example/.well-known/oauth-protected-resource", scope="files:read \"q\""`,
	})
	assert.Equal(t, "https://mcp.example/.well-known/oauth-protected-resource", c.resourceMetadata)
	assert.Equal(t, `files:read "q"`, c.scope)
	assert.Equal(t, challenge{resourceMetadata: "/prm"}, parseChallenge([]string{`Bearer resource_metadata=/prm`}))
	assert.Equal(t, challenge{}, parseChallenge([]string{`Basic scope="x"`}))
}

func TestDiscoverCandidates(t *testing.T) {
	iu, _ := url.Parse("https://auth.example/tenant1")
	assert.Equal(t, []string{
		"https://auth.example/.well-known/oauth-authorization-server/tenant1",
		"https://auth.example/.well-known/oauth-authorization-server",
		"https://auth.example/.well-known/openid-configuration/tenant1",
		"https://auth.example/tenant1/.well-known/openid-configuration",
	}, asCandidates(iu))
	root, _ := url.Parse("https://auth.example")
	assert.Equal(t, []string{
		"https://auth.example/.well-known/oauth-authorization-server",
		"https://auth.example/.well-known/openid-configuration",
	}, asCandidates(root))
	su, _ := url.Parse("https://mcp.example/v1/mcp")
	assert.Equal(t, []string{
		"https://meta.example/prm",
		"https://mcp.example/.well-known/oauth-protected-resource/v1/mcp",
		"https://mcp.example/.well-known/oauth-protected-resource",
	}, prmCandidates(su, "https://meta.example/prm"))
}

// TestDiscoverCrossHostRedirectRefused 覆盖不跟随跨主机重定向。
func TestDiscoverCrossHostRedirectRefused(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("跨主机重定向被跟随: %s", r.URL)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL+"/x", http.StatusFound))
	defer srv.Close()
	e := newTestEnv(t)
	var v map[string]any
	err := e.s.getJSON(e.ctx, srv.URL+"/mcp", srv.URL+"/.well-known/oauth-protected-resource", &v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cross-host redirect")
}

// TestRedirectHTTPSDowngradeRefused：同 host:port 的 307 从 https 降级到 http 时不跟随（令牌请求的正文与
// Authorization 会被原样重发成明文）；https 内的同主机重定向照常跟随。
func TestRedirectHTTPSDowngradeRefused(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			// 同一个 host:port，只把 scheme 换成 http
			http.Redirect(w, r, "http://"+r.Host+"/plain", http.StatusTemporaryRedirect)
		case "/moved":
			http.Redirect(w, r, srv.URL+"/ok", http.StatusTemporaryRedirect)
		case "/ok":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("意外的请求: %s", r.URL)
		}
	}))
	defer srv.Close()
	c := httpClient(srv.Client())

	resp, err := c.Post(srv.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader("grant_type=refresh_token&refresh_token=secret"))
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "downgrade")

	resp, err = c.Post(srv.URL+"/moved", "application/x-www-form-urlencoded", strings.NewReader("x=1"))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
}
