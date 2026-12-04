package orbdrt

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// 桌面 Chromium 的出口转发器（M36 计划第 3 节）：镜像里 root 所有的静态受管策略把 Chromium 的代理固定为本机
// 127.0.0.1:7824（images/orb/chromium-policy.json），orbd 在这里承接 CONNECT 隧道与 http absolute-form 请求，
// 按控制面经 desktop.proxy 下发的有效出口转出：直连由 orbd 自己拨目标；代理模式每条连接在 link 上开一条 browser_proxy 流，
// 由 orynd 带凭据拨上游代理（凭据与代理地址永远不进 orb）。
// 收到第一次下发之前处于 unconfigured，桌面 Chromium 的连接一律回 503（失败关闭）；代理模式下出错回 502 / 504 / 503，
// 从不改走直连。
//
// 策略对 orb 内所有读系统策略的 Chromium 都生效（设计预览、agent 自己起的 Chromium），转发器按连接来源归属（D5）：
// 确认是桌面浏览器以外的进程发起的连接一律直连；桌面浏览器的，以及判不出来源的，跟随当前出口（宁可走代理也不漏到直连）。

const (
	// DefaultBrowserProxyAddr 是出口转发器的默认监听地址（ORYN_BROWSER_PROXY_ADDR 覆盖，测试用 127.0.0.1:0）。
	DefaultBrowserProxyAddr = "127.0.0.1:7824"
	// defaultBrowserPolicyPath 是镜像里 Chromium 受管策略的位置；hello 是否上报 browser-proxy 以它为准。
	defaultBrowserPolicyPath = "/etc/chromium/policies/managed/oryn.json"
	// defaultProcRoot 是来源归属读取的 procfs。
	defaultProcRoot = "/proc"

	// browserProxyDialTimeout 是直连拨目标的上限（DNS 由 orb 的解析器负责）。
	browserProxyDialTimeout = 15 * time.Second
	// browserProxyHeaderTimeout 是读 Chromium 请求头的上限。
	browserProxyHeaderTimeout = 30 * time.Second
	// browserUnsettledAfterExit：桌面浏览器退出后这么久之内，判成「别的进程」的连接一律当作判不出（重启窗口）。
	browserUnsettledAfterExit = 5 * time.Second
	// groupMembersTTL 是桌面浏览器进程组成员列表的缓存时长。
	groupMembersTTL = 2 * time.Second
	// networkServiceArg 标出 Chromium 的网络服务进程：浏览器的连接都由它发起。
	networkServiceArg = "--utility-sub-type=network.mojom.NetworkService"
	// proxyErrorHeader 是转发器出错时给 Chromium 的回应头，值为错误码。
	proxyErrorHeader = "X-Oryn-Proxy-Error"
	// proxyOpenTimeout 是在 link 上打开 browser_proxy 流的上限。
	proxyOpenTimeout = 10 * time.Second
	// proxyReplyMax 是 browser_proxy 流应答行的字节上限。
	proxyReplyMax = 4096
)

// 代理模式的等待上限（变量仅为测试可缩短；生产代码不修改）：
//   - proxyLinkWait：link 不在时新连接等待重连的上限，之后回 link_down（不改走直连）；
//   - proxyReplyTimeout：等 orynd 应答行（含它拨上游代理）的上限，超时回 504。
var (
	proxyLinkWait     = 10 * time.Second
	proxyReplyTimeout = 25 * time.Second
)

// proxyError 是转发器拒绝或拨号失败时的回应：status 是给 Chromium 的状态码，code 进 X-Oryn-Proxy-Error 头；
// report 为真的错误（出口本身的问题：上游代理不可达、认证失败、额度不足、link 不在等）同时记进 lastErr、经 desktop.state 上报。
type proxyError struct {
	status    int
	code, msg string
	report    bool
}

func (e *proxyError) Error() string { return "browser proxy: " + e.code + ": " + e.msg }

var (
	// errProxyUnconfigured：还没收到 desktop.proxy（或本版本不能照办的配置），桌面 Chromium 的连接失败关闭。
	errProxyUnconfigured = &proxyError{status: http.StatusServiceUnavailable, code: "proxy_unconfigured", msg: "the desktop browser egress is not configured"}
	// errProxyLinkDown：代理模式下与控制面的 link 不在（等了 proxyLinkWait）或打开流失败；不改走直连。
	errProxyLinkDown = &proxyError{status: http.StatusBadGateway, code: "link_down", msg: "the link to the control plane is down; the egress proxy is unavailable", report: true}
	// errProxyReplyTimeout：orynd 没有在 proxyReplyTimeout 内应答（多半是上游代理拨不通）。
	errProxyReplyTimeout = &proxyError{status: http.StatusGatewayTimeout, code: "proxy_unreachable", msg: "the egress proxy did not answer in time", report: true}
	// errProxySwitched：拨号期间出口配置变了，按旧配置拨通的连接作废（Chromium 重试时按新配置建立）。
	errProxySwitched = &proxyError{status: http.StatusBadGateway, code: "proxy_switched", msg: "the desktop browser egress changed during the dial"}
)

// listenBrowserProxy 监听出口转发器端口。失败只记警告、返回 nil：策略指向一个死端口，桌面 Chromium 断网（失败关闭），
// hello 不带 browser-proxy。
func (r *Runtime) listenBrowserProxy() net.Listener {
	ln, err := net.Listen("tcp", r.cfg.BrowserProxyAddr)
	if err != nil {
		r.log.Warn("browser proxy listen failed; the desktop browser has no egress", "addr", r.cfg.BrowserProxyAddr, "err", err)
		return nil
	}
	return ln
}

// desktopBrowser 返回各屏桌面浏览器的进程组号（M45：所有屏的浏览器都归属桌面）与是否有屏处在不稳定窗口（来源归属用）；
// 桌面未启用时为 (nil, false)。
func (r *Runtime) desktopBrowser() (pgids []int, unsettled bool) {
	if d := r.desk; d != nil {
		return d.set.browserGroups()
	}
	return nil, false
}

// browserProxyChanged 在转发器需要上报的状态变化后触发一次 desktop.state（桌面未启用时没有上报通道）。
func (r *Runtime) browserProxyChanged() {
	if d := r.desk; d != nil {
		d.proxyChanged()
	}
}

// openProxyStream 是代理模式的拨号：等 link 至多 proxyLinkWait（否则 link_down），在其上开一条 browser_proxy 流
// （流头带 target），读出 orynd 的应答行（至多 proxyReplyTimeout，超时 504）。ok=false 时按应答的错误码回 proxyError：
// tunnel_limit 503，其余 502；出口本身的问题（上游不可达、认证失败、额度不足、代理已删除等）记进 lastErr。
// 成功时返回该流（之后是与目标之间的原始字节）。
func (r *Runtime) openProxyStream(ctx context.Context, target string) (net.Conn, error) {
	wctx, cancel := context.WithTimeout(ctx, proxyLinkWait)
	c, err := r.waitConn(wctx)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errProxyLinkDown
	}
	octx, cancel := context.WithTimeout(ctx, proxyOpenTimeout)
	st, err := c.sess.Open(octx, link.StreamHeader{T: link.StreamBrowserProxy, Target: target})
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		r.log.Debug("browser proxy: open stream failed", "err", err)
		return nil, errProxyLinkDown
	}
	_ = st.SetReadDeadline(time.Now().Add(proxyReplyTimeout))
	stop := context.AfterFunc(ctx, func() { _ = st.SetReadDeadline(time.Unix(1, 0)) })
	line, err := st.ReadLine(proxyReplyMax)
	stopped := stop()
	if err != nil {
		_ = st.Close()
		var ne net.Error
		switch {
		case !stopped || ctx.Err() != nil:
			return nil, context.Cause(ctx)
		case errors.As(err, &ne) && ne.Timeout():
			return nil, errProxyReplyTimeout
		}
		return nil, errProxyLinkDown
	}
	var rep apigen.LinkBrowserProxyReply
	if err := json.Unmarshal(line, &rep); err != nil {
		_ = st.Close()
		return nil, &proxyError{status: http.StatusBadGateway, code: "internal", msg: "invalid reply from the control plane", report: true}
	}
	if !rep.Ok {
		_ = st.Close()
		return nil, replyError(rep)
	}
	_ = st.SetReadDeadline(time.Time{})
	return &proxyStream{Stream: st}, nil
}

// replyError 把 orynd 对 browser_proxy 流的拒绝转成给 Chromium 的回应：tunnel_limit 503，其余 502。只针对单个目标的拒绝
// （target_denied、invalid_target）与 orbd 配置过时（proxy_off，控制面随后会重新下发）不算出口故障，不记进 lastErr。
func replyError(rep apigen.LinkBrowserProxyReply) *proxyError {
	e := &proxyError{status: http.StatusBadGateway, code: "internal", msg: "the egress proxy refused the connection", report: true}
	if rep.Code != nil && *rep.Code != "" {
		e.code = *rep.Code
	}
	if rep.Message != nil && *rep.Message != "" {
		e.msg = *rep.Message
	}
	switch e.code {
	case "tunnel_limit":
		e.status = http.StatusServiceUnavailable
	case "target_denied", "invalid_target", "proxy_off":
		e.report = false
	}
	return e
}

// proxyStream 是经 link 的一条出口连接。Close 是整条关闭：link.Stream.Close 只半关闭写方向，切换出口、Transport 回收
// 连接时还要让本端的读立即返回；只关写方向用 CloseWrite（隧道里客户端先半关闭时）。
type proxyStream struct {
	*link.Stream
}

func (s *proxyStream) Close() error {
	_ = s.SetReadDeadline(time.Unix(1, 0))
	return s.Stream.Close()
}

func (s *proxyStream) CloseWrite() error { return s.Stream.Close() }

// browserPolicyOK 报告 path 处的 Chromium 受管策略是否把代理固定到端口 port 上的转发器，且关掉了会绕过代理的 UDP：
// ProxyMode 为 fixed_servers、ProxyServer 是 http 且端口为 port、QuicAllowed 为 false、WebRtcIPHandling 为
// disable_non_proxied_udp。读不到或任一项不符时为 false（旧镜像、process provider 的宿主机）。
func browserPolicyOK(path string, port int) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var pol struct {
		ProxySettings struct {
			ProxyMode   string `json:"ProxyMode"`
			ProxyServer string `json:"ProxyServer"`
		} `json:"ProxySettings"`
		QuicAllowed      *bool  `json:"QuicAllowed"`
		WebRtcIPHandling string `json:"WebRtcIPHandling"`
	}
	if json.Unmarshal(b, &pol) != nil {
		return false
	}
	if pol.ProxySettings.ProxyMode != "fixed_servers" || pol.QuicAllowed == nil || *pol.QuicAllowed ||
		pol.WebRtcIPHandling != "disable_non_proxied_udp" {
		return false
	}
	server := pol.ProxySettings.ProxyServer
	if !strings.Contains(server, "://") {
		server = "http://" + server // Chromium 对不带 scheme 的代理按 http 处理
	}
	u, err := url.Parse(server)
	return err == nil && u.Scheme == "http" && u.Port() == strconv.Itoa(port)
}

// ---- 转发器 ----

// browserProxy 是出口转发器。
type browserProxy struct {
	log  *slog.Logger
	ln   net.Listener
	srv  *http.Server
	attr *connAttributor
	// attribute 判定连接来源（缺省 attr.attributeConn）。
	attribute func(remote *net.TCPAddr) connOrigin
	// dialDirect 是直连拨号（缺省 net.Dialer{Timeout: browserProxyDialTimeout}）。
	dialDirect func(ctx context.Context, network, addr string) (net.Conn, error)
	// openProxy 是代理模式的拨号：在 link 上开 browser_proxy 流并读出 orynd 的应答（Runtime.openProxyStream）；
	// nil（测试里单独构造的转发器）时代理模式回 link_down。
	openProxy func(ctx context.Context, target string) (net.Conn, error)
	// onChange 在需要上报的状态（模式、代理名、来源、错误码）变化后调用，调用时不持锁。
	onChange func()
	// http 上游按来源分两组：跟随出口的（桌面与判不出来源的）与一律直连的（别的进程）。两组的空闲连接不能混用，
	// 否则别的进程留下的直连 keep-alive 会被桌面请求复用。
	followTr, directTr *http.Transport
	followRP, directRP *httputil.ReverseProxy

	// unknown 是判不出来源的连接数（unknownConns）。
	unknown atomic.Int64

	mu     sync.Mutex
	mode   apigen.OrbDesktopProxyMode
	name   string
	source apigen.OrbDesktopProxySource // 空 = 还没收到 desktop.proxy
	// gen 在 (mode, name) 每次变化时加 1；跟随出口的连接按建立时的 gen 登记，旧 gen 的一律关闭。
	gen     uint64
	lastErr *apigen.OrbDesktopProxyError
	// conns 是转发器开着的连接（隧道两端与 http 上游连接）；值为真表示它跟随出口，切换时关闭。
	conns  map[net.Conn]bool
	closed bool
}

// newBrowserProxy 在 ln 上建转发器（状态 unconfigured）；procRoot 是来源归属读取的 procfs，browser 返回各屏桌面浏览器的
// 进程组号与是否处在不稳定窗口，onChange 见 browserProxy.onChange（可为 nil）。
func newBrowserProxy(ln net.Listener, procRoot string, browser func() ([]int, bool), log *slog.Logger, onChange func()) *browserProxy {
	ip, port := net.IPv4(127, 0, 0, 1), 0
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		ip, port = a.IP, a.Port
	}
	p := &browserProxy{
		log:      log.With("part", "browser-proxy"),
		ln:       ln,
		attr:     newConnAttributor(procRoot, ip, port, browser),
		onChange: onChange,
		mode:     apigen.OrbDesktopProxyModeUnconfigured,
		conns:    map[net.Conn]bool{},
	}
	p.attribute = p.attr.attributeConn
	d := &net.Dialer{Timeout: browserProxyDialTimeout}
	p.dialDirect = d.DialContext
	p.followTr, p.directTr = p.transport(true), p.transport(false)
	p.followRP, p.directRP = p.reverseProxy(p.followTr), p.reverseProxy(p.directTr)
	p.srv = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: browserProxyHeaderTimeout,
		// 接受连接时就在另一个协程里判来源，与读请求头并行（同一连接上的 keep-alive 请求只判一次）。
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			ci := &connInfo{done: make(chan struct{})}
			go func() {
				defer close(ci.done)
				ci.origin = p.classify(c.RemoteAddr().String())
			}()
			return context.WithValue(ctx, connInfoKey{}, ci)
		},
	}
	return p
}

// port 返回转发器实际监听的端口。
func (p *browserProxy) port() int {
	if a, ok := p.ln.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}

// serve 服务到 ctx 结束；结束时关闭监听与全部连接（含已劫持的隧道）。
func (p *browserProxy) serve(ctx context.Context) {
	stop := context.AfterFunc(ctx, p.close)
	defer stop()
	if err := p.srv.Serve(p.ln); err != nil && !errors.Is(err, http.ErrServerClosed) && ctx.Err() == nil {
		p.log.Warn("browser proxy stopped", "err", err)
	}
}

func (p *browserProxy) close() {
	_ = p.srv.Close()
	p.mu.Lock()
	p.closed = true
	conns := p.conns
	p.conns = map[net.Conn]bool{}
	p.mu.Unlock()
	for c := range conns {
		_ = c.Close()
	}
	p.followTr.CloseIdleConnections()
	p.directTr.CloseIdleConnections()
	p.attr.close()
}

// state 返回上报用的转发器状态（OrbDesktopProxyState）。
func (p *browserProxy) state() apigen.OrbDesktopProxyState {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := apigen.OrbDesktopProxyState{Mode: p.mode}
	if p.name != "" {
		st.ProxyName = new(p.name)
	}
	if p.source != "" {
		st.Source = new(p.source)
	}
	if p.lastErr != nil {
		st.Error = new(*p.lastErr)
	}
	if n := p.unknown.Load(); n > 0 {
		st.UnknownConns = &n
	}
	return st
}

func (p *browserProxy) changed() {
	if p.onChange != nil {
		p.onChange()
	}
}

// configure 处理 ctl desktop.proxy：direct 由转发器直连；proxy 经 link 交 orynd 拨所选代理（proxyName 只用于展示与判断是否
// 切换，代理已不存在时省略）。
func (p *browserProxy) configure(params apigen.LinkCtlDesktopProxyParams) (any, error) {
	if !params.Source.Valid() {
		return nil, ctlErr(link.CodeInvalidParams, "unknown source %q", params.Source)
	}
	switch params.Mode {
	case apigen.LinkCtlDesktopProxyModeDirect:
		p.apply(apigen.OrbDesktopProxyModeDirect, "", params.Source)
		return apigen.LinkCtlOkResult{Ok: true}, nil
	case apigen.LinkCtlDesktopProxyModeProxy:
		name := ""
		if params.ProxyName != nil {
			name = *params.ProxyName
		}
		p.apply(apigen.OrbDesktopProxyModeProxy, name, params.Source)
		return apigen.LinkCtlOkResult{Ok: true}, nil
	}
	return nil, ctlErr(link.CodeInvalidParams, "unknown mode %q", params.Mode)
}

// apply 换上新的出口。(mode, name) 变化时 gen 加 1、清掉 lastErr，并关闭按旧出口建立的全部连接：对 Chromium 来说
// 空闲的 keep-alive 下次请求时按新出口重建，进行中的请求、WebSocket 与下载中断，浏览器本身不受影响。
// 别的进程的连接一律直连，与出口无关，不关。只有 source 变化时只上报、不断开。
func (p *browserProxy) apply(mode apigen.OrbDesktopProxyMode, name string, source apigen.OrbDesktopProxySource) {
	p.mu.Lock()
	switched := mode != p.mode || name != p.name
	changed := switched || source != p.source
	p.mode, p.name, p.source = mode, name, source
	var stale []net.Conn
	if switched {
		p.gen++
		p.lastErr = nil
		for c, follow := range p.conns {
			if follow {
				stale = append(stale, c)
				delete(p.conns, c)
			}
		}
	}
	p.mu.Unlock()
	if switched {
		for _, c := range stale {
			_ = c.Close()
		}
		p.followTr.CloseIdleConnections()
		p.log.Info("desktop browser egress switched", "mode", mode, "proxy", name, "source", source, "closed", len(stale))
	}
	if changed {
		p.changed()
	}
}

// noteResult 按一次跟随出口的拨号结果维护 lastErr：成功清除；带 report 的错误记下。只在错误从无到有、从有到无、
// 错误码变化时触发上报（同码只更新说明与时间，随下一次上报带出），避免刷屏。gen 已过时的结果不算。
func (p *browserProxy) noteResult(gen uint64, err error) {
	var e *apigen.OrbDesktopProxyError
	if err != nil {
		var pe *proxyError
		if !errors.As(err, &pe) || !pe.report {
			return
		}
		e = &apigen.OrbDesktopProxyError{Code: pe.code, Message: pe.msg, At: time.Now().UnixMilli()}
	}
	p.mu.Lock()
	if gen != p.gen || (e == nil && p.lastErr == nil) {
		p.mu.Unlock()
		return
	}
	changed := e == nil || p.lastErr == nil || p.lastErr.Code != e.Code
	p.lastErr = e
	p.mu.Unlock()
	if changed {
		p.changed()
	}
}

// dial 按来源与当前出口拨 target（host:port），返回连接与拨号时的 gen：
//   - originOther（确认是桌面浏览器以外的进程）：一律直连，与出口无关；
//   - originDesktop 与 originUnknown：按当前出口。unconfigured 回 errProxyUnconfigured；proxy 经 link 走 orynd，
//     出错时回对应的 proxyError，绝不改走直连。
func (p *browserProxy) dial(ctx context.Context, target string, origin connOrigin) (net.Conn, uint64, error) {
	p.mu.Lock()
	mode, gen, direct, open := p.mode, p.gen, p.dialDirect, p.openProxy
	p.mu.Unlock()
	if origin == originOther {
		c, err := direct(ctx, "tcp", target)
		return c, gen, err
	}
	var c net.Conn
	var err error
	switch mode {
	case apigen.OrbDesktopProxyModeDirect:
		c, err = direct(ctx, "tcp", target)
	case apigen.OrbDesktopProxyModeProxy:
		if open == nil {
			err = errProxyLinkDown
		} else {
			c, err = open(ctx, target)
		}
	default:
		err = errProxyUnconfigured
	}
	p.noteResult(gen, err)
	return c, gen, err
}

// track 登记连接：跟随出口的连接要求拨号时的 gen 仍是当前 gen，否则关掉它们并回 errProxySwitched。
func (p *browserProxy) track(gen uint64, follow bool, cs ...net.Conn) error {
	p.mu.Lock()
	var err error
	switch {
	case p.closed:
		err = net.ErrClosed
	case follow && gen != p.gen:
		err = errProxySwitched
	}
	if err == nil {
		for _, c := range cs {
			p.conns[c] = follow
		}
	}
	p.mu.Unlock()
	if err != nil {
		for _, c := range cs {
			_ = c.Close()
		}
	}
	return err
}

func (p *browserProxy) untrack(cs ...net.Conn) {
	p.mu.Lock()
	for _, c := range cs {
		delete(p.conns, c)
	}
	p.mu.Unlock()
}

// trackedConn 是 http 上游连接：Transport 关闭它时注销登记。
type trackedConn struct {
	net.Conn
	p    *browserProxy
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { c.p.untrack(c.Conn) })
	return c.Conn.Close()
}

func (p *browserProxy) transport(follow bool) *http.Transport {
	origin := originOther
	if follow {
		origin = originDesktop
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			c, gen, err := p.dial(ctx, addr, origin)
			if err != nil {
				return nil, err
			}
			if err := p.track(gen, follow, c); err != nil {
				return nil, err
			}
			return &trackedConn{Conn: c, p: p}, nil
		},
		// 原样转发：不替客户端协商压缩，也就不会解压改写响应。
		DisableCompression:  true,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
}

// reverseProxy 转发 absolute-form 请求。ReverseProxy 先去掉 hop-by-hop 头（含 Proxy-Connection、Proxy-Authorization），
// Rewrite 不加 X-Forwarded-*。
func (p *browserProxy) reverseProxy(tr *http.Transport) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		FlushInterval: -1,
		Transport:     tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Host = pr.In.URL.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) { p.fail(w, err) },
	}
}

func (p *browserProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect:
		p.serveConnect(w, r)
	case r.URL.Host != "":
		p.serveForward(w, r)
	default:
		http.Error(w, "oryn browser proxy: only CONNECT and absolute-form requests are accepted", http.StatusBadRequest)
	}
}

// serveConnect 建 CONNECT 隧道：拨通目标后劫持连接、回 200，双向转发（Chromium 紧跟 CONNECT 发来、已被预读进缓冲的
// 字节先写给上游）。
func (p *browserProxy) serveConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	if host, port, err := net.SplitHostPort(target); err != nil || host == "" || !validPort(port) {
		http.Error(w, "oryn browser proxy: CONNECT target must be host:port", http.StatusBadRequest)
		return
	}
	origin := p.originOf(r)
	up, gen, err := p.dial(r.Context(), target, origin)
	if err != nil {
		p.fail(w, err)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "oryn browser proxy: hijacking not supported", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	// 服务端为读请求头设过的期限不能带进隧道
	_ = down.SetDeadline(time.Time{})
	if p.track(gen, origin != originOther, up, down) != nil {
		return
	}
	defer p.untrack(up, down)
	defer up.Close()
	defer down.Close()
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	if n := buf.Reader.Buffered(); n > 0 {
		pre, _ := buf.Reader.Peek(n)
		if _, err := up.Write(pre); err != nil {
			return
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(up, down)
		// 半关闭：直连的 TCP 连接与经 link 的流都能只关写方向，对端读到 EOF 后仍可把剩余数据发完
		if cw, ok := up.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = up.Close()
		}
	}()
	_, _ = io.Copy(down, up)
	_ = down.Close()
	_ = up.Close()
	<-done
}

// serveForward 转发 http absolute-form 请求（https 一律走 CONNECT）。
func (p *browserProxy) serveForward(w http.ResponseWriter, r *http.Request) {
	if r.URL.Scheme != "http" {
		http.Error(w, "oryn browser proxy: absolute-form requests must be http (use CONNECT for https)", http.StatusBadRequest)
		return
	}
	if p.originOf(r) == originOther {
		p.directRP.ServeHTTP(w, r)
		return
	}
	p.followRP.ServeHTTP(w, r)
}

// fail 把拨号或转发错误写成给 Chromium 的回应：proxyError 按其状态码并带 X-Oryn-Proxy-Error；超时 504；其余 502。
func (p *browserProxy) fail(w http.ResponseWriter, err error) {
	var pe *proxyError
	if errors.As(err, &pe) {
		w.Header().Set(proxyErrorHeader, pe.code)
		http.Error(w, "oryn browser proxy: "+pe.msg, pe.status)
		return
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		http.Error(w, "oryn browser proxy: "+err.Error(), http.StatusGatewayTimeout)
		return
	}
	http.Error(w, "oryn browser proxy: "+err.Error(), http.StatusBadGateway)
}

func validPort(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

// connInfo 是一条 Chromium→转发器连接的来源：接受连接时开始判定，done 关闭后 origin 可读。
type connInfo struct {
	done   chan struct{}
	origin connOrigin
}

type connInfoKey struct{}

// originOf 返回请求所在连接的来源。
func (p *browserProxy) originOf(r *http.Request) connOrigin {
	ci, _ := r.Context().Value(connInfoKey{}).(*connInfo)
	if ci == nil {
		return p.classify(r.RemoteAddr)
	}
	<-ci.done
	return ci.origin
}

// classify 判定对端地址为 remote 的连接的来源；判不出来源的计入 unknownConns。
func (p *browserProxy) classify(remote string) connOrigin {
	o := originUnknown
	if ap, err := netip.ParseAddrPort(remote); err == nil {
		o = p.attribute(net.TCPAddrFromAddrPort(ap))
	}
	if o == originUnknown {
		p.unknown.Add(1)
	}
	return o
}

// ---- 来源归属（D5） ----

// connOrigin 是转发器上一条连接的来源。零值是 originUnknown：判不出来源时按桌面处理（跟随出口），绝不当成别的进程。
type connOrigin uint8

const (
	originUnknown connOrigin = iota
	originDesktop
	originOther
)

func (o connOrigin) String() string {
	switch o {
	case originDesktop:
		return "desktop"
	case originOther:
		return "other"
	}
	return "unknown"
}

// connAttributor 判定转发器上一条连接是不是桌面浏览器发起的：先找到客户端 socket 的 inode，再在桌面浏览器的进程组
// （组号等于浏览器 pid）里找持有它的进程。M36 S1 / S3 在真机上验证过这套做法（单次查找 p99 约 1ms）。
// M45：一台 orb 上可以有多块屏、多个桌面浏览器，任一屏的浏览器进程组都算桌面。
type connAttributor struct {
	procRoot string
	// diag：procRoot 就是本机 /proc 时先用 NETLINK_SOCK_DIAG 按四元组精确查 inode（与 /proc 同一网络命名空间）；
	// 注入的假 procfs 只读其中的 net/tcp{,6}。
	diag     bool
	diagSock sockDiag
	ip       net.IP // 转发器监听的地址（sock_diag 查询的目的地址）
	port     int    // 转发器监听的端口
	// browser 返回各屏桌面浏览器的进程组号（没在运行的屏不列）与是否有屏处在不稳定窗口（启动中、退出后 5s 内）。
	browser func() (pgids []int, unsettled bool)

	// mu 保护各进程组的成员缓存与 socket 索引，并串行化重扫：并发查找排队等同一次重扫，扫完大多直接命中。
	mu     sync.Mutex
	groups map[int]*groupCache // 进程组号 → 缓存；不再出现在 browser() 里的组随下一次查找丢弃
}

// groupCache 是一个浏览器进程组的成员与 socket 索引。
type groupCache struct {
	members   []int               // 进程组里持有网络连接的进程（只取网络服务进程，找不到时取全部成员）
	membersAt time.Time           // members 的扫描时刻
	socks     map[string]struct{} // members 持有的 socket inode
}

func newConnAttributor(procRoot string, ip net.IP, port int, browser func() ([]int, bool)) *connAttributor {
	if procRoot == "" {
		procRoot = defaultProcRoot
	}
	return &connAttributor{procRoot: procRoot, diag: procRoot == defaultProcRoot, ip: ip, port: port, browser: browser, groups: map[int]*groupCache{}}
}

// close 释放 sock_diag 套接字。
func (a *connAttributor) close() { a.diagSock.close() }

// attributeConn 判定对端地址为 remote 的连接的来源：
//   - 持有客户端 socket 的进程在某个桌面浏览器的进程组里 → originDesktop；
//   - 找到持有者且确认它不在这些进程组里 → originOther；
//   - 读 /proc 失败（权限、进程已退出）、inode 没找到、持有者没找到（连接建立与扫描之间的竞态），以及有桌面浏览器正在
//     启动或刚退出（不稳定窗口内本会判成 other 的）→ originUnknown。
func (a *connAttributor) attributeConn(remote *net.TCPAddr) connOrigin {
	pgids, unsettled := a.browser()
	o := a.classify(remote, pgids)
	if o == originOther {
		// 分类期间浏览器可能刚开始启动或刚退出：再看一次窗口。
		if _, now := a.browser(); unsettled || now {
			return originUnknown
		}
	}
	return o
}

func (a *connAttributor) classify(remote *net.TCPAddr, pgids []int) connOrigin {
	inode, err := a.inode(remote)
	if err != nil || inode == "" {
		return originUnknown
	}
	a.prune(pgids)
	for _, pgid := range pgids {
		if a.holds(pgid, inode) {
			return originDesktop
		}
	}
	// 组内没找到：全量扫描确认持有者是谁。
	pg, err := holderPgrp(a.procRoot, inode)
	switch {
	case err != nil || pg == 0:
		return originUnknown
	case slices.Contains(pgids, pg):
		return originDesktop
	}
	return originOther
}

// prune 丢掉不在 pgids 里的进程组缓存（浏览器退出或换了进程）。
func (a *connAttributor) prune(pgids []int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for pg := range a.groups {
		if !slices.Contains(pgids, pg) {
			delete(a.groups, pg)
		}
	}
}

// inode 返回客户端 socket（remote → 转发器）的 inode；没有这条连接时为空串。
func (a *connAttributor) inode(remote *net.TCPAddr) (string, error) {
	if a.diag {
		if ino, err := a.diagSock.inode(remote, a.ip, a.port); err == nil {
			return ino, nil
		}
		// sock_diag 不可用时退回 /proc/net/tcp（慢：每次读全表）。
	}
	return procNetInode(a.procRoot, remote.Port, a.port)
}

// holds 报告桌面浏览器进程组 pgid 是否持有 socket:[inode]：先查索引；未命中时用缓存的成员列表重建索引再查，仍未命中再
// 刷新成员列表（新起的子进程）重建一次。
func (a *connAttributor) holds(pgid int, inode string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	g := a.groups[pgid]
	if g == nil {
		g = &groupCache{socks: map[string]struct{}{}}
		a.groups[pgid] = g
	}
	if _, ok := g.socks[inode]; ok {
		return true
	}
	for _, refresh := range []bool{false, true} {
		if refresh || g.members == nil || time.Since(g.membersAt) >= groupMembersTTL {
			g.members, g.membersAt = scanGroup(a.procRoot, pgid), time.Now()
		}
		clear(g.socks)
		for _, pid := range g.members {
			fdSockets(filepath.Join(a.procRoot, strconv.Itoa(pid), "fd"), func(ino string) bool {
				g.socks[ino] = struct{}{}
				return true
			})
		}
		if _, ok := g.socks[inode]; ok {
			return true
		}
	}
	return false
}

// fdSockets 对 fdDir（/proc/<pid>/fd）里每个 socket 的 inode 调用 fn，fn 返回 false 时停止；目录读不了时什么也不做。
// 用 Readdirnames 而不是 ReadDir：不排序、不建 DirEntry，查找在热路径上。
func fdSockets(fdDir string, fn func(inode string) bool) {
	d, err := os.Open(fdDir)
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	_ = d.Close()
	for _, n := range names {
		l, _ := os.Readlink(fdDir + "/" + n)
		if s, ok := strings.CutPrefix(l, "socket:["); ok && !fn(strings.TrimSuffix(s, "]")) {
			return
		}
	}
}

// scanGroup 返回进程组 pgid 里持有网络连接的进程：Chromium 的连接都由网络服务进程发起，找到它就只返回它；
// 找不到时返回全部成员。
func scanGroup(procRoot string, pgid int) []int {
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	var all, network []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if pg, err := pgrpOf(procRoot, pid); err != nil || pg != pgid {
			continue
		}
		all = append(all, pid)
		if cl, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "cmdline")); err == nil && bytes.Contains(cl, []byte(networkServiceArg)) {
			network = append(network, pid)
		}
	}
	if len(network) > 0 {
		return network
	}
	return all
}

// procNetInode 在 procRoot/net/tcp{,6} 里找本端端口为 localPort、对端端口为 proxyPort 的 socket inode；没有时为空串。
func procNetInode(procRoot string, localPort, proxyPort int) (string, error) {
	for _, f := range []string{"net/tcp", "net/tcp6"} {
		b, err := os.ReadFile(filepath.Join(procRoot, f))
		if err != nil {
			return "", err
		}
		lines := strings.Split(string(b), "\n")
		for _, line := range lines[min(1, len(lines)):] {
			fs := strings.Fields(line)
			if len(fs) < 10 {
				continue
			}
			if hexPort(fs[1]) == localPort && hexPort(fs[2]) == proxyPort {
				return fs[9], nil
			}
		}
	}
	return "", nil
}

// hexPort 取 /proc/net/tcp 地址列（`0100007F:1C90`）里的端口；格式不对返回 -1。
func hexPort(addr string) int {
	i := strings.LastIndexByte(addr, ':')
	if i < 0 {
		return -1
	}
	v, err := strconv.ParseInt(addr[i+1:], 16, 32)
	if err != nil {
		return -1
	}
	return int(v)
}

// holderPgrp 全量扫描找持有 socket:[inode] 的进程，返回它的进程组号；找不到返回 0。读不了 fd 目录的进程（别的用户的）
// 跳过：持有者恰在其中时落到「找不到」。
func holderPgrp(procRoot, inode string) (int, error) {
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return 0, err
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		found := false
		fdSockets(filepath.Join(procRoot, e.Name(), "fd"), func(ino string) bool {
			found = ino == inode
			return !found
		})
		if found {
			return pgrpOf(procRoot, pid)
		}
	}
	return 0, nil
}

// pgrpOf 从 /proc/<pid>/stat 读进程组号。
func pgrpOf(procRoot string, pid int) (int, error) {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, err
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, errors.New("malformed stat")
	}
	fs := strings.Fields(s[i+1:]) // state ppid pgrp …
	if len(fs) < 3 {
		return 0, errors.New("malformed stat")
	}
	return strconv.Atoi(fs[2])
}

// sockDiag 是复用的 NETLINK_SOCK_DIAG 套接字，按四元组精确查询客户端 socket 的 inode（不读 /proc/net/tcp 全表）。
// 不每次新建套接字：一批连接同时到达时，各自阻塞在系统调用里的查找会让 Go 运行时临时加开线程，这一轮查找要等
// 数毫秒（S3 真机探针实测约 9ms）；复用一个套接字、在互斥锁下串行查询（每次约 10µs）没有这个问题。
type sockDiag struct {
	mu   sync.Mutex
	fd   int
	open bool
	seq  uint32
	buf  [8192]byte // 应答缓冲（mu 保护）
}

// sockDiagTimeout 是等一次 sock_diag 应答的上限；超时的查询退回读 /proc/net/tcp。
const sockDiagTimeout = time.Second

// inode 查 remote → dst:dstPort 这条 TCP 连接的客户端 socket inode；没有这条连接时为空串。只处理 IPv4。
// 出错（含超时）时关掉套接字，下次重建，不会读到迟到的应答。
func (s *sockDiag) inode(remote *net.TCPAddr, dst net.IP, dstPort int) (string, error) {
	src, dst4 := remote.IP.To4(), dst.To4()
	if src == nil || dst4 == nil {
		return "", errors.New("sock_diag: IPv4 only")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, 4 /* NETLINK_SOCK_DIAG */)
		if err != nil {
			return "", err
		}
		tv := syscall.NsecToTimeval(sockDiagTimeout.Nanoseconds())
		if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
			_ = syscall.Close(fd)
			return "", err
		}
		s.fd, s.open = fd, true
	}
	s.seq++
	ino, err := s.query(src, dst4, remote.Port, dstPort)
	if err != nil {
		_ = syscall.Close(s.fd)
		s.open = false
	}
	return ino, err
}

func (s *sockDiag) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open {
		_ = syscall.Close(s.fd)
		s.open = false
	}
}

func (s *sockDiag) query(src, dst net.IP, srcPort, dstPort int) (string, error) {
	const (
		sockDiagByFamily = 20
		nlmsgError       = 2
	)
	// nlmsghdr(16) + inet_diag_req_v2(56)
	req := make([]byte, 16+56)
	binary.LittleEndian.PutUint32(req[0:], uint32(len(req)))
	binary.LittleEndian.PutUint16(req[4:], sockDiagByFamily)
	binary.LittleEndian.PutUint16(req[6:], syscall.NLM_F_REQUEST)
	binary.LittleEndian.PutUint32(req[8:], s.seq)
	b := req[16:]
	b[0], b[1] = syscall.AF_INET, syscall.IPPROTO_TCP
	binary.LittleEndian.PutUint32(b[4:], 0xffffffff) // 所有状态
	id := b[8:]                                      // inet_diag_sockid
	binary.BigEndian.PutUint16(id[0:], uint16(srcPort))
	binary.BigEndian.PutUint16(id[2:], uint16(dstPort))
	copy(id[4:8], src)
	copy(id[20:24], dst)
	binary.LittleEndian.PutUint32(id[40:], 0xffffffff) // INET_DIAG_NOCOOKIE
	binary.LittleEndian.PutUint32(id[44:], 0xffffffff)
	if err := syscall.Sendto(s.fd, req, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return "", err
	}
	for {
		n, _, err := syscall.Recvfrom(s.fd, s.buf[:], 0)
		buf := s.buf[:n]
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return "", err
		}
		if n < 16 {
			return "", errors.New("sock_diag: short reply")
		}
		if binary.LittleEndian.Uint32(buf[8:]) != s.seq {
			continue // 不是这次查询的应答
		}
		switch binary.LittleEndian.Uint16(buf[4:]) {
		case nlmsgError:
			if n >= 20 && int32(binary.LittleEndian.Uint32(buf[16:])) == -int32(syscall.ENOENT) {
				return "", nil
			}
			return "", errors.New("sock_diag: error reply")
		case sockDiagByFamily:
			// inet_diag_msg：family state timer retrans(4) + id(48) + expires rqueue wqueue uid(16) + inode
			if n < 16+72 {
				return "", errors.New("sock_diag: short reply")
			}
			return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(buf[16+68:])), 10), nil
		}
		return "", fmt.Errorf("sock_diag: unexpected reply type %d", binary.LittleEndian.Uint16(buf[4:]))
	}
}
