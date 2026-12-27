package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
)

// TestE2EAssistantIdentity：M41 设置里保存助手身份读写主 Bot（含头衔与 persona），并推送 assistant.identity.changed。
func TestE2EAssistantIdentity(t *testing.T) {
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	ws := s.dial()
	var got map[string]any
	s.rest("PUT", "/api/v1/settings/assistant-identity", map[string]any{"name": "酒狐", "title": "工程搭档", "duties": " 巡检服务器。 ", "persona": "  说话简短。\n先给结论。  "}, &got, 200)
	assert.Equal(t, "fox", got["avatarCharacter"], "没设过头像是白狐")
	delete(got, "avatarCharacter")
	delete(got, "avatarImage")
	assert.Equal(t, map[string]any{"name": "酒狐", "title": "工程搭档", "duties": "巡检服务器。", "persona": "说话简短。\n先给结论。"}, got)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "assistant.identity.changed" })

	s.rest("GET", "/api/v1/settings/assistant-identity", nil, &got, 200)
	assert.Equal(t, "工程搭档", got["title"])
	b, err := s.srv.Store.Q.GetPrimaryBot(t.Context())
	require.NoError(t, err)
	require.NotNil(t, b.Name)
	assert.Equal(t, "酒狐", *b.Name)
	assert.Equal(t, "说话简短。\n先给结论。", b.Persona)
}
