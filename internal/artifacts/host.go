package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/portalhost"
	"github.com/Lynricsy/Oryn/internal/webui"
)

// HostConfig 是帧服务的配置。
type HostConfig struct {
	// Base 由 public_url 与 portal_domain 推出；配置了 portal_domain 时帧在 `a-<令牌>.<portal_domain>`，
	// 否则在主域的 /_af/<令牌>/。
	Base portalhost.Base
	// Now 为空时用 time.Now。
	Now func() time.Time
	// Asset 读嵌入的 Web 构建产物；为空时用 webui.Asset。
	Asset func(name string) ([]byte, bool)
}

// Host 在独立源里提供 artifact 的渲染帧与发布页：内存里的帧表、帧根与发布根下的文件服务、按主机名分流的中间件。
type Host struct {
	s         *Service
	base      portalhost.Base
	now       func() time.Time
	asset     func(name string) ([]byte, bool)
	runtimeJS []byte
	// beaconJS 是发布页的访客心跳脚本（public.go）；没构建 Web 时为空。
	beaconJS []byte
	// view 是视图帧的运行时与内置库（view.go）；没构建 Web 时为空。
	view viewAssets
	// caps 是页面运行时端点认得的能力（runtime.go）。
	caps map[string]runtimeCap

	mu     sync.Mutex
	frames map[string]*frame

	// visitors 是发布页的访客心跳计数（public.go）。
	visitors visitorSet
	// assetETags 缓存内嵌查看器与第三方静态资源（pdfjs / ooxml）的内容哈希 ETag。
	assetETags sync.Map
}

// NewHost 创建帧服务。页面运行时在构造时读一次（嵌入的构建产物在进程内不变）。
func NewHost(s *Service, cfg HostConfig) *Host {
	h := &Host{s: s, base: cfg.Base, now: cfg.Now, frames: map[string]*frame{}}
	if h.now == nil {
		h.now = time.Now
	}
	h.asset = cfg.Asset
	if h.asset == nil {
		h.asset = webui.Asset
	}
	if js, ok := h.asset(runtimeAsset); ok {
		h.runtimeJS = inlineScript(js)
	}
	if js, ok := h.asset(beaconAsset); ok {
		h.beaconJS = inlineScript(js)
	}
	h.view = loadViewAssets(h.asset)
	h.caps = h.runtimeCaps()
	return h
}

// Handler 服务主域回退路径 `/_af/<令牌>/…`（挂在 FramePathPrefix 下；帧请求不带 cookie，令牌就是凭证）。
func (h *Host) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, FramePathPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		token, p, hasSlash := strings.Cut(rest, "/")
		if !hasSlash {
			// 帧根必须以 / 结尾，页面里的相对路径才落在帧根之下
			http.Redirect(w, r, FramePathPrefix+token+"/", http.StatusFound)
			return
		}
		h.serve(w, r, token, FramePathPrefix+token+"/", "/"+p)
	})
}

// Middleware 把 `a-<令牌>.<portal_domain>` 主机的请求交给帧服务、`p-<slug>.<portal_domain>` 交给发布页，
// 其余交给 next（portal 的 `t-…` 主机照旧）。
func (h *Host) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if label, ok := h.base.Match(r.Host); ok {
			if kind, id, ok := portalhost.ParseArtifactLabel(label); ok {
				if kind == 'p' {
					h.servePublic(w, r, id, "/", r.URL.Path)
				} else {
					h.serve(w, r, id, "/", r.URL.Path)
				}
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// serve 处理帧根下的一个请求；root 是帧根的路径（以 / 结尾），p 是帧根之内的路径（以 / 开头）。
//
// 跟随最新版本的帧：不带 `/_oryn/v/<n>/` 的请求一律 302 到 `<root>_oryn/v/<当前 head>/<p>`，让页面的 URL 先钉在
// 这一次实际取到的版本上——之后页面里的相对子资源都解析到同一版本，加载途中 head 变了也不会混用两版文件。
// 热更新由查看器把帧重新导航到帧根完成，那时再落到新的 head。
func (h *Host) serve(w http.ResponseWriter, r *http.Request, token, root, p string) {
	ctx := r.Context()
	f, ok := h.use(token)
	if !ok {
		frameError(w, http.StatusNotFound, "帧不存在或已过期")
		return
	}
	if f.view != nil {
		h.serveView(w, r, f, p)
		return
	}
	sandbox, ancestors := sandboxFrame, f.ancestors
	if f.topLevel {
		sandbox = sandboxTopLevel
	}
	if !atFrameRoot(p) {
		// 帧根（查看器 / 顶层窗口直接加载的那一页）会内嵌同一帧里的其它文件（页面自己的 <iframe src="b.html">、
		// 画布的概览页）。根运行在不透明源里，浏览器对不透明源的祖先任何 frame-ancestors 都不放行（Chromium 实测
		// 连 * 也不行），所以根之外不发这条指令；这些地址同样要凭帧令牌才能访问。
		ancestors = ""
	}
	rel := strings.TrimPrefix(p, "/")
	if rel == runtimeEndpoint {
		h.serveRuntime(w, r, token, f)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		setFrameHeaders(w, r, framePolicy(sandbox, h.frameSelf(token), ancestors, true))
		w.Header().Set("Allow", "GET, HEAD")
		frameError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	strict, a, head, err := h.strict(ctx, token, f)
	if err != nil {
		setFrameHeaders(w, r, framePolicy(sandbox, h.frameSelf(token), ancestors, true))
		h.fail(w, err)
		return
	}
	setFrameHeaders(w, r, framePolicy(sandbox, h.frameSelf(token), ancestors, strict))
	if name, ok := strings.CutPrefix(rel, viewerPrefix); ok {
		h.serveViewerAsset(w, r, name)
		return
	}
	if f.version == 0 && !strings.HasPrefix(rel, ReservedPrefix+"/") {
		// p 是已解码的路径：经 url.URL 重新编码，文件名里的 #、%、? 与空格才不会变成片段、查询或别的转义
		loc := (&url.URL{Path: root + ReservedPrefix + "/v/" + strconv.Itoa(head) + "/" + rel, RawQuery: r.URL.RawQuery}).String()
		http.Redirect(w, r, loc, http.StatusFound)
		return
	}
	path, version, ok := framePath(p, f.version)
	if !ok {
		frameError(w, http.StatusNotFound, "文件不存在")
		return
	}
	if f.topLevel && atFrameRoot(p) {
		// 「在浏览器中打开」没有自己的 index.html 的画布时，根是生成的只读概览页（画框按相对路径落在同一版本）
		page, ok, err := h.s.overviewFor(ctx, a, version, f.locale)
		if err != nil {
			h.fail(w, err)
			return
		}
		if ok {
			writePage(w, r, page)
			return
		}
	}
	if a.Type != "" && atFrameRoot(p) {
		// 类型化 artifact 的根是查看器页；入口文件与 images/ 由查看器按页面地址相对读取，落在同一版本
		h.serveViewer(w, r, f, a, root, version, head)
		return
	}
	if version == 0 {
		// 定下具体版本再读：注入页面的版本号必须与这次给出的内容一致
		version = head
	}
	rc, file, err := h.s.Open(ctx, f.artifactID, version, path)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", file.Mime)
	if wantsDownload(r) {
		setDownload(w, a, path)
	}
	if !IsHTML(path) {
		http.ServeContent(w, r, "", time.Time{}, rc)
		return
	}
	src, err := io.ReadAll(rc)
	if err != nil {
		h.fail(w, err)
		return
	}
	if f.topLevel {
		// 顶层帧没有页面运行时：页面声明的调节参数由服务端算好的内联脚本设到根元素上
		src = withParamsPrelude(src)
	} else {
		src = servedHTML(src, path, root, version, f.runtime, h.runtimeJS)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(src)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(src)
	}
}

// strict 判定帧这次响应是否用严格策略：最新版本声明了 files 或 sample 能力，或帧之前已经严格。只升不降。
// 同时返回 artifact 与当前 head。artifact 不存在回 not_found，在回收站里回 deleted。
func (h *Host) strict(ctx context.Context, token string, f frame) (bool, Artifact, int, error) {
	a, err := h.s.Get(ctx, f.artifactID)
	if err != nil {
		return true, Artifact{}, 0, err
	}
	if a.Deleted() {
		return true, Artifact{}, 0, deletedErr(a.ID)
	}
	head, err := h.s.Version(ctx, a.ID, 0)
	if err != nil {
		return true, Artifact{}, 0, err
	}
	declared := false
	for _, c := range head.Capabilities {
		if c == "files" || c == "sample" {
			declared = true
		}
	}
	return h.escalate(token, declared || f.strict), a, head.Version, nil
}

// viewerPrefix 是帧根之内查看器资源的路径前缀。
const viewerPrefix = ReservedPrefix + "/viewer/"

// atFrameRoot 报告帧根之内的路径 p 是不是（某个版本的）根：`/` 或 `/_oryn/v/<n>/`。
func atFrameRoot(p string) bool {
	rel := strings.TrimPrefix(p, "/")
	if pinned, ok := strings.CutPrefix(rel, ReservedPrefix+"/v/"); ok {
		_, rel, _ = strings.Cut(pinned, "/")
	}
	return rel == ""
}

// serveViewer 提供类型化 artifact 的查看器页（版本 version，当前 head）。非顶层帧注入页面运行时（文本类型的查看器
// 经它的 `oryn.use("content")` 读写入口文件，评论模式经它的查看器桥点选与画图钉）；顶层帧没有运行时，查看器只读显示，
// 并自己提供下载原件。
func (h *Host) serveViewer(w http.ResponseWriter, r *http.Request, f frame, a Artifact, root string, version, head int) {
	v, err := h.s.Version(r.Context(), a.ID, version)
	if err != nil {
		h.fail(w, err)
		return
	}
	c := newViewerConfig(a, v, root)
	c.Head, c.Locale, c.Standalone = head, f.locale, f.topLevel
	page := viewerPage(c)
	if !f.topLevel {
		page = injectRuntime(page, runtimeConfig{V: 1, Path: a.Entry(), Root: root, Runtime: f.runtime, Viewer: true}, h.runtimeJS)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(page)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(page)
	}
}

// 查看器在运行时按需加载的第三方资源（嵌入的 Web 构建产物里原样发布的文件，见 web/vite.config.ts）：
// `_oryn/viewer/ooxml/<路径>` 是 `@silurus/ooxml` 的 ESM 产物、解析器 wasm 与渲染 worker，
// `_oryn/viewer/pdfjs/<路径>` 是 pdf.js 的 worker、CMap、标准字体等，`_oryn/viewer/katex/<路径>` 是文档查看器
// 数学公式用的 KaTeX 样式与字体（katex.min.css、fonts/KaTeX_*.woff2）。
const (
	viewerOOXMLPrefix = "ooxml/"
	viewerPDFJSPrefix = "pdfjs/"
	viewerKaTeXPrefix = "katex/"
)

// serveViewerAsset 提供查看器的构建产物（viewerAssets 里的名字，以及 ooxml/、pdfjs/ 与 katex/ 下的第三方资源；
// 没构建 Web 时 404）。
func (h *Host) serveViewerAsset(w http.ResponseWriter, r *http.Request, name string) {
	if rel, ok := strings.CutPrefix(name, viewerOOXMLPrefix); ok {
		h.serveVendorAsset(w, r, "office/ooxml/", rel)
		return
	}
	if rel, ok := strings.CutPrefix(name, viewerPDFJSPrefix); ok {
		h.serveVendorAsset(w, r, "pdfjs/", rel)
		return
	}
	if rel, ok := strings.CutPrefix(name, viewerKaTeXPrefix); ok {
		h.serveVendorAsset(w, r, "katex/", rel)
		return
	}
	ct, ok := viewerAssets[name]
	if !ok {
		frameError(w, http.StatusNotFound, "文件不存在")
		return
	}
	b, ok := h.asset("sandbox/viewers/" + name)
	if !ok {
		frameError(w, http.StatusNotFound, "查看器资源不存在（Web 没有构建）")
		return
	}
	w.Header().Set("Content-Type", ct)
	h.setViewerAssetCache(w, "sandbox/viewers/"+name, b)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

// serveVendorAsset 提供嵌入产物里 dir 目录下的文件 rel（先过 PathProblem，拒绝穿越与保留路径）；
// Content-Type 按扩展名（.js、.mjs、.wasm 等），不认识的回 application/octet-stream。
func (h *Host) serveVendorAsset(w http.ResponseWriter, r *http.Request, dir, rel string) {
	if PathProblem(rel) != "" {
		frameError(w, http.StatusNotFound, "文件不存在")
		return
	}
	key := dir + rel
	b, ok := h.asset(key)
	if !ok {
		frameError(w, http.StatusNotFound, "查看器资源不存在（Web 没有构建）")
		return
	}
	w.Header().Set("Content-Type", MimeOf(rel))
	h.setViewerAssetCache(w, key, b)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

// setViewerAssetCache 为内嵌静态查看器与第三方库（不含用户数据）开启缓存与 ETag，
// 避免打开每个 Office/PDF artifact 都重新下载数十 MB 静态资源。
func (h *Host) setViewerAssetCache(w http.ResponseWriter, key string, b []byte) {
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if v, ok := h.assetETags.Load(key); ok {
		w.Header().Set("ETag", v.(string))
		return
	}
	sum := sha256.Sum256(b)
	tag := `"` + hex.EncodeToString(sum[:8]) + `"`
	h.assetETags.Store(key, tag)
	w.Header().Set("ETag", tag)
}

// downloadQuery 是查看器「下载原件」的查询参数：帧与发布页上二进制类型的入口文件带 `?download=1` 时回 attachment。
// 不透明源里 `<a download>` 不可靠（浏览器可以忽略它，PDF 会直接导航打开），由响应头决定是下载。
const downloadQuery = "download"

func wantsDownload(r *http.Request) bool { return r.URL.Query().Get(downloadQuery) == "1" }

// setDownload 在 artifact 是二进制类型且 path 是入口文件时设 `Content-Disposition: attachment`，文件名是标题加扩展名
// （清洗同 REST 导出）。内容照常由 http.ServeContent 从内容存储流式输出（支持 Range）；nosniff 由 setFrameHeaders 设。
func setDownload(w http.ResponseWriter, a Artifact, path string) {
	if !IsBinaryType(a.Type) || path != a.Entry() {
		return
	}
	name := strings.ReplaceAll(a.Title, "/", "_") + OfficeExt(a.Type)
	w.Header().Set("Content-Disposition", attachments.Disposition(attachments.SafeName(name)))
}

// framePath 把帧根之内的路径解析成 artifact 里的文件路径与版本：以 / 结尾补 index.html；
// `/_oryn/v/<n>/<路径>` 取版本 n，否则取帧绑定的版本（0 = 最新）。其它 `/_oryn/…` 与不合法的路径 ok 为假。
func framePath(p string, bound int) (path string, version int, ok bool) {
	rel := strings.TrimPrefix(p, "/")
	version = bound
	if pinned, isPinned := strings.CutPrefix(rel, ReservedPrefix+"/v/"); isPinned {
		n, rest, found := strings.Cut(pinned, "/")
		v, err := strconv.Atoi(n)
		if !found || err != nil || v < 1 || strconv.Itoa(v) != n {
			return "", 0, false
		}
		rel, version = rest, v
	}
	if rel == "" || strings.HasSuffix(rel, "/") {
		rel += EntryHTML
	}
	if PathProblem(rel) != "" {
		return "", 0, false
	}
	return rel, version, true
}

// fail 把错误写成帧响应：not_found 404、deleted 410，其余 500（记日志）。
func (h *Host) fail(w http.ResponseWriter, err error) {
	if oe, ok := AsOpError(err); ok {
		switch oe.Code {
		case CodeNotFound:
			frameError(w, http.StatusNotFound, "文件不存在")
			return
		case CodeDeleted:
			frameError(w, http.StatusGone, "这个 artifact 已被删除")
			return
		}
	}
	if !errors.Is(err, context.Canceled) {
		slog.Warn("artifacts: 帧请求失败", "err", err)
	}
	frameError(w, http.StatusInternalServerError, "暂时无法提供这个文件")
}

func frameError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg+"\n")
}
