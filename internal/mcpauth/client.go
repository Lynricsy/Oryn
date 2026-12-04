package mcpauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/egress"
)

const (
	httpTimeout  = 20 * time.Second // 发现、注册、换令牌、刷新与吊销请求的整体超时
	dialTimeout  = 10 * time.Second
	maxBody      = 1 << 20 // 响应体上限 1 MiB
	maxRedirects = 5
)

// errNotPublic 是拨号守卫拒绝非公网目标的错误。
var errNotPublic = errors.New("destination is not a public address")

// trustedHostKey 是请求 context 里携带服务器主机（host:port）的键：拨号到它时不经公网守卫（R9 只约束跨主机的目标）。
type trustedHostKey struct{}

// httpClient 返回服务使用的客户端：注入的客户端浅拷贝后换上同主机重定向策略；nil 时构造默认客户端。
func httpClient(c *http.Client) *http.Client {
	if c != nil {
		cp := *c
		cp.CheckRedirect = sameHostRedirect
		return &cp
	}
	return &http.Client{
		Timeout:       httpTimeout,
		CheckRedirect: sameHostRedirect,
		Transport: &http.Transport{
			DialContext:           guardedDial,
			TLSHandshakeTimeout:   dialTimeout,
			ResponseHeaderTimeout: httpTimeout,
			ForceAttemptHTTP2:     true,
			// 不复用连接：同一主机对一个服务器是受信的配置主机、对另一个服务器却是跨主机目标，复用会绕过拨号守卫
			DisableKeepAlives: true,
		},
	}
}

// guardedDial 拨号到 context 里的受信服务器主机时直连，其余目标只连公网地址（R9）。
func guardedDial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	if trusted, _ := ctx.Value(trustedHostKey{}).(string); trusted == "" || !strings.EqualFold(addr, trusted) {
		d.Control = publicOnly
	}
	return d.DialContext(ctx, network, addr)
}

// publicOnly 是 net.Dialer.Control：在连接建立前检查实际要连的 IP（域名解析之后），不是公网地址就中止。
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !egress.PublicAddr(ap.Addr()) {
		return errNotPublic
	}
	return nil
}

// sameHostRedirect 只跟随同主机（host:port 相同）的重定向，且一旦走过 https 就不许降级为 http：令牌请求的 307 / 308
// 会原样重发正文（授权码、refresh token、client secret）与 Authorization，同端口降级同样会把它们以明文发出。
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("too many redirects")
	}
	if authority(req.URL) != authority(via[0].URL) {
		return fmt.Errorf("refused cross-host redirect to %s", req.URL.Host)
	}
	if !strings.EqualFold(req.URL.Scheme, "https") {
		for _, v := range via {
			if strings.EqualFold(v.URL.Scheme, "https") {
				return fmt.Errorf("refused https to http downgrade redirect to %s", req.URL.Redacted())
			}
		}
	}
	return nil
}

// authority 返回 URL 的小写 host:port（缺省端口按 scheme 补齐）。
func authority(u *url.URL) string {
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// checkEndpoint 校验要由控制面请求的端点：必须是带主机的 http(s) 绝对地址；主机与服务器不同时必须是 https（R9）。
func checkEndpoint(serverURL, endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint %q: %w", endpoint, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("endpoint %q is not an absolute http(s) URL", endpoint)
	}
	su, err := url.Parse(serverURL)
	if err != nil {
		return nil, err
	}
	if authority(u) != authority(su) && u.Scheme != "https" {
		return nil, fmt.Errorf("endpoint %s is on another host and must use https", u.Redacted())
	}
	return u, nil
}

// do 发出一次请求并读回至多 1 MiB 的响应体（readBody 为假时不读正文，用于探测）。serverURL 是规范 URL：
// 目标主机不同时只许 https，且默认客户端只连公网地址（R9）。
func (s *Service) do(ctx context.Context, serverURL string, req *http.Request, readBody bool) (*http.Response, []byte, error) {
	if _, err := checkEndpoint(serverURL, req.URL.String()); err != nil {
		return nil, nil, err
	}
	su, _ := url.Parse(serverURL)
	req = req.WithContext(context.WithValue(ctx, trustedHostKey{}, authority(su)))
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if !readBody {
		return resp, nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxBody {
		return nil, nil, fmt.Errorf("%s: response body exceeds 1 MiB", req.URL.Redacted())
	}
	return resp, body, nil
}
