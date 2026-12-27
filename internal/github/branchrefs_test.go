package github

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/github/ghrefs"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
)

// bareWidgets 给 acme/widgets 建裸仓库，main 上一个提交；返回在裸仓库里跑 git 的函数与那个提交。
func bareWidgets(t *testing.T, e *testEnv) (func(args ...string) string, string) {
	t.Helper()
	e.fake.GitRoot = t.TempDir()
	rp := e.widgets()
	rp.Permissions = map[string]string{"owner": "write"}
	require.NoError(t, e.fake.InitRepo(rp.FullName))
	bare := e.fake.BarePath(rp.FullName)
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"--git-dir", bare}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	return git, git("rev-parse", "refs/heads/main")
}

func TestBranchSnapshot(t *testing.T) {
	e := newEnv(t)
	git, first := bareWidgets(t, e)
	e.userEnv()
	for _, b := range []string{"done", "again", "stack", "rel"} {
		git("branch", b, "main")
	}
	pull := func(n int64, head, base string, merged bool, fork int64) {
		p := githubtest.Pull{HeadRef: head, BaseRef: base, HeadSHA: first, HeadRepoID: fork}
		p.RepoID, p.Number, p.State, p.Title = 42, n, "open", head
		if merged {
			p.State, p.MergedAt = "closed", time.Unix(1700000000, 0)
		}
		e.fake.AddPull(p)
	}
	pull(1, "done", "main", true, 0)
	pull(2, "again", "main", true, 0)
	pull(3, "again", "stack", false, 0)
	pull(4, "done", "main", false, 99) // 别人 fork 里的同名分支
	e.fake.ProtectedBranches = []string{"rel"}
	// 本仓库是 fork：从自己的分支给上游开着 PR
	git("branch", "upstream", "main")
	pull(5, "upstream", "main", true, 0)
	e.fake.CrossPulls = map[string]bool{"upstream": true}

	snap, err := e.s.BranchSnapshot(e.ctx, e.project("https://github.com/acme/widgets"))
	require.NoError(t, err)
	assert.True(t, snap.CanPush)
	assert.Equal(t, "owner", snap.Login)
	assert.Equal(t, "main", snap.Default)
	by := map[string]ghrefs.Branch{}
	for _, b := range snap.Branches {
		by[b.Name] = b
	}
	require.Len(t, by, 6)
	assert.True(t, by["upstream"].Open, "开给上游的也算")
	assert.False(t, by["done"].Open, "fork 里同名分支的 PR 不算")
	require.Len(t, by["done"].Pulls, 1)
	assert.Equal(t, ghrefs.Pull{Number: 1, Title: "done", URL: "https://github.com/Acme/Widgets/pull/1", State: "merged", Base: "main", HeadSHA: first, MergedAt: 1700000000000}, by["done"].Pulls[0])
	assert.True(t, by["again"].Open)
	assert.True(t, by["stack"].Target)
	assert.True(t, by["rel"].Protected)

	snap, err = e.s.BranchSnapshot(e.ctx, e.project("https://gitlab.com/acme/widgets"))
	require.NoError(t, err)
	assert.Nil(t, snap)
}

func TestMoveBranch(t *testing.T) {
	e := newEnv(t)
	git, first := bareWidgets(t, e)
	e.userEnv()
	p := e.project("https://github.com/acme/widgets")
	next := git("commit-tree", first+"^{tree}", "-p", first, "-m", "next")
	for _, b := range []string{"a", "moved", "ruled", "denied"} {
		git("branch", b, first)
	}
	refs := func() string { return git("for-each-ref", "--format=%(refname:short)", "refs/heads/") }
	del := func(name, sha string) (ghrefs.Result, string) {
		t.Helper()
		res, detail, err := e.s.DeleteBranch(e.ctx, p, "R_42", name, sha)
		require.NoError(t, err)
		return res, detail
	}
	restore := func(name, sha string) ghrefs.Result {
		t.Helper()
		res, _, err := e.s.RestoreBranch(e.ctx, p, "R_42", name, sha)
		require.NoError(t, err)
		return res
	}

	res, _ := del("a", first)
	assert.Equal(t, ghrefs.Done, res)
	assert.NotContains(t, refs(), "a\n")
	res, _ = del("a", first)
	assert.Equal(t, ghrefs.Gone, res)
	assert.Equal(t, ghrefs.Done, restore("a", first))
	assert.Equal(t, first, git("rev-parse", "refs/heads/a"))

	// 看名单之后又推了提交：不删；恢复时已有同名分支：不覆盖
	git("update-ref", "refs/heads/moved", next)
	res, _ = del("moved", first)
	assert.Equal(t, ghrefs.Moved, res)
	assert.Equal(t, ghrefs.Moved, restore("moved", first))
	assert.Equal(t, next, git("rev-parse", "refs/heads/moved"))

	assert.Equal(t, ghrefs.Missing, restore("lost", strings.Repeat("ab", 20)))

	e.fake.RefRules = map[string]string{"ruled": "Cannot delete this branch"}
	res, detail := del("ruled", first)
	assert.Equal(t, ghrefs.Ruled, res)
	assert.Equal(t, "Cannot delete this branch", detail)

	e.fake.Repos[0].Permissions = map[string]string{"owner": "read"}
	res, _ = del("denied", first)
	assert.Equal(t, ghrefs.Denied, res)
	assert.Contains(t, refs(), "denied")

	// 分支删掉了，但没等到回应：看一眼就知道成了
	e.fake.Repos[0].Permissions = map[string]string{"owner": "write"}
	e.fake.DropRefUpdates = 1
	res, _ = del("a", first)
	assert.Equal(t, ghrefs.Done, res)

	e.fake.AddPull(githubtest.Pull{Issue: githubtest.Issue{RepoID: 42, Number: 9, State: "open"}, HeadRef: "moved", BaseRef: "ruled"})
	now, err := e.s.BranchNow(e.ctx, p, "moved")
	require.NoError(t, err)
	assert.Equal(t, ghrefs.Now{RepoID: "R_42", SHA: next, Open: true, CanPush: true}, now)
	now, err = e.s.BranchNow(e.ctx, p, "ruled")
	require.NoError(t, err)
	assert.Equal(t, ghrefs.Now{RepoID: "R_42", SHA: first, Target: true, CanPush: true}, now)
	now, err = e.s.BranchNow(e.ctx, p, "a")
	require.NoError(t, err)
	assert.Empty(t, now.SHA)

	// 连不上：报错，不当成任何结果
	e.fake.Close()
	_, _, err = e.s.DeleteBranch(e.ctx, p, "R_42", "denied", first)
	require.Error(t, err)
	assert.True(t, IsUpstream(err))
}
