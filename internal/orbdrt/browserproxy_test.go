//go:build linux

// 出口转发器依赖 /proc 与 NETLINK_SOCK_DIAG，只在 Linux（orb 内）运行。

package orbdrt

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// M36 S3：桌面 Chromium 的出口转发器（browserproxy.go）。

// proxyConnect 经转发器发 CONNECT target（pipelined 紧跟在请求头之后一起写出），返回连接、读取器与回应。
func proxyConnect(t *testing.T, proxyAddr, target, pipelined string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	c, err := net.DialTimeout("tcp", proxyAddr, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	_, err = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Connection: keep-alive\r\n\r\n%s", target, target, pipelined)
	require.NoError(t, err)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	require.NoError(t, err)
	_ = c.SetReadDeadline(time.Time{})
	return c, br, resp
}

// proxyClient 是把转发器当 http 代理用的客户端。
func proxyClient(t *testing.T, proxyAddr string) *http.Client {
	t.Helper()
	u, err := url.Parse("http://" + proxyAddr)
	require.NoError(t, err)
	tr := &http.Transport{Proxy: http.ProxyURL(u)}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

func setDesktopProxy(t *testing.T, cp *fakeCP, mode apigen.LinkCtlDesktopProxyMode, source apigen.OrbDesktopProxySource) error {
	t.Helper()
	var res apigen.LinkCtlOkResult
	return cp.call(t, string(apigen.MethodDesktopProxy), apigen.LinkCtlDesktopProxyParams{Mode: mode, Source: source}, &res)
}

// emptyProcRoot 是一个空的假 procfs：读 net/tcp 失败，所有连接都判不出来源（按桌面处理）。
func emptyProcRoot(c *Config) { c.ProcRoot = filepath.Join(os.TempDir(), "oryn-no-such-proc") }

// 收到 desktop.proxy 之前：桌面（判不出来源）的连接一律 503 并带 X-Oryn-Proxy-Error，CONNECT 与 absolute-form 都是。
func TestBrowserProxyUnconfigured(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, emptyProcRoot)
	require.NotNil(t, rt.browserProxy)
	addr := rt.browserProxy.ln.Addr().String()
	echo, ok := echoListener(t, "tcp", "127.0.0.1:0")
	require.True(t, ok)

	_, _, resp := proxyConnect(t, addr, "127.0.0.1:"+strconv.Itoa(echo), "")
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "proxy_unconfigured", resp.Header.Get(proxyErrorHeader))

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("不应到达源站") }))
	t.Cleanup(origin.Close)
	resp, err := proxyClient(t, addr).Get(origin.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "proxy_unconfigured", resp.Header.Get(proxyErrorHeader))

	st := rt.browserProxy.state()
	assert.Equal(t, apigen.OrbDesktopProxyModeUnconfigured, st.Mode)
	assert.Nil(t, st.Source)
	require.NotNil(t, st.UnknownConns)
	assert.EqualValues(t, 2, *st.UnknownConns, "两条连接都判不出来源")

	// origin-form 与 https absolute-form 都不接受。
	for _, raw := range []string{"GET / HTTP/1.1\r\nHost: x\r\n\r\n", "GET https://example.test/ HTTP/1.1\r\nHost: example.test\r\n\r\n"} {
		c, err := net.Dial("tcp", addr)
		require.NoError(t, err)
		_, err = io.WriteString(c, raw)
		require.NoError(t, err)
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		require.NoError(t, err)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, raw)
		_ = c.Close()
	}
}

// 直连：CONNECT 隧道双向转发（含紧跟 CONNECT 的预读字节），absolute-form 去掉 Proxy-Connection 后转给源站。
func TestBrowserProxyDirect(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, emptyProcRoot)
	addr := rt.browserProxy.ln.Addr().String()
	require.NoError(t, setDesktopProxy(t, cp, apigen.LinkCtlDesktopProxyModeDirect, apigen.OrbDesktopProxySourceDefault))
	st := rt.browserProxy.state()
	assert.Equal(t, apigen.OrbDesktopProxyModeDirect, st.Mode)
	require.NotNil(t, st.Source)
	assert.Equal(t, apigen.OrbDesktopProxySourceDefault, *st.Source)

	echo, ok := echoListener(t, "tcp", "127.0.0.1:0")
	require.True(t, ok)
	c, br, resp := proxyConnect(t, addr, "127.0.0.1:"+strconv.Itoa(echo), "early;")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_, err := io.WriteString(c, "late")
	require.NoError(t, err)
	got := make([]byte, len("early;late"))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(br, got)
	require.NoError(t, err)
	assert.Equal(t, "early;late", string(got))

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Proxy-Connection", r.Header.Get("Proxy-Connection"))
		w.Header().Set("X-Forwarded-For-Seen", r.Header.Get("X-Forwarded-For"))
		_, _ = io.WriteString(w, "hello "+r.Host+r.URL.RequestURI())
	}))
	t.Cleanup(origin.Close)
	req, err := http.NewRequest(http.MethodGet, origin.URL+"/p?q=1", nil)
	require.NoError(t, err)
	req.Header.Set("Proxy-Connection", "keep-alive")
	resp, err = proxyClient(t, addr).Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "hello "+strings.TrimPrefix(origin.URL, "http://")+"/p?q=1", string(body))
	assert.Empty(t, resp.Header.Get("X-Proxy-Connection"), "Proxy-Connection 不转给源站")
	assert.Empty(t, resp.Header.Get("X-Forwarded-For-Seen"), "不加 X-Forwarded-For")

	// 拨不通的目标：502，不带 X-Oryn-Proxy-Error（不是出口配置的问题）。
	_, _, resp = proxyConnect(t, addr, "127.0.0.1:"+strconv.Itoa(freePort(t)), "")
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	assert.Empty(t, resp.Header.Get(proxyErrorHeader))
}

// 切换出口：(mode, name) 变化时按旧出口建立的隧道与 http 上游连接 1s 内关闭；只有 source 变化时不断开。
// 切到代理模式后的新连接经 link 交 orynd（这里 orynd 拒绝，失败关闭、不直连）。
func TestBrowserProxySwitchClosesConns(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, emptyProcRoot)
	addr := rt.browserProxy.ln.Addr().String()
	require.NoError(t, setDesktopProxy(t, cp, apigen.LinkCtlDesktopProxyModeDirect, apigen.OrbDesktopProxySourceDefault))

	echo, ok := echoListener(t, "tcp", "127.0.0.1:0")
	require.True(t, ok)
	tun, tunR, resp := proxyConnect(t, addr, "127.0.0.1:"+strconv.Itoa(echo), "")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// 长响应：上游连接被关时 handler 的 ctx 结束。
	upstreamGone := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "streaming")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamGone)
	}))
	t.Cleanup(origin.Close)
	streamResp, err := proxyClient(t, addr).Get(origin.URL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = streamResp.Body.Close() })
	head := make([]byte, len("streaming"))
	_, err = io.ReadFull(streamResp.Body, head)
	require.NoError(t, err)

	// 只换来源与时区：不断开（时区等桌面浏览器下次启动才用）；时区随状态上报，不认识的名字忽略、不影响出口。
	var okRes apigen.LinkCtlOkResult
	require.NoError(t, cp.call(t, string(apigen.MethodDesktopProxy), apigen.LinkCtlDesktopProxyParams{
		Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceOverride, Timezone: new("America/Argentina/Buenos_Aires"),
	}, &okRes))
	require.NotNil(t, rt.browserProxy.state().Timezone)
	assert.Equal(t, "America/Argentina/Buenos_Aires", *rt.browserProxy.state().Timezone)
	for _, bad := range []string{"UTC", "../../etc/passwd", "America/New York", "America//X", "a/" + strings.Repeat("b", 64)} {
		require.NoError(t, cp.call(t, string(apigen.MethodDesktopProxy), apigen.LinkCtlDesktopProxyParams{
			Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceOverride, Timezone: new(bad),
		}, &okRes), bad)
		assert.Nil(t, rt.browserProxy.state().Timezone, "%q 不是 Area/Location 形式的 IANA 名，忽略", bad)
		assert.Equal(t, apigen.OrbDesktopProxyModeDirect, rt.browserProxy.state().Mode, bad)
	}
	_, err = io.WriteString(tun, "ping")
	require.NoError(t, err)
	pong := make([]byte, 4)
	_ = tun.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(tunR, pong)
	require.NoError(t, err, "只换来源时隧道照常")
	assert.Equal(t, "ping", string(pong))
	select {
	case <-upstreamGone:
		t.Fatal("只换来源时 http 上游连接不应断开")
	default:
	}

	orynd := serveBrowserProxyStreams(t, cp)
	orynd.set(proxyRefuse("proxy_unreachable", "unreachable"))
	err = setDesktopProxy(t, cp, apigen.LinkCtlDesktopProxyModeProxy, apigen.OrbDesktopProxySourceProfile)
	require.NoError(t, err)
	assert.Equal(t, apigen.OrbDesktopProxyModeProxy, rt.browserProxy.state().Mode)
	var ce *link.CtlError

	start := time.Now()
	_ = tun.SetReadDeadline(time.Now().Add(time.Second))
	_, err = tunR.ReadByte()
	require.Error(t, err)
	assert.NotErrorIs(t, err, os.ErrDeadlineExceeded, "隧道应在 1s 内被关闭")
	select {
	case <-upstreamGone:
	case <-time.After(time.Second - time.Since(start)):
		t.Fatal("http 上游连接没有在 1s 内关闭")
	}

	_, _, resp = proxyConnect(t, addr, "127.0.0.1:"+strconv.Itoa(echo), "")
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode, "之后的新连接按新出口（经 link），失败关闭")
	assert.Equal(t, "proxy_unreachable", resp.Header.Get(proxyErrorHeader))

	// 未知的 mode / source。
	for _, p := range []apigen.LinkCtlDesktopProxyParams{{Mode: "socks", Source: apigen.OrbDesktopProxySourceDefault}, {Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: "x"}} {
		var res apigen.LinkCtlOkResult
		err := cp.call(t, string(apigen.MethodDesktopProxy), p, &res)
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, link.CodeInvalidParams, ce.Code)
	}
}

// 别的进程（确认在桌面进程组之外）的连接一律直连，不受 unconfigured 影响，也不随切换断开。
func TestBrowserProxyOtherDirect(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil) // 真实 /proc：测试进程自己的连接 → other（没有桌面浏览器）
	addr := rt.browserProxy.ln.Addr().String()
	echo, ok := echoListener(t, "tcp", "127.0.0.1:0")
	require.True(t, ok)
	tun, tunR, resp := proxyConnect(t, addr, "127.0.0.1:"+strconv.Itoa(echo), "x")
	require.Equal(t, http.StatusOK, resp.StatusCode, "unconfigured 时别的进程照常直连")
	require.NoError(t, setDesktopProxy(t, cp, apigen.LinkCtlDesktopProxyModeDirect, apigen.OrbDesktopProxySourceDefault))
	require.NoError(t, setDesktopProxy(t, cp, apigen.LinkCtlDesktopProxyModeProxy, apigen.OrbDesktopProxySourceDefault))
	_, err := io.WriteString(tun, "y")
	require.NoError(t, err)
	got := make([]byte, 2)
	_ = tun.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(tunR, got)
	require.NoError(t, err, "别的进程的隧道不随出口切换断开")
	assert.Equal(t, "xy", string(got))
	assert.Nil(t, rt.browserProxy.state().UnknownConns)
}

// 转发器端口是保留端口：portal 拒绝，受管服务不能占用。
func TestBrowserProxyReservedPort(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	port := rt.browserProxy.port()
	require.Positive(t, port)
	assert.True(t, rt.reservedPort(port))
	_, rep := openPortal(t, cp, port)
	assert.False(t, rep.Ok)
	require.NotNil(t, rep.Code)
	assert.Equal(t, "forbidden_port", *rep.Code)
}

func writePolicy(t *testing.T, mutate func(map[string]any)) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "images", "orb", "chromium-policy.json"))
	require.NoError(t, err)
	var pol map[string]any
	require.NoError(t, json.Unmarshal(b, &pol))
	if mutate != nil {
		mutate(pol)
	}
	b, err = json.Marshal(pol)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "oryn.json")
	require.NoError(t, os.WriteFile(p, b, 0o644))
	return p
}

// 用完整普通桌面 hello 走真实控制面，防止新增特性挤掉列表尾部的出口、Docker 或 SSH。
// 保持 spawning：hello 要先下发出口，不必执行 setup 或启动桌面和 dockerd。
func TestDesktopHelloAppliesDefaultProxy(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t, ctx, t.TempDir())
	svc := orbs.New(orbs.Config{TokenKey: make([]byte, 32)}, st, jobs.New(st), nil, nil)
	t.Cleanup(svc.Close)
	srv := httptest.NewServer(svc.LinkHandler())
	t.Cleanup(srv.Close)
	id, token := ids.Orb(), ids.Token("oot")
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{
		ID: id, ProviderID: "prov_1", Type: "small", State: orbs.StateSpawning, StateChangedAt: 1, TokenHash: ids.Hash(token), CreatedAt: 1,
	}))

	// link_up 在出口下发应答之后发布，不靠等待一段时间来猜测是否下发。
	up := make(chan struct{})
	connected := sync.OnceFunc(func() { close(up) })
	svc.Subscribe(func(e orbs.Event) {
		if e.Kind == orbs.EventLinkUp {
			connected()
		}
	})
	rt, err := New(Config{
		URL: srv.URL, OrbID: id, Token: token, Home: t.TempDir(), AgentBin: fakeompBin,
		Desktop: true, NestedDocker: true, DesktopTmpDir: t.TempDir(), DesktopCDPAddr: "127.0.0.1:0",
		EgressAddr: "127.0.0.1:0", SSHAddr: "127.0.0.1:0", BrowserProxyAddr: "127.0.0.1:0",
		BrowserPolicyPath: filepath.Join(t.TempDir(), "policy.json"),
	})
	require.NoError(t, err)
	require.NotNil(t, rt.browserProxy)
	rt.cfg.BrowserPolicyPath = writePolicy(t, func(p map[string]any) {
		p["ProxySettings"].(map[string]any)["ProxyServer"] = "http://" + rt.browserProxy.ln.Addr().String()
	})
	want := rt.hello().Features
	require.Subset(t, want, []string{"box", "desktop", "desktop-apps", "desktop-screens", "desktop-demo", "browser-proxy", "docker", "ssh"})
	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()
	t.Cleanup(func() { require.NoError(t, <-done) })

	select {
	case <-up:
	case <-time.After(5 * time.Second):
		t.Fatal("未收到普通桌面 orb 的 link_up")
	}
	got, ok := svc.LiveFeatures(id)
	require.True(t, ok)
	assert.Equal(t, want, got)
	state := rt.browserProxy.state()
	assert.Equal(t, apigen.OrbDesktopProxyModeDirect, state.Mode)
	assert.Equal(t, new(apigen.OrbDesktopProxySourceDefault), state.Source)
}

// hello 只在策略指向实际监听端口、且关掉了 QUIC 与非代理 UDP 时带 browser-proxy。
func TestBrowserProxyPolicyFeature(t *testing.T) {
	assert.True(t, browserPolicyOK(filepath.Join("..", "..", "images", "orb", "chromium-policy.json"), 7824), "镜像策略指向 7824")
	setPort := func(port int) func(map[string]any) {
		return func(p map[string]any) {
			p["ProxySettings"].(map[string]any)["ProxyServer"] = "http://127.0.0.1:" + strconv.Itoa(port)
		}
	}
	for name, mutate := range map[string]func(map[string]any){
		"direct":       func(p map[string]any) { p["ProxySettings"] = map[string]any{"ProxyMode": "direct"} },
		"wrong port":   setPort(1),
		"quic":         func(p map[string]any) { setPort(7824)(p); p["QuicAllowed"] = true },
		"quic missing": func(p map[string]any) { setPort(7824)(p); delete(p, "QuicAllowed") },
		"webrtc":       func(p map[string]any) { setPort(7824)(p); p["WebRtcIPHandling"] = "default" },
		"socks":        func(p map[string]any) { p["ProxySettings"].(map[string]any)["ProxyServer"] = "socks5://127.0.0.1:7824" },
	} {
		assert.False(t, browserPolicyOK(writePolicy(t, mutate), 7824), name)
	}
	assert.False(t, browserPolicyOK(filepath.Join(t.TempDir(), "missing.json"), 7824))
	assert.True(t, browserPolicyOK(writePolicy(t, func(p map[string]any) {
		p["ProxySettings"].(map[string]any)["ProxyServer"] = "127.0.0.1:7824"
	}), 7824), "不带 scheme 按 http")

	// 端口由系统分配、监听之后才写策略：先挑一个空闲端口再去监听，中间可能被别的进程拿走。hello 每次都重读策略，断开重连即可换一份
	policy := filepath.Join(t.TempDir(), "policy.json")
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, func(c *Config) { c.BrowserPolicyPath = policy })
	require.NotNil(t, rt.browserProxy)
	port := rt.browserProxy.port()
	seen := 0
	features := func() []string {
		at, raw := cp.waitNotif(t, seen, "hello", nil)
		seen = at + 1
		var h apigen.LinkCtlHelloParams
		require.NoError(t, json.Unmarshal(raw, &h))
		return h.Features
	}
	assert.NotContains(t, features(), "browser-proxy", "没有策略")
	for _, c := range []struct {
		name   string
		mutate func(map[string]any)
		want   bool
	}{
		{"指向实际端口", setPort(port), true},
		{"指向别的端口", setPort(port + 1), false},
		{"没关 QUIC", func(p map[string]any) { setPort(port)(p); p["QuicAllowed"] = true }, false},
	} {
		b, err := os.ReadFile(writePolicy(t, c.mutate))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(policy, b, 0o644))
		cp.killLink()
		assert.Equal(t, c.want, slices.Contains(features(), "browser-proxy"), c.name)
	}
}

// lastErr 只在出现、消失、错误码变化时触发上报；过时 gen 的结果不算。
func TestBrowserProxyLastErr(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	n := 0
	p := newBrowserProxy(ln, t.TempDir(), func() ([]int, bool) { return nil, false }, slog.Default(), func() { n++ })
	p.apply(apigen.OrbDesktopProxyModeDirect, "", apigen.OrbDesktopProxySourceDefault, "")
	require.Equal(t, 1, n)
	gen := p.gen
	unreachable := &proxyError{status: http.StatusBadGateway, code: "proxy_unreachable", msg: "a", report: true}
	p.noteResult(gen, nil)
	p.noteResult(gen, errProxyUnconfigured)
	p.noteResult(gen, io.EOF)
	assert.Equal(t, 1, n, "无错误、不上报的错误、普通拨号错误都不触发")
	p.noteResult(gen, unreachable)
	assert.Equal(t, 2, n)
	p.noteResult(gen, &proxyError{status: http.StatusBadGateway, code: "proxy_unreachable", msg: "b", report: true})
	assert.Equal(t, 2, n, "同码不触发")
	require.NotNil(t, p.state().Error)
	assert.Equal(t, "b", p.state().Error.Message, "同码更新说明")
	p.noteResult(gen, &proxyError{status: http.StatusBadGateway, code: "proxy_auth_failed", report: true})
	assert.Equal(t, 3, n, "换码触发")
	p.noteResult(gen-1, nil)
	assert.Equal(t, 3, n, "过时 gen 的结果不算")
	p.noteResult(gen, nil)
	assert.Equal(t, 4, n, "成功清除")
	assert.Nil(t, p.state().Error)
	p.noteResult(gen, unreachable)
	p.apply(apigen.OrbDesktopProxyModeUnconfigured, "", "", "")
	assert.Nil(t, p.state().Error, "切换清除错误")
}

// fakeProc 是假的 procfs：net/tcp 与若干进程（stat、cmdline、fd 下指向 socket:[inode] 的符号链接）。
type fakeProc struct {
	t    *testing.T
	root string
	tcp  []string
}

func newFakeProc(t *testing.T) *fakeProc {
	f := &fakeProc{t: t, root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "net"), 0o755))
	f.flush()
	return f
}

func (f *fakeProc) flush() {
	const header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	require.NoError(f.t, os.WriteFile(filepath.Join(f.root, "net", "tcp"), []byte(header+strings.Join(f.tcp, "")), 0o644))
	require.NoError(f.t, os.WriteFile(filepath.Join(f.root, "net", "tcp6"), []byte(header), 0o644))
}

// conn 登记一条本端端口 local → 对端端口 remote 的 TCP 连接。
func (f *fakeProc) conn(local, remote int, inode string) {
	f.tcp = append(f.tcp, fmt.Sprintf("   %d: 0100007F:%04X 0100007F:%04X 01 00000000:00000000 00:00000000 00000000  1000        0 %s 1 0000000000000000 20 4 30 10 -1\n",
		len(f.tcp), local, remote, inode))
	f.flush()
}

func (f *fakeProc) proc(pid, pgrp int, network bool, inodes ...string) {
	dir := filepath.Join(f.root, strconv.Itoa(pid))
	require.NoError(f.t, os.MkdirAll(filepath.Join(dir, "fd"), 0o755))
	require.NoError(f.t, os.WriteFile(filepath.Join(dir, "stat"), fmt.Appendf(nil, "%d (chromium (x)) S 1 %d %d 0 -1", pid, pgrp, pgrp), 0o644))
	cmd := "/usr/lib/chromium/chromium\x00--type=renderer\x00"
	if network {
		cmd = "/usr/lib/chromium/chromium\x00--type=utility\x00" + networkServiceArg + "\x00"
	}
	require.NoError(f.t, os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmd), 0o644))
	for i, ino := range inodes {
		require.NoError(f.t, os.Symlink("socket:["+ino+"]", filepath.Join(dir, "fd", strconv.Itoa(10+i))))
	}
}

// 来源归属三态（假 procfs）：持有者在桌面进程组内 → desktop；确认在组外 → other；/proc 读失败、inode 缺失、
// 持有者缺失、浏览器启动中或刚退出（重启窗口）→ unknown。
func TestBrowserProxyAttribution(t *testing.T) {
	const proxyPort, pgid = 7824, 100
	f := newFakeProc(t)
	f.proc(100, pgid, false, "900")       // 浏览器主进程
	f.proc(101, pgid, true, "1001")       // 网络服务进程
	f.proc(102, pgid, false, "1004")      // 同组的另一个进程（不是网络服务）
	f.proc(200, 200, false, "1002")       // 别的进程
	f.proc(300, 300, false, "2001", "77") // 无关
	f.conn(40001, proxyPort, "1001")
	f.conn(40002, proxyPort, "1002")
	f.conn(40003, proxyPort, "1003") // 没有任何进程持有
	f.conn(40004, proxyPort, "1004")
	f.conn(proxyPort, 40005, "1005") // 转发器自己那一端：不算
	browser := struct {
		pgid      int
		unsettled bool
	}{pgid: pgid}
	a := newConnAttributor(f.root, net.IPv4(127, 0, 0, 1), proxyPort, func() ([]int, bool) { return groupsOf(browser.pgid), browser.unsettled })
	at := func(port int) connOrigin {
		return a.attributeConn(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	}

	assert.Equal(t, originDesktop, at(40001), "网络服务进程持有")
	assert.Equal(t, originOther, at(40002), "持有者确认在组外")
	assert.Equal(t, originUnknown, at(40003), "持有者缺失")
	assert.Equal(t, originDesktop, at(40004), "组内非网络服务进程持有：全量扫描确认在组内")
	assert.Equal(t, originUnknown, at(40005), "inode 缺失")
	assert.Equal(t, originUnknown, at(40099), "inode 缺失")

	// 成员缓存之后新起的网络服务进程：未命中时刷新成员列表再判。
	f.proc(103, pgid, true, "1006")
	f.conn(40006, proxyPort, "1006")
	assert.Equal(t, originDesktop, at(40006))

	// 重启窗口：本会判成 other 的一律 unknown；桌面的照旧。
	browser.unsettled = true
	assert.Equal(t, originUnknown, at(40002))
	assert.Equal(t, originDesktop, at(40001))
	browser.unsettled = false

	// 浏览器没在运行：组外持有者 → other，持有者缺失仍是 unknown。
	browser.pgid = 0
	assert.Equal(t, originOther, at(40001))
	assert.Equal(t, originUnknown, at(40003))

	// 换了一个浏览器（进程组号变化）：索引与成员缓存作废。
	browser.pgid = 200
	assert.Equal(t, originDesktop, at(40002))
	assert.Equal(t, originOther, at(40001))

	// M45：多块屏的浏览器同时在运行，任一进程组持有都算桌面。
	multi := newConnAttributor(f.root, net.IPv4(127, 0, 0, 1), proxyPort, func() ([]int, bool) { return []int{pgid, 200}, false })
	for _, port := range []int{40001, 40002, 40004} {
		assert.Equal(t, originDesktop, multi.attributeConn(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}), "port %d", port)
	}
	assert.Equal(t, originUnknown, multi.attributeConn(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40003}))

	// /proc 读失败。
	assert.Equal(t, originUnknown, newConnAttributor(filepath.Join(t.TempDir(), "missing"), net.IPv4(127, 0, 0, 1), proxyPort,
		func() ([]int, bool) { return []int{pgid}, false }).attributeConn(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40001}))
	// net/tcp 里有这条连接，但没有任何进程目录（持有者已退出或 fd 读不到）→ 持有者缺失。
	g := newFakeProc(t)
	g.conn(40001, proxyPort, "1001")
	assert.Equal(t, originUnknown, newConnAttributor(g.root, net.IPv4(127, 0, 0, 1), proxyPort,
		func() ([]int, bool) { return []int{pgid}, false }).attributeConn(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40001}))
}

// groupsOf 把单个进程组号转成 browser 回调的形状（0 = 没有浏览器在运行）。
func groupsOf(pgid int) []int {
	if pgid == 0 {
		return nil
	}
	return []int{pgid}
}

// 真实 /proc（sock_diag 精确查询）：测试进程自己发起的连接，桌面进程组是自己的进程组时 → desktop，否则 → other。
func TestBrowserProxyAttributionRealProc(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	c, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	sc, err := ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sc.Close() })
	remote := c.LocalAddr().(*net.TCPAddr)
	port := ln.Addr().(*net.TCPAddr).Port

	var sd sockDiag
	t.Cleanup(sd.close)
	ino, err := sd.inode(remote, net.IPv4(127, 0, 0, 1), port)
	if err != nil {
		t.Logf("sock_diag 不可用（%v），退回 /proc/net/tcp", err)
	} else {
		require.NotEmpty(t, ino, "sock_diag 找到客户端 socket")
		procIno, err := procNetInode(defaultProcRoot, remote.Port, port)
		require.NoError(t, err)
		assert.Equal(t, procIno, ino, "sock_diag 与 /proc/net/tcp 给出同一个 inode")
		// 复用同一个套接字：查不到的连接回空串且不丢套接字，之后的查询照常。
		none, err := sd.inode(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: freePort(t)}, net.IPv4(127, 0, 0, 1), port)
		require.NoError(t, err)
		assert.Empty(t, none)
		again, err := sd.inode(remote, net.IPv4(127, 0, 0, 1), port)
		require.NoError(t, err)
		assert.Equal(t, ino, again)
		assert.True(t, sd.open)
	}
	self := syscall.Getpgrp()
	for _, tc := range []struct {
		pgid      int
		unsettled bool
		want      connOrigin
	}{{self, false, originDesktop}, {0, false, originOther}, {self + 1_000_000, false, originOther}, {0, true, originUnknown}} {
		a := newConnAttributor(defaultProcRoot, net.IPv4(127, 0, 0, 1), port, func() ([]int, bool) { return groupsOf(tc.pgid), tc.unsettled })
		t.Cleanup(a.close)
		assert.Equal(t, tc.want, a.attributeConn(remote), "pgid=%d unsettled=%v", tc.pgid, tc.unsettled)
	}
}

// desktop.state 带 proxy，desktop.proxy 改变出口后再发一次；桌面浏览器的进程组号与不稳定窗口跟着浏览器起停走。
func TestBrowserProxyDesktopState(t *testing.T) {
	e := newDeskEnv(t, nil)
	st := e.wait("display ready", displayIs(true))
	require.NotNil(t, st.Proxy)
	assert.Equal(t, apigen.OrbDesktopProxyModeUnconfigured, st.Proxy.Mode)
	pgid, unsettled := e.rt.desk.proxyBrowser()
	assert.Zero(t, pgid)
	assert.False(t, unsettled)

	require.NoError(t, setDesktopProxy(t, e.cp, apigen.LinkCtlDesktopProxyModeDirect, apigen.OrbDesktopProxySourceProfile))
	st = e.wait("proxy direct", func(s apigen.LinkCtlDesktopStateParams) bool {
		return s.Proxy != nil && s.Proxy.Mode == apigen.OrbDesktopProxyModeDirect
	})
	require.NotNil(t, st.Proxy.Source)
	assert.Equal(t, apigen.OrbDesktopProxySourceProfile, *st.Proxy.Source)
	assert.Equal(t, apigen.OrbDesktopProxyModeDirect, e.rt.desk.result().State.Proxy.Mode, "desktop.status 带出 proxy")

	o := newOrbHTTP(t, e.cp, e.rt)
	resp, b := o.do(http.MethodDelete, "/desktop/profile", nil, nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	require.NoError(t, e.rt.desk.startBrowser(context.Background()))
	pgid, unsettled = e.rt.desk.proxyBrowser()
	assert.Equal(t, e.rt.desk.browserPid(), pgid)
	assert.False(t, unsettled)
	e.rt.desk.stopBrowser(browserStopGrace)
	pgid, unsettled = e.rt.desk.proxyBrowser()
	assert.Zero(t, pgid)
	assert.True(t, unsettled, "刚退出：不稳定窗口")
}
