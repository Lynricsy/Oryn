package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// planner 把查询换成看它的计划。
type planner struct {
	*sql.DB
	t    *testing.T
	plan string
}

func (p *planner) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	rows, err := p.DB.QueryContext(ctx, `EXPLAIN QUERY PLAN `+q, args...)
	require.NoError(p.t, err)
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(p.t, rows.Scan(&id, &parent, &unused, &detail))
		steps = append(steps, detail)
	}
	p.plan = strings.Join(steps, "\n")
	return p.DB.QueryContext(ctx, q, args...)
}

// 清理分支查线程：删每个分支都要跑一遍，只能按分支名、提交、PR 编号去取，不能把整个项目或仓库读一遍。
func TestBranchThreadQueriesUseIndexes(t *testing.T) {
	s := openTemp(t, t.TempDir())
	ctx := t.Context()
	p := &planner{DB: s.DB, t: t}
	q := db.New(p)
	projects, some, repo := []string{"prj_1"}, []string{"a", "b"}, int64(42)
	ptrs := []*string{&some[0], &some[1]}
	for name, c := range map[string]struct {
		run  func() error
		want string
	}{
		"ListRepoSiblings": {func() error { _, err := q.ListRepoSiblings(ctx, &repo); return err }, "projects_github_repo (github_repo_id=?)"},
		"ListPullThreads": {func() error {
			_, err := q.ListPullThreads(ctx, db.ListPullThreadsParams{RepoID: repo, Numbers: []int64{1, 2}})
			return err
		}, "thread_pulls_pull (repo_id=? AND number=?)"},
		"ListRepoPullThreads": {func() error {
			_, err := q.ListRepoPullThreads(ctx, db.ListRepoPullThreadsParams{RepoID: repo, Numbers: []int64{1, 2}})
			return err
		}, "thread_pulls_pull (repo_id=? AND number=?)"},
		"ListHeadRefThreads": {func() error {
			_, err := q.ListHeadRefThreads(ctx, db.ListHeadRefThreadsParams{RepoID: repo, Names: some})
			return err
		}, "github_pulls_head_ref (repo_id=? AND head_ref=?)"},
		"ListThreadsHoldingCommits": {func() error {
			_, err := q.ListThreadsHoldingCommits(ctx, db.ListThreadsHoldingCommitsParams{Projects: projects, Shas: some})
			return err
		}, "thread_commits_sha (sha=?)"},
		"ListThreadsCreditedWithCommits": {func() error {
			_, err := q.ListThreadsCreditedWithCommits(ctx, db.ListThreadsCreditedWithCommitsParams{Projects: projects, Shas: some})
			return err
		}, "(project_id=? AND sha=?)"},
		"ListRepoPushThreads": {func() error {
			_, err := q.ListRepoPushThreads(ctx, db.ListRepoPushThreadsParams{Projects: projects, Refs: some})
			return err
		}, "COVERING INDEX repo_pushes_ref (project_id=? AND ref=?)"},
		"ListThreadsAtBranches": {func() error {
			_, err := q.ListThreadsAtBranches(ctx, db.ListThreadsAtBranchesParams{Projects: projects, Names: ptrs})
			return err
		}, "thread_work_states_branch (project_id=? AND branch=?)"},
		"ListThreadsAtHeads": {func() error {
			_, err := q.ListThreadsAtHeads(ctx, db.ListThreadsAtHeadsParams{Projects: projects, Shas: ptrs})
			return err
		}, "thread_work_states_head (project_id=? AND head=?)"},
		"ListUnnamedWorkSamples": {func() error { _, err := q.ListUnnamedWorkSamples(ctx, projects); return err }, "thread_work_states_branch (project_id=? AND branch=?)"},
		"ListWorkSamples": {func() error {
			_, err := q.ListWorkSamples(ctx, db.ListWorkSamplesParams{Ids: some, Projects: projects})
			return err
		}, "(thread_id=? AND project_id=?)"},
		"ListProjectWorktreeBranches": {func() error {
			_, err := q.ListProjectWorktreeBranches(ctx, db.ListProjectWorktreeBranchesParams{Projects: []*string{&projects[0]}, Names: `["a","b"]`})
			return err
		}, "threads_worktree_branch (project_id=? AND <expr>=?)"},
		"ListThreadTitles": {func() error { _, err := q.ListThreadTitles(ctx, some); return err }, "(id=?)"},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, c.run())
			assert.Contains(t, p.plan, c.want)
			assert.NotContains(t, strings.ReplaceAll(p.plan, "SCAN json_each", ""), "SCAN ")
		})
	}
}
