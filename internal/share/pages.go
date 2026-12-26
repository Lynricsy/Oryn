package share

import (
	"bufio"
	"bytes"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// notFoundPage 是撤销 / 不存在的分享页（HTTP 404）：不加载 SPA，随系统深浅色。
const notFoundPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="robots" content="noindex">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>Not found · Oryn</title>
<style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font:15px/1.5 system-ui,sans-serif;background:#fafafa;color:#3f3f46}
main{text-align:center;padding:24px}
h1{font-size:18px;font-weight:600;margin:0 0 6px;color:#18181b}
p{margin:0;color:#71717a}
@media (prefers-color-scheme: dark){body{background:#0f0f11;color:#d4d4d8}h1{color:#fafafa}p{color:#a1a1aa}}
</style>
</head>
<body><main><h1>This link is no longer available</h1><p>The share may have been revoked or never existed.</p></main></body>
</html>
`

// notFoundCSP 只放行页面自带的内联样式。
const notFoundCSP = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func writeNotFoundPage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	setPublicHeaders(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", notFoundCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(notFoundPage))
	}
}

func allowRead(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

// PageHandler 挂在 `/s/*`：`/s/<slug>` 交给 spa（返回 index.html，<head> 里注入预览 meta），`/s/<slug>.md` 导出 Markdown，
// `/s/<slug>/card.png` 是预览卡片（card.go）；分享不存在 / 已撤销 → HTTP 404 极简页。只接受 GET / HEAD。
func (s *Service) PageHandler(spa http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowRead(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/s/")
		if r.URL.RawPath != "" {
			rest = "" // 含编码字符的路径不可能是 slug
		}
		if slug, ok := strings.CutSuffix(rest, "/card.png"); ok {
			s.serveCard(w, r, slug)
			return
		}
		md := strings.HasSuffix(rest, ".md")
		sh, err := s.activeBySlug(r.Context(), strings.TrimSuffix(rest, ".md"))
		if err != nil {
			writeNotFoundPage(w, r)
			return
		}
		if md {
			s.serveMarkdown(w, r, sh)
			return
		}
		var meta []byte
		title := ""
		if info, err := s.cardInfo(r.Context(), sh); err == nil {
			meta, title = s.meta(sh.Slug, info), info.Full+" · Oryn"
		} else if !errors.Is(err, ErrNotFound) {
			slog.Warn("分享页：读预览内容失败，不带预览 meta", "share", sh.ID, "err", err)
		}
		serveSPA(w, r, spa, meta, title)
	})
}

// serveSPA 让 spa 回 index.html（路径改成 /），把 <title> 的内容换成 title（非空时；只读 <title> 的抓取方与
// 首帧的标签页因此就是分享标题），在 </head> 前插入 meta，再以 no-store 与 noindex 写出。
// 条件请求与 Range 头一律去掉：SPA 的 ETag 只对应 index.html，注入后的内容每个分享各不相同（Slack 一类抓取方用 Range
// 只取开头，整页照样只有几 KiB）。
func serveSPA(w http.ResponseWriter, r *http.Request, spa http.Handler, meta []byte, title string) {
	r2 := r.Clone(r.Context())
	r2.URL.Path, r2.URL.RawPath = "/", ""
	for _, k := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since", "Range", "If-Range"} {
		r2.Header.Del(k)
	}
	rec := &capture{header: http.Header{}, code: http.StatusOK}
	spa.ServeHTTP(rec, r2)
	h := w.Header()
	for k, v := range rec.header {
		h[k] = v
	}
	for _, k := range []string{"Content-Length", "ETag", "Last-Modified"} {
		h.Del(k)
	}
	setPublicHeaders(h)
	body := rec.body.Bytes()
	if rec.code == http.StatusOK && len(meta) > 0 && h.Get("Content-Encoding") == "" &&
		strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		if i := bytes.Index(body, []byte("</head>")); i >= 0 {
			body = slices.Concat(body[:i], meta, body[i:])
		}
		if title != "" {
			body = replaceTitle(body, title)
		}
	}
	w.WriteHeader(rec.code)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// replaceTitle 把第一个 <title>…</title> 的内容换成转义后的 t；没有时原样返回。
func replaceTitle(page []byte, t string) []byte {
	open := bytes.Index(page, []byte("<title>"))
	if open < 0 {
		return page
	}
	from := open + len("<title>")
	end := bytes.Index(page[from:], []byte("</title>"))
	if end < 0 {
		return page
	}
	return slices.Concat(page[:from], []byte(html.EscapeString(t)), page[from+end:])
}

// capture 收下 SPA 处理器的整个响应（index.html 只有几 KiB），供注入 meta 后再写出。
type capture struct {
	header http.Header
	code   int
	body   bytes.Buffer
	wrote  bool
}

func (c *capture) Header() http.Header { return c.header }

func (c *capture) WriteHeader(code int) {
	if !c.wrote {
		c.wrote, c.code = true, code
	}
}

func (c *capture) Write(b []byte) (int, error) {
	c.wrote = true
	return c.body.Write(b)
}

// maxMarkdownExports 是同时在写的 `.md` 导出数：导出要按分支逐页读完整个转录，满了回 503，不排队。
const maxMarkdownExports = 4

// markdownPageBytes 是导出时每页读库的 payload 预算。
const markdownPageBytes = 1 << 20

// serveMarkdown 导出 `.md`：边读边写（按分支顺序逐页读库、经 transcript.MarkdownStream 流式渲染），内存与转录长度无关。
// HEAD 只回响应头，不读条目、不渲染。正文写出途中出错只能截断（响应头已发出），记日志。
func (s *Service) serveMarkdown(w http.ResponseWriter, r *http.Request, sh db.ThreadShare) {
	ctx := r.Context()
	sc, err := s.scopeOf(ctx, sh)
	if errors.Is(err, errPaused) {
		setPublicHeaders(w.Header())
		w.Header().Set("Retry-After", "5")
		http.Error(w, errPaused.Message, http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		writeNotFoundPage(w, r)
		return
	}
	title := publicTitle(sc.title)
	h := w.Header()
	setPublicHeaders(h)
	h.Set("Content-Type", "text/markdown; charset=utf-8")
	h.Set("Content-Disposition", inlineDisposition(title+".md"))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	select {
	case s.exports <- struct{}{}:
		defer func() { <-s.exports }()
	default:
		h.Del("Content-Disposition")
		h.Set("Retry-After", "5")
		http.Error(w, "too many exports in progress", http.StatusServiceUnavailable)
		return
	}
	s.opened(sh.ID)
	w.WriteHeader(http.StatusOK)
	bw := bufio.NewWriterSize(w, 32<<10)
	meta := transcript.MarkdownMeta{Title: title, Mode: sh.Mode, SharedAt: time.UnixMilli(sh.CreatedAt).UTC()}
	m := transcript.NewMarkdownStream(bw, meta)
	revised, err := sc.revised(ctx, s.st)
	if err == nil {
		var hide func(string) string
		if sc.mask != nil {
			hide = sc.mask.Text
		}
		err = sc.eachBranchEntry(ctx, s.st.Q, markdownPageBytes, func(e transcript.Entry) error { return m.Add(revised.Apply(e, hide)) })
	}
	if err == nil {
		err = m.Close()
	}
	if err == nil {
		err = bw.Flush()
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("分享 Markdown 导出中断", "share", sh.ID, "err", err)
	}
}

// inlineDisposition 是带 UTF-8 文件名的 inline 头（文件名编码与附件下载同一处）。
func inlineDisposition(name string) string {
	return "inline" + strings.TrimPrefix(attachments.Disposition(name), "attachment")
}
