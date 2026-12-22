package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/github"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// PUT / DELETE threads/{id}/github/pulls/{number}：暂停回流与取消关联，返回最新的线程。
func TestThreadPullAPI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "data"))
	require.NoError(t, err)
	orbs, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"))
	require.NoError(t, err)
	svc := threads.New(threads.Config{DataDir: filepath.Join(dir, "data")}, st, orbs)
	gh := github.New(github.Config{PublicURL: h2PublicURL, APIURL: "http://127.0.0.1:1", WebURL: "http://127.0.0.1:1"}, st, svc, nil)
	cfg := config.DefaultOrynd()
	cfg.DataDir = filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Threads = &api.ThreadsDeps{Service: svc}
	s.GitHub = &api.GitHubDeps{Service: gh}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		orbs.Close()
		svc.Close()
		_ = st.Close()
	})
	e := &threadsEnv{t: t, st: st, svc: svc, srv: srv, dir: dir}

	prj := ids.New("prj")
	repoURL := "https://github.com/acme/widgets"
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "w", RepoUrl: &repoURL, CreatedAt: 1, UpdatedAt: 1}))
	repoID := int64(42)
	require.NoError(t, st.Q.SetProjectGithub(ctx, db.SetProjectGithubParams{GithubRepoID: &repoID, ID: prj}))
	th := ids.Thread()
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: th, ProjectID: &prj, Title: "t", TitleSource: "auto", State: "idle", StateChangedAt: 1, SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "work",
	}))
	require.NoError(t, st.Q.UpsertGithubPull(ctx, db.UpsertGithubPullParams{
		RepoID: 42, Number: 12, RepoFullName: "acme/widgets", Title: "Fix login", State: "open", SameRepo: true,
		HeadRef: "fix", HeadSha: "abc", BaseRef: "main", AuthorLogin: "alice", HtmlUrl: "https://github.com/acme/widgets/pull/12", UpdatedAt: 1,
	}))
	_, err = st.Q.LinkThreadPull(ctx, db.LinkThreadPullParams{ThreadID: th, RepoID: 42, Number: 12, LinkedAt: 1})
	require.NoError(t, err)

	// 详情与日志：没有关联的 PR 是 404；关联了但没连 GitHub 账号是 409，不当成内部错误
	for _, tail := range []string{"", "/jobs/31/log"} {
		code, body := e.do("GET", "/api/v1/threads/"+th+"/github/pulls/13"+tail, nil)
		assert.Equal(t, 404, code, string(body))
		code, body = e.do("GET", "/api/v1/threads/"+th+"/github/pulls/12"+tail, nil)
		assert.Equal(t, 409, code, string(body))
		assert.Contains(t, string(body), "github_identity_required")
	}

	code, body := e.do("PUT", "/api/v1/threads/"+th+"/github/pulls/12", map[string]any{"listening": false})
	require.Equal(t, http.StatusOK, code, string(body))
	var got apigen.Thread
	require.NoError(t, json.Unmarshal(body, &got))
	require.Len(t, got.Pulls, 1)
	assert.False(t, got.Pulls[0].Listening)
	assert.EqualValues(t, 12, got.Pulls[0].Number)

	code, body = e.do("PUT", "/api/v1/threads/"+th+"/github/pulls/99", map[string]any{"listening": true})
	assert.Equal(t, http.StatusNotFound, code, string(body))

	code, body = e.do("DELETE", "/api/v1/threads/"+th+"/github/pulls/12", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	got = apigen.Thread{}
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Empty(t, got.Pulls)
	assert.NotContains(t, string(body), `"pulls"`)

	code, _ = e.do("DELETE", "/api/v1/threads/"+th+"/github/pulls/12", nil)
	assert.Equal(t, http.StatusNotFound, code)

	// GH1-03：项目仓库与上游同号 #7 都关联在本线程：`repo` 指明哪一条，省略 → 409 conflict。
	for _, p := range []struct {
		repo int64
		name string
	}{{42, "acme/widgets"}, {77, "upstream/widgets"}} {
		require.NoError(t, st.Q.UpsertGithubPull(ctx, db.UpsertGithubPullParams{
			RepoID: p.repo, Number: 7, RepoFullName: p.name, Title: "Same number", State: "open",
			HeadRef: "fix", HeadSha: "abc", BaseRef: "main", AuthorLogin: "alice", HtmlUrl: "https://github.com/" + p.name + "/pull/7", UpdatedAt: 1,
		}))
		_, err = st.Q.LinkThreadPull(ctx, db.LinkThreadPullParams{ThreadID: th, RepoID: p.repo, Number: 7, LinkedAt: 1})
		require.NoError(t, err)
	}
	code, body = e.do("PUT", "/api/v1/threads/"+th+"/github/pulls/7", map[string]any{"listening": false})
	require.Equal(t, http.StatusConflict, code, string(body))
	assert.Contains(t, string(body), `"code":"conflict"`)
	code, body = e.do("DELETE", "/api/v1/threads/"+th+"/github/pulls/7", nil)
	require.Equal(t, http.StatusConflict, code, string(body))

	code, body = e.do("PUT", "/api/v1/threads/"+th+"/github/pulls/7?repo=upstream%2Fwidgets", map[string]any{"listening": false})
	require.Equal(t, http.StatusOK, code, string(body))
	got = apigen.Thread{}
	require.NoError(t, json.Unmarshal(body, &got))
	require.Len(t, got.Pulls, 2)
	for _, p := range got.Pulls {
		assert.Equal(t, p.Repo != "upstream/widgets", p.Listening, p.Repo)
	}
	code, body = e.do("PUT", "/api/v1/threads/"+th+"/github/pulls/7?repo=other%2Fwidgets", map[string]any{"listening": false})
	assert.Equal(t, http.StatusNotFound, code, string(body))

	code, body = e.do("DELETE", "/api/v1/threads/"+th+"/github/pulls/7?repo=acme%2Fwidgets", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	got = apigen.Thread{}
	require.NoError(t, json.Unmarshal(body, &got))
	require.Len(t, got.Pulls, 1)
	assert.Equal(t, "upstream/widgets", got.Pulls[0].Repo)
}
