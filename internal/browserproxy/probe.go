package browserproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// testTimeout 是一次测试连通的整体上限。
const testTimeout = 20 * time.Second

// maxEchoBody 是回显正文的读取上限。
const maxEchoBody = 64 << 10

// CodeEchoFailed 是隧道已建好、但回显请求失败或正文里没有 IP。
const CodeEchoFailed = "ip_echo_failed"

// Test 经代理访问 browser_proxy.ip_echo_url（TLS 加 GET）得到出口 IP，结果写进 last_test_*。出口 IP 变了（含测试失败
// 清掉）时给用到这个代理的 orb 重新下发出口时区（resendProxyUsers）。
// 连不通不是错误：结果在 ok / error 里；只有代理不存在或读写库失败才返回 error。
func (s *Service) Test(ctx context.Context, id string) (apigen.BrowserProxyTestResult, error) {
	p, err := get(ctx, s.st.Q, id)
	if err != nil {
		return apigen.BrowserProxyTestResult{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, testTimeout)
	start := s.now()
	ip, err := s.probe(tctx, p)
	cancel()
	res := apigen.BrowserProxyTestResult{LatencyMs: s.now().Sub(start).Milliseconds()}
	arg := db.SetBrowserProxyTestParams{ID: id}
	at := s.nowMs()
	arg.At = &at
	if err != nil {
		var ue *UpstreamError
		if !errors.As(err, &ue) {
			// 凭据解不开之类的内部错误
			return apigen.BrowserProxyTestResult{}, err
		}
		res.Error = &apigen.BrowserProxyTestError{Code: ue.Code, Message: ue.Message}
		arg.Error = &ue.Code
	} else {
		res.Ok, res.ExitIP, arg.Ip = true, &ip, &ip
	}
	if _, err := s.st.Q.SetBrowserProxyTest(ctx, arg); err != nil {
		return apigen.BrowserProxyTestResult{}, err
	}
	if derefStr(arg.Ip) != derefStr(p.LastTestIp) {
		s.resendProxyUsers(ctx, id)
	}
	if res.Ok {
		slog.Info("浏览器出口代理测试通过", "proxy", id, "name", p.Name, "exitIp", ip, "latencyMs", res.LatencyMs)
	} else {
		slog.Info("浏览器出口代理测试失败", "proxy", id, "name", p.Name, "code", res.Error.Code, "err", res.Error.Message)
	}
	return res, nil
}

// probe 经 dialUpstream 连到回显地址的 host:port（缺省 443），TLS 后发 GET，从正文取出口 IP。
func (s *Service) probe(ctx context.Context, p db.BrowserProxy) (string, error) {
	host, port := s.echo.Hostname(), s.echo.Port()
	if port == "" {
		port = "443"
	}
	conn, err := s.dialUpstream(ctx, p, net.JoinHostPort(host, port))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: s.cfg.RootCAs, MinVersion: tls.VersionTLS12})
	if err := tc.HandshakeContext(ctx); err != nil {
		return "", upstreamErr(CodeEchoFailed, "经代理与 "+host+" 的 TLS 握手失败", ctxErr(ctx, err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.echo.String(), nil)
	if err != nil {
		return "", upstreamErr(CodeEchoFailed, "构造回显请求失败", err)
	}
	req.Header.Set("User-Agent", "oryn-browser-proxy-test")
	req.Close = true
	if err := req.Write(tc); err != nil {
		return "", upstreamErr(CodeEchoFailed, "经代理发送回显请求失败", ctxErr(ctx, err))
	}
	resp, err := http.ReadResponse(bufio.NewReader(tc), req)
	if err != nil {
		return "", upstreamErr(CodeEchoFailed, "经代理读取回显响应失败", ctxErr(ctx, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", upstreamErr(CodeEchoFailed, fmt.Sprintf("回显地址返回 HTTP %d", resp.StatusCode), nil)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxEchoBody))
	if err != nil {
		return "", upstreamErr(CodeEchoFailed, "经代理读取回显正文失败", ctxErr(ctx, err))
	}
	ip, ok := parseEchoIP(string(body))
	if !ok {
		return "", upstreamErr(CodeEchoFailed, "回显正文里没有 IP", nil)
	}
	return ip, nil
}

// parseEchoIP 从回显正文取 IP：有 `ip=` 行就取它（Cloudflare /cdn-cgi/trace 的格式），否则把去掉首尾空白的整段正文当 IP。
func parseEchoIP(body string) (string, bool) {
	for line := range strings.Lines(body) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
			a, err := netip.ParseAddr(strings.TrimSpace(v))
			if err != nil {
				return "", false
			}
			return a.Unmap().String(), true
		}
	}
	a, err := netip.ParseAddr(strings.TrimSpace(body))
	if err != nil {
		return "", false
	}
	return a.Unmap().String(), true
}
