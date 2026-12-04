package auth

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

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const testThreadID = "T-0193a5b2-7c4e-7d1a-9f00-123456789abc"

func addTestProject(t *testing.T, svc *Service, id string) {
	t.Helper()
	_, err := svc.st.DB.ExecContext(context.Background(),
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES (?, ?, 0, 1, 1)`, id, id)
	require.NoError(t, err)
}

func mustCreateToken(t *testing.T, svc *Service, in AccessTokenInput) (db.AccessToken, string) {
	t.Helper()
	if in.Name == "" {
		in.Name = "ci"
	}
	if in.ExpiresIn == 0 {
		in.ExpiresIn = AccessTokenDefaultTTL
	}
	row, plain, err := svc.CreateAccessToken(context.Background(), in)
	require.NoError(t, err)
	return row, plain
}

func auditRows(t *testing.T, svc *Service, tokenID string) []db.AccessTokenAudit {
	t.Helper()
	rows, err := svc.st.Q.ListAccessTokenAudit(context.Background(), db.ListAccessTokenAuditParams{TokenID: &tokenID, Before: 1 << 62, Limit: 100})
	require.NoError(t, err)
	return rows
}

// serveToken 经 Middleware 发一个带 Bearer 的请求，返回状态码、错误码与（放行时）处理器看到的主体。
func serveToken(t *testing.T, svc *Service, method, target, tok string) (int, string, Principal) {
	t.Helper()
	var seen Principal
	h := Middleware(svc.st)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = FromContext(r.Context())
		w.WriteHeader(http.StatusTeapot)
	}))
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body struct{ Code string }
	if rec.Code != http.StatusTeapot {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	}
	return rec.Code, body.Code, seen
}

func TestAccessTokenStoresOnlyHash(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	row, plain := mustCreateToken(t, svc, AccessTokenInput{Name: "  CI 机器人 ", Scopes: ScopeThreadsWrite | ScopeThreadsMetaRead, IP: "198.51.100.1"})
	assert.True(t, strings.HasPrefix(plain, "oat_"))
	assert.Equal(t, AccessTokenPrefix, ids.TokenPrefix(plain))
	assert.True(t, strings.HasPrefix(row.ID, "tok_"))
	assert.Equal(t, "CI 机器人", row.Name, "名称去空白")
	assert.Equal(t, plain[len(plain)-4:], row.Hint)
	assert.Equal(t, "threads.meta:read threads:write", row.Scopes, "排序后空格分隔")

	got, err := svc.st.Q.GetAccessToken(ctx, row.ID)
	require.NoError(t, err)
	assert.Equal(t, ids.Hash(plain), got.TokenHash)
	require.NotNil(t, got.ExpiresAt)
	assert.InDelta(t, time.Now().Add(AccessTokenDefaultTTL).UnixMilli(), *got.ExpiresAt, float64(time.Minute.Milliseconds()))
	// 整库里都找不到明文
	secret := strings.TrimPrefix(plain, "oat_")
	var n int
	require.NoError(t, svc.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_tokens
		WHERE instr(id || name || token_hash || hint || scopes, ?) > 0`, secret).Scan(&n))
	assert.Zero(t, n)
	require.NoError(t, svc.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_token_audit WHERE instr(detail, ?) > 0`, secret).Scan(&n))
	assert.Zero(t, n)

	audit := auditRows(t, svc, row.ID)
	require.Len(t, audit, 1, "签发同事务写 token_created")
	assert.Equal(t, AuditTokenCreated, audit[0].Action)
	assert.Equal(t, "CI 机器人", audit[0].TokenName)
	assert.Equal(t, "198.51.100.1", audit[0].Ip)
	assert.True(t, audit[0].Ok)

	code, _, p := serveToken(t, svc, http.MethodPost, "/api/v1/external/threads", plain)
	assert.Equal(t, http.StatusTeapot, code)
	assert.Equal(t, Principal{Kind: KindToken, ID: row.ID, Scopes: ScopeThreadsWrite | ScopeThreadsMetaRead}, p)
}

func TestAccessTokenCreateValidation(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	addTestProject(t, svc, "prj_a")
	addTestProject(t, svc, "prj_old")
	_, err := svc.st.DB.ExecContext(ctx, `UPDATE projects SET archived_at = 1 WHERE id = 'prj_old'`)
	require.NoError(t, err)

	ok := AccessTokenInput{Name: "x", Scopes: ScopeThreadsWrite, ExpiresIn: AccessTokenMinTTL}
	for name, mod := range map[string]func(*AccessTokenInput){
		"空名称":    func(in *AccessTokenInput) { in.Name = "   " },
		"名称过长":   func(in *AccessTokenInput) { in.Name = strings.Repeat("名", 65) },
		"控制字符":   func(in *AccessTokenInput) { in.Name = "a\nb" },
		"无作用域":   func(in *AccessTokenInput) { in.Scopes = 0 },
		"未知作用域位": func(in *AccessTokenInput) { in.Scopes = 1 << 7 },
		"有效期太短":  func(in *AccessTokenInput) { in.ExpiresIn = AccessTokenMinTTL - time.Second },
		"有效期太长":  func(in *AccessTokenInput) { in.ExpiresIn = AccessTokenMaxTTL + time.Second },
		"限定但无项目": func(in *AccessTokenInput) { in.Scoped = true },
		"不限却给项目": func(in *AccessTokenInput) { in.ProjectIDs = []string{"prj_a"} },
		"项目不存在":  func(in *AccessTokenInput) { in.Scoped, in.ProjectIDs = true, []string{"prj_a", "prj_none"} },
		"项目已归档":  func(in *AccessTokenInput) { in.Scoped, in.ProjectIDs = true, []string{"prj_old"} },
	} {
		in := ok
		mod(&in)
		_, _, err := svc.CreateAccessToken(ctx, in)
		var e *Error
		require.ErrorAs(t, err, &e, name)
		assert.Equal(t, http.StatusBadRequest, e.Status, name)
	}
	n, err := svc.st.Q.CountActiveAccessTokens(ctx, 0)
	require.NoError(t, err)
	assert.Zero(t, n, "校验失败整体回滚，不留令牌行")
	var audits int
	require.NoError(t, svc.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_token_audit`).Scan(&audits))
	assert.Zero(t, audits, "也不留审计")

	in := ok
	in.ExpiresIn = AccessTokenMaxTTL
	in.Scoped, in.ProjectIDs = true, []string{"prj_a", "prj_a"}
	row, _ := mustCreateToken(t, svc, in)
	ps, err := svc.st.Q.ListAccessTokenProjects(ctx, row.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"prj_a"}, ps, "项目去重")
}

func TestAccessTokenLimit(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	var first db.AccessToken
	for i := range MaxActiveAccessTokens {
		row, _ := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})
		if i == 0 {
			first = row
		}
	}
	_, _, err := svc.CreateAccessToken(ctx, AccessTokenInput{Name: "x", Scopes: ScopeThreadsWrite, ExpiresIn: AccessTokenDefaultTTL})
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, http.StatusConflict, e.Status)
	assert.Equal(t, "token_limit", e.Code)

	require.NoError(t, svc.RevokeAccessToken(ctx, first.ID, "web"))
	mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})
}

func TestAccessTokenAuthenticate(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	row, plain := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})
	path := "/api/v1/external/threads"

	code, _, _ := serveToken(t, svc, http.MethodPost, path, plain)
	require.Equal(t, http.StatusTeapot, code)

	for name, tok := range map[string]string{
		"错前缀":   "oxx_" + strings.TrimPrefix(plain, "oat_"),
		"设备前缀":  "odt_" + strings.TrimPrefix(plain, "oat_"),
		"未知令牌":  ids.Token(AccessTokenPrefix),
		"没有前缀":  strings.TrimPrefix(plain, "oat_"),
		"多余的空白": plain + " ",
		"空令牌":   "",
	} {
		code, c, _ := serveToken(t, svc, http.MethodPost, path, tok)
		assert.Equal(t, http.StatusUnauthorized, code, name)
		assert.Equal(t, "unauthorized", c, name)
	}

	_, err := svc.st.DB.ExecContext(ctx, `UPDATE access_tokens SET expires_at = ? WHERE id = ?`, time.Now().UnixMilli(), row.ID)
	require.NoError(t, err)
	code, _, _ = serveToken(t, svc, http.MethodPost, path, plain)
	assert.Equal(t, http.StatusUnauthorized, code, "到期")
	_, err = svc.st.DB.ExecContext(ctx, `UPDATE access_tokens SET expires_at = NULL WHERE id = ?`, row.ID)
	require.NoError(t, err)
	code, _, _ = serveToken(t, svc, http.MethodPost, path, plain)
	assert.Equal(t, http.StatusUnauthorized, code, "没有到期时间按无效处理")

	row2, plain2 := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})
	require.NoError(t, svc.RevokeAccessToken(ctx, row2.ID, "web"))
	code, _, _ = serveToken(t, svc, http.MethodPost, path, plain2)
	assert.Equal(t, http.StatusUnauthorized, code, "吊销即时生效")
}

func TestAccessTokenLastUsedThrottled(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	row, plain := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsMetaRead})
	lastUsed := func() *int64 {
		got, err := svc.st.Q.GetAccessToken(ctx, row.ID)
		require.NoError(t, err)
		return got.LastUsedAt
	}
	assert.Nil(t, lastUsed())
	target := "/api/v1/external/threads/" + testThreadID

	code, _, _ := serveToken(t, svc, http.MethodGet, target, plain)
	require.Equal(t, http.StatusTeapot, code)
	first := lastUsed()
	require.NotNil(t, first)

	old := time.Now().Add(-30 * time.Second).UnixMilli()
	require.NoError(t, svc.st.Q.TouchAccessToken(ctx, db.TouchAccessTokenParams{LastUsedAt: old, ID: row.ID}))
	serveToken(t, svc, http.MethodGet, target, plain)
	assert.Equal(t, old, *lastUsed(), "一分钟内不重复写")

	old = time.Now().Add(-2 * time.Minute).UnixMilli()
	require.NoError(t, svc.st.Q.TouchAccessToken(ctx, db.TouchAccessTokenParams{LastUsedAt: old, ID: row.ID}))
	serveToken(t, svc, http.MethodGet, target, plain)
	assert.Greater(t, *lastUsed(), old, "超过一分钟再写")
}

func TestAccessTokenProjectScope(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	addTestProject(t, svc, "prj_a")
	addTestProject(t, svc, "prj_b")
	addTestProject(t, svc, "prj_c")
	scoped, _ := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite, Scoped: true, ProjectIDs: []string{"prj_a", "prj_b"}})
	open, _ := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})

	allows := func(tok, project string) bool {
		ok, err := AccessTokenAllowsProject(ctx, svc.st, tok, project)
		require.NoError(t, err)
		return ok
	}
	assert.True(t, allows(scoped.ID, "prj_a"))
	assert.True(t, allows(scoped.ID, "prj_b"))
	assert.False(t, allows(scoped.ID, "prj_c"))
	assert.False(t, allows(scoped.ID, ""), "限定项目的令牌不能建无项目线程")
	assert.True(t, allows(open.ID, "prj_c"))
	assert.True(t, allows(open.ID, ""), "不限项目的令牌可以建无项目线程")
	assert.False(t, allows("tok_missing", ""))

	for _, id := range []string{"prj_a", "prj_b"} {
		_, err := svc.st.DB.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
		require.NoError(t, err)
	}
	for _, p := range []string{"prj_a", "prj_b", "prj_c", ""} {
		assert.False(t, allows(scoped.ID, p), "白名单被删光后不能用于任何项目：%q", p)
	}
}

func TestAccessTokenRevokePublishesAndPrincipalValid(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	row, _ := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})
	p := Principal{Kind: KindToken, ID: row.ID, Scopes: ScopeThreadsWrite}

	valid, err := svc.PrincipalValid(ctx, p)
	require.NoError(t, err)
	assert.True(t, valid)

	var got []string
	cancel := svc.Subscribe(func(kind, id string) { got = append(got, kind+"/"+id) })
	defer cancel()

	var e *Error
	require.ErrorAs(t, svc.RevokeAccessToken(ctx, "tok_missing", "web"), &e)
	assert.Equal(t, http.StatusNotFound, e.Status)
	assert.Empty(t, got, "不存在时不发布")

	require.NoError(t, svc.RevokeAccessToken(ctx, row.ID, "web"))
	assert.Equal(t, []string{"token/" + row.ID}, got)
	valid, err = svc.PrincipalValid(ctx, p)
	require.NoError(t, err)
	assert.False(t, valid, "吊销后无效")

	require.NoError(t, svc.RevokeAccessToken(ctx, row.ID, "assistant"), "幂等")
	var revoked int
	for _, a := range auditRows(t, svc, row.ID) {
		if a.Action == AuditTokenRevoked {
			revoked++
			assert.Equal(t, "by=web", a.Detail)
		}
	}
	assert.Equal(t, 1, revoked, "重复吊销不重复审计")

	row2, _ := mustCreateToken(t, svc, AccessTokenInput{Scopes: ScopeThreadsWrite})
	p2 := Principal{Kind: KindToken, ID: row2.ID}
	_, err = svc.st.DB.ExecContext(ctx, `UPDATE access_tokens SET expires_at = ? WHERE id = ?`, time.Now().Add(-time.Second).UnixMilli(), row2.ID)
	require.NoError(t, err)
	valid, err = svc.PrincipalValid(ctx, p2)
	require.NoError(t, err)
	assert.False(t, valid, "到期后无效")
	valid, err = svc.PrincipalValid(ctx, Principal{Kind: KindToken, ID: "tok_missing"})
	require.NoError(t, err)
	assert.False(t, valid)
}

func TestAccessTokenSweepTrimsAudit(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	now := time.Now()
	for _, at := range []time.Time{now.Add(-AccessTokenAuditRetention - time.Hour), now.Add(-AccessTokenAuditRetention + time.Hour)} {
		require.NoError(t, svc.st.Q.InsertAccessTokenAudit(ctx, db.InsertAccessTokenAuditParams{
			At: at.UnixMilli(), TokenID: "tok_x", TokenName: "x", Action: AuditDenied, Status: 403, Ok: false,
		}))
	}
	require.NoError(t, svc.sweep(ctx, now))
	rows := auditRows(t, svc, "tok_x")
	require.Len(t, rows, 1, "超过 90 天的审计被裁掉")
	assert.Equal(t, now.Add(-AccessTokenAuditRetention+time.Hour).UnixMilli(), rows[0].At)
}

func TestAccessTokenRateLimitKey(t *testing.T) {
	svc := newTestService(t)
	lim := AccessTokenLimit(2, 60)
	assert.Equal(t, time.Second, lim.Every)
	require.NoError(t, svc.RateLimitKey("tok:a", lim))
	require.NoError(t, svc.RateLimitKey("tok:a", lim))
	err := svc.RateLimitKey("tok:a", lim)
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, http.StatusTooManyRequests, e.Status)
	assert.Equal(t, "rate_limited", e.Code)
	assert.Positive(t, e.RetryAfter)
	require.NoError(t, svc.RateLimitKey("tok:b", lim), "按键隔离")
}
