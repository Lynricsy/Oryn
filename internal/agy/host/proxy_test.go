package host

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostAllowed(t *testing.T) {
	pats := []string{"*.googleapis.com", "antigravity.google", "*.antigravity.google"}
	for host, want := range map[string]bool{
		"cloudcode-pa.googleapis.com":  true,
		"a.b.googleapis.com":           true,
		"CloudCode-PA.GoogleAPIs.com.": true,
		"googleapis.com":               false, // *. 只匹配子域名
		"evilgoogleapis.com":           false,
		"googleapis.com.evil.example":  false,
		"antigravity.google":           true,
		"api.antigravity.google":       true,
		"antigravity.google.evil.test": false,
		"142.250.1.1":                  false,
		"::1":                          false,
		"":                             false,
	} {
		assert.Equal(t, want, HostAllowed(pats, host), host)
	}
}

// upstream 是假的上游：记下被拨的地址，连上后把收到的每一行加前缀回显。
type upstream struct {
	ln    net.Listener
	mu    sync.Mutex
	dials []string
}

func newUpstream(t *testing.T) *upstream {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	u := &upstream{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					fmt.Fprintf(c, "upstream:%s\n", sc.Text())
				}
			}()
		}
	}()
	return u
}

func (u *upstream) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	u.mu.Lock()
	u.dials = append(u.dials, addr)
	u.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, u.ln.Addr().String())
}

// connect 经代理发 CONNECT，返回状态码与（成功时）隧道连接。
func connect(t *testing.T, proxy, target string) (int, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	require.NoError(t, err)
	return resp.StatusCode, c, br
}

// CONNECT：名单内主机的 443 建隧道（数据双向转发，拨号交给注入的只连公网拨号器）；名单外的主机、别的端口、IP 字面量
// 一律 403 并计入 Denied。
func TestProxyConnect(t *testing.T) {
	up := newUpstream(t)
	h := testHost(t, "", Options{Dial: up.dial})
	p := h.Proxy()

	code, c, br := connect(t, p.Addr(), "cloudcode-pa.googleapis.com:443")
	require.Equal(t, http.StatusOK, code)
	fmt.Fprintf(c, "hello\n")
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "upstream:hello\n", line)
	assert.Equal(t, []string{"cloudcode-pa.googleapis.com:443"}, up.dials)

	for _, target := range []string{"evil.example.com:443", "cloudcode-pa.googleapis.com:80", "142.250.1.1:443", "evil.example.com:443"} {
		code, _, _ := connect(t, p.Addr(), target)
		assert.Equal(t, http.StatusForbidden, code, target)
	}
	assert.Len(t, up.dials, 1, "被拒的目标不拨号")
	denied := p.Denied()
	require.Len(t, denied, 3)
	assert.Equal(t, "evil.example.com:443", denied[0].Host)
	assert.Equal(t, 2, denied[0].Count, "同一目标累计次数，次数多的在前")
	assert.NotZero(t, denied[0].LastAt)
}

// 上游拨不通时回 502，不计入 Denied。
func TestProxyConnectDialFailure(t *testing.T) {
	h := testHost(t, "", Options{Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, fmt.Errorf("destination is not a public address")
	}})
	code, _, _ := connect(t, h.Proxy().Addr(), "cloudcode-pa.googleapis.com:443")
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Empty(t, h.Proxy().Denied())
}

// /mcp/…：origin-form 与指向代理自身的 absolute-form 交给 MCP handler；指向别处的 absolute-form、别的路径、
// 没设 handler 时一律 404（它不是通用的正向代理）。
func TestProxyMCP(t *testing.T) {
	h := testHost(t, "", Options{})
	p := h.Proxy()
	get := func(raw string) (int, string) {
		c, err := net.Dial("tcp", p.Addr())
		require.NoError(t, err)
		defer c.Close()
		_, err = io.WriteString(c, raw)
		require.NoError(t, err)
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	origin := "POST /mcp/k1 HTTP/1.1\r\nHost: " + p.Addr() + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	code, _ := get(origin)
	assert.Equal(t, http.StatusNotFound, code, "没设 handler")

	p.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "mcp %s %s", r.URL.Path, r.Host)
	}))
	code, body := get(origin)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "mcp /mcp/k1 "+p.Addr(), body)

	port := p.Addr()[strings.LastIndexByte(p.Addr(), ':')+1:]
	for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port} {
		code, body = get("POST http://" + host + "/mcp/k2 HTTP/1.1\r\nHost: " + host + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		assert.Equal(t, http.StatusOK, code, host)
		assert.Equal(t, "mcp /mcp/k2 "+host, body)
	}
	for _, raw := range []string{
		"POST http://example.com/mcp/k2 HTTP/1.1\r\nHost: example.com\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		"POST http://127.0.0.1:1/mcp/k2 HTTP/1.1\r\nHost: 127.0.0.1:1\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		"GET /other HTTP/1.1\r\nHost: " + p.Addr() + "\r\nConnection: close\r\n\r\n",
	} {
		code, _ = get(raw)
		assert.Equal(t, http.StatusNotFound, code, raw)
	}
	p.SetMCP(nil)
	code, _ = get(origin)
	assert.Equal(t, http.StatusNotFound, code, "清掉 handler 后回 404")
}

// Close 断开进行中的隧道。
func TestProxyCloseEndsTunnels(t *testing.T) {
	up := newUpstream(t)
	h := testHost(t, "", Options{Dial: up.dial})
	code, c, br := connect(t, h.Proxy().Addr(), "antigravity.google:443")
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, h.Proxy().Close())
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := br.ReadString('\n')
	assert.ErrorIs(t, err, io.EOF)
}
