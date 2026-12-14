package webui

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestSPAHeaders(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":    {Data: []byte(`<!doctype html><script type="module" src="/assets/app.js"></script>`)},
		"assets/app.js": {Data: []byte(`console.log(1)`)},
		"favicon.svg":   {Data: []byte(`<svg/>`)},
	}, "", "")
	for _, p := range []string{"/", "/t/T-1", "/pair", "/assets/app.js", "/favicon.svg"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", p, rec.Code)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != ContentSecurityPolicy {
			t.Fatalf("%s: CSP = %q", p, got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Fatalf("%s: X-Frame-Options = %q", p, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s: nosniff = %q", p, got)
		}
	}
	for _, d := range []string{"frame-ancestors 'none'", "script-src 'self' 'wasm-unsafe-eval';", "object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(ContentSecurityPolicy, d) {
			t.Fatalf("CSP 缺少 %q", d)
		}
	}
	// script-src 只许同源脚本与 WASM 编译：不得放行内联脚本或 eval（'wasm-unsafe-eval' 不放行 eval）
	if strings.Contains(strings.ReplaceAll(ContentSecurityPolicy, "'wasm-unsafe-eval'", ""), "unsafe-eval") || strings.Contains(strings.SplitN(strings.SplitN(ContentSecurityPolicy, "script-src", 2)[1], ";", 2)[0], "unsafe-inline") {
		t.Fatal("script-src 不得放行内联或 eval")
	}
}

// 不存在的构建产物（升级后旧页面请求的旧哈希分块）回 404，不回退成 index.html；其余未知路径仍是 SPA 回退。
func TestMissingAssetNotFound(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":    {Data: []byte(`<!doctype html>`)},
		"assets/app.js": {Data: []byte(`console.log(1)`)},
	}, "", "")
	rec := get(t, h, "/assets/TerminalPanel-old.js")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("旧分块: status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<!doctype html>") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("旧分块不应回退 index.html 或被缓存：%q %q", rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	if rec := get(t, h, "/t/T-1"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Fatalf("SPA 路由回退被破坏：%d", rec.Code)
	}
}

func TestPlaceholderScriptHashAllowed(t *testing.T) {
	h := handler(fstest.MapFS{}, "", "")
	rec := get(t, h, "/")
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("占位页缺少防嵌入头：%q", csp)
	}
	body := rec.Body.String()
	start := strings.Index(body, "<script>") + len("<script>")
	end := strings.Index(body, "</script>")
	sum := sha256.Sum256([]byte(body[start:end]))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(csp, "script-src 'self' "+want) {
		t.Fatalf("占位页内联脚本哈希 %s 未放行：%q", want, csp)
	}
}

// 启用 portal 时 frame-src 放行 portal 泛域名，其余指令（含 frame-ancestors 'none'）不变；占位页同样处理。
func TestFrameSrc(t *testing.T) {
	const src = "https://*.orb.example.com"
	spa := handler(fstest.MapFS{"index.html": {Data: []byte(`<!doctype html>`)}}, src, "")
	for _, h := range []http.Handler{spa, handler(fstest.MapFS{}, src, "")} {
		rec := get(t, h, "/")
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-src "+src+";") || strings.Contains(csp, "frame-src 'none'") {
			t.Fatalf("frame-src 未替换：%q", csp)
		}
		if !strings.Contains(csp, "frame-ancestors 'none'") || rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("防嵌入头被改：%q", csp)
		}
	}
	rec := get(t, handler(fstest.MapFS{"index.html": {Data: []byte(`<!doctype html>`)}}, "", ""), "/")
	if got := rec.Header().Get("Content-Security-Policy"); got != ContentSecurityPolicy {
		t.Fatalf("未启用 portal 时 CSP 应不变：%q", got)
	}
}

// 配置了 Office 引擎时引擎源追加到 frame-src（编辑器 iframe）与 form-action（令牌表单），其余不变。
func TestOfficeSrc(t *testing.T) {
	const office = "https://office.example.com"
	for _, c := range []struct{ frameSrc, wantFrame string }{
		{"'self'", "frame-src 'self' " + office + ";"},
		{"", "frame-src " + office + ";"},
	} {
		rec := get(t, handler(fstest.MapFS{"index.html": {Data: []byte(`<!doctype html>`)}}, c.frameSrc, office), "/")
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, c.wantFrame) || !strings.Contains(csp, "form-action 'self' "+office+";") {
			t.Fatalf("引擎源未追加：%q", csp)
		}
		if !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Fatalf("防嵌入头被改：%q", csp)
		}
	}
}

func TestManifestContentType(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":           {Data: []byte(`<!doctype html>`)},
		"manifest.webmanifest": {Data: []byte(`{"name":"Oryn"}`)},
	}, "", "")
	rec := get(t, h, "/manifest.webmanifest")
	if got := rec.Header().Get("Content-Type"); got != "application/manifest+json" {
		t.Fatalf("Content-Type = %q", got)
	}
}

func TestStaticETagAndNotModified(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":    {Data: []byte(`<!doctype html><title>Oryn</title>`)},
		"theme-init.js": {Data: []byte(`window.__theme=1;`)},
	}, "", "")

	for _, p := range []string{"/theme-init.js", "/t/T-123"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", p, rec.Code)
		}
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("%s: missing ETag", p)
		}
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("If-None-Match", etag)
		rec304 := httptest.NewRecorder()
		h.ServeHTTP(rec304, req)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("%s: expected 304, got %d", p, rec304.Code)
		}
		if rec304.Body.Len() != 0 {
			t.Fatalf("%s: expected empty 304 body, got %d bytes", p, rec304.Body.Len())
		}
	}
}

// M52：没被 Service Worker 接住的分享表单 303 到 /intake?lost=1，不缓存。
func TestIntakeLost(t *testing.T) {
	rec := httptest.NewRecorder()
	IntakeLost().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/intake", strings.NewReader("title=x")))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/intake?lost=1" {
		t.Fatalf("status %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}
