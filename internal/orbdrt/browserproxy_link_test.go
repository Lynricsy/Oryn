//go:build linux

package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// M36 S5：代理模式——转发器经 link 的 browser_proxy 流把桌面 Chromium 的连接交给 orynd（这里是假控制面）。

// fakeOrynd 在假控制面上承接 browser_proxy 流：记下流头的 target，交给当前的处理函数。
type fakeOrynd struct {
	handler atomic.Pointer[func(st *link.Stream)]
	targets chan string
}

func serveBrowserProxyStreams(t *testing.T, cp *fakeCP) *fakeOrynd {
	t.Helper()
	f := &fakeOrynd{targets: make(chan string, 64)}
	f.set(proxyDialTarget)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case st := <-cp.bproxies:
				f.targets <- st.Header.Target
				h := *f.handler.Load()
				go func() {
					defer st.Close()
					h(st)
				}()
			case <-done:
				return
			}
		}
	}()
	return f
}

func (f *fakeOrynd) set(h func(st *link.Stream)) { f.handler.Store(&h) }

func writeProxyReply(st *link.Stream, ok bool, code, msg string) {
	r := apigen.LinkBrowserProxyReply{Ok: ok}
	if !ok {
		r.Code, r.Message = &code, &msg
	}
	b, _ := json.Marshal(r)
	_, _ = st.Write(append(b, '\n'))
}

// proxyDialTarget 像 orynd 经上游代理那样拨通 target 后回 ok 并双向转发；拨不通回 proxy_unreachable。
func proxyDialTarget(st *link.Stream) {
	up, err := net.DialTimeout("tcp", st.Header.Target, 5*time.Second)
	if err != nil {
		writeProxyReply(st, false, "proxy_unreachable", "the egress proxy \"home\" is unreachable or did not answer in time")
		return
	}
	defer up.Close()
	writeProxyReply(st, true, "", "")
	go func() {
		_, _ = io.Copy(up, st)
		_ = up.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(st, up)
}

// proxyRefuse 回一行固定的拒绝。
func proxyRefuse(code, msg string) func(st *link.Stream) {
	return func(st *link.Stream) { writeProxyReply(st, false, code, msg) }
}

func setProxyMode(t *testing.T, cp *fakeCP, name string, source apigen.OrbDesktopProxySource) {
	t.Helper()
	var res apigen.LinkCtlOkResult
	require.NoError(t, cp.call(t, string(apigen.MethodDesktopProxy), apigen.LinkCtlDesktopProxyParams{
		Mode: apigen.LinkCtlDesktopProxyModeProxy, ProxyName: &name, Source: source,
	}, &res))
}

// countDirect 把转发器的直连拨号换成计数并失败的替身：代理模式下桌面（与判不出来源）的连接绝不应直连。
func countDirect(p *browserProxy) *atomic.Int32 {
	var n atomic.Int32
	p.mu.Lock()
	p.dialDirect = func(context.Context, string, string) (net.Conn, error) {
		n.Add(1)
		return nil, errors.New("direct dial must not be used in proxy mode")
	}
	p.mu.Unlock()
	return &n
}

// 转发器 → browser_proxy 流 → 假 orynd → 源站整条链路：CONNECT（含预读字节）与 absolute-form 都经 link，判不出来源的
// 连接一律走代理、从不直连；orynd 的拒绝按码映射（502 / 503 / 504，带 X-Oryn-Proxy-Error），出口故障记进
// desktop.state.proxy.error，下一次成功后清除。
func TestBrowserProxyLink(t *testing.T) {
	old := proxyReplyTimeout
	proxyReplyTimeout = 500 * time.Millisecond // 在转发器的协程启动之前改
	t.Cleanup(func() { proxyReplyTimeout = old })
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, emptyProcRoot)
	bp := rt.browserProxy
	addr := bp.ln.Addr().String()
	direct := countDirect(bp)
	orynd := serveBrowserProxyStreams(t, cp)
	setProxyMode(t, cp, "home", apigen.OrbDesktopProxySourceProfile)
	st := bp.state()
	assert.Equal(t, apigen.OrbDesktopProxyModeProxy, st.Mode)
	require.NotNil(t, st.ProxyName)
	assert.Equal(t, "home", *st.ProxyName)

	echo, ok := echoListener(t, "tcp", "127.0.0.1:0")
	require.True(t, ok)
	target := "127.0.0.1:" + strconv.Itoa(echo)
	c, br, resp := proxyConnect(t, addr, target, "early;")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, target, <-orynd.targets, "流头带 target")
	_, err := io.WriteString(c, "late")
	require.NoError(t, err)
	got := make([]byte, len("early;late"))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(br, got)
	require.NoError(t, err)
	assert.Equal(t, "early;late", string(got))

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello "+r.URL.RequestURI())
	}))
	t.Cleanup(origin.Close)
	hresp, err := proxyClient(t, addr).Get(origin.URL + "/p?q=1")
	require.NoError(t, err)
	body, _ := io.ReadAll(hresp.Body)
	_ = hresp.Body.Close()
	require.Equal(t, http.StatusOK, hresp.StatusCode)
	assert.Equal(t, "hello /p?q=1", string(body))
	assert.Equal(t, origin.Listener.Addr().String(), <-orynd.targets)

	// 上游不可达：502 + X-Oryn-Proxy-Error，错误记进 desktop.state.proxy.error。
	orynd.set(proxyRefuse("proxy_unreachable", `the egress proxy "home" is unreachable or did not answer in time`))
	_, _, resp = proxyConnect(t, addr, "example.com:443", "")
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	assert.Equal(t, "proxy_unreachable", resp.Header.Get(proxyErrorHeader))
	require.NotNil(t, bp.state().Error)
	assert.Equal(t, "proxy_unreachable", bp.state().Error.Code)
	assert.Contains(t, bp.state().Error.Message, `"home"`)

	// 额度不足：503；只针对目标的拒绝（target_denied）不算出口故障。
	orynd.set(proxyRefuse("tunnel_limit", "too many connections through the egress proxy"))
	_, _, resp = proxyConnect(t, addr, "example.com:443", "")
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "tunnel_limit", resp.Header.Get(proxyErrorHeader))
	assert.Equal(t, "tunnel_limit", bp.state().Error.Code)
	orynd.set(proxyRefuse("target_denied", "192.168.1.1:80 is a local or private destination"))
	_, _, resp = proxyConnect(t, addr, "192.168.1.1:80", "")
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	assert.Equal(t, "target_denied", resp.Header.Get(proxyErrorHeader))
	assert.Equal(t, "tunnel_limit", bp.state().Error.Code, "target_denied 不改出口错误")

	// orynd 不应答：504。
	orynd.set(func(st *link.Stream) { _, _ = io.Copy(io.Discard, st) })
	start := time.Now()
	_, _, resp = proxyConnect(t, addr, "example.com:443", "")
	assert.Equal(t, http.StatusGatewayTimeout, resp.StatusCode)
	assert.Equal(t, "proxy_unreachable", resp.Header.Get(proxyErrorHeader))
	assert.GreaterOrEqual(t, time.Since(start), proxyReplyTimeout)

	// 下一次成功后清除。
	orynd.set(proxyDialTarget)
	_, _, resp = proxyConnect(t, addr, target, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Nil(t, bp.state().Error, "成功后清除错误")

	assert.Zero(t, direct.Load(), "代理模式下判不出来源的连接从不直连")
}

// link 断开：新连接等 proxyLinkWait 后回 502 link_down，不改走直连；错误记进 desktop.state.proxy.error。
func TestBrowserProxyLinkDown(t *testing.T) {
	old := proxyLinkWait
	proxyLinkWait = time.Second // 生产 10s
	t.Cleanup(func() { proxyLinkWait = old })
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, emptyProcRoot)
	bp := rt.browserProxy
	addr := bp.ln.Addr().String()
	direct := countDirect(bp)
	serveBrowserProxyStreams(t, cp)
	setProxyMode(t, cp, "home", apigen.OrbDesktopProxySourceOverride)

	cp.blocked.Store(true)
	cp.killLink()
	require.Eventually(t, func() bool { return rt.current() == nil }, 5*time.Second, 10*time.Millisecond)
	start := time.Now()
	_, _, resp := proxyConnect(t, addr, "example.com:443", "")
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	assert.Equal(t, "link_down", resp.Header.Get(proxyErrorHeader))
	assert.GreaterOrEqual(t, time.Since(start), proxyLinkWait, "先等 link 重连")
	require.NotNil(t, bp.state().Error)
	assert.Equal(t, "link_down", bp.state().Error.Code)
	assert.Zero(t, direct.Load(), "link 不在时不改走直连")
}

// 代理模式下确认是别的进程（桌面浏览器以外）的连接照常直连，不开 browser_proxy 流。
func TestBrowserProxyLinkOtherDirect(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil) // 真实 /proc：测试进程自己的连接 → other（没有桌面浏览器）
	bp := rt.browserProxy
	var direct atomic.Int32
	d := &net.Dialer{Timeout: 5 * time.Second}
	bp.mu.Lock()
	bp.dialDirect = func(ctx context.Context, network, addr string) (net.Conn, error) {
		direct.Add(1)
		return d.DialContext(ctx, network, addr)
	}
	bp.mu.Unlock()
	setProxyMode(t, cp, "home", apigen.OrbDesktopProxySourceProfile)
	echo, ok := echoListener(t, "tcp", "127.0.0.1:0")
	require.True(t, ok)
	_, _, resp := proxyConnect(t, bp.ln.Addr().String(), "127.0.0.1:"+strconv.Itoa(echo), "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 1, direct.Load())
	assert.Empty(t, cp.bproxies, "别的进程的连接不经 link")
}
