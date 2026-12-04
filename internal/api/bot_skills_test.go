package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
)

// 设置页的 Bot 技能（M37 D4）：列出现行技能、看某一版与版本列表、删除写墓碑（历史仍可读）。
func TestBotSkillsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	svc := bots.New(bots.Config{}, e.st)
	ctx := context.Background()
	_, err := svc.WriteSkill(ctx, "bot_primary", "tone", "Use for casual replies.", "Be playful.", bots.ByBot)
	require.NoError(t, err)
	_, err = svc.WriteSkill(ctx, "bot_primary", "tone", "Use for casual replies.", "Be brief and playful.", bots.ByOwner)
	require.NoError(t, err)

	r := e.do("GET", "/api/v1/assistant/skills", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var list struct {
		Skills []map[string]any `json:"skills"`
	}
	r.json(t, &list)
	require.Len(t, list.Skills, 1)
	assert.Equal(t, "tone", list.Skills[0]["name"])
	assert.EqualValues(t, 2, list.Skills[0]["version"])
	assert.Equal(t, "owner", list.Skills[0]["createdBy"])

	var detail struct {
		Skill    map[string]any   `json:"skill"`
		Content  string           `json:"content"`
		Versions []map[string]any `json:"versions"`
	}
	r = e.do("GET", "/api/v1/assistant/skills/tone?version=1", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &detail)
	assert.Equal(t, "Be playful.", detail.Content)
	require.Len(t, detail.Versions, 2)
	assert.EqualValues(t, 2, detail.Versions[0]["version"])

	assert.Equal(t, 403, e.do("DELETE", "/api/v1/assistant/skills/tone", h2Cred{cookie: e.webSession()}, nil).status, "写操作要 CSRF")
	require.Equal(t, 204, e.do("DELETE", "/api/v1/assistant/skills/tone", c, nil).status)
	r = e.do("GET", "/api/v1/assistant/skills", c, nil)
	assert.JSONEq(t, `{"skills":[]}`, string(r.body))
	r = e.do("GET", "/api/v1/assistant/skills/tone", c, nil)
	assert.Equal(t, 404, r.status, "已删除的现行版本 → 404")
	r = e.do("GET", "/api/v1/assistant/skills/tone?version=3", c, nil)
	require.Equal(t, 200, r.status)
	var tomb map[string]any
	require.NoError(t, json.Unmarshal(r.body, &tomb))
	assert.Equal(t, true, tomb["skill"].(map[string]any)["deleted"])
	assert.Equal(t, 404, e.do("DELETE", "/api/v1/assistant/skills/tone", c, nil).status)
	assert.Equal(t, 404, e.do("GET", "/api/v1/assistant/skills/nope", c, nil).status)
}
