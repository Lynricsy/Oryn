package repos

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/ghrefs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const widgetsRepoID = 42

// bareGitHub 用一个真的裸仓库扮演 GitHub：分支从里面读、删和建也落在里面。
type bareGitHub struct {
	fakeGitHub
	t    *testing.T
	bare string
	id   string

	mu        sync.Mutex
	pulls     map[string][]ghrefs.Pull
	open      map[string]bool
	target    map[string]bool
	protected map[string]bool
	readOnly  bool
	down      error                                            // 查分支时的失败
	onDelete  func(name string) (ghrefs.Result, string, error) // 返回空结果且没有错误时照常删
	onLook    func(name string)                                // 轮到这个分支、单独再查它之前
	limit     int                                              // 大于 0 时名单只查到这么多个
	tried     []string
}

func (g *bareGitHub) BranchSnapshot(context.Context, string) (*ghrefs.Snapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.down != nil {
		return nil, g.down
	}
	snap := &ghrefs.Snapshot{RepoID: g.id, Login: "owner", CanPush: !g.readOnly, Default: "main"}
	for line := range strings.Lines(gitCmd(g.t, "", "--git-dir", g.bare, "for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads/")) {
		name, sha, _ := strings.Cut(strings.TrimSpace(line), " ")
		if g.limit > 0 && len(snap.Branches) == g.limit {
			snap.Truncated = true
			break
		}
		snap.Branches = append(snap.Branches, ghrefs.Branch{Name: name, SHA: sha, Pulls: g.pulls[name], Open: g.open[name], Target: g.target[name], Protected: g.protected[name]})
	}
	return snap, nil
}

func (g *bareGitHub) head(name string) string {
	return gitCmd(g.t, "", "--git-dir", g.bare, "for-each-ref", "--format=%(objectname)", "refs/heads/"+name)
}

func (g *bareGitHub) BranchNow(_ context.Context, _, name string) (ghrefs.Now, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.onLook != nil {
		g.onLook(name)
	}
	if g.down != nil {
		return ghrefs.Now{}, g.down
	}
	return ghrefs.Now{RepoID: g.id, SHA: g.head(name), Open: g.open[name], Target: g.target[name], CanPush: !g.readOnly}, nil
}

func (g *bareGitHub) DeleteBranch(_ context.Context, _, repoID, name, sha string) (ghrefs.Result, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	require.Equal(g.t, g.id, repoID)
	g.tried = append(g.tried, name)
	if g.onDelete != nil {
		if res, msg, err := g.onDelete(name); res != "" || err != nil {
			return res, msg, err
		}
	}
	switch g.head(name) {
	case "":
		return ghrefs.Gone, "", nil
	case sha:
		gitCmd(g.t, "", "--git-dir", g.bare, "update-ref", "-d", "refs/heads/"+name, sha)
		return ghrefs.Done, "", nil
	}
	return ghrefs.Moved, "", nil
}

func (g *bareGitHub) RestoreBranch(_ context.Context, _, repoID, name, sha string) (ghrefs.Result, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.down != nil {
		return "", "", g.down
	}
	require.Equal(g.t, g.id, repoID)
	if g.head(name) != "" {
		return ghrefs.Moved, "", nil
	}
	gitCmd(g.t, "", "--git-dir", g.bare, "update-ref", "refs/heads/"+name, sha)
	return ghrefs.Done, "", nil
}

type cleanEnv struct {
	*testEnv
	t   *testing.T
	gh  *bareGitHub
	pid string
	n   int
}

func newCleanEnv(t *testing.T) *cleanEnv {
	t.Helper()
	gh := &bareGitHub{t: t, id: "R_42", pulls: map[string][]ghrefs.Pull{}, open: map[string]bool{}, target: map[string]bool{}, protected: map[string]bool{}}
	e := &cleanEnv{t: t, gh: gh}
	e.testEnv, e.pid, gh.bare = readEnv(t, gh, nil)
	id := int64(widgetsRepoID)
	e.exec(t, `UPDATE projects SET github_repo_id = ? WHERE id = ?`, id, e.pid)
	return e
}

// merged 建一个分支：有自己的提交、PR 以 squash 方式合进 base，并由一条线程做出来。返回头提交与线程。
func (e *cleanEnv) merged(name, base string, archived bool) (string, string) {
	e.t.Helper()
	e.n++
	commitTo(e.t, e.gh.bare, name, map[string]string{name + ".txt": name}, "feat: "+name)
	sha := e.gh.head(name)
	e.gh.pulls[name] = []ghrefs.Pull{{Number: e.n, Title: "feat: " + name, State: "merged", Base: base, HeadSHA: sha, MergedAt: int64(e.n) * 1000}}
	tid := e.thread(e.t, e.pid)
	ctx := context.Background()
	require.NoError(e.t, e.st.Q.UpsertGithubPull(ctx, db.UpsertGithubPullParams{RepoID: widgetsRepoID, Number: int64(e.n), RepoFullName: "acme/widgets",
		State: "merged", SameRepo: true, HeadRef: name, HeadSha: sha, BaseRef: base, UpdatedAt: 1}))
	_, err := e.st.Q.LinkThreadPull(ctx, db.LinkThreadPullParams{ThreadID: tid, RepoID: widgetsRepoID, Number: int64(e.n), LinkedAt: 1})
	require.NoError(e.t, err)
	if archived {
		e.exec(e.t, `UPDATE threads SET archived_at = 5 WHERE id = ?`, tid)
		e.work(tid, name, 0, "pushed", 20)
	}
	return sha, tid
}

// work 记一条线程的采样：停在哪个分支、几处没提交、推没推完；checked 小于 10 时结论比采样旧。
func (e *cleanEnv) work(tid, branch string, uncommitted int, state string, checked int) {
	e.t.Helper()
	e.exec(e.t, `INSERT OR REPLACE INTO thread_work_states (thread_id, project_id, head, branch, uncommitted, uncommitted_truncated, commits, commits_truncated, sampled_at, state, unpushed, checked_at)
		VALUES (?, ?, 'h', ?, ?, 0, '[]', 0, 10, ?, 0, ?)`, tid, e.pid, branch, uncommitted, state, checked)
}

func (e *cleanEnv) list() (apigen.ProjectRepoCleanup, []string, map[string]string) {
	e.t.Helper()
	out, err := e.svc.Cleanup(context.Background(), e.pid)
	require.NoError(e.t, err)
	var can []string
	for _, b := range out.Branches {
		can = append(can, b.Branch.Name)
	}
	kept := map[string]string{}
	for _, k := range out.Kept {
		for _, b := range k.Branches {
			kept[b.Name] = string(k.Reason)
		}
	}
	return out, can, kept
}

func input(t *testing.T, heads map[string]string, order ...string) (in apigen.ProjectRepoCleanupInput) {
	t.Helper()
	list := []map[string]string{}
	for _, name := range order {
		list = append(list, map[string]string{"name": name, "sha": heads[name]})
	}
	raw, err := json.Marshal(map[string]any{"branches": list})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &in))
	return in
}

// finish 等这次清理跑完，返回各分支的结果。
func (e *cleanEnv) finish() (map[string]apigen.ProjectRepoCleanupItem, map[string]string) {
	e.t.Helper()
	var log apigen.ProjectRepoCleanupLog
	require.Eventually(e.t, func() bool {
		var err error
		log, err = e.svc.CleanupLog(context.Background(), e.pid)
		require.NoError(e.t, err)
		return !log.Running
	}, 20*time.Second, 20*time.Millisecond)
	e.waitIdle(e.t, e.pid)
	items, got := map[string]apigen.ProjectRepoCleanupItem{}, map[string]string{}
	for _, it := range log.Items {
		require.NotNil(e.t, it.Outcome, it.Branch.Name)
		items[it.Branch.Name], got[it.Branch.Name] = it, string(*it.Outcome)
	}
	return items, got
}

func TestCleanupSurvey(t *testing.T) {
	e := newCleanEnv(t)
	gh := e.gh
	e.merged("ok", "main", true)
	e.merged("newer", "main", true)
	_, tid := e.merged("used", "main", false)
	_, dirty := e.merged("dirty", "main", true)
	e.work(dirty, "dirty", 2, "pushed", 20)
	_, unpushed := e.merged("unpushed", "main", true)
	e.work(unpushed, "unpushed", 0, "unpushed", 20)
	_, stale := e.merged("stale", "main", true)
	e.work(stale, "stale", 0, "pushed", 5)
	_, away := e.merged("away", "main", true)
	e.work(away, "elsewhere-now", 3, "unpushed", 20)
	_, orphan := e.merged("orphan", "main", true)
	e.exec(t, `DELETE FROM threads WHERE id = ?`, orphan)
	e.merged("reopened", "main", true)
	gh.open["reopened"] = true
	e.merged("base-of", "main", true)
	gh.target["base-of"] = true
	e.merged("release", "main", true)
	gh.protected["release"] = true
	e.merged("nested", "ok", true)
	e.merged("ahead", "main", true)
	commitTo(t, gh.bare, "ahead", map[string]string{"more.txt": "x"}, "feat: 合并后又写了一点")
	commitTo(t, gh.bare, "wip", map[string]string{"wip.txt": "x"}, "wip")
	commitTo(t, gh.bare, "closed", map[string]string{"closed.txt": "x"}, "no")
	gh.pulls["closed"] = []ghrefs.Pull{{Number: 90, State: "closed", Base: "main", HeadSHA: gh.head("closed")}}
	tree := gitCmd(t, "", "--git-dir", gh.bare, "rev-parse", "main^{tree}")
	gitCmd(t, "", "--git-dir", gh.bare, "update-ref", "refs/heads/heavy/base", gitCmd(t, "", "--git-dir", gh.bare, "commit-tree", tree, "-m", "root"))
	// 更早的 PR 是另一条还没归档的线程做的，GitHub 只给最近几个；采样里没有分支名的旧行，靠提交认出来；设成基线的分支
	reused, _ := e.merged("reused", "main", true)
	early := e.thread(t, e.pid)
	require.NoError(t, e.st.Q.UpsertGithubPull(context.Background(), db.UpsertGithubPullParams{RepoID: widgetsRepoID, Number: 900, RepoFullName: "acme/widgets",
		State: "closed", SameRepo: true, HeadRef: "reused", HeadSha: "x", BaseRef: "main", UpdatedAt: 1}))
	_, err := e.st.Q.LinkThreadPull(context.Background(), db.LinkThreadPullParams{ThreadID: early, RepoID: widgetsRepoID, Number: 900, LinkedAt: 1})
	require.NoError(t, err)
	lent, _ := e.merged("lent", "main", true)
	holder := e.thread(t, e.pid)
	e.exec(t, `INSERT INTO thread_commits (thread_id, sha, ts) VALUES (?, ?, 1)`, holder, lent)
	require.NotEqual(t, reused, lent)
	e.merged("发布/稳定", "main", true)
	e.exec(t, `UPDATE projects SET base_branch = '发布/稳定' WHERE id = ?`, e.pid)
	// 另一条线程停在已经合并的分支上，没经过它的 PR
	e.merged("borrowed", "main", true)
	other := e.thread(t, e.pid)
	e.work(other, "borrowed", 0, "pushed", 20)

	e.sync(t, e.pid)
	e.merged("late", "main", true) // 镜像里还没有
	out, can, kept := e.list()
	assert.True(t, out.Supported && out.CanDelete)
	assert.Equal(t, []string{"away", "newer", "ok"}, can, "最近合并的在前")
	assert.Equal(t, []string{"orphan"}, untracked(out), "线程删了就没有记录，单独列")
	assert.Equal(t, map[string]string{"used": "used", "dirty": "used", "unpushed": "used", "borrowed": "used", "reused": "used", "lent": "used", "stale": "archived",
		"reopened": "open", "base-of": "target", "nested": "elsewhere", "ahead": "ahead", "wip": "unmerged", "closed": "closed",
		"heavy/base": "unrelated", "late": "syncing"}, kept, "默认分支与受保护的分支两边都不出现")
	for _, k := range out.Kept {
		if k.Reason == apigen.RepoKeptUsed {
			require.NotNil(t, k.Branches[len(k.Branches)-1].Thread)
			assert.Contains(t, []string{tid, dirty, unpushed, other, early, holder}, k.Branches[0].Thread.ID)
		}
	}
}

func TestCleanupDelete(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "gone", "ruled"} {
		heads[n], _ = e.merged(n, "main", true)
	}
	heads["used"], _ = e.merged("used", "main", false)
	e.sync(t, e.pid)
	in := input(t, heads, "a", "b", "c", "d", "gone", "ruled", "used", "a")

	// 名单打开之后：b 又有了提交；gone 被别人删掉。轮到 c 之前它又动了；d 刚好也被别人删掉
	commitTo(t, e.gh.bare, "b", map[string]string{"b2": "x"}, "feat: 又写了一点")
	gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "-d", "refs/heads/gone")
	e.gh.onDelete = func(name string) (ghrefs.Result, string, error) {
		switch name {
		case "c":
			gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "refs/heads/c", heads["a"])
		case "d":
			gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "-d", "refs/heads/d")
		case "ruled":
			return ghrefs.Ruled, "Cannot delete this branch", nil
		}
		return "", "", nil
	}
	log, err := e.svc.StartCleanup(context.Background(), e.pid, in)
	require.NoError(t, err)
	require.Len(t, log.Items, 7, "重复的只算一次")
	items, got := e.finish()
	assert.Equal(t, map[string]string{"a": "done", "b": "moved", "c": "moved", "d": "gone", "gone": "gone", "ruled": "ruled", "used": "kept"}, got)
	assert.Equal(t, []string{"a", "c", "d", "ruled"}, e.gh.tried, "已经知道不能删的不去试")
	assert.Equal(t, "used", *items["used"].KeptReason)
	assert.Equal(t, "Cannot delete this branch", *items["ruled"].Detail)
	assert.Equal(t, "feat: a", items["a"].Branch.Commit.Subject)
	assert.NotEmpty(t, e.gh.head("b"))
	assert.NotEmpty(t, e.gh.head("used"))

	// 页面上马上就看不到了
	br, err := e.svc.Branches(context.Background(), e.pid, false)
	require.NoError(t, err)
	for _, b := range br.Branches {
		assert.NotEqual(t, "a", b.Name)
	}

	// 恢复：用原来的提交号建回来，页面上也马上有；再点一次不出错
	ctx := context.Background()
	for range 2 {
		it, err := e.svc.RestoreBranch(ctx, e.pid, items["a"].ID)
		require.NoError(t, err)
		require.NotNil(t, it.Restored)
	}
	assert.Equal(t, heads["a"], e.gh.head("a"))
	e.waitIdle(t, e.pid)
	out, can, _ := e.list()
	assert.Contains(t, can, "a")
	for _, b := range out.Branches {
		assert.Equal(t, b.Branch.Name == "a", b.Restored, "刚恢复的不预先勾上")
	}

	// 没删掉的不能恢复
	_, err = e.svc.RestoreBranch(ctx, e.pid, items["b"].ID)
	var re *Error
	require.ErrorAs(t, err, &re)
	assert.Equal(t, "not_found", re.Code)
}

// 开始之后、轮到它之前才有变化的：新开了 PR、有 PR 要合进它、又有线程用上它，都不删。
func TestCleanupChangesMidRun(t *testing.T) {
	e := newCleanEnv(t)
	heads, tids := map[string]string{}, map[string]string{}
	names := []string{"a", "opened", "target", "woken", "b"}
	for _, n := range names {
		heads[n], tids[n] = e.merged(n, "main", true)
	}
	e.sync(t, e.pid)
	e.gh.onLook = func(name string) {
		switch name {
		case "opened":
			e.gh.open[name] = true
		case "target":
			e.gh.target[name] = true
		case "woken":
			e.exec(t, `UPDATE threads SET archived_at = NULL WHERE id = ?`, tids[name])
		}
	}
	_, err := e.svc.StartCleanup(context.Background(), e.pid, input(t, heads, names...))
	require.NoError(t, err)
	items, got := e.finish()
	assert.Equal(t, map[string]string{"a": "done", "opened": "kept", "target": "kept", "woken": "kept", "b": "done"}, got)
	assert.Equal(t, []string{"open", "target", "used"}, []string{*items["opened"].KeptReason, *items["target"].KeptReason, *items["woken"].KeptReason})
	assert.Equal(t, []string{"a", "b"}, e.gh.tried)
}

// 分支太多、名单没查全时重试：上次其实删掉了的单独查一次就知道，不能变成既不能重试也不能恢复。
func TestCleanupRetryTruncated(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	for _, n := range []string{"y", "z"} {
		heads[n], _ = e.merged(n, "main", true)
	}
	e.sync(t, e.pid)
	e.gh.onDelete = func(name string) (ghrefs.Result, string, error) {
		gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "-d", "refs/heads/"+name)
		return "", "", errors.New("dial tcp: i/o timeout")
	}
	ctx := context.Background()
	log, err := e.svc.StartCleanup(ctx, e.pid, input(t, heads, "y", "z"))
	require.NoError(t, err)
	e.finish()
	e.gh.limit = 1
	gitCmd(t, "", "--git-dir", e.gh.bare, "branch", "another", "main")
	_, err = e.svc.StartCleanup(ctx, e.pid, apigen.ProjectRepoCleanupInput{Retry: &log.Items[0].Run})
	require.NoError(t, err)
	items, got := e.finish()
	assert.Equal(t, map[string]string{"y": "done", "z": "done"}, got)
	e.gh.onDelete = nil
	it, err := e.svc.RestoreBranch(ctx, e.pid, items["y"].ID)
	require.NoError(t, err)
	assert.True(t, *it.Restored)
}

// 名单没查全时重试，分支还在：是不是受保护没核对过，不能删；查全了再重新勾。
func TestCleanupRetryUnlisted(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{"foreign": e.foreign("foreign")}
	heads["mine"], _ = e.merged("mine", "main", true)
	e.sync(t, e.pid)
	e.gh.onDelete = func(string) (ghrefs.Result, string, error) { return "", "", errors.New("dial tcp: i/o timeout") }
	in := ticked(t, heads, "foreign", "mine")
	ctx := context.Background()
	log, err := e.svc.StartCleanup(ctx, e.pid, in)
	require.NoError(t, err)
	_, got := e.finish()
	require.Equal(t, map[string]string{"foreign": "offline", "mine": "offline"}, got)

	e.gh.onDelete, e.gh.tried, e.gh.limit = nil, nil, 1
	e.gh.protected["foreign"], e.gh.protected["mine"] = true, true
	gitCmd(t, "", "--git-dir", e.gh.bare, "branch", "another", "main")
	_, err = e.svc.StartCleanup(ctx, e.pid, apigen.ProjectRepoCleanupInput{Retry: &log.Items[0].Run})
	require.NoError(t, err)
	items, got := e.finish()
	assert.Equal(t, map[string]string{"foreign": "kept", "mine": "kept"}, got)
	assert.Equal(t, "unsure", *items["foreign"].KeptReason)
	assert.Empty(t, e.gh.tried)
	assert.Equal(t, heads["foreign"], e.gh.head("foreign"))
	assert.Equal(t, heads["mine"], e.gh.head("mine"))
}

// 同一个地址后来换成了另一个仓库（同名重建、共享历史的 fork）：旧记录不能拿来在新仓库里删或建。仓库只是改了名，id 没变，照常能用。
func TestCleanupRepoIdentity(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	heads["a"], _ = e.merged("a", "main", true)
	heads["b"], _ = e.merged("b", "main", true)
	e.sync(t, e.pid)
	e.gh.onDelete = func(name string) (ghrefs.Result, string, error) {
		if name == "b" {
			return "", "", errors.New("dial tcp: connection refused")
		}
		return "", "", nil
	}
	ctx := context.Background()
	_, err := e.svc.StartCleanup(ctx, e.pid, input(t, heads, "a", "b"))
	require.NoError(t, err)
	items, got := e.finish()
	require.Equal(t, map[string]string{"a": "done", "b": "offline"}, got)
	e.gh.onDelete = nil

	e.gh.id = "R_other"
	run := items["b"].Run
	retry := apigen.ProjectRepoCleanupInput{Retry: &run}
	_, err = e.svc.StartCleanup(ctx, e.pid, retry)
	require.ErrorIs(t, err, errOtherRepo)
	assert.Equal(t, heads["b"], e.gh.head("b"))
	it, err := e.svc.RestoreBranch(ctx, e.pid, items["a"].ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.RepoRestoreOtherRepo, *it.RestoreIssue)
	assert.Empty(t, e.gh.head("a"))

	e.gh.id = "R_42"
	e.exec(t, `UPDATE projects SET repo_url = ? WHERE id = ?`, "https://github.com/acme/renamed", e.pid)
	log, err := e.svc.CleanupLog(ctx, e.pid)
	require.NoError(t, err)
	assert.Len(t, log.Items, 2, "改名后记录还在")
	it, err = e.svc.RestoreBranch(ctx, e.pid, items["a"].ID)
	require.NoError(t, err)
	assert.Nil(t, it.RestoreIssue)
	assert.Equal(t, heads["a"], e.gh.head("a"))
}

// 删到一半地址换成了另一个仓库：剩下的不删。
func TestCleanupRepoSwappedMidRun(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	heads["a"], _ = e.merged("a", "main", true)
	heads["b"], _ = e.merged("b", "main", true)
	e.sync(t, e.pid)
	e.gh.onLook = func(name string) {
		if name == "b" {
			e.gh.id = "R_other"
		}
	}
	_, err := e.svc.StartCleanup(context.Background(), e.pid, input(t, heads, "a", "b"))
	require.NoError(t, err)
	_, got := e.finish()
	assert.Equal(t, map[string]string{"a": "done", "b": "offline"}, got)
	assert.Equal(t, []string{"a"}, e.gh.tried)
}

// 恢复时同名分支又有了、或没问到 GitHub：写明原因，之后还能再试。
func TestRestoreBranchFails(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	heads["a"], _ = e.merged("a", "main", true)
	e.sync(t, e.pid)
	ctx := context.Background()
	_, err := e.svc.StartCleanup(ctx, e.pid, input(t, heads, "a"))
	require.NoError(t, err)
	items, _ := e.finish()
	e.gh.down = errors.New("dial tcp: connection refused")
	it, err := e.svc.RestoreBranch(ctx, e.pid, items["a"].ID)
	require.NoError(t, err)
	assert.Nil(t, it.Restored)
	assert.Equal(t, apigen.RepoRestoreOffline, *it.RestoreIssue)
	e.gh.down = nil
	main := e.gh.head("main")
	gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "refs/heads/a", main)
	it, err = e.svc.RestoreBranch(ctx, e.pid, items["a"].ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.RepoRestoreExists, *it.RestoreIssue)
	assert.Equal(t, main, e.gh.head("a"), "不覆盖同名分支")
	issue := func() *apigen.ProjectRepoCleanupItemRestoreIssue {
		_, err := e.svc.Cleanup(ctx, e.pid)
		require.NoError(t, err)
		log, err := e.svc.CleanupLog(ctx, e.pid)
		require.NoError(t, err)
		require.Len(t, log.Items, 1)
		return log.Items[0].RestoreIssue
	}
	require.NotNil(t, issue(), "同名的还在")
	assert.Equal(t, apigen.RepoRestoreExists, *issue())
	gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "-d", "refs/heads/a")
	assert.Nil(t, issue(), "同名的没了，又能恢复")
	it, err = e.svc.RestoreBranch(ctx, e.pid, items["a"].ID)
	require.NoError(t, err)
	assert.Nil(t, it.RestoreIssue)
	assert.Equal(t, heads["a"], e.gh.head("a"))
}

// 删到一半断网：连着两个没回应就停，剩下的不再试；重试只排没删成的，上次其实删掉了的算删掉。
func TestCleanupOffline(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	names := []string{"a", "b", "c", "d", "e"}
	for _, n := range names {
		heads[n], _ = e.merged(n, "main", true)
	}
	e.sync(t, e.pid)
	down := errors.New("dial tcp: connection refused")
	e.gh.onDelete = func(name string) (ghrefs.Result, string, error) {
		if name == "a" {
			return "", "", nil
		}
		if name == "b" { // 删掉了，但答复没回来
			gitCmd(t, "", "--git-dir", e.gh.bare, "update-ref", "-d", "refs/heads/b")
		}
		return "", "", down
	}
	ctx := context.Background()
	log, err := e.svc.StartCleanup(ctx, e.pid, input(t, heads, names...))
	require.NoError(t, err)
	_, got := e.finish()
	assert.Equal(t, map[string]string{"a": "done", "b": "offline", "c": "offline", "d": "offline", "e": "offline"}, got)
	assert.Equal(t, []string{"a", "b", "c"}, e.gh.tried)

	run := log.Items[0].Run
	e.gh.onDelete, e.gh.down = nil, down
	_, err = e.svc.StartCleanup(ctx, e.pid, apigen.ProjectRepoCleanupInput{Retry: &run})
	var re *Error
	require.ErrorAs(t, err, &re)
	assert.Equal(t, "github_unavailable", re.Code)
	_, got = e.finish()
	assert.Equal(t, "offline", got["c"], "还是没问到：原来的结果不动")

	e.gh.down = nil
	_, err = e.svc.StartCleanup(ctx, e.pid, apigen.ProjectRepoCleanupInput{Retry: &run})
	require.NoError(t, err)
	_, got = e.finish()
	assert.Equal(t, map[string]string{"a": "done", "b": "done", "c": "done", "d": "done", "e": "done"}, got)
	assert.Equal(t, []string{"a", "b", "c", "c", "d", "e"}, e.gh.tried)
	_, err = e.svc.StartCleanup(ctx, e.pid, apigen.ProjectRepoCleanupInput{Retry: &run})
	require.Error(t, err, "没有要重试的")
}

func TestCleanupRefused(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	heads["a"], _ = e.merged("a", "main", true)
	heads["b"], _ = e.merged("b", "main", true)
	e.sync(t, e.pid)
	ctx := context.Background()

	// 没有写权限：名单照样看，删不了
	e.gh.readOnly = true
	out, can, _ := e.list()
	assert.False(t, out.CanDelete)
	assert.Len(t, can, 2)
	_, err := e.svc.StartCleanup(ctx, e.pid, input(t, heads, "a"))
	require.ErrorIs(t, err, errNoPush)
	e.gh.readOnly = false

	// 删的时候才被收回权限：后面的不再试
	entered, leave := make(chan struct{}), make(chan struct{})
	e.gh.onDelete = func(string) (ghrefs.Result, string, error) {
		close(entered)
		<-leave
		return ghrefs.Denied, "no permission", nil
	}
	_, err = e.svc.StartCleanup(ctx, e.pid, input(t, heads, "a", "b"))
	require.NoError(t, err)
	<-entered
	_, err = e.svc.StartCleanup(ctx, e.pid, input(t, heads, "b"))
	require.ErrorIs(t, err, errCleanupRunning)
	close(leave)
	_, got := e.finish()
	assert.Equal(t, map[string]string{"a": "denied", "b": "denied"}, got)
	assert.Equal(t, []string{"a"}, e.gh.tried)

	// 没问到 GitHub：名单说明原因，不是空名单
	e.gh.down = errors.New("dial tcp: connection refused")
	out, _, _ = e.list()
	require.NotNil(t, out.Issue)
	assert.Equal(t, apigen.RepoPullsUnreachable, out.Issue.Reason)
}

// 删到一半进程退出：没轮到的在下次启动时记成被中断，可以重试。
func TestCleanupInterrupted(t *testing.T) {
	e := newCleanEnv(t)
	ctx := context.Background()
	sha, _ := e.merged("a", "main", true)
	require.NoError(t, e.st.Q.InsertBranchCleanup(ctx, db.InsertBranchCleanupParams{ProjectID: e.pid, RepoID: "R_42", Run: "r1", Name: "a", Sha: sha, Branch: `{"name":"a"}`, CreatedAt: 1}))
	svc, err := New(e.svc.cfg, e.st, nil, e.gh)
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	log, err := svc.CleanupLog(ctx, e.pid)
	require.NoError(t, err)
	require.Len(t, log.Items, 1)
	assert.Equal(t, apigen.RepoCleanupInterrupted, *log.Items[0].Outcome)
}

// foreign 建一个不是在 Oryn 里做的分支：已经合并，没有任何线程记录。返回头提交。
func (e *cleanEnv) foreign(name string) string {
	e.t.Helper()
	sha, tid := e.merged(name, "main", true)
	e.exec(e.t, `DELETE FROM threads WHERE id = ?`, tid)
	return sha
}

func untracked(out apigen.ProjectRepoCleanup) (names []string) {
	for _, b := range out.NoThread {
		names = append(names, b.Branch.Name)
	}
	return names
}

// ticked 是主人单独勾了 names 这几个的请求。
func ticked(t *testing.T, heads map[string]string, names ...string) apigen.ProjectRepoCleanupInput {
	in := input(t, heads, names...)
	for i := range in.Branches {
		in.Branches[i].NoThread = new(true)
	}
	return in
}

// 没有记录与没查到是两回事：查询出错、PR 与线程的关联查不了时，一个也不能当成没有线程记录；同一个仓库挂在别的项目里，
// 那边的线程也算。
func TestCleanupNoThreadUnknown(t *testing.T) {
	e := newCleanEnv(t)
	e.merged("mine", "main", true)
	heads := map[string]string{}
	all := []string{"away", "elsewhere", "pushed", "credited", "unnamed", "tree", "linked", "detached"}
	for _, n := range all {
		heads[n] = e.foreign(n)
	}
	e.sync(t, e.pid)
	out, can, _ := e.list()
	assert.Equal(t, []string{"mine"}, can)
	assert.ElementsMatch(t, all, untracked(out))

	twin := e.project(t, widgetsURL)
	e.exec(t, `UPDATE projects SET github_repo_id = ? WHERE id = ?`, int64(widgetsRepoID), twin)
	there, pusher := e.thread(t, twin), e.thread(t, twin)
	e.exec(t, `INSERT INTO thread_work_states (thread_id, project_id, head, branch, uncommitted, uncommitted_truncated, commits, commits_truncated, sampled_at, state, unpushed, checked_at)
		VALUES (?, ?, 'h', 'elsewhere', 0, 0, '[]', 0, 10, 'pushed', 0, 20)`, there, twin)
	e.exec(t, `INSERT INTO repo_pushes (project_id, thread_id, orb_id, ref, old_sha, new_sha, pushed_at) VALUES (?, ?, 'o', 'refs/heads/pushed', 'a', 'b', 1)`, twin, pusher)
	// 推送记录过期清掉了，提交的归属还在；旧采样没有分支名，从提交认
	e.exec(t, `INSERT INTO repo_commit_threads (project_id, sha, thread_id, source, linked_at) VALUES (?, ?, ?, 'push', 1)`, twin, heads["credited"], pusher)
	e.exec(t, `INSERT INTO thread_work_states (thread_id, project_id, head, uncommitted, uncommitted_truncated, commits, commits_truncated, sampled_at, state, unpushed, checked_at)
		VALUES (?, ?, 'h2', 0, 0, ?, 0, 10, 'unpushed', 1, 20)`, e.thread(t, twin), twin, `["h2","`+heads["unnamed"]+`"]`)
	e.exec(t, `UPDATE threads SET worktree = '{"path":"/w","branch":"tree"}' WHERE id = ?`, e.thread(t, twin))
	// 关联到 PR 但没有那个 PR 的记录：按编号认；停在别的分支名上、提交却是这一个：按头提交认
	_, err := e.st.Q.LinkThreadPull(context.Background(), db.LinkThreadPullParams{ThreadID: e.thread(t, twin), RepoID: widgetsRepoID, Number: int64(e.gh.pulls["linked"][0].Number), LinkedAt: 1})
	require.NoError(t, err)
	e.exec(t, `DELETE FROM github_pulls WHERE head_ref = 'linked'`)
	e.exec(t, `INSERT INTO thread_work_states (thread_id, project_id, head, branch, uncommitted, uncommitted_truncated, commits, commits_truncated, sampled_at, state, unpushed, checked_at)
		VALUES (?, ?, ?, 'renamed', 0, 0, '[]', 0, 10, 'pushed', 0, 20)`, e.thread(t, twin), twin, heads["detached"])
	used := map[string]string{"elsewhere": "used", "pushed": "used", "credited": "used", "unnamed": "used", "tree": "used", "linked": "used", "detached": "used"}
	out, _, kept := e.list()
	assert.Equal(t, []string{"away"}, untracked(out))
	assert.Equal(t, used, kept)
	e.exec(t, `UPDATE projects SET github_repo_id = NULL WHERE id = ?`, twin)
	out, _, kept = e.list()
	assert.Equal(t, []string{"away"}, untracked(out))
	assert.Equal(t, used, kept, "那个项目还没绑上仓库编号，按地址认")

	e.exec(t, `UPDATE projects SET github_repo_id = NULL WHERE id = ?`, e.pid)
	out, _, kept = e.list()
	assert.Empty(t, untracked(out))
	assert.Equal(t, "unsure", kept["away"])
	e.exec(t, `UPDATE projects SET github_repo_id = ? WHERE id = ?`, int64(widgetsRepoID), e.pid)

	for _, table := range []string{"thread_work_states", "thread_commits", "repo_commit_threads"} {
		e.exec(t, `ALTER TABLE `+table+` RENAME TO hidden`)
		out, can, kept = e.list()
		assert.Empty(t, append(untracked(out), can...), table)
		assert.Equal(t, map[string]string{"mine": "unsure", "away": "unsure", "elsewhere": "unsure", "pushed": "unsure", "credited": "unsure", "unnamed": "unsure", "tree": "unsure", "linked": "unsure", "detached": "unsure"}, kept, table)
		e.exec(t, `ALTER TABLE hidden RENAME TO `+table)
	}
}

// 归档的线程不知道推没推完：单独的原因，带上那条线程。同时又没查全的归「没查出来」，那才值得重新查。
func TestCleanupArchivedOrUnsure(t *testing.T) {
	e := newCleanEnv(t)
	head, stale := e.merged("stale", "main", true)
	e.work(stale, "stale", 0, "pushed", 5) // 采样之后没再核对过
	_, never := e.merged("never", "main", true)
	e.exec(t, `DELETE FROM thread_work_states WHERE thread_id = ?`, never)
	e.merged("done", "main", true)
	e.foreign("old")
	e.sync(t, e.pid)
	threads := func(out apigen.ProjectRepoCleanup) map[string]string {
		m := map[string]string{}
		for _, k := range out.Kept {
			for _, b := range k.Branches {
				if b.Thread != nil {
					m[b.Name] = b.Thread.ID
				}
			}
		}
		return m
	}
	out, can, kept := e.list()
	assert.Equal(t, []string{"done"}, can)
	assert.Equal(t, map[string]string{"stale": "archived", "never": "archived"}, kept)
	assert.Equal(t, map[string]string{"stale": stale, "never": never}, threads(out))

	_, err := e.svc.StartCleanup(context.Background(), e.pid, ticked(t, map[string]string{"stale": head}, "stale"))
	require.NoError(t, err)
	items, got := e.finish()
	assert.Equal(t, map[string]string{"stale": "kept"}, got, "绕过界面也不删")
	assert.Equal(t, "archived", *items["stale"].KeptReason)
	assert.Empty(t, e.gh.tried)

	e.exec(t, `UPDATE projects SET github_repo_id = NULL WHERE id = ?`, e.pid)
	_, _, kept = e.list()
	assert.Equal(t, "unsure", kept["stale"], "PR 与线程的关联也没查全")
	e.exec(t, `UPDATE projects SET github_repo_id = ? WHERE id = ?`, int64(widgetsRepoID), e.pid)
	e.exec(t, `ALTER TABLE thread_commits RENAME TO hidden`)
	_, can, kept = e.list()
	assert.Empty(t, can)
	assert.Equal(t, map[string]string{"stale": "unsure", "never": "unsure", "done": "unsure", "old": "unsure"}, kept, "查询出错")
	e.exec(t, `ALTER TABLE hidden RENAME TO thread_commits`)

	// 旧采样没有分支名、提交又没记全：不能说「没有线程记录」，也不能指认是哪条线程。推完了的、没归档的都一样
	e.exec(t, `UPDATE thread_work_states SET branch = NULL, commits_truncated = 1 WHERE thread_id = ?`, stale)
	for _, q := range []string{`UPDATE thread_work_states SET checked_at = 20 WHERE thread_id = ?`, `UPDATE threads SET archived_at = NULL WHERE id = ?`} {
		out, _, kept = e.list()
		assert.Empty(t, untracked(out))
		assert.Equal(t, "incomplete", kept["old"])
		assert.NotContains(t, threads(out), "old")
		e.exec(t, q, stale)
	}
	out, _, kept = e.list()
	assert.Empty(t, untracked(out))
	assert.Equal(t, "incomplete", kept["old"])
	assert.Equal(t, never, threads(out)["never"], "真有关联的照样带线程")
	old := map[string]string{"old": e.gh.head("old")}
	_, err = e.svc.StartCleanup(context.Background(), e.pid, ticked(t, old, "old"))
	require.NoError(t, err)
	items, _ = e.finish()
	assert.Equal(t, "incomplete", *items["old"].KeptReason)
	assert.Empty(t, e.gh.tried)
}

// 没有线程记录的要逐个写明才删；写明了也只放开这一条，别的原因照样拦。删掉的能恢复，恢复后还在这一组。
func TestCleanupNoThreadDelete(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	for _, n := range []string{"old", "silent", "opened", "locked", "ahead"} {
		heads[n] = e.foreign(n)
	}
	heads["busy"], _ = e.merged("busy", "main", false)
	commitTo(t, e.gh.bare, "ahead", map[string]string{"more": "x"}, "feat: 又写了一点")
	heads["ahead"] = e.gh.head("ahead")
	commitTo(t, e.gh.bare, "wip", map[string]string{"wip": "x"}, "wip")
	heads["wip"], heads["main"] = e.gh.head("wip"), e.gh.head("main")
	e.gh.open["opened"], e.gh.protected["locked"] = true, true
	e.sync(t, e.pid)

	ctx := context.Background()
	_, err := e.svc.StartCleanup(ctx, e.pid, input(t, heads, "silent"))
	require.NoError(t, err)
	items, got := e.finish()
	assert.Equal(t, map[string]string{"silent": "kept"}, got)
	assert.Equal(t, "no_thread", *items["silent"].KeptReason)
	assert.Empty(t, e.gh.tried)

	_, err = e.svc.StartCleanup(ctx, e.pid, ticked(t, heads, "old", "opened", "locked", "ahead", "busy", "wip", "main"))
	require.NoError(t, err)
	items, got = e.finish()
	assert.Equal(t, []string{"old"}, e.gh.tried)
	assert.Equal(t, "done", got["old"])
	why := map[string]string{}
	for _, n := range []string{"opened", "locked", "ahead", "busy", "wip", "main"} {
		require.Equal(t, "kept", got[n], n)
		why[n] = *items[n].KeptReason
	}
	assert.Equal(t, map[string]string{"opened": "open", "locked": "protected", "ahead": "ahead", "busy": "used", "wip": "unmerged", "main": "protected"}, why)

	_, err = e.svc.RestoreBranch(ctx, e.pid, items["old"].ID)
	require.NoError(t, err)
	assert.Equal(t, heads["old"], e.gh.head("old"))
	e.waitIdle(t, e.pid)
	out, can, _ := e.list()
	assert.Empty(t, can)
	assert.ElementsMatch(t, []string{"old", "silent"}, untracked(out))
}

// 勾上之后、轮到它之前才变的：有线程用上了、查不到了、又有新提交、新开了 PR，都跳过；没回应的重试时仍记得是主人单独勾的。
func TestCleanupNoThreadMidRun(t *testing.T) {
	e := newCleanEnv(t)
	heads := map[string]string{}
	names := []string{"a", "taken", "moved", "opened", "offline", "blind"}
	for _, n := range names {
		heads[n] = e.foreign(n)
	}
	e.sync(t, e.pid)
	worker := e.thread(t, e.pid)
	e.gh.onLook = func(name string) {
		switch name {
		case "taken":
			e.work(worker, "taken", 0, "pushed", 20)
		case "moved":
			commitTo(t, e.gh.bare, "moved", map[string]string{"m2": "x"}, "feat: 又写了一点")
		case "opened":
			e.gh.open[name] = true
		case "blind":
			e.exec(t, `ALTER TABLE thread_work_states RENAME TO hidden`)
		}
	}
	e.gh.onDelete = func(name string) (ghrefs.Result, string, error) {
		if name == "offline" {
			return "", "", errors.New("dial tcp: connection refused")
		}
		return "", "", nil
	}
	ctx := context.Background()
	_, err := e.svc.StartCleanup(ctx, e.pid, ticked(t, heads, names...))
	require.NoError(t, err)
	items, got := e.finish()
	e.exec(t, `ALTER TABLE hidden RENAME TO thread_work_states`)
	assert.Equal(t, map[string]string{"a": "done", "taken": "kept", "moved": "moved", "opened": "kept", "offline": "offline", "blind": "kept"}, got)
	assert.Equal(t, []string{"used", "open", "unsure"}, []string{*items["taken"].KeptReason, *items["opened"].KeptReason, *items["blind"].KeptReason})
	assert.Equal(t, []string{"a", "offline"}, e.gh.tried)

	e.gh.onLook, e.gh.onDelete = nil, nil
	run := items["offline"].Run
	_, err = e.svc.StartCleanup(ctx, e.pid, apigen.ProjectRepoCleanupInput{Retry: &run})
	require.NoError(t, err)
	_, got = e.finish()
	assert.Equal(t, "done", got["offline"])
}
