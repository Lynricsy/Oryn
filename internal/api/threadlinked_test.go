package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/links"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// TestMountThreadLinkedRepo 覆盖 M53 主人中途挂载：新挂载回 202（pending，克隆在后台），已挂载回 200 与现有的行；
// 各拒绝情形映射到契约的状态码与错误码。
func TestMountThreadLinkedRepo(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "data"))
	require.NoError(t, err)
	o, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"))
	require.NoError(t, err)
	o.Hold(true)
	svc := threads.New(threads.Config{DataDir: filepath.Join(dir, "data")}, st, o)
	cfg := config.DefaultOrynd()
	cfg.DataDir = filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Threads = &api.ThreadsDeps{Service: svc}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		o.Close()
		svc.Close()
		_ = st.Close()
	})
	e := &threadsEnv{t: t, st: st, svc: svc, srv: srv, dir: dir}

	mainID, coreID, docsID, lonelyID := ids.New("prj"), ids.New("prj"), ids.New("prj"), ids.New("prj")
	for _, p := range []db.CreateProjectParams{
		{ID: mainID, Name: "main", RepoUrl: new("https://github.com/acme/main"), CreatedAt: 1, UpdatedAt: 1},
		{ID: coreID, Name: "core", RepoUrl: new("https://github.com/acme/core"), BaseBranch: new("dev"), CreatedAt: 1, UpdatedAt: 1},
		{ID: docsID, Name: "docs", RepoUrl: new("https://github.com/acme/docs"), CreatedAt: 1, UpdatedAt: 1},
		{ID: lonelyID, Name: "lonely", RepoUrl: new("https://github.com/acme/lonely"), CreatedAt: 1, UpdatedAt: 1},
	} {
		require.NoError(t, st.Q.CreateProject(ctx, p))
	}
	ls := links.New(links.Config{}, st)
	for _, to := range []string{coreID, docsID} {
		_, err := ls.Put(ctx, mainID, to, apigen.PutProjectLinkRequest{})
		require.NoError(t, err)
	}
	_, err = st.DB.ExecContext(ctx, `UPDATE projects SET archived_at = 1 WHERE id = ?`, docsID)
	require.NoError(t, err)
	svc.SetLinks(ls)

	newOrb := func(p threads.OrbCreate) string {
		orb, err := o.Create(ctx, p)
		require.NoError(t, err)
		return orb.ID
	}
	thread := func(orbID *string, project string) string {
		id := ids.Thread()
		row := db.CreateThreadParams{ID: id, Kind: threads.KindWork, OrbID: orbID, TitleSource: "user", State: threads.StateIdle, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1}
		if project != "" {
			row.ProjectID = &project
		}
		require.NoError(t, st.Q.CreateThread(ctx, row))
		return id
	}
	mount := func(threadID, projectID string) (int, []byte) {
		return e.do("POST", "/api/v1/threads/"+threadID+"/linked-repos", map[string]any{"projectId": projectID})
	}

	x := newOrb(threads.OrbCreate{})
	th := thread(&x, mainID)
	code, body := mount(th, coreID)
	require.Equal(t, 202, code, string(body))
	var repo apigen.LinkedRepo
	require.NoError(t, json.Unmarshal(body, &repo))
	assert.Equal(t, apigen.LinkedRepo{ProjectID: coreID, ProjectName: "core", MountName: "core", Repo: new("acme/core"), BaseBranch: new("dev"),
		State: apigen.LinkedRepoPending}, repo)
	require.NoError(t, o.SetLinkedState(ctx, x, "core", "ready", nil))
	code, body = mount(th, coreID)
	require.Equal(t, 200, code, string(body))
	require.NoError(t, json.Unmarshal(body, &repo))
	assert.Equal(t, apigen.LinkedRepoReady, repo.State, "已挂载：原样返回现有的行")

	// 线程在 Runner、box、协调宿主上；不可信线程；orb 已回收
	_, runnerOrb, err := o.AddRunner("laptop", []apigen.RunnerDir{{Path: "/w/app", Name: "app"}}, nil)
	require.NoError(t, err)
	runnerThread := ids.Thread()
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{ID: runnerThread, Kind: threads.KindWork, OrbID: &runnerOrb, ProjectID: &mainID,
		TitleSource: "auto", State: threads.StateIdle, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1, Cwd: new("/w/app")}))
	box := newOrb(threads.OrbCreate{})
	_, err = st.DB.ExecContext(ctx, `UPDATE orbs SET box = 1 WHERE id = ?`, box)
	require.NoError(t, err)
	coordOrb := newOrb(threads.OrbCreate{Coordinator: true})
	untrustedOrb := newOrb(threads.OrbCreate{})
	untrusted := thread(&untrustedOrb, mainID)
	_, err = st.DB.ExecContext(ctx, `UPDATE threads SET untrusted = 1 WHERE id = ?`, untrusted)
	require.NoError(t, err)
	saved := thread(nil, mainID)
	_, err = st.DB.ExecContext(ctx, `INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, started_at)
		SELECT 'wsa_m', id, provider_id, type, 'reclaim', 'ready', 1 FROM orbs WHERE id = ?`, x)
	require.NoError(t, err)
	_, err = st.DB.ExecContext(ctx, `UPDATE threads SET workspace_archive_id = 'wsa_m' WHERE id = ?`, saved)
	require.NoError(t, err)
	limitOrb := newOrb(threads.OrbCreate{})
	limitThread := thread(&limitOrb, mainID)

	for _, tc := range []struct {
		name, thread, project string
		status                int
		code                  string
		fail                  error
	}{
		{name: "线程不存在", thread: "T-missing", project: coreID, status: 404, code: "not_found"},
		{name: "线程没有项目", thread: thread(&x, ""), project: coreID, status: 400, code: "invalid"},
		{name: "项目没有这条关联", thread: th, project: lonelyID, status: 400, code: "invalid"},
		{name: "对方已归档", thread: th, project: docsID, status: 400, code: "invalid"},
		{name: "Runner", thread: runnerThread, project: coreID, status: 400, code: "invalid"},
		{name: "box", thread: thread(&box, mainID), project: coreID, status: 400, code: "invalid"},
		{name: "协调宿主", thread: thread(&coordOrb, mainID), project: coreID, status: 400, code: "invalid"},
		{name: "不可信线程", thread: untrusted, project: coreID, status: 400, code: "invalid"},
		{name: "orb 已回收", thread: saved, project: coreID, status: 409, code: "workspace_saved"},
		{name: "orb 已挂满", thread: limitThread, project: coreID, status: 409, code: "mount_limit", fail: orbs.ErrMountLimit},
		{name: "挂载名被占用", thread: limitThread, project: coreID, status: 409, code: "mount_name_conflict", fail: orbs.ErrMountNameTaken},
	} {
		o.FailMount(tc.fail)
		code, body := mount(tc.thread, tc.project)
		assert.Equal(t, tc.status, code, tc.name+" "+string(body))
		assert.Contains(t, string(body), `"code":"`+tc.code+`"`, tc.name)
	}
	o.FailMount(nil)
	rows, err := st.Q.ListOrbRepos(ctx, limitOrb)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
