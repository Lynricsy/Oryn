package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M38 第 3a 节：ProjectPatch.untrustedCredentials 整体替换项目的不可信凭据白名单——只接受完整网页会话与全局助手，
// 设备令牌、App 会话与恢复会话回 403；校验、规整后存库，视图恒带出（缺省空数组）；省略不改，空数组清空。
func TestProjectUntrustedCredentials(t *testing.T) {
	e := newTokenEnv(t)
	ctx := context.Background()
	prj := ids.New("prj")
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "app", CreatedAt: 1, UpdatedAt: 1}))
	sess := e.webSession()
	path := "/api/v1/projects/" + prj
	view := func(r h2Resp) []apigen.UntrustedCredential {
		t.Helper()
		require.Equal(t, http.StatusOK, r.status, string(r.body))
		var p apigen.Project
		r.json(t, &p)
		require.NotNil(t, p.UntrustedCredentials, "视图恒带出")
		return p.UntrustedCredentials
	}
	assert.Empty(t, view(e.do("GET", path, web(sess), nil)))

	_, devTok, err := auth.CreateDevice(ctx, e.st, "cli", "cli", "")
	require.NoError(t, err)
	body := map[string]any{"untrustedCredentials": []map[string]string{{"kind": "env", "name": "G"}}}
	r := e.do("PATCH", path, h2Cred{bearer: devTok}, body)
	assert.Equal(t, http.StatusForbidden, r.status, "设备令牌不能放宽凭据边界")
	r = e.do("PATCH", path, h2Cred{bearer: devTok}, map[string]any{"name": "renamed"})
	assert.Equal(t, http.StatusOK, r.status, "其它字段照旧接受设备令牌")

	r = e.do("PATCH", path, web(sess), map[string]any{"untrustedCredentials": []map[string]string{
		{"kind": "git_host", "name": " Git.Example.com "}, {"kind": "env", "name": "G"}, {"kind": "memory", "name": "x"}, {"kind": "env", "name": "G"},
	}})
	want := []apigen.UntrustedCredential{
		{Kind: apigen.UntrustedCredentialKindEnv, Name: "G"},
		{Kind: apigen.UntrustedCredentialKindGitHost, Name: "git.example.com"},
		{Kind: apigen.UntrustedCredentialKindMemory, Name: ""},
	}
	assert.Equal(t, want, view(r))
	assert.Equal(t, want, view(e.do("PATCH", path, web(sess), map[string]any{"name": "again"})), "省略不改")

	for _, bad := range []any{
		[]map[string]string{{"kind": "ssh", "name": "x"}},
		[]map[string]string{{"kind": "env", "name": "  "}},
	} {
		r = e.do("PATCH", path, web(sess), map[string]any{"untrustedCredentials": bad})
		assert.Equal(t, http.StatusBadRequest, r.status, "%v: %s", bad, r.body)
	}

	status, _, out, _ := e.in.Do(ctx, "T-x", "PATCH", path, "application/json", []byte(`{"untrustedCredentials":[{"kind":"project_env","name":"P"}]}`), 1<<20)
	require.Equal(t, http.StatusOK, status, string(out))
	assert.Equal(t, []apigen.UntrustedCredential{{Kind: apigen.UntrustedCredentialKindProjectEnv, Name: "P"}}, view(e.do("GET", path, web(sess), nil)), "全局助手（经确认卡）可以修改")

	assert.Empty(t, view(e.do("PATCH", path, web(sess), map[string]any{"untrustedCredentials": []any{}})), "空数组清空")
	row, err := e.st.Q.GetProject(ctx, prj)
	require.NoError(t, err)
	assert.Equal(t, "[]", row.UntrustedCredentials)
}
