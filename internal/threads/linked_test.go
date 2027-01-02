package threads

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/links"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// MountLinked 同 orbs.Service 写入 pending 的挂载行（不下发 linked.apply）；mountErr 非 nil 时直接返回它。
func (o *stubOrbs) MountLinked(ctx context.Context, orbID string, mounts []orbs.LinkedMount) error {
	o.mu.Lock()
	err := o.mountErr
	o.mu.Unlock()
	if err != nil {
		return err
	}
	for _, m := range mounts {
		if _, err := o.st.Q.InsertOrbRepo(ctx, db.InsertOrbRepoParams{OrbID: orbID, ProjectID: m.ProjectID, MountName: m.MountName, CreatedAt: 1}); err != nil {
			return err
		}
	}
	return nil
}

// linkedFixture 是主项目 main 与两个可关联项目：core（GitHub 仓库，缺省挂载）与 docs（非 GitHub 仓库，不缺省挂载）。
type linkedFixture struct {
	*fixture
	main, core, docs string
}

func newLinkedFixture(t *testing.T) *linkedFixture {
	t.Helper()
	f := newFixture(t, Config{})
	lf := &linkedFixture{fixture: f, main: ids.New("prj"), core: ids.New("prj"), docs: ids.New("prj")}
	for _, p := range []db.CreateProjectParams{
		{ID: lf.main, Name: "main", RepoUrl: new("https://github.com/acme/main"), CreatedAt: 1, UpdatedAt: 1},
		{ID: lf.core, Name: "core", RepoUrl: new("https://github.com/acme/core"), CreatedAt: 1, UpdatedAt: 1},
		{ID: lf.docs, Name: "docs", RepoUrl: new("https://git.example.com/acme/docs.git"), CreatedAt: 1, UpdatedAt: 1},
	} {
		require.NoError(t, f.st.Q.CreateProject(f.ctx, p))
	}
	ls := links.New(links.Config{}, f.st)
	_, err := ls.Put(f.ctx, lf.main, lf.core, apigen.PutProjectLinkRequest{MountName: new("core"), AutoMount: new(true)})
	require.NoError(t, err)
	_, err = ls.Put(f.ctx, lf.main, lf.docs, apigen.PutProjectLinkRequest{MountName: new("docs")})
	require.NoError(t, err)
	f.s.SetLinks(ls)
	return lf
}

func (lf *linkedFixture) mounted(orbID string) []string {
	lf.t.Helper()
	rows, err := lf.st.Q.ListOrbRepos(lf.ctx, orbID)
	require.NoError(lf.t, err)
	var out []string
	for _, r := range rows {
		out = append(out, r.MountName)
	}
	return out
}

func (lf *linkedFixture) orbOf(threadID string) string {
	lf.t.Helper()
	row, err := lf.st.Q.GetThread(lf.ctx, threadID)
	require.NoError(lf.t, err)
	require.NotNil(lf.t, row.OrbID)
	return *row.OrbID
}

func TestCreatePausedRepository(t *testing.T) {
	lf := newLinkedFixture(t)
	require.NoError(t, lf.st.Q.SetProjectGithub(lf.ctx, db.SetProjectGithubParams{ID: lf.core, GithubRepoID: new(int64(42))}))
	for _, tc := range []struct{ status, code, hint string }{
		{"not_found", "github_repo_unavailable", "概览"},
		{"org_restricted", "github_org_restricted", "组织管理员"},
		{"sso_required", "github_sso_required", "SSO"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			require.NoError(t, lf.st.Q.SetProjectGithubBindStatus(lf.ctx, db.SetProjectGithubBindStatusParams{ID: lf.core, GithubBindStatus: &tc.status}))
			for _, p := range []CreateParams{
				{Prompt: "x", ProjectID: lf.core},
				{Prompt: "x", ProjectID: lf.main},
				{Prompt: "x", ProjectID: lf.main, LinkedNames: &[]string{"core"}},
			} {
				_, err := lf.s.Create(lf.ctx, p)
				assert.Equal(t, tc.code, threadErrCode(t, err))
				assert.ErrorContains(t, err, tc.hint)
				if p.ProjectID == lf.main {
					assert.ErrorContains(t, err, "core")
				}
			}
		})
	}
	assert.Empty(t, lf.orbs.createCalls())
}

// M53 S3：关联仓库只能挂在新开的 orb 上；不可信线程不能显式挂载；两种选择方式互斥。全部在建 orb 之前拒绝。
func TestCreateLinkedRejections(t *testing.T) {
	lf := newLinkedFixture(t)
	lf.s.SetGitHub(&recordingAutomation{})
	orbID := lf.orb("ready")
	some := &[]string{lf.core}
	for name, p := range map[string]CreateParams{
		"existing orb":   {Prompt: "x", ProjectID: lf.main, OrbID: orbID, LinkedProjects: some},
		"runner":         {Prompt: "x", ProjectID: lf.main, RunnerID: "prov_x", Dir: "/w", LinkedNames: &[]string{"core"}},
		"untrusted":      {Prompt: "x", ProjectID: lf.main, Automation: true, Untrusted: true, LinkedProjects: some},
		"both selectors": {Prompt: "x", ProjectID: lf.main, LinkedProjects: some, LinkedNames: &[]string{"core"}},
		"no project":     {Prompt: "x", LinkedProjects: some},
		"not a link":     {Prompt: "x", ProjectID: lf.core, LinkedProjects: &[]string{lf.docs}},
	} {
		_, err := lf.s.Create(lf.ctx, p)
		assert.Equal(t, "invalid", threadErrCode(t, err), name)
	}
	assert.Empty(t, lf.orbs.createCalls())

	// 已有 orb 上给空列表（= 不挂）不算显式挂载，照常建线程
	_, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, OrbID: orbID, LinkedProjects: &[]string{}})
	require.NoError(t, err)
	assert.Empty(t, lf.mounted(orbID))
}

// M53 S3：省略 = 主项目里 autoMount 的关联；显式列表按项目 id 或挂载名；`[]` 不挂；不可信线程省略时不挂。
func TestCreateLinkedSelection(t *testing.T) {
	lf := newLinkedFixture(t)
	lf.s.SetGitHub(&recordingAutomation{})

	th, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main})
	require.NoError(t, err)
	assert.Equal(t, []string{"core"}, lf.mounted(lf.orbOf(th.ID)))
	require.Len(t, th.LinkedRepos, 1)
	assert.Equal(t, apigen.LinkedRepo{ProjectID: lf.core, ProjectName: "core", MountName: "core", Repo: new("acme/core"), State: "pending"}, th.LinkedRepos[0])

	th, err = lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, LinkedProjects: &[]string{lf.docs, lf.core}})
	require.NoError(t, err)
	assert.Equal(t, []string{"core", "docs"}, lf.mounted(lf.orbOf(th.ID)))
	require.Len(t, th.LinkedRepos, 2)
	assert.Equal(t, "https://git.example.com/acme/docs.git", *th.LinkedRepos[1].Repo)

	th, err = lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, LinkedNames: &[]string{"docs"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"docs"}, lf.mounted(lf.orbOf(th.ID)))

	th, err = lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, LinkedProjects: &[]string{}})
	require.NoError(t, err)
	assert.Empty(t, lf.mounted(lf.orbOf(th.ID)))
	assert.Nil(t, th.LinkedRepos)

	th, err = lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, Automation: true, Untrusted: true})
	require.NoError(t, err)
	assert.Empty(t, lf.mounted(lf.orbOf(th.ID)), "不可信线程不带缺省挂载")
}

// 数据库暂时忙时建不成环境：错误原样上抛（接口回可重试的 503），不说成请求有误。
func TestCreateKeepsDatabaseBusy(t *testing.T) {
	lf := newLinkedFixture(t)
	lf.orbs.mu.Lock()
	lf.orbs.mountErr = context.DeadlineExceeded
	lf.orbs.mu.Unlock()

	_, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main})
	var te *Error
	assert.NotErrorAs(t, err, &te)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// M53 S3：挂载失败按建 orb 失败处理：回收本次新建的 orb，不留线程。
func TestCreateLinkedMountFailure(t *testing.T) {
	lf := newLinkedFixture(t)
	lf.orbs.mu.Lock()
	lf.orbs.mountErr = errors.New("boom")
	lf.orbs.mu.Unlock()

	_, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main})
	assert.Equal(t, "orb_create_failed", threadErrCode(t, err))
	lf.orbs.mu.Lock()
	defer lf.orbs.mu.Unlock()
	require.Len(t, lf.orbs.creates, 1)
	assert.Len(t, lf.orbs.deletes, 1)
	var n int
	require.NoError(t, lf.st.DB.QueryRowContext(lf.ctx, `SELECT count(*) FROM threads`).Scan(&n))
	assert.Zero(t, n)
}

// M53 S3：orb 回收后（orb_id 为空、挂在工作区归档上）linkedRepos 从归档的来源 orb 读出；列表的 linkedProject 过滤同样
// 认来源 orb；挂载状态变化（linked_repos 事件）重推该 orb 上的线程。
func TestLinkedReposFromArchiveAndFilter(t *testing.T) {
	lf := newLinkedFixture(t)
	sink := &indexSink{}
	lf.s.SetSink(sink)

	live, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main})
	require.NoError(t, err)
	plain, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, LinkedProjects: &[]string{}})
	require.NoError(t, err)
	saved, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, LinkedNames: &[]string{"docs"}})
	require.NoError(t, err)

	// saved 的 orb 被回收：线程改挂在归档上
	src := lf.orbOf(saved.ID)
	o, err := lf.st.Q.GetOrb(lf.ctx, src)
	require.NoError(t, err)
	arc := ids.New("wsa")
	require.NoError(t, lf.st.Q.CreateWorkspaceArchive(lf.ctx, db.CreateWorkspaceArchiveParams{ID: arc, OrbID: src, ProviderID: o.ProviderID,
		Type: o.Type, DesktopState: []byte("{}"), Purpose: "reclaim", StartedAt: time.Now().UnixMilli()}))
	_, err = lf.st.DB.ExecContext(lf.ctx, `UPDATE threads SET orb_id = NULL, workspace_archive_id = ? WHERE id = ?`, arc, saved.ID)
	require.NoError(t, err)

	got, err := lf.s.Get(lf.ctx, saved.ID)
	require.NoError(t, err)
	require.Len(t, got.LinkedRepos, 1)
	assert.Equal(t, "docs", got.LinkedRepos[0].MountName)

	byID := func(list []apigen.Thread) map[string]apigen.Thread {
		m := map[string]apigen.Thread{}
		for _, th := range list {
			m[th.ID] = th
		}
		return m
	}
	all, err := lf.s.List(lf.ctx, ListFilter{})
	require.NoError(t, err)
	m := byID(all)
	require.Len(t, m, 3)
	assert.Equal(t, "core", m[live.ID].LinkedRepos[0].MountName)
	assert.Nil(t, m[plain.ID].LinkedRepos)
	assert.Equal(t, "docs", m[saved.ID].LinkedRepos[0].MountName)
	assert.Nil(t, m[saved.ID].Workspace, "导出中的归档只提供仓库来源，不显示已保存工作区")

	onCore, err := lf.s.List(lf.ctx, ListFilter{LinkedProject: lf.core})
	require.NoError(t, err)
	assert.Equal(t, []string{live.ID}, idsOf(byID(onCore)))
	onDocs, err := lf.s.List(lf.ctx, ListFilter{LinkedProject: lf.docs})
	require.NoError(t, err)
	assert.Equal(t, []string{saved.ID}, idsOf(byID(onDocs)))
	onMain, err := lf.s.List(lf.ctx, ListFilter{LinkedProject: lf.main})
	require.NoError(t, err)
	assert.Empty(t, onMain, "主项目本身不算挂载")

	// 克隆完成：linked_repos 事件把 live 的新状态推给客户端
	liveOrb := lf.orbOf(live.ID)
	require.NoError(t, lf.st.Q.SetOrbRepoState(lf.ctx, db.SetOrbRepoStateParams{State: "ready", OrbID: liveOrb, MountName: "core"}))
	before := len(sink.snapshot())
	lf.s.handleOrbEvent(lf.ctx, OrbEvent{OrbID: liveOrb, Kind: OrbEventLinkedRepos})
	ups := sink.snapshot()[before:]
	require.Len(t, ups, 1)
	assert.Equal(t, live.ID, ups[0].ID)
	assert.Equal(t, apigen.LinkedRepoState("ready"), ups[0].LinkedRepos[0].State)
}

// 同一归档可挂在多条线程上。恢复状态只看最近的操作（时间相同按 id），不能先按 kind 过滤。
func TestIndexSharedArchiveLatestMove(t *testing.T) {
	f := newLinkedFixture(t)
	src := f.orb("ready")
	_, err := f.st.Q.InsertOrbRepo(f.ctx, db.InsertOrbRepoParams{OrbID: src, ProjectID: f.core, MountName: "core", CreatedAt: 1})
	require.NoError(t, err)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := f.st.DB.ExecContext(f.ctx, query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, started_at, ready_at, expires_at, size_bytes)
	      VALUES ('a', ?, 'p', 'medium', 'reclaim', 'ready', 1, 2, 99, 42)`, src)
	exec(`INSERT INTO threads (id, state_changed_at, session_dir, created_at, updated_at, archived_at, workspace_archive_id, orb_id)
	      VALUES ('old', 1, '/x', 1, 4, 5, 'a', NULL), ('live', 1, '/x', 1, 2, NULL, 'a', NULL), ('bound', 1, '/x', 1, 1, NULL, 'a', ?)`, f.orb("ready"))
	exec(`INSERT INTO swap_ops (id, kind, stage, archive_id, target_provider, target_type, requested_by, created_at, updated_at, finished_at, error_code, error)
	      VALUES ('z', 'transfer', 'done', 'a', 'p', 'medium', 'owner', 1, 7, 7, NULL, NULL),
	             ('b', 'restore', 'done', 'a', 'p', 'medium', 'owner', 2, 3, 3, NULL, NULL),
	             ('c', 'restore', 'failed', 'a', 'p', 'medium', 'owner', 2, 4, 4, 'import', 'broken')`)
	want := &apigen.ThreadWorkspace{ArchiveID: "a", SavedAt: 2, ExpiresAt: new(int64(99)), SizeBytes: 42, WorkspaceOnly: new(true),
		State: apigen.ThreadWorkspaceRestoreFailed, ErrorCode: new("import"), Error: new("broken")}
	check := func() {
		t.Helper()
		rows, err := f.s.Index(f.ctx)
		require.NoError(t, err)
		require.Len(t, rows, 3)
		assert.Equal(t, []string{"live", "bound", "old"}, []string{rows[0].ID, rows[1].ID, rows[2].ID})
		assert.Nil(t, rows[1].Workspace)
		assert.Empty(t, rows[1].LinkedRepos)
		for _, i := range []int{0, 2} {
			assert.Equal(t, want, rows[i].Workspace)
			require.Len(t, rows[i].LinkedRepos, 1)
			assert.Equal(t, f.core, rows[i].LinkedRepos[0].ProjectID)
		}
	}
	check()
	exec(`UPDATE swap_ops SET finished_at = NULL WHERE id = 'c'`)
	want.State, want.ErrorCode, want.Error = apigen.ThreadWorkspaceRestoring, nil, nil
	check()
	exec(`UPDATE swap_ops SET kind = 'transfer' WHERE id = 'c'`)
	want.State = apigen.ThreadWorkspaceSaved
	check()
}

// 清单损坏时仍能找到线程和挂载项目，不能把它当作可恢复的旧版工作区。
func TestThreadListBrokenManifest(t *testing.T) {
	f := newLinkedFixture(t)
	src, dst := f.orb("ready"), f.orb("ready")
	_, err := f.st.Q.InsertOrbRepo(f.ctx, db.InsertOrbRepoParams{OrbID: src, ProjectID: f.core, MountName: "core", CreatedAt: 1})
	require.NoError(t, err)
	bad := ids.New("wsa")
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := f.st.DB.ExecContext(f.ctx, query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO workspace_archives(id,orb_id,provider_id,type,purpose,state,started_at,ready_at,manifest)
		VALUES (?1,?2,'p','m','reclaim','ready',1,2,CAST('{"version":' AS BLOB)),
		       ('ok',?2,'p','m','reclaim','ready',1,2,'{"version":2}')`, bad, src)
	exec(`INSERT INTO threads(id,title,state_changed_at,session_dir,created_at,updated_at,archived_at,workspace_archive_id,project_id)
		VALUES ('live','match',1,'d',1,1,NULL,?1,?2), ('old','match',1,'d',1,2,5,?1,?2), ('other','good',1,'d',1,3,NULL,'ok',?2)`, bad, f.main)
	exec(`INSERT INTO swap_ops(id,kind,stage,to_orb_id,archive_id,target_provider,target_type,requested_by,created_at,updated_at,finished_at)
		VALUES ('restore','restore','done',?,?,'p','m','owner',1,2,2)`, dst, bad)
	logs := captureLogs(t)
	rows, err := f.s.Index(f.ctx)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		if row.ID == "other" {
			require.NotNil(t, row.Workspace)
			assert.Equal(t, "ok", row.Workspace.ArchiveID)
			assert.Nil(t, row.Workspace.WorkspaceOnly)
		} else {
			assert.Nil(t, row.Workspace)
		}
	}
	for _, filter := range []ListFilter{{Q: "match"}, {Archived: new(true), Project: f.main}, {Archived: new(true), LinkedProject: f.core}} {
		list, err := f.s.List(f.ctx, filter)
		require.NoError(t, err)
		require.Len(t, list, 1)
		want := "live"
		if filter.Archived != nil {
			want = "old"
		}
		assert.Equal(t, want, list[0].ID)
		assert.Nil(t, list[0].Workspace)
		single, err := f.s.Get(f.ctx, want)
		require.NoError(t, err)
		assert.Equal(t, single, list[0])
	}

	dir := t.TempDir()
	box, err := secrets.LoadOrCreate(dir)
	require.NoError(t, err)
	archives, err := wsarchive.New(wsarchive.Config{Dir: dir, Box: box}, f.st, nil)
	require.NoError(t, err)
	v := apigen.Orb{ID: dst}
	archives.ApplyReclaim(f.ctx, &v)
	assert.Nil(t, v.RestoredWorkspaceOnly)
	assert.Equal(t, 1, strings.Count(logs(), bad))
	assert.NotContains(t, logs(), "malformed JSON")
}

func idsOf(m map[string]apigen.Thread) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
