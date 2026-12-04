package mcpauth

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAccessTokenConcurrentRefresh 覆盖 R5：窗口外不刷新；进入提前刷新窗口后 50 个并发请求只调一次令牌端点。
func TestAccessTokenConcurrentRefresh(t *testing.T) {
	e := newTestEnv(t)
	key := e.authorize(e.spec())
	tok1, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	e.clock.Add(time.Hour - 3*time.Minute)
	tok, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, tok1, tok)
	assert.Zero(t, e.f.refreshCount())

	e.clock.Add(2 * time.Minute) // 距过期 60 秒
	var wg sync.WaitGroup
	toks := make([]string, 50)
	errs := make([]error, 50)
	for i := range toks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			toks[i], errs[i] = e.s.AccessToken(e.ctx, key)
		}(i)
	}
	wg.Wait()
	for i := range toks {
		require.NoError(t, errs[i])
		assert.Equal(t, toks[0], toks[i])
	}
	assert.NotEqual(t, tok1, toks[0])
	assert.Equal(t, 1, e.f.refreshCount())
	tr := e.f.lastTokenReq()
	assert.Equal(t, "refresh_token", tr.form.Get("grant_type"))
	assert.Equal(t, e.f.srv.URL+"/mcp", tr.form.Get("resource"))
	row := e.row()
	assert.Equal(t, e.clock.Now().UnixMilli()+3600_000, *row.ExpiresAt)
	assert.Equal(t, "ok", row.Status)
}

// TestRefreshReauthorizedDuringFlight 覆盖刷新在途时重新授权：旧代际拿不到新令牌，也不覆盖新授权的令牌。
func TestRefreshReauthorizedDuringFlight(t *testing.T) {
	e := newTestEnv(t)
	key := e.authorize(e.spec())
	tok1, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	started, block := make(chan struct{}, 1), make(chan struct{})
	e.f.set(func(f *fakeAS) { f.refreshStarted, f.refreshBlock = started, block })

	type result struct {
		tok string
		ok  bool
	}
	done := make(chan result, 1)
	go func() {
		tok, ok := e.s.TokenRejected(e.ctx, key, tok1)
		done <- result{tok, ok}
	}()
	<-started
	e.authorize(e.spec())
	tok2, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	close(block)
	r := <-done
	assert.False(t, r.ok)
	assert.Empty(t, r.tok)

	cur, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, tok2, cur, "新授权的令牌未被旧代际的刷新覆盖")
	// 旧代际的令牌在新代际里不被认作「已轮换」
	tok, ok := e.s.TokenRejected(e.ctx, key, tok1)
	assert.False(t, ok)
	assert.Empty(t, tok)
}

// TestRefreshInvalidGrantMarksReauth 覆盖 R6：refresh token 失效（invalid_grant）后状态为 reauth，之后不再刷新。
func TestRefreshInvalidGrantMarksReauth(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.refreshFail = "invalid_grant" })
	key := e.authorize(e.spec())
	e.clock.Add(time.Hour - time.Minute)
	_, err := e.s.AccessToken(e.ctx, key)
	requireCode(t, err, "mcp_oauth_required", http.StatusUnauthorized)
	cred, _, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "reauth", cred.Status)
	assert.Contains(t, cred.LastError, "invalid_grant")
	_, err = e.s.AccessToken(e.ctx, key)
	requireCode(t, err, "mcp_oauth_required", http.StatusUnauthorized)
	assert.Contains(t, err.Error(), "re-authorized")
	assert.Equal(t, 1, e.f.refreshCount())
}

// TestRefreshTransientErrorKeepsToken 覆盖网络类错误保留令牌并记 last_error：旧令牌未过期时照常返回。
func TestRefreshTransientErrorKeepsToken(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.refreshFail = "503" })
	key := e.authorize(e.spec())
	tok1, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	e.clock.Add(time.Hour - time.Minute)
	tok, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, tok1, tok)
	cred, _, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "ok", cred.Status)
	assert.Contains(t, cred.LastError, "503")

	e.clock.Add(2 * time.Minute) // 已过期
	_, err = e.s.AccessToken(e.ctx, key)
	requireCode(t, err, "refresh_failed", http.StatusBadGateway)
	cred, _, err = e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "ok", cred.Status)

	// 恢复后刷新成功，last_error 清空
	e.f.set(func(f *fakeAS) { f.refreshFail = "" })
	tok, err = e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	assert.NotEqual(t, tok1, tok)
	cred, _, err = e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Empty(t, cred.LastError)
}

// TestRejectedForcesRefresh 覆盖上游 401：强制刷新一次；同代际里已被换掉的旧令牌直接拿到当前令牌；陌生令牌不处理。
func TestRejectedForcesRefresh(t *testing.T) {
	e := newTestEnv(t)
	key := e.authorize(e.spec())
	tok1, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	rt1 := e.refreshPlain()

	tok2, ok := e.s.TokenRejected(e.ctx, key, tok1)
	require.True(t, ok)
	assert.NotEqual(t, tok1, tok2)
	assert.Equal(t, 1, e.f.refreshCount())
	assert.Equal(t, rt1, e.f.lastTokenReq().form.Get("refresh_token"))
	assert.NotEqual(t, rt1, e.refreshPlain(), "refresh token 已轮换")

	again, ok := e.s.TokenRejected(e.ctx, key, tok1)
	require.True(t, ok)
	assert.Equal(t, tok2, again)
	assert.Equal(t, 1, e.f.refreshCount())

	_, ok = e.s.TokenRejected(e.ctx, key, "bogus")
	assert.False(t, ok)
	_, ok = e.s.TokenRejected(e.ctx, "onope", tok2)
	assert.False(t, ok)
}

// TestRejectedWithoutRefreshTokenMarksReauth 覆盖没有 refresh token 时上游 401 直接置 reauth。
func TestRejectedWithoutRefreshTokenMarksReauth(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.noRefreshToken = true; f.expiresIn = 0 })
	key := e.authorize(e.spec())
	tok, err := e.s.AccessToken(e.ctx, key)
	require.NoError(t, err)
	_, ok := e.s.TokenRejected(e.ctx, key, tok)
	assert.False(t, ok)
	cred, _, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "reauth", cred.Status)
	assert.Nil(t, cred.ExpiresAt)
	assert.Zero(t, e.f.refreshCount())
}

// TestDisconnectRevokes 覆盖 R7：断开时尽力吊销 refresh token，然后清空令牌；未知 key 回 not_found。
func TestDisconnectRevokes(t *testing.T) {
	e := newTestEnv(t)
	key := e.authorize(e.spec())
	rt := e.refreshPlain()
	require.NoError(t, e.s.Disconnect(e.ctx, key))
	revoked := e.f.revokedForms()
	require.Len(t, revoked, 1)
	assert.Equal(t, rt, revoked[0].Get("token"))
	assert.Equal(t, "refresh_token", revoked[0].Get("token_type_hint"))
	assert.NotEmpty(t, revoked[0].Get("client_id"))

	cred, ok, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "unauthorized", cred.Status)
	assert.Empty(t, e.row().AccessEnc)
	_, err = e.s.AccessToken(e.ctx, key)
	requireCode(t, err, "mcp_oauth_required", http.StatusUnauthorized)

	requireCode(t, e.s.Disconnect(e.ctx, "onope"), "not_found", http.StatusNotFound)
}

// TestRunSweepsExpiredStates 覆盖 Run 清理过期 state。
func TestRunSweepsExpiredStates(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	count := func() int {
		var n int
		require.NoError(t, e.st.DB.QueryRowContext(e.ctx, "SELECT count(*) FROM mcp_oauth_states").Scan(&n))
		return n
	}
	require.Equal(t, 1, count())
	e.clock.Add(stateTTL + time.Second)
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.s.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return count() == 0 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	<-done
}
