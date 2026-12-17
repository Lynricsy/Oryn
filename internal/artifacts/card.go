package artifacts

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/artifacts/htmlsrc"
	"github.com/Lynricsy/Oryn/internal/ogcard"
)

// 发布页的预览（docs/protocol.md「发布页的预览」）：发布页的 HTML 补上页面自己没声明的 <title>、图标与
// Open Graph meta；`<发布根>_oryn/card.png` 是 1200×630 的卡片图（公开发布画上标题、类型与缩略图，其余访问级别
// 只给品牌图，不泄露内容），`_oryn/icon.svg` / `_oryn/icon.png` 是 Oryn 的图标。这三个路径在访问门之前处理：
// 链接预览的抓取方没有访问码也拿得到图标与（不含内容的）卡片。

// cardLayout 是卡片版式的版本：改模板时加一，旧摘要的卡片随之重渲染。
const cardLayout = 1

// 发布根下的预览资源。
const (
	cardPath      = ReservedPrefix + "/card.png"
	iconPath      = ReservedPrefix + "/icon.svg"
	touchIconPath = ReservedPrefix + "/icon.png"
)

// iconAssets 是图标路径对应的 Web 构建产物与 Content-Type。
var iconAssets = map[string][2]string{
	iconPath:      {"favicon.svg", "image/svg+xml"},
	touchIconPath: {"apple-touch-icon.png", "image/png"},
}

//go:embed card.html
var cardTemplateSrc string

var cardTemplate = template.Must(template.New("card").Parse(cardTemplateSrc))

// brandCard 是非公开发布与渲染不了时回的固定品牌图（1200×630 PNG，静态资源）。
//
//go:embed card_brand.png
var brandCard []byte

// cardKind 是卡片上 artifact 类型的显示：标签、色相与图标（Lucide 的 SVG 路径，固定内容）。
type cardKind struct {
	label string
	hue   int
	glyph template.HTML
}

const glyphOpen = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">`

var cardKinds = map[string]cardKind{
	KindWeb: {"Web page", 255, glyphOpen + `<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/></svg>`},
	KindCanvas: {"Canvas", 300, glyphOpen + `<rect width="7" height="9" x="3" y="3" rx="1"/><rect width="7" height="5" x="14" y="3" rx="1"/>` +
		`<rect width="7" height="9" x="14" y="12" rx="1"/><rect width="7" height="5" x="3" y="16" rx="1"/></svg>`},
	KindDocument: {"Document", 225, glyphOpen + `<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/>` +
		`<path d="M10 9H8"/><path d="M16 13H8"/><path d="M16 17H8"/></svg>`},
	KindSlides: {"Slides", 50, glyphOpen + `<path d="M2 3h20"/><path d="M21 3v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V3"/><path d="m7 21 5-5 5 5"/></svg>`},
	KindSheet: {"Spreadsheet", 150, glyphOpen + `<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M3 9h18"/><path d="M3 15h18"/>` +
		`<path d="M9 3v18"/></svg>`},
	TypePDF: {"PDF", 25, glyphOpen + `<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/>` +
		`<path d="M9 15h6"/><path d="M9 11h2"/></svg>`},
}

// kindKey 返回 a 在 cardKinds 里的键（PDF 按类型，其余按 kind；认不出的当网页）。
func kindKey(a Artifact) string {
	if a.Type == TypePDF {
		return TypePDF
	}
	if _, ok := cardKinds[a.Kind]; ok {
		return a.Kind
	}
	return KindWeb
}

// cardInfo 是卡片与 meta 用到的全部内容；摘要（ETag）只由它算出。
type cardInfo struct {
	Title string `json:"title"`
	Kind  string `json:"kind"`
	// Thumb 是缩略图的文件名（按内容寻址）：缩略图出来或换了，摘要随之变。
	Thumb string `json:"thumb,omitempty"`
	// thumbPath 是缩略图文件的路径（渲染时读）。
	thumbPath string
}

// untitledPage 是空标题的替代文字（公开面固定英文）。
const untitledPage = "Untitled"

// publicCard 读发布页卡片的内容：标题与类型；公开发布另取发布版本自己的缩略图。Thumbnail 在该版本还没有图时
// 回落到更早的版本，那些版本从未发布、可能含已删掉的内容，所以只认 served 等于发布版本的图（没有时 Thumbnail 已补入队，
// 图出来后摘要变、卡片重渲染）。
func (s *Service) publicCard(ctx context.Context, a Artifact, pub Publication) cardInfo {
	title := strings.TrimSpace(a.Title)
	if title == "" {
		title = untitledPage
	}
	info := cardInfo{Title: title, Kind: kindKey(a)}
	if pub.Access == AccessPublic {
		if p, served, err := s.Thumbnail(ctx, a.ID, pub.Version); err == nil && served == pub.Version {
			info.Thumb, info.thumbPath = filepath.Base(p), p
		}
	}
	return info
}

func (c cardInfo) digest() string { return ogcard.Digest(cardLayout, c) }

// description 是 og:description：类型加固定文案，不含页面内容。
func (c cardInfo) description() string {
	return cardKinds[c.Kind].label + " published with Oryn."
}

// html 填模板；缩略图以 data: 图片内联。
func (c cardInfo) html() ([]byte, error) {
	k := cardKinds[c.Kind]
	var thumb template.URL
	if c.thumbPath != "" {
		b, err := os.ReadFile(c.thumbPath)
		if err != nil {
			return nil, err
		}
		thumb = template.URL("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b))
	}
	data := struct {
		Fonts       template.CSS
		Hue         int
		Kind, Title string
		Glyph       template.HTML
		Thumb       template.URL
	}{ogcard.FontFaces(), k.hue, k.label, c.Title, k.glyph, thumb}
	var buf bytes.Buffer
	if err := cardTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// useCards 打开发布页卡片的落盘缓存（`<data_dir>/artifacts/cards`），删掉不再对应发布记录的旧卡片。
func (s *Service) useCards(ctx context.Context, r Renderer) {
	c, err := ogcard.Open(r, filepath.Join(s.cfg.DataDir, "artifacts", "cards"))
	if err != nil {
		slog.Warn("artifacts: 发布页卡片不可用", "err", err)
		return
	}
	s.cards = c
	err = c.Prune(func(slug string) bool {
		_, err := s.PublicationBySlug(ctx, slug)
		oe, ok := AsOpError(err)
		return !ok || oe.Code != CodeNotFound
	})
	if err != nil {
		slog.Warn("artifacts: 清理发布页卡片失败", "err", err)
	}
}

// previewHead 是插进发布页 HTML 的预览元素：页面自己没有的 <title>、图标与 Open Graph / Twitter meta。
// 图标与卡片用发布根（不带授权段）下的绝对地址：抓取方不带授权也拿得到。
func (h *Host) previewHead(ctx context.Context, a Artifact, pub Publication, page []byte) []byte {
	f := htmlsrc.Head(page)
	info := h.s.publicCard(ctx, a, pub)
	self := h.publicSelf(pub.Slug)
	var b bytes.Buffer
	if !f.Title {
		b.WriteString("<title>" + html.EscapeString(info.Title) + "</title>\n")
	}
	if !f.Icon {
		b.WriteString(`<link rel="icon" type="image/svg+xml" href="` + html.EscapeString(self+iconPath) + `">` + "\n")
		b.WriteString(`<link rel="apple-touch-icon" href="` + html.EscapeString(self+touchIconPath) + `">` + "\n")
	}
	m := ogcard.Meta{Base: !f.Meta["og:type"] && !f.Meta["og:site_name"], SkipTwitter: f.Meta["twitter:card"]}
	if !f.Meta["og:title"] {
		m.Title = info.Title
	}
	if !f.Meta["og:description"] && !f.Meta["description"] {
		m.Description = info.description()
	}
	if !f.Meta["og:image"] {
		m.Image, m.ImageAlt = self+cardPath+"?v="+info.digest(), info.Title
	}
	b.Write(m.HTML())
	return b.Bytes()
}

// servePreviewAsset 处理发布根下的图标与卡片（访问门之前）；不是这几个路径时返回假。
func (h *Host) servePreviewAsset(w http.ResponseWriter, r *http.Request, pub Publication, rel string) bool {
	icon, isIcon := iconAssets[rel]
	if !isIcon && rel != cardPath {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		frameError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return true
	}
	if isIcon {
		b, ok := h.asset(icon[0])
		if !ok {
			frameError(w, http.StatusNotFound, "文件不存在")
			return true
		}
		hd := w.Header()
		hd.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Cache-Control", "public, max-age=86400")
		hd.Set("Content-Type", icon[1])
		hd.Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(b)
		}
		return true
	}
	if pub.Access != AccessPublic {
		ogcard.Serve(w, r, "", brandCard, false)
		return true
	}
	ctx := r.Context()
	a, err := h.s.Get(ctx, pub.ArtifactID)
	if err != nil {
		slog.Warn("发布页卡片：读 artifact 失败", "artifact", pub.ArtifactID, "err", err)
		ogcard.Serve(w, r, "", brandCard, false)
		return true
	}
	info := h.s.publicCard(ctx, a, pub)
	digest := info.digest()
	if ogcard.NotModified(w, r, digest) {
		return true
	}
	img, ok := h.s.cards.Get(ctx, pub.Slug, digest, info.html)
	if !ok {
		img = brandCard
	}
	ogcard.Serve(w, r, digest, img, ok)
	return true
}
