package api_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/links"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestProjectLinksAPI 覆盖 M53 关联接口：新建（带反向）、错误码到 HTTP 状态的映射、列表两侧、只删一个方向、两端各推一次变更。
func TestProjectLinksAPI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	var changed []string
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Links = &api.LinksDeps{Service: links.New(links.Config{Changed: func(id string) { changed = append(changed, id) }}, st)}
	e := &h2Env{t: t, st: st, dataDir: dir}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(e.srv.Close)
	c := h2DeviceToken(t, e)

	for _, p := range []struct{ id, name, repo string }{
		{"prj_a", "alpha", "https://github.com/acme/alpha"}, {"prj_b", "beta", "https://github.com/acme/beta"},
		{"prj_c", "gamma", "https://github.com/acme/gamma"}, {"prj_n", "none", ""},
	} {
		var repo *string
		if p.repo != "" {
			repo = &p.repo
		}
		require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: p.id, Name: p.name, RepoUrl: repo, CreatedAt: 1, UpdatedAt: 1}))
	}

	r := e.do("PUT", "/api/v1/projects/prj_a/links/prj_b", c, map[string]any{"autoMount": true, "reverse": true})
	require.Equal(t, 200, r.status, string(r.body))
	var l apigen.ProjectLink
	r.json(t, &l)
	assert.Equal(t, "beta", l.MountName)
	assert.Equal(t, "acme/beta", *l.Repo)
	assert.True(t, l.AutoMount)
	assert.Equal(t, []string{"prj_a", "prj_b"}, changed)

	for _, tc := range []struct {
		path   string
		body   map[string]any
		status int
		code   string
	}{
		{"/api/v1/projects/prj_a/links/prj_c", map[string]any{"mountName": "beta"}, 409, "mount_name_conflict"},
		{"/api/v1/projects/prj_a/links/prj_c", map[string]any{"mountName": "Bad"}, 400, "invalid"},
		{"/api/v1/projects/prj_a/links/prj_n", map[string]any{}, 400, "invalid"},
		{"/api/v1/projects/prj_a/links/prj_zz", map[string]any{}, 404, "not_found"},
	} {
		r := e.do("PUT", tc.path, c, tc.body)
		assert.Equal(t, tc.status, r.status, tc.path+" "+string(r.body))
		assert.Contains(t, string(r.body), tc.code)
	}

	r = e.do("GET", "/api/v1/projects/prj_b/links", c, nil)
	require.Equal(t, 200, r.status)
	var list apigen.ProjectLinkList
	r.json(t, &list)
	require.Len(t, list.Links, 1)
	assert.Equal(t, "alpha", list.Links[0].MountName)
	assert.False(t, list.Links[0].AutoMount, "反向一条不开缺省挂载")
	assert.Equal(t, []apigen.ProjectLinkRef{{ProjectID: "prj_a", ProjectName: "alpha", MountName: "beta"}}, list.LinkedBy)

	r = e.do("DELETE", "/api/v1/projects/prj_a/links/prj_b", c, nil)
	assert.Equal(t, 204, r.status)
	r = e.do("DELETE", "/api/v1/projects/prj_a/links/prj_b", c, nil)
	assert.Equal(t, 404, r.status)
	r = e.do("GET", "/api/v1/projects/prj_b/links", c, nil)
	r.json(t, &list)
	assert.Len(t, list.Links, 1, "另一方向还在")
	assert.Empty(t, list.LinkedBy)
}
