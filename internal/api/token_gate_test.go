package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/schema"
)

// M38 S6 安全回归：访问令牌在认证层默认拒绝（docs/plan-m38.md 已定决策 2、步骤 S6）。

// gateEnv 是一套带真实鉴权中间件（含令牌闸门）的控制面，挂上 App 会话兑换与 /git/；handler 是 NewRouter 的结果。
type gateEnv struct {
	*h2Env
	handler http.Handler
	mounts  map[string]bool
	tokenID string
	token   string
}

func newGateEnv(t *testing.T) *gateEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := auth.NewService(st, dir, h2PublicURL)
	require.NoError(t, err)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	e := &h2Env{t: t, st: st, dataDir: dir, svc: svc, tickets: auth.NewTickets()}
	s.Auth = &api.AuthDeps{Service: svc, Tickets: e.tickets}
	s.Mounts = map[string]http.Handler{api.AppSessionPath: s.AppSessionHandler(), "/git/*": s.GitHandler()}
	mounts := map[string]bool{}
	for p := range s.Mounts {
		mounts[p] = true
	}
	h := api.NewRouter(s)
	e.srv = httptest.NewServer(h)
	t.Cleanup(e.srv.Close)
	// 三种作用域齐全、不限项目的有效令牌：白名单之外的拒绝只能来自闸门，而不是作用域或项目
	row, tok, err := svc.CreateAccessToken(ctx, auth.AccessTokenInput{Name: "gate", Scopes: extScopes, ExpiresIn: auth.AccessTokenDefaultTTL})
	require.NoError(t, err)
	return &gateEnv{h2Env: e, handler: h, mounts: mounts, tokenID: row.ID, token: tok}
}

// gateThreadID 是合法形状的线程 id：白名单的 `{id}` 段只认这种形态，拿它填所有路径参数，白名单外的路由也最像能过闸门的请求。
const gateThreadID = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"

var routeParamRe = regexp.MustCompile(`\{[^}]+\}`)

// fillRoute 把 chi 路由模板里的路径参数换成占位值，通配 `*` 换成一段普通路径。
func fillRoute(route string) string {
	p := routeParamRe.ReplaceAllString(route, gateThreadID)
	if strings.HasSuffix(p, "/*") {
		p = strings.TrimSuffix(p, "*") + "x"
	}
	return p
}

// externalSpecOps 读内嵌规格里 tag 为 external 的操作：operationId → "METHOD 路径模板"。
func externalSpecOps(t *testing.T) map[string]string {
	t.Helper()
	var doc struct {
		Paths map[string]map[string]yaml.Node `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(schema.OpenAPI, &doc))
	out := map[string]string{}
	for path, item := range doc.Paths {
		for method, node := range item {
			var op struct {
				OperationID string   `yaml:"operationId"`
				Tags        []string `yaml:"tags"`
			}
			if node.Decode(&op) != nil || op.OperationID == "" {
				continue
			}
			if slices.Contains(op.Tags, "external") {
				out[op.OperationID] = strings.ToUpper(method) + " " + path
			}
		}
	}
	return out
}

// TestAccessTokenDefaultDeny 遍历生成的全部路由：除公开路径外，白名单之外的每条对令牌主体都回 403 token_forbidden；
// 白名单恰好是规格里四个 external 操作，并且每一条都在路由表里。日后新增接口而没写进白名单，它对令牌就是拒绝的；
// 把新接口误加进白名单，集合比较会失败。
func TestAccessTokenDefaultDeny(t *testing.T) {
	e := newGateEnv(t)
	routes, ok := e.handler.(chi.Routes)
	require.True(t, ok, "NewRouter 返回 chi 路由")

	white := map[string]string{}
	for _, rt := range auth.TokenRoutes() {
		white[rt.Op] = rt.Method + " " + rt.Pattern
	}
	assert.Equal(t, externalSpecOps(t), white, "白名单恰好是规格里的四个 external 操作")
	require.Len(t, white, 4)

	walked := map[string]bool{}
	checked, public := 0, 0
	require.NoError(t, chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		walked[method+" "+route] = true
		if route == "/*" || e.mounts[route] {
			return nil // SPA 回落与 Mounts 在鉴权组之外（Mounts 各自鉴权，见 TestAccessTokenOtherEntries）
		}
		path := fillRoute(route)
		req := httptest.NewRequest(method, path, nil)
		if api.PublicRequest(req) {
			public++
			return nil
		}
		req.Header.Set("Authorization", "Bearer "+e.token)
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		code := (h2Resp{body: rec.Body.Bytes()}).code(t)
		if _, ok := auth.TokenRoute(method, req.URL); ok {
			assert.False(t, rec.Code == http.StatusForbidden && (code == "token_forbidden" || code == "insufficient_scope"),
				"白名单里的 %s %s 不该被闸门拒绝：%d %s", method, route, rec.Code, rec.Body)
			return nil
		}
		checked++
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s: %s", method, route, rec.Body)
		assert.Equal(t, "token_forbidden", code, "%s %s", method, route)
		return nil
	}))
	for op, rt := range white {
		assert.True(t, walked[rt], "白名单里的 %s（%s）不在路由表里", op, rt)
	}
	assert.Greater(t, checked, 400, "遍历到了生成的全部接口")
	assert.Positive(t, public)

	// 拒绝写 denied 审计，每令牌每分钟最多一条
	rows, err := e.st.Q.ListAccessTokenAudit(context.Background(), db.ListAccessTokenAuditParams{TokenID: &e.tokenID, Before: 1<<63 - 1, Limit: 1000})
	require.NoError(t, err)
	assert.Len(t, auditsOf(rows, auth.AuditDenied), 1)
}

// WebSocket：令牌换不到票据（ws-ticket 403），/api/v1/ws 只认票据（见 internal/realtime 的 Token 测试）。
func TestAccessTokenWsTicketDenied(t *testing.T) {
	e := newGateEnv(t)
	r := e.do("POST", "/api/v1/ws-ticket", bearer(e.token), nil)
	assert.Equal(t, http.StatusForbidden, r.status, string(r.body))
	assert.Equal(t, "token_forbidden", r.code(t))
	assert.NotContains(t, string(r.body), "owt_")

	// 对照：网页会话照常换得到
	r = e.do("POST", "/api/v1/ws-ticket", web(e.webSession()), nil)
	assert.Equal(t, http.StatusOK, r.status, string(r.body))
}

// 其余入口：createAppSession 403、/auth/app 兑换不到会话、/git/ 403、令牌管理接口 403。
func TestAccessTokenOtherEntries(t *testing.T) {
	e := newGateEnv(t)
	cred := bearer(e.token)

	r := e.do("POST", "/api/v1/auth/app-session", cred, nil)
	assert.Equal(t, http.StatusForbidden, r.status, string(r.body))
	assert.Equal(t, "token_forbidden", r.code(t))

	// /auth/app 只认一次性码：带令牌、拿令牌当码都换不到会话 Cookie
	for _, code := range []string{"", e.token} {
		req, err := http.NewRequest("GET", e.srv.URL+api.AppSessionPath+"?code="+url.QueryEscape(code), nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+e.token)
		resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusFound, resp.StatusCode)
		for _, c := range resp.Cookies() {
			assert.NotEqual(t, auth.CookieName, c.Name, "不签发会话")
		}
	}

	r = e.do("GET", "/git/prj_01JCZ000000000000000000000.git/info/refs?service=git-upload-pack", cred, nil)
	assert.Equal(t, http.StatusForbidden, r.status, string(r.body))
	assert.Empty(t, r.header.Values("WWW-Authenticate"))

	for _, req := range []struct{ method, path string }{
		{"GET", "/api/v1/access-tokens"},
		{"POST", "/api/v1/access-tokens"},
		{"DELETE", "/api/v1/access-tokens/" + e.tokenID},
		{"GET", "/api/v1/access-tokens/audit"},
	} {
		r = e.do(req.method, req.path, cred, map[string]any{"name": "x", "scopes": allScopes})
		assert.Equal(t, http.StatusForbidden, r.status, "%s %s: %s", req.method, req.path, r.body)
		assert.Equal(t, "token_forbidden", r.code(t), "%s %s", req.method, req.path)
	}
	row, err := e.st.Q.GetAccessToken(context.Background(), e.tokenID)
	require.NoError(t, err)
	assert.Nil(t, row.RevokedAt, "令牌不能吊销自己")
}
