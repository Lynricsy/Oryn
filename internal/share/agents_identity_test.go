package share_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (e *env) agentAvatar(name, img string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.UpsertAgentAvatar(e.ctx, db.UpsertAgentAvatarParams{Name: name, AvatarImage: &img, UpdatedAt: 1}))
}

func taskCall(args map[string]any) map[string]any {
	return map[string]any{"type": "message", "message": map[string]any{
		"role":    "assistant",
		"content": []any{map[string]any{"type": "toolCall", "id": "tc", "name": "task", "arguments": args}},
	}}
}

// 分享身份带上分支上 task 调用用到且设了头像的子 agent：没设头像的（reviewer）、没用到的（sonic）都不出现；
// 快照创建时固化，之后换头像不影响快照、实时跟随。
func TestShareIdentityAgents(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "Agents", nil)
	e.add(tid, "s1.jsonl", "u1", "", "message", msg("user", "go"))
	e.add(tid, "s1.jsonl", "a1", "u1", "message", taskCall(map[string]any{
		"tasks": []any{map[string]any{"agent": "scout", "task": "x"}, map[string]any{"agent": "reviewer", "task": "y"}},
	}))
	e.add(tid, "s1.jsonl", "a2", "a1", "message", taskCall(map[string]any{"task": "z"}))
	e.leaf(tid, "a2")
	e.agentAvatar("scout", "data:image/png;base64,SCOUT-v1")
	e.agentAvatar("task", "data:image/png;base64,TASK-v1")
	e.agentAvatar("sonic", "data:image/png;base64,SONIC-v1")

	snap, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeSnapshot})
	require.NoError(t, err)
	live, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)

	sid, err := e.svc.PublicIdentity(e.ctx, snap.Slug)
	require.NoError(t, err)
	require.Len(t, sid.Agents, 2)
	assert.Equal(t, "scout", sid.Agents[0].Name)
	assert.Equal(t, "data:image/png;base64,SCOUT-v1", *sid.Agents[0].AvatarImage)
	assert.Equal(t, "task", sid.Agents[1].Name, "没写 agent 的任务算作 task")
	assert.NotContains(t, identityJSON(t, sid), "SONIC", "没用到的 agent 头像不出网")

	e.agentAvatar("scout", "data:image/png;base64,SCOUT-v2")
	sid2, err := e.svc.PublicIdentity(e.ctx, snap.Slug)
	require.NoError(t, err)
	assert.Equal(t, identityJSON(t, sid), identityJSON(t, sid2), "快照固化")
	lid, err := e.svc.PublicIdentity(e.ctx, live.Slug)
	require.NoError(t, err)
	require.NotEmpty(t, lid.Agents)
	assert.Equal(t, "data:image/png;base64,SCOUT-v2", *lid.Agents[0].AvatarImage)
}

func (e *env) userAvatar(img string) {
	e.t.Helper()
	_, err := e.st.DB.Exec(`INSERT OR IGNORE INTO owner (id, display_name, user_handle, created_at) VALUES (1, 'me', x'01', 1)`)
	require.NoError(e.t, err)
	_, err = e.st.Q.SetOwnerUserIdentity(e.ctx, db.SetOwnerUserIdentityParams{UserAvatarImage: &img})
	require.NoError(e.t, err)
}

func advisorMsg() map[string]any {
	return map[string]any{"customType": "advisor", "content": "<advisory>check</advisory>", "display": true}
}

// 分享身份带上用户头像与顾问头像（对话里出现了顾问消息时）：快照固化；升级前固化的快照（没有 rev）按当前设置补上这两项。
func TestShareIdentityUserAndAdvisor(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "Advisor", nil)
	e.add(tid, "s1.jsonl", "u1", "", "message", msg("user", "go"))
	e.add(tid, "s1.jsonl", "c1", "u1", "custom_message", advisorMsg())
	e.add(tid, "s1.jsonl", "a1", "c1", "message", msg("assistant", "ok"))
	e.leaf(tid, "a1")
	e.userAvatar("data:image/png;base64,USER-v1")
	e.agentAvatar("advisor", "data:image/png;base64,ADVISOR-v1")

	snap, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeSnapshot})
	require.NoError(t, err)
	sid, err := e.svc.PublicIdentity(e.ctx, snap.Slug)
	require.NoError(t, err)
	require.NotNil(t, sid.User)
	assert.Equal(t, "data:image/png;base64,USER-v1", *sid.User.AvatarImage)
	require.Len(t, sid.Agents, 1)
	assert.Equal(t, "advisor", sid.Agents[0].Name)

	e.userAvatar("data:image/png;base64,USER-v2")
	sid2, err := e.svc.PublicIdentity(e.ctx, snap.Slug)
	require.NoError(t, err)
	assert.Equal(t, identityJSON(t, sid), identityJSON(t, sid2), "快照固化")

	// 升级前的身份行：只有 roles，没有 rev
	_, err = e.st.DB.Exec(`UPDATE thread_share_identities SET payload = '{"roles":[]}'`)
	require.NoError(t, err)
	old, err := e.svc.PublicIdentity(e.ctx, snap.Slug)
	require.NoError(t, err)
	require.NotNil(t, old.User, "升级前的快照按当前设置补上用户头像")
	assert.Equal(t, "data:image/png;base64,USER-v2", *old.User.AvatarImage)
	require.Len(t, old.Agents, 1, "出现了顾问消息，补上顾问头像")
	assert.Equal(t, "advisor", old.Agents[0].Name)

	// 快照创建后顾问条目被改写：不再是公开内容，旧快照补齐时不带顾问
	_, err = e.st.DB.Exec(`UPDATE entries SET payload = CAST(? AS BLOB) WHERE thread_id = ? AND entry_id = 'c1'`,
		`{"customType":"advisor","content":"<advisory>rewritten</advisory>","display":true}`, tid)
	require.NoError(t, err)
	rewritten, err := e.svc.PublicIdentity(e.ctx, snap.Slug)
	require.NoError(t, err)
	assert.Empty(t, rewritten.Agents, "改写过的条目不在快照的公开面上")

	// 没有公开的顾问消息不带顾问头像：没有顾问消息、隐藏的顾问消息、只在嵌套字段里出现 customType
	e.thread("T-plain", "Plain", nil)
	e.add("T-plain", "s1.jsonl", "u1", "", "message", msg("user", "go"))
	hidden := advisorMsg()
	hidden["display"] = false
	e.add("T-plain", "s1.jsonl", "c1", "u1", "custom_message", hidden)
	e.add("T-plain", "s1.jsonl", "c2", "c1", "custom_message", map[string]any{
		"customType": "other", "display": true, "content": "x", "details": map[string]any{"customType": "advisor"},
	})
	e.leaf("T-plain", "c2")
	plain, err := e.svc.Create(e.ctx, "T-plain", share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)
	pid, err := e.svc.PublicIdentity(e.ctx, plain.Slug)
	require.NoError(t, err)
	assert.Empty(t, pid.Agents)
}
