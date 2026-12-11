package share

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"image/png"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts/render"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 公开分享页的预览卡片（M52 S5.1，docs/protocol.md「公开分享页的预览」）：`/s/<slug>` 的 HTML 带 Open Graph meta，
// `/s/<slug>/card.png` 是 1200×630 的卡片图。卡片用控制面的无头 Chromium 渲染一段内嵌模板（render.Job.HTML：不加载任何
// 外部资源），每个（slug，摘要）只渲染一次并落盘；全局同时只跑一个渲染，渲染器不可用、超时或正忙时回内嵌的品牌图。

const (
	cardWidth, cardHeight = 1200, 630
	// cardTimeout 是一次渲染（含在渲染器队列里等待）的上限。
	cardTimeout = 15 * time.Second
	// cardMaxAge 是渲染出的卡片的公开缓存时长（Discord 一类约 30 分钟重取一次）。
	cardMaxAge = "public, max-age=1800"
	// cardLayout 是卡片版式的版本：改模板时加一，旧摘要的卡片随之重渲染。
	cardLayout = 1
)

//go:embed card.html
var cardTemplateSrc string

var cardTemplate = template.Must(template.New("card").Parse(cardTemplateSrc))

// brandCard 是渲染不了时回的固定品牌图（1200×630 PNG，静态资源）。
//
//go:embed card_brand.png
var brandCard []byte

// CardRenderer 渲染卡片（*render.Renderer）；不可用时 Run 回错误。
type CardRenderer interface {
	Run(ctx context.Context, j render.Job) ([]byte, error)
}

// cards 是卡片的渲染与落盘缓存。
type cards struct {
	r   CardRenderer
	dir string
	// busy 是全局唯一的渲染名额：拿不到就回品牌图，不排队（未登录的人能触发的渲染因此有上限）。
	busy chan struct{}
}

// UseCards 装配卡片渲染器与落盘目录（`<data_dir>/share-cards`），并删掉不再对应活跃分享的旧卡片。
// 没装配时 card.png 一律回品牌图。
func (s *Service) UseCards(ctx context.Context, r CardRenderer, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("share: 建卡片目录：%w", err)
	}
	s.cards = &cards{r: r, dir: dir, busy: make(chan struct{}, 1)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("share: 读卡片目录：%w", err)
	}
	for _, e := range entries {
		slug, _, ok := strings.Cut(e.Name(), "-")
		if !ok {
			_ = os.Remove(filepath.Join(dir, e.Name()))
			continue
		}
		if _, err := s.activeBySlug(ctx, slug); errors.Is(err, ErrNotFound) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return nil
}

// dropCards 删掉一个分享的全部卡片（撤销时）。
func (c *cards) drop(slug string) {
	if c == nil || !ValidSlug(slug) {
		return
	}
	matches, _ := filepath.Glob(filepath.Join(c.dir, slug+"-*.png"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// cardInfo 是卡片与 meta 用到的全部内容；摘要（ETag）只由它算出。
type cardInfo struct {
	Title       string `json:"title"` // 去掉标题卡前缀后的标题
	Icon        string `json:"icon,omitempty"`
	Code        string `json:"code,omitempty"`
	Full        string `json:"full"` // publicTitle（meta 用，去掉 Nerd 图标）
	Color       string `json:"color,omitempty"`
	Name        string `json:"name,omitempty"` // agent 名；空 = 没设
	AvatarIcon  string `json:"avatarIcon,omitempty"`
	AvatarImage string `json:"avatarImage,omitempty"`
}

// threadHue 是线程色的色相（同 web/src/lib/thread-color.ts 的 THREAD_HUE）。
var threadHue = map[string]int{"red": 25, "orange": 55, "yellow": 90, "green": 150, "teal": 190, "blue": 255, "purple": 300, "pink": 350}

// cardInfo 读卡片内容：标题（快照取创建时的标题）、标题卡图标与代码、线程色、agent 身份（快照取创建时固化的身份）。
// 线程已删除 → ErrNotFound。
func (s *Service) cardInfo(ctx context.Context, sh db.ThreadShare) (cardInfo, error) {
	th, err := s.getThread(ctx, sh.ThreadID)
	if err != nil {
		return cardInfo{}, err
	}
	title := th.Title
	if sh.Mode == string(apigen.ShareModeSnapshot) && sh.Title != nil {
		title = *sh.Title
	}
	full := publicTitle(title)
	info := cardInfo{Title: full, Full: glyph.WithoutNerdIcon(full)}
	if c, ok := glyph.ParseTitleCard(full); ok {
		info.Title, info.Code = c.Text, c.Code
		if !glyph.IsNerd(c.Icon) {
			info.Icon = c.Icon // Nerd 字形在渲染机上通常没有字体，只留代码
		}
	}
	if th.Color != nil {
		if _, ok := threadHue[*th.Color]; ok {
			info.Color = *th.Color
		}
	}
	ag, err := s.shareAgent(ctx, sh)
	if err != nil {
		return cardInfo{}, err
	}
	if ag != nil {
		info.Name = deref(ag.Name)
		info.AvatarIcon = deref(ag.AvatarIcon)
		if img := deref(ag.AvatarImage); isAvatarDataURL(img) {
			info.AvatarImage = img
		}
		if glyph.IsNerd(info.AvatarIcon) {
			info.AvatarIcon = ""
		}
	}
	return info, nil
}

// shareAgent 是分享的 agent 身份：快照取创建时固化的（升级前创建、没有身份行的为 nil），实时取当前设置。
func (s *Service) shareAgent(ctx context.Context, sh db.ThreadShare) (*apigen.AgentIdentity, error) {
	if sh.Mode == string(apigen.ShareModeSnapshot) {
		payload, err := s.st.Q.GetThreadShareIdentity(ctx, sh.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var id apigen.PublicShareIdentity
		if err := json.Unmarshal([]byte(payload), &id); err != nil {
			return nil, err
		}
		return id.Agent, nil
	}
	ag, err := s.st.Q.GetOwnerAgentIdentity(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &apigen.AgentIdentity{Name: nonEmpty(ag.AgentName), AvatarIcon: nonEmpty(ag.AgentAvatarIcon), AvatarImage: nonEmpty(ag.AgentAvatarImage)}, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// isAvatarDataURL 报告 v 是否是头像允许的 data: 图片（同 AgentIdentity.avatarImage 的格式），只有它才放进卡片的 <img>。
func isAvatarDataURL(v string) bool {
	for _, t := range []string{"png", "webp", "jpeg"} {
		if strings.HasPrefix(v, "data:image/"+t+";base64,") {
			return true
		}
	}
	return false
}

// digest 是卡片内容与版式的摘要（十六进制前 16 字节），也是 ETag 与落盘文件名的一部分。
func (c cardInfo) digest() string {
	b, _ := json.Marshal(struct {
		Layout int `json:"layout"`
		cardInfo
	}{cardLayout, c})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// html 填模板。
func (c cardInfo) html() ([]byte, error) {
	hue, chroma := 255, "0.012"
	if h, ok := threadHue[c.Color]; ok {
		hue, chroma = h, "0.05"
	}
	name := c.Name
	if name == "" {
		name = "Oryn"
	}
	initial, _ := utf8.DecodeRuneInString(name)
	data := struct {
		Hue                       int
		Chroma                    string
		Title, Icon, Code         string
		Name, Initial, AvatarIcon string
		AvatarImage               template.URL
	}{hue, chroma, c.Title, c.Icon, c.Code, name, string(unicode.ToUpper(initial)), c.AvatarIcon, template.URL(c.AvatarImage)}
	var buf bytes.Buffer
	if err := cardTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// description 是 og:description：固定文案加身份名，不含对话正文。
func (c cardInfo) description() string {
	if c.Name == "" {
		return "A conversation shared from Oryn."
	}
	return "A conversation with " + c.Name + ", shared from Oryn."
}

// meta 是注入 `/s/<slug>` 页面 <head> 的 Open Graph 与 Twitter meta（属性值已转义）。
func (s *Service) meta(slug string, c cardInfo) []byte {
	var b strings.Builder
	tag := func(attr, key, value string) {
		b.WriteString(`<meta ` + attr + `="` + key + `" content="` + html.EscapeString(value) + `">` + "\n")
	}
	tag("property", "og:type", "website")
	tag("property", "og:site_name", "Oryn")
	tag("property", "og:title", c.Full)
	tag("property", "og:description", c.description())
	tag("property", "og:url", s.shareURL(slug))
	tag("property", "og:image", s.shareURL(slug)+"/card.png?v="+c.digest())
	tag("property", "og:image:width", strconv.Itoa(cardWidth))
	tag("property", "og:image:height", strconv.Itoa(cardHeight))
	tag("name", "twitter:card", "summary_large_image")
	return []byte(b.String())
}

// serveCard 处理 `GET /s/<slug>/card.png`：分享不存在或已撤销 → 404；If-None-Match 命中 → 304；
// 落盘的卡片或刚渲染好的 → 带 ETag 公开缓存 30 分钟；渲染不了 → 品牌图且 no-store。
func (s *Service) serveCard(w http.ResponseWriter, r *http.Request, slug string) {
	ctx := r.Context()
	sh, err := s.activeBySlug(ctx, slug)
	if errors.Is(err, ErrNotFound) {
		s.cards.drop(slug)
	}
	if err != nil {
		writeNotFoundPage(w, r)
		return
	}
	info, err := s.cardInfo(ctx, sh)
	if errors.Is(err, ErrNotFound) {
		writeNotFoundPage(w, r)
		return
	}
	h := w.Header()
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("X-Content-Type-Options", "nosniff")
	if err != nil {
		slog.Warn("分享卡片：读内容失败", "share", sh.ID, "err", err)
		writeCard(w, r, brandCard)
		return
	}
	digest := info.digest()
	etag := `"` + digest + `"`
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, etag) {
		h.Set("ETag", etag)
		h.Set("Cache-Control", cardMaxAge)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	img, ok := s.cards.get(ctx, slug, digest, info)
	if !ok {
		writeCard(w, r, brandCard)
		return
	}
	h.Set("ETag", etag)
	h.Set("Cache-Control", cardMaxAge)
	writeCard(w, r, img)
}

// writeCard 写出 PNG；调用方没设 Cache-Control（品牌图）时为 no-store。
func writeCard(w http.ResponseWriter, r *http.Request, img []byte) {
	h := w.Header()
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-store")
	}
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(img)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(img)
	}
}

// get 返回（slug，digest）的卡片：先看落盘的，没有时拿全局唯一的渲染名额渲染一次并落盘（同一分享的旧卡片随之删除）。
// 没装配渲染器、名额被占、渲染失败或超时时 ok 为假。
func (c *cards) get(ctx context.Context, slug, digest string, info cardInfo) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	path := filepath.Join(c.dir, slug+"-"+digest+".png")
	if b, err := os.ReadFile(path); err == nil {
		return b, true
	}
	select {
	case c.busy <- struct{}{}:
	default:
		return nil, false
	}
	defer func() { <-c.busy }()
	if b, err := os.ReadFile(path); err == nil {
		return b, true // 等名额期间别的请求刚渲染好
	}
	page, err := info.html()
	if err != nil {
		slog.Warn("分享卡片：填模板失败", "slug", slug, "err", err)
		return nil, false
	}
	// 抓取方断开也把这次渲染做完并落盘：下一次请求直接用
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cardTimeout)
	defer cancel()
	out, err := c.r.Run(rctx, render.Job{HTML: page, Width: cardWidth, Height: cardHeight})
	if err != nil {
		slog.Warn("分享卡片：渲染失败，回品牌图", "slug", slug, "err", err)
		return nil, false
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(out)); err != nil || cfg.Width != cardWidth || cfg.Height != cardHeight {
		slog.Warn("分享卡片：渲染结果不是 1200×630 的 PNG", "slug", slug, "err", err)
		return nil, false
	}
	c.drop(slug)
	tmp, err := os.CreateTemp(c.dir, ".card-*")
	if err == nil {
		_, err = tmp.Write(out)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), path)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}
	if err != nil {
		slog.Warn("分享卡片：落盘失败", "slug", slug, "err", err)
	}
	return out, true
}
