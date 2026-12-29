package charmaker

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/characters"
)

type entry struct {
	name string
	data []byte
	mode os.FileMode
}

func zipOf(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode | 0o644)
		f, err := w.CreateHeader(h)
		require.NoError(t, err)
		_, err = f.Write(e.data)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

// bearZip 是用测试里的小熊装成的包；edit 改 pack.json，dir 是套在外面的文件夹。
func bearZip(t *testing.T, dir string, edit func(pack map[string]any), extra ...entry) []byte {
	t.Helper()
	layers, spec := map[string]*image.NRGBA{}, bearSpec()
	for _, l := range spec.Layers() {
		layers[l] = bearLayer(l, mint)
	}
	b, err := assemble(spec, bearBase(), layers)
	require.NoError(t, err)
	var pack map[string]any
	require.NoError(t, json.Unmarshal(b.pack, &pack))
	if edit != nil {
		edit(pack)
	}
	raw, err := json.Marshal(pack)
	require.NoError(t, err)
	list := []entry{{name: dir + "pack.json", data: raw}}
	for name, data := range b.files {
		list = append(list, entry{name: dir + name, data: data})
	}
	return zipOf(t, append(list, extra...)...)
}

// 没写头部特写的从图层里取，图标标出圆的缩进去；套一层文件夹、夹着没用到的文件也收。每次都是新角色。
func TestImport(t *testing.T) {
	f := newFixture(t)
	changed := 0
	f.m.cfg.Changed = func(j Job) {
		assert.Empty(t, j.ID)
		changed++
	}
	square := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	oval(square, 128, 128, 400, 400, fur) // 铺满整个方块，四角都在圆外
	corner, err := lossy(square)
	require.NoError(t, err)
	data := bearZip(t, "bear/", func(p map[string]any) { p["avatar"] = map[string]any{"small": "icons/small.webp"} },
		entry{name: "bear/icons/small.webp", data: corner}, entry{name: "LICENSE", data: []byte("CC0")}, entry{name: "bear/unused.txt", data: []byte("x")})
	c, err := f.m.Import(t.Context(), data)
	require.NoError(t, err)
	assert.Equal(t, "小熊", c.Pack.Name)
	assert.EqualValues(t, 1, c.Current)
	assert.Nil(t, c.Cost)
	for _, sha := range []string{c.Pack.Avatar.Head, c.Pack.Avatar.Small} {
		raw, err := f.chars.File(c.ID, sha)
		require.NoError(t, err)
		im, err := decode(raw)
		require.NoError(t, err)
		assert.NoError(t, characters.CheckPortrait("avatar", im))
		assert.NotZero(t, solid(im, 128).count(), "不是空白")
	}
	again, err := f.m.Import(t.Context(), data)
	require.NoError(t, err)
	assert.NotEqual(t, c.ID, again.ID, "再导入一次不覆盖原来的")
	assert.Equal(t, 2, changed)
}

func TestImportBlush(t *testing.T) {
	f := newFixture(t)
	const cheeks = `<ellipse cx="140" cy="112" rx="7" ry="4" fill="#fa8888"/>`
	data := bearZip(t, "", func(p map[string]any) {
		p["parts"].(map[string]any)["fx:blush"] = map[string]any{
			"box": []int{130, 105, 80, 14}, "on": "head", "svg": cheeks,
		}
		p["order"] = append(p["order"].([]any), "fx:blush")
	})
	c, err := f.m.Import(t.Context(), data)
	require.NoError(t, err)
	p, err := f.chars.PackOf(t.Context(), c.ID, c.Current)
	require.NoError(t, err)
	assert.Contains(t, p.Order, "fx:blush")
	assert.Equal(t, cheeks, p.Parts["fx:blush"].SVG)
	assert.Equal(t, "head", p.Parts["fx:blush"].On)
}

func TestImportRejects(t *testing.T) {
	f := newFixture(t)
	set := func(key string, v any) func(map[string]any) { return func(p map[string]any) { p[key] = v } }
	img := func(v string) func(map[string]any) {
		return func(p map[string]any) { p["parts"].(map[string]any)["face"].(map[string]any)["img"] = v }
	}
	big, err := encodePNG(image.NewNRGBA(image.Rect(0, 0, 2049, 4)))
	require.NoError(t, err)
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"不是 zip":   {[]byte("hello"), "not a readable zip"},
		"没有角色包":    {zipOf(t, entry{name: "a/b/pack.json", data: []byte("{}")}), "pack.json is missing"},
		"两份角色包":    {zipOf(t, entry{name: "pack.json"}, entry{name: "a/pack.json"}), "more than one pack.json"},
		"路径越界":     {bearZip(t, "", nil, entry{name: "../evil.webp"}), `bad path "../evil.webp"`},
		"绝对路径":     {bearZip(t, "", nil, entry{name: "/etc/passwd"}), "bad path"},
		"反斜杠越界":    {bearZip(t, "", nil, entry{name: `..\evil.webp`}), "bad path"},
		"符号链接":     {bearZip(t, "", nil, entry{name: "link.webp", data: []byte("/etc/passwd"), mode: os.ModeSymlink}), "not a regular file"},
		"同名两份":     {bearZip(t, "", nil, entry{name: "face"}), "twice"},
		"字段里写越界路径": {bearZip(t, "", img("../../oryn.db")), "bad image path"},
		"缺图片":      {bearZip(t, "", img("nowhere.webp")), `image "nowhere.webp" is not in the zip`},
		"图片太大":     {bearZip(t, "", img("big.png"), entry{name: "big.png", data: big}), "at most 2048"},
		"解开后撑爆":    {bearZip(t, "", img("bomb.png"), entry{name: "bomb.png", data: make([]byte, characters.MaxFileBytes+1)}), "exceeds"},
		"角色包撑爆":    {zipOf(t, entry{name: "pack.json", data: bytes.Repeat([]byte(" "), 2<<20)}), "exceeds"},
		"不认识的字段":   {bearZip(t, "", set("script", "x")), "unknown field"},
		"旧格式":      {bearZip(t, "", set("v", 1)), "format version"},
		"缺部件":      {bearZip(t, "", func(p map[string]any) { delete(p["parts"].(map[string]any), "body") }), `"body" is missing`},
		"补不出头部特写": {bearZip(t, "", func(p map[string]any) {
			p["avatar"] = map[string]any{}
			delete(p["parts"].(map[string]any), "face")
			drop(p, "face")
		}), "avatar.head is missing"},
		"头部特写切到耳朵": {bearZip(t, "", set("avatar", map[string]any{"head": "body"})), "avatar.head"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.m.Import(t.Context(), c.data)
			var bad *characters.Error
			require.ErrorAs(t, err, &bad)
			assert.Contains(t, bad.Message, c.want)
		})
	}
	list, err := f.chars.List(t.Context(), false)
	require.NoError(t, err)
	assert.Empty(t, list)
	left, err := filepath.Glob(filepath.Join(f.m.cfg.DataDir, "characters", "*"))
	require.NoError(t, err)
	assert.Empty(t, left, "不留半成品")
}

// drop 从 order 里去掉一个部件。
func drop(p map[string]any, id string) {
	var out []any
	for _, v := range p["order"].([]any) {
		if v != id {
			out = append(out, v)
		}
	}
	p["order"] = out
}
