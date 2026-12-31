package characters

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func pngOf(t *testing.T, side int, shade uint8) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, side, side))
	im.Set(side/2, side/2, color.NRGBA{R: shade, A: 255})
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, im))
	return b.Bytes()
}

// 图层和头像给了同一张图也能存。
func TestSharedImage(t *testing.T) {
	f := newFixture(t)
	im := pngOf(t, 8, 1)
	_, err := f.svc.Create(context.Background(), packOf(t, nil), map[string][]byte{"layer": im, "head": im}, nil)
	require.NoError(t, err)
}

// eared 是耳朵伸到左上角的头像：裁成圆形会被切掉。
func eared(t *testing.T) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for i := range 400 {
		im.Set(i%20, i/20, color.NRGBA{A: 255})
	}
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, im))
	return b.Bytes()
}

// packOf 是只有必要部件的角色包；edit 在序列化前改它。
func packOf(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	parts := map[string]any{}
	for _, id := range needed {
		parts[id] = map[string]any{"box": []int{100, 100, 20, 20}, "img": "layer"}
	}
	for _, id := range []string{"armL:rest", "armR:rest"} {
		parts[id] = map[string]any{"box": []int{100, 100, 20, 20}, "svg": `<path d="M0 0Z" fill="url(#g)"/>`, "pivot": []int{1, 1}, "tip": []int{2, 2}}
	}
	m := map[string]any{
		"v": 2, "name": "水獭",
		"rig": map[string]any{
			"neck": []int{170, 140}, "face": []int{170, 100}, "mouth": []int{170, 120},
			"eyes": [][]int{{150, 110}, {190, 110}}, "brows": [][]int{{150, 80}, {190, 80}},
		},
		"order": append([]string{"body"}, slots...), "parts": parts,
		"avatar": map[string]any{"head": "head"},
	}
	if edit != nil {
		edit(m)
	}
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	return raw
}

type fixture struct {
	svc  *Service
	bots *bots.Service
	st   *store.Store
	dir  string
	now  time.Time
	worn []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{dir: t.TempDir(), now: time.UnixMilli(1_800_000_000_000)}
	var err error
	f.st, err = store.Open(context.Background(), filepath.Join(f.dir, "oryn.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.st.Close() })
	f.svc, err = New(f.st, f.dir, func(id string) { f.worn = append(f.worn, id) })
	require.NoError(t, err)
	f.svc.now = func() time.Time { return f.now }
	f.bots = bots.New(bots.Config{CharacterStill: func(ctx context.Context, id string) (string, bool) {
		s, err := f.svc.Still(ctx, id)
		return s, err == nil
	}}, f.st)
	return f
}

func (f *fixture) bot(t *testing.T, name, character string) db.Bot {
	t.Helper()
	c, err := f.bots.Create(context.Background(), bots.CreateParams{Name: &name, AvatarCharacter: &character, CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	return c.Bot
}

func (f *fixture) get(t *testing.T, id string) db.Bot {
	t.Helper()
	b, err := f.bots.Get(context.Background(), id)
	require.NoError(t, err)
	return b
}

// 存不进去时把临时文件删掉。
func TestWriteFileCleansUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "taken")
	require.NoError(t, os.MkdirAll(filepath.Join(path, "x"), 0o700)) // 占住名字，改名必失败
	require.Error(t, WriteFile(path, []byte("picture")))
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, left, 1)
}

func TestVersions(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	layer, head := pngOf(t, 8, 1), pngOf(t, 8, 2)
	c, err := f.svc.Create(ctx, packOf(t, nil), map[string][]byte{"layer": layer, "head": head}, nil)
	require.NoError(t, err)
	b := f.bot(t, "小獭", c.ID)
	first := b.AvatarImage
	require.NotNil(t, first)

	// 只换头像：没变的图层用已有的 sha256 引用，不用再传
	red := pngOf(t, 8, 9)
	body := c.Pack.Parts["body"].Img
	v, err := f.svc.Add(ctx, c.ID, packOf(t, func(m map[string]any) {
		for _, p := range m["parts"].(map[string]any) {
			if q := p.(map[string]any); q["img"] != nil {
				q["img"] = body
			}
		}
	}), map[string][]byte{"head": red, "raw": []byte("原图")}, &Source{Spec: []byte(`{"name":"水獭"}`), Layers: map[string]string{"face": "raw"}})
	require.NoError(t, err)
	assert.EqualValues(t, 2, v)
	assert.Equal(t, *first, *f.get(t, b.ID).AvatarImage, "有 Bot 正用着：主人点头之前不换")
	src, err := f.svc.Source(ctx, c.ID, 2)
	require.NoError(t, err)
	raw, err := f.svc.File(c.ID, src.Layers["face"])
	require.NoError(t, err)
	assert.Equal(t, "原图", string(raw))
	src, err = f.svc.Source(ctx, c.ID, 1)
	require.NoError(t, err)
	assert.Nil(t, src, "手工放进来的没有来历")
	c, err = f.svc.Use(ctx, c.ID, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 2, c.Current)
	assert.Equal(t, []string{b.ID}, c.Wearers)
	assert.NotEqual(t, *first, *f.get(t, b.ID).AvatarImage, "用着它的 Bot 跟着换")
	files, err := os.ReadDir(filepath.Join(f.dir, "characters", c.ID))
	require.NoError(t, err)
	assert.Len(t, files, 4, "没变的图层不重复存")

	c, err = f.svc.Use(ctx, c.ID, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, c.Current)
	assert.Equal(t, *first, *f.get(t, b.ID).AvatarImage)
	assert.Equal(t, []string{b.ID, b.ID}, f.worn, "每换一次通知一次")

	// 从旧版接着改，版本号往后排，不覆盖第 2 版
	v, err = f.svc.Add(ctx, c.ID, packOf(t, nil), map[string][]byte{"layer": layer, "head": head}, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 3, v)
	all, err := f.svc.Versions(ctx, c.ID)
	require.NoError(t, err)
	assert.Len(t, all, 3)
	_, err = f.svc.Use(ctx, c.ID, 9)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestDeleteAndRestore(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	files := map[string][]byte{"layer": pngOf(t, 8, 1), "head": pngOf(t, 8, 2)}
	c, err := f.svc.Create(ctx, packOf(t, nil), files, nil)
	require.NoError(t, err)
	kept, changed, reset := f.bot(t, "一号", c.ID), f.bot(t, "二号", c.ID), f.bot(t, "三号", c.ID)

	c, err = f.svc.Delete(ctx, c.ID)
	require.NoError(t, err)
	require.NotNil(t, c.DeletedAt)
	for _, b := range []string{kept.ID, changed.ID, reset.ID} {
		assert.Nil(t, f.get(t, b).AvatarCharacter)
		assert.Nil(t, f.get(t, b).AvatarImage, "换成默认头像")
	}
	// 再删一次不改变恢复名单
	_, err = f.svc.Delete(ctx, c.ID)
	require.NoError(t, err)
	_, err = f.svc.Still(ctx, c.ID)
	assert.ErrorIs(t, err, ErrNotFound, "删掉的不能换上")
	_, err = f.svc.Use(ctx, c.ID, 1)
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.Add(ctx, c.ID, packOf(t, nil), files, nil)
	assert.ErrorIs(t, err, ErrNotFound)

	icon, name := "🦊", "二号"
	_, err = f.bots.SetIdentity(ctx, changed.ID, identity.Profile{Name: &name, AvatarIcon: &icon})
	require.NoError(t, err)
	// 选过别的又恢复默认的，也算自己选的
	third := "三号"
	for _, p := range []identity.Profile{{Name: &third, AvatarIcon: &icon}, {Name: &third}} {
		_, err = f.bots.SetIdentity(ctx, reset.ID, p)
		require.NoError(t, err)
	}
	first := "改了名"
	_, err = f.bots.SetIdentity(ctx, kept.ID, identity.Profile{Name: &first})
	require.NoError(t, err)
	c, err = f.svc.Restore(ctx, c.ID)
	require.NoError(t, err)
	assert.Nil(t, c.DeletedAt)
	assert.Equal(t, []string{kept.ID}, c.Wearers, "后来自己选了头像的不动")
	assert.NotNil(t, f.get(t, kept.ID).AvatarImage)
	assert.Nil(t, f.get(t, reset.ID).AvatarImage)

	// 到期后行和图片一起没了；没删的不受影响
	gone, err := f.svc.Create(ctx, packOf(t, nil), files, nil)
	require.NoError(t, err)
	_, err = f.svc.Delete(ctx, gone.ID)
	require.NoError(t, err)
	f.svc.GC(ctx)
	_, err = f.svc.Get(ctx, gone.ID)
	require.NoError(t, err, "还没到期")
	f.now = time.Now().Add(KeepDeleted + 50*365*24*time.Hour)
	f.svc.GC(ctx)
	_, err = f.svc.Get(ctx, gone.ID)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.NoDirExists(t, filepath.Join(f.dir, "characters", gone.ID))
	_, err = f.svc.File(c.ID, c.Pack.Avatar.Head)
	assert.NoError(t, err)
}

func lipOf() map[string]any {
	return map[string]any{
		"up": []float64{6, 0, 4, 0, 2, 0, 0}, "lo": []float64{4, 1, 2, 1, 1}, "mid": []float64{0, 0, 0}, "tongue": []float64{0, 0, 0},
		"w": .8, "line": "#402020", "deep": "#802020", "red": "#c04040", "pink": "#f08080",
	}
}

func reachOf() map[string]any {
	return map[string]any{"near": 24, "far": 52, "side": .3, "rim": []float64{15.5, 147, .5}, "cup": []float64{170, 138, 1.2}}
}

func holdOf(reach map[string]any) map[string]any {
	return map[string]any{"box": []float64{110, 140, 120, 66}, "img": "layer", "pivot": []float64{170, 196}, "tip": []float64{170, 160}, "reach": reach}
}

// 唇线和捧杯的位置存进去、取出来一个数都不变；没写的角色取出来也不多出这两个字段。
func TestLipsAndReach(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	files := map[string][]byte{"layer": pngOf(t, 8, 1), "head": pngOf(t, 8, 2)}
	c, err := f.svc.Create(ctx, packOf(t, func(m map[string]any) {
		m["mouth"] = map[string]any{"rest": lipOf(), "purse": lipOf()}
		m["parts"].(map[string]any)["arms:hold"] = holdOf(reachOf())
	}), files, nil)
	require.NoError(t, err)
	got, err := json.Marshal(c.Pack.Mouth["purse"])
	require.NoError(t, err)
	want, err := json.Marshal(lipOf())
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
	got, err = json.Marshal(c.Pack.Parts["arms:hold"].Reach)
	require.NoError(t, err)
	want, err = json.Marshal(reachOf())
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))

	c, err = f.svc.Create(ctx, packOf(t, nil), files, nil)
	require.NoError(t, err)
	raw, err := json.Marshal(c.Pack)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"reach"`)
	assert.NotContains(t, string(raw), `"up"`)
}

func TestRejects(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	good := map[string][]byte{"layer": pngOf(t, 8, 1), "head": pngOf(t, 8, 2)}
	part := func(edit func(p map[string]any)) func(map[string]any) {
		return func(m map[string]any) { edit(m["parts"].(map[string]any)["armL:rest"].(map[string]any)) }
	}
	svg := func(s string) func(map[string]any) {
		return part(func(p map[string]any) { p["svg"] = s })
	}
	lips := func(edit func(rest map[string]any)) func(map[string]any) {
		return func(m map[string]any) {
			rest := lipOf()
			edit(rest)
			m["mouth"] = map[string]any{"rest": rest}
		}
	}
	hold := func(edit func(reach map[string]any)) func(map[string]any) {
		return func(m map[string]any) {
			reach := reachOf()
			edit(reach)
			m["parts"].(map[string]any)["arms:hold"] = holdOf(reach)
		}
	}
	for name, c := range map[string]struct {
		edit  func(map[string]any)
		files map[string][]byte
		want  string
	}{
		"唇线少一个数":   {edit: lips(func(r map[string]any) { r["lo"] = []float64{1, 1, 1, 1} }), want: "lo needs exactly 5"},
		"唇线画出界":    {edit: lips(func(r map[string]any) { r["up"] = []float64{40, 0, 0, 0, 0, 0, 0} }), want: "out of range"},
		"唇线颜色带别的":  {edit: lips(func(r map[string]any) { r["line"] = "url(#a)" }), want: "#rrggbb"},
		"没有平时的嘴":   {edit: func(m map[string]any) { m["mouth"] = map[string]any{"open": lipOf()} }, want: "mouth.rest is missing"},
		"不认识的嘴型":   {edit: func(m map[string]any) { m["mouth"] = map[string]any{"rest": lipOf(), "grin": lipOf()} }, want: "unknown shape"},
		"杯口少一个数":   {edit: hold(func(r map[string]any) { r["rim"] = []float64{15, 147} }), want: "exactly three numbers"},
		"杯子远近写反":   {edit: hold(func(r map[string]any) { r["far"] = 10 }), want: "far must be greater"},
		"别的部件跟着嘴":  {edit: part(func(p map[string]any) { p["reach"] = reachOf() }), want: "only arms:hold"},
		"脚本":       {edit: svg(`<script>alert(1)</script>`), want: "<script>"},
		"事件属性":     {edit: svg(`<path d="M0 0" onload="x()"/>`), want: "onload"},
		"外链图片":     {edit: svg(`<image href="https://a.b/c.png"/>`), want: "<image>"},
		"引用外部":     {edit: svg(`<path fill="url(https://a.b/#g)"/>`), want: "outside"},
		"转义后的外部引用": {edit: svg(`<path fill="&#117;rl(https://a.b/#g)"/>`), want: "outside"},
		"样式":       {edit: svg(`<path style="fill:red"/>`), want: "style"},
		"提前关上再接内容": {edit: svg(`</svg><script/><svg>`), want: "after its end"},
		"文档类型":     {edit: svg(`<!DOCTYPE svg>`), want: "directives"},
		"没写完":      {edit: svg(`<g>`), want: "well formed"},
		"不认识的字段":   {edit: part(func(p map[string]any) { p["onclick"] = "x" }), want: "unknown field"},
		"图片和矢量都有":  {edit: part(func(p map[string]any) { p["img"] = "layer" }), want: "exactly one"},
		"坐标离谱":     {edit: part(func(p map[string]any) { p["tip"] = []float64{1e9, 0} }), want: "out of range"},
		"缺部件":      {edit: func(m map[string]any) { delete(m["parts"].(map[string]any), "body") }, want: `"body" is missing`},
		"少一个位置":    {edit: func(m map[string]any) { m["order"] = []string{"body"} }, want: "is missing"},
		"没写眼睛在哪":   {edit: func(m map[string]any) { m["rig"].(map[string]any)["eyes"] = [][]int{{150, 110}} }, want: "rig.eyes is missing"},
		"位置只写一个数":  {edit: func(m map[string]any) { m["rig"].(map[string]any)["neck"] = []int{170} }, want: "exactly two numbers"},
		"没排身体":     {edit: func(m map[string]any) { m["order"] = slots }, want: "body is missing"},
		"旧格式":      {edit: func(m map[string]any) { m["v"] = 1 }, want: "format version"},
		"没给的图":     {files: map[string][]byte{"head": good["head"]}, want: "not provided"},
		"不是图片":     {files: map[string][]byte{"layer": []byte("<svg/>"), "head": good["head"]}, want: "not a png or webp"},
		"半张图":      {files: map[string][]byte{"layer": good["layer"][:len(good["layer"])-20], "head": good["head"]}, want: "cannot be decoded"},
		"头像切到耳朵":   {files: map[string][]byte{"layer": good["layer"], "head": eared(t)}, want: "cuts off"},
		"尺寸太大":     {files: map[string][]byte{"layer": pngOf(t, 2049, 1), "head": good["head"]}, want: "at most 2048"},
	} {
		t.Run(name, func(t *testing.T) {
			files := c.files
			if files == nil {
				files = good
			}
			_, err := f.svc.Create(ctx, packOf(t, c.edit), files, nil)
			var bad *Error
			require.ErrorAs(t, err, &bad)
			assert.Contains(t, bad.Message, c.want)
		})
	}
	list, err := f.svc.List(ctx, false)
	require.NoError(t, err)
	assert.Empty(t, list)
	for _, sha := range []string{"../oryn.db", strings.Repeat("a", 64)} {
		_, err := f.svc.File("chr_00000000000000000000000000", sha)
		assert.ErrorIs(t, err, ErrNotFound)
	}
}
