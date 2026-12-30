package egress

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
)

// consentFake 是可在测试中途改动的助手联网同意记录；checks 数查了几次。
type consentFake struct {
	ok     atomic.Bool
	down   atomic.Bool // 读不到同意记录
	checks atomic.Int32
}

func newConsent(ok bool) *consentFake {
	c := &consentFake{}
	c.ok.Store(ok)
	return c
}

func (f fakeR) WebConsent() error {
	if f.consent == nil {
		return &aiconsent.DeniedError{}
	}
	f.consent.checks.Add(1)
	if f.consent.down.Load() {
		return &aiconsent.UnavailableError{Err: context.DeadlineExceeded}
	}
	if !f.consent.ok.Load() {
		return &aiconsent.DeniedError{}
	}
	return nil
}

// countingServer 是记下请求次数的假上游。
func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// redirectTransport 把公网主机名（host:port → 测试服务器地址）拨到本机的测试服务器，模拟第三方上游；其余地址照常拨号。
func redirectTransport(m map[string]string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if to, ok := m[addr]; ok {
			addr = to
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}

// 模型路由的上游是主人自己配置的：没有同意记录、读不到同意记录时照常转发，一次都不查；模型条目自带的另一台上游同样。
func TestLLMRouteIgnoresConsent(t *testing.T) {
	a, aCount := countingServer(t)
	b, bCount := countingServer(t)
	consent := newConsent(false)
	h := NewHandler("orb-x", fakeR{
		pol: Policy{Routes: map[string]Route{
			"gw":    {Origin: "http://a.example.com", SecretIDs: []string{"s1"}},
			"gw.m1": {Origin: "http://b.example.net", SecretIDs: []string{"s1"}},
		}},
		secrets: map[string][2]string{"s1": {"REAL-KEY", ""}},
		consent: consent,
	})
	h.transport = redirectTransport(map[string]string{
		"a.example.com:80": a.Listener.Addr().String(),
		"b.example.net:80": b.Listener.Addr().String(),
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	for i, down := range []bool{false, true} {
		consent.down.Store(down)
		for _, route := range []string{"gw", "gw.m1"} {
			resp := do(t, "POST", srv.URL+"/llm/"+route+"/v1/chat/completions", map[string]string{"Authorization": "Bearer oryn-ph-s1"})
			_ = resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode, "%s，读不到同意记录=%v", route, down)
		}
		assert.EqualValues(t, i+1, aCount.Load())
		assert.EqualValues(t, i+1, bCount.Load())
	}
	assert.Zero(t, consent.checks.Load(), "模型请求不查同意记录")
}

// webDialTo 让正向代理拨到 up，返回拨号次数。
func webDialTo(t *testing.T, up *httptest.Server) *atomic.Int32 {
	t.Helper()
	var dials atomic.Int32
	prev := webTestDial
	webTestDial = func(ctx context.Context, addr string) (net.Conn, error) {
		dials.Add(1)
		if addr != "web.example.com:80" && addr != "web.example.com:443" {
			return nil, fmt.Errorf("unexpected dial %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", up.Listener.Addr().String())
	}
	t.Cleanup(func() { webTestDial = prev })
	return &dials
}

func TestSpaceWebDoesNotInheritAssistantAllowHosts(t *testing.T) {
	up, hits := countingServer(t)
	allow := &WebPolicy{AllowHosts: []string{"localhost"}}
	srv := httptest.NewServer(NewHandler("coord", fakeR{pol: Policy{NoGit: true, Web: allow}, consent: newConsent(true)}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(up.Listener.Addr().String())
	require.NoError(t, err)
	addr := "localhost:" + port
	for _, request := range []string{"GET http://" + addr + "/", "CONNECT " + addr} {
		code, _, conn := rawProxy(t, srv.URL, request+" HTTP/1.1\r\nHost: "+addr+"\r\nProxy-Authorization: Basic c3BhY2U6cHVibGlj\r\nConnection: close\r\n\r\n")
		conn.Close()
		assert.Equal(t, http.StatusForbidden, code)
	}
	assert.Zero(t, hits.Load())
	code, _, conn := rawProxy(t, srv.URL, "GET http://"+addr+"/ HTTP/1.1\r\nHost: "+addr+"\r\nConnection: close\r\n\r\n")
	conn.Close()
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, int32(1), hits.Load())
}

func TestManagedSearchRequiresWebConsent(t *testing.T) {
	consent := newConsent(false)
	var calls int
	handler := func(web *WebPolicy) http.Handler {
		return NewHandler("coord", providerFakeR{
			fakeR: fakeR{pol: Policy{NoGit: true, Web: web, Routes: map[string]Route{"stencil": {Builtin: "stencil"}}}, consent: consent},
			lookup: func(string) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					w.WriteHeader(http.StatusNoContent)
				})
			},
		})
	}
	post := func(h http.Handler, path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/llm/stencil/v1/"+path, nil))
		return w.Code
	}
	h := handler(&WebPolicy{})
	assert.Equal(t, 403, post(h, "search"))
	consent.ok.Store(true)
	assert.Equal(t, 403, post(handler(nil), "search"))
	assert.Zero(t, calls)
	assert.Equal(t, 204, post(h, "search"))
	consent.ok.Store(false)
	assert.Equal(t, 403, post(h, "search"))
	assert.Equal(t, 204, post(h, "pi/stream"))
	assert.Equal(t, 2, calls)
}

// 正向代理读不到同意记录：http 转发与 CONNECT 都回 503，不拨号。
func TestWebProxyConsentUnavailable(t *testing.T) {
	up, upCount := countingServer(t)
	dials := webDialTo(t, up)
	consent := newConsent(true)
	consent.down.Store(true)
	web := httptest.NewServer(NewHandler("coord", fakeR{pol: Policy{NoGit: true, Web: &WebPolicy{}}, consent: consent}))
	defer web.Close()
	for _, req := range []string{
		"GET http://web.example.com/ HTTP/1.1\r\nHost: web.example.com\r\nConnection: close\r\n\r\n",
		"CONNECT web.example.com:443 HTTP/1.1\r\nHost: web.example.com:443\r\n\r\n",
	} {
		code, _, conn := rawProxy(t, web.URL, req)
		_ = conn.Close()
		assert.Equal(t, http.StatusServiceUnavailable, code, req)
	}
	assert.Zero(t, dials.Load())
	assert.Zero(t, upCount.Load())
}

// 正向代理（全局助手联网）：公网目标须同意 web:public；没有同意时 0 次拨号、上游 0 个请求，撤回后再次拒绝。
func TestWebProxyRequiresConsent(t *testing.T) {
	up, upCount := countingServer(t)
	dials := webDialTo(t, up)
	consent := newConsent(false)
	srv := httptest.NewServer(NewHandler("coord", fakeR{pol: Policy{NoGit: true, Web: &WebPolicy{}}, consent: consent}))
	defer srv.Close()
	get := func() (int, string) {
		code, br, _ := rawProxy(t, srv.URL, "GET http://web.example.com/search?q=x HTTP/1.1\r\nHost: web.example.com\r\nConnection: close\r\n\r\n")
		body, _ := io.ReadAll(br)
		return code, string(body)
	}
	connect := func() int {
		code, _, conn := rawProxy(t, srv.URL, "CONNECT web.example.com:443 HTTP/1.1\r\nHost: web.example.com:443\r\n\r\n")
		_ = conn.Close()
		return code
	}

	code, body := get()
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, aiconsent.Code)
	assert.Contains(t, body, aiconsent.WebRecipientID)
	assert.Equal(t, http.StatusForbidden, connect())
	assert.Zero(t, dials.Load(), "没有同意时不拨号")
	assert.Zero(t, upCount.Load())

	consent.ok.Store(true)
	code, body = get()
	assert.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 1, upCount.Load())
	assert.Equal(t, http.StatusOK, connect())
	assert.EqualValues(t, 2, dials.Load())

	consent.ok.Store(false)
	code, _ = get()
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, http.StatusForbidden, connect())
	assert.EqualValues(t, 2, dials.Load(), "撤回之后不再拨号")
	assert.EqualValues(t, 1, upCount.Load())
}

// 模型上游返回 307 / 308：不把 Location 交给调用方（它会照着直连主人没有配置过的另一台主机），换成 502，B 收不到请求。
func TestLLMRouteBlocksUpstreamRedirect(t *testing.T) {
	b, bCount := countingServer(t)
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://b.example.net/v1/chat/completions", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(a.Close)
	h := NewHandler("orb-x", fakeR{
		pol:     Policy{Routes: map[string]Route{"gw": {Origin: "http://a.example.com", SecretIDs: []string{"s1"}}}},
		secrets: map[string][2]string{"s1": {"REAL-KEY", ""}},
	})
	h.transport = redirectTransport(map[string]string{
		"a.example.com:80": a.Listener.Addr().String(),
		"b.example.net:80": b.Listener.Addr().String(),
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp := do(t, "POST", srv.URL+"/llm/gw/v1/chat/completions", map[string]string{"Authorization": "Bearer oryn-ph-s1"})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"), "Location 不交给调用方")
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), "upstream_redirect")
	assert.Zero(t, bCount.Load(), "重定向目标收不到请求")
}
