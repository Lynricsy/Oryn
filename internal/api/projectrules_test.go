package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/rules"
	"github.com/Lynricsy/Oryn/internal/store"
)

func TestProjectRulesAPI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Rules = rules.New(st, nil)
	e := &h2Env{t: t, st: st, dataDir: dir}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(e.srv.Close)
	c := h2DeviceToken(t, e)
	const prj = "prj_01JCZ0000000000000000000AA"
	_, err = st.DB.ExecContext(ctx, `INSERT INTO projects (id, name, created_at, updated_at) VALUES (?, 'p', 1, 1)`, prj)
	require.NoError(t, err)
	base := "/api/v1/projects/" + prj + "/rules"

	r := e.do("POST", base, c, map[string]any{"text": "发版先问我", "scope": "project"})
	require.Equal(t, 201, r.status, string(r.body))
	var rule apigen.ProjectRule
	require.NoError(t, json.Unmarshal(r.body, &rule))
	require.Len(t, rule.Sources, 1)
	assert.Equal(t, apigen.ProjectRuleSourceWritten, rule.Sources[0].Kind)

	r = e.do("PATCH", base+"/"+rule.ID, c, map[string]any{"rev": rule.Rev, "state": "paused"})
	require.Equal(t, 200, r.status, string(r.body))
	r = e.do("PATCH", base+"/"+rule.ID, c, map[string]any{"rev": rule.Rev, "text": "x"})
	assert.Equal(t, 409, r.status, "旧版本的改动")
	r = e.do("GET", base, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var list apigen.ProjectRuleList
	require.NoError(t, json.Unmarshal(r.body, &list))
	require.Len(t, list.Rules, 1)
	assert.Equal(t, apigen.ProjectRuleStatePaused, list.Rules[0].State)
	assert.Equal(t, "发版先问我", list.Rules[0].Text)

	assert.Equal(t, 401, e.do("GET", base, h2Cred{}, nil).status, "没登录的看不到原话")
	assert.Equal(t, 204, e.do("DELETE", base+"/"+rule.ID, c, nil).status)
	assert.Equal(t, 404, e.do("DELETE", base+"/"+rule.ID, c, nil).status)
}
