package coord

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
)

// 草稿存进这个对话的文件库、随结果给 Bot 看，附上大约要多少钱；开工的调用本身是一条给主人看的消息；别的 Bot 动不了这次活；
// 图片服务拒绝画时，告诉 Bot 先跟主人说，不许换个说法绕过去。
func TestCharacterTools(t *testing.T) {
	e := newEnv(t, true)
	e.withLibrary()
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver
	var pic bytes.Buffer
	im := image.NewNRGBA(image.Rect(0, 0, 30, 20))
	im.Set(3, 3, color.NRGBA{R: 9, A: 255})
	require.NoError(t, png.Encode(&pic, im))
	refuse := false
	service := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if refuse {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":"moderation_blocked","message":"no"}}`))
			return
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

	refuse = true
	res = e.call(main, ToolDraftCharacter, `{"briefs":[{"label":"某某","look":"that famous character"}]}`, true)
	assert.Equal(t, charmaker.CodeRefused, errCodeOf(t, res))
	assert.Contains(t, res.Text, "offer an original character instead")
	assert.Equal(t, "unknown_tool", errCodeOf(t, e.call(e.spaceChat(e.space("Alpha", "")), ToolDraftCharacter, `{}`, true)))
}
