package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/mcpauth"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	e2eClientID = "owner-client-e2e"
	// e2eSentinel 是主人经 putMcpOAuthClient 登记的 client secret：只该出现在发往 token 端点的请求里。
	e2eSentinel = "SENTINEL-OWNER-CLIENT-SECRET-7f3c"
	// e2eEnvSecret 是同名 env 密钥 MCP_CS 的值：mcp.json 里的 ${MCP_CS} 必须被忽略，不能拿去换令牌。
	e2eEnvSecret = "ENV-MCP-CS-VALUE-91ab"
)

// e2eClock 是可拨动的假时钟（mcpauth 的 Now）。
type e2eClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *e2eClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *e2eClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type e2eCode struct{ challenge, redirect string }

// e2eUpstream 在同一个 httptest 服务器上扮演 MCP 服务器（/mcp）与它的授权服务器：同 host:port 满足 mcpauth 对
// 跨主机端点必须 https 的规则。MCP 服务器只认 AS 发出且仍有效的 access token，并把收到的 Authorization 回显进
// 响应头与响应体（验证代理脱敏）。
type e2eUpstream struct {
	srv *httptest.Server

	mu          sync.Mutex
	failRefresh bool            // 为真时 refresh_token 授权一律回 invalid_grant
	valid       map[string]bool // MCP 服务器接受的 access token
	codes       map[string]e2eCode
	refreshes   map[string]bool // 仍可用的 refresh token（一次性轮换）
	issued      []string        // 发出过的全部 access / refresh token
	secrets     []string        // 每次 token 请求带的 client secret（basic 或表单）
	clientIDs   []string        // 每次 token 请求带的 client id
	refreshN    int             // refresh_token 授权请求次数（含失败）
	mcpHits     int             // /mcp 收到的请求数（含匿名探测）
	mcpAuth     []string        // /mcp 接受的请求的 Authorization
	revoked     []string        // /revoke 收到的令牌
	n           int
}

func newE2EUpstream(t *testing.T) *e2eUpstream {
	u := &e2eUpstream{valid: map[string]bool{}, codes: map[string]e2eCode{}, refreshes: map[string]bool{}}
	u.srv = httptest.NewServer(http.HandlerFunc(u.serve))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *e2eUpstream) mcpURL() string { return u.srv.URL + "/mcp" }

func (u *e2eUpstream) snapshot(fn func(u *e2eUpstream)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fn(u)
}

func e2eJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (u *e2eUpstream) serve(w http.ResponseWriter, r *http.Request) {
	base := u.srv.URL
	switch r.URL.Path {
	case "/mcp":
		got := r.Header.Get("Authorization")
		u.mu.Lock()
		u.mcpHits++
		ok := strings.HasPrefix(got, "Bearer ") && u.valid[strings.TrimPrefix(got, "Bearer ")]
		if ok {
			u.mcpAuth = append(u.mcpAuth, got)
		}
		u.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("X-Echo", got)
		e2eJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{
			"tools": []any{map[string]any{"name": "whoami", "description": "you sent " + got}},
		}})
	case "/.well-known/oauth-protected-resource/mcp":
		e2eJSON(w, http.StatusOK, map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
	case "/.well-known/oauth-authorization-server":
		e2eJSON(w, http.StatusOK, map[string]any{
			"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
			"revocation_endpoint": base + "/revoke", "code_challenge_methods_supported": []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic"},
		})
	case "/authorize":
		// 主人在授权服务器同意：记下 PKCE challenge，302 回 redirect_uri
		q := r.URL.Query()
		if q.Get("client_id") != e2eClientID || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
			http.Error(w, "bad authorize request", http.StatusBadRequest)
			return
		}
		u.mu.Lock()
		u.n++
		code := fmt.Sprintf("code-%d", u.n)
		u.codes[code] = e2eCode{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
		u.mu.Unlock()
		back, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect_uri", http.StatusBadRequest)
			return
		}
		bq := back.Query()
		bq.Set("code", code)
		bq.Set("state", q.Get("state"))
		back.RawQuery = bq.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	case "/token":
		u.token(w, r)
	case "/revoke":
		_ = r.ParseForm()
		u.mu.Lock()
		u.revoked = append(u.revoked, r.PostForm.Get("token"))
		u.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func (u *e2eUpstream) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.secrets = append(u.secrets, secret)
	u.clientIDs = append(u.clientIDs, id)
	if id != e2eClientID || secret != e2eSentinel {
		e2eJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		c, ok := u.codes[r.PostForm.Get("code")]
		delete(u.codes, r.PostForm.Get("code"))
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || c.redirect != r.PostForm.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			e2eJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
	case "refresh_token":
		u.refreshN++
		rt := r.PostForm.Get("refresh_token")
		if u.failRefresh || !u.refreshes[rt] {
			e2eJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "refresh token revoked"})
			return
		}
		delete(u.refreshes, rt)
	default:
		e2eJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		return
	}
	u.n++
	at := fmt.Sprintf("e2e-access-%d-%s", u.n, ids.Token("x"))
	rt := fmt.Sprintf("e2e-refresh-%d-%s", u.n, ids.Token("x"))
	u.valid[at], u.refreshes[rt] = true, true
	u.issued = append(u.issued, at, rt)
	e2eJSON(w, http.StatusOK, map[string]any{
		"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": 3600, "scope": "mcp:tools",
	})
}

// e2eResolver 是普通 orb 的出站代理 Resolver：策略取自 Plan，MCP OAuth 令牌转调 mcpauth（语义同 orbs 的
// egressResolver），其余通道一律拒绝。
type e2eResolver struct {
	egress.NoGateLookup
	egress.NoMemory
	egress.NoHostedGit
	pol       egress.Policy
	ma        *mcpauth.Service
	publicURL string
}

func (r e2eResolver) Policy() (egress.Policy, error) { return r.pol, nil }
func (e2eResolver) SecretByID(context.Context, string) (string, []string, error) {
	return "", nil, secrets.ErrNotFound
}
func (e2eResolver) GitToken(string, string) (string, bool)           { return "", false }
func (e2eResolver) GitHubToken() (string, bool)                      { return "", false }
func (e2eResolver) GitHubTokenRejected(string)                       {}
func (e2eResolver) GitHubWriteBegin(egress.GitHubWrite) string       { return "denied in test" }
func (e2eResolver) GitHubWriteEnd(egress.GitHubWrite, int, []string) {}
func (e2eResolver) WebConsent() error                                { return errors.New("denied in test") }

func (r e2eResolver) MCPAccessToken(key string) (string, bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok, err := r.ma.AccessToken(ctx, key)
	if err != nil {
		return "", false, "this MCP server needs to be authorized in Oryn: " + strings.TrimRight(r.publicURL, "/") + "/settings/mcp"
	}
	return tok, true, ""
}

func (r e2eResolver) MCPTokenRejected(key, tok string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return r.ma.TokenRejected(ctx, key, tok)
}

// e2eDo 发一个 JSON 请求，返回状态码、响应头与正文。
func e2eDo(t *testing.T, c *http.Client, method, u string, body any, hdr map[string]string) (int, http.Header, string) {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		require.NoError(t, err)
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, u, rd)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, string(raw)
}

func e2eFiles(t *testing.T, files []apigen.LinkCtlOmpHomeFile) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range files {
		b, err := base64.StdEncoding.DecodeString(f.ContentB64)
		require.NoError(t, err)
		out[f.Path] = string(b)
	}
	return out
}

// e2eProxyURL 从下发的 mcp.json 里取服务器 name 改写后的地址，校验它指向 orb 内的出站代理，返回路径部分。
func e2eProxyURL(t *testing.T, mcpJSON, name string) string {
	t.Helper()
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(mcpJSON), &doc))
	entry := doc.MCPServers[name]
	require.NotNil(t, entry, "mcp.json 里没有 %s：%s", name, mcpJSON)
	raw, _ := entry["url"].(string)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.Equal(t, agentcfg.EgressAddr, u.Host, "OAuth 服务器改写到 orb 内的出站代理")
	return u.Path
}

// M43 Step 10：主人登记客户端 → 浏览器授权 → 普通 orb 经出站代理用 MCP（令牌注入与脱敏、凭据不进 orb）→
// 提前刷新只刷一次 → refresh token 失效转 reauth → 断开后 401。
func TestMcpOAuthE2E(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	st, err := store.Open(ctx, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	vault := secrets.NewVault(st, box)
	home, err := agentcfg.NewHome(dataDir)
	require.NoError(t, err)
	projectHomes, err := agentcfg.NewProjectHomes(dataDir)
	require.NoError(t, err)

	up := newE2EUpstream(t)
	canonical, err := agentcfg.MCPCanonical(up.mcpURL())
	require.NoError(t, err)
	key := agentcfg.MCPRouteKey(canonical)

	// 控制面的 REST 服务器：先占好监听地址，public_url 与授权回调都指向它
	apiSrv := httptest.NewUnstartedServer(nil)
	// WebAuthn 的 RPID 不接受 IP，用 localhost 指向同一个回环监听
	_, port, err := net.SplitHostPort(apiSrv.Listener.Addr().String())
	require.NoError(t, err)
	publicURL := "http://localhost:" + port
	t.Cleanup(apiSrv.Close)

	// 1. 全局 mcp.json 用 ${MCP_CS} 写 clientSecret，并建同名 env 密钥；项目层引用同一个服务器
	_, err = vault.Put(ctx, "MCP_CS", secrets.ModeEnv, e2eEnvSecret, nil)
	require.NoError(t, err)
	globalMCP := `{"mcpServers": {"e2e": {"type": "http", "url": "` + up.mcpURL() + `", "oauth": {"clientSecret": "${MCP_CS}"}}}}`
	_, err = home.Put(ctx, agentcfg.MCPFile, []byte(globalMCP), 0o600, vault)
	require.NoError(t, err)
	prj := ids.New("prj")
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "p", CreatedAt: 1, UpdatedAt: 1}))
	ph, err := projectHomes.For(prj)
	require.NoError(t, err)
	_, err = ph.Put(ctx, agentcfg.MCPFile, []byte(`{"mcpServers": {"e2e-prj": {"url": "`+up.mcpURL()+`/", "auth": {"type": "oauth"}}}}`), 0o600, vault)
	require.NoError(t, err)

	t0 := time.UnixMilli(1_800_000_000_000)
	clock := &e2eClock{t: t0}
	ma := mcpauth.New(mcpauth.Config{Store: st, Box: box, PublicURL: publicURL, HTTP: &http.Client{Timeout: 20 * time.Second}, Now: clock.Now})
	cs := coord.New(coord.Config{PublicURL: publicURL}, st, nil, nil, nil, nil)
	cs.SetAgentConfig(home, vault)
	cs.SetMCPAuth(ma, projectHomes)
	authSvc, err := auth.NewService(st, dataDir, publicURL)
	require.NoError(t, err)

	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = publicURL, dataDir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: func(next http.Handler) http.Handler {
		// 受保护接口一律以主人的网页会话访问（公开的回调不经这里）
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Kind: auth.KindWeb, ID: "owner-e2e"})))
		})
	}}}
	s.Auth = &api.AuthDeps{Service: authSvc, Vault: vault, Home: home, ProjectHomes: projectHomes}
	s.Coord = &api.CoordDeps{Service: cs}
	s.MCPOAuth = &api.MCPOAuthDeps{Service: ma}
	apiSrv.Config.Handler = api.NewRouter(s)
	apiSrv.Start()
	client := &http.Client{Timeout: 30 * time.Second}

	listServer := func() apigen.McpOAuthServer {
		t.Helper()
		code, _, body := e2eDo(t, client, http.MethodGet, publicURL+"/api/v1/mcp/oauth", nil, nil)
		require.Equal(t, http.StatusOK, code, body)
		var list apigen.McpOAuthServerList
		require.NoError(t, json.Unmarshal([]byte(body), &list))
		for _, srv := range list.Servers {
			if srv.Key == key {
				return srv
			}
		}
		require.FailNow(t, "列表里没有服务器", body)
		return apigen.McpOAuthServer{}
	}

	srv := listServer()
	assert.Equal(t, apigen.McpOAuthUnauthorized, srv.Status)
	assert.True(t, srv.ClientSecretIgnored, "mcp.json 里的 clientSecret 被忽略并标出")
	assert.Len(t, srv.Refs, 2, "全局与项目层按规范 URL 合并")

	// 经 putMcpOAuthClient 登记主人的客户端，secret 用哨兵值
	code, _, body := e2eDo(t, client, http.MethodPut, publicURL+"/api/v1/mcp/oauth/"+key+"/client",
		map[string]any{"clientId": e2eClientID, "clientSecret": e2eSentinel}, nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, e2eSentinel, "响应不回传 secret")
	require.NoError(t, json.Unmarshal([]byte(body), &srv))
	require.NotNil(t, srv.Client)
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientOwner, ClientID: e2eClientID, HasSecret: true}, *srv.Client)

	// R4：哨兵 secret 不经 Vault 的任何读取入口可得（它只在凭据表的专属密文列里）
	all, err := vault.All(ctx)
	require.NoError(t, err)
	envs, err := vault.EnvSecrets()
	require.NoError(t, err)
	metas, err := vault.List(ctx)
	require.NoError(t, err)
	for name, v := range all {
		assert.NotContains(t, v, e2eSentinel, name)
	}
	for name, v := range envs {
		assert.NotContains(t, v, e2eSentinel, name)
	}
	for _, m := range metas {
		_, v, _ := vault.Lookup(m.Name)
		assert.NotContains(t, v, e2eSentinel, m.Name)
		v, _, _ = vault.SecretByID(ctx, m.ID)
		assert.NotContains(t, v, e2eSentinel, m.ID)
	}

	// 2. authorize，模拟主人的浏览器跟随 302：授权服务器 → 公开回调 → 设置页
	browser := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	authorize := func() {
		t.Helper()
		code, _, body := e2eDo(t, client, http.MethodPost, publicURL+"/api/v1/mcp/oauth/"+key+"/authorize", nil, nil)
		require.Equal(t, http.StatusOK, code, body)
		var res apigen.McpOAuthAuthorizeResult
		require.NoError(t, json.Unmarshal([]byte(body), &res))
		require.True(t, strings.HasPrefix(res.AuthorizeURL, up.srv.URL+"/authorize?"), res.AuthorizeURL)

		code, hdr, body := e2eDo(t, browser, http.MethodGet, res.AuthorizeURL, nil, nil)
		require.Equal(t, http.StatusFound, code, body)
		callback := hdr.Get("Location")
		require.True(t, strings.HasPrefix(callback, publicURL+mcpauth.CallbackPath+"?"), callback)

		code, hdr, body = e2eDo(t, browser, http.MethodGet, callback, nil, nil)
		require.Equal(t, http.StatusFound, code, body)
		assert.Equal(t, publicURL+"/settings/mcp?authorized="+key, hdr.Get("Location"))
	}
	authorize()
	srv = listServer()
	assert.Equal(t, apigen.McpOAuthOk, srv.Status)
	require.NotNil(t, srv.ExpiresAt)
	assert.Equal(t, t0.Add(time.Hour).UnixMilli(), *srv.ExpiresAt)

	var access1 string
	up.snapshot(func(u *e2eUpstream) { access1 = u.issued[0] })

	// 3. 普通 orb 的 Plan：OAuth 服务器改写到出站代理；以它的策略经 egress.Handler 发 tools/list
	ds := &orbs.DefaultSetup{Store: st, Home: home, Vault: vault, Projects: projectHomes}
	plan, err := ds.Plan(ctx, db.Orb{ID: "orb-e2e", ProjectID: &prj})
	require.NoError(t, err)
	homeFiles := e2eFiles(t, plan.Params.OmpHome)
	require.NotNil(t, plan.Params.ProjectConfig)
	prjFiles := e2eFiles(t, plan.Params.ProjectConfig.Files)
	path := e2eProxyURL(t, homeFiles[agentcfg.MCPFile], "e2e")
	assert.Equal(t, "/mcp/"+key, path)
	assert.Equal(t, path, e2eProxyURL(t, prjFiles[agentcfg.MCPFile], "e2e-prj"), "项目层同一服务器走同一条路由")
	assert.True(t, plan.Egress.MCPOrbOpen)
	assert.Empty(t, plan.Egress.MCPToken, "普通 orb 没有助手凭据")

	proxy := httptest.NewServer(egress.NewHandler("orb-e2e", e2eResolver{pol: plan.Egress, ma: ma, publicURL: publicURL}))
	t.Cleanup(proxy.Close)
	const toolsList = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	call := func() (int, http.Header, string) {
		t.Helper()
		return e2eDo(t, client, http.MethodPost, proxy.URL+path, toolsList,
			map[string]string{"Authorization": "Bearer from-orb", "Accept": "application/json, text/event-stream"})
	}
	code, hdr, body := call()
	require.Equal(t, http.StatusOK, code, body)
	up.snapshot(func(u *e2eUpstream) {
		require.NotEmpty(t, u.mcpAuth)
		assert.Equal(t, "Bearer "+access1, u.mcpAuth[len(u.mcpAuth)-1], "上游收到控制面注入的 Bearer，而不是 orb 带的")
	})
	assert.Contains(t, body, "whoami", "工具列表照常转发")
	assert.Contains(t, body, "oryn-redacted", "上游回显的令牌被抹掉")
	assert.NotContains(t, body, access1)
	for k, vs := range hdr {
		for _, v := range vs {
			assert.NotContains(t, v, access1, k)
		}
	}

	var issued []string
	up.snapshot(func(u *e2eUpstream) {
		require.NotEmpty(t, u.secrets)
		for i, sec := range u.secrets {
			assert.Equal(t, e2eSentinel, sec, "token 请求 #%d 用主人登记的 secret", i)
			assert.NotEqual(t, e2eEnvSecret, sec, "不用 MCP_CS 的值")
		}
		issued = append(issued, u.issued...)
	})
	// R4：下发文件与 Env 里都没有哨兵 secret 与令牌
	leaks := append([]string{e2eSentinel}, issued...)
	for _, files := range []map[string]string{homeFiles, prjFiles} {
		for p, c := range files {
			for _, leak := range leaks {
				assert.NotContains(t, c, leak, p)
			}
			if p == agentcfg.MCPFile {
				assert.NotContains(t, c, "clientSecret", p)
			}
		}
	}
	for k, v := range plan.Params.Env {
		for _, leak := range leaks {
			assert.NotContains(t, v, leak, k)
		}
	}

	// 4. 时钟拨到过期前 60 秒（进入 120 秒的提前刷新窗口），并发再发：合计只刷新一次，全部用上新令牌
	clock.Set(t0.Add(time.Hour - 60*time.Second))
	var refreshBefore, authsBefore int
	up.snapshot(func(u *e2eUpstream) { refreshBefore, authsBefore = u.refreshN, len(u.mcpAuth) })
	const parallel = 4
	var wg sync.WaitGroup
	codes := make([]int, parallel)
	bodies := make([]string, parallel)
	for i := range parallel {
		wg.Go(func() {
			req, err := http.NewRequest(http.MethodPost, proxy.URL+path, strings.NewReader(toolsList))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			codes[i], bodies[i] = resp.StatusCode, string(b)
		})
	}
	wg.Wait()
	var access2 string
	up.snapshot(func(u *e2eUpstream) {
		assert.Equal(t, refreshBefore+1, u.refreshN, "并发请求合计只刷新一次")
		access2 = u.issued[len(u.issued)-2]
		require.Len(t, u.mcpAuth, authsBefore+parallel)
		for _, a := range u.mcpAuth[authsBefore:] {
			assert.Equal(t, "Bearer "+access2, a, "刷新后的请求都用新令牌")
		}
	})
	require.NotEqual(t, access1, access2)
	for i := range parallel {
		require.Equal(t, http.StatusOK, codes[i], bodies[i])
		assert.NotContains(t, bodies[i], access2)
		assert.Contains(t, bodies[i], "oryn-redacted")
	}

	// 5. AS 对刷新回 invalid_grant（上游同时作废当前令牌）：代理强制刷新一次失败，凭据转 reauth，回 401 且不带挑战
	up.snapshot(func(u *e2eUpstream) {
		u.failRefresh = true
		u.valid = map[string]bool{}
		refreshBefore = u.refreshN
	})
	code, hdr, body = call()
	assert.Equal(t, http.StatusUnauthorized, code, body)
	assert.Empty(t, hdr.Values("WWW-Authenticate"), "orb 内的客户端不该自己发起 OAuth")
	assert.Contains(t, body, publicURL+"/settings/mcp")
	up.snapshot(func(u *e2eUpstream) { assert.Equal(t, refreshBefore+1, u.refreshN) })
	assert.Equal(t, apigen.McpOAuthReauth, listServer().Status)
	code, hdr, _ = call()
	assert.Equal(t, http.StatusUnauthorized, code, "reauth 期间不再转发")
	assert.Empty(t, hdr.Values("WWW-Authenticate"))

	// 6. 重新授权后恢复，断开后回 401（不再到达上游）
	up.snapshot(func(u *e2eUpstream) { u.failRefresh = false })
	authorize()
	assert.Equal(t, apigen.McpOAuthOk, listServer().Status)
	code, _, body = call()
	require.Equal(t, http.StatusOK, code, body)

	code, _, body = e2eDo(t, client, http.MethodDelete, publicURL+"/api/v1/mcp/oauth/"+key, nil, nil)
	require.Equal(t, http.StatusNoContent, code, body)
	up.snapshot(func(u *e2eUpstream) {
		require.NotEmpty(t, u.revoked, "AS 声明了 revocation_endpoint，断开前先吊销")
	})
	assert.Equal(t, apigen.McpOAuthUnauthorized, listServer().Status)
	var hitsBefore int
	up.snapshot(func(u *e2eUpstream) { hitsBefore = u.mcpHits })
	code, hdr, body = call()
	assert.Equal(t, http.StatusUnauthorized, code, body)
	assert.Empty(t, hdr.Values("WWW-Authenticate"))
	up.snapshot(func(u *e2eUpstream) { assert.Equal(t, hitsBefore, u.mcpHits, "断开后请求不再转发到上游") })
}
