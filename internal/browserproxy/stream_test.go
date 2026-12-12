package browserproxy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M36 S5：有效出口、下发与 browser_proxy 流。

// fakeOrbs 是 orbs.Service 的替身：features 里有的 orb 视为已 hello（对应特性），desktop.proxy 记下而不真发。
type fakeOrbs struct {
	st *store.Store

	mu        sync.Mutex
	features  map[string][]string
	sent      map[string][]apigen.LinkCtlDesktopProxyParams
	sendErr   error
	ensureErr error
	refreshed []string
	// remote 是各 orb 的 link 来源 IP（LinkRemoteIP）。
	remote map[string]netip.Addr
}

func (f *fakeOrbs) Get(ctx context.Context, orbID string) (db.Orb, error) {
	o, err := f.st.Q.GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return o, orbs.ErrNotFound
	}
	return o, err
}

func (f *fakeOrbs) LiveFeatures(orbID string) ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fs, ok := f.features[orbID]
	return fs, ok
}

func (f *fakeOrbs) EnsureUsable(context.Context, string, string, bool, time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ensureErr
}

func (f *fakeOrbs) SendDesktopProxy(_ context.Context, orbID string, p apigen.LinkCtlDesktopProxyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fs, ok := f.features[orbID]
	switch {
	case !ok:
		return orbs.ErrOrbNotReady
	case !contains(fs, orbs.FeatureBrowserProxy):
		return orbs.ErrOrbdOutdated
	case f.sendErr != nil:
		return f.sendErr
	}
	f.sent[orbID] = append(f.sent[orbID], p)
	return nil
}

func (f *fakeOrbs) RefreshDesktop(_ context.Context, orbID string) {
	f.mu.Lock()
	f.refreshed = append(f.refreshed, orbID)
	f.mu.Unlock()
}

func (f *fakeOrbs) LinkRemoteIP(orbID string) (netip.Addr, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ip, ok := f.remote[orbID]
	return ip, ok
}

func (f *fakeOrbs) sentTo(orbID string) []apigen.LinkCtlDesktopProxyParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]apigen.LinkCtlDesktopProxyParams(nil), f.sent[orbID]...)
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// streamEnv 是带假 orbs、上游代理与回显后端的环境。
type streamEnv struct {
	*env
	orbs    *fakeOrbs
	backend string
}

func newStreamEnv(t *testing.T, mod func(*Config)) *streamEnv {
	e := newEnv(t, mod)
	require.NoError(t, e.st.Q.CreateProvider(e.ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	fo := &fakeOrbs{st: e.st, features: map[string][]string{}, sent: map[string][]apigen.LinkCtlDesktopProxyParams{}, remote: map[string]netip.Addr{}}
	e.svc.orbs = fo
	return &streamEnv{env: e, orbs: fo, backend: tcpEcho(t)}
}

// tcpEcho 起一个 TCP 回显服务，返回地址。
func tcpEcho(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

// liveOrb 新建一台已 hello、带 browser-proxy 的普通 orb。
func (e *streamEnv) liveOrb() string {
	id := e.orb("ready", "")
	e.orbs.with(func(f *fakeOrbs) { f.features[id] = []string{orbs.FeatureDesktop, orbs.FeatureBrowserProxy} })
	return id
}

// with 在锁内修改替身的状态（ServeStream 在别的协程里读它）。
func (f *fakeOrbs) with(fn func(f *fakeOrbs)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// httpProxy 新建一条指向假 HTTP 上游（隧道接到回显后端）的代理。
func (e *streamEnv) httpProxy(name, user, pass string) (string, *fakeUpstream) {
	f := newHTTPUpstream(e.t, e.backend, nil, user, pass)
	host, port := f.addr()
	cred := ""
	if user != "" {
		cred = user + ":" + pass + "@"
	}
	return e.create(name, fmt.Sprintf("http://%s%s", cred, net.JoinHostPort(host, fmt.Sprint(port)))).ID, f
}

// link 建一对 link 会话：服务端把每条流交给 ServeStream（orbID 固定），返回客户端会话。
func (e *streamEnv) link(orbID string) *link.Session {
	t := e.t
	c1, c2 := net.Pipe()
	cli, err := link.NewConnSession(c1, true)
	require.NoError(t, err)
	srv, err := link.NewConnSession(c2, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close(); _ = srv.Close() })
	go func() {
		for {
			st, err := srv.AcceptStream(context.Background())
			if err != nil {
				return
			}
			go func() {
				defer st.Close()
				e.svc.ServeStream(context.Background(), orbID, st.Header, st)
			}()
		}
	}()
	return cli
}

// open 开一条 browser_proxy 流并读出应答行。
func open(t *testing.T, sess *link.Session, target string) (apigen.LinkBrowserProxyReply, *link.Stream) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := sess.Open(ctx, link.StreamHeader{T: link.StreamBrowserProxy, Target: target})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_ = st.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := st.ReadLine(4096)
	require.NoError(t, err)
	_ = st.SetReadDeadline(time.Time{})
	var r apigen.LinkBrowserProxyReply
	require.NoError(t, json.Unmarshal(line, &r))
	return r, st
}

func replyCode(r apigen.LinkBrowserProxyReply) string {
	if r.Ok {
		return "ok"
	}
	if r.Code == nil {
		return "?"
	}
	return *r.Code
}

// echoes 断言隧道双向转发（经假上游接到回显后端）。
func echoes(t *testing.T, st *link.Stream) {
	t.Helper()
	_, err := io.WriteString(st, "ping")
	require.NoError(t, err)
	got := make([]byte, 4)
	_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(st, got)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(got))
}

// closedWithin 断言隧道在 d 内被控制面关掉（读到 EOF / 错误，而不是超时）。
func closedWithin(t *testing.T, st *link.Stream, d time.Duration) {
	t.Helper()
	_ = st.SetReadDeadline(time.Now().Add(d))
	_, err := st.Read(make([]byte, 1))
	require.Error(t, err)
	var ne net.Error
	assert.False(t, errors.As(err, &ne) && ne.Timeout(), "隧道应在 %s 内被关闭: %v", d, err)
}

// 有效出口：临时覆盖 > Profile 绑定 > 直连；覆盖为空串是直连；所选代理不存在时仍按代理、没有名字。
func TestEffective(t *testing.T) {
	e := newStreamEnv(t, nil)
	home, _ := e.httpProxy("家里", "", "")
	office, _ := e.httpProxy("公司", "", "")
	withProxy := e.profile("工作", home)
	noProxy := e.profile("个人", "")
	orb := e.liveOrb()

	check := func(mode apigen.LinkCtlDesktopProxyMode, name string, src apigen.OrbDesktopProxySource, proxyID string) {
		t.Helper()
		p, bp, err := e.svc.Effective(e.ctx, orb)
		require.NoError(t, err)
		assert.Equal(t, mode, p.Mode)
		assert.Equal(t, src, p.Source)
		if name == "" {
			assert.Nil(t, p.ProxyName)
		} else {
			require.NotNil(t, p.ProxyName)
			assert.Equal(t, name, *p.ProxyName)
		}
		if proxyID == "" {
			assert.Nil(t, bp)
		} else {
			require.NotNil(t, bp)
			assert.Equal(t, proxyID, bp.ID)
		}
		r, err := e.svc.Resolver(e.ctx, orb)
		require.NoError(t, err)
		assert.Equal(t, p, r)
	}

	check(apigen.LinkCtlDesktopProxyModeDirect, "", apigen.OrbDesktopProxySourceDefault, "") // 没有 orb_desktops 行
	e.bind(orb, noProxy)
	check(apigen.LinkCtlDesktopProxyModeDirect, "", apigen.OrbDesktopProxySourceDefault, "")
	e.bind(orb, withProxy)
	check(apigen.LinkCtlDesktopProxyModeProxy, "家里", apigen.OrbDesktopProxySourceProfile, home)
	direct := ""
	e.override(orb, &direct)
	check(apigen.LinkCtlDesktopProxyModeDirect, "", apigen.OrbDesktopProxySourceOverride, "")
	e.override(orb, &office)
	check(apigen.LinkCtlDesktopProxyModeProxy, "公司", apigen.OrbDesktopProxySourceOverride, office)
	e.override(orb, nil)
	check(apigen.LinkCtlDesktopProxyModeProxy, "家里", apigen.OrbDesktopProxySourceProfile, home)

	gone := ids.BrowserProxy()
	e.override(orb, &gone)
	check(apigen.LinkCtlDesktopProxyModeProxy, "", apigen.OrbDesktopProxySourceOverride, "")
}

// 出口时区：代理模式按所选代理最近一次测试的出口 IP，直连按 orb 的 link 来源 IP；只查公网地址；没配城市库时不带。
// 助手的电脑与 box 不能选出口：Resolver 固定直连（不看覆盖），带 link 来源 IP 的时区。
func TestEffectiveTimezone(t *testing.T) {
	zones := map[string]string{"203.0.113.7": "America/Los_Angeles", "198.51.100.9": "Europe/Berlin", "10.0.0.5": "Asia/Tokyo"}
	e := newStreamEnv(t, func(c *Config) { c.Timezone = func(ip netip.Addr) string { return zones[ip.String()] } })
	home, _ := e.httpProxy("家里", "", "")
	orb := e.liveOrb()
	tz := func(id string) *string {
		t.Helper()
		p, err := e.svc.Resolver(e.ctx, id)
		require.NoError(t, err)
		return p.Timezone
	}
	setRemote := func(id, ip string) { e.orbs.with(func(f *fakeOrbs) { f.remote[id] = netip.MustParseAddr(ip) }) }

	assert.Nil(t, tz(orb), "直连且没有 link 来源 IP")
	setRemote(orb, "198.51.100.9")
	assert.Equal(t, new("Europe/Berlin"), tz(orb))
	setRemote(orb, "::ffff:198.51.100.9")
	assert.Equal(t, new("Europe/Berlin"), tz(orb), "IPv4 映射地址按 IPv4 查")
	setRemote(orb, "10.0.0.5")
	assert.Nil(t, tz(orb), "私有地址不查")

	setRemote(orb, "198.51.100.9")
	e.override(orb, &home)
	assert.Nil(t, tz(orb), "代理还没测出出口 IP：不退回 link 来源")
	_, err := e.st.DB.ExecContext(e.ctx, "UPDATE browser_proxies SET last_test_ip = ? WHERE id = ?", "203.0.113.7", home)
	require.NoError(t, err)
	assert.Equal(t, new("America/Los_Angeles"), tz(orb), "代理模式按代理的出口 IP")
	p, _, err := e.svc.Effective(e.ctx, orb)
	require.NoError(t, err)
	assert.Equal(t, new("America/Los_Angeles"), p.Timezone, "Effective 与 Resolver 一致")

	box := e.orb("ready", "")
	_, err = e.st.DB.ExecContext(e.ctx, "UPDATE orbs SET box = 1 WHERE id = ?", box)
	require.NoError(t, err)
	e.override(box, &home)
	setRemote(box, "198.51.100.9")
	p, err = e.svc.Resolver(e.ctx, box)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlDesktopProxyParams{
		Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault, Timezone: new("Europe/Berlin"),
	}, p, "box 固定直连，不看覆盖")

	plain := newStreamEnv(t, nil)
	other := plain.liveOrb()
	plain.orbs.with(func(f *fakeOrbs) { f.remote[other] = netip.MustParseAddr("198.51.100.9") })
	p, err = plain.svc.Resolver(plain.ctx, other)
	require.NoError(t, err)
	assert.Nil(t, p.Timezone, "没配城市库时不带时区")
}

// browser_proxy 流：只接受带 browser-proxy 的普通 orb；直连时 proxy_off；代理已删除 proxy_missing；D4 目标拒绝；
// 目标格式；隧道额度；上游的认证失败与不可达（说明里不带代理地址与凭据）；成功时双向转发，目标按主机名交给代理。
func TestServeStream(t *testing.T) {
	e := newStreamEnv(t, func(c *Config) { c.Settings.MaxTunnelsPerOrb = 2 })
	pid, up := e.httpProxy("家里", testUser, testPass)

	// 种类与特性
	runner := e.orb("ready", "")
	_, err := e.st.DB.ExecContext(e.ctx, "UPDATE orbs SET kind = 'runner' WHERE id = ?", runner)
	require.NoError(t, err)
	coord, box := e.orb("ready", ""), e.orb("ready", "")
	_, err = e.st.DB.ExecContext(e.ctx, "UPDATE orbs SET coordinator = 1 WHERE id = ?", coord)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, "UPDATE orbs SET box = 1 WHERE id = ?", box)
	require.NoError(t, err)
	old := e.orb("ready", "")
	e.orbs.with(func(f *fakeOrbs) { f.features[old] = []string{orbs.FeatureDesktop} })
	for name, id := range map[string]string{"runner": runner, "coordinator": coord, "box": box, "old orbd": old} {
		if name != "old orbd" {
			e.orbs.with(func(f *fakeOrbs) { f.features[id] = []string{orbs.FeatureBrowserProxy} })
		}
		e.override(id, &pid)
		r, _ := open(t, e.link(id), "example.com:443")
		assert.Equal(t, CodeNotAllowed, replyCode(r), name)
	}

	orb := e.liveOrb()
	sess := e.link(orb)
	r, _ := open(t, sess, "example.com:443")
	assert.Equal(t, CodeProxyOff, replyCode(r), "有效出口是直连")

	gone := ids.BrowserProxy()
	e.override(orb, &gone)
	r, _ = open(t, sess, "example.com:443")
	assert.Equal(t, CodeProxyMissing, replyCode(r))

	// 额度在服务端转发结束后才归还（tun.Run），客户端关掉流之后要等它回到 0，否则下一条可能拿到 tunnel_limit
	drained := func() {
		t.Helper()
		require.Eventually(t, func() bool { return e.svc.orbTunnels(orb).Count() == 0 }, 5*time.Second, 10*time.Millisecond)
	}
	e.override(orb, &pid)
	r, st := open(t, sess, "Example.COM.:443")
	require.True(t, r.Ok, "%+v", r)
	echoes(t, st)
	assert.Contains(t, up.seen(), "example.com:443", "主机名小写、去掉结尾的点后原样交给代理")
	_ = st.Close()
	drained()

	for _, target := range []string{
		"127.0.0.1:80", "10.1.2.3:443", "192.168.1.1:80", "169.254.169.254:80", "100.64.0.1:80", "[::1]:443", "[fe80::1]:80",
		"[::ffff:127.0.0.1]:80", "localhost:80", "app.localhost:3000", "intranet:80", "nas.local:443", "db.internal:5432",
		"router.lan:80", "printer.home.arpa:631", "127.1:80", "0x7f.1:80", "10.0.0.010:80",
	} {
		r, _ := open(t, sess, target)
		assert.Equal(t, CodeTargetDenied, replyCode(r), target)
	}
	for _, target := range []string{"example.com", "example.com:0", "example.com:65536", "exa mple.com:80", ":443", "example.com:08"} {
		r, _ := open(t, sess, target)
		assert.Equal(t, CodeInvalidTarget, replyCode(r), target)
	}
	for _, target := range []string{"8.8.8.8:443", "[2606:4700::1111]:443", "sub.example.co.uk:8443"} {
		r, st := open(t, sess, target)
		assert.True(t, r.Ok, "%s: %+v", target, r)
		_ = st.Close()
		drained()
	}

	// 额度：每台 orb 2 条
	r1, st1 := open(t, sess, "a.example.com:443")
	r2, _ := open(t, sess, "b.example.com:443")
	r3, _ := open(t, sess, "c.example.com:443")
	assert.True(t, r1.Ok)
	assert.True(t, r2.Ok)
	assert.Equal(t, CodeTunnelLimit, replyCode(r3))
	echoes(t, st1)

	// 上游错误
	bad := e.create("密码错", "http://u:wrong@"+hostPort(e.row(pid))).ID
	e.override(orb, &bad)
	sess2 := e.link(orb)
	e.svc.closeOrbTunnels(orb)
	r, _ = open(t, sess2, "example.com:443")
	assert.Equal(t, CodeAuthFailed, replyCode(r))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	deadAddr := ln.Addr().String()
	require.NoError(t, ln.Close())
	dead := e.create("不可达", "http://"+testUser+":"+testPass+"@"+deadAddr).ID
	e.override(orb, &dead)
	r, _ = open(t, sess2, "example.com:443")
	assert.Equal(t, CodeUnreachable, replyCode(r))
	require.NotNil(t, r.Message)
	assert.NotContains(t, *r.Message, deadAddr, "不把代理地址发进 orb")
	assert.Contains(t, *r.Message, "unreachable")
	e.noSecrets(r)
}

// Apply：按有效出口下发 desktop.proxy 并关掉控制面这边该 orb 的旧隧道；改代理（Update）对用到它的 orb、改 Profile 的
// 代理（ApplyProfile）对绑定它的 orb 都会重新下发；不在线只记日志；box 不下发。setOrbDesktopProxy 的写库与下发。
func TestApply(t *testing.T) {
	e := newStreamEnv(t, nil)
	pid, _ := e.httpProxy("家里", "", "")
	prof := e.profile("工作", pid)
	orb := e.liveOrb()
	e.bind(orb, prof)
	sess := e.link(orb)
	r, st := open(t, sess, "example.com:443")
	require.True(t, r.Ok, "%+v", r)
	echoes(t, st)

	// 改绑定（desktop 的 BindingChanged 接到这里）：下发新的有效出口，旧隧道关闭。
	require.NoError(t, e.svc.Apply(e.ctx, orb))
	sent := e.orbs.sentTo(orb)
	require.Len(t, sent, 1)
	assert.Equal(t, apigen.LinkCtlDesktopProxyModeProxy, sent[0].Mode)
	assert.Equal(t, "家里", *sent[0].ProxyName)
	closedWithin(t, st, time.Second)

	// 改代理：用到它的 orb 重新下发、旧隧道关闭。
	r, st = open(t, sess, "example.com:443")
	require.True(t, r.Ok)
	_, err := e.svc.Update(e.ctx, pid, apigen.BrowserProxyPatch{Name: new("新家")})
	require.NoError(t, err)
	sent = e.orbs.sentTo(orb)
	require.Len(t, sent, 2)
	assert.Equal(t, "新家", *sent[1].ProxyName)
	closedWithin(t, st, time.Second)

	// 改 Profile 的代理：绑定它的 orb 重新下发。
	e.svc.ApplyProfile(e.ctx, prof)
	assert.Len(t, e.orbs.sentTo(orb), 3)

	// 不在线、旧 orbd：不报错；box：不下发。
	offline := e.orb("frozen", "")
	e.bind(offline, prof)
	assert.NoError(t, e.svc.Apply(e.ctx, offline))
	box := e.orb("ready", "")
	_, err = e.st.DB.ExecContext(e.ctx, "UPDATE orbs SET box = 1 WHERE id = ?", box)
	require.NoError(t, err)
	e.orbs.with(func(f *fakeOrbs) { f.features[box] = []string{orbs.FeatureBrowserProxy} })
	require.NoError(t, e.svc.Apply(e.ctx, box))
	assert.Empty(t, e.orbs.sentTo(box))

	// setOrbDesktopProxy
	override := func() *string {
		d, err := e.st.Q.GetOrbDesktop(e.ctx, db.GetOrbDesktopParams{OrbID: orb, Screen: "main"})
		require.NoError(t, err)
		return d.ProxyOverride
	}
	require.NoError(t, e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceDirect}))
	require.NotNil(t, override())
	assert.Empty(t, *override())
	last := e.orbs.sentTo(orb)
	assert.Equal(t, apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceOverride}, last[len(last)-1])
	require.NoError(t, e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceProxy, ProxyID: &pid}))
	assert.Equal(t, pid, *override())
	require.NoError(t, e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceFollow}))
	assert.Nil(t, override())
	assert.Contains(t, e.orbs.refreshed, orb)

	missing := ids.BrowserProxy()
	err = e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceProxy, ProxyID: &missing})
	assert.Equal(t, "proxy_not_found", codeOf(err))
	assert.Equal(t, "invalid_request", codeOf(e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceProxy})))
	assert.Equal(t, "invalid_request", codeOf(e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: "socks"})))
	assert.Equal(t, "not_supported", codeOf(e.svc.SetOrbOverride(e.ctx, box, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceDirect})))

	// orbd 不支持：不改库。
	e.orbs.with(func(f *fakeOrbs) { f.ensureErr = orbs.ErrOrbdOutdated })
	err = e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceDirect})
	assert.ErrorIs(t, err, orbs.ErrOrbdOutdated)
	assert.Nil(t, override(), "orbd 不支持时不改库")
	e.orbs.with(func(f *fakeOrbs) { f.ensureErr = nil })

	// 下发失败：502 orbd_unreachable，新值保留。
	e.orbs.with(func(f *fakeOrbs) { f.sendErr = errors.New("ctl closed") })
	err = e.svc.SetOrbOverride(e.ctx, orb, apigen.OrbDesktopProxyPut{Choice: apigen.OrbDesktopProxyChoiceDirect})
	var se *Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "orbd_unreachable", se.Code)
	assert.Equal(t, http.StatusBadGateway, se.Status)
	require.NotNil(t, override())
	assert.Empty(t, *override(), "下发失败时新值保留")
}
