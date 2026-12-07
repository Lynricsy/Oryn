package browserproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	testUser = "alice-proxy-user"
	testPass = "s3cret-proxy-pass"
)

type env struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	svc *Service
	box *secrets.Box
	// logs 收集测试期间的全部日志，用来检查其中没有凭据。
	logs *bytes.Buffer
}

func newEnv(t *testing.T, mod func(*Config)) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	cfg := Config{Box: box, Settings: config.DefaultOrynd().BrowserProxy}
	if mod != nil {
		mod(&cfg)
	}
	svc, err := New(cfg, st, nil)
	require.NoError(t, err)
	logs := &bytes.Buffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &env{t: t, ctx: ctx, st: st, svc: svc, box: box, logs: logs}
}

// noSecrets 断言 v（JSON 序列化后）与日志里都没有测试凭据。
func (e *env) noSecrets(v any) {
	e.t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(e.t, err)
	for _, s := range []string{testUser, testPass} {
		assert.NotContains(e.t, string(raw), s, "响应里出现凭据")
		assert.NotContains(e.t, e.logs.String(), s, "日志里出现凭据")
	}
}

func (e *env) create(name, u string) apigen.BrowserProxy {
	e.t.Helper()
	p, err := e.svc.Create(e.ctx, apigen.BrowserProxyCreate{Name: name, URL: u})
	require.NoError(e.t, err)
	return p
}

func (e *env) row(id string) db.BrowserProxy {
	e.t.Helper()
	p, err := e.st.Q.GetBrowserProxy(e.ctx, id)
	require.NoError(e.t, err)
	return p
}

func codeOf(err error) string {
	var se *Error
	if errors.As(err, &se) {
		return se.Code
	}
	return ""
}

func TestParseProxyURL(t *testing.T) {
	long := strings.Repeat("a", 256)
	for _, c := range []struct {
		in   string
		want proxyURL
	}{
		{"http://proxy.example.com:3128", proxyURL{scheme: "http", host: "proxy.example.com", port: 3128}},
		{"  HTTPS://User:p%40ss@Proxy.Example.COM:443 ", proxyURL{scheme: "https", host: "proxy.example.com", port: 443, user: "User", pass: "p@ss"}},
		{"socks5h://u:@[::1]:1080", proxyURL{scheme: "socks5h", host: "::1", port: 1080, user: "u"}},
		{"socks5h://u@10.0.0.1:1080", proxyURL{scheme: "socks5h", host: "10.0.0.1", port: 1080, user: "u"}},
		{"http://" + strings.Repeat("a", 255) + ":" + strings.Repeat("b", 255) + "@192.168.1.1:8080",
			proxyURL{scheme: "http", host: "192.168.1.1", port: 8080, user: strings.Repeat("a", 255), pass: strings.Repeat("b", 255)}},
	} {
		got, err := parseProxyURL(c.in)
		require.NoError(t, err, c.in)
		assert.Equal(t, c.want, got, c.in)
	}
	for _, c := range []struct{ in, msg string }{
		{"socks5://" + testUser + ":" + testPass + "@h:1080", "socks5h"},
		{"http://h", "端口"},
		{"http://h:", "端口"},
		{"http://" + testUser + ":" + testPass + "@h:3128/path", "路径"},
		{"http://h:3128/", "路径"},
		{"http://h:3128?x=1", "查询串"},
		{"http://h:3128?", "查询串"},
		{"http://" + testUser + ":" + testPass + "@h:3128#frag", "fragment"},
		{"http://h:3128#", "fragment"},
		{"ftp://h:21", "协议"},
		{"h:3128", "协议"},
		{"http://:3128", "主机"},
		{"http://h:0", "端口"},
		{"http://h:70000", "端口"},
		{"http://" + long + ":p@h:1", "255"},
		{"http://u:" + long + "@h:1", "255"},
		{"http://:" + testPass + "@h:1", "用户名"},
		{"http://" + testUser + ":" + testPass + "@h:%zz", "URL"},
	} {
		_, err := parseProxyURL(c.in)
		require.Error(t, err, c.in)
		assert.Equal(t, "invalid_request", codeOf(err), c.in)
		assert.Contains(t, err.Error(), c.msg, c.in)
		assert.NotContains(t, err.Error(), testPass, "错误里不回显输入")
	}
}

// 凭据加密入库（原始字节里没有明文）、附加数据绑定 id；响应只给去凭据的地址与 hasCredentials。
func TestCreateSealsCredentials(t *testing.T) {
	e := newEnv(t, nil)
	p := e.create(" 家里 ", "http://"+testUser+":"+testPass+"@Proxy.Test:3128")
	assert.Regexp(t, `^bpx_[0-9A-Z]{26}$`, p.ID)
	assert.Equal(t, "家里", p.Name)
	assert.Equal(t, "http://proxy.test:3128", p.URL)
	assert.Equal(t, apigen.BrowserProxySchemeHTTP, p.Scheme)
	assert.True(t, p.HasCredentials)
	assert.Nil(t, p.LastTest)
	e.noSecrets(p)

	var raw []byte
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, "SELECT auth_enc FROM browser_proxies WHERE id = ?", p.ID).Scan(&raw))
	require.NotEmpty(t, raw)
	assert.NotContains(t, string(raw), testUser)
	assert.NotContains(t, string(raw), testPass)
	c, ok, err := e.svc.open(e.row(p.ID))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, creds{Username: testUser, Password: testPass}, c)
	_, err = e.box.Open(credsAAD(ids.BrowserProxy()), raw)
	assert.Error(t, err, "密文挪到别的代理上解不开")

	plain := e.create("公司", "socks5h://[::1]:1080")
	assert.Equal(t, "socks5h://[::1]:1080", plain.URL)
	assert.False(t, plain.HasCredentials)
	assert.Nil(t, e.row(plain.ID).AuthEnc)

	list, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, []string{"公司", "家里"}, []string{list[0].Name, list[1].Name}, "按名字排序")
	e.noSecrets(list)
}

func TestCreateValidationAndLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.create("p0", "http://h:1")
	_, err := e.svc.Create(e.ctx, apigen.BrowserProxyCreate{Name: "p0", URL: "http://h:2"})
	assert.Equal(t, "proxy_name_taken", codeOf(err))
	for _, n := range []string{"", "   ", "a\tb", strings.Repeat("名", 41)} {
		_, err = e.svc.Create(e.ctx, apigen.BrowserProxyCreate{Name: n, URL: "http://h:2"})
		assert.Equal(t, "invalid_request", codeOf(err), "%q", n)
	}
	_, err = e.svc.Create(e.ctx, apigen.BrowserProxyCreate{Name: "x", URL: "socks5://h:1080"})
	assert.Equal(t, "invalid_request", codeOf(err))

	_, err = e.svc.Create(e.ctx, apigen.BrowserProxyCreate{Name: strings.Repeat("名", 40), URL: "http://h:2"})
	require.NoError(t, err, "40 个字符合法")
	for i := 2; i < 50; i++ {
		e.create(fmt.Sprintf("p%d", i), "http://h:1")
	}
	n, err := e.st.Q.CountBrowserProxies(e.ctx)
	require.NoError(t, err)
	require.EqualValues(t, 50, n)
	_, err = e.svc.Create(e.ctx, apigen.BrowserProxyCreate{Name: "p50", URL: "http://h:1"})
	var se *Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "proxy_limit", se.Code)
	assert.Equal(t, http.StatusConflict, se.Status)
}

func TestUpdateCredentials(t *testing.T) {
	e := newEnv(t, nil)
	p := e.create("家里", "http://"+testUser+":"+testPass+"@h:3128")
	other := e.create("公司", "http://h2:3128")
	enc := e.row(p.ID).AuthEnc
	at := int64(42)
	ip := "203.0.113.7"
	_, err := e.st.Q.SetBrowserProxyTest(e.ctx, db.SetBrowserProxyTestParams{At: &at, Ip: &ip, ID: p.ID})
	require.NoError(t, err)

	// 只改名：凭据与测试结果都保留
	v, err := e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{Name: new("家里 2")})
	require.NoError(t, err)
	assert.Equal(t, "家里 2", v.Name)
	assert.Equal(t, enc, e.row(p.ID).AuthEnc)
	require.NotNil(t, v.LastTest)

	// 改地址但不带 userinfo：保留原凭据，清空测试结果
	v, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{URL: new("https://h3:8443")})
	require.NoError(t, err)
	assert.Equal(t, "https://h3:8443", v.URL)
	assert.True(t, v.HasCredentials)
	assert.Nil(t, v.LastTest, "地址变了，上次测试结果作废")
	c, _, err := e.svc.open(e.row(p.ID))
	require.NoError(t, err)
	assert.Equal(t, testUser, c.Username)

	// 带 userinfo：替换凭据
	v, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{URL: new("socks5h://bob:pw2@h3:1080")})
	require.NoError(t, err)
	assert.Equal(t, "socks5h://h3:1080", v.URL)
	c, _, err = e.svc.open(e.row(p.ID))
	require.NoError(t, err)
	assert.Equal(t, creds{Username: "bob", Password: "pw2"}, c)

	// userinfo 与 clearCredentials 同时给 → 400；只给 clearCredentials → 清除
	_, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{URL: new("http://u:p@h:1"), ClearCredentials: new(true)})
	assert.Equal(t, "invalid_request", codeOf(err))
	v, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{ClearCredentials: new(true)})
	require.NoError(t, err)
	assert.False(t, v.HasCredentials)
	assert.Nil(t, e.row(p.ID).AuthEnc)

	_, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{})
	assert.Equal(t, "invalid_request", codeOf(err))
	_, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{Name: new("公司")})
	assert.Equal(t, "proxy_name_taken", codeOf(err))
	_, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProxyPatch{URL: new("socks5://h:1")})
	assert.Equal(t, "invalid_request", codeOf(err))
	_, err = e.svc.Update(e.ctx, ids.BrowserProxy(), apigen.BrowserProxyPatch{Name: new("x")})
	assert.Equal(t, "proxy_not_found", codeOf(err))
	assert.Equal(t, "http://h2:3128", e.row(other.ID).Scheme+"://"+hostPort(e.row(other.ID)), "别的代理不受影响")
	e.noSecrets(v)
}

// orb 与线程（代表线程标题用于冲突体）。
func (e *env) orb(state, title string) string {
	e.t.Helper()
	id := ids.Orb()
	require.NoError(e.t, e.st.Q.CreateOrb(e.ctx, db.CreateOrbParams{ID: id, ProviderID: "prov_1", Type: "small", State: state, StateChangedAt: 1, TokenHash: ids.Hash(id), CreatedAt: 1}))
	if title != "" {
		require.NoError(e.t, e.st.Q.CreateThread(e.ctx, db.CreateThreadParams{Kind: "work", ID: ids.Thread(), OrbID: &id, Title: title, TitleSource: "user", State: "idle", SessionDir: "/s", CreatedAt: 1, UpdatedAt: 1}))
	}
	return id
}

func (e *env) profile(name, proxyID string) string {
	e.t.Helper()
	id := ids.BrowserProfile()
	require.NoError(e.t, e.st.Q.CreateBrowserProfile(e.ctx, db.CreateBrowserProfileParams{ID: id, Name: name, Now: 1}))
	if proxyID != "" {
		_, err := e.st.DB.ExecContext(e.ctx, "UPDATE browser_profiles SET proxy_id = ? WHERE id = ?", proxyID, id)
		require.NoError(e.t, err)
	}
	return id
}

func (e *env) bind(orbID, profileID string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.UpsertOrbDesktopProfile(e.ctx, db.UpsertOrbDesktopProfileParams{OrbID: orbID, ProfileID: &profileID, ProfileMode: "exclusive", Now: 1, Screen: "main"}))
}

func (e *env) override(orbID string, v *string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.SetOrbDesktopProxyOverride(e.ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: orbID, ProxyOverride: v, Now: 2, Screen: "main"}))
}

// 被 Profile 绑定或被未删除 orb 临时覆盖时删除回 409 并列出引用方；已删除 orb 的覆盖不算；引用解除后可删。
func TestDeleteInUse(t *testing.T) {
	e := newEnv(t, nil)
	require.NoError(t, e.st.Q.CreateProvider(e.ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	p := e.create("家里", "http://h:3128")
	other := e.create("公司", "http://h2:3128")
	prof := e.profile("工作", p.ID)
	e.profile("个人", other.ID)
	withThread := e.orb("ready", "登录银行")
	bare := e.orb("stopped", "")
	gone := e.orb("deleted", "已删")
	for _, o := range []string{withThread, bare, gone} {
		e.override(o, &p.ID)
	}

	err := e.svc.Delete(e.ctx, p.ID)
	var se *Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "proxy_in_use", se.Code)
	assert.Equal(t, http.StatusConflict, se.Status)
	c, ok := se.ErrorBody().(*apigen.ProxyInUseConflict)
	require.True(t, ok)
	assert.Equal(t, apigen.ProxyInUseConflictCodeProxyInUse, c.Code)
	assert.Equal(t, p.ID, c.ProxyID)
	assert.Equal(t, []apigen.ProxyInUseProfile{{ID: prof, Name: "工作"}}, c.Profiles)
	require.Len(t, c.Orbs, 2, "已删除 orb 的覆盖不算")
	byID := map[string]apigen.ProxyInUseOrb{}
	for _, o := range c.Orbs {
		byID[o.ID] = o
	}
	require.NotNil(t, byID[withThread].ThreadTitle)
	assert.Equal(t, "登录银行", *byID[withThread].ThreadTitle)
	assert.Nil(t, byID[bare].ThreadID, "没有线程的 orb 只给 id")

	// 只剩 Profile 绑定也不能删
	e.override(withThread, nil)
	direct := ""
	e.override(bare, &direct)
	err = e.svc.Delete(e.ctx, p.ID)
	require.ErrorAs(t, err, &se)
	assert.Empty(t, se.Conflict.Orbs)
	assert.Len(t, se.Conflict.Profiles, 1)

	_, err = e.st.DB.ExecContext(e.ctx, "UPDATE browser_profiles SET proxy_id = NULL WHERE id = ?", prof)
	require.NoError(t, err)
	require.NoError(t, e.svc.Delete(e.ctx, p.ID))
	assert.Equal(t, "proxy_not_found", codeOf(e.svc.Delete(e.ctx, p.ID)))
	list, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, other.ID, list[0].ID)
}

// S5 用的查询：使用某代理的 orb（覆盖指向它，或跟随绑定了它的 Profile）与绑定某 Profile 的 orb，都不含已删除 orb。
func TestOrbDesktopProxyQueries(t *testing.T) {
	e := newEnv(t, nil)
	require.NoError(t, e.st.Q.CreateProvider(e.ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	p := e.create("家里", "http://h:3128")
	prof := e.profile("工作", p.ID)
	viaOverride, viaProfile, directOverride, gone := e.orb("ready", ""), e.orb("ready", ""), e.orb("ready", ""), e.orb("deleted", "")
	e.override(viaOverride, &p.ID)
	for _, o := range []string{viaProfile, directOverride, gone} {
		e.bind(o, prof)
	}
	direct := ""
	e.override(directOverride, &direct)

	using, err := e.st.Q.ListOrbDesktopsUsingProxy(e.ctx, p.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{viaOverride, viaProfile}, using)
	bound, err := e.st.Q.ListOrbDesktopsByProfile(e.ctx, prof)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{viaProfile, directOverride}, bound)

	state := `{"mode":"direct"}`
	require.NoError(t, e.st.Q.SetOrbDesktopProxyState(e.ctx, db.SetOrbDesktopProxyStateParams{OrbID: viaProfile, ProxyState: &state, Now: 3, Screen: "main"}))
	d, err := e.st.Q.GetOrbDesktop(e.ctx, db.GetOrbDesktopParams{OrbID: viaProfile, Screen: "main"})
	require.NoError(t, err)
	require.NotNil(t, d.ProxyState)
	assert.Equal(t, state, *d.ProxyState)
	require.NotNil(t, d.ProfileID, "写状态不动绑定")
	d, err = e.st.Q.GetOrbDesktop(e.ctx, db.GetOrbDesktopParams{OrbID: directOverride, Screen: "main"})
	require.NoError(t, err)
	require.NotNil(t, d.ProxyOverride)
	assert.Empty(t, *d.ProxyOverride)
}

// upstreamEnv 是带回显服务与证书信任的环境：ip_echo_url 指向 example.com（证书有效），假代理把隧道接到回显服务。
type upstreamEnv struct {
	*env
	echo     string
	echoBody string
	tlsSrv   *tls.Config
}

func newUpstreamEnv(t *testing.T) *upstreamEnv {
	u := &upstreamEnv{echoBody: "fl=1\nip=203.0.113.7\nts=1\n"}
	srv := newEcho(t, &u.echoBody)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	u.echo, u.tlsSrv = srv.Listener.Addr().String(), srv.TLS
	u.env = newEnv(t, func(c *Config) {
		c.RootCAs = pool
		c.Settings.IPEchoURL = "https://example.com/cdn-cgi/trace"
		c.Settings.DialTimeout = config.Duration(3 * time.Second)
	})
	return u
}

func (u *upstreamEnv) proxyFor(name, scheme string, f *fakeUpstream, user, pass string) string {
	host, port := f.addr()
	cred := ""
	if user != "" {
		cred = user + ":" + pass + "@"
	}
	return u.create(name, fmt.Sprintf("%s://%s%s", scheme, cred, net.JoinHostPort(host, fmt.Sprint(port)))).ID
}

// http / https / socks5h 三种上游：凭据正确时测试通过并取到出口 IP；凭据错误映射为 proxy_auth_failed；
// 代理拒绝目标映射为 proxy_refused；目标主机名原样交给代理。
func TestDialUpstreamSchemes(t *testing.T) {
	u := newUpstreamEnv(t)
	for _, c := range []struct {
		scheme string
		f      *fakeUpstream
	}{
		{"http", newHTTPUpstream(t, u.echo, nil, testUser, testPass)},
		{"https", newHTTPUpstream(t, u.echo, u.tlsSrv, testUser, testPass)},
		{"socks5h", newSOCKSUpstream(t, u.echo, testUser, testPass)},
	} {
		t.Run(c.scheme, func(t *testing.T) {
			good := u.proxyFor(c.scheme+"-good", c.scheme, c.f, testUser, testPass)
			res, err := u.svc.Test(u.ctx, good)
			require.NoError(t, err)
			require.True(t, res.Ok, "%+v", res.Error)
			assert.Equal(t, "203.0.113.7", *res.ExitIP)
			assert.Contains(t, c.f.seen(), "example.com:443", "目标按主机名交给代理")
			row := u.row(good)
			require.NotNil(t, row.LastTestIp)
			assert.Equal(t, "203.0.113.7", *row.LastTestIp)
			assert.Nil(t, row.LastTestError)

			bad := u.proxyFor(c.scheme+"-bad", c.scheme, c.f, testUser, "wrong-"+testPass)
			res, err = u.svc.Test(u.ctx, bad)
			require.NoError(t, err)
			assert.False(t, res.Ok)
			require.NotNil(t, res.Error)
			assert.Equal(t, CodeAuthFailed, res.Error.Code, res.Error.Message)
			row = u.row(bad)
			require.NotNil(t, row.LastTestError)
			assert.Equal(t, CodeAuthFailed, *row.LastTestError)
			assert.Nil(t, row.LastTestIp)

			none := u.proxyFor(c.scheme+"-none", c.scheme, c.f, "", "")
			res, err = u.svc.Test(u.ctx, none)
			require.NoError(t, err)
			require.NotNil(t, res.Error)
			assert.Equal(t, CodeAuthFailed, res.Error.Code, "没给凭据：%s", res.Error.Message)

			_, err = u.svc.dialUpstream(u.ctx, u.row(good), "refused.test:443")
			var ue *UpstreamError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, CodeRefused, ue.Code, ue.Message)
			u.noSecrets(res)
			assert.NotContains(t, err.Error(), testPass)
		})
	}
	u.noSecrets(nil)
}

// 连不上代理、https 代理证书不受信任 → proxy_unreachable；回显正文没有 IP → ip_echo_failed；纯文本正文当 IP。
func TestTestResults(t *testing.T) {
	u := newUpstreamEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closed := ln.Addr().String()
	require.NoError(t, ln.Close())
	dead := u.create("dead", "http://"+testUser+":"+testPass+"@"+closed).ID
	res, err := u.svc.Test(u.ctx, dead)
	require.NoError(t, err)
	assert.False(t, res.Ok)
	assert.Equal(t, CodeUnreachable, res.Error.Code)
	assert.GreaterOrEqual(t, res.LatencyMs, int64(0))
	u.noSecrets(res)

	untrusted := newEnv(t, func(c *Config) { c.Settings.IPEchoURL = "https://example.com/" })
	f := newHTTPUpstream(t, u.echo, u.tlsSrv, "", "")
	host, port := f.addr()
	id := untrusted.create("tls", fmt.Sprintf("https://%s:%d", host, port)).ID
	res, err = untrusted.svc.Test(untrusted.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, CodeUnreachable, res.Error.Code, "代理证书不受系统根证书信任：%s", res.Error.Message)

	plain := u.proxyFor("plain", "http", newHTTPUpstream(t, u.echo, nil, "", ""), "", "")
	u.echoBody = " 2001:db8::1 \n"
	res, err = u.svc.Test(u.ctx, plain)
	require.NoError(t, err)
	require.True(t, res.Ok, "%+v", res.Error)
	assert.Equal(t, "2001:db8::1", *res.ExitIP)

	u.echoBody = "<html>blocked</html>"
	res, err = u.svc.Test(u.ctx, plain)
	require.NoError(t, err)
	assert.False(t, res.Ok)
	assert.Equal(t, CodeEchoFailed, res.Error.Code)
	row := u.row(plain)
	require.NotNil(t, row.LastTestError)
	assert.Equal(t, CodeEchoFailed, *row.LastTestError)
	assert.Nil(t, row.LastTestIp, "失败时清掉上次的出口 IP")
	v, err := u.svc.List(u.ctx)
	require.NoError(t, err)
	for _, p := range v {
		if p.ID == plain {
			require.NotNil(t, p.LastTest)
			assert.Equal(t, CodeEchoFailed, *p.LastTest.Error)
		}
	}

	_, err = u.svc.Test(u.ctx, ids.BrowserProxy())
	assert.Equal(t, "proxy_not_found", codeOf(err))
}

// 测出的出口 IP 变了：给用到这个代理的普通 orb 重新下发出口（带新时区，mode / proxyName 不变，所以 orbd 不断开）；
// IP 没变不重发。
func TestTestResendsTimezone(t *testing.T) {
	u := newUpstreamEnv(t)
	u.svc.cfg.Timezone = func(ip netip.Addr) string {
		return map[string]string{"203.0.113.7": "America/Los_Angeles", "198.51.100.9": "Europe/Berlin"}[ip.String()]
	}
	require.NoError(t, u.st.Q.CreateProvider(u.ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	fo := &fakeOrbs{st: u.st, features: map[string][]string{}, sent: map[string][]apigen.LinkCtlDesktopProxyParams{}, remote: map[string]netip.Addr{}}
	u.svc.orbs = fo
	id := u.proxyFor("home", "http", newHTTPUpstream(t, u.echo, nil, "", ""), "", "")
	orb := u.orb("ready", "")
	fo.with(func(f *fakeOrbs) { f.features[orb] = []string{"desktop", "browser-proxy"} })
	u.override(orb, &id)

	test := func() {
		t.Helper()
		res, err := u.svc.Test(u.ctx, id)
		require.NoError(t, err)
		require.True(t, res.Ok, "%+v", res.Error)
	}
	test()
	sent := fo.sentTo(orb)
	require.Len(t, sent, 1, "出口 IP 从无到有：重发")
	assert.Equal(t, apigen.LinkCtlDesktopProxyParams{
		Mode: apigen.LinkCtlDesktopProxyModeProxy, ProxyName: new("home"), Source: apigen.OrbDesktopProxySourceOverride, Timezone: new("America/Los_Angeles"),
	}, sent[0])
	test()
	assert.Len(t, fo.sentTo(orb), 1, "IP 没变不重发")
	u.echoBody = "ip=198.51.100.9\n"
	test()
	sent = fo.sentTo(orb)
	require.Len(t, sent, 2)
	assert.Equal(t, new("Europe/Berlin"), sent[1].Timezone)
}

func TestParseEchoIP(t *testing.T) {
	for body, want := range map[string]string{
		"fl=1\nh=www.cloudflare.com\nip=198.51.100.9\nts=1\n": "198.51.100.9",
		"ip= 2001:db8::2 \r\nloc=US\r\n":                      "2001:db8::2",
		"  192.0.2.1\n":                                       "192.0.2.1",
		"::ffff:192.0.2.3":                                    "192.0.2.3",
	} {
		got, ok := parseEchoIP(body)
		assert.True(t, ok, body)
		assert.Equal(t, want, got, body)
	}
	for _, body := range []string{"", "ip=not-an-ip\n", "hello", "192.0.2.1 extra"} {
		_, ok := parseEchoIP(body)
		assert.False(t, ok, body)
	}
}

// 每台 orb 一个隧道集合，共用全局额度；closeOrbTunnels 关掉旧集合，之后换新集合。
func TestOrbTunnels(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Settings.MaxTunnelsPerOrb, c.Settings.MaxTunnels = 2, 3 })
	a := e.svc.orbTunnels("orb-a")
	assert.Same(t, a, e.svc.orbTunnels("orb-a"))
	assert.Equal(t, 2, a.Max)
	assert.Equal(t, 10*time.Minute, a.Idle)
	_, err := a.Reserve()
	require.NoError(t, err)
	_, err = a.Reserve()
	require.NoError(t, err)
	_, err = a.Reserve()
	assert.Error(t, err, "超出每台 orb 的额度")
	b := e.svc.orbTunnels("orb-b")
	_, err = b.Reserve()
	require.NoError(t, err)
	_, err = b.Reserve()
	assert.Error(t, err, "超出全局额度")

	e.svc.closeOrbTunnels("orb-a")
	assert.Zero(t, a.Count())
	_, err = a.Reserve()
	assert.Error(t, err, "旧集合已关闭")
	fresh := e.svc.orbTunnels("orb-a")
	assert.NotSame(t, a, fresh)
	_, err = fresh.Reserve()
	assert.NoError(t, err, "关闭归还了全局额度")
}
