package share

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/ogcard"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 公开分享页的预览卡片（M52 S5.1，docs/protocol.md「公开分享页的预览」）：`/s/<slug>` 的 HTML 带 Open Graph meta，
// `/s/<slug>/card.png` 是 1200×630 的卡片图。卡片用控制面的无头 Chromium 渲染一段内嵌模板（ogcard：不加载任何
// 外部资源），每个（slug，摘要）只渲染一次并落盘；全进程同时只跑一个卡片渲染，渲染器不可用、超时或正忙时回内嵌的品牌图。

// cardLayout 是卡片版式的版本：改模板时加一，旧摘要的卡片随之重渲染。
const cardLayout = 2

//go:embed card.html
var cardTemplateSrc string

var cardTemplate = template.Must(template.New("card").Parse(cardTemplateSrc))

// brandCard 是渲染不了时回的固定品牌图（1200×630 PNG，静态资源）。
//
//go:embed card_brand.png
var brandCard []byte

// UseCards 装配卡片渲染器与落盘目录（`<data_dir>/share-cards`），并删掉不再对应活跃分享的旧卡片。
// 没装配时 card.png 一律回品牌图。
func (s *Service) UseCards(ctx context.Context, r ogcard.Renderer, dir string) error {
	c, err := ogcard.Open(r, dir)
	if err != nil {
		return err
	}
	s.cards = c
	return c.Prune(func(slug string) bool {
		_, err := s.activeBySlug(ctx, slug)
		return !errors.Is(err, ErrNotFound)
	})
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

// digest 是卡片内容与版式的摘要，也是 ETag 与落盘文件名的一部分。
func (c cardInfo) digest() string { return ogcard.Digest(cardLayout, c) }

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
		Fonts                     template.CSS
		Hue                       int
		Chroma                    string
		Title, Icon, Code         string
		Name, Initial, AvatarIcon string
		AvatarImage               template.URL
	}{ogcard.FontFaces(), hue, chroma, c.Title, c.Icon, c.Code, name, string(unicode.ToUpper(initial)), c.AvatarIcon, template.URL(c.AvatarImage)}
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
	return ogcard.Meta{
		Base: true, Title: c.Full, Description: c.description(), URL: s.shareURL(slug),
		Image: s.shareURL(slug) + "/card.png?v=" + c.digest(), ImageAlt: c.Full,
	}.HTML()
}

// serveCard 处理 `GET /s/<slug>/card.png`：分享不存在或已撤销 → 404；If-None-Match 命中 → 304；
// 落盘的卡片或刚渲染好的 → 带 ETag 公开缓存 30 分钟；渲染不了 → 品牌图且 no-store。
func (s *Service) serveCard(w http.ResponseWriter, r *http.Request, slug string) {
	ctx := r.Context()
	sh, err := s.activeBySlug(ctx, slug)
	if errors.Is(err, ErrNotFound) {
		s.cards.Drop(slug)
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
	if err != nil {
		slog.Warn("分享卡片：读内容失败", "share", sh.ID, "err", err)
		ogcard.Serve(w, r, "", brandCard, false)
		return
	}
	digest := info.digest()
	if ogcard.NotModified(w, r, digest) {
		return
	}
	img, ok := s.cards.Get(ctx, slug, digest, info.html)
	if !ok {
		img = brandCard
	}
	ogcard.Serve(w, r, digest, img, ok)
}
