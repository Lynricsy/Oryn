package egress

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// logBuf 是并发安全的日志缓冲：代理的处理 goroutine 与测试 goroutine 同时访问。
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureSlog 把默认 slog 换成写进缓冲的文本 handler，测试结束时恢复。
func captureSlog(t *testing.T) *logBuf {
	t.Helper()
	buf := &logBuf{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// 模型路由用 ?key=<占位符> 注入密钥；上游做保留 query 的规范化重定向（补尾部斜杠）。
// 拦下重定向时照旧回 502，控制面日志里不得出现真实密钥。
func TestLLMRedirectLogOmitsInjectedKey(t *testing.T) {
	logs := captureSlog(t)
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://a.example.com"+r.URL.Path+"/?"+r.URL.RawQuery)
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	t.Cleanup(a.Close)
	h := NewHandler("orb-x", fakeR{
		pol:     Policy{Routes: map[string]Route{"gm": {Origin: "http://a.example.com", Provider: "gm", SecretIDs: []string{"s1"}}}},
		secrets: map[string][2]string{"s1": {"REAL-KEY-EG101", ""}},
		consent: newConsent("model:gm@a.example.com"),
	})
	h.transport = redirectTransport(map[string]string{"a.example.com:80": a.Listener.Addr().String()})
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp := do(t, "GET", srv.URL+"/llm/gm/v1beta/models?key=oryn-ph-s1", nil)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusBadGateway, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), "REAL-KEY-EG101", "响应里没有密钥")
	out := logs.String()
	assert.Contains(t, out, "拦下模型上游的重定向", "拦截照常记日志")
	assert.NotContains(t, out, "REAL-KEY-EG101", "控制面日志里不得出现真实密钥")
}

// MCP 路由地址的 query 里带有（由 env 密钥展开的）凭据；上游重定向到路由之外并保留 query。
// 拦截时照旧回 502，日志里只有路由与目标主机，不得出现地址里的凭据。
func TestMCPRedirectLogOmitsURLCredential(t *testing.T) {
	logs := captureSlog(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://login.example.org/auth?"+r.URL.RawQuery)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(up.Close)
	h := NewHandler("coord", fakeR{pol: Policy{
		NoGit:    true,
		MCPToken: "tok",
		MCP:      map[string]MCPRoute{"m0": {URL: up.URL + "/mcp?api_key=MCP-SECRET-EG101", Headers: map[string]string{"Authorization": "Bearer HDR-SECRET"}}},
	}})
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp := do(t, "POST", srv.URL+"/mcp/m0", map[string]string{MCPTokenHeader: "tok"})
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusBadGateway, resp.StatusCode, string(body))
	assert.NotContains(t, string(body), "MCP-SECRET-EG101")
	out := logs.String()
	assert.Contains(t, out, "路由外重定向", "拦截照常记日志")
	assert.Contains(t, out, "login.example.org", "日志保留目标主机便于排障")
	assert.NotContains(t, out, "MCP-SECRET-EG101", "控制面日志里不得出现 MCP 地址里的凭据")
}
