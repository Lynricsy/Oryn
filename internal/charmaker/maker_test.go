package charmaker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 画一只由椭圆拼成的小熊，每层都对得上；假的图片服务按提示词回对应的一层。

func rgb(r, g, b uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: 255} }

var (
	fur   = rgb(170, 120, 80)
	belly = rgb(235, 210, 180)
	ink   = rgb(40, 30, 30)
	white = rgb(250, 248, 246)
	hazel = rgb(120, 80, 30)
	mint  = rgb(120, 170, 140)
)

// 画布缩到一半，跑得快；下面的坐标按原大小写。
func canvas() *image.NRGBA { return image.NewNRGBA(image.Rect(0, 0, 768, 512)) }

func oval(im *image.NRGBA, cx, cy, rx, ry float64, c color.NRGBA) {
	cx, cy, rx, ry = cx/2, cy/2, rx/2, ry/2
	for y := max(int(cy-ry), 0); y < min(int(cy+ry)+1, im.Rect.Dy()); y++ {
		for x := max(int(cx-rx), 0); x < min(int(cx+rx)+1, im.Rect.Dx()); x++ {
			if d := math.Hypot((float64(x)-cx)/rx, (float64(y)-cy)/ry); d <= 1 {
				// 一点花纹，对齐才有东西可对
				k := uint8(0)
				if (x/9+y/7)%5 == 0 {
					k = 14
				}
				im.SetNRGBA(x, y, rgb(c.R-min(k, c.R), c.G-min(k, c.G), c.B-min(k, c.B)))
			}
		}
	}
}

// cutFlat 在桌沿处切平，和定稿一样。
func cutFlat(im *image.NRGBA) *image.NRGBA {
	return crop(crop(im, box{0, 0, 768, 450}), box{0, 0, 768, 512})
}

func bearLayer(n string, scarf color.NRGBA) *image.NRGBA {
	im := canvas()
	eyes := func(fn func(x float64)) { fn(640); fn(896) }
	mouth := func() { oval(im, 768, 610, 40, 10, ink) }
	switch n {
	case "face":
		oval(im, 768, 440, 300, 250, fur)
	case "ears":
		eyes(func(x float64) { oval(im, 768+(x-768)*1.75, 230, 100, 100, fur) })
	case "ribbon":
		oval(im, 768, 690, 190, 50, scarf)
	case "body":
		oval(im, 768, 900, 230, 330, belly)
	case "arms":
		oval(im, 540, 800, 70, 130, fur)
		oval(im, 996, 800, 70, 130, fur)
		return cutFlat(im)
	case "expr-rest":
		eyes(func(x float64) {
			oval(im, x, 330, 50, 8, ink)
			oval(im, x, 450, 62, 62, ink)
			oval(im, x, 456, 54, 54, white)
			oval(im, x, 456, 40, 44, hazel)
		})
		mouth()
	case "expr-closed", "expr-happy", "expr-sad":
		eyes(func(x float64) { oval(im, x, 330, 50, 8, ink); oval(im, x, 460, 60, 14, ink) })
		mouth()
	case "eyewhite":
		eyes(func(x float64) { oval(im, x, 450, 62, 62, ink); oval(im, x, 456, 54, 54, white) })
	case "iris":
		eyes(func(x float64) { oval(im, x, 456, 40, 44, hazel) })
	case "wave":
		oval(im, 1080, 700, 70, 150, fur)
	case "think":
		oval(im, 930, 720, 90, 130, fur)
	case "hold", "cover":
		oval(im, 640, 760, 130, 80, fur)
		oval(im, 896, 760, 130, 80, fur)
	case "small":
		im = image.NewNRGBA(image.Rect(0, 0, 512, 512))
		oval(im, 512, 512, 400, 400, fur)
	}
	return im
}

func bearBase() *image.NRGBA {
	im := canvas()
	for _, n := range []string{"body", "arms", "ribbon", "ears", "face", "expr-rest"} {
		l := bearLayer(n, mint)
		for i := 0; i < len(im.Pix); i += 4 {
			if l.Pix[i+3] > 0 {
				copy(im.Pix[i:i+4], l.Pix[i:i+4])
			}
		}
	}
	return cutFlat(im)
}

func bearSpec() Spec {
	return Spec{Name: "小熊", Arm: "short furry arm", Torso: "round furry torso", Parts: []Part{{ID: "ears", What: "two round ears"}, {ID: "ribbon", What: "a mint scarf"}}}
}

// layerOf 从提示词认出要的是哪一层。
func layerOf(prompt string) string {
	for _, k := range [][2]string{
		{"Original chibi character", "draft"}, {"app icon", "small"}, {"two round ears", "ears"}, {"scarf", "ribbon"}, {"bare head", "face"}, {"ONLY the torso", "body"},
		{"waving", "wave"}, {"touches the cheek", "think"}, {"hold a small plain cup", "hold"}, {"in front of the chin and mouth", "cover"},
		{"arms from the shoulders", "arms"}, {"closed eyes", "expr-closed"}, {"joyful", "expr-happy"}, {"about to cry", "expr-sad"}, {"WITHOUT irises", "eyewhite"}, {"the two irises", "iris"}, {"facial features", "expr-rest"},
	} {
		if strings.Contains(prompt, k[0]) {
			return k[1]
		}
	}
	return "?"
}

// studio 是假的图片服务。
type studio struct {
	mu    sync.Mutex
	calls map[string]int
	sent  map[string][]string // 每层收到过的提示词
	// spoil 按第几次改掉一层的图；返回 nil 表示照常。
	spoil func(layer string, nth int) *image.NRGBA
	fail  func(layer string, nth int) (status int, body string)
	pause map[string]chan struct{}
	scarf color.NRGBA
}

func (s *studio) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/images/edits" {
		http.NotFound(w, r)
		return
	}
	prompt := r.FormValue("prompt")
	n := layerOf(prompt)
	s.mu.Lock()
	s.calls[n]++
	s.sent[n] = append(s.sent[n], prompt)
	nth, wait, scarf := s.calls[n], s.pause[n], s.scarf
	s.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-r.Context().Done():
			return
		}
	}
	if s.fail != nil {
		if code, body := s.fail(n, nth); code != 0 {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
			return
		}
	}
	var im *image.NRGBA
	if s.spoil != nil {
		im = s.spoil(n, nth)
	}
	switch {
	case im != nil:
	case n == "draft":
		im = bearBase()
	case n == "body":
		// 画长的身体：缩小后的样子
		full := bearLayer(n, scarf)
		small := resize(full, int(math.Round(768*bodyZoom)), int(math.Round(512*bodyZoom)))
		x := (768 - small.Rect.Dx()) / 2
		im = crop(small, box{-x, 0, 768 - x, 512})
	default:
		im = bearLayer(n, scarf)
	}
	png, _ := encodePNG(im)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data":  []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(png)}},
		"usage": map[string]any{"input_tokens": 1730, "output_tokens": 1132, "input_tokens_details": map[string]any{"text_tokens": 194, "image_tokens": 1536}},
	})
}

const shotUSD = (194*5 + 1536*8 + 1132*30) / 1e6

type fixture struct {
	m       *Maker
	st      *store.Store
	chars   *characters.Service
	studio  *studio
	bot     db.Bot
	thread  string
	settled chan Job
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{now: time.UnixMilli(1_800_000_000_000), settled: make(chan Job, 8), studio: &studio{calls: map[string]int{}, sent: map[string][]string{}, pause: map[string]chan struct{}{}, scarf: mint}}
	dir := t.TempDir()
	var err error
	f.st, err = store.Open(context.Background(), filepath.Join(dir, "oryn.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.st.Close() })
	f.chars, err = characters.New(f.st, dir, nil)
	require.NoError(t, err)
	name := "小周"
	c, err := bots.New(bots.Config{}, f.st).Create(context.Background(), bots.CreateParams{Name: &name, CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	f.bot = c.Bot
	f.thread = "T-test"
	require.NoError(t, f.st.Q.CreateThread(context.Background(), db.CreateThreadParams{ID: f.thread, Kind: "assistant", Title: "小周", TitleSource: "auto", State: "idle", BotID: &f.bot.ID}))
	f.m, err = New(Config{
		Store: f.st, Characters: f.chars, DataDir: dir, Now: func() time.Time { return f.now },
		Model: func(context.Context) (Model, error) {
			return Model{Provider: "openai", ID: "gpt-image-2.6-sunburst", Forward: f.studio}, nil
		},
		Settled: func(j Job) { f.settled <- j },
	})
	require.NoError(t, err)
	t.Cleanup(func() { f.m.stop(); f.m.wg.Wait() })
	return f
}

func (f *fixture) draft(t *testing.T) Job {
	t.Helper()
	j, drafts, err := f.m.Draft(context.Background(), DraftParams{BotID: f.bot.ID, ThreadID: f.thread, Briefs: []Brief{{"戴围巾", "a bear with a scarf"}, {"戴帽子", "a bear with a hat"}}})
	require.NoError(t, err)
	require.Len(t, drafts, 2)
	require.Equal(t, Choosing, j.State)
	return j
}

func (f *fixture) wait(t *testing.T) Job {
	t.Helper()
	select {
	case j := <-f.settled:
		return j
	case <-time.After(6 * time.Minute): // 带竞态检查时一轮要近一分钟
		t.Fatal("没等到结果")
		return Job{}
	}
}

// spent 是用量页上「制作角色」的合计和行数。
func (f *fixture) spent(t *testing.T, stop string) (usd float64, rows int) {
	t.Helper()
	require.NoError(t, f.st.DB.QueryRow(`SELECT COALESCE(SUM(cost_usd), 0), COUNT(*) FROM usage_records WHERE purpose = 'character' AND stop_reason = ? AND thread_id = ? AND entry_seq < 0`, stop, f.thread).Scan(&usd, &rows))
	return usd, rows
}

// 从草稿做到收进角色库，再改一处：坏图层自己重画，花费和用量页一致，没改的图一张都不变，正用着旧版的 Bot 不会被悄悄换掉。
func TestMakeAndEdit(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.studio.spoil = func(n string, nth int) *image.NRGBA {
		switch {
		case n == "arms" && nth == 1:
			return canvas() // 空的
		case n == "ears" && nth == 1:
			return moved(bearLayer(n, mint), shift{0, 40, 1}) // 画偏了，自己挪回去，不重画
		case n == "wave" && nth == 1:
			im := canvas()
			oval(im, 1080, 700, 70, 150, rgb(240, 190, 170)) // 毛爪子画成了人手
			return im
		}
		return nil
	}
	j := f.draft(t)
	_, err := f.m.Make(ctx, j.ID, 3, bearSpec())
	require.ErrorContains(t, err, "no draft 3")
	_, err = f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	j = f.wait(t)
	require.Equal(t, Checking, j.State, j)
	assert.Equal(t, map[string]int{"arms": 2, "ears": 1, "wave": 2, "face": 1}, map[string]int{"arms": f.studio.calls["arms"], "ears": f.studio.calls["ears"], "wave": f.studio.calls["wave"], "face": f.studio.calls["face"]})
	assert.Contains(t, f.studio.sent["wave"][1], "The previous attempt changed the arm")

	sheet, err := f.m.Look(ctx, j.ID)
	require.NoError(t, err)
	_, err = decode(sheet)
	require.NoError(t, err)
	j, err = f.m.Finish(ctx, j.ID)
	require.NoError(t, err)
	assert.Equal(t, Done, j.State)
	first, err := f.chars.Get(ctx, *j.CharacterID)
	require.NoError(t, err)
	assert.Equal(t, "小熊", first.Pack.Name)
	assert.EqualValues(t, 20, j.Cost.Images, "2 张草稿、16 层、2 次重画")
	usd, rows := f.spent(t, "stop")
	assert.Equal(t, 20, rows)
	assert.InDelta(t, usd, j.Cost.USD, 1e-9)
	assert.InDelta(t, 20*shotUSD, usd, 1e-9)

	// 有 Bot 正用着它
	id := first.ID
	_, err = f.st.DB.Exec(`UPDATE bots SET avatar_character = ? WHERE id = ?`, id, f.bot.ID)
	require.NoError(t, err)
	before := f.studio.calls["face"]
	f.studio.scarf = rgb(170, 60, 50)
	e, err := f.m.Edit(ctx, EditParams{BotID: f.bot.ID, ThreadID: f.thread, CharacterID: id, Changes: []Change{{Layer: "ribbon", Change: "Recolour the scarf to brick red.", Now: "a brick red scarf"}}})
	require.NoError(t, err)
	assert.Equal(t, 2, e.Total, "围巾和小图标")
	e = f.wait(t)
	require.Equal(t, Checking, e.State, e)
	e, err = f.m.Finish(ctx, e.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 2, *e.Version)
	assert.Equal(t, before, f.studio.calls["face"])
	now, err := f.chars.Get(ctx, id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, now.Current, "主人点头之前还是旧版")
	all, err := f.chars.Versions(ctx, id)
	require.NoError(t, err)
	for p, q := range all[0].Pack.Parts {
		if p == "ribbon" {
			assert.NotEqual(t, all[1].Pack.Parts[p], q)
		} else {
			assert.Equal(t, all[1].Pack.Parts[p], q, p)
		}
	}
	assert.NotEqual(t, all[1].Pack.Avatar.Head, all[0].Pack.Avatar.Head, "头像跟着换")
	cost, err := f.st.Q.CharacterCost(ctx, id)
	require.NoError(t, err)
	usd, _ = f.spent(t, "stop")
	assert.InDelta(t, usd, cost.CostUsd, 1e-9)

	// 改的那层再重画时从原图改起，不在改过的上面再改一遍
	_, err = f.m.Edit(ctx, EditParams{BotID: f.bot.ID, ThreadID: f.thread, CharacterID: id, Changes: []Change{{Layer: "iris", Change: "Make them green."}}})
	require.NoError(t, err)
	assert.Equal(t, Checking, f.wait(t).State)
	assert.Contains(t, f.studio.sent["iris"][1], "Make them green.")
}

// 横向画偏的脸对齐后，不能再按原来的脸中心对照定稿，否则整只角色一侧都会被当成漏底。
func TestAlignedFaceNeedsNoRedraw(t *testing.T) {
	f := newFixture(t)
	f.studio.spoil = func(n string, _ int) *image.NRGBA {
		if n == "face" {
			return moved(bearLayer(n, mint), shift{30, 0, 1})
		}
		return nil
	}
	j := f.draft(t)
	_, err := f.m.Make(t.Context(), j.ID, 1, bearSpec())
	require.NoError(t, err)
	j = f.wait(t)
	require.Equal(t, Checking, j.State, j.Problems)
	assert.Equal(t, 1, f.studio.calls["face"])
}

// 耳尖比定稿略低不是漏底；同样薄的内缝和贯穿脖子的缺口仍要拦住。
func TestHoleDistinguishesOutlineFromGap(t *testing.T) {
	// 定稿和合成图一像素对一像素，顶边在 y=10。
	f := frame{k: 1.0 / scale, cx: centerX * scale, desk: (deskY + headroom) * scale}
	base := image.NewNRGBA(image.Rect(0, 0, 340*scale, (deskY+headroom)*scale))
	for y := (10 + headroom) * scale; y < base.Rect.Dy(); y++ {
		for x := 120 * scale; x < 220*scale; x++ {
			base.SetNRGBA(x, y, fur)
		}
	}
	im := clone(base)
	erase := func(x0, x1, top, bottom int) {
		for y := (top + headroom) * scale; y < (bottom+headroom)*scale; y++ {
			clear(im.Pix[y*im.Stride+x0*scale*4 : y*im.Stride+x1*scale*4])
		}
	}
	erase(120, 155, 10, 13)
	_, ok := hole(im, base, f)
	require.False(t, ok, "轮廓内缩")
	erase(170, 200, 12, 13)
	_, ok = hole(im, base, f)
	require.True(t, ok, "与外沿隔着实心像素的细缝")
	erase(120, 220, 130, 136)
	at, ok := hole(im, base, f)
	require.True(t, ok)
	assert.InDelta(t, 133, at[1], 1, "头身断开")
}

// 重画两次还不行就停下来问主人：说就这样，没画好的姿势不要、别的照样做完；身体脱开、手够不到脸这些装好后才看得出的也算。
func TestStuckThenAccept(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.studio.spoil = func(n string, _ int) *image.NRGBA {
		if n == "think" {
			im := canvas()
			oval(im, 1100, 800, 90, 130, fur) // 手离脸很远
			return im
		}
		return nil
	}
	j := f.draft(t)
	_, err := f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	j = f.wait(t)
	require.Equal(t, Stuck, j.State, j)
	assert.Equal(t, []Problem{{"think", "the hand does not reach the face"}}, j.Problems)
	assert.Equal(t, 3, f.studio.calls["think"])
	_, err = f.m.Finish(ctx, j.ID)
	require.ErrorContains(t, err, "stuck", "没问过主人不能直接收")
	_, err = f.m.Accept(ctx, j.ID)
	require.NoError(t, err)
	require.Equal(t, Checking, f.wait(t).State)
	j, err = f.m.Finish(ctx, j.ID)
	require.NoError(t, err)
	c, err := f.chars.Get(ctx, *j.CharacterID)
	require.NoError(t, err)
	assert.NotContains(t, c.Pack.Parts, "armR:think")
	assert.Contains(t, c.Pack.Parts, "armR:wave")
}

// 服务出错会再试，拒绝画、没拿到结果各记各的；取消后不再画，已花的照记。
func TestTroubleAndCancel(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.studio.fail = func(n string, _ int) (int, string) {
		if n == "draft" {
			return 400, `{"error":{"code":"moderation_blocked","message":"rejected"}}`
		}
		return 0, ""
	}
	_, _, err := f.m.Draft(ctx, DraftParams{BotID: f.bot.ID, ThreadID: f.thread, Briefs: []Brief{{"某某", "that famous character"}}})
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, CodeRefused, e.Code)
	_, rows := f.spent(t, "error")
	assert.Equal(t, 1, rows, "拒绝了不重试")

	f.studio.fail = nil
	j := f.draft(t)
	f.studio.pause["face"] = make(chan struct{})
	_, err = f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		f.studio.mu.Lock()
		defer f.studio.mu.Unlock()
		return f.studio.calls["face"] == 1
	}, time.Minute, 5*time.Millisecond)
	j, err = f.m.Cancel(ctx, j.ID)
	require.NoError(t, err)
	assert.Equal(t, Cancelled, j.State)
	f.m.wg.Wait()
	j, err = f.m.Get(ctx, j.ID)
	require.NoError(t, err)
	assert.Equal(t, Cancelled, j.State)
	usd, _ := f.spent(t, "stop")
	assert.InDelta(t, usd, j.Cost.USD, 1e-9)
	_, rows = f.spent(t, "unknown")
	assert.EqualValues(t, rows, j.Cost.Unknown)
	assert.Positive(t, rows, "停的时候已经发出去的不知道收没收费")
}

// 重启后接着做：画好的不重画，发出去没等到结果的记成不知道收没收费。
func TestResume(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	j := f.draft(t)
	f.studio.pause["iris"] = make(chan struct{})
	_, err := f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	require.Eventually(t, func() bool { now, err := f.m.Get(ctx, j.ID); return err == nil && now.Done == 11 }, 2*time.Minute, 5*time.Millisecond)
	f.m.stop() // 进程没了：结果没等到
	f.m.wg.Wait()
	_, before := f.spent(t, "unknown")
	delete(f.studio.pause, "iris")
	m, err := New(f.m.cfg)
	require.NoError(t, err)
	// 真的断电时来不及记
	_, err = m.change(ctx, j.ID, func(_ *db.CharacterJob, b *body) error { b.Layers["iris"].Sent = true; return nil })
	require.NoError(t, err)
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { m.Run(run); close(done) }()
	require.Equal(t, Checking, f.wait(t).State)
	stop()
	<-done
	assert.Equal(t, 1, f.studio.calls["face"])
	assert.Equal(t, 2, f.studio.calls["iris"])
	_, rows := f.spent(t, "unknown")
	assert.Equal(t, before+1, rows)
}

// 真做小熊猫时切坏过的几处：上眼皮的褶不算眉毛，不然闭上眼它还留着；眉梢和睫毛一样高时整条归眉毛；「眼白」那层带出的一截眉毛不算睫毛；眉毛本来就长在脸上时换表情不再画一道。
func TestBrowsAndLashes(t *testing.T) {
	bearWith := func(n string, extra func(im *image.NRGBA)) map[string]*image.NRGBA {
		layers, spec := map[string]*image.NRGBA{}, bearSpec()
		for _, l := range spec.Layers() {
			layers[l] = bearLayer(l, mint)
		}
		extra(layers[n])
		return layers
	}
	build := func(layers map[string]*image.NRGBA) *built {
		b, err := assemble(bearSpec(), bearBase(), layers)
		require.NoError(t, err)
		return b
	}
	height := func(b *built, id string) float64 { return b.parts[id]["box"].([]float64)[3] }
	plain := build(bearWith("face", func(*image.NRGBA) {}))
	assert.True(t, plain.has("brow0:sad"))

	low := build(bearWith("expr-sad", func(im *image.NRGBA) {
		for i := range 10 { // 左边那条眉的外侧垂到眼睛上沿以下
			oval(im, 560-float64(i)*2, 336+float64(i)*9, 14, 12, ink)
		}
	}))
	assert.Equal(t, height(plain, "eye0:sad"), height(low, "eye0:sad"), "眼睛里没有眉毛的边角")
	assert.Greater(t, height(low, "brow0:sad"), 3*height(plain, "brow0:sad"))

	stray := build(bearWith("eyewhite", func(im *image.NRGBA) { oval(im, 640, 350, 14, 6, ink) }))
	assert.Equal(t, height(plain, "eye0:lash"), height(stray, "eye0:lash"))

	crease := build(bearWith("expr-rest", func(im *image.NRGBA) { oval(im, 640, 356, 36, 2, ink) }))
	assert.Equal(t, height(plain, "brow0"), height(crease, "brow0"))

	marked := build(bearWith("face", func(im *image.NRGBA) { oval(im, 640, 330, 50, 8, ink) }))
	assert.True(t, marked.has("brow0"))
	assert.False(t, marked.has("brow0:sad"))
	assert.True(t, marked.has("brow1:sad"))
}

// 张大的嘴高过下眼睑时整块归嘴，不留一截在笑眼里；和眼睛画得连在一起、分不开的要报出来。
func TestTallMouthStaysWhole(t *testing.T) {
	build := func(extra func(im *image.NRGBA)) *built {
		layers, spec := map[string]*image.NRGBA{}, bearSpec()
		for _, l := range spec.Layers() {
			layers[l] = bearLayer(l, mint)
		}
		extra(layers["expr-happy"])
		b, err := assemble(spec, bearBase(), layers)
		require.NoError(t, err)
		return b
	}
	complaints := func(b *built) []string {
		found, err := checkBuilt(b, bearBase())
		require.NoError(t, err)
		var names []string
		for _, p := range found {
			names = append(names, p.Layer)
		}
		return names
	}
	size := func(b *built, id string) []float64 { return b.parts[id]["box"].([]float64)[2:] }
	plain := build(func(*image.NRGBA) {})
	assert.NotContains(t, complaints(plain), "expr-happy")

	tall := build(func(im *image.NRGBA) { oval(im, 768, 560, 50, 80, ink) })
	assert.Equal(t, size(plain, "eye0:happy"), size(tall, "eye0:happy"))
	assert.Equal(t, size(plain, "eye1:happy"), size(tall, "eye1:happy"))
	// 画布是坐标的一半大；部件上下各多留 6 像素
	assert.InDelta(t, (160/2+12)*tall.frame.k, size(tall, "mouth:open")[1], 1.5, "嘴的上沿没有切掉")
	assert.NotContains(t, complaints(tall), "expr-happy")

	joined := build(func(im *image.NRGBA) { oval(im, 768, 560, 50, 80, ink); oval(im, 710, 480, 40, 12, ink) })
	assert.Contains(t, complaints(joined), "expr-happy")
}

// Bot 自己要求重画也算次数：一层画满三次就停下等主人决定，不再出图；主人说再试才重新计数。
func TestRedoStopsAtLimit(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	j := f.draft(t)
	_, err := f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	require.Equal(t, Checking, f.wait(t).State)
	note := []Note{{"ears", "a dark speck on the left ear"}}
	for range 2 {
		_, err = f.m.Redo(ctx, j.ID, note)
		require.NoError(t, err)
		require.Equal(t, Checking, f.wait(t).State)
	}
	require.Equal(t, 3, f.studio.calls["ears"])
	j, err = f.m.Redo(ctx, j.ID, note)
	require.NoError(t, err)
	assert.Equal(t, Stuck, j.State)
	assert.Equal(t, "ears", j.Problems[0].Layer)
	assert.Equal(t, 3, f.studio.calls["ears"])
	_, err = f.m.Redo(ctx, j.ID, nil)
	require.NoError(t, err)
	require.Equal(t, Checking, f.wait(t).State)
	assert.Equal(t, 4, f.studio.calls["ears"])
}

// 同一次制作里两层画出来一模一样、同时存盘：都要存成，不留临时文件；已经有同一张时再存也算成。
func TestPutSamePicture(t *testing.T) {
	m := &Maker{dir: t.TempDir()}
	data := bytes.Repeat([]byte("same picture"), 4096)
	for range 50 {
		start := make(chan struct{})
		errs := make([]error, 8)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() {
				<-start
				_, errs[i] = m.put("job", data)
			})
		}
		close(start)
		wg.Wait()
		require.NoError(t, errors.Join(errs...))
	}
	name, err := m.put("job", data)
	require.NoError(t, err)
	got, err := m.read("job", name)
	require.NoError(t, err)
	assert.Equal(t, data, got)
	left, err := os.ReadDir(filepath.Join(m.dir, "job"))
	require.NoError(t, err)
	assert.Len(t, left, 1)
}

// 主人在上一轮刚写好结果、还没退出的一瞬间回话：活要接着做，不能一直停在制作中。
func TestAnswerBeforeRunExits(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.studio.spoil = func(n string, _ int) *image.NRGBA {
		if n == "think" {
			im := canvas()
			oval(im, 1100, 800, 90, 130, fur)
			return im
		}
		return nil
	}
	settled := f.m.cfg.Settled
	f.m.cfg.Settled = func(j Job) {
		if j.State == Stuck {
			_, err := f.m.Accept(ctx, j.ID)
			assert.NoError(t, err)
			return
		}
		settled(j)
	}
	_, err := f.m.Make(ctx, f.draft(t).ID, 1, bearSpec())
	require.NoError(t, err)
	require.Equal(t, Checking, f.wait(t).State)
}

// 做到一半出了没法重画的错（图片服务用不了了）：活要记成失败并告诉 Bot，不能停在制作中。
func TestWorkErrorFails(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	j := f.draft(t)
	model, asked := f.m.cfg.Model, 0
	f.m.cfg.Model = func(ctx context.Context) (Model, error) {
		if asked++; asked > 1 { // 开工前查的那次还好好的
			return Model{}, errors.New("no picture model")
		}
		return model(ctx)
	}
	_, err := f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	j = f.wait(t)
	assert.Equal(t, Failed, j.State)
	assert.Contains(t, j.Error, "no picture model")
	got, err := f.m.Get(ctx, j.ID)
	require.NoError(t, err)
	assert.Equal(t, Failed, got.State)
}

// 制作中的卡片取选中的那张草稿：裁掉四周空白的小图；没选之前、做完清掉之后没有。
func TestPicture(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	j := f.draft(t)
	assert.Empty(t, j.Picture)
	_, err := f.m.Picture(ctx, j.ID)
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, CodeNotFound, e.Code)
	j, err = f.m.Make(ctx, j.ID, 1, bearSpec())
	require.NoError(t, err)
	assert.NotEmpty(t, j.Picture)
	data, err := f.m.Picture(ctx, j.ID)
	require.NoError(t, err)
	im, err := decode(data)
	require.NoError(t, err)
	assert.LessOrEqual(t, im.Rect.Dy(), 480)
	assert.Greater(t, solid(im, 40).bounds(0).h(), im.Rect.Dy()*9/10)
	require.Equal(t, Checking, f.wait(t).State)
}
