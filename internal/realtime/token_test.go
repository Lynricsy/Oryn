package realtime_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// M38 S6 纵深防御：访问令牌在闸门处就换不到 WS 票据（api 包 TestAccessTokenWsTicketDenied）。即使有一条令牌主体的连接
// 登记进来，吊销发布 ("token", id) 也会关掉它，登记后的 PrincipalValid 复核也会拒绝已吊销或已过期的令牌。

// authRevocations 把 auth.Service 的吊销订阅接到 hub 与票据表上（同 internal/server 的接线）。
type authRevocations struct {
	s       *auth.Service
	tickets *auth.Tickets
}

func (r authRevocations) Subscribe(fn func(kind, id string)) {
	_ = r.s.Subscribe(func(kind, id string) {
		r.tickets.Revoke(kind, id)
		fn(kind, id)
	})
}

type tokenEnv struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	auth    *auth.Service
	tickets *auth.Tickets
	srv     *httptest.Server
}

func newTokenEnv(t *testing.T) *tokenEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir+"/data")
	require.NoError(t, err)
	orbs, err := threadstest.NewOrbs(st, fakeompBin, dir+"/orbs")
	require.NoError(t, err)
	svc := threads.New(threads.Config{DataDir: dir + "/data"}, st, orbs)
	as, err := auth.NewService(st, dir, "https://oryn.test")
	require.NoError(t, err)
	tk := auth.NewTickets()
	srv := httptest.NewServer(realtime.New(svc, tk, authRevocations{as, tk}, as))
	t.Cleanup(func() {
		srv.Close()
		orbs.Close()
		svc.Close()
		_ = st.Close()
	})
	return &tokenEnv{t: t, ctx: ctx, st: st, auth: as, tickets: tk, srv: srv}
}

// principal 签发一个访问令牌，返回它的主体（Kind = token）。
func (e *tokenEnv) principal() auth.Principal {
	e.t.Helper()
	_, tok, err := e.auth.CreateAccessToken(e.ctx, auth.AccessTokenInput{Name: "ci",
		Scopes: auth.ScopeThreadsWrite | auth.ScopeThreadsMetaRead | auth.ScopeThreadsContentsRead, ExpiresIn: auth.AccessTokenDefaultTTL})
	require.NoError(e.t, err)
	p, ok, err := auth.AccessTokenByToken(e.ctx, e.st, tok)
	require.NoError(e.t, err)
	require.True(e.t, ok)
	require.Equal(e.t, auth.KindToken, p.Kind)
	return p
}

func (e *tokenEnv) dial(p auth.Principal) (*websocket.Conn, error) {
	e.t.Helper()
	ticket, _ := e.tickets.Issue(p)
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/?ticket="+ticket, nil)
	if ws != nil {
		e.t.Cleanup(func() { _ = ws.CloseNow() })
	}
	return ws, err
}

// readUntilClosed 读到连接关闭，返回关闭码。
func readUntilClosed(t *testing.T, ws *websocket.Conn) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			require.NoError(t, ctx.Err(), "连接没有被关闭")
			return websocket.CloseStatus(err)
		}
	}
}

// 令牌主体的连接：吊销发布 ("token", id) 后被关闭（1008 revoked）；同一主体名下未兑换的票据一并作废。
func TestTokenConnectionClosedOnRevoke(t *testing.T) {
	e := newTokenEnv(t)
	p := e.principal()
	ws, err := e.dial(p)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	_, first, err := ws.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(first), `"type":"index"`, "吊销前连接照常可用")

	hoarded, _ := e.tickets.Issue(p)
	require.NoError(t, e.auth.RevokeAccessToken(e.ctx, p.ID, "web"))
	assert.Equal(t, websocket.StatusPolicyViolation, readUntilClosed(t, ws))
	_, ok := e.tickets.Redeem(hoarded)
	assert.False(t, ok, "吊销作废囤积的票据")
}

// 登记后复核：已吊销（没有发布事件，例如另一个实例写的库）或已过期的令牌拿不到连接。
func TestTokenPrincipalValidRechecked(t *testing.T) {
	e := newTokenEnv(t)
	for name, stmt := range map[string]string{
		"revoked": `UPDATE access_tokens SET revoked_at = 1 WHERE id = ?`,
		"expired": `UPDATE access_tokens SET expires_at = 1 WHERE id = ?`,
	} {
		p := e.principal()
		_, err := e.st.DB.ExecContext(e.ctx, stmt, p.ID)
		require.NoError(t, err)
		ws, err := e.dial(p)
		require.NoError(t, err, name)
		assert.Equal(t, websocket.StatusPolicyViolation, readUntilClosed(t, ws), name)
	}
}

// /api/v1/ws 只认一次性票据：带 `Bearer oat_…` 而没有票据回 401。
func TestTokenBearerWithoutTicket(t *testing.T) {
	e := newTokenEnv(t)
	_, tok, err := e.auth.CreateAccessToken(e.ctx, auth.AccessTokenInput{Name: "ci", Scopes: auth.ScopeThreadsWrite, ExpiresIn: auth.AccessTokenDefaultTTL})
	require.NoError(t, err)
	for _, q := range []string{"", "?ticket=" + tok} {
		req, err := http.NewRequest("GET", e.srv.URL+"/"+q, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, q)
	}
}
