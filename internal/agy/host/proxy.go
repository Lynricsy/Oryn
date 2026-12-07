package host

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/egress"
)

// 出口代理（计划默认 23）：agy 的唯一出口。一个 127.0.0.1:0 监听，既是只放行名单主机的 CONNECT 代理（隧道里是 agy 与
// Google 端到端的 TLS，这里只看得到主机名），又是 MCP 桥的入口（/mcp/…）。agy 的环境里 HTTPS_PROXY 指向它，
// Landlock 把 agy 的 TCP connect 限到这一个端口。

// DialFunc 拨一个上游 TCP 连接。
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

const (
	// proxyDialTimeout 是 CONNECT 拨上游的期限。
	proxyDialTimeout = 15 * time.Second
	// maxDeniedHosts 是记下的被拒主机条数上限；满了丢最久没再出现的。
	maxDeniedHosts = 256
)

// Proxy 是 agy 的出口代理。
type Proxy struct {
	ln    net.Listener
	srv   *http.Server
	allow []string
	dial  DialFunc
	now   func() time.Time
	log   *slog.Logger
	mcp   atomic.Pointer[http.Handler]

	mu     sync.Mutex
	denied map[string]*agyapi.DeniedHost
	tunnel map[net.Conn]struct{}
	closed bool
}

// newProxy 在 127.0.0.1:0 上监听并开始服务。
func newProxy(allow []string, dial DialFunc, now func() time.Time, log *slog.Logger) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("antigravity: 出口代理监听：%w", err)
	}
	if dial == nil {
		dial = egress.DialPublic
	}
	p := &Proxy{ln: ln, allow: allow, dial: dial, now: now, log: log,
		denied: map[string]*agyapi.DeniedHost{}, tunnel: map[net.Conn]struct{}{}}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Addr 返回监听地址（127.0.0.1:<端口>）。
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// Port 返回监听端口。
func (p *Proxy) Port() uint16 { return uint16(p.ln.Addr().(*net.TCPAddr).Port) }

// SetMCP 设置 /mcp/ 请求的 handler（MCP 桥）；nil = 回 404。
func (p *Proxy) SetMCP(h http.Handler) {
	if h == nil {
		p.mcp.Store(nil)
		return
	}
	p.mcp.Store(&h)
}

// Denied 返回被拒过的主机，次数多的在前。
func (p *Proxy) Denied() []agyapi.DeniedHost {
	p.mu.Lock()
	out := make([]agyapi.DeniedHost, 0, len(p.denied))
	for _, d := range p.denied {
		out = append(out, *d)
	}
	p.mu.Unlock()
	slices.SortFunc(out, func(a, b agyapi.DeniedHost) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Host, b.Host))
	})
	return out
}

// Close 停止监听并断开全部隧道与进行中的请求。
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	for c := range p.tunnel {
		_ = c.Close()
	}
	p.mu.Unlock()
	return p.srv.Close()
}

// ServeHTTP 分派：CONNECT → 名单内主机的 443 隧道；/mcp/…（origin-form，或指向本代理自身的 absolute-form）→ MCP 桥；其余 404。
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.serveConnect(w, r)
		return
	}
	if r.URL.IsAbs() && !p.self(r.URL.Host) {
		http.NotFound(w, r)
		return
	}
	if h := p.mcp.Load(); h != nil && strings.HasPrefix(r.URL.Path, "/mcp/") {
		(*h).ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

// self 报告 absolute-form 请求的 host:port 是否就是本代理（回环地址 + 本端口）。
func (p *Proxy) self(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil || port != strconv.Itoa(int(p.Port())) {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// HostAllowed 报告 host 是否命中名单：精确相等，或 `*.<域名>` 匹配它的任意层子域名（不含 <域名> 本身）。
// IP 字面量一律不放行。
func HostAllowed(patterns []string, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	return slices.ContainsFunc(patterns, func(pat string) bool {
		if suffix, ok := strings.CutPrefix(pat, "*."); ok {
			return strings.HasSuffix(host, "."+suffix)
		}
		return host == pat
	})
}

func (p *Proxy) serveConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		http.Error(w, "bad CONNECT target", http.StatusBadRequest)
		return
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if port != "443" || !HostAllowed(p.allow, host) {
		p.deny(net.JoinHostPort(host, port))
		http.Error(w, "destination not allowed", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), proxyDialTimeout)
	up, err := p.dial(ctx, "tcp", net.JoinHostPort(host, port))
	cancel()
	if err != nil {
		p.log.Warn("agy 出口代理连不上上游", "host", host, "err", err)
		http.Error(w, "upstream unreachable", http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	down, rw, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	if !p.track(down, up) {
		_ = down.Close()
		_ = up.Close()
		return
	}
	defer p.untrack(down, up)
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	// 客户端可能把 TLS ClientHello 跟在 CONNECT 后面一起发来，先把已缓冲的部分交给上游
	if n := rw.Reader.Buffered(); n > 0 {
		b, _ := rw.Reader.Peek(n)
		if _, err := up.Write(b); err != nil {
			return
		}
	}
	pipe(down, up)
}

// pipe 双向转发，任一方向结束后半关闭对端写方向，两边都结束才返回。
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	wg.Add(2)
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
}

// track 登记隧道的两端（Close 时一并断开）；代理已关闭时返回假。
func (p *Proxy) track(cs ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	for _, c := range cs {
		p.tunnel[c] = struct{}{}
	}
	return true
}

func (p *Proxy) untrack(cs ...net.Conn) {
	p.mu.Lock()
	for _, c := range cs {
		delete(p.tunnel, c)
		_ = c.Close()
	}
	p.mu.Unlock()
}

// deny 记一次被拒的目标（host:port）；首次出现时记一条日志。
func (p *Proxy) deny(target string) {
	now := p.now().UnixMilli()
	p.mu.Lock()
	d, ok := p.denied[target]
	if !ok {
		if len(p.denied) >= maxDeniedHosts {
			var oldest string
			for k, v := range p.denied {
				if oldest == "" || v.LastAt < p.denied[oldest].LastAt {
					oldest = k
				}
			}
			delete(p.denied, oldest)
		}
		d = &agyapi.DeniedHost{Host: target}
		p.denied[target] = d
	}
	d.Count++
	d.LastAt = now
	p.mu.Unlock()
	if !ok {
		p.log.Warn("agy 出口代理拒绝了名单外的目标", "target", target)
	}
}
