package coord

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// importable 是一个最简单的能导入的角色包：每个部件都是同一张小图；body 为空时少一个必需的部件。
func importable(t *testing.T, body bool) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 4; y < 12; y++ {
		for x := 4; x < 12; x++ {
			im.SetNRGBA(x, y, color.NRGBA{R: 200, G: 160, B: 120, A: 255})
		}
	}
	var pic bytes.Buffer
	require.NoError(t, png.Encode(&pic, im))
	parts := map[string]any{}
	for _, id := range strings.Fields("face eye0:white eye0:iris eye0:lash eye0:closed eye1:white eye1:iris eye1:lash eye1:closed brow0 brow1 mouth:rest armL:rest armR:rest") {
		parts[id] = map[string]any{"box": []int{120, 60, 100, 100}, "img": "p.png", "on": "head", "pivot": []int{170, 160}, "tip": []int{170, 200}}
	}
	if body {
		parts["body"] = map[string]any{"box": []int{120, 140, 100, 80}, "img": "p.png"}
	}
	raw, err := json.Marshal(map[string]any{
		"v": 2, "name": "方块", "parts": parts,
		"order": []string{"body", "@armsBack", "face", "@mouth", "@eyes", "@brows", "@desk", "@armsFront"},
		"rig":   map[string]any{"neck": []int{170, 140}, "face": []int{170, 100}, "mouth": []int{170, 120}, "eyes": [][]int{{150, 110}, {190, 110}}, "brows": [][]int{{150, 80}, {190, 80}}},
	})
	require.NoError(t, err)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{"pack.json": raw, "p.png": pic.Bytes()} {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

// Bot 从资料库导入角色包、给自己换上；别的 Bot 的形象不变，也没有办法指定别人；坏包整个不收。
func TestImportCharacter(t *testing.T) {
	e := newEnv(t, true)
	files, _, host := e.withLibrary()
	lib, err := characters.New(e.st, t.TempDir(), nil)
	require.NoError(t, err)
	maker, err := charmaker.New(charmaker.Config{Store: e.st, Characters: lib, DataDir: t.TempDir(), Now: time.Now, Model: func(context.Context) (charmaker.Model, error) {
		return charmaker.Model{}, errors.New("导入不出图")
	}})
	require.NoError(t, err)
	e.c.SetCharacters(maker, lib)
	e.c.SetBots(bots.New(bots.Config{Now: e.clk.Now, CharacterStill: func(ctx context.Context, id string) (string, bool) {
		still, err := lib.Still(ctx, id)
		return still, err == nil
	}}, e.st))
	me, mine := e.specialBot("自己", bots.CreatedByOwner)
	other, theirs := e.specialBot("别人", bots.CreatedByOwner)
	good := importable(t, true)
	put := func(thread, scope, name string, data []byte) string {
		f, err := files.Put(e.ctx, library.PutParams{Name: name, ThreadID: thread, Scope: scope, Source: library.SourceAssistant, R: bytes.NewReader(data)})
		require.NoError(t, err)
		return library.SandboxPath(f)
	}
	load := func(path string) threads.HostToolResult {
		return e.call(mine, ToolImportCharacter, `{"path":"`+path+`"}`, true)
	}
	own := put(mine.ID, library.ScopeConversation, "good.zip", good)

	res := load(put(mine.ID, library.ScopeConversation, "bad.zip", importable(t, false)))
	assert.Equal(t, CodeInvalid, errCodeOf(t, res))
	assert.Contains(t, res.Text, `"body" is missing`)
	// 别的对话的文件、名字或目录对不上的路径，都当没有；输出目录以外的不去 Bot 的电脑上取
	foreign := put(theirs.ID, library.ScopeConversation, "good.zip", good)
	for _, p := range []string{foreign, strings.Replace(foreign, theirs.ID, mine.ID, 1), strings.Replace(own, "good.zip", "other.zip", 1), "~/library/shared/" + strings.Split(own, "/")[4] + "/good.zip", "~/library/shared/x/good.zip"} {
		assert.Equal(t, CodeNotFound, errCodeOf(t, load(p)), p)
	}
	for _, p := range []string{"~/secret.zip", "~/library/out/../../secret.zip"} {
		assert.Equal(t, CodeInvalid, errCodeOf(t, load(p)), p)
	}
	assert.Empty(t, host.calls)
	list, err := lib.List(e.ctx, false)
	require.NoError(t, err)
	assert.Empty(t, list)

	host.files["~/library/out/good.zip"] = good
	for _, p := range []string{put(theirs.ID, library.ScopeShared, "good.zip", good), "~/library/out/good.zip"} {
		res = load(p)
		require.False(t, res.IsError, p+" "+res.Text)
	}
	assert.Len(t, host.calls, 1, "只有输出目录的去电脑上取")
	d := details(t, load(own))
	id := d["characterId"].(string)
	assert.Equal(t, "方块", d["name"])
	// 写了别人的 botId 也只改自己；经 oryn 直接改别人的身份被拒
	res = e.call(mine, ToolUpdateProfile, `{"botId":"`+other.ID+`","avatarCharacter":"`+id+`"}`, true)
	require.False(t, res.IsError, res.Text)
	wearing, err := e.st.Q.ListBotsWearing(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, []string{me.ID}, wearing)
	assert.Equal(t, opDeny, apiPolicy["putBotIdentity"].Class)
}

// 草稿存进这个对话的文件库、随结果给 Bot 看，附上大约要多少钱；开工的调用本身是一条给主人看的消息；别的 Bot 动不了这次活；
// 图片服务拒绝画时，告诉 Bot 先跟主人说，不许换个说法绕过去。
func TestCharacterTools(t *testing.T) {
	e := newEnv(t, true)
	files, _, _ := e.withLibrary()
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver
	var pic bytes.Buffer
	im := image.NewNRGBA(image.Rect(0, 0, 30, 20))
	im.Set(3, 3, color.NRGBA{R: 9, A: 255})
	require.NoError(t, png.Encode(&pic, im))
	var refuse atomic.Bool
	var references atomic.Int32
	service := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse.Load() {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":"moderation_blocked","message":"no"}}`))
			return
		}
		if err := r.ParseMultipartForm(8 << 20); err == nil {
			defer r.MultipartForm.RemoveAll()
			if images := r.MultipartForm.File["image[]"]; len(images) == 2 {
				f, err := images[1].Open()
				if !assert.NoError(t, err) {
					return
				}
				defer f.Close()
				ref, err := png.Decode(f)
				if assert.NoError(t, err) {
					if assert.Equal(t, im.At(3, 3), color.NRGBAModel.Convert(ref.At(3, 3))) {
						references.Add(1)
					}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(pic.Bytes())}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10}})
	})
	lib, err := characters.New(e.st, t.TempDir(), nil)
	require.NoError(t, err)
	maker, err := charmaker.New(charmaker.Config{Store: e.st, Characters: lib, DataDir: t.TempDir(), Now: e.clk.Now,
		Model: func(context.Context) (charmaker.Model, error) {
			return charmaker.Model{Provider: "openai", ID: "gpt-image-2.6-flare", Forward: service}, nil
		}})
	require.NoError(t, err)
	e.c.SetCharacters(maker, lib)
	run, stop := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { maker.Run(run); close(done) }()
	t.Cleanup(func() { stop(); <-done })

	_, main := e.specialBot("画师", bots.CreatedByOwner)
	res := e.call(main, ToolDraftCharacter, `{"briefs":[{"label":"水獭","look":"an otter"},{"label":"茶壶","look":"a teapot"}]}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Len(t, res.Images, 2)
	d := details(t, res)
	assert.Contains(t, d["estimate"], "about $1.0 for the whole character")
	path := d["drafts"].([]any)[1].(map[string]any)["path"].(string)
	assert.True(t, strings.HasPrefix(path, "~/library/") && strings.HasSuffix(path, "-2.webp"), path)
	job := d["jobId"].(string)

	spec := `{"jobId":"` + job + `","draft":2,"name":"青瓷茶壶","arm":"celadon arm","torso":"celadon belly"}`
	_, other := e.specialBot("别人", bots.CreatedByOwner)
	assert.Equal(t, CodeNotFound, errCodeOf(t, e.call(other, ToolMakeCharacter, spec, true)))
	res = e.call(main, ToolMakeCharacter, spec, true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, job, res.Details.(map[string]any)["characterJob"])
	var said string
	require.NoError(t, e.st.DB.QueryRow(`SELECT text FROM main_messages WHERE thread_id = ?`, main.ID).Scan(&said))
	assert.Equal(t, "青瓷茶壶", said)
	res = e.call(main, ToolMakeCharacter, spec, true)
	assert.Equal(t, charmaker.CodeState, errCodeOf(t, res), "同一次活不会开两遍工")

	// 点了现成的角色：主人还没选原创的之前不出图，也不留下一次活
	res = e.call(main, ToolDraftCharacter, `{"named":"某某","briefs":[{"label":"原创","look":"an original fox"}]}`, true)
	assert.Equal(t, CodeAskFirst, errCodeOf(t, res))
	var jobs int
	require.NoError(t, e.st.DB.QueryRow(`SELECT count(*) FROM character_jobs`).Scan(&jobs))
	assert.Equal(t, 1, jobs)
	res = e.call(main, ToolDraftCharacter, `{"named":"某某","agreed":true,"briefs":[{"label":"原创","look":"an original fox"}]}`, true)
	require.False(t, res.IsError, res.Text)

	// 上传绑定之前不可用，绑定后本对话与已共享的参考图都可以画。
	draft := func(f library.File) threads.HostToolResult {
		return e.call(main, ToolDraftCharacter, `{"briefs":[{"label":"单车","look":"a violet bicycle"}],"reference":"`+library.SandboxPath(f)+`"}`, true)
	}
	own, err := files.Upload(e.ctx, "my.png", main.ID, bytes.NewReader(pic.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, CodeNotFound, errCodeOf(t, draft(own)))
	require.NoError(t, files.Bind(e.ctx, main.ID, []string{own.ID}))
	foreign, err := files.Put(e.ctx, library.PutParams{Name: "other.png", ThreadID: other.ID, Source: library.SourceAssistant, R: bytes.NewReader(pic.Bytes())})
	require.NoError(t, err)
	assert.Equal(t, CodeNotFound, errCodeOf(t, draft(foreign)))
	require.NoError(t, files.SetScope(e.ctx, foreign.ID, library.ScopeShared))
	foreign.Scope = library.ScopeShared
	for _, f := range []library.File{own, foreign} {
		before := references.Load()
		got := draft(f)
		require.False(t, got.IsError, got.Text)
		assert.Len(t, got.Images, 1)
		assert.Equal(t, before+1, references.Load(), "绘图请求带上了参考图")
	}

	refuse.Store(true)
	res = e.call(main, ToolDraftCharacter, `{"briefs":[{"label":"某某","look":"that famous character"}]}`, true)
	assert.Equal(t, charmaker.CodeRefused, errCodeOf(t, res))
	assert.Contains(t, res.Text, "offer an original character instead")
	assert.Equal(t, "unknown_tool", errCodeOf(t, e.call(e.spaceChat(e.space("Alpha", "")), ToolDraftCharacter, `{}`, true)))
}
