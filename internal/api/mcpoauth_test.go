package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/mcpauth"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// mcpRestAS 是同一个 httptest 服务器上的最小假 MCP 服务器（/mcp 回 401 Bearer 挑战）与授权服务器（DCR、授权码换令牌）。
// 与 MCP 服务器同主机，所以 http 端点不受公网守卫限制。
type mcpRestAS struct {
	srv   *httptest.Server
	mu    sync.Mutex
	codes map[string]bool
	n     int
}

func newMcpRestAS(t *testing.T) *mcpRestAS {
	f := &mcpRestAS{codes: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *mcpRestAS) serve(w http.ResponseWriter, r *http.Request) {
	base := f.srv.URL
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/mcp":
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	case "/.well-known/oauth-protected-resource/mcp":
		reply(http.StatusOK, map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
	case "/.well-known/oauth-authorization-server":
		reply(http.StatusOK, map[string]any{
			"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
			"registration_endpoint": base + "/register", "code_challenge_methods_supported": []string{"S256"},
		})
	case "/register":
		reply(http.StatusCreated, map[string]any{"client_id": "dcr-1"})
	case "/token":
		_ = r.ParseForm()
		f.mu.Lock()
		ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		f.mu.Unlock()
		if r.PostForm.Get("grant_type") != "authorization_code" || !ok {
			reply(http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		reply(http.StatusOK, map[string]any{"access_token": "at-SENTINEL", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "rt-SENTINEL"})
	default:
		http.NotFound(w, r)
	}
}

// approve 扮演主人的浏览器在授权服务器同意：签发一个授权码，返回它与授权地址里的 state。
func (f *mcpRestAS) approve(t *testing.T, authorizeURL string) (code, state string) {
	t.Helper()
	u, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	code = fmt.Sprintf("code-%d", f.n)
	f.codes[code] = true
	return code, u.Query().Get("state")
}

// mcpRestEnv 是协调层 + 真实 mcpauth + 全局与项目配置根的 REST 栈；主体由请求头 X-Test-Principal 注入。
type mcpRestEnv struct {
	t        *testing.T
	env      *threadsEnv
	srv      *httptest.Server
	in       *api.Internal
	home     *agentcfg.Home
	projects *agentcfg.ProjectHomes
	as       *mcpRestAS
	client   *http.Client
}

func newMcpRestEnv(t *testing.T) *mcpRestEnv {
	t.Helper()
	e, _ := newCoordEnv(t)
	dir := t.TempDir()
	box, err := secrets.New(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	home, err := agentcfg.NewHome(dir)
	require.NoError(t, err)
	projects, err := agentcfg.NewProjectHomes(dir)
	require.NoError(t, err)
	authSvc, err := auth.NewService(e.st, dir, h2PublicURL)
	require.NoError(t, err)
	as := newMcpRestAS(t)
	ms := mcpauth.New(mcpauth.Config{Store: e.st, Box: box, PublicURL: h2PublicURL, HTTP: as.srv.Client()})

	s := e.apiSrv
	s.Auth = &api.AuthDeps{Service: authSvc, Vault: secrets.NewVault(e.st, box), Home: home, ProjectHomes: projects}
	s.MCPOAuth = &api.MCPOAuthDeps{Service: ms}
	e.coordSvc.SetAgentConfig(home, nil)
	e.coordSvc.SetMCPAuth(ms, projects)
	s.AuthMiddleware = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			switch r.Header.Get("X-Test-Principal") {
			case "web":
				ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: auth.KindWeb, ID: "ws_1"})
			case "recovery":
				ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: auth.KindWeb, ID: "ws_2", Recovery: true})
			case "device":
				ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: auth.KindDevice, ID: "dev_1"})
			case "assistant":
				ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: auth.KindAssistant, ID: "T-1"})
			case "token":
				ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: auth.KindToken, ID: "tok_1"})
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(srv.Close)
	return &mcpRestEnv{t: t, env: e, srv: srv, in: api.NewInternal(s), home: home, projects: projects, as: as,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// do 以主体 who（web / recovery / device / 空）发请求，不跟随重定向。
func (me *mcpRestEnv) do(who, method, path string, body any) (*http.Response, []byte) {
	me.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(me.t, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, me.srv.URL+path, rd)
	require.NoError(me.t, err)
	req.Header.Set("Content-Type", "application/json")
	if who != "" {
		req.Header.Set("X-Test-Principal", who)
	}
	resp, err := me.client.Do(req)
	require.NoError(me.t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(me.t, err)
	return resp, b
}

// assistant 以助手主体经进程内入口发请求（与 oryn 工具同一路径）。
func (me *mcpRestEnv) assistant(method, path string, body any) (int, []byte) {
	me.t.Helper()
	var b []byte
	if body != nil {
		var err error
		b, err = json.Marshal(body)
		require.NoError(me.t, err)
	}
	status, _, out, _ := me.in.Do(context.Background(), "thr_x", method, path, "application/json", b, 1<<20)
	return status, out
}

func (me *mcpRestEnv) putGlobalMCP(content string) {
	me.t.Helper()
	_, err := me.home.Put(context.Background(), agentcfg.MCPFile, []byte(content), 0, nil)
	require.NoError(me.t, err)
}

func (me *mcpRestEnv) project(name string) string {
	me.t.Helper()
	id := ids.New("prj")
	require.NoError(me.t, me.env.st.Q.CreateProject(context.Background(), db.CreateProjectParams{ID: id, Name: name, CreatedAt: 1, UpdatedAt: 1}))
	return id
}

// mcpURL 是假 MCP 服务器的地址，key 是它的路由键。
func (me *mcpRestEnv) mcpURL() string { return me.as.srv.URL + "/mcp" }

func (me *mcpRestEnv) key() string {
	me.t.Helper()
	c, err := agentcfg.MCPCanonical(me.mcpURL())
	require.NoError(me.t, err)
	return agentcfg.MCPRouteKey(c)
}

func mcpErrCode(t *testing.T, body []byte) string {
	t.Helper()
	var e struct{ Code string }
	require.NoError(t, json.Unmarshal(body, &e), string(body))
	return e.Code
}

// putMcpOAuthClient 只放行主人的网页会话（非恢复会话）与设备；响应只有 hasSecret，任何地方都不回显 secret。
func TestMcpOAuthPutClient(t *testing.T) {
	me := newMcpRestEnv(t)
	me.putGlobalMCP(`{"mcpServers":{"fake":{"type":"http","url":"` + me.mcpURL() + `","oauth":{}}}}`)
	key := me.key()
	const secret = "SENTINEL-client-secret"
	path := "/api/v1/mcp/oauth/" + key + "/client"
	in := map[string]any{"clientId": "owner-cid", "clientSecret": secret}

	resp, body := me.do("recovery", "PUT", path, in)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))
	resp, body = me.do("", "PUT", path, in)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))
	status, out := me.assistant("PUT", path, in)
	assert.Equal(t, http.StatusForbidden, status, string(out))
	assert.Equal(t, "forbidden", mcpErrCode(t, out))

	resp, body = me.do("web", "PUT", path, in)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), secret)
	var srv apigen.McpOAuthServer
	require.NoError(t, json.Unmarshal(body, &srv))
	assert.Equal(t, key, srv.Key)
	require.NotNil(t, srv.Client)
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientOwner, ClientID: "owner-cid", HasSecret: true}, *srv.Client)

	// 设备可登记；省略 secret 且 clientId 没变时保留原密文
	resp, body = me.do("device", "PUT", path, map[string]any{"clientId": "owner-cid"})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &srv))
	assert.True(t, srv.Client.HasSecret)

	resp, body = me.do("web", "GET", "/api/v1/mcp/oauth", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), secret)
	assert.Contains(t, string(body), `"hasSecret":true`)

	resp, body = me.do("web", "PUT", "/api/v1/mcp/oauth/o0000000000000000/client", in)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, string(body))
}

// authorize：未知 key 404、助手 403；回调用伪造的 state 或重放同一个 state 都 302 回设置页带 error；成功 302 带 authorized=<key>。
func TestMcpOAuthAuthorizeAndCallback(t *testing.T) {
	me := newMcpRestEnv(t)
	me.putGlobalMCP(`{"mcpServers":{"fake":{"type":"http","url":"` + me.mcpURL() + `","oauth":{}}}}`)
	key := me.key()

	resp, body := me.do("web", "POST", "/api/v1/mcp/oauth/o0000000000000000/authorize", nil)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, string(body))
	assert.Equal(t, "not_found", mcpErrCode(t, body))
	status, out := me.assistant("POST", "/api/v1/mcp/oauth/"+key+"/authorize", nil)
	assert.Equal(t, http.StatusForbidden, status, string(out))

	callback := func(q url.Values) string {
		t.Helper()
		resp, body := me.do("", "GET", "/api/v1/public/mcp/oauth/callback?"+q.Encode(), nil)
		require.Equal(t, http.StatusFound, resp.StatusCode, string(body))
		return resp.Header.Get("Location")
	}
	settings := h2PublicURL + "/settings/mcp?"
	assert.Equal(t, settings+"error=state_invalid", callback(url.Values{"code": {"x"}, "state": {"forged"}}))
	assert.Equal(t, settings+"error=access_denied", callback(url.Values{"error": {"access_denied"}, "state": {"forged"}}))

	resp, body = me.do("web", "POST", "/api/v1/mcp/oauth/"+key+"/authorize", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var res apigen.McpOAuthAuthorizeResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.True(t, strings.HasPrefix(res.AuthorizeURL, me.as.srv.URL+"/authorize?"), res.AuthorizeURL)
	code, state := me.as.approve(t, res.AuthorizeURL)
	require.NotEmpty(t, state)

	ok := url.Values{"code": {code}, "state": {state}}
	assert.Equal(t, settings+"authorized="+key, callback(ok))
	assert.Equal(t, settings+"error=state_invalid", callback(ok), "state 只能用一次")

	resp, body = me.do("web", "GET", "/api/v1/mcp/oauth", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var list apigen.McpOAuthServerList
	require.NoError(t, json.Unmarshal(body, &list))
	require.Len(t, list.Servers, 1)
	assert.Equal(t, apigen.McpOAuthOk, list.Servers[0].Status)
	assert.NotContains(t, string(body), "SENTINEL", "列表不含令牌")
}

// 手动回调：putMcpOAuthClient 设 callbackMode=manual 后授权结果 manual 为真、回调是该服务器的 loopback 地址；
// 公开回调入口拒收这次的 state 且不消费；粘贴接口只放行主人，错链接 400 且不消费，正确链接完成授权并回服务器。
func TestMcpOAuthManualCallback(t *testing.T) {
	me := newMcpRestEnv(t)
	me.putGlobalMCP(`{"mcpServers":{"fake":{"type":"http","url":"` + me.mcpURL() + `","oauth":{}}}}`)
	key := me.key()
	loopback := mcpauth.LoopbackCallbackURL(key)

	resp, body := me.do("web", "PUT", "/api/v1/mcp/oauth/"+key+"/client", map[string]any{"clientId": "", "callbackMode": "manual"})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var srv apigen.McpOAuthServer
	require.NoError(t, json.Unmarshal(body, &srv))
	assert.Equal(t, apigen.McpOAuthCallback{Mode: apigen.McpCallbackManual, LoopbackRedirectURI: loopback,
		PublicRedirectURI: new(h2PublicURL + mcpauth.CallbackPath)}, srv.Callback)

	resp, body = me.do("web", "POST", "/api/v1/mcp/oauth/"+key+"/authorize", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var res apigen.McpOAuthAuthorizeResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.True(t, res.Manual)
	assert.Equal(t, loopback, res.RedirectURI)
	code, state := me.as.approve(t, res.AuthorizeURL)
	q := url.Values{"code": {code}, "state": {state}}

	resp, body = me.do("", "GET", "/api/v1/public/mcp/oauth/callback?"+q.Encode(), nil)
	require.Equal(t, http.StatusFound, resp.StatusCode, string(body))
	assert.Equal(t, h2PublicURL+"/settings/mcp?error=state_invalid", resp.Header.Get("Location"))

	path := "/api/v1/mcp/oauth/" + key + "/callback"
	link := map[string]any{"callbackUrl": loopback + "?" + q.Encode()}
	status, out := me.assistant("POST", path, link)
	assert.Equal(t, http.StatusForbidden, status, string(out))
	resp, body = me.do("recovery", "POST", path, link)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))
	resp, body = me.do("web", "POST", path, map[string]any{"callbackUrl": h2PublicURL + mcpauth.CallbackPath + "?" + q.Encode()})
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))
	assert.Equal(t, "callback_invalid", mcpErrCode(t, body))

	resp, body = me.do("web", "POST", path, link)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &srv))
	assert.Equal(t, apigen.McpOAuthOk, srv.Status)
	assert.NotContains(t, string(body), "SENTINEL", "响应不含令牌")
	resp, body = me.do("web", "POST", path, link)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))
	assert.Equal(t, "state_invalid", mcpErrCode(t, body))
}

// putMcpOAuthClient 带非法 callbackMode：400 invalid_request，且什么都不写（主人登记的客户端、令牌与回调方式都不变）。
func TestMcpOAuthPutClientInvalidModeWritesNothing(t *testing.T) {
	me := newMcpRestEnv(t)
	me.putGlobalMCP(`{"mcpServers":{"fake":{"type":"http","url":"` + me.mcpURL() + `","oauth":{}}}}`)
	key := me.key()
	path := "/api/v1/mcp/oauth/" + key + "/client"
	resp, body := me.do("web", "PUT", path, map[string]any{"clientId": "owner-cid"})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	resp, body = me.do("web", "POST", "/api/v1/mcp/oauth/"+key+"/authorize", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var res apigen.McpOAuthAuthorizeResult
	require.NoError(t, json.Unmarshal(body, &res))
	code, state := me.as.approve(t, res.AuthorizeURL)
	resp, body = me.do("", "GET", "/api/v1/public/mcp/oauth/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil)
	require.Equal(t, http.StatusFound, resp.StatusCode, string(body))
	require.Equal(t, h2PublicURL+"/settings/mcp?authorized="+key, resp.Header.Get("Location"))

	resp, body = me.do("web", "PUT", path, map[string]any{"clientId": "", "callbackMode": "bad"})
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))
	assert.Equal(t, "invalid_request", mcpErrCode(t, body))

	resp, body = me.do("web", "GET", "/api/v1/mcp/oauth", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var list apigen.McpOAuthServerList
	require.NoError(t, json.Unmarshal(body, &list))
	require.Len(t, list.Servers, 1)
	srv := list.Servers[0]
	assert.Equal(t, apigen.McpOAuthOk, srv.Status, "令牌没被清掉")
	require.NotNil(t, srv.Client)
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientOwner, ClientID: "owner-cid"}, *srv.Client)
	assert.Equal(t, apigen.McpCallbackAuto, srv.Callback.Mode)
}

// putMcpServer：名字、URL、字段组合的校验；同名 409；写入对应层的 mcp.json 并保留原有内容；oauth 条目返回规范 URL 的路由键。
func TestPutMcpServer(t *testing.T) {
	me := newMcpRestEnv(t)
	const existing = `{"mcpServers":{"keep":{"type":"http","url":"https://keep.example/mcp","headers":{"X-A":"${A}"}}},"disabledServers":["x"]}`
	me.putGlobalMCP(existing)
	prj := me.project("alpha")
	put := func(name string, in map[string]any) (int, []byte) {
		t.Helper()
		resp, body := me.do("web", "PUT", "/api/v1/mcp/servers/"+name, in)
		return resp.StatusCode, body
	}
	global := map[string]any{"layer": "global", "url": "https://new.example/mcp"}

	for _, name := range []string{"bad.name", strings.Repeat("a", 65)} {
		status, body := put(name, global)
		assert.Equal(t, http.StatusBadRequest, status, name)
		assert.Equal(t, "invalid_request", mcpErrCode(t, body), name)
	}
	for _, in := range []map[string]any{
		{"layer": "global", "url": "ftp://x.example/mcp"},
		{"layer": "global", "url": "not a url"},
		{"layer": "global", "url": "https://new.example/mcp", "clientId": "cid"},
		{"layer": "global", "url": "https://new.example/mcp", "oauth": false, "scope": "read"},
		{"layer": "project", "url": "https://new.example/mcp"},
	} {
		status, body := put("svc", in)
		assert.Equal(t, http.StatusBadRequest, status, "%v: %s", in, body)
		assert.Equal(t, "invalid_request", mcpErrCode(t, body), "%v", in)
	}
	status, body := put("svc", map[string]any{"layer": "project", "projectId": "prj_missing", "url": "https://new.example/mcp"})
	assert.Equal(t, http.StatusNotFound, status, string(body))

	status, body = put("keep", global)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Equal(t, "already_exists", mcpErrCode(t, body))

	// 全局层：静态条目，不带 key；原有条目与其它顶层键原样保留
	status, body = put("plain", map[string]any{"layer": "global", "url": "https://plain.example/mcp", "transport": "sse"})
	require.Equal(t, http.StatusOK, status, string(body))
	var res apigen.McpServerWriteResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, apigen.McpServerWriteResult{Layer: "global", Name: "plain"}, res)
	content, _, err := me.home.Get(agentcfg.MCPFile)
	require.NoError(t, err)
	var doc struct {
		MCPServers      map[string]json.RawMessage `json:"mcpServers"`
		DisabledServers []string                   `json:"disabledServers"`
	}
	require.NoError(t, json.Unmarshal(content, &doc))
	assert.Equal(t, []string{"x"}, doc.DisabledServers)
	assert.JSONEq(t, `{"type":"http","url":"https://keep.example/mcp","headers":{"X-A":"${A}"}}`, string(doc.MCPServers["keep"]))
	assert.JSONEq(t, `{"type":"sse","url":"https://plain.example/mcp"}`, string(doc.MCPServers["plain"]))

	// 项目层：oauth 条目带 clientId / scope，key 是规范 URL 的路由键；全局层不受影响
	const raw = "HTTPS://MCP.Example.com:443/mcp/"
	status, body = put("ext", map[string]any{"layer": "project", "projectId": prj, "url": raw, "oauth": true, "clientId": "cid-1", "scope": "read"})
	require.Equal(t, http.StatusOK, status, string(body))
	require.NoError(t, json.Unmarshal(body, &res))
	canonical, err := agentcfg.MCPCanonical(raw)
	require.NoError(t, err)
	wantKey := agentcfg.MCPRouteKey(canonical)
	assert.Equal(t, apigen.McpServerWriteResult{Layer: "project", ProjectID: &prj, Name: "ext", Key: &wantKey}, res)
	ph, err := me.projects.For(prj)
	require.NoError(t, err)
	content, _, err = ph.Get(agentcfg.MCPFile)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(content, &doc))
	assert.JSONEq(t, `{"type":"http","url":"`+raw+`","oauth":{"clientId":"cid-1","scope":"read"}}`, string(doc.MCPServers["ext"]))
	content, _, err = me.home.Get(agentcfg.MCPFile)
	require.NoError(t, err)
	assert.NotContains(t, string(content), "ext")

	status, body = put("ext", map[string]any{"layer": "project", "projectId": prj, "url": "https://other.example/mcp"})
	assert.Equal(t, http.StatusConflict, status, string(body))

	// 新增的 OAuth 服务器出现在授权列表里，引用指向该项目
	resp, body := me.do("web", "GET", "/api/v1/mcp/oauth", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var list apigen.McpOAuthServerList
	require.NoError(t, json.Unmarshal(body, &list))
	require.Len(t, list.Servers, 1)
	assert.Equal(t, wantKey, list.Servers[0].Key)
	assert.Equal(t, canonical, list.Servers[0].ServerURL)
	assert.Equal(t, []apigen.McpServerRef{{Layer: apigen.McpLayerProject, ProjectID: &prj, Name: "ext"}}, list.Servers[0].Refs)
	require.NotNil(t, list.Servers[0].Client)
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientConfig, ClientID: "cid-1"}, *list.Servers[0].Client)
}
