package api_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 对话密钥 REST：值从不回显；同值复用（reused）；同名不同值 409 chat_secret_exists、overwrite 覆盖；名字规范化与保留前缀；
// 列表按作用域（全局 + 给定项目）；删除按作用域；项目 / 线程不存在 404。
func TestChatSecretsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)

	r := e.do("POST", "/api/v1/projects", c, map[string]any{"name": "demo"})
	require.Equal(t, 201, r.status, string(r.body))
	var p struct{ ID string }
	r.json(t, &p)
	_, err := e.st.DB.ExecContext(context.Background(), `INSERT INTO threads (id, project_id, title_source, state, state_changed_at,
		session_dir, created_at, updated_at, kind) VALUES ('T-1', ?, 'auto', 'idle', 0, '/a', 1, 1, 'work')`, p.ID)
	require.NoError(t, err)

	type secret struct {
		ID        string
		Scope     string
		ProjectID *string
		ThreadID  *string
		Label     *string
		Length    int
	}
	type created struct {
		Secret secret
		Reused bool
	}
	post := func(body map[string]any) (h2Resp, created) {
		t.Helper()
		r := e.do("POST", "/api/v1/chat-secrets", c, body)
		var out created
		if r.status == 201 {
			r.json(t, &out)
			assert.NotContains(t, string(r.body), body["value"], "值从不回显")
		}
		return r, out
	}

	// 线程级：缺省作用域，绑定到给出的线程；同线程同值复用
	r, th := post(map[string]any{"value": "ghp_threadvalue", "threadId": "T-1", "label": "GitHub token"})
	require.Equal(t, 201, r.status, string(r.body))
	assert.Regexp(t, `^e-[0-9a-z]{6}$`, th.Secret.ID)
	assert.Equal(t, "thread", th.Secret.Scope)
	require.NotNil(t, th.Secret.ThreadID)
	assert.Equal(t, "T-1", *th.Secret.ThreadID)
	require.NotNil(t, th.Secret.Label)
	assert.Equal(t, len("ghp_threadvalue"), th.Secret.Length)
	assert.False(t, th.Reused)
	r, again := post(map[string]any{"value": "ghp_threadvalue", "threadId": "T-1"})
	require.Equal(t, 201, r.status, string(r.body))
	assert.True(t, again.Reused)
	assert.Equal(t, th.Secret.ID, again.Secret.ID)

	// 命名：名字规范化；同名不同值 409，overwrite 覆盖
	r, g := post(map[string]any{"value": "global-value", "scope": "global", "name": "  My API Key "})
	require.Equal(t, 201, r.status, string(r.body))
	assert.Equal(t, "my-api-key", g.Secret.ID)
	r, _ = post(map[string]any{"value": "different", "scope": "global", "name": "my-api-key"})
	assert.Equal(t, 409, r.status, string(r.body))
	assert.Equal(t, "chat_secret_exists", r.code(t))
	r, ow := post(map[string]any{"value": "different", "scope": "global", "name": "my-api-key", "overwrite": true})
	require.Equal(t, 201, r.status, string(r.body))
	assert.Equal(t, "my-api-key", ow.Secret.ID)
	assert.False(t, ow.Reused)

	// 项目作用域；同值时项目的先于全局复用
	r, ps := post(map[string]any{"value": "different", "scope": "project", "name": "proj", "projectId": p.ID})
	require.Equal(t, 201, r.status, string(r.body))
	assert.True(t, ps.Reused, "同值的全局密钥已存在：复用它")
	assert.Equal(t, "my-api-key", ps.Secret.ID)
	r, ps = post(map[string]any{"value": "proj-only", "scope": "project", "name": "proj", "projectId": p.ID})
	require.Equal(t, 201, r.status, string(r.body))
	require.NotNil(t, ps.Secret.ProjectID)
	assert.Equal(t, p.ID, *ps.Secret.ProjectID)
	r, reuse := post(map[string]any{"value": "proj-only", "threadId": "T-1"})
	require.Equal(t, 201, r.status, string(r.body))
	assert.True(t, reuse.Reused, "线程的项目推出项目密钥")
	assert.Equal(t, "project", reuse.Secret.Scope)

	for _, bad := range []map[string]any{
		{"value": ""},
		{"value": "v", "scope": "global"},
		{"value": "v", "scope": "global", "name": "!!!"},
		{"value": "v", "scope": "global", "name": "e-abc123"},
		{"value": "v", "scope": "project", "name": "x"},
		{"value": "v", "scope": "nope"},
	} {
		r, _ := post(bad)
		assert.Equal(t, 400, r.status, "%v: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	r, _ = post(map[string]any{"value": "v", "scope": "project", "name": "x", "projectId": "prj_01JNOPE0000000000000000000"})
	assert.Equal(t, 404, r.status, string(r.body))
	r, _ = post(map[string]any{"value": "v", "threadId": "T-nope"})
	assert.Equal(t, 404, r.status, string(r.body))

	// 列表：只有命名密钥，全局 + 给定项目
	list := func(q string) []secret {
		t.Helper()
		r := e.do("GET", "/api/v1/chat-secrets"+q, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		assert.NotContains(t, string(r.body), "proj-only")
		assert.NotContains(t, string(r.body), "different")
		var out struct{ Secrets []secret }
		r.json(t, &out)
		return out.Secrets
	}
	gl := list("")
	require.Len(t, gl, 1)
	assert.Equal(t, "my-api-key", gl[0].ID)
	all := list("?projectId=" + p.ID)
	require.Len(t, all, 2)
	assert.ElementsMatch(t, []string{"my-api-key", "proj"}, []string{all[0].ID, all[1].ID})

	// 删除：scope 缺省 global；project 必须带 projectId；不存在 404
	assert.Equal(t, 400, e.do("DELETE", "/api/v1/chat-secrets/proj?scope=project", c, nil).status)
	assert.Equal(t, 404, e.do("DELETE", "/api/v1/chat-secrets/proj", c, nil).status)
	assert.Equal(t, 204, e.do("DELETE", "/api/v1/chat-secrets/proj?scope=project&projectId="+p.ID, c, nil).status)
	assert.Equal(t, 204, e.do("DELETE", "/api/v1/chat-secrets/my-api-key", c, nil).status)
	assert.Equal(t, 204, e.do("DELETE", "/api/v1/chat-secrets/"+th.Secret.ID+"?scope=thread", c, nil).status)
	assert.Empty(t, list("?projectId="+p.ID))
}
