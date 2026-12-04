package auth

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenGateScopes(t *testing.T) {
	all, err := ParseScopes([]string{"threads:write", "threads.meta:read", "threads.contents:read", "threads:write"})
	require.NoError(t, err)
	assert.Equal(t, scopeAll, all)
	assert.Equal(t, []string{"threads.contents:read", "threads.meta:read", "threads:write"}, all.Strings())
	for _, s := range []Scope{ScopeThreadsWrite, ScopeThreadsMetaRead, ScopeThreadsContentsRead, ScopeThreadsWrite | ScopeThreadsContentsRead} {
		back, err := ParseScopes(s.Strings())
		require.NoError(t, err)
		assert.Equal(t, s, back, "往返")
	}
	_, err = ParseScopes([]string{"threads:write", "admin"})
	assert.Error(t, err)
	none, err := ParseScopes(nil)
	require.NoError(t, err)
	assert.Zero(t, none)
	assert.Equal(t, []string{}, none.Strings())
	assert.True(t, all.Has(ScopeThreadsWrite|ScopeThreadsMetaRead))
	assert.False(t, ScopeThreadsWrite.Has(ScopeThreadsWrite|ScopeThreadsMetaRead))

	r := TokenRoutes()
	r[0].Pattern = "/x"
	assert.Equal(t, "/api/v1/external/threads", tokenRoutes[0].Pattern, "TokenRoutes 返回副本")
}

func TestTokenGateRoute(t *testing.T) {
	base := "/api/v1/external/threads"
	id := testThreadID
	for _, c := range []struct {
		method, target string
		need           Scope
	}{
		{http.MethodPost, base, ScopeThreadsWrite},
		{http.MethodGet, base + "/" + id, ScopeThreadsMetaRead},
		{http.MethodGet, base + "/" + id + "/messages?cursor=abc&limit=5", ScopeThreadsContentsRead},
		{http.MethodPost, base + "/" + id + "/messages", ScopeThreadsWrite},
	} {
		u, err := url.Parse(c.target)
		require.NoError(t, err)
		need, ok := TokenRoute(c.method, u)
		assert.True(t, ok, c.target)
		assert.Equal(t, c.need, need, c.target)
	}
	for _, c := range []struct{ method, target string }{
		{http.MethodGet, base},                                            // 白名单里没有列线程
		{http.MethodPut, base + "/" + id},                                 // 方法不对
		{http.MethodDelete, base + "/" + id},                              //
		{http.MethodHead, base + "/" + id},                                //
		{http.MethodPost, base + "/"},                                     // 尾斜杠
		{http.MethodGet, base + "/" + id + "/"},                           //
		{http.MethodGet, base + "/" + id + "/messages/x"},                 // 多一段
		{http.MethodGet, base + "/" + strings.ToUpper(id)},                // {id} 只认小写 UUID
		{http.MethodGet, base + "/" + strings.TrimPrefix(id, "T-")},       // 缺 T-
		{http.MethodGet, base + "/" + id + "0"},                           // 长度不对
		{http.MethodGet, base + "/T-../../../../me"},                      //
		{http.MethodGet, base + "/" + strings.Replace(id, "-", "%2D", 1)}, // 含编码字符（RawPath 非空）
		{http.MethodGet, base + "/" + id + "%2Fmessages"},                 //
		{http.MethodGet, "/api/v1/threads/" + id},                         // 完整 v1 接口
		{http.MethodPost, "/api/v1/ws-ticket"},                            //
		{http.MethodGet, "/api/v1/me"},                                    //
		{http.MethodGet, "/api/v1/access-tokens"},                         //
		{http.MethodPost, "/api/v1//external/threads"},                    //
		{http.MethodPost, "/api/v2/external/threads"},                     //
	} {
		u, err := url.Parse(c.target)
		require.NoError(t, err)
		_, ok := TokenRoute(c.method, u)
		assert.False(t, ok, "%s %s", c.method, c.target)
	}
}

// 每个白名单操作缺作用域时回 insufficient_scope，作用域齐全时放行；白名单外与编码路径回 token_forbidden。
func TestTokenGateMiddleware(t *testing.T) {
	svc := newTestService(t)
	_, full := mustCreateToken(t, svc, AccessTokenInput{Scopes: scopeAll})
	for _, rt := range TokenRoutes() {
		target := strings.ReplaceAll(rt.Pattern, "{id}", testThreadID)
		code, _, p := serveToken(t, svc, rt.Method, target, full)
		assert.Equal(t, http.StatusTeapot, code, rt.Op)
		assert.Equal(t, KindToken, p.Kind, rt.Op)

		_, lacking := mustCreateToken(t, svc, AccessTokenInput{Scopes: scopeAll &^ rt.Need})
		code, c, _ := serveToken(t, svc, rt.Method, target, lacking)
		assert.Equal(t, http.StatusForbidden, code, rt.Op)
		assert.Equal(t, "insufficient_scope", c, rt.Op)
	}
	for _, c := range []struct{ method, target string }{
		{http.MethodPost, "/api/v1/ws-ticket"},
		{http.MethodGet, "/api/v1/me"},
		{http.MethodGet, "/api/v1/threads"},
		{http.MethodPost, "/api/v1/threads"},
		{http.MethodGet, "/api/v1/threads/" + testThreadID},
		{http.MethodPost, "/api/v1/access-tokens"},
		{http.MethodGet, "/api/v1/devices"},
		{http.MethodGet, "/api/v1/external/threads/not-a-thread"},
		{http.MethodGet, "/api/v1/external/threads/" + strings.Replace(testThreadID, "-", "%2D", 1)},
	} {
		code, cd, _ := serveToken(t, svc, c.method, c.target, full)
		assert.Equal(t, http.StatusForbidden, code, c.target)
		assert.Equal(t, "token_forbidden", cd, c.target)
	}
}

// denied 审计每令牌每分钟最多一条；不同令牌各自节流。
func TestTokenGateDeniedAuditThrottled(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	row, plain := mustCreateToken(t, svc, AccessTokenInput{Name: "bot", Scopes: ScopeThreadsMetaRead})
	other, otherPlain := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsMetaRead})

	denied := func(id string) []string {
		var out []string
		for _, a := range auditRows(t, svc, id) {
			if a.Action == AuditDenied {
				out = append(out, a.Detail)
			}
		}
		return out
	}
	serveToken(t, svc, http.MethodGet, "/api/v1/me", plain)
	serveToken(t, svc, http.MethodPost, "/api/v1/ws-ticket", plain)
	serveToken(t, svc, http.MethodPost, "/api/v1/external/threads", plain) // 作用域不足同样计入节流
	assert.Equal(t, []string{"GET /api/v1/me"}, denied(row.ID), "一分钟内只记第一条")
	rows := auditRows(t, svc, row.ID)
	assert.Equal(t, "bot", rows[0].TokenName)
	assert.Equal(t, "203.0.113.7", rows[0].Ip)
	assert.EqualValues(t, http.StatusForbidden, rows[0].Status)
	require.NotNil(t, rows[0].Code)
	assert.Equal(t, "token_forbidden", *rows[0].Code)
	assert.False(t, rows[0].Ok)

	serveToken(t, svc, http.MethodGet, "/api/v1/me", otherPlain)
	assert.Len(t, denied(other.ID), 1, "按令牌节流")

	_, err := svc.st.DB.ExecContext(ctx, `UPDATE access_tokens SET last_denied_at = ? WHERE id = ?`,
		time.Now().Add(-61*time.Second).UnixMilli(), row.ID)
	require.NoError(t, err)
	serveToken(t, svc, http.MethodPost, "/api/v1/external/threads", plain)
	assert.Equal(t, []string{"POST /api/v1/external/threads", "GET /api/v1/me"}, denied(row.ID), "过了一分钟再记")
	rows = auditRows(t, svc, row.ID)
	assert.Equal(t, "insufficient_scope", *rows[0].Code)

	long := "/api/v1/" + strings.Repeat("a", 400)
	_, err = svc.st.DB.ExecContext(ctx, `UPDATE access_tokens SET last_denied_at = NULL WHERE id = ?`, row.ID)
	require.NoError(t, err)
	serveToken(t, svc, http.MethodGet, long, plain)
	assert.Len(t, denied(row.ID)[0], 200, "detail 截到 200 字节")
}
