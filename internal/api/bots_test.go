package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
)

type botJSON struct {
	ID              string  `json:"id"`
	ShortID         string  `json:"shortId"`
	IsPrimary       bool    `json:"isPrimary"`
	CreatedBy       string  `json:"createdBy"`
	ComputerBinding string  `json:"computerBinding"`
	Name            *string `json:"name"`
	Title           *string `json:"title"`
	Persona         *string `json:"persona"`
	ArchivedAt      *int64  `json:"archivedAt"`
	CreatedAt       int64   `json:"createdAt"`
	FirstRun        *bool   `json:"firstRun"`
}

func listBotIDs(t *testing.T, e *h2Env, c h2Cred, path string) []string {
	t.Helper()
	r := e.do("GET", path, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var out struct {
		Bots []botJSON `json:"bots"`
	}
	r.json(t, &out)
	ids := make([]string, len(out.Bots))
	for i, b := range out.Bots {
		ids[i] = b.ID
	}
	return ids
}

// M44 的 Bot 资源：建（校验、超过 20 个带 warning）、列表（主 Bot 在前、归档过滤）、归档与取消归档（主 Bot 400）。
func TestBotsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)

	// 校验失败
	r := e.do("POST", "/api/v1/bots", c, map[string]any{"name": "  "})
	assert.Equal(t, 400, r.status, string(r.body))
	r = e.do("POST", "/api/v1/bots", c, map[string]any{"name": "a\u0001b"})
	assert.Equal(t, 400, r.status, string(r.body))
	r = e.do("POST", "/api/v1/bots", c, map[string]any{"name": "x", "persona": strings.Repeat("p", 30001)})
	assert.Equal(t, 413, r.status, string(r.body))
	assert.Equal(t, 403, e.do("POST", "/api/v1/bots", h2Cred{cookie: e.webSession()}, map[string]any{"name": "x"}).status, "写操作要 CSRF")

	r = e.do("POST", "/api/v1/bots", c, map[string]any{"name": " Ada ", "title": "Researcher", "persona": "Reads papers.", "avatarIcon": "🔬"})
	require.Equal(t, 201, r.status, string(r.body))
	var created struct {
		Bot     botJSON `json:"bot"`
		Warning *string `json:"warning"`
	}
	r.json(t, &created)
	ada := created.Bot
	assert.Nil(t, created.Warning)
	assert.Regexp(t, `^bot_[0-9A-Z]{26}$`, ada.ID)
	assert.Regexp(t, `^[a-z2-7]{8}$`, ada.ShortID)
	assert.False(t, ada.IsPrimary)
	assert.Equal(t, "owner", ada.CreatedBy)
	assert.Equal(t, "shared", ada.ComputerBinding)
	assert.Equal(t, "Ada", *ada.Name)
	assert.Equal(t, "Reads papers.", *ada.Persona)
	assert.Nil(t, ada.ArchivedAt)
	require.NotNil(t, ada.FirstRun, "M49：Web 新建的 Bot 带首轮")
	assert.True(t, *ada.FirstRun)

	// 超过 20 个：照建，带 warning
	var last botJSON
	for i := range bots.MaxSpecialBots {
		r = e.do("POST", "/api/v1/bots", c, map[string]any{"name": "Bot" + string(rune('a'+i))})
		require.Equal(t, 201, r.status, string(r.body))
		var cr struct {
			Bot     botJSON `json:"bot"`
			Warning *string `json:"warning"`
		}
		r.json(t, &cr)
		if i < bots.MaxSpecialBots-1 {
			assert.Nil(t, cr.Warning, i)
		} else {
			require.NotNil(t, cr.Warning, "第 21 个带提醒")
			assert.Contains(t, *cr.Warning, "21")
		}
		last = cr.Bot
	}

	ids := listBotIDs(t, e, c, "/api/v1/bots")
	require.Len(t, ids, 22)
	assert.Equal(t, "bot_primary", ids[0], "主 Bot 在前")
	assert.Equal(t, ada.ID, ids[1])
	assert.Equal(t, last.ID, ids[21])

	// 归档：主 Bot 400、不存在 404
	r = e.do("POST", "/api/v1/bots/bot_primary/archive", c, nil)
	assert.Equal(t, 400, r.status, string(r.body))
	assert.Equal(t, 400, e.do("POST", "/api/v1/bots/bot_primary/unarchive", c, nil).status)
	assert.Equal(t, 404, e.do("POST", "/api/v1/bots/bot_nope/archive", c, nil).status)
	assert.Equal(t, 404, e.do("GET", "/api/v1/bots/bot_nope", c, nil).status)

	r = e.do("POST", "/api/v1/bots/"+ada.ID+"/archive", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var got botJSON
	r.json(t, &got)
	assert.NotNil(t, got.ArchivedAt)
	assert.NotContains(t, listBotIDs(t, e, c, "/api/v1/bots"), ada.ID, "缺省不含已归档的")
	assert.Contains(t, listBotIDs(t, e, c, "/api/v1/bots?archived=1"), ada.ID)
	assert.Contains(t, listBotIDs(t, e, c, "/api/v1/bots?archived=true"), ada.ID)
	r = e.do("GET", "/api/v1/bots/"+ada.ID, c, nil)
	require.Equal(t, 200, r.status)
	r.json(t, &got)
	assert.NotNil(t, got.ArchivedAt, "已归档的也能按 id 读")

	r = e.do("POST", "/api/v1/bots/"+ada.ID+"/unarchive", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	got = botJSON{}
	r.json(t, &got)
	assert.Nil(t, got.ArchivedAt)
	assert.Contains(t, listBotIDs(t, e, c, "/api/v1/bots"), ada.ID)

	r = e.do("GET", "/api/v1/bots/bot_primary", c, nil)
	require.Equal(t, 200, r.status)
	got = botJSON{}
	r.json(t, &got)
	assert.True(t, got.IsPrimary)
	assert.Equal(t, "primary", got.ShortID)
}

// 按 Bot 的身份、备忘与技能；旧的单例路径仍是主 Bot。
func TestBotsAPIPerBot(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	r := e.do("POST", "/api/v1/bots", c, map[string]any{"name": "Ada"})
	require.Equal(t, 201, r.status, string(r.body))
	var created struct {
		Bot botJSON `json:"bot"`
	}
	r.json(t, &created)
	ada := created.Bot.ID

	// 身份
	r = e.do("PUT", "/api/v1/bots/"+ada+"/identity", c, map[string]any{"name": "Ada2", "title": "Ops", "persona": "Runs ops."})
	require.Equal(t, 200, r.status, string(r.body))
	var got botJSON
	r.json(t, &got)
	assert.Equal(t, "Ada2", *got.Name)
	assert.Equal(t, "Ops", *got.Title)
	assert.Equal(t, 400, e.do("PUT", "/api/v1/bots/"+ada+"/identity", c, map[string]any{"title": "x\u0001"}).status)
	assert.Equal(t, 404, e.do("PUT", "/api/v1/bots/bot_nope/identity", c, map[string]any{"name": "x"}).status)
	r = e.do("GET", "/api/v1/settings/assistant-identity", c, nil)
	require.Equal(t, 200, r.status)
	assert.NotContains(t, string(r.body), "Ops", "主 Bot 不受影响")
	r = e.do("PUT", "/api/v1/bots/bot_primary/identity", c, map[string]any{"title": "Chief"})
	require.Equal(t, 200, r.status, string(r.body))
	r = e.do("GET", "/api/v1/settings/assistant-identity", c, nil)
	assert.JSONEq(t, `{"title":"Chief"}`, ownIdentity(t, r.body), "旧路径与 bots/bot_primary 等价")

	// 备忘
	r = e.do("PUT", "/api/v1/bots/"+ada+"/notes", c, map[string]any{"text": "ada notes"})
	require.Equal(t, 200, r.status, string(r.body))
	r = e.do("GET", "/api/v1/bots/"+ada+"/notes", c, nil)
	require.Equal(t, 200, r.status)
	var notes struct {
		Text      string `json:"text"`
		UpdatedAt *int64 `json:"updatedAt"`
	}
	r.json(t, &notes)
	assert.Equal(t, "ada notes", notes.Text)
	assert.NotNil(t, notes.UpdatedAt)
	r = e.do("GET", "/api/v1/bots/bot_primary/notes", c, nil)
	require.Equal(t, 200, r.status)
	notes.Text = "?"
	r.json(t, &notes)
	assert.Equal(t, "", notes.Text)
	assert.Equal(t, 400, e.do("PUT", "/api/v1/bots/"+ada+"/notes", c, map[string]any{"text": strings.Repeat("字", 1501)}).status)
	assert.Equal(t, 404, e.do("GET", "/api/v1/bots/bot_nope/notes", c, nil).status)
	assert.Equal(t, 404, e.do("PUT", "/api/v1/bots/bot_nope/notes", c, map[string]any{"text": "x"}).status)

	// 技能
	svc := bots.New(bots.Config{}, e.st)
	ctx := context.Background()
	_, err := svc.WriteSkill(ctx, ada, "tone", "Ada tone.", "Be terse.", bots.ByBot)
	require.NoError(t, err)
	_, err = svc.WriteSkill(ctx, "bot_primary", "voice", "Primary voice.", "Be kind.", bots.ByBot)
	require.NoError(t, err)
	r = e.do("GET", "/api/v1/bots/"+ada+"/skills", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.Contains(t, string(r.body), `"tone"`)
	assert.NotContains(t, string(r.body), `"voice"`)
	r = e.do("GET", "/api/v1/bots/bot_primary/skills", c, nil)
	require.Equal(t, 200, r.status)
	primary := e.do("GET", "/api/v1/assistant/skills", c, nil)
	assert.JSONEq(t, string(primary.body), string(r.body), "旧路径与 bots/bot_primary 等价")
	r = e.do("GET", "/api/v1/bots/"+ada+"/skills/tone", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.Contains(t, string(r.body), "Be terse.")
	assert.Equal(t, 404, e.do("GET", "/api/v1/bots/"+ada+"/skills/voice", c, nil).status, "别的 Bot 的技能")
	assert.Equal(t, 404, e.do("GET", "/api/v1/bots/bot_nope/skills", c, nil).status)
	require.Equal(t, 204, e.do("DELETE", "/api/v1/bots/"+ada+"/skills/tone", c, nil).status)
	r = e.do("GET", "/api/v1/bots/"+ada+"/skills", c, nil)
	assert.JSONEq(t, `{"skills":[]}`, string(r.body))
	assert.Equal(t, 404, e.do("DELETE", "/api/v1/bots/"+ada+"/skills/tone", c, nil).status)
}
