package coord

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/secrets"
)

// Space 协调者能解析到所属项目的密钥：转交同样拒绝；别的项目的密钥它解析不到，目标线程也不因转交得到。
func TestSecretHandoffSpaceProject(t *testing.T) {
	logs := captureLogs(t)
	e := newEnv(t, true)
	cs := e.useChatSecrets()
	alpha, beta := e.project("alpha"), e.project("beta")
	chat := e.spaceChat(e.space("Alpha", alpha))
	outside := e.work("outside")
	id := e.refer(cs, chat, secrets.ChatCreate{Value: handoffValue, Scope: secrets.ChatScopeProject, Name: "deploy-key", ProjectID: alpha})
	_, _, err := cs.Create(e.ctx, secrets.ChatCreate{Value: "beta-only-value", Scope: secrets.ChatScopeProject, Name: "beta-key", ProjectID: beta})
	require.NoError(t, err)

	for name, args := range map[string]any{
		ToolCreateThread: map[string]any{"prompt": "x " + handoffValue},
		ToolSendMessage:  map[string]any{"threadId": outside.ID, "message": "x " + handoffValue},
		ToolSetSchedule:  map[string]any{"action": "set", "mode": "new_thread", "name": "n", "kind": "every", "every": "1h", "prompt": "x " + handoffValue},
	} {
		res := e.call(chat, name, toolArgs(t, args), true)
		assert.True(t, strings.HasPrefix(res.Text, CodeForbidden), "%s: %s", name, res.Text)
	}
	assert.Empty(t, e.actions())
	assert.Empty(t, e.tablesCarrying(handoffValue))
	assert.False(t, carriesValue(logs.String(), handoffValue))

	vals, err := cs.ThreadSecrets(e.ctx, chat.ID, []string{"beta-key"})
	require.NoError(t, err)
	assert.Len(t, vals, 1, "别的项目的密钥解析不到")
	vals, err = cs.ThreadSecrets(e.ctx, outside.ID, []string{id})
	require.NoError(t, err)
	assert.Empty(t, vals, "项目外的目标线程解析不到")
}
