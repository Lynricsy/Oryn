package api_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M55：主动设置的 REST：缺省值；整体替换后读回一致；改两次偏好后有一版历史；越界 → 400。
func TestProactiveSettingsAPI(t *testing.T) {
	e, _ := newCoordEnv(t)
	code, body := e.do("GET", "/api/v1/assistant/proactive", nil)
	require.Equal(t, 200, code, string(body))
	var env apigen.ProactiveSettingsEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, apigen.ProactiveSettings{NormalDaily: 4, UrgentDaily: 3, FollowupDaily: 1}, env.Settings)

	put := map[string]any{"normalDaily": 2, "urgentDaily": 1, "followupDaily": 0, "preferences": "只提跟钱有关的事"}
	code, body = e.do("PUT", "/api/v1/assistant/proactive", put)
	require.Equal(t, 200, code, string(body))
	put["preferences"] = "什么都别主动提"
	code, _ = e.do("PUT", "/api/v1/assistant/proactive", put)
	require.Equal(t, 200, code)
	code, body = e.do("GET", "/api/v1/assistant/proactive", nil)
	require.Equal(t, 200, code)
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, apigen.ProactiveSettings{NormalDaily: 2, UrgentDaily: 1, FollowupDaily: 0, Preferences: "什么都别主动提"}, env.Settings)
	assert.NotNil(t, env.PreferencesUpdatedAt)

	code, body = e.do("GET", "/api/v1/assistant/proactive/versions", nil)
	require.Equal(t, 200, code)
	var vs apigen.ProactivePrefsVersionList
	require.NoError(t, json.Unmarshal(body, &vs))
	require.Len(t, vs.Items, 1)
	assert.Equal(t, "只提跟钱有关的事", vs.Items[0].Text)
	assert.Equal(t, apigen.ProactivePrefsByOwner, vs.Items[0].By)

	code, body = e.do("PUT", "/api/v1/assistant/proactive", map[string]any{"normalDaily": 51, "urgentDaily": 1, "followupDaily": 0, "preferences": ""})
	assert.Equal(t, 400, code)
	assert.Equal(t, "invalid_request", errCode(body))
}
