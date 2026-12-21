package mcpauth

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestManualFallbackOnDCRRejected 覆盖 DCR 拒绝公网回调时改用该服务器的 loopback 回调注册：授权走手动回调，
// 公开入口拒收这次的 state 且不消费，粘贴链接完成授权；再次授权仍先试公网回调，被拒后复用 loopback 注册。
func TestManualFallbackOnDCRRejected(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.loopbackOnlyDCR = true })
	loopback := LoopbackCallbackURL(e.key())

	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.True(t, au.Manual)
	assert.Equal(t, loopback, au.RedirectURI)
	regs := e.f.registered()
	require.Len(t, regs, 2, "先试公网回调，被拒后用 loopback 再注册")
	assert.Equal(t, []any{"https://oryn.example" + CallbackPath}, regs[0]["redirect_uris"])
	assert.Equal(t, []any{loopback}, regs[1]["redirect_uris"])
	u, _ := url.Parse(au.URL)
	assert.Equal(t, loopback, u.Query().Get("redirect_uri"))
	assert.Equal(t, "dcr-2", u.Query().Get("client_id"))

	link := e.f.callbackLink(t, au, "")
	q, _ := url.Parse(link)
	_, err = e.s.FinishAuthorize(e.ctx, q.Query().Get("code"), q.Query().Get("state"), "")
	requireCode(t, err, "state_invalid", http.StatusBadRequest)

	key, err := e.s.FinishManual(e.ctx, e.key(), link)
	require.NoError(t, err)
	assert.Equal(t, e.key(), key)
	assert.Equal(t, loopback, e.f.lastTokenReq().form.Get("redirect_uri"))
	cred, _, err := e.s.Get(e.ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "ok", cred.Status)
	assert.Equal(t, ModeAuto, cred.CallbackMode, "自动退到 loopback 不改主人的选择")

	au, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.True(t, au.Manual)
	assert.Len(t, e.f.registered(), 3, "公网回调再被拒一次，不再注册 loopback")
	u, _ = url.Parse(au.URL)
	assert.Equal(t, "dcr-2", u.Query().Get("client_id"))

	// 授权服务器后来接受公网回调：回到自动回调
	e.f.set(func(f *fakeAS) { f.loopbackOnlyDCR = false })
	au, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.False(t, au.Manual)
}

// TestManualWithoutPublicURL 覆盖没配 public_url 时直接用 loopback 回调注册与授权。
func TestManualWithoutPublicURL(t *testing.T) {
	e := newTestEnv(t)
	e.s = New(Config{Store: e.st, Box: e.box, HTTP: e.f.srv.Client(), Now: e.clock.Now})
	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.True(t, au.Manual)
	regs := e.f.registered()
	require.Len(t, regs, 1)
	assert.Equal(t, []any{LoopbackCallbackURL(e.key())}, regs[0]["redirect_uris"])
	_, err = e.s.FinishManual(e.ctx, e.key(), e.f.callbackLink(t, au, ""))
	require.NoError(t, err)
}

// TestManualOwnerChoice 覆盖主人选的回调方式：manual 时主人登记的客户端也用 loopback 回调，切回 auto 用公网回调；
// 非法取值回 invalid_request。
func TestManualOwnerChoice(t *testing.T) {
	e := newTestEnv(t)
	require.NoError(t, e.s.SetOwnerClient(e.ctx, e.f.mcpURL(), "owner-id", nil, ""))
	require.NoError(t, e.s.SetCallbackMode(e.ctx, e.f.mcpURL(), ModeManual))
	cred, _, err := e.s.Get(e.ctx, e.key())
	require.NoError(t, err)
	assert.Equal(t, ModeManual, cred.CallbackMode)

	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.True(t, au.Manual)
	u, _ := url.Parse(au.URL)
	assert.Equal(t, LoopbackCallbackURL(e.key()), u.Query().Get("redirect_uri"))
	assert.Equal(t, "owner-id", u.Query().Get("client_id"))
	_, err = e.s.FinishManual(e.ctx, e.key(), e.f.callbackLink(t, au, ""))
	require.NoError(t, err)

	require.NoError(t, e.s.SetCallbackMode(e.ctx, e.f.mcpURL(), ModeAuto))
	au, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	assert.False(t, au.Manual)
	assert.Equal(t, "https://oryn.example"+CallbackPath, au.RedirectURI)
	assert.Empty(t, e.f.registered())

	requireCode(t, e.s.SetCallbackMode(e.ctx, e.f.mcpURL(), "push"), "invalid_request", http.StatusBadRequest)
}

// TestFinishCrossEntry 覆盖两个入口互不兑换对方模式的 state，被拒的 state 仍能在正确入口完成授权。
func TestFinishCrossEntry(t *testing.T) {
	e := newTestEnv(t)
	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	require.False(t, au.Manual)
	link := e.f.callbackLink(t, au, "")
	_, err = e.s.FinishManual(e.ctx, e.key(), link)
	requireCode(t, err, "callback_invalid", http.StatusBadRequest)
	q, _ := url.Parse(link)
	_, err = e.s.FinishAuthorize(e.ctx, q.Query().Get("code"), q.Query().Get("state"), "")
	require.NoError(t, err, "自动回调的 state 没被粘贴入口消费")

	require.NoError(t, e.s.SetCallbackMode(e.ctx, e.f.mcpURL(), ModeManual))
	au, err = e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	require.True(t, au.Manual)
	link = e.f.callbackLink(t, au, "")
	q, _ = url.Parse(link)
	_, err = e.s.FinishAuthorize(e.ctx, q.Query().Get("code"), q.Query().Get("state"), "")
	requireCode(t, err, "state_invalid", http.StatusBadRequest)
	_, err = e.s.FinishManual(e.ctx, e.key(), link)
	require.NoError(t, err, "手动回调的 state 没被公开入口消费")
}

// TestFinishManualRejectsWithoutConsuming 覆盖粘贴链接的核对：服务器不对、回调前缀不对、iss 不一致或缺失、授权服务器
// 回了 error、code 重复、带 fragment 都被拒且不消费 state，最后正确的链接仍能完成授权；公开入口的 iss 同样核对。
func TestFinishManualRejectsWithoutConsuming(t *testing.T) {
	e := newTestEnv(t, func(f *fakeAS) { f.issSupported = true })
	require.NoError(t, e.s.SetCallbackMode(e.ctx, e.f.mcpURL(), ModeManual))
	au, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	issuer := e.f.srv.URL
	good := e.f.callbackLink(t, au, issuer)
	u, _ := url.Parse(good)
	code, state := u.Query().Get("code"), u.Query().Get("state")
	withQuery := func(base string, q url.Values) string { return base + "?" + q.Encode() }

	cases := []struct {
		name, key, link, code string
	}{
		{"other server", "o0000000000000000", good, "callback_invalid"},
		{"localhost instead of 127.0.0.1", e.key(),
			withQuery("http://localhost:47823"+LoopbackPathPrefix+e.key(), u.Query()), "callback_invalid"},
		{"other path", e.key(), withQuery(LoopbackCallbackURL("o0000000000000000"), u.Query()), "callback_invalid"},
		{"issuer mismatch", e.key(),
			withQuery(au.RedirectURI, url.Values{"code": {code}, "state": {state}, "iss": {"https://evil.example"}}), "issuer_mismatch"},
		{"issuer missing", e.key(), withQuery(au.RedirectURI, url.Values{"code": {code}, "state": {state}}), "issuer_mismatch"},
		{"denied", e.key(),
			withQuery(au.RedirectURI, url.Values{"error": {"access_denied"}, "state": {state}}), "access_denied"},
		{"duplicate code", e.key(),
			withQuery(au.RedirectURI, url.Values{"code": {code, "x"}, "state": {state}, "iss": {issuer}}), "callback_invalid"},
		{"fragment", e.key(), good + "#x", "callback_invalid"},
		{"no query", e.key(), au.RedirectURI, "callback_invalid"},
	}
	for _, c := range cases {
		_, err := e.s.FinishManual(e.ctx, c.key, c.link)
		requireCode(t, err, c.code, http.StatusBadRequest)
	}

	_, err = e.s.FinishManual(e.ctx, e.key(), "  "+good+"\n")
	require.NoError(t, err, "被拒的链接都没有消费 state；首尾空白可以")
	_, err = e.s.FinishManual(e.ctx, e.key(), good)
	requireCode(t, err, "state_invalid", http.StatusBadRequest)

	// 公开入口：iss 不一致或缺失同样拒绝且不消费
	require.NoError(t, e.s.SetCallbackMode(e.ctx, e.f.mcpURL(), ModeAuto))
	auto, err := e.s.BeginAuthorize(e.ctx, e.spec())
	require.NoError(t, err)
	ac, as := e.f.approve(t, auto.URL)
	_, err = e.s.FinishAuthorize(e.ctx, ac, as, "https://evil.example")
	requireCode(t, err, "issuer_mismatch", http.StatusBadRequest)
	_, err = e.s.FinishAuthorize(e.ctx, ac, as, "")
	requireCode(t, err, "issuer_mismatch", http.StatusBadRequest)
	_, err = e.s.FinishAuthorize(e.ctx, ac, as, issuer)
	require.NoError(t, err)
}
