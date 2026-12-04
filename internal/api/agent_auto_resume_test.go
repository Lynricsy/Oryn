package api_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

const agentAutoResumePath = "/api/v1/settings/agent-auto-resume"

// issue #9：agent 崩溃后自动续跑的全局开关。
func TestAgentAutoResumeSettingsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)

	assert.Equal(t, 401, e.do("GET", agentAutoResumePath, h2Cred{}, nil).status)
	assert.Equal(t, 403, e.do("PUT", agentAutoResumePath, h2Cred{cookie: e.webSession()}, map[string]any{"enabled": false}).status)

	// 尚无所有者：GET 给缺省值（开启），PUT 409
	r := e.do("GET", agentAutoResumePath, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"enabled":true}`, string(r.body))
	assert.Equal(t, 409, e.do("PUT", agentAutoResumePath, c, map[string]any{"enabled": false}).status)

	require.NoError(t, e.st.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	r = e.do("GET", agentAutoResumePath, c, nil)
	assert.JSONEq(t, `{"enabled":true}`, string(r.body), "新所有者的缺省值")

	for _, on := range []bool{false, true, false} {
		r = e.do("PUT", agentAutoResumePath, c, map[string]any{"enabled": on})
		require.Equal(t, 200, r.status, string(r.body))
		r = e.do("GET", agentAutoResumePath, c, nil)
		require.Equal(t, 200, r.status)
		var got struct{ Enabled bool }
		r.json(t, &got)
		assert.Equal(t, on, got.Enabled)
	}

	// 缺 enabled、null 或非布尔：400 且不写库
	for _, bad := range []map[string]any{{}, {"enabled": nil}, {"enabled": "true"}} {
		r = e.do("PUT", agentAutoResumePath, c, bad)
		assert.Equal(t, 400, r.status, "%v: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	r = e.do("GET", agentAutoResumePath, c, nil)
	assert.JSONEq(t, `{"enabled":false}`, string(r.body), "被拒的请求不写库")
}

// 项目覆盖：省略 = 继承（视图里省略）；PATCH 省略不改、null 改回继承、非布尔 400。
func TestProjectAgentAutoResumeAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	var p struct {
		ID              string
		AgentAutoResume *bool
	}

	r := e.do("POST", "/api/v1/projects", c, map[string]any{"name": "inherit"})
	require.Equal(t, 201, r.status, string(r.body))
	assert.NotContains(t, string(r.body), `"agentAutoResume"`)

	r = e.do("POST", "/api/v1/projects", c, map[string]any{"name": "p", "agentAutoResume": false})
	require.Equal(t, 201, r.status, string(r.body))
	r.json(t, &p)
	require.NotNil(t, p.AgentAutoResume)
	assert.False(t, *p.AgentAutoResume)

	url := "/api/v1/projects/" + p.ID
	stored := func() *bool {
		row, err := e.st.Q.GetProject(context.Background(), p.ID)
		require.NoError(t, err)
		return row.AgentAutoResume
	}

	// 未涉及 agentAutoResume 的更新不动它
	r = e.do("PATCH", url, c, map[string]any{"color": "red"})
	require.Equal(t, 200, r.status, string(r.body))
	require.NotNil(t, stored())
	assert.False(t, *stored())

	r = e.do("PATCH", url, c, map[string]any{"agentAutoResume": true})
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p)
	require.NotNil(t, p.AgentAutoResume)
	assert.True(t, *p.AgentAutoResume)

	r = e.do("PATCH", url, c, map[string]any{"agentAutoResume": "off"})
	assert.Equal(t, 400, r.status, string(r.body))
	assert.Equal(t, "invalid_request", r.code(t))
	require.NotNil(t, stored())
	assert.True(t, *stored(), "被拒的请求不写库")

	// null：改回继承全局
	r = e.do("PATCH", url, c, map[string]any{"agentAutoResume": nil})
	require.Equal(t, 200, r.status, string(r.body))
	assert.NotContains(t, string(r.body), `"agentAutoResume"`)
	assert.Nil(t, stored())
}
