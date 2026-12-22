package coord

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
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

// Space 换项目（或解绑）时，协调者对旧项目密钥的引用随之删掉：新项目的同名密钥、被旧项目密钥遮住的同名全局密钥，都要主人
// 重新引用才给它；线程级与本来就解析到全局的引用留着。旧线程里的旧项目密钥仍被遮住。
func TestSpaceProjectChangeDropsSecretRefs(t *testing.T) {
	const alphaValue, betaValue = "Zq7-synthetic-alpha-91xKd", "Zq7-synthetic-beta-44pWm"
	const shadowed, shadowing, globalValue, pasted = "Zq7-synthetic-shadowed-1", "Zq7-synthetic-shadowing-2", "Zq7-synthetic-global-3", "Zq7-synthetic-pasted-4"
	for _, to := range []string{"beta", ""} {
		t.Run("换到 "+to, func(t *testing.T) {
			e := newEnv(t, true)
			cs := e.useChatSecrets()
			e.c.SetReadSecrets(cs, nil)
			alpha, beta := e.project("alpha"), e.project("beta")
			sp := e.space("s", alpha)
			chat := e.spaceChat(sp)
			named := func(scope, project, name, value string) secrets.ChatCreate {
				return secrets.ChatCreate{Value: value, Scope: scope, Name: name, ProjectID: project}
			}
			for _, req := range []secrets.ChatCreate{
				named(secrets.ChatScopeProject, beta, "deploy-key", betaValue),
				named(secrets.ChatScopeGlobal, "", "both-key", shadowed),
			} {
				_, _, err := cs.Create(e.ctx, req)
				require.NoError(t, err)
			}
			e.refer(cs, chat, named(secrets.ChatScopeProject, alpha, "deploy-key", alphaValue))
			for _, req := range []secrets.ChatCreate{
				named(secrets.ChatScopeProject, alpha, "both-key", shadowing),
				named(secrets.ChatScopeGlobal, "", "global-key", globalValue),
				{Value: pasted, Scope: secrets.ChatScopeThread, ThreadID: chat.ID},
			} {
				meta, _, err := cs.Create(e.ctx, req)
				require.NoError(t, err)
				_, err = cs.ThreadSecrets(e.ctx, chat.ID, []string{meta.ID})
				require.NoError(t, err)
			}
			held := func(mentions ...string) []string {
				t.Helper()
				vals, err := cs.ThreadSecrets(e.ctx, chat.ID, mentions)
				require.NoError(t, err)
				var out []string
				for _, v := range vals {
					out = append(out, v.Value)
				}
				return out
			}
			before := []string{alphaValue, shadowing, globalValue, pasted}
			require.ElementsMatch(t, before, held())
			old := e.workIn(sp, "w")
			e.entry(old.ID, "", "assistant", "key is "+alphaValue, "stop", "", 1)

			_, err := e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{Name: new("renamed"), ProjectID: &alpha})
			require.NoError(t, err)
			require.ElementsMatch(t, before, held(), "没换项目时引用不动")

			project := map[string]string{"beta": beta}[to]
			_, err = e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ProjectID: &project})
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{globalValue, pasted}, held())

			r := e.call(chat, ToolReadThread, `{"threadId":"`+old.ID+`"}`, true)
			require.False(t, r.IsError, r.Text)
			assert.NotContains(t, r.Text, alphaValue)
			assert.Contains(t, r.Text, "[REDACTED:deploy-key]")

			// 换回原项目也要重新引用；重新引用后按当前项目解析
			if to == "beta" {
				assert.ElementsMatch(t, []string{globalValue, pasted, betaValue}, held("deploy-key"))
			}
			_, err = e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ProjectID: &alpha})
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{globalValue, pasted}, held())
		})
	}
}

// 引用原本解析到全局密钥，而新项目有同名密钥：项目优先于全局，留着引用就会改指新项目的密钥，所以同样要主人重新引用。
// 新项目没有同名密钥时引用保留。
func TestSpaceProjectChangeDropsShadowedGlobalRefs(t *testing.T) {
	const globalValue, betaValue, otherValue = "Zq7-synthetic-global-3", "Zq7-synthetic-beta-44pWm", "Zq7-synthetic-other-5"
	e := newEnv(t, true)
	cs := e.useChatSecrets()
	alpha, beta := e.project("alpha"), e.project("beta")
	sp := e.space("s", alpha)
	chat := e.spaceChat(sp)
	e.refer(cs, chat, secrets.ChatCreate{Value: globalValue, Scope: secrets.ChatScopeGlobal, Name: "shared-key"})
	for _, req := range []secrets.ChatCreate{
		{Value: otherValue, Scope: secrets.ChatScopeGlobal, Name: "other-key"},
		{Value: betaValue, Scope: secrets.ChatScopeProject, Name: "shared-key", ProjectID: beta},
	} {
		_, _, err := cs.Create(e.ctx, req)
		require.NoError(t, err)
	}
	held := func(mentions ...string) []string {
		t.Helper()
		vals, err := cs.ThreadSecrets(e.ctx, chat.ID, mentions)
		require.NoError(t, err)
		var out []string
		for _, v := range vals {
			out = append(out, v.Value)
		}
		return out
	}
	require.ElementsMatch(t, []string{globalValue, otherValue}, held("other-key"))
	_, err := e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ProjectID: &beta})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{otherValue}, held(), "新项目的同名密钥不能未经重新引用就给协调者")
	assert.ElementsMatch(t, []string{otherValue, betaValue}, held("shared-key"), "重新引用后按新项目解析")
}
