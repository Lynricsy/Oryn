package share_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts/render"
	"github.com/Lynricsy/Oryn/internal/share"
)

// fakeCards 是卡片渲染器的桩：记下调用次数与收到的作业；gate 非 nil 时在 entered 发信号后等 gate 放行；err 非 nil 时失败。
type fakeCards struct {
	calls   atomic.Int32
	mu      sync.Mutex
	jobs    []render.Job
	err     error
	entered chan struct{}
	gate    chan struct{}
}

func (f *fakeCards) Run(ctx context.Context, j render.Job) ([]byte, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.jobs = append(f.jobs, j)
	err := f.err
	f.mu.Unlock()
	if f.gate != nil {
		f.entered <- struct{}{}
		<-f.gate
	}
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, j.Width, j.Height))); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// spaHTML 是带 <head> 的 SPA 桩（同 index.html 的结构），带一个 ETag 以检查注入后会被去掉。
func spaHTML() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", `"index"`)
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusTeapot) // 条件请求与 Range 应当在交给 SPA 之前去掉
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="UTF-8" /><title>Oryn</title></head><body>` + r.URL.Path + `</body></html>`))
	})
}

func decodeCard(t *testing.T, b []byte) image.Config {
	t.Helper()
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	require.NoError(t, err)
	return cfg
}

// M52 S5.1：/s/<slug> 的 HTML 在 </head> 前注入 og / twitter meta（标题、身份名转义，不含对话正文），SPA 的 ETag 去掉、
// 仍是 no-store + noindex；条件请求与 Range 不交给 SPA。
func TestPagePreviewMeta(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, `🔧 LOGIN: Fix <script>"&'`, nil)
	e.add(tid, "s1.jsonl", "u1", "", "message", msg("user", "secret body text"))
	e.leaf(tid, "u1")
	e.agentIdentity(`Fox & "Co"`)
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)
	h := e.svc.PageHandler(spaHTML())

	rec := do(t, h, http.MethodGet, "/s/"+sh.Slug, "If-None-Match", `"index"`, "Range", "bytes=0-99")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `<meta property="og:title" content="🔧 LOGIN: Fix &lt;script&gt;&#34;&amp;&#39;">`)
	assert.Contains(t, body, `<meta property="og:description" content="A conversation with Fox &amp; &#34;Co&#34;, shared from Oryn.">`)
	assert.Contains(t, body, `<meta property="og:url" content="https://oryn.example.com/s/`+sh.Slug+`">`)
	assert.Contains(t, body, `<meta property="og:site_name" content="Oryn">`)
	assert.Contains(t, body, `<title>🔧 LOGIN: Fix &lt;script&gt;&#34;&amp;&#39; · Oryn</title>`, "只读 <title> 的抓取方也看到分享标题")
	assert.NotContains(t, body, "<title>Oryn</title>")
	assert.Contains(t, body, `<meta name="twitter:card" content="summary_large_image">`)
	assert.Regexp(t, `<meta property="og:image" content="https://oryn\.example\.com/s/`+sh.Slug+`/card\.png\?v=[0-9a-f]{32}">`, body)
	assert.NotContains(t, body, "<script>")
	assert.NotContains(t, body, "secret body text")
	assert.Less(t, strings.Index(body, "og:title"), strings.Index(body, "</head>"), "meta 在 </head> 之前")
	assert.Contains(t, body, "<body>/</body>", "交给 SPA 时路径改成 /")
	assert.Empty(t, rec.Header().Get("ETag"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", rec.Header().Get("X-Robots-Tag"))
	assert.Equal(t, "default-src 'self'", rec.Header().Get("Content-Security-Policy"))

	head := do(t, h, http.MethodHead, "/s/"+sh.Slug)
	assert.Equal(t, http.StatusOK, head.Code)
	assert.Empty(t, head.Body.String())
}

// M52 S5.1：card.png 渲染一次并落盘，带 ETag 公开缓存 30 分钟，If-None-Match 回 304；标题改了换新摘要、旧文件删掉；
// 撤销后 404 且落盘的卡片删掉。
func TestCardRenderedOnceAndCached(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "🔧 LOGIN: Fix the build", nil)
	e.agentIdentity("Fox")
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET color = 'teal' WHERE id = ?`, tid)
	require.NoError(t, err)
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)
	r := &fakeCards{}
	dir := filepath.Join(e.dir, "share-cards")
	require.NoError(t, e.svc.UseCards(e.ctx, r, dir))
	h := e.svc.PageHandler(spaHTML())
	card := "/s/" + sh.Slug + "/card.png"

	first := do(t, h, http.MethodGet, card)
	require.Equal(t, http.StatusOK, first.Code)
	assert.Equal(t, "image/png", first.Header().Get("Content-Type"))
	assert.Equal(t, "public, max-age=1800", first.Header().Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", first.Header().Get("X-Robots-Tag"))
	etag := first.Header().Get("ETag")
	require.Regexp(t, `^"[0-9a-f]{32}"$`, etag)
	cfg := decodeCard(t, first.Body.Bytes())
	assert.Equal(t, [2]int{1200, 630}, [2]int{cfg.Width, cfg.Height})
	require.Len(t, r.jobs, 1)
	job := r.jobs[0]
	assert.Equal(t, [2]int{1200, 630}, [2]int{job.Width, job.Height})
	assert.Empty(t, job.ArtifactID)
	assert.Contains(t, string(job.HTML), "Fix the build")
	assert.Contains(t, string(job.HTML), "LOGIN")
	assert.Contains(t, string(job.HTML), "--h:190", "线程色进卡片")
	assert.Contains(t, string(job.HTML), `<img src="data:image/png;base64,AGENT-Fox"`, "agent 头像以 data: 图片内联")
	assert.Contains(t, string(job.HTML), `<div class="name">Fox</div>`)
	assert.NotContains(t, string(job.HTML), "http://", "模板不加载外部资源")

	page := do(t, h, http.MethodGet, "/s/"+sh.Slug).Body.String()
	assert.Contains(t, page, "/card.png?v="+etag[1:len(etag)-1], "meta 里的图片地址带同一个摘要")

	again := do(t, h, http.MethodGet, card)
	assert.Equal(t, http.StatusOK, again.Code)
	assert.Equal(t, etag, again.Header().Get("ETag"))
	assert.Equal(t, first.Body.Bytes(), again.Body.Bytes())
	assert.EqualValues(t, 1, r.calls.Load(), "落盘的卡片不再渲染")

	nm := do(t, h, http.MethodGet, card, "If-None-Match", etag)
	assert.Equal(t, http.StatusNotModified, nm.Code)
	assert.Equal(t, etag, nm.Header().Get("ETag"))
	assert.Empty(t, nm.Body.Bytes())
	headRec := do(t, h, http.MethodHead, card)
	assert.Equal(t, http.StatusOK, headRec.Code)
	assert.Empty(t, headRec.Body.Bytes())

	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET title = 'Renamed' WHERE id = ?`, tid)
	require.NoError(t, err)
	renamed := do(t, h, http.MethodGet, card)
	require.Equal(t, http.StatusOK, renamed.Code)
	assert.NotEqual(t, etag, renamed.Header().Get("ETag"))
	assert.EqualValues(t, 2, r.calls.Load())
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, files, 1, "旧摘要的卡片删掉")

	require.NoError(t, e.svc.Revoke(e.ctx, sh.ID))
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, card).Code)
	files, err = os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, files, "撤销后落盘的卡片删掉")
	assert.Equal(t, http.StatusNotFound, do(t, h, http.MethodGet, "/s/"+sh.Slug+"/card.png/x").Code)
}

// M52 S5.1：渲染器失败、没装配或正忙时回品牌图并 no-store、不带 ETag；并发请求只渲染一次。
func TestCardFallback(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "Fix the build", nil)
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeSnapshot})
	require.NoError(t, err)
	card := "/s/" + sh.Slug + "/card.png"
	brand := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		body := rec.Body.Bytes()
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		assert.Empty(t, rec.Header().Get("ETag"))
		cfg := decodeCard(t, body)
		assert.Equal(t, [2]int{1200, 630}, [2]int{cfg.Width, cfg.Height})
	}

	// 没装配渲染器
	h := e.svc.PageHandler(spaHTML())
	rec := do(t, h, http.MethodGet, card)
	require.Equal(t, http.StatusOK, rec.Code)
	brand(rec)

	// 渲染失败：回品牌图，不落盘，下次照样重试
	failing := &fakeCards{err: errors.New("渲染不可用")}
	require.NoError(t, e.svc.UseCards(e.ctx, failing, filepath.Join(e.dir, "cards-fail")))
	rec = do(t, h, http.MethodGet, card)
	require.Equal(t, http.StatusOK, rec.Code)
	brand(rec)
	do(t, h, http.MethodGet, card)
	assert.EqualValues(t, 2, failing.calls.Load())

	// 正忙：第一个请求卡在渲染里时，第二个立即回品牌图；放行后第一个拿到卡片，只渲染了一次
	slow := &fakeCards{entered: make(chan struct{}), gate: make(chan struct{})}
	require.NoError(t, e.svc.UseCards(e.ctx, slow, filepath.Join(e.dir, "cards-slow")))
	done := make(chan *http.Response, 1)
	go func() {
		r := do(t, h, http.MethodGet, card)
		done <- r.Result()
	}()
	<-slow.entered
	busy := do(t, h, http.MethodGet, card)
	require.Equal(t, http.StatusOK, busy.Code)
	brand(busy)
	close(slow.gate)
	res := <-done
	assert.Equal(t, "public, max-age=1800", res.Header.Get("Cache-Control"))
	assert.NotEmpty(t, res.Header.Get("ETag"))
	assert.EqualValues(t, 1, slow.calls.Load())
}

// M52 S5.1：装配时删掉不再对应活跃分享的旧卡片（撤销、线程删除后留下的）与没有 slug 的残留文件。
func TestUseCardsPrunes(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "T", nil)
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)
	dir := filepath.Join(e.dir, "share-cards")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	keep := filepath.Join(dir, sh.Slug+"-0123.png")
	for _, f := range []string{keep, filepath.Join(dir, "00000000000000000000000000000000-0123.png"), filepath.Join(dir, ".card-123")} {
		require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
	}
	require.NoError(t, e.svc.UseCards(e.ctx, &fakeCards{}, dir))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, filepath.Base(keep), files[0].Name())
}

// 卡片的身份同分享页回合头：对话里用到且设了头像的 role 优先（名字取显示名），不再回落成 Oryn。
func TestCardUsesRoleFace(t *testing.T) {
	e := newEnv(t)
	e.roleThread()
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeSnapshot})
	require.NoError(t, err)
	r := &fakeCards{}
	require.NoError(t, e.svc.UseCards(e.ctx, r, filepath.Join(e.dir, "share-cards")))
	h := e.svc.PageHandler(spaHTML())

	require.Equal(t, http.StatusOK, do(t, h, http.MethodGet, "/s/"+sh.Slug+"/card.png").Code)
	require.Len(t, r.jobs, 1)
	page := string(r.jobs[0].HTML)
	assert.Contains(t, page, `<div class="name">Mare the Swift</div>`)
	assert.Contains(t, page, `<img src="`+avatarOf("Mare")+`v1"`)
	assert.Contains(t, do(t, h, http.MethodGet, "/s/"+sh.Slug).Body.String(), "A conversation with Mare the Swift, shared from Oryn.")
}
