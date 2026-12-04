package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// tokenEnv 是访问令牌管理接口的测试环境：真实鉴权中间件与 auth.Service，另有进程内入口（助手主体）。
type tokenEnv struct {
	*h2Env
	in *api.Internal
}

func newTokenEnv(t *testing.T) *tokenEnv {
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
	s.Auth = &api.AuthDeps{Service: svc}
	e := &h2Env{t: t, st: st, dataDir: dir, svc: svc}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(e.srv.Close)
	return &tokenEnv{h2Env: e, in: api.NewInternal(s)}
}

// verifiedSession 签发一条完整网页会话并记作此刻刚验证过身份（等同 reauth 之后）。
func (e *tokenEnv) verifiedSession() string {
	e.t.Helper()
	sess := e.webSession()
	e.reauth(sess)
	return sess
}

func (e *tokenEnv) reauth(sess string) {
	e.t.Helper()
	now := time.Now().UnixMilli()
	require.NoError(e.t, e.st.Q.TouchWebSessionVerified(context.Background(), db.TouchWebSessionVerifiedParams{VerifiedAt: &now, IDHash: ids.Hash(sess)}))
}

func web(sess string) h2Cred { return h2Cred{cookie: sess, csrf: true} }

var allScopes = []string{"threads:write", "threads.meta:read", "threads.contents:read"}

// createToken 以已验证的网页会话新建令牌，返回响应。
func (e *tokenEnv) createToken(sess, name string) (apigen.AccessTokenCreated, h2Resp) {
	e.t.Helper()
	r := e.do("POST", "/api/v1/access-tokens", web(sess), map[string]any{"name": name, "scopes": allScopes})
	var out apigen.AccessTokenCreated
	if r.status == http.StatusCreated {
		r.json(e.t, &out)
	}
	return out, r
}

// 网页会话没有近期验证时，创建与吊销回 403 reauth_required；验证之后成功。
func TestAccessTokenRequiresReauth(t *testing.T) {
	e := newTokenEnv(t)
	sess := e.webSession()

	_, r := e.createToken(sess, "ci")
	require.Equal(t, http.StatusForbidden, r.status, string(r.body))
	assert.Equal(t, "reauth_required", r.code(t))

	e.reauth(sess)
	created, r := e.createToken(sess, "ci")
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	assert.Equal(t, "ci", created.Token.Name)
	assert.ElementsMatch(t, []apigen.AccessTokenScope{apigen.AccessTokenScopeThreadsWrite, apigen.AccessTokenScopeThreadsMetaRead,
		apigen.AccessTokenScopeThreadsContentsRead}, created.Token.Scopes)
	assert.False(t, created.Token.ProjectScoped)
	assert.InDelta(t, time.Now().Add(90*24*time.Hour).UnixMilli(), created.Token.ExpiresAt, float64(time.Minute.Milliseconds()), "缺省 90 天")

	stale := e.webSession()
	old := time.Now().Add(-6 * time.Minute).UnixMilli()
	require.NoError(t, e.st.Q.TouchWebSessionVerified(context.Background(), db.TouchWebSessionVerifiedParams{VerifiedAt: &old, IDHash: ids.Hash(stale)}))
	r = e.do("DELETE", "/api/v1/access-tokens/"+created.Token.ID, web(stale), nil)
	require.Equal(t, http.StatusForbidden, r.status, string(r.body))
	assert.Equal(t, "reauth_required", r.code(t))

	e.reauth(stale)
	r = e.do("DELETE", "/api/v1/access-tokens/"+created.Token.ID, web(stale), nil)
	require.Equal(t, http.StatusNoContent, r.status, string(r.body))
	r = e.do("DELETE", "/api/v1/access-tokens/"+created.Token.ID, web(stale), nil)
	assert.Equal(t, http.StatusNoContent, r.status, "幂等")
	r = e.do("DELETE", "/api/v1/access-tokens/tok_01JCZ00000000000000000NONE", web(stale), nil)
	assert.Equal(t, http.StatusNotFound, r.status)

	// 请求校验
	for _, body := range []map[string]any{
		{"name": "x", "scopes": []string{"admin"}},
		{"name": "x", "scopes": []string{}},
		{"name": " ", "scopes": allScopes},
		{"name": "x", "scopes": allScopes, "expiresInDays": 0},
		{"name": "x", "scopes": allScopes, "expiresInDays": 366},
		{"name": "x", "scopes": allScopes, "projectIds": []string{}},
		{"name": "x", "scopes": allScopes, "projectIds": []string{"prj_01JCZ00000000000000000NONE"}},
	} {
		r = e.do("POST", "/api/v1/access-tokens", web(sess), body)
		assert.Equal(t, http.StatusBadRequest, r.status, "%v: %s", body, r.body)
	}
}

// App 会话、设备令牌、恢复会话与访问令牌调用四个管理接口都回 403。
func TestAccessTokenAdminRejectsOtherPrincipals(t *testing.T) {
	e := newTokenEnv(t)
	ctx := context.Background()
	created, r := e.createToken(e.verifiedSession(), "ci")
	require.Equal(t, http.StatusCreated, r.status, string(r.body))

	dev, devTok, err := auth.CreateDevice(ctx, e.st, "phone", "mobile", "ios")
	require.NoError(t, err)
	app := e.verifiedSession()
	_, err = e.st.DB.ExecContext(ctx, `UPDATE web_sessions SET device_id = ? WHERE id_hash = ?`, dev.ID, ids.Hash(app))
	require.NoError(t, err)
	recovery := "ows_recovery_test"
	now := time.Now()
	require.NoError(t, e.st.Q.CreateWebSession(ctx, db.CreateWebSessionParams{IDHash: ids.Hash(recovery), Kind: "recovery",
		CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(time.Hour).UnixMilli(), LastSeenAt: now.UnixMilli(), VerifiedAt: new(now.UnixMilli())}))

	ops := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/access-tokens", nil},
		{"POST", "/api/v1/access-tokens", map[string]any{"name": "x", "scopes": allScopes}},
		{"GET", "/api/v1/access-tokens/audit", nil},
		{"DELETE", "/api/v1/access-tokens/" + created.Token.ID, nil},
	}
	for name, cred := range map[string]h2Cred{
		"app":      web(app),
		"device":   {bearer: devTok},
		"recovery": web(recovery),
		"token":    {bearer: created.Secret},
	} {
		for _, op := range ops {
			r := e.do(op.method, op.path, cred, op.body)
			assert.Equal(t, http.StatusForbidden, r.status, "%s %s %s: %s", name, op.method, op.path, r.body)
		}
	}
	got, err := e.st.Q.GetAccessToken(ctx, created.Token.ID)
	require.NoError(t, err)
	assert.Nil(t, got.RevokedAt, "被拒的吊销没有生效")
	n, err := e.st.Q.CountActiveAccessTokens(ctx, now.UnixMilli())
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "被拒的创建没有落库")
}

// 明文只出现在创建响应里；列表与审计里只有 hint，没有明文与哈希。
func TestAccessTokenSecretShownOnce(t *testing.T) {
	e := newTokenEnv(t)
	ctx := context.Background()
	sess := e.verifiedSession()
	_, err := e.st.DB.ExecContext(ctx,
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_01JCZ0000000000000000000AA', 'a', 0, 1, 1)`)
	require.NoError(t, err)
	r := e.do("POST", "/api/v1/access-tokens", web(sess), map[string]any{"name": "scoped", "scopes": []string{"threads:write"},
		"projectIds": []string{"prj_01JCZ0000000000000000000AA"}, "expiresInDays": 7})
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	var created apigen.AccessTokenCreated
	r.json(t, &created)
	require.True(t, strings.HasPrefix(created.Secret, "oat_"))
	assert.Equal(t, created.Secret[len(created.Secret)-4:], created.Token.Hint)
	assert.True(t, created.Token.ProjectScoped)
	assert.Equal(t, []string{"prj_01JCZ0000000000000000000AA"}, created.Token.ProjectIds)
	assert.InDelta(t, time.Now().Add(7*24*time.Hour).UnixMilli(), created.Token.ExpiresAt, float64(time.Minute.Milliseconds()))
	secretPart := strings.TrimPrefix(created.Secret, "oat_")
	hash := ids.Hash(created.Secret)
	assert.NotContains(t, string(r.body), hash)

	list := e.do("GET", "/api/v1/access-tokens", web(sess), nil)
	require.Equal(t, http.StatusOK, list.status, string(list.body))
	audit := e.do("GET", "/api/v1/access-tokens/audit", web(sess), nil)
	require.Equal(t, http.StatusOK, audit.status, string(audit.body))
	for name, resp := range map[string]h2Resp{"list": list, "audit": audit} {
		assert.NotContains(t, string(resp.body), secretPart, name)
		assert.NotContains(t, string(resp.body), hash, name)
	}
	var tokens apigen.AccessTokenList
	list.json(t, &tokens)
	require.Len(t, tokens.Tokens, 1)
	assert.Equal(t, created.Token, tokens.Tokens[0])
	var entries apigen.AccessTokenAuditList
	audit.json(t, &entries)
	require.Len(t, entries.Entries, 1)
	assert.Equal(t, apigen.AccessTokenAuditTokenCreated, entries.Entries[0].Action)
	assert.Equal(t, created.Token.ID, entries.Entries[0].TokenID)

	// 项目全被删除后仍标为限定项目，projectIds 为空
	_, err = e.st.DB.ExecContext(ctx, `DELETE FROM projects`)
	require.NoError(t, err)
	var after apigen.AccessTokenList
	e.do("GET", "/api/v1/access-tokens", web(sess), nil).json(t, &after)
	assert.True(t, after.Tokens[0].ProjectScoped)
	assert.Empty(t, after.Tokens[0].ProjectIds)
}

// 第 51 个有效令牌回 409 token_limit；吊销一个之后可以再建。
func TestAccessTokenLimitReached(t *testing.T) {
	e := newTokenEnv(t)
	sess := e.verifiedSession()
	var first apigen.AccessToken
	for i := range auth.MaxActiveAccessTokens {
		c, r := e.createToken(sess, "t")
		require.Equal(t, http.StatusCreated, r.status, "%d: %s", i, r.body)
		if i == 0 {
			first = c.Token
		}
	}
	_, r := e.createToken(sess, "t")
	require.Equal(t, http.StatusConflict, r.status, string(r.body))
	assert.Equal(t, "token_limit", r.code(t))

	require.Equal(t, http.StatusNoContent, e.do("DELETE", "/api/v1/access-tokens/"+first.ID, web(sess), nil).status)
	_, r = e.createToken(sess, "t")
	assert.Equal(t, http.StatusCreated, r.status, string(r.body))
}

// 吊销即时生效：同一令牌的下一个请求回 401。
func TestAccessTokenRevokeImmediate(t *testing.T) {
	e := newTokenEnv(t)
	sess := e.verifiedSession()
	created, r := e.createToken(sess, "ci")
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	ext := "/api/v1/external/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"

	r = e.do("GET", ext, h2Cred{bearer: created.Secret}, nil)
	assert.Equal(t, http.StatusNotImplemented, r.status, "过了闸门，对外接口本步尚未实现：%s", r.body)

	require.Equal(t, http.StatusNoContent, e.do("DELETE", "/api/v1/access-tokens/"+created.Token.ID, web(sess), nil).status)
	r = e.do("GET", ext, h2Cred{bearer: created.Secret}, nil)
	assert.Equal(t, http.StatusUnauthorized, r.status, string(r.body))
	assert.Equal(t, "unauthorized", r.code(t))

	var tokens apigen.AccessTokenList
	e.do("GET", "/api/v1/access-tokens", web(sess), nil).json(t, &tokens)
	require.Len(t, tokens.Tokens, 1)
	assert.NotNil(t, tokens.Tokens[0].RevokedAt, "列表含已吊销的令牌")
}

// D4：助手能列出与看审计，经进程内入口吊销成功且不要求重新验证；助手不能创建。
func TestAccessTokenAssistant(t *testing.T) {
	e := newTokenEnv(t)
	ctx := context.Background()
	sess := e.verifiedSession()
	created, r := e.createToken(sess, "ci")
	require.Equal(t, http.StatusCreated, r.status, string(r.body))

	status, _, out, _ := e.in.Do(ctx, "T-x", "GET", "/api/v1/access-tokens", "", nil, 1<<20)
	require.Equal(t, http.StatusOK, status, string(out))
	assert.Contains(t, string(out), created.Token.ID)
	assert.NotContains(t, string(out), strings.TrimPrefix(created.Secret, "oat_"))

	status, _, out, _ = e.in.Do(ctx, "T-x", "POST", "/api/v1/access-tokens", "application/json", []byte(`{"name":"x","scopes":["threads:write"]}`), 1<<20)
	assert.Equal(t, http.StatusForbidden, status, string(out))

	status, _, out, _ = e.in.Do(ctx, "T-x", "DELETE", "/api/v1/access-tokens/"+created.Token.ID, "", nil, 1<<20)
	require.Equal(t, http.StatusNoContent, status, string(out))
	got, err := e.st.Q.GetAccessToken(ctx, created.Token.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.RevokedAt)

	status, _, out, _ = e.in.Do(ctx, "T-x", "GET", "/api/v1/access-tokens/audit?token="+created.Token.ID+"&limit=1", "", nil, 1<<20)
	require.Equal(t, http.StatusOK, status, string(out))
	var page apigen.AccessTokenAuditList
	require.NoError(t, json.Unmarshal(out, &page))
	require.Len(t, page.Entries, 1)
	assert.Equal(t, apigen.AccessTokenAuditTokenRevoked, page.Entries[0].Action)
	assert.Equal(t, "by=assistant", page.Entries[0].Detail)
	require.NotNil(t, page.NextBefore, "还有更早的 token_created")

	status, _, out, _ = e.in.Do(ctx, "T-x", "GET", "/api/v1/access-tokens/audit?limit=201", "", nil, 1<<20)
	assert.Equal(t, http.StatusBadRequest, status, string(out))
}
