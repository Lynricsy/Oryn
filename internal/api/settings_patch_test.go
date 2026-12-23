package api_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/research"
)

// PATCH 只改出现的字段：另一台设备刚存的其它字段留着；null 清除可清除的字段；PUT 仍是整体替换。
func TestSettingsPatchKeepsOtherFields(t *testing.T) {
	e, _ := newCoordEnv(t)
	e.apiSrv.Research = &api.ResearchDeps{Service: research.New(research.Config{Store: e.st, Host: e.coordSvc})}
	do := func(method, path string, in, out any) {
		t.Helper()
		code, body := e.do(method, path, in)
		require.Equal(t, 200, code, string(body))
		require.NoError(t, json.Unmarshal(body, out))
	}

	t.Run("assistant", func(t *testing.T) {
		const path = "/api/v1/settings/assistant"
		var out apigen.AssistantSettings
		do("PATCH", path, map[string]any{"systemPrompt": "只说中文", "model": map[string]any{"provider": "acme", "id": "big"},
			"computer": map[string]any{"provider": "local", "orbType": "small"}}, &out)
		out = apigen.AssistantSettings{}
		do("PATCH", path, map[string]any{"webAccess": false}, &out)
		assert.False(t, out.WebAccess)
		require.NotNil(t, out.SystemPrompt)
		assert.Equal(t, "只说中文", *out.SystemPrompt)
		assert.Equal(t, &apigen.ModelRef{Provider: "acme", ID: "big"}, out.Model)

		out = apigen.AssistantSettings{}
		do("PATCH", path, map[string]any{"model": nil, "computer": map[string]any{"provider": "docker"}}, &out)
		assert.Nil(t, out.Model, "null 清除")
		assert.Nil(t, out.Computer.OrbType, "对象整个替换")
		assert.NotNil(t, out.SystemPrompt)

		out = apigen.AssistantSettings{}
		do("PUT", path, map[string]any{"webAccess": true, "disabledMcpServers": []string{}, "computer": map[string]any{}}, &out)
		assert.Nil(t, out.SystemPrompt, "PUT 省略 = 清除")
	})

	t.Run("research", func(t *testing.T) {
		const path = "/api/v1/assistant/research/settings"
		var out apigen.ResearchSettingsEnvelope
		do("PATCH", path, map[string]any{"preferences": "只看官方来源", "mcpTools": map[string]any{"mail": []string{"list"}, "cal": []string{"get"}}}, &out)
		out = apigen.ResearchSettingsEnvelope{}
		do("PATCH", path, map[string]any{"enabled": true, "mcpTools": map[string]any{"cal": []string{"get"}}}, &out)
		assert.True(t, out.Settings.Enabled)
		assert.Equal(t, "只看官方来源", out.Settings.Preferences)
		assert.Equal(t, map[string][]string{"cal": {"get"}}, out.Settings.McpTools)
	})

	t.Run("gate", func(t *testing.T) {
		const path = "/api/v1/assistant/gate"
		var out apigen.AssistantGate
		do("PUT", path, gateSettingsBody(), &out)
		out = apigen.AssistantGate{}
		do("PATCH", path, map[string]any{"mode": "auto"}, &out)
		assert.Equal(t, apigen.AssistantGateMode("auto"), out.Settings.Mode)
		assert.Equal(t, "Alice (alice@example.com) is my accountant.", out.Settings.Environment)
		assert.Len(t, out.Settings.AllowInstructions, 2)
		assert.Len(t, out.Settings.ToolRules, 2)
		assert.Equal(t, 20, out.Settings.QuotaHourly)
	})

	t.Run("proactive", func(t *testing.T) {
		const path = "/api/v1/assistant/proactive"
		var out apigen.ProactiveSettingsEnvelope
		do("PATCH", path, map[string]any{"preferences": "只提跟钱有关的事"}, &out)
		out = apigen.ProactiveSettingsEnvelope{}
		do("PATCH", path, map[string]any{"normalDaily": 0}, &out)
		assert.Equal(t, apigen.ProactiveSettings{NormalDaily: 0, UrgentDaily: 3, FollowupDaily: 1, Preferences: "只提跟钱有关的事"}, out.Settings)
	})
}

// 不合法的 PATCH → 400，已存的设置不动。
func TestSettingsPatchRejectsInvalid(t *testing.T) {
	e, _ := newCoordEnv(t)
	const path = "/api/v1/assistant/proactive"
	for name, in := range map[string]any{
		"越界":   map[string]any{"normalDaily": 51},
		"未知字段": map[string]any{"normalDaly": 1},
		"类型不对": map[string]any{"normalDaily": "1"},
		"不可清除": map[string]any{"preferences": nil},
		"不是对象": []int{1},
		"null": json.RawMessage("null"),
	} {
		code, body := e.do("PATCH", path, in)
		assert.Equal(t, 400, code, name)
		assert.Equal(t, "invalid_request", errCode(body), name)
	}
	code, body := e.do("GET", path, nil)
	require.Equal(t, 200, code)
	var env apigen.ProactiveSettingsEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, apigen.ProactiveSettings{NormalDaily: 4, UrgentDaily: 3, FollowupDaily: 1}, env.Settings)
}
