package browserproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 拨上游代理的错误码（同时用于测试连通的结果与 orbd 的转发器状态）。
const (
	CodeUnreachable = "proxy_unreachable"
	CodeAuthFailed  = "proxy_auth_failed"
	CodeRefused     = "proxy_refused"
)

// UpstreamError 是拨上游代理失败：Code 是上面的错误码之一。消息只含代理的 host:port 与目标，不含凭据。
type UpstreamError struct {
	Code    string
	Message string
	err     error
}

func (e *UpstreamError) Error() string { return e.Code + ": " + e.Message }
func (e *UpstreamError) Unwrap() error { return e.err }

func upstreamErr(code, msg string, err error) *UpstreamError {
	if err != nil {
		msg += ": " + err.Error()
	}
	return &UpstreamError{Code: code, Message: msg, err: err}
}

// dialUpstream 经代理 p 建一条到 target（host:port，主机名原样交给代理解析）的隧道，期限 browser_proxy.dial_timeout。
// http 发 CONNECT；https 先 TLS 到代理（系统根证书，SNI 为代理主机名）再发 CONNECT；socks5h 走 SOCKS5（RFC 1929 认证）。
// 一律不读环境变量里的代理配置。失败时返回 *UpstreamError。
func (s *Service) dialUpstream(ctx context.Context, p db.BrowserProxy, target string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Settings.DialTimeout.D())
	defer cancel()
	c, ok, err := s.open(p)
	if err != nil {
		return nil, err
	}
	addr := hostPort(p)
	conn, err := s.cfg.Dial(ctx, "tcp", addr)
	if err != nil {
		return nil, upstreamErr(CodeUnreachable, "连接代理 "+addr+" 失败", err)
	}
	switch p.Scheme {
	case "http", "https":
		if p.Scheme == "https" {
			tc := tls.Client(conn, &tls.Config{ServerName: p.Host, RootCAs: s.cfg.RootCAs, MinVersion: tls.VersionTLS12})
			if err := tc.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, upstreamErr(CodeUnreachable, "与代理 "+addr+" 的 TLS 握手失败", err)
			}
			conn = tc
		}
		up, err := httpConnect(ctx, conn, target, c, ok)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return up, nil
	case "socks5h":
		up, err := socksConnect(ctx, conn, addr, target, c, ok)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return up, nil
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("browserproxy: 代理 %s 的协议 %q 无效", p.ID, p.Scheme)
	}
}

// httpConnect 在已连上代理的 conn 上发 `CONNECT target`：200 建立隧道；407 → proxy_auth_failed；
// 其它状态 → proxy_refused（附状态码）；读写失败或超时 → proxy_unreachable。
func httpConnect(ctx context.Context, conn net.Conn, target string, c creds, withAuth bool) (net.Conn, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	var b strings.Builder
	b.WriteString("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n")
	if withAuth {
		b.WriteString("Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Password)) + "\r\n")
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		return nil, upstreamErr(CodeUnreachable, "向代理发送 CONNECT 失败", ctxErr(ctx, err))
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, upstreamErr(CodeUnreachable, "读取代理对 CONNECT 的回应失败", ctxErr(ctx, err))
	}
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusProxyAuthRequired:
		return nil, upstreamErr(CodeAuthFailed, "代理要求认证或凭据错误（HTTP 407）", nil)
	default:
		return nil, upstreamErr(CodeRefused, fmt.Sprintf("代理拒绝建立到 %s 的隧道（HTTP %d）", target, resp.StatusCode), nil)
	}
	if !stop() {
		// 期限已到：AfterFunc 已把连接的期限设到过去
		return nil, upstreamErr(CodeUnreachable, "建立隧道超时", ctx.Err())
	}
	_ = conn.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		// 代理在 200 之后紧跟着发来的字节（如目标的 TLS ServerHello 开头）已在缓冲里
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// bufferedConn 先读 r 里已预读的字节，再读连接本身。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// ctxErr 在期限已到或已取消时返回 ctx 的错误（比 i/o timeout 更能说明原因）。
func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// connDialer 把已连上代理的连接交给 SOCKS5 客户端（它只调用一次拨号）。
type connDialer struct{ conn net.Conn }

func (d connDialer) Dial(string, string) (net.Conn, error) { return d.conn, nil }
func (d connDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return d.conn, nil
}

// socksConnect 在已连上代理的 conn 上做 SOCKS5 握手（有凭据时用 RFC 1929 用户名密码）并 CONNECT target，
// 目标主机名原样交给代理解析（socks5h）。认证失败 → proxy_auth_failed；回复码非 0 → proxy_refused；其余 → proxy_unreachable。
func socksConnect(ctx context.Context, conn net.Conn, addr, target string, c creds, withAuth bool) (net.Conn, error) {
	var auth *proxy.Auth
	if withAuth {
		auth = &proxy.Auth{User: c.Username, Password: c.Password}
	}
	d, err := proxy.SOCKS5("tcp", addr, auth, connDialer{conn})
	if err != nil {
		return nil, upstreamErr(CodeUnreachable, "初始化 SOCKS5 客户端失败", err)
	}
	up, err := d.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
	if err == nil {
		return up, nil
	}
	return nil, socksErr(ctx, target, err)
}

// socksErr 把 x/net SOCKS5 客户端的错误映射为错误码。它的错误没有类型，只能按固定文案区分（x/net/internal/socks）。
func socksErr(ctx context.Context, target string, err error) *UpstreamError {
	inner := err
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		inner = op.Err
	}
	msg := inner.Error()
	switch {
	case ctx.Err() != nil:
		return upstreamErr(CodeUnreachable, "SOCKS5 握手超时", ctx.Err())
	case strings.Contains(msg, "authentication failed"), strings.Contains(msg, "no acceptable authentication methods"),
		strings.Contains(msg, "unsupported authentication method"), strings.Contains(msg, "invalid username/password"):
		return upstreamErr(CodeAuthFailed, "SOCKS5 代理认证失败", inner)
	case strings.HasPrefix(msg, "unknown error "):
		return upstreamErr(CodeRefused, "SOCKS5 代理拒绝连接 "+target+"（"+strings.TrimPrefix(msg, "unknown error ")+"）", nil)
	default:
		return upstreamErr(CodeUnreachable, "SOCKS5 握手失败", inner)
	}
}
