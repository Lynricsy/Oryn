// Package ogcard 是公开页面预览卡片的公共部分（docs/protocol.md「公开分享页的预览」「发布页的预览」）：
// 1200×630 的卡片图用控制面的无头 Chromium 渲染调用方给的一段自包含 HTML（render.Job.HTML：不加载任何外部资源），
// 每个（键，摘要）只渲染一次并落盘；全进程同时只跑一个卡片渲染，拿不到名额不排队，由调用方回内嵌的品牌图。
// 另有 Open Graph / Twitter meta 的生成与卡片的响应写出。
package ogcard

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"image/png"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/artifacts/render"
)

const (
	Width, Height = 1200, 630
	// Timeout 是一次渲染（含在渲染器队列里等待）的上限。
	Timeout = 15 * time.Second
	// MaxAge 是渲染出的卡片的公开缓存时长（Discord 一类约 30 分钟重取一次）。
	MaxAge = "public, max-age=1800"
)

// Renderer 渲染卡片（*render.Renderer）；不可用时 Run 回错误。
type Renderer interface {
	Run(ctx context.Context, j render.Job) ([]byte, error)
}

// 卡片内嵌的字体（都是 SIL OFL 1.1，取自 web 依赖 @fontsource-variable）：字标是 Fraunces 在 opsz 72、wght 500
// 处的静态实例、只含「Oryn」四个字形（同 web 的 .wordmark）；正文是 Mona Sans 的拉丁可变字重（同 web 的 --sans）。
// 渲染机通常没有这两种字体，所以以 data: 内联，不加载任何外部资源。
var (
	//go:embed fonts/oryn-wordmark.woff2
	wordmarkFont []byte
	//go:embed fonts/mona-sans-latin-wght.woff2
	sansFont []byte
)

// FontFaces 是卡片模板 <style> 开头的 @font-face：字标族名 "Oryn Wordmark"，正文族名 "Mona Sans"（100–900）。
var FontFaces = sync.OnceValue(func() template.CSS {
	face := func(family, weight string, font []byte) string {
		return `@font-face{font-family:"` + family + `";font-weight:` + weight + `;font-style:normal;` +
			`src:url(data:font/woff2;base64,` + base64.StdEncoding.EncodeToString(font) + `) format("woff2")}`
	}
	return template.CSS(face("Oryn Wordmark", "500", wordmarkFont) + face("Mona Sans", "100 900", sansFont))
})

// slot 是全进程唯一的卡片渲染名额：未登录的人能触发的渲染因此有上限（线程分享与发布页共用）。
var slot = make(chan struct{}, 1)

// keyRe 是落盘键的形状（分享 slug 是小写十六进制，发布 slug 是小写 base32）：不含 `-`、路径分隔符与 glob 元字符。
var keyRe = regexp.MustCompile(`^[a-z0-9]{1,64}$`)

// Cache 是卡片的渲染与落盘缓存，文件名 `<键>-<摘要>.png`。nil 的 Cache 一律取不到卡片。
type Cache struct {
	r   Renderer
	dir string
}

// Open 建落盘目录并返回缓存。
func Open(r Renderer, dir string) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("ogcard: 建卡片目录：%w", err)
	}
	return &Cache{r: r, dir: dir}, nil
}

// Prune 删掉 keep 报告为假的键的卡片，以及不是 `<键>-…` 形状的残留文件。
func (c *Cache) Prune(keep func(key string) bool) error {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("ogcard: 读卡片目录：%w", err)
	}
	for _, e := range entries {
		key, _, ok := strings.Cut(e.Name(), "-")
		if !ok || !keyRe.MatchString(key) || !keep(key) {
			_ = os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
	return nil
}

// Drop 删掉一个键的全部卡片。
func (c *Cache) Drop(key string) {
	if c == nil || !keyRe.MatchString(key) {
		return
	}
	matches, _ := filepath.Glob(filepath.Join(c.dir, key+"-*.png"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// Get 返回（key，digest）的卡片：先看落盘的，没有时拿全进程唯一的渲染名额，用 page 生成的 HTML 渲染一次并落盘
// （同一键的旧卡片随之删除）。c 为 nil、键不合法、名额被占、生成或渲染失败、超时时 ok 为假。
func (c *Cache) Get(ctx context.Context, key, digest string, page func() ([]byte, error)) ([]byte, bool) {
	if c == nil || !keyRe.MatchString(key) {
		return nil, false
	}
	path := filepath.Join(c.dir, key+"-"+digest+".png")
	if b, err := os.ReadFile(path); err == nil {
		return b, true
	}
	select {
	case slot <- struct{}{}:
	default:
		return nil, false
	}
	defer func() { <-slot }()
	if b, err := os.ReadFile(path); err == nil {
		return b, true // 等名额期间别的请求刚渲染好
	}
	src, err := page()
	if err != nil {
		slog.Warn("预览卡片：生成页面失败", "key", key, "err", err)
		return nil, false
	}
	// 抓取方断开也把这次渲染做完并落盘：下一次请求直接用
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
	defer cancel()
	out, err := c.r.Run(rctx, render.Job{HTML: src, Width: Width, Height: Height})
	if err != nil {
		slog.Warn("预览卡片：渲染失败，回品牌图", "key", key, "err", err)
		return nil, false
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(out)); err != nil || cfg.Width != Width || cfg.Height != Height {
		slog.Warn("预览卡片：渲染结果不是 1200×630 的 PNG", "key", key, "err", err)
		return nil, false
	}
	c.Drop(key)
	if err := writeAtomic(c.dir, path, out); err != nil {
		slog.Warn("预览卡片：落盘失败", "key", key, "err", err)
	}
	return out, true
}

func writeAtomic(dir, path string, b []byte) error {
	tmp, err := os.CreateTemp(dir, ".card-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// Digest 是卡片内容 v 与版式版本 layout 的摘要（十六进制前 16 字节），用作 ETag、落盘文件名与 og:image 的查询串。
func Digest(layout int, v any) string {
	b, _ := json.Marshal(struct {
		Layout int `json:"layout"`
		V      any `json:"v"`
	}{layout, v})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// Serve 写出卡片：If-None-Match 命中摘要回 304；ok（渲染好的卡片）时带 ETag 公开缓存 MaxAge；
// 否则 img 是品牌图，no-store、不带 ETag。HEAD 只写头。
func Serve(w http.ResponseWriter, r *http.Request, digest string, img []byte, ok bool) {
	h := w.Header()
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("X-Content-Type-Options", "nosniff")
	if !ok {
		h.Set("Cache-Control", "no-store")
		WritePNG(w, r, img)
		return
	}
	etag := `"` + digest + `"`
	h.Set("ETag", etag)
	h.Set("Cache-Control", MaxAge)
	WritePNG(w, r, img)
}

// NotModified 在 If-None-Match 命中摘要时回 304 并返回真（调用方据此省掉渲染）。
func NotModified(w http.ResponseWriter, r *http.Request, digest string) bool {
	etag := `"` + digest + `"`
	inm := r.Header.Get("If-None-Match")
	if inm == "" || !strings.Contains(inm, etag) {
		return false
	}
	h := w.Header()
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("ETag", etag)
	h.Set("Cache-Control", MaxAge)
	w.WriteHeader(http.StatusNotModified)
	return true
}

// WritePNG 写出 PNG 响应体（Cache-Control 等由调用方设）。
func WritePNG(w http.ResponseWriter, r *http.Request, img []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(img)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(img)
	}
}

// Meta 是注入页面 <head> 的 Open Graph 与 Twitter meta；空字段不输出。Image 非空时另带 1200×630 的尺寸与 Twitter 大图卡。
type Meta struct {
	Title, Description, URL, Image, ImageAlt string
	// Base 为真时输出 og:type = website 与 og:site_name = Oryn（页面自己声明了 og:type / og:site_name 时调用方置假）。
	Base bool
	// SkipTwitter 为真时不输出 twitter:card（页面自己声明了）。
	SkipTwitter bool
}

// HTML 返回 meta 标签（属性值已转义）。
func (m Meta) HTML() []byte {
	var b strings.Builder
	tag := func(attr, key, value string) {
		if value == "" {
			return
		}
		b.WriteString(`<meta ` + attr + `="` + key + `" content="` + html.EscapeString(value) + `">` + "\n")
	}
	if m.Base {
		tag("property", "og:type", "website")
		tag("property", "og:site_name", "Oryn")
	}
	tag("property", "og:title", m.Title)
	tag("property", "og:description", m.Description)
	tag("property", "og:url", m.URL)
	if m.Image != "" {
		tag("property", "og:image", m.Image)
		tag("property", "og:image:type", "image/png")
		tag("property", "og:image:width", strconv.Itoa(Width))
		tag("property", "og:image:height", strconv.Itoa(Height))
		tag("property", "og:image:alt", m.ImageAlt)
		if !m.SkipTwitter {
			tag("name", "twitter:card", "summary_large_image")
		}
	}
	return []byte(b.String())
}
