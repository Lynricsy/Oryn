package artifacts

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 发布页补上页面自己没有的 <title>、图标与 og meta：查看器页（没有 <title>）的链接预览显示 artifact 标题与 Oryn 图标，
// 而不是一串主机名；页面自己写了的一律不覆盖。
func TestPublicPreviewHead(t *testing.T) {
	pe := newPubEnv(t, "localhost")
	ctx := context.Background()
	doc, err := pe.s.Create(ctx, CreateParams{Title: `季度 "报告" <草稿>`, Type: TypeDocument, Files: []FileChange{put("document.md", "# 标题\n")}})
	require.NoError(t, err)
	p, err := pe.s.Publish(ctx, doc.ID, PublishParams{Access: AccessPublic})
	require.NoError(t, err)
	self := "http://p-" + p.Slug + ".localhost:7600/"

	body := pubReq(pe, p.Slug, "GET", "/", nil).Body.String()
	assert.Contains(t, body, `<title>季度 &#34;报告&#34; &lt;草稿&gt;</title>`)
	assert.Contains(t, body, `<link rel="icon" type="image/svg+xml" href="`+self+`_oryn/icon.svg">`)
	assert.Contains(t, body, `<link rel="apple-touch-icon" href="`+self+`_oryn/icon.png">`)
	assert.Contains(t, body, `<meta property="og:title" content="季度 &#34;报告&#34; &lt;草稿&gt;">`)
	assert.Contains(t, body, `<meta property="og:site_name" content="Oryn">`)
	assert.Contains(t, body, `<meta property="og:description" content="Document published with Oryn.">`)
	assert.Regexp(t, `<meta property="og:image" content="`+regexp.QuoteMeta(self)+`_oryn/card\.png\?v=[0-9a-f]{32}">`, body)
	assert.Contains(t, body, `<meta name="twitter:card" content="summary_large_image">`)
	assert.Less(t, strings.Index(body, "og:title"), strings.Index(body, `id="oryn-viewer"`), "在查看器内容之前")

	own := `<!doctype html><html><head><title>Mine</title><link rel="shortcut icon" href="f.png">` +
		`<meta property="og:image" content="https://example.com/x.png"><meta name="twitter:card" content="summary">` +
		`<meta name="description" content="mine"></head><body><h1>hi</h1></body></html>`
	a := mkPage(t, pe.env, put("index.html", own))
	p2, err := pe.s.Publish(ctx, a.ID, PublishParams{Access: AccessPublic})
	require.NoError(t, err)
	body = pubReq(pe, p2.Slug, "GET", "/", nil).Body.String()
	assert.Equal(t, 1, strings.Count(body, "<title>"), "页面自己的 <title> 不重复")
	assert.NotContains(t, body, "_oryn/icon", "页面自己的图标不覆盖")
	assert.NotContains(t, body, "_oryn/card.png", "页面自己的 og:image 不覆盖")
	assert.NotContains(t, body, "summary_large_image")
	assert.NotContains(t, body, "og:description")
	assert.Contains(t, body, `<meta property="og:title" content="周报">`, "没写的 og:title 照样补")
}

// 图标与卡片在访问门之前：访问码发布的链接预览拿得到 Oryn 图标与品牌图，但拿不到标题与内容。
func TestPublicPreviewGate(t *testing.T) {
	pe := newPubEnv(t, "localhost")
	_, p := pe.publish(t, AccessCode)

	gate := pubReq(pe, p.Slug, "GET", "/", nil)
	require.Equal(t, http.StatusOK, gate.Code)
	body := gate.Body.String()
	assert.Contains(t, body, `<meta property="og:title" content="Protected page · Oryn">`)
	assert.Contains(t, body, `_oryn/icon.png">`)
	assert.NotContains(t, body, "周报", "访问码页不透露标题")
	assert.Contains(t, gate.Header().Get("Content-Security-Policy"), "img-src 'self'")

	icon := pubReq(pe, p.Slug, "GET", "/_oryn/icon.png", nil)
	require.Equal(t, http.StatusOK, icon.Code)
	assert.Equal(t, "image/png", icon.Header().Get("Content-Type"))
	assert.Equal(t, "TOUCH", icon.Body.String())
	assert.Equal(t, "public, max-age=86400", icon.Header().Get("Cache-Control"))
	svg := pubReq(pe, p.Slug, "GET", "/_oryn/icon.svg", nil)
	assert.Equal(t, "image/svg+xml", svg.Header().Get("Content-Type"))

	card := pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil)
	require.Equal(t, http.StatusOK, card.Code)
	assert.Equal(t, brandCard, card.Body.Bytes(), "非公开发布只给品牌图")
	assert.Equal(t, "no-store", card.Header().Get("Cache-Control"))
	assert.Equal(t, http.StatusMethodNotAllowed, pubReq(pe, p.Slug, "POST", "/_oryn/card.png", nil).Code)
}

// 只发布 v2、只有 v1 有缩略图时，卡片不嵌入 v1 的图（v1 从未发布，可能含已删掉的内容）；v2 的图出来后才嵌入。
func TestPublicPreviewCardNoOlderThumb(t *testing.T) {
	pe := newPubEnv(t, "localhost")
	ctx := context.Background()
	r := &fakeRenderer{}
	withRenderer(pe.env, r)
	pe.s.useCards(ctx, r)
	a := mkPage(t, pe.env, put("index.html", "<p>secret v1</p>"))
	require.NoError(t, pe.s.ensureThumb(ctx, a.ID, 1))
	_, err := pe.s.Write(ctx, WriteParams{ID: a.ID, BaseVersion: 1, Files: []FileChange{put("index.html", "<p>v2</p>")}})
	require.NoError(t, err)
	p, err := pe.s.Publish(ctx, a.ID, PublishParams{Access: AccessPublic})
	require.NoError(t, err)
	require.Equal(t, 2, p.Version)

	require.Equal(t, http.StatusOK, pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil).Code)
	assert.NotContains(t, string(r.lastJob().HTML), "data:image/jpeg", "不嵌入未发布版本的缩略图")

	require.NoError(t, pe.s.ensureThumb(ctx, a.ID, 2))
	require.Equal(t, http.StatusOK, pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil).Code)
	assert.Contains(t, string(r.lastJob().HTML), "data:image/jpeg", "发布版本有图后嵌入")
}

// 公开发布的卡片：画上标题、类型与发布版本的缩略图，渲染一次并落盘、ETag 与 304；缩略图出来后摘要变、重渲染；
// 取消发布后 404 并删掉落盘的卡片。
func TestPublicPreviewCard(t *testing.T) {
	pe := newPubEnv(t, "localhost")
	ctx := context.Background()
	r := &fakeRenderer{}
	withRenderer(pe.env, r)
	pe.s.useCards(ctx, r)
	a, p := pe.publish(t, AccessPublic)
	dir := filepath.Join(pe.s.cfg.DataDir, "artifacts", "cards")

	first := pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil)
	require.Equal(t, http.StatusOK, first.Code)
	assert.Equal(t, "public, max-age=1800", first.Header().Get("Cache-Control"))
	etag := first.Header().Get("ETag")
	require.Regexp(t, `^"[0-9a-f]{32}"$`, etag)
	job := r.lastJob()
	assert.Equal(t, [2]int{1200, 630}, [2]int{job.Width, job.Height})
	assert.Contains(t, string(job.HTML), "周报")
	assert.Contains(t, string(job.HTML), "Web page")
	assert.Contains(t, string(job.HTML), `font-family:"Oryn Wordmark"`)
	assert.NotContains(t, string(job.HTML), "data:image/jpeg", "还没有缩略图")
	page := pubReq(pe, p.Slug, "GET", "/", nil).Body.String()
	assert.Contains(t, page, "_oryn/card.png?v="+strings.Trim(etag, `"`), "meta 里的图片地址带同一个摘要")

	runs := r.runs.Load()
	again := pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil)
	assert.Equal(t, first.Body.Bytes(), again.Body.Bytes())
	assert.Equal(t, runs, r.runs.Load(), "落盘的卡片不再渲染")
	nm := doRaw(pe.mw, hostReq{host: "p-" + p.Slug + ".localhost:7600", path: "/_oryn/card.png", header: map[string]string{"If-None-Match": etag}})
	assert.Equal(t, http.StatusNotModified, nm.Code)
	assert.Empty(t, nm.Body.Bytes())

	require.NoError(t, pe.s.ensureThumb(ctx, a.ID, p.Version))
	withThumb := pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil)
	require.Equal(t, http.StatusOK, withThumb.Code)
	assert.NotEqual(t, etag, withThumb.Header().Get("ETag"), "缩略图出来后换摘要")
	assert.Contains(t, string(r.lastJob().HTML), `<img class="shot" src="data:image/jpeg;base64,`)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, files, 1, "旧摘要的卡片删掉")

	require.NoError(t, pe.s.Unpublish(ctx, a.ID))
	assert.Equal(t, http.StatusNotFound, pubReq(pe, p.Slug, "GET", "/_oryn/card.png", nil).Code)
	files, err = os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, files, "取消发布后落盘的卡片删掉")
}
