package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M48：`GET bots/{id}/reach`。主 Bot 用共享电脑（还没启动过：computer 组注「首次启动后出现」）；专职 Bot 改成不用电脑后
// 没有 computer 组、强制项里有 no_computer；密钥只给名字；不存在 → 404。
func TestBotReachREST(t *testing.T) {
	e, _, _ := newComputerREST(t)
	ctx := context.Background()
	const value = "reach-rest-secret-77"
	require.NoError(t, e.st.Q.InsertSecret(ctx, db.InsertSecretParams{ID: "sec_r", Name: "OPENAI_KEY", Mode: "proxy", Secret: true,
		ValueEnc: []byte(value), Hosts: "[]", CreatedAt: 1, UpdatedAt: 1}))
	b, err := bots.New(bots.Config{}, e.st).Create(ctx, bots.CreateParams{Name: new("Scout"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	code, body := e.do("PUT", "/api/v1/bots/"+b.Bot.ID+"/computer/binding", map[string]string{"binding": "none"})
	require.Equal(t, 200, code, string(body))

	get := func(id string) apigen.BotReach {
		t.Helper()
		code, body := e.do("GET", "/api/v1/bots/"+id+"/reach", nil)
		require.Equal(t, 200, code, string(body))
		assert.NotContains(t, string(body), value, "不含凭据值")
		var out apigen.BotReach
		require.NoError(t, json.Unmarshal(body, &out))
		return out
	}
	group := func(r apigen.BotReach, name string) *apigen.BotReachToolGroup {
		for i := range r.ToolGroups {
			if r.ToolGroups[i].Name == name {
				return &r.ToolGroups[i]
			}
		}
		return nil
	}
	keys := func(rs []apigen.BotReachRule) []apigen.BotReachRuleKey {
		var out []apigen.BotReachRuleKey
		for _, r := range rs {
			out = append(out, r.Key)
		}
		return out
	}

	p := get(bots.PrimaryID)
	assert.Equal(t, bots.PrimaryID, p.BotID)
	assert.Equal(t, "shared", deref(p.Computer.Binding))
	assert.Equal(t, "core", p.ToolGroups[0].Name)
	comp := group(p, "computer")
	require.NotNil(t, comp)
	require.NotNil(t, comp.Note)
	assert.Equal(t, apigen.BotReachNoteAfterFirstStart, *comp.Note)
	assert.Equal(t, []string{"OPENAI_KEY"}, p.Secrets.Names)
	assert.Empty(t, p.Secrets.EnvNames)
	assert.Equal(t, apigen.AssistantGateModeAuto, p.Gate.Mode)
	assert.Contains(t, keys(p.Advisory), apigen.ReachComputerActions)
	assert.NotContains(t, keys(p.Enforced), apigen.ReachNoComputer)
	assert.Equal(t, []apigen.BotReachWarning{{Key: apigen.ReachWarnWebOn}}, p.Warn, "缺省设置只有联网开着")

	s := get(b.Bot.ID)
	assert.Equal(t, "none", deref(s.Computer.Binding))
	assert.Nil(t, group(s, "computer"))
	assert.Contains(t, keys(s.Enforced), apigen.ReachNoComputer)
	assert.Equal(t, bots.SkillPattern(b.Bot), s.Skills.Pattern)

	code, body = e.do("GET", "/api/v1/bots/bot_nope/reach", nil)
	assert.Equal(t, 404, code, string(body))
	assert.Equal(t, coord.CodeNotFound, errCode(body))
}
