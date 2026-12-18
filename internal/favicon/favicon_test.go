package favicon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	pngIcon = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	icoIcon = append([]byte{0, 0, 1, 0, 1, 0}, make([]byte, 32)...)
)

// site 起一个 TLS 测试站点，返回把任意主机拨到它的抓取器（httptest 的证书含 example.com）与请求计数。
func site(t *testing.T, mux *http.ServeMux) (*Service, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	return newService(dial, &tls.Config{RootCAs: pool}), &hits
}

func page(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}
}

func bytesHandler(b []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(b) }
}

func TestDeclaredIconClosestTo32px(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/{$}", page(`<html><head>
		<link rel="mask-icon" href="/mask.svg">
		<link rel="icon" type="image/svg+xml" href="/icon.svg">
		<link rel="apple-touch-icon" href="/touch.png">
		<link rel="icon" sizes="16x16" href="/16.png">
		<link rel="shortcut icon" sizes="32x32 64x64" href="/assets/32.png?v=2">
		</head><body><link rel="icon" href="/late.png"></body></html>`))
	mux.Handle("/assets/32.png", bytesHandler(pngIcon))
	s, _ := site(t, mux)

	icon, err := s.Get(t.Context(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, "image/png", icon.Type)
	assert.Equal(t, pngIcon, icon.Bytes)
}

func TestFallsBackToFaviconIco(t *testing.T) {
	mux := http.NewServeMux()
	// 声明的图标是 HTML（内容探测不是图片）：不收，退到 /favicon.ico
	mux.Handle("/{$}", page(`<head><link rel="icon" href="/broken.png"></head>`))
	mux.Handle("/broken.png", page("<!doctype html><p>not found</p>"))
	mux.Handle("/favicon.ico", bytesHandler(icoIcon))
	s, _ := site(t, mux)

	icon, err := s.Get(t.Context(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, "image/x-icon", icon.Type)
}

func TestRejectsSVGAndCachesMiss(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/{$}", page(`<head></head>`))
	mux.Handle("/favicon.ico", bytesHandler([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)))
	s, hits := site(t, mux)

	_, err := s.Get(t.Context(), "example.com")
	assert.ErrorIs(t, err, ErrNotFound)
	n := hits.Load()
	_, err = s.Get(t.Context(), "example.com")
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Equal(t, n, hits.Load(), "一小时内的第二次请求走缓存，不再访问站点")

	// 过期后重新抓取
	s.now = func() time.Time { return time.Now().Add(missTTL + time.Minute) }
	_, _ = s.Get(t.Context(), "example.com")
	assert.Greater(t, hits.Load(), n)
}

func TestRejectsOversizedIcon(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/{$}", page(`<head></head>`))
	mux.Handle("/favicon.ico", bytesHandler(append(append([]byte{}, pngIcon...), make([]byte, MaxIconBytes)...)))
	s, _ := site(t, mux)

	_, err := s.Get(t.Context(), "example.com")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestRedirectMustStayHTTPS(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/{$}", page(`<head><link rel="icon" href="/go.png"></head>`))
	mux.HandleFunc("/go.png", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/plain.png", http.StatusFound)
	})
	mux.Handle("/favicon.ico", bytesHandler(icoIcon))
	s, _ := site(t, mux)

	icon, err := s.Get(t.Context(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, "image/x-icon", icon.Type, "降级到 http 的重定向不跟随，退到 /favicon.ico")
}

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"Docs.Example.COM.": "docs.example.com",
		"xn--fsq.example":   "xn--fsq.example",
		"例子.测试":             "例子.测试",
	} {
		got, err := NormalizeHost(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	for _, in := range []string{
		"", "localhost", "intranet", "printer.local", "db.internal", "93.184.216.34", "[::1]",
		"example.com:8443", "example.com/x", "user@example.com", "-bad.example", "a..b", "a b.example",
	} {
		_, err := NormalizeHost(in)
		assert.ErrorIs(t, err, ErrInvalidHost, in)
	}
}
