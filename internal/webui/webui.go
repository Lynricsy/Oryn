// Package webui 内嵌 Web 客户端构建产物，并以 SPA 方式提供。
package webui

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
)

//go:embed all:dist
var dist embed.FS

func init() {
	// Go 内置 MIME 表没有 .webmanifest；配合 nosniff，错误的类型会让浏览器拒收 PWA 清单
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// ContentSecurityPolicy 是 SPA 页面与静态资源的 CSP：脚本只许同源（Vite 产物无内联脚本），另放行 WebAssembly 编译
// （'wasm-unsafe-eval' 只许实例化 WASM，不放行 eval / new Function；文件预览的 HEIC 解码与 pdf.js 图像解码用到），
// 样式允许内联（mermaid 生成的 SVG 带 <style>、KaTeX 与 React 的 style 属性），图片放行 data: / blob:
// （内联图片与附件预览）与任意 https:（README 的 shields.io / CI 徽章等外链图片，同 GitHub；Markdown 里的 <img> 不带
// Referer），音视频放行 blob:（无法直链时的文件预览）与任意 https:（M51：助手正文里 `![…](https://…mp4)` 内嵌的外链音视频，
// 与图片同一口径；页面的 Referrer-Policy 是 same-origin，跨站不带 Referer），禁止任何插件、<base> 改写与被嵌入（防点击劫持）。
const ContentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'wasm-unsafe-eval'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https:; " +
	"font-src 'self' data:; " +
	"media-src 'self' blob: https:; " +
	"connect-src 'self'; " +
	"worker-src 'self' blob:; " +
	"manifest-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-src 'none'; " +
	"frame-ancestors 'none'"

// Handler 提供静态文件；找不到的非 API 路径回退到 index.html（客户端路由）。
// frameSrc 非空时，CSP 的 `frame-src 'none'` 换成 `frame-src <frameSrc>`：启用 portal 时为
// `<scheme>://*.<portal_domain>[:port]`（线程页内嵌 portal 与 artifact 帧）；未启用时为 `'self'`（artifact
// 帧走主域的 /_af/ 回退路径）。officeSrc 是 Office 引擎的源（M32，未配置为空）：非空时追加到 frame-src
// （编辑器 iframe）与 form-action（把访问令牌以表单 POST 进 iframe）。`frame-ancestors 'none'` 与 X-Frame-Options 不变。
func Handler(frameSrc, officeSrc string) http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return handler(sub, frameSrc, officeSrc)
}

// IntakeRoute 是 PWA 分享目标（manifest 的 `share_target`：`POST /intake`，M52）的服务端兜底路由，带方法的 chi 模式：
// 只接 POST，`GET /intake` 照常回落到 SPA 的 `/intake` 页。
const IntakeRoute = "POST /intake"

// IntakeLost 处理没被 Service Worker 接住的分享表单（刚安装、SW 被回收）：不读表单，303 到 `/intake?lost=1`，
// 页面提示主人重新分享一次。
func IntakeLost() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/intake?lost=1", http.StatusSeeOther)
	})
}

// Asset 返回内嵌构建产物里的一个文件（如 `sandbox/runtime.js`）；不存在（没跑过 make web）时 ok 为假。
func Asset(name string) ([]byte, bool) {
	if !fs.ValidPath(name) {
		return nil, false
	}
	b, err := fs.ReadFile(dist, "dist/"+name)
	return b, err == nil
}

// withSources 按 frameSrc 改写 CSP 的 frame-src 指令，并把 officeSrc 追加到 frame-src 与 form-action。
func withSources(csp, frameSrc, officeSrc string) string {
	frames := strings.TrimSpace(frameSrc + " " + officeSrc)
	if frames != "" {
		csp = strings.Replace(csp, "frame-src 'none'", "frame-src "+frames, 1)
	}
	if officeSrc != "" {
		csp = strings.Replace(csp, "form-action 'self'", "form-action 'self' "+officeSrc, 1)
	}
	return csp
}

func setSecurityHeaders(h http.Header, csp string) {
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
}

func handler(sub fs.FS, frameSrc, officeSrc string) http.Handler {
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		// 未执行 make web：返回内置占位页；其内联脚本以哈希放行
		csp := withSources(placeholderCSP, frameSrc, officeSrc)
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			setSecurityHeaders(w.Header(), csp)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte(placeholder))
		})
	}
	csp := withSources(ContentSecurityPolicy, frameSrc, officeSrc)
	files := http.FileServerFS(sub)
	// embed.FS 的文件 ModTime 为零，导致浏览器对 no-cache 资源（index.html、theme-init.js、sw.js、
	// /pdfjs/*、/office/*）永远拿不到 304；按文件内容 SHA-256 懒缓存强 ETag，让 http.FileServerFS
	// 原生处理 If-None-Match 返回 304 Not Modified。
	var etags sync.Map
	etagFor := func(name string) string {
		if v, ok := etags.Load(name); ok {
			return v.(string)
		}
		b, err := fs.ReadFile(sub, name)
		if err != nil {
			return ""
		}
		sum := sha256.Sum256(b)
		tag := `"` + hex.EncodeToString(sum[:8]) + `"`
		etags.Store(name, tag)
		return tag
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w.Header(), csp)
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		info, err := fs.Stat(sub, p)
		if err != nil && strings.HasPrefix(p, "assets/") {
			// 构建产物不回退到 index.html：升级后旧页面请求的旧哈希分块拿到 HTML 会被当成脚本解析，
			// 浏览器只报难懂的模块错误；明确 404，且不缓存（同名文件不会再出现，但别让中间层记住这次失败）
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		if err != nil {
			// SPA 路由回退
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
			if tag := etagFor("index.html"); tag != "" {
				w.Header().Set("ETag", tag)
			}
			files.ServeHTTP(w, r2)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if !info.IsDir() {
			if tag := etagFor(p); tag != "" {
				w.Header().Set("ETag", tag)
			}
		} else if tag := etagFor(path.Join(p, "index.html")); tag != "" {
			w.Header().Set("ETag", tag)
		}
		files.ServeHTTP(w, r)
	})
}

const placeholderScript = `fetch("/healthz").then(r=>r.json()).then(j=>{document.getElementById("v").textContent=j.version})`

const placeholder = `<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><title>Oryn</title></head>
<body>
<p>Oryn 控制面 <span id="v">…</span>（Web 客户端未构建，运行 <code>make web</code>）</p>
<script>` + placeholderScript + `</script>
</body>
</html>
`

var placeholderCSP = func() string {
	sum := sha256.Sum256([]byte(placeholderScript))
	hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	return strings.Replace(ContentSecurityPolicy, "script-src 'self'", "script-src 'self' "+hash, 1)
}()
