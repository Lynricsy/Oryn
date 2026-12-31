package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
)

const testCharacter = `{"v":2,"name":"水獭","rig":{"neck":[170,140],"face":[170,100],"mouth":[170,120],"eyes":[[150,110],[190,110]],"brows":[[150,80],[190,80]]},
"order":["body","@armsBack","@eyes","@brows","@mouth","@desk","@armsFront"],"avatar":{"head":"a","small":"a"},"parts":{
"eye0:white":P,"eye0:iris":P,"eye0:lash":P,"eye0:closed":P,"eye1:white":P,"eye1:iris":P,"eye1:lash":P,"eye1:closed":P,"brow0":P,"brow1":P,"mouth:rest":P,"body":P,"armL:rest":P,"armR:rest":P}}`

// 主人导入一个包：收下的排进角色库；不合格的说明哪里不对，太大的不读完，没登录的不收。
func TestImportCharacterAPI(t *testing.T) {
	var svc *characters.Service
	e := newH2EnvWith(t, func(s *api.Server) {
		var err error
		svc, err = characters.New(s.Store, t.TempDir(), nil)
		require.NoError(t, err)
		maker, err := charmaker.New(charmaker.Config{Store: s.Store, Characters: svc, DataDir: t.TempDir(), Now: time.Now})
		require.NoError(t, err)
		s.Characters = &api.CharactersDeps{Service: svc, Maker: maker}
	})
	c := h2DeviceToken(t, e)
	var pic, good bytes.Buffer
	require.NoError(t, png.Encode(&pic, image.NewNRGBA(image.Rect(0, 0, 8, 8))))
	w := zip.NewWriter(&good)
	pack := strings.ReplaceAll(testCharacter, "P", `{"box":[100,100,20,20],"img":"a","pivot":[1,1],"tip":[2,2]}`)
	for name, data := range map[string]string{"pack.json": pack, "a": pic.String()} {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(data))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())

	const at = "/api/v1/characters/import"
	assert.Equal(t, 401, e.do("POST", at, h2Cred{}, good.Bytes()).status)
	r := e.do("POST", at, c, good.Bytes())
	require.Equal(t, 200, r.status, string(r.body))
	var made struct{ ID, Name string }
	require.NoError(t, json.Unmarshal(r.body, &made))
	assert.Equal(t, "水獭", made.Name)

	r = e.do("POST", at, c, []byte("not a zip"))
	assert.Equal(t, 400, r.status)
	assert.Contains(t, string(r.body), `"bad_character"`)
	r = e.do("POST", at, c, make([]byte, characters.MaxZipBytes+1))
	assert.Equal(t, 413, r.status)
	list, err := svc.List(context.Background(), false)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, made.ID, list[0].ID)
}

// 角色库：换成新做的角色、看图、换旧版、删了再恢复；Bot 的身份跟着变。
func TestCharactersAPI(t *testing.T) {
	var svc *characters.Service
	var changed []string
	e := newH2EnvWith(t, func(s *api.Server) {
		var err error
		svc, err = characters.New(s.Store, t.TempDir(), func(id string) { changed = append(changed, id) })
		require.NoError(t, err)
		s.Characters = &api.CharactersDeps{Service: svc}
		s.Bots = &api.BotsDeps{Service: bots.New(bots.Config{CharacterStill: func(ctx context.Context, id string) (string, bool) {
			still, err := svc.Still(ctx, id)
			return still, err == nil
		}}, s.Store)}
	})
	c := h2DeviceToken(t, e)
	var pic bytes.Buffer
	require.NoError(t, png.Encode(&pic, image.NewNRGBA(image.Rect(0, 0, 4, 4))))
	pack := strings.ReplaceAll(testCharacter, "P", `{"box":[1,1,9,9],"img":"a","pivot":[1,1],"tip":[2,2]}`)
	made, err := svc.Create(context.Background(), []byte(pack), map[string][]byte{"a": pic.Bytes()}, nil)
	require.NoError(t, err)
	base := "/api/v1/characters/" + made.ID

	avatar := func() (string, string) {
		r := e.do("GET", "/api/v1/bots/bot_primary", c, nil)
		var b struct{ AvatarCharacter, AvatarImage string }
		require.NoError(t, json.Unmarshal(r.body, &b))
		return b.AvatarCharacter, b.AvatarImage
	}
	r := e.do("PUT", "/api/v1/bots/bot_primary/identity", c, map[string]any{"avatarCharacter": made.ID})
	require.Equal(t, 200, r.status, string(r.body))
	id, still := avatar()
	assert.Equal(t, made.ID, id)
	assert.True(t, strings.HasPrefix(still, "data:image/png;base64,"))

	r = e.do("GET", base, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var got struct {
		Character struct {
			WornBy []string
			Avatar struct{ Head string }
		}
		Pack struct {
			Avatar struct{ Head string }
			Parts  map[string]struct{ Img string }
		}
	}
	require.NoError(t, json.Unmarshal(r.body, &got))
	assert.Equal(t, []string{"bot_primary"}, got.Character.WornBy)
	assert.Equal(t, got.Character.Avatar.Head, got.Pack.Parts["body"].Img)
	r = e.do("GET", got.Pack.Avatar.Head, c, nil)
	require.Equal(t, 200, r.status)
	assert.Equal(t, pic.Bytes(), r.body)
	assert.Equal(t, 401, e.do("GET", got.Pack.Avatar.Head, h2Cred{}, nil).status, "图片也要登录")

	assert.Equal(t, 404, e.do("POST", base+"/versions/2/use", c, nil).status)
	assert.Equal(t, 200, e.do("POST", base+"/versions/1/use", c, nil).status)

	r = e.do("DELETE", base, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.Contains(t, string(r.body), `"purgeAt"`)
	id, still = avatar()
	assert.Equal(t, "fox", id, "主 Bot 变回默认的白狐")
	assert.NotEmpty(t, still)
	gone := e.do("PUT", "/api/v1/bots/bot_primary/identity", c, map[string]any{"avatarCharacter": made.ID})
	assert.Equal(t, 400, gone.status, "删掉的不能换上")
	assert.Contains(t, string(gone.body), `"character_gone"`)
	assert.JSONEq(t, `{"characters":[]}`, string(e.do("GET", "/api/v1/characters", c, nil).body))
	assert.Contains(t, string(e.do("GET", "/api/v1/characters?deleted=true", c, nil).body), made.ID)
	require.Equal(t, 200, e.do("POST", base+"/restore", c, nil).status)
	id, _ = avatar()
	assert.Equal(t, made.ID, id)
	assert.Equal(t, []string{"bot_primary", "bot_primary", "bot_primary"}, changed)
}
