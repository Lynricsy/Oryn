package api_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ifUpdatedAt：两个页面都从同一版开始改，后保存的一方收到 409 而不是盖掉前一方；换成新的 updatedAt 后可以保存。
func TestUpdateProjectIfUpdatedAt(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	var p struct {
		ID, SetupScript, ResumeScript string
		UpdatedAt                     int64
	}
	r := e.do("POST", "/api/v1/projects", c, map[string]any{"name": "p"})
	require.Equal(t, 201, r.status, string(r.body))
	r.json(t, &p)
	url := "/api/v1/projects/" + p.ID
	opened := p.UpdatedAt

	// 紧接着新建就改（可能落在同一毫秒）：updatedAt 仍然变大
	r = e.do("PATCH", url, c, map[string]any{"setupScript": "first", "ifUpdatedAt": opened})
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p)
	require.Greater(t, p.UpdatedAt, opened)

	r = e.do("PATCH", url, c, map[string]any{"setupScript": "second", "ifUpdatedAt": opened})
	require.Equal(t, 409, r.status, string(r.body))
	assert.Equal(t, "project_changed", r.code(t))
	r = e.do("GET", url, c, nil)
	r.json(t, &p)
	assert.Equal(t, "first", p.SetupScript, "被拒的请求不写库")

	r = e.do("PATCH", url, c, map[string]any{"resumeScript": "warm", "ifUpdatedAt": p.UpdatedAt})
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p)
	assert.Equal(t, "first", p.SetupScript)
	assert.Equal(t, "warm", p.ResumeScript)

	// 省略 = 不检查
	assert.Equal(t, 200, e.do("PATCH", url, c, map[string]any{"color": "red"}).status)
}
