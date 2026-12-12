package stats

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/repos"
	"github.com/Lynricsy/Oryn/internal/workstate"
)

// fakeReach 是 workstate.Repos 的替身：按 reach 返回核对结果，记下调用参数与 Kick。
type fakeReach struct {
	mu      sync.Mutex
	reach   repos.Reach
	byProj  map[string]repos.Reach // 非空时按项目给结果（M53：主仓库与关联仓库各自核对）
	ok      bool
	calls   []string // head boundary complete
	commits [][]string
	kicks   []string
}

func (f *fakeReach) HeadReach(_ context.Context, projectID, head, boundary string, commits []string, complete bool) (repos.Reach, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := "false"
	if complete {
		c = "true"
	}
	f.calls = append(f.calls, head+" "+boundary+" "+c)
	f.commits = append(f.commits, commits)
	if r, ok := f.byProj[projectID]; ok {
		return r, f.ok, nil
	}
	return f.reach, f.ok, nil
}

func (f *fakeReach) Kick(projectID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kicks = append(f.kicks, projectID)
}

func (f *fakeReach) WarmMirror(context.Context, string) (bool, error) { return false, nil }

func (f *fakeReach) set(r repos.Reach) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reach = r
}

// pubs 记下推送过摘要的线程。
type pubs struct {
	mu  sync.Mutex
	ids []string
}

func (p *pubs) Publish(_ context.Context, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ids = append(p.ids, id)
}

func (p *pubs) n() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ids)
}

var (
	mergeBase  = strings.Repeat("0d", 20)
	workStatus = `{"repo":true,"head":"` + sha1B + `","base":{"name":"main","ref":"refs/remotes/origin/main","mergeBase":"` + mergeBase + `"},` +
		`"files":[{"path":"a.go","status":"modified","additions":1,"deletions":0,"binary":false,"staged":"none"},` +
		`{"path":"new.txt","status":"untracked","additions":1,"deletions":0,"binary":false,"staged":"none"}],"scope":"uncommitted","truncated":false}`
)

func workFixture(t *testing.T, r *fakeReach) (*fixture, *Service, *workstate.Service, *pubs) {
	t.Helper()
	p := &pubs{}
	f, s := commitFixtureCfg(t, &fakeOrbs{status: workStatus, commits: commitsJSON}, Config{}, nil)
	w := workstate.New(f.st, p)
	w.SetRepos(r)
	s.cfg.Work = w
	return f, s, w, p
}

func workRow(t *testing.T, f *fixture) (state string, unpushed, uncommitted, checkedAt any) {
	t.Helper()
	row := f.st.DB.QueryRowContext(f.ctx, `SELECT state, unpushed, uncommitted, checked_at FROM thread_work_states WHERE thread_id = 'W'`)
	require.NoError(t, row.Scan(&state, &unpushed, &uncommitted, &checkedAt))
	return
}

// 采样把 HEAD、未提交文件数（含未跟踪）与基线以来的提交交给核对；仓库读数晚于采样时按 unpushed 给出精确数，
// 早于采样时是 pending 并请求同步，同步后（ProjectChanged）重新核对成 pushed。
func TestSampleWorkState(t *testing.T) {
	sampled := commitTestNow.UnixMilli()
	r := &fakeReach{ok: true, reach: repos.Reach{ReadAt: sampled + 1, Unpushed: 2}}
	f, s, w, p := workFixture(t, r)
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	assert.Equal(t, []string{sha1B + " " + mergeBase + " true"}, r.calls)
	assert.Equal(t, [][]string{{sha1B, sha1A}}, r.commits)
	state, unpushed, uncommitted, _ := workRow(t, f)
	assert.Equal(t, "unpushed", state)
	assert.EqualValues(t, 2, unpushed)
	assert.EqualValues(t, 2, uncommitted, "未跟踪的新文件也算")
	assert.Equal(t, 1, p.n(), "采样后推送一次摘要")
	assert.Empty(t, r.kicks)

	// 镜像比采样旧：pending，并请求同步
	r.set(repos.Reach{ReadAt: sampled - 1, Unpushed: -1})
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	state, unpushed, _, _ = workRow(t, f)
	assert.Equal(t, "pending", state)
	assert.Nil(t, unpushed)
	assert.Equal(t, []string{"prj_a"}, r.kicks)

	// 同步完成后重新核对：已推送，摘要再推一次
	r.set(repos.Reach{ReadAt: sampled + 10, Pushed: true})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	before := p.n()
	w.ProjectChanged("prj_a")
	require.Eventually(t, func() bool { return p.n() > before }, 5*time.Second, 5*time.Millisecond)
	state, _, _, checked := workRow(t, f)
	assert.Equal(t, "pushed", state)
	assert.EqualValues(t, sampled+10, checked)
	assert.Equal(t, []string{"prj_a"}, r.kicks, "同步后的重新核对不再请求同步")
}

// 关联的打开 / 已合并 PR 的头提交等于 HEAD（fork PR、squash 合并后分支被删）时直接算已推送，不查项目仓库。
func TestSampleWorkStatePullHead(t *testing.T) {
	r := &fakeReach{ok: true, reach: repos.Reach{ReadAt: commitTestNow.UnixMilli() + 1, Unpushed: -1}}
	f, s, _, _ := workFixture(t, r)
	f.exec(`INSERT INTO github_pulls (repo_id, number, repo_full_name, title, state, draft, same_repo, head_ref, head_sha, base_ref, author_login, html_url, updated_at)
		VALUES (1, 7, 'o/r', 't', 'merged', 0, 0, 'feat', '` + sha1B + `', 'main', 'me', 'https://x', 1)`)
	f.exec(`INSERT INTO thread_pulls (thread_id, repo_id, number, linked_at) VALUES ('W', 1, 7, 1)`)
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	state, _, _, _ := workRow(t, f)
	assert.Equal(t, "pushed", state)
	assert.Empty(t, r.calls)

	// 取消关联后回到按仓库核对
	f.exec(`UPDATE thread_pulls SET unlinked = 1`)
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	state, _, _, _ = workRow(t, f)
	assert.Equal(t, "unpushed", state)
}

// 工作目录不在仓库里：清掉推送状态。
func TestSampleWorkStateNotRepo(t *testing.T) {
	r := &fakeReach{ok: true, reach: repos.Reach{ReadAt: commitTestNow.UnixMilli() + 1, Unpushed: -1}}
	f, s, _, p := workFixture(t, r)
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	s.orbs.(*fakeOrbs).status = `{"repo":false,"files":[],"scope":"uncommitted","truncated":false}`
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	var n int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM thread_work_states`).Scan(&n))
	assert.Zero(t, n)
	assert.Equal(t, 2, p.n())
}

// M53：主仓库之后对就绪的关联仓库带 mount、按关联项目的基线再采一次，推送状态按 (线程, 项目) 各一行、互不覆盖；
// 关联仓库不写 thread_commits；没就绪的挂载不采样；关联仓库不再是仓库时只清它那一行。
func TestSampleWorkStateLinked(t *testing.T) {
	sampled := commitTestNow.UnixMilli()
	r := &fakeReach{ok: true, byProj: map[string]repos.Reach{
		"prj_a": {ReadAt: sampled + 1, Pushed: true},
		"prj_b": {ReadAt: sampled + 1, Unpushed: 1},
	}}
	f, s, _, _ := workFixture(t, r)
	f.exec(`UPDATE projects SET repo_url = 'https://git.example/core.git', base_branch = 'dev' WHERE id = 'prj_b'`)
	f.exec(`INSERT INTO projects (id, name, created_at, updated_at, repo_url) VALUES ('prj_c', 'gamma', 1, 1, 'https://git.example/c.git')`)
	f.exec(`INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at) VALUES ('orb-1', 'prj_b', 'core', 'ready', 1), ('orb-1', 'prj_c', 'c', 'pending', 1)`)
	o := s.orbs.(*fakeOrbs)
	o.mountStatus = map[string]string{"core": `{"repo":true,"head":"` + sha1A + `","base":{"name":"dev","ref":"refs/remotes/origin/dev","mergeBase":"` + mergeBase + `"},` +
		`"files":[],"scope":"uncommitted","truncated":false}`}

	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	assert.Equal(t, []string{
		"orb-1 /git/status?base=main&scope=uncommitted", "orb-1 /git/commits?base=main&limit=200",
		"orb-1 /git/status?base=dev&mount=core&scope=uncommitted", "orb-1 /git/commits?base=dev&limit=200&mount=core",
	}, o.requests())
	states := func() map[string]string {
		t.Helper()
		rows, err := f.st.Q.ListThreadWorkStatesByThread(f.ctx, "W")
		require.NoError(t, err)
		out := map[string]string{}
		for _, row := range rows {
			out[row.ProjectID] = row.State + " " + deref(row.Head)
		}
		return out
	}
	assert.Equal(t, map[string]string{"prj_a": "pushed " + sha1B, "prj_b": "unpushed " + sha1A}, states())
	assert.Equal(t, []string{sha1A, sha1B}, commitRows(t, f, "W"), "thread_commits 只来自主仓库")

	// 主仓库再采一次（变为未推送）不动关联仓库那一行；关联仓库不再是仓库时只清它
	r.mu.Lock()
	r.byProj["prj_a"] = repos.Reach{ReadAt: sampled + 1, Unpushed: 2}
	r.mu.Unlock()
	o.mountStatus["core"] = `{"repo":false,"files":[],"scope":"uncommitted","truncated":false}`
	require.NoError(t, s.SampleCommits(f.ctx, "W"))
	assert.Equal(t, map[string]string{"prj_a": "unpushed " + sha1B}, states())
}
