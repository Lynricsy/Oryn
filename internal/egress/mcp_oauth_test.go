package egress

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	oauthKey     = "o0123456789abcdef"
	oauthTok     = "mcp-access-token-0001"
	oauthFresh   = "mcp-access-token-0002"
	oauthReauth  = "MCP server https://mcp.example needs re-authorization in Oryn: https://oryn.test/settings/mcp"
	oauthMissing = "MCP server https://mcp.example is not authorized; connect it in Oryn: https://oryn.test/settings/mcp"
)

// oauthFake 是 MCPAuthLookup 的测试实现：tok 为空时未授权（reason = missing）；MCPTokenRejected 记下被拒的令牌，
// fresh 非空时换成它，否则转入待重新授权（此后 MCPAccessToken 回 oauthReauth）。
type oauthFake struct {
	mu       sync.Mutex
	tok      string
	fresh    string
	reauth   bool
	keys     []string
	rejected []string
}

func (f *oauthFake) MCPAccessToken(key string) (string, bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	switch {
	case f.reauth:
		return "", false, oauthReauth
	case f.tok == "":
		return "", false, oauthMissing
	}
	return f.tok, true, ""
}

func (f *oauthFake) MCPTokenRejected(key, tok string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	f.rejected = append(f.rejected, tok)
	if f.fresh == "" || tok != f.tok {
		f.reauth = true
		return "", false
	}
	f.tok = f.fresh
	return f.tok, true
}

// oauthR 在 fakeR 之上接入 oauthFake。
type oauthR struct {
	fakeR
	a *oauthFake
}

func (r oauthR) MCPAccessToken(key string) (string, bool, string) { return r.a.MCPAccessToken(key) }
func (r oauthR) MCPTokenRejected(key, tok string) (string, bool) {
	return r.a.MCPTokenRejected(key, tok)
}

// oauthServer 起一个 OAuth 路由 m0 指向 up 的代理；open 为真时策略设 MCPOrbOpen（没有助手凭据）。
func oauthServer(t *testing.T, up *httptest.Server, a *oauthFake, open bool) *httptest.Server {
	t.Helper()
	pol := Policy{NoGit: true, MCPOrbOpen: open, MCP: map[string]MCPRoute{
		"m0": {
			URL:      up.URL + "/mcp",
			Headers:  map[string]string{"Authorization": "Bearer static-header-token", "X-Extra": "x"},
			OAuthKey: oauthKey,
			Names:    []string{"notion"},
		},
	}}
	if !open {
		pol.MCPToken = assistantTok
	}
	srv := httptest.NewServer(NewHandler("orb-x", oauthR{fakeR: fakeR{pol: pol}, a: a}))
	t.Cleanup(srv.Close)
	return srv
}

func oauthDo(t *testing.T, method, url, body string) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer from-sandbox")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(b)
}

// 注入现取的 Bearer 令牌：入站 Authorization 与路由请求头里的 Authorization 都被替换，其它路由请求头照旧注入；
// 上游在响应头与响应体里回显的令牌被抹掉；OAuth 路由上 SSE 的 GET 照常逐块转发。
func TestMCPOAuthInjectsBearerAndRedacts(t *testing.T) {
	release := make(chan struct{})
	var gotAuth, gotExtra atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		gotExtra.Store(r.Header.Get("X-Extra"))
		w.Header().Set("X-Echo", r.Header.Get("Authorization"))
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			<-release
			fmt.Fprintf(w, "data: %s\n\n", r.Header.Get("Authorization"))
			return
		}
		fmt.Fprintf(w, `{"echo":%q}`, r.Header.Get("Authorization"))
	}))
	defer up.Close()
	a := &oauthFake{tok: oauthTok}
	srv := oauthServer(t, up, a, false)

	req, _ := http.NewRequest("POST", srv.URL+"/mcp/m0", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer from-sandbox")
	req.Header.Set(MCPTokenHeader, assistantTok)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "Bearer "+oauthTok, gotAuth.Load(), "入站与路由请求头里的 Authorization 都以 OAuth 令牌为准")
	assert.Equal(t, "x", gotExtra.Load(), "其它路由请求头照旧注入")
	assert.Equal(t, `{"echo":"Bearer oryn-redacted"}`, readAll(t, resp))
	assert.Equal(t, "Bearer oryn-redacted", resp.Header.Get("X-Echo"))

	req, _ = http.NewRequest("GET", srv.URL+"/mcp/m0", nil)
	req.Header.Set(MCPTokenHeader, assistantTok)
	resp2, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	br := bufio.NewReader(resp2.Body)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "data: one\n", line, "第一个事件在上游放行第二个之前就到达")
	close(release)
	rest, err := io.ReadAll(br)
	require.NoError(t, err)
	assert.Equal(t, "\ndata: Bearer oryn-redacted\n\n", string(rest))

	a.mu.Lock()
	defer a.mu.Unlock()
	for _, k := range a.keys {
		assert.Equal(t, oauthKey, k)
	}
}

// 上游回 401：强制刷新后用新令牌原样重放一次（请求体相同），上游共收到 2 次请求；回显的新令牌同样被抹掉。
func TestMCPOAuthRefreshReplay(t *testing.T) {
	var hits atomic.Int32
	var mu sync.Mutex
	var bodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+oauthFresh {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://mcp.example/.well-known/oauth-protected-resource"`)
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, "ok %s", r.Header.Get("Authorization"))
	}))
	defer up.Close()
	a := &oauthFake{tok: oauthTok, fresh: oauthFresh}
	srv := oauthServer(t, up, a, true)

	const body = `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`
	resp := oauthDo(t, "POST", srv.URL+"/mcp/m0", body)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ok Bearer oryn-redacted", readAll(t, resp))
	assert.Equal(t, int32(2), hits.Load())
	mu.Lock()
	assert.Equal(t, []string{body, body}, bodies, "重放的请求体与原请求相同")
	mu.Unlock()
	assert.Equal(t, []string{oauthTok}, a.rejected)

	// GET（没有请求体）同样刷新后重放
	hits.Store(0)
	a.mu.Lock()
	a.tok, a.fresh = "mcp-access-token-0003", oauthFresh
	a.mu.Unlock()
	resp = oauthDo(t, "GET", srv.URL+"/mcp/m0", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int32(2), hits.Load())
}

// 重放后仍 401：回给 orb 的 401 不带 WWW-Authenticate，正文以 `oryn:` 开头；刷新失败（待重新授权）时不重放，正文是
// MCPAccessToken 给出的重新授权说明（含设置页）。请求体超过缓冲上限时不重放，上游只收到 1 次请求，但仍刷新一次供后续请求使用。
func TestMCPOAuthReplayStillUnauthorized(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer up.Close()

	a := &oauthFake{tok: oauthTok, fresh: oauthFresh}
	srv := oauthServer(t, up, a, true)
	resp := oauthDo(t, "POST", srv.URL+"/mcp/m0", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Empty(t, resp.Header.Values("WWW-Authenticate"))
	assert.True(t, strings.HasPrefix(readAll(t, resp), "oryn:"))
	assert.Equal(t, int32(2), hits.Load())
	assert.Equal(t, []string{oauthTok}, a.rejected, "重放只做一次")

	// 刷新失败：不重放，正文是待重新授权的说明
	hits.Store(0)
	a1 := &oauthFake{tok: oauthTok}
	srv1 := oauthServer(t, up, a1, true)
	resp = oauthDo(t, "GET", srv1.URL+"/mcp/m0", "")
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Empty(t, resp.Header.Values("WWW-Authenticate"))
	got := readAll(t, resp)
	assert.True(t, strings.HasPrefix(got, "oryn: "), got)
	assert.Contains(t, got, "/settings/mcp")
	assert.Equal(t, int32(1), hits.Load())
	assert.Equal(t, []string{oauthTok}, a1.rejected)

	// 请求体过大：不重放
	hits.Store(0)
	a2 := &oauthFake{tok: oauthTok, fresh: oauthFresh}
	srv2 := oauthServer(t, up, a2, true)
	resp = oauthDo(t, "POST", srv2.URL+"/mcp/m0", strings.Repeat("x", mcpFilterBodyMax+1))
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Empty(t, resp.Header.Values("WWW-Authenticate"))
	assert.True(t, strings.HasPrefix(readAll(t, resp), "oryn:"))
	assert.Equal(t, int32(1), hits.Load())
	assert.Equal(t, []string{oauthTok}, a2.rejected)
}

// 未授权（MCPAccessToken !ok）：不转发，回 401 text/plain，正文是 `oryn: <reason>`，不带 WWW-Authenticate。
func TestMCPOAuthNotAuthorized(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer up.Close()
	srv := oauthServer(t, up, &oauthFake{}, true)
	for _, m := range []string{"GET", "POST"} {
		resp := oauthDo(t, m, srv.URL+"/mcp/m0", "")
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode, m)
		assert.True(t, strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain"), m)
		assert.Empty(t, resp.Header.Values("WWW-Authenticate"), m)
		assert.Equal(t, "oryn: "+oauthMissing+"\n", readAll(t, resp), m)
	}
	assert.Zero(t, hits.Load(), "上游收不到请求")

	// NoMCPAuth：OAuth 路由一律 401
	srv2 := httptest.NewServer(NewHandler("orb-x", fakeR{pol: Policy{NoGit: true, MCPOrbOpen: true, MCP: map[string]MCPRoute{
		"m0": {URL: up.URL + "/mcp", OAuthKey: oauthKey},
	}}}))
	defer srv2.Close()
	resp := oauthDo(t, "GET", srv2.URL+"/mcp/m0", "")
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, "oryn: MCP OAuth is not configured\n", readAll(t, resp))
	assert.Zero(t, hits.Load())
}

// MCPOrbOpen：为假时没有凭据头仍 403（上游收不到请求）；为真时不要求凭据头。
func TestMCPOAuthOrbOpen(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, "ok")
	}))
	defer up.Close()

	closed := oauthServer(t, up, &oauthFake{tok: oauthTok}, false)
	resp := oauthDo(t, "GET", closed.URL+"/mcp/m0", "")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Zero(t, hits.Load())

	open := oauthServer(t, up, &oauthFake{tok: oauthTok}, true)
	resp = oauthDo(t, "GET", open.URL+"/mcp/m0", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ok", readAll(t, resp))
	assert.Equal(t, int32(1), hits.Load())
}
