package orbdrt

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// codeEnv 是一台环境：自己的家目录与 ~/workspace/repo。
type codeEnv struct {
	t    *testing.T
	rt   *Runtime
	repo string
}

func newCodeEnv(t *testing.T, origin string) *codeEnv {
	rt := startRuntime(t, newFakeCP(t), nil)
	home, err := filepath.EvalSymlinks(rt.home)
	require.NoError(t, err)
	e := &codeEnv{t: t, rt: rt, repo: filepath.Join(home, "workspace", "repo")}
	require.NoError(t, os.MkdirAll(filepath.Dir(e.repo), 0o755))
	if origin != "" {
		gitIn(t, home, filepath.Dir(e.repo), "clone", "-q", origin, e.repo)
	}
	setWorkdir(rt, e.repo)
	return e
}

func (e *codeEnv) git(args ...string) string {
	e.t.Helper()
	return gitIn(e.t, e.rt.home, e.repo, args...)
}

func (e *codeEnv) write(rel, s string) { e.t.Helper(); writeFile(e.t, filepath.Join(e.repo, rel), s) }

func (e *codeEnv) commit(rel, s string) string {
	e.t.Helper()
	e.write(rel, s)
	e.git("add", "--", rel)
	e.git("commit", "-q", "-m", "edit "+rel)
	return e.git("rev-parse", "HEAD")
}

func (e *codeEnv) call(method, path string, body []byte) (int, []byte) {
	e.t.Helper()
	w := httptest.NewRecorder()
	e.rt.localHandler().ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(body)))
	return w.Code, w.Body.Bytes()
}

func (e *codeEnv) list() map[string]apigen.OrbKeepRepo {
	e.t.Helper()
	code, b := e.call("GET", "/keep/repos", nil)
	require.Equal(e.t, 200, code, string(b))
	var l apigen.OrbKeepRepoList
	require.NoError(e.t, json.Unmarshal(b, &l))
	out := map[string]apigen.OrbKeepRepo{}
	for _, r := range l.Repos {
		out[r.Path] = r
	}
	return out
}

// copyOf 取回一个仓库要留存的全部内容；chain 是已有的 pack 与它们的终点。
type keptCopy struct {
	repo  apigen.OrbKeepRepo
	packs [][]byte
	lfs   map[string][]byte
}

func (e *codeEnv) keep(c *keptCopy, path string) {
	e.t.Helper()
	k, ok := e.list()[path]
	require.True(e.t, ok, path)
	require.Nil(e.t, k.Problem, "%v", k.Detail)
	have := []string{}
	if len(c.packs) > 0 {
		have = keepWant(c.repo)
	}
	req, _ := json.Marshal(apigen.OrbKeepPackRequest{Path: path, Want: keepWant(k), Have: have})
	code, b := e.call("POST", "/keep/repos/pack", req)
	require.Equal(e.t, 200, code, string(b))
	c.repo, c.packs = k, append(c.packs, b)
	for _, l := range k.Lfs {
		code, b := e.call("GET", "/keep/repos/lfs?"+url.Values{"path": {path}, "oid": {l.Oid}}.Encode(), nil)
		require.Equal(e.t, 200, code, string(b))
		if c.lfs == nil {
			c.lfs = map[string][]byte{}
		}
		c.lfs[l.Oid] = b
	}
}

func (e *codeEnv) restoreCode(c *keptCopy, mode apigen.KeptRestoreMode) (int, []byte) {
	e.t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	add := func(name string, data []byte) {
		require.NoError(e.t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o600, Size: int64(len(data))}))
		_, err := tw.Write(data)
		require.NoError(e.t, err)
	}
	meta, _ := json.Marshal(apigen.OrbKeepRestoreMeta{ID: "kpr_1", Mode: mode, Repo: c.repo})
	add("meta.json", meta)
	for i, p := range c.packs {
		add("pack/"+strconv.Itoa(i), p)
	}
	for oid, data := range c.lfs {
		add("lfs/"+oid, data)
	}
	require.NoError(e.t, tw.Close())
	return e.call("POST", "/keep/repos/restore", b.Bytes())
}

func (e *codeEnv) restore(c *keptCopy, mode apigen.KeptRestoreMode) apigen.KeptRestoreResult {
	e.t.Helper()
	code, b := e.restoreCode(c, mode)
	require.Equal(e.t, http.StatusOK, code, string(b))
	var res apigen.KeptRestoreResult
	require.NoError(e.t, json.Unmarshal(b, &res))
	return res
}

// state 是用户看得到的仓库状态。
func (e *codeEnv) state() map[string]string {
	e.t.Helper()
	return map[string]string{
		"status":   e.git("status", "--porcelain", "-b", "--untracked-files=all"),
		"head":     e.git("log", "--format=%H %s", "-5"),
		"staged":   e.git("diff", "--cached"),
		"unstaged": e.git("diff"),
		"branches": e.git("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/tags"),
		"stash":    e.git("stash", "list", "--format=%H %gs"),
	}
}

func keepOrigin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	gitIn(t, dir, dir, "init", "-q", "--bare", "-b", "main", origin)
	seed := filepath.Join(dir, "seed")
	gitIn(t, dir, dir, "clone", "-q", origin, seed)
	gitIn(t, dir, seed, "checkout", "-q", "-B", "main")
	for f, s := range map[string]string{"a.txt": "a\n", "b.txt": "b\n", "gone.txt": "bye\n", ".gitignore": ".env\nnode_modules/\n"} {
		writeFile(t, filepath.Join(seed, f), s)
	}
	gitIn(t, dir, seed, "add", ".")
	gitIn(t, dir, seed, "commit", "-q", "-m", "seed")
	gitIn(t, dir, seed, "push", "-q", "origin", "main")
	return origin
}

// 提交、暂存、改动、未跟踪、删除、stash、另外的分支与标签、另一个工作树，分几轮增量取走，在新克隆里原样放回；取的时候原仓库
// 一点不变，也不跑钩子。
func TestKeepReposRoundTrip(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	k := a.list()["workspace/repo"]
	assert.True(t, k.Clean, "刚克隆的没有要存的：%+v", k)

	a.git("checkout", "-q", "-b", "feat")
	a.commit("a.txt", "a1\n")
	a.write("b.txt", "stash me\n")
	a.git("stash", "push", "-q", "-m", "first")
	a.write("b.txt", "stash me too\n")
	a.git("stash", "push", "-q", "-m", "second")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	assert.Equal(t, 1, c.repo.CommitCount)

	a.git("branch", "side", "main")
	a.git("checkout", "-q", "side")
	a.commit("side.txt", "side\n")
	a.git("tag", "v-local")
	a.git("checkout", "-q", "feat")
	a.commit("a.txt", "a2\n")
	a.write("b.txt", "staged\n")
	a.git("add", "b.txt")
	a.write("b.txt", "staged then edited\n")
	a.write("新文件 1.txt", "untracked\n")
	a.write(".env", "SECRET=1\n")
	a.write("node_modules/x/index.js", "x")
	require.NoError(t, os.Remove(filepath.Join(a.repo, "gone.txt")))
	tree := filepath.Join(filepath.Dir(a.repo), "other-tree")
	a.git("worktree", "add", "-q", "--detach", tree, "main")
	writeFile(t, filepath.Join(tree, "wt.txt"), "in worktree\n")

	ran := filepath.Join(a.rt.home, "hook-ran")
	for _, h := range []string{"post-index-change", "reference-transaction", "pre-commit", "post-commit", "post-checkout"} {
		p := filepath.Join(a.repo, ".git", "hooks", h)
		writeFile(t, p, "#!/bin/sh\necho "+h+" >> "+ran+"\n")
		require.NoError(t, os.Chmod(p, 0o755))
	}
	index, err := os.ReadFile(filepath.Join(a.repo, ".git", "index"))
	require.NoError(t, err)
	first := c.packs[0]
	a.keep(&c, "workspace/repo")
	assert.NoFileExists(t, ran)
	after, err := os.ReadFile(filepath.Join(a.repo, ".git", "index"))
	require.NoError(t, err)
	assert.Equal(t, index, after, "暂存区没动")
	assert.NotEqual(t, first, c.packs[1])
	assert.Equal(t, c.repo.Tag, a.list()["workspace/repo"].Tag, "没变化时标识相同")
	assert.Contains(t, c.repo.Skipped, apigen.KeptSkip{Path: ".env", Reason: apigen.KeptSkipReasonIgnored})
	assert.Contains(t, c.repo.Skipped, apigen.KeptSkip{Path: "node_modules/", Reason: apigen.KeptSkipReasonIgnored})
	for _, h := range []string{"post-index-change", "reference-transaction"} {
		require.NoError(t, os.Remove(filepath.Join(a.repo, ".git", "hooks", h)))
	}

	b := newCodeEnv(t, origin)
	res := b.restore(&c, apigen.KeptRestoreModeAuto)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State, "%+v", res)
	assert.Equal(t, "feat", *res.Branch)
	assert.Equal(t, []string{"restored/worktree-other-tree"}, res.Created)
	assert.Equal(t, "in worktree", b.git("show", "restored/worktree-other-tree:wt.txt"))
	b.git("branch", "-D", "restored/worktree-other-tree")
	assert.Equal(t, a.state(), b.state())
	assert.NoFileExists(t, filepath.Join(b.repo, ".env"))

	// 应答没送到、再来一次：不重复放回
	b.write("a.txt", "agent went on\n")
	res = b.restore(&c, apigen.KeptRestoreModeAuto)
	assert.Equal(t, apigen.KeptRestoreResultStateRestored, res.State)
	got, err := os.ReadFile(filepath.Join(b.repo, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "agent went on\n", string(got))
}

// 远端有新提交、或新环境里已有改动：什么也不改，说明两边差异；主人可以照原样放回，或放进新分支。
func TestKeepRestoreConflicts(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	head := a.git("rev-parse", "HEAD")
	a.write("a.txt", "mine\n")
	a.write("new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")

	other := newCodeEnv(t, origin)
	other.commit("a.txt", "theirs\n")
	other.git("push", "-q", "origin", "main")

	t.Run("远端有新提交", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		before := b.state()
		res := b.restore(&c, apigen.KeptRestoreModeAuto)
		require.Equal(t, apigen.KeptRestoreResultStateChoose, res.State)
		assert.Equal(t, apigen.RemoteAhead, *res.Reason)
		assert.True(t, *res.InPlace)
		require.Len(t, res.Theirs, 1)
		assert.Equal(t, "edit a.txt", res.Theirs[0].Subject)
		assert.Equal(t, []apigen.KeptChange{
			{Path: "a.txt", Status: apigen.KeptChangeStatusModified, Both: new(true)},
			{Path: "new.txt", Status: apigen.KeptChangeStatusAdded},
		}, res.Changes)
		assert.Contains(t, *res.Patch, "+mine")
		assert.Equal(t, before, b.state())

		res = b.restore(&c, apigen.KeptRestoreModeInPlace)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State)
		assert.Equal(t, head, b.git("rev-parse", "HEAD"))
		assert.Equal(t, "## main...origin/main [behind 1]\n M a.txt\n?? new.txt", b.git("status", "--porcelain", "-b"))
	})
	t.Run("放进新分支", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		b.write("a.txt", "agent is editing\n")
		before := b.git("status", "--porcelain", "-b")
		res := b.restore(&c, apigen.KeptRestoreModeAuto)
		assert.Equal(t, apigen.Dirty, *res.Reason)
		assert.Equal(t, []string{"a.txt"}, res.Dirty)
		assert.False(t, *res.InPlace)
		res = b.restore(&c, apigen.KeptRestoreModeInPlace)
		assert.Equal(t, apigen.KeptRestoreResultStateChoose, res.State, "不能盖掉新环境里的改动")
		res = b.restore(&c, apigen.KeptRestoreModeBranch)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State)
		assert.Equal(t, "restored/main", *res.Branch)
		assert.Equal(t, before, b.git("status", "--porcelain", "-b"))
		assert.Equal(t, "mine", b.git("show", "restored/main:a.txt"))
		assert.Equal(t, "new", b.git("show", "restored/main:new.txt"))
	})
	t.Run("会盖掉忽略的文件", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		b.git("reset", "-q", "--hard", head)
		writeFile(t, filepath.Join(b.repo, ".git", "info", "exclude"), "new.txt\n")
		b.write("new.txt", "setup made this\n")
		res := b.restore(&c, apigen.KeptRestoreModeAuto)
		require.Equal(t, apigen.KeptRestoreResultStateChoose, res.State, "%+v", res)
		assert.Equal(t, apigen.Collision, *res.Reason)
		got, _ := os.ReadFile(filepath.Join(b.repo, "new.txt"))
		assert.Equal(t, "setup made this\n", string(got))
		assert.Equal(t, "a", b.git("show", "HEAD:a.txt"))
		assert.Empty(t, b.git("status", "--porcelain"))
	})
}

// 看差异不改任何东西：冲突还在时给出原因与差异，冲突没了时说可以放回；随后放回照常执行一次。
func TestKeepCompareChangesNothing(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.commit("done.txt", "committed\n")
	a.write("a.txt", "mine\n")
	a.write("new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")

	all := func(e *codeEnv) map[string]string {
		s := e.state()
		s["refs"] = e.git("for-each-ref", "--format=%(refname) %(objectname)")
		s["reflog"] = e.git("reflog")
		index, err := os.ReadFile(filepath.Join(e.repo, ".git", "index"))
		require.NoError(t, err)
		s["index"] = string(index)
		return s
	}
	compare := func(e *codeEnv) apigen.KeptRestoreResult {
		t.Helper()
		before := all(e)
		res := e.restore(&c, apigen.KeptRestoreModeCompare)
		assert.Equal(t, before, all(e))
		assert.NoFileExists(t, e.rt.keepJournalPath())
		require.NotNil(t, res.Patch)
		assert.Contains(t, *res.Patch, "+mine")
		return res
	}
	for name, tc := range map[string]struct {
		reason      apigen.KeptRestoreResultReason
		block, free func(*codeEnv)
	}{
		"已有改动": {apigen.Dirty, func(e *codeEnv) { e.write("a.txt", "theirs\n") }, func(e *codeEnv) { e.git("checkout", "-q", "a.txt") }},
		"会盖掉忽略的文件": {apigen.Collision, func(e *codeEnv) {
			writeFile(t, filepath.Join(e.repo, ".git", "info", "exclude"), "new.txt\n")
			e.write("new.txt", "setup made this\n")
		}, func(e *codeEnv) { require.NoError(t, os.Remove(filepath.Join(e.repo, "new.txt"))) }},
	} {
		t.Run(name, func(t *testing.T) {
			b := newCodeEnv(t, origin)
			b.write("b.txt", "stashed\n")
			b.git("stash", "push", "-q", "-m", "keep me")
			tc.block(b)
			require.Equal(t, apigen.KeptRestoreResultStateChoose, b.restore(&c, apigen.KeptRestoreModeAuto).State)

			res := compare(b)
			assert.Equal(t, apigen.KeptRestoreResultStateChoose, res.State)
			assert.Equal(t, tc.reason, *res.Reason)
			assert.False(t, *res.InPlace)
			tc.free(b)
			for range 2 {
				res = compare(b)
				assert.Equal(t, apigen.KeptRestoreResultStateReady, res.State)
				assert.Nil(t, res.Reason)
				assert.Len(t, res.Changes, 3)
			}

			require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
			assert.Equal(t, a.git("rev-parse", "HEAD"), b.git("rev-parse", "HEAD"))
			got, err := os.ReadFile(filepath.Join(b.repo, "a.txt"))
			require.NoError(t, err)
			assert.Equal(t, "mine\n", string(got))
			assert.Contains(t, b.git("stash", "list"), "keep me")
		})
	}
	t.Run("仓库已经不在", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		require.NoError(t, os.RemoveAll(b.repo))
		assert.Equal(t, apigen.KeptRestoreResultStateReady, b.restore(&c, apigen.KeptRestoreModeCompare).State)
		assert.NoDirExists(t, b.repo)

		b.write("a.txt", "someone else's\n")
		res := b.restore(&c, apigen.KeptRestoreModeCompare)
		assert.Equal(t, apigen.KeptRestoreResultStateChoose, res.State, "目录里另有文件，放回也会停下来问")
		assert.Equal(t, apigen.Dirty, *res.Reason)
		assert.NoDirExists(t, filepath.Join(b.repo, ".git"))
		assert.Equal(t, apigen.KeptRestoreResultStateChoose, b.restore(&c, apigen.KeptRestoreModeAuto).State)
	})
}

// 空仓库、没有远端、游离 HEAD、合并到一半、读不了的文件、不是 git 仓库。
func TestKeepReposUnusual(t *testing.T) {
	t.Run("空仓库", func(t *testing.T) {
		dir := t.TempDir()
		origin := filepath.Join(dir, "o.git")
		gitIn(t, dir, dir, "init", "-q", "--bare", "-b", "main", origin)
		a := newCodeEnv(t, origin)
		assert.True(t, a.list()["workspace/repo"].Clean)
		a.write("first.txt", "1\n")
		a.git("add", "first.txt")
		a.write("second.txt", "2\n")
		var c keptCopy
		a.keep(&c, "workspace/repo")
		b := newCodeEnv(t, origin)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
		assert.Equal(t, a.git("status", "--porcelain"), b.git("status", "--porcelain"))
	})
	t.Run("没有远端", func(t *testing.T) {
		a := newCodeEnv(t, "")
		require.NoError(t, os.MkdirAll(a.repo, 0o755))
		a.git("init", "-q", "-b", "main")
		a.commit("a.txt", "only here\n")
		a.write("wip.txt", "wip\n")
		var c keptCopy
		a.keep(&c, "workspace/repo")
		b := newCodeEnv(t, "")
		require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
		assert.Equal(t, a.state(), b.state())
	})
	t.Run("游离 HEAD", func(t *testing.T) {
		origin := keepOrigin(t)
		a := newCodeEnv(t, origin)
		a.git("checkout", "-q", "--detach")
		sha := a.commit("a.txt", "detached\n")
		var c keptCopy
		a.keep(&c, "workspace/repo")
		b := newCodeEnv(t, origin)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
		assert.Equal(t, sha, b.git("rev-parse", "HEAD"))
		assert.Equal(t, "HEAD", b.git("rev-parse", "--abbrev-ref", "HEAD"))
	})
	t.Run("合并到一半", func(t *testing.T) {
		origin := keepOrigin(t)
		a := newCodeEnv(t, origin)
		a.git("checkout", "-q", "-b", "x")
		a.commit("a.txt", "x\n")
		a.git("checkout", "-q", "main")
		a.commit("a.txt", "y\n")
		cmd := exec.Command("git", "-C", a.repo, "merge", "x")
		cmd.Env = append(os.Environ(), "HOME="+a.rt.home, "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@e")
		require.Error(t, cmd.Run())
		var c keptCopy
		a.keep(&c, "workspace/repo")
		require.NotNil(t, c.repo.Operation)
		assert.Equal(t, apigen.Merge, *c.repo.Operation)
		b := newCodeEnv(t, origin)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
		got, _ := os.ReadFile(filepath.Join(b.repo, "a.txt"))
		assert.Contains(t, string(got), "<<<<<<<")
		assert.Equal(t, a.git("rev-parse", "x"), b.git("rev-parse", "x"))
	})
	t.Run("读不了的文件", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root 什么都读得了")
		}
		a := newCodeEnv(t, keepOrigin(t))
		a.write("locked.txt", "x")
		a.write("fine.txt", "y")
		a.git("init", "-q", "empty-nested")
		require.NoError(t, os.Chmod(filepath.Join(a.repo, "locked.txt"), 0))
		k := a.list()["workspace/repo"]
		require.Nil(t, k.Problem, "%v", k.Detail)
		assert.Contains(t, k.Skipped, apigen.KeptSkip{Path: "locked.txt", Reason: apigen.KeptSkipReasonUnreadable})
		assert.Equal(t, []apigen.KeptChange{{Path: "fine.txt", Status: apigen.KeptChangeStatusAdded}}, k.Changes)
	})
	t.Run("不是 git 仓库", func(t *testing.T) {
		a := newCodeEnv(t, "")
		a.write("notes.txt", "x")
		l := a.list()
		require.NotNil(t, l["workspace/repo"].Problem)
		assert.Equal(t, apigen.OrbKeepRepoProblemNotGit, *l["workspace/repo"].Problem)
	})
}

// 子模块与没登记的嵌套仓库各自存、各自放回。
func TestKeepReposNested(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
	lib, origin := keepOrigin(t), keepOrigin(t)
	seed := newCodeEnv(t, origin)
	seed.git("submodule", "--quiet", "add", lib, "lib")
	seed.git("commit", "-q", "-m", "add lib")
	seed.git("push", "-q", "origin", "main")

	a := newCodeEnv(t, origin)
	a.git("submodule", "--quiet", "update", "--init")
	sub := &codeEnv{t: t, rt: a.rt, repo: filepath.Join(a.repo, "lib")}
	sub.git("checkout", "-q", "main")
	sha := sub.commit("a.txt", "in submodule\n")
	nested := &codeEnv{t: t, rt: a.rt, repo: filepath.Join(a.repo, "vendor", "tool")}
	require.NoError(t, os.MkdirAll(nested.repo, 0o755))
	nested.git("init", "-q", "-b", "main")
	nested.commit("tool.txt", "nested\n")
	l := a.list()
	require.Len(t, l, 3)
	assert.True(t, *l["workspace/repo/lib"].Submodule)
	assert.Nil(t, l["workspace/repo/vendor/tool"].Submodule)

	b := newCodeEnv(t, origin)
	for _, p := range []string{"workspace/repo", "workspace/repo/lib", "workspace/repo/vendor/tool"} {
		var c keptCopy
		a.keep(&c, p)
		if p == "workspace/repo/lib" { // runtime 的 git 不带测试进程的协议放行
			gitIn(t, b.rt.home, b.repo, "submodule", "--quiet", "update", "--init")
		}
		res := b.restore(&c, apigen.KeptRestoreModeAuto)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State, "%s: %+v", p, res)
	}
	assert.Equal(t, sha, gitIn(t, b.rt.home, filepath.Join(b.repo, "lib"), "rev-parse", "HEAD"))
	got, err := os.ReadFile(filepath.Join(b.repo, "vendor", "tool", "tool.txt"))
	require.NoError(t, err)
	assert.Equal(t, "nested\n", string(got))
}

// LFS 文件的本体不在 git 对象里：另外存，放回之后是原来的内容而不是指针。
func TestKeepReposLfs(t *testing.T) {
	if exec.Command("git", "lfs", "version").Run() != nil {
		t.Skip("没有 git-lfs")
	}
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	b := newCodeEnv(t, origin)
	for _, e := range []*codeEnv{a, b} {
		e.git("lfs", "install", "--local", "--skip-repo")
	}
	body := strings.Repeat("big ", 50<<10)
	a.write(".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	a.git("add", ".gitattributes")
	a.commit("model.bin", body)
	a.write("wip.bin", body+"wip")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	require.Len(t, c.lfs, 2)
	assert.Less(t, len(c.packs[0]), 4<<10)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
	for f, want := range map[string]string{"model.bin": body, "wip.bin": body + "wip"} {
		got, err := os.ReadFile(filepath.Join(b.repo, f))
		require.NoError(t, err)
		assert.True(t, string(got) == want, f)
	}
}

// 远端改写了历史、留存依赖的提交已经取不到：明说，不留半个仓库。
func TestKeepRestoreBaseMissing(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.write("a.txt", "mine\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	b := newCodeEnv(t, keepOriginWith(t, "unrelated"))
	before := b.state()
	code, body := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, string(body), "keep_base_missing")
	assert.Equal(t, before, b.state())
}

func keepOriginWith(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	origin := filepath.Join(dir, "o.git")
	gitIn(t, dir, dir, "init", "-q", "--bare", "-b", "main", origin)
	seed := filepath.Join(dir, "seed")
	gitIn(t, dir, dir, "clone", "-q", origin, seed)
	gitIn(t, dir, seed, "checkout", "-q", "-B", "main")
	writeFile(t, filepath.Join(seed, "z.txt"), content)
	gitIn(t, dir, seed, "add", ".")
	gitIn(t, dir, seed, "commit", "-q", "-m", content)
	gitIn(t, dir, seed, "push", "-q", "origin", "main")
	return origin
}

// 放回途中 orbd 被杀：控制面得到失败而不是成功；orbd 再启动时（agent 之前）接着做完，结果与一次做完的完全一样，再请求一次才算
// 已放回。工作区写到一半、锁文件没删时也一样。
func TestKeepRestoreKilledHalfway(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.commit("done.txt", "committed\n")
	a.write("a.txt", "mine\n")
	a.write("dir/new.txt", "new\n")
	a.write("staged.txt", "staged\n")
	a.git("add", "staged.txt")
	a.git("branch", "side")
	a.commit("later.txt", "later\n")
	a.write("staged.txt", "staged, then edited\n")
	require.NoError(t, os.Remove(filepath.Join(a.repo, "b.txt")))
	var c keptCopy
	a.keep(&c, "workspace/repo")
	t.Cleanup(func() { testHookKeepRestore = nil })
	for _, mode := range []apigen.KeptRestoreMode{apigen.KeptRestoreModeAuto, apigen.KeptRestoreModeBranch} {
		whole := newCodeEnv(t, origin)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, whole.restore(&c, mode).State)
		for _, step := range []string{"begin", "half", "head", "refs", "mark"} {
			if mode == apigen.KeptRestoreModeBranch && (step == "half" || step == "head") {
				continue
			}
			t.Run(string(mode)+"/"+step, func(t *testing.T) {
				b := newCodeEnv(t, origin)
				killed := step
				if step == "half" {
					killed = "begin"
				}
				testHookKeepRestore = func(s string) error {
					if s == killed {
						return errors.New("killed")
					}
					return nil
				}
				code, _ := b.restoreCode(&c, mode)
				assert.NotEqual(t, http.StatusOK, code)
				testHookKeepRestore = nil
				if step == "half" { // git 写到一半被杀的样子
					b.write("a.txt", "mi")
					b.write("dir/new.txt", "")
					require.NoError(t, os.Remove(filepath.Join(b.repo, "b.txt")))
					b.write(".git/index.lock", "partial")
				}
				require.FileExists(t, b.rt.keepJournalPath())
				require.NoError(t, b.rt.finishKeepRestore(t.Context(), true))
				assert.NoFileExists(t, b.rt.keepJournalPath())
				assert.Equal(t, whole.state(), b.state())
				assert.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, mode).State)
				assert.Equal(t, whole.state(), b.state(), "再请求一次不重复放回")
			})
		}
	}
}

// 写不下：退回放回之前的样子，报失败，腾出空间后可以重来。
func TestKeepRestoreWriteFailure(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.write("a.txt", "mine\n")
	a.write("locked/new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	b := newCodeEnv(t, origin)
	before := b.state()
	require.NoError(t, os.Mkdir(filepath.Join(b.repo, "locked"), 0o555))
	code, _ := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
	assert.NotEqual(t, http.StatusOK, code)
	require.NoError(t, os.Remove(filepath.Join(b.repo, "locked")))
	assert.Equal(t, before, b.state())
	assert.NoFileExists(t, b.rt.keepJournalPath())
	assert.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
	assert.Equal(t, a.state(), b.state())
}

// 项目 setup 在新环境里又生成了一样的文件、做了一样的改动：不算冲突，照样放回；写不下时退回，这些文件还在。
func TestKeepRestoreSameFilesAlreadyThere(t *testing.T) {
	origin := keepOrigin(t)
	setup := func(e *codeEnv) {
		e.write("gen/文 件.txt", "generated\n")
		e.write("b.txt", "b\nlocked by setup\n")
		require.NoError(t, os.Remove(filepath.Join(e.repo, "gone.txt")))
	}
	a := newCodeEnv(t, origin)
	setup(a)
	a.commit("done.txt", "committed\n")
	a.write("a.txt", "mine\n")
	a.write("staged.txt", "staged\n")
	a.git("add", "staged.txt")
	a.write("locked/new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")

	b := newCodeEnv(t, origin)
	setup(b)
	before := b.state()
	require.NoError(t, os.Mkdir(filepath.Join(b.repo, "locked"), 0o555))
	code, _ := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
	assert.NotEqual(t, http.StatusOK, code)
	require.NoError(t, os.Remove(filepath.Join(b.repo, "locked")))
	assert.Equal(t, before, b.state())
	res := b.restore(&c, apigen.KeptRestoreModeAuto)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State, "%+v", res)
	assert.Equal(t, a.state(), b.state())

	for name, change := range map[string]func(*codeEnv){
		"内容不同":  func(e *codeEnv) { e.write("gen/文 件.txt", "another\n") },
		"还有别的":  func(e *codeEnv) { e.write("extra.txt", "x\n") },
		"已经暂存了": func(e *codeEnv) { e.git("add", "b.txt") },
	} {
		t.Run(name, func(t *testing.T) {
			d := newCodeEnv(t, origin)
			setup(d)
			change(d)
			before := d.state()
			res := d.restore(&c, apigen.KeptRestoreModeAuto)
			assert.Equal(t, apigen.KeptRestoreResultStateChoose, res.State)
			assert.NotEmpty(t, res.Dirty)
			assert.Equal(t, before, d.state())
		})
	}
}

// 中断之后有人动过仓库：再试不冲掉新工作。改没改过的文件、改放回到一半的文件、新提交、暂存、换分支都算；原来的提交仍有 ref
// 指着，再试时由主人选。
func TestKeepRestoreRetryKeepsNewWork(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.commit("done.txt", "committed\n")
	a.write("a.txt", "mine\n")
	a.write("new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	t.Cleanup(func() { testHookKeepRestore = nil })
	work := map[string]func(*codeEnv){
		"改没动过的文件":  func(b *codeEnv) { b.write("b.txt", "agent\n") },
		"改放回的文件":   func(b *codeEnv) { b.write("a.txt", "agent\n") },
		"占了要放回的位置": func(b *codeEnv) { b.write("new.txt", "agent\n") },
		"提交":       func(b *codeEnv) { b.commit("work.txt", "agent\n") },
		"空提交":      func(b *codeEnv) { b.git("commit", "-q", "--allow-empty", "-m", "agent") },
		"暂存新文件":    func(b *codeEnv) { b.write("work.txt", "agent\n"); b.git("add", "work.txt") },
		"换分支再提交":   func(b *codeEnv) { b.git("checkout", "-q", "-b", "other"); b.commit("work.txt", "agent\n") },
		"藏起来的改动":   func(b *codeEnv) { b.git("update-index", "--assume-unchanged", "b.txt"); b.write("b.txt", "agent\n") },
	}
	for _, step := range []string{"begin", "head", "refs", "mark"} {
		for name, do := range work {
			t.Run(step+"/"+name, func(t *testing.T) {
				b := newCodeEnv(t, origin)
				testHookKeepRestore = func(s string) error {
					if s == step {
						return errors.New("disk")
					}
					return nil
				}
				code, _ := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
				require.NotEqual(t, http.StatusOK, code)
				testHookKeepRestore = nil
				do(b)
				files := func() map[string]string {
					out := map[string]string{}
					for _, f := range []string{"a.txt", "b.txt", "new.txt", "work.txt", "done.txt"} {
						s, _ := os.ReadFile(filepath.Join(b.repo, f))
						out[f] = string(s)
					}
					return out
				}
				before, state := files(), b.state()
				require.NoError(t, b.rt.finishKeepRestore(t.Context(), true), "重启时也不动")
				assert.Equal(t, before, files())
				assert.Equal(t, state, b.state())
				code, out := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
				require.Equal(t, http.StatusOK, code, string(out))
				if name == "空提交" { // 没有丢：还在分支上，或有 ref 指着
					assert.Contains(t, b.git("log", "--all", "--format=%s"), "agent")
				}
				if strings.Contains(string(out), `"choose"`) {
					assert.Equal(t, before, files())
					assert.Equal(t, state, b.state())
					return
				}
				// 干净的新提交在别的分支上：照样放回，那些提交还在分支上
				require.Equal(t, "换分支再提交", name)
				assert.Equal(t, "agent", b.git("show", "other:work.txt"))
			})
		}
	}
}

// 核对之后、写入之前有人改了文件：git 拒绝写，那处改动留着，报出来，稍后可以再放。
func TestKeepRestoreConcurrentEdit(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.write("a.txt", "mine\n")
	a.write("new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	t.Cleanup(func() { testHookKeepRestore = nil })
	for _, f := range []string{"a.txt", "new.txt"} {
		b := newCodeEnv(t, origin)
		testHookKeepRestore = func(s string) error {
			if s == "begin" {
				b.write(f, "agent, just now\n")
			}
			return nil
		}
		code, out := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
		testHookKeepRestore = nil
		assert.Equal(t, http.StatusConflict, code, string(out))
		assert.Contains(t, string(out), "keep_files_changed")
		got, err := os.ReadFile(filepath.Join(b.repo, f))
		require.NoError(t, err)
		assert.Equal(t, "agent, just now\n", string(got), f)
		assert.NoFileExists(t, b.rt.keepJournalPath())
		assert.Equal(t, apigen.KeptRestoreResultStateChoose, b.restore(&c, apigen.KeptRestoreModeAuto).State)
	}
}

// git status 看不到的改动、挡在上级路径上的被忽略的文件与链接、做到一半的合并：都不覆盖。
func TestKeepRestoreHiddenObstacles(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.write("b.txt", "mine\n")
	a.write("cache/x", "kept\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	check := func(name string, reason apigen.KeptRestoreResultReason, prepare func(b *codeEnv)) {
		t.Run(name, func(t *testing.T) {
			b := newCodeEnv(t, origin)
			prepare(b)
			tree := func() string {
				return gitIn(t, b.rt.home, b.repo, "-c", "alias.t=!find . -path ./.git -prune -o -printf '%p %y %l\\\\n' | sort; cat b.txt", "t")
			}
			before := tree()
			for _, mode := range []apigen.KeptRestoreMode{apigen.KeptRestoreModeAuto, apigen.KeptRestoreModeInPlace} {
				res := b.restore(&c, mode)
				require.Equal(t, apigen.KeptRestoreResultStateChoose, res.State)
				assert.Equal(t, reason, *res.Reason)
				assert.Equal(t, before, tree())
			}
		})
	}
	exclude := func(b *codeEnv, p string) { b.write(".git/info/exclude", p+"\n") }
	check("assume-unchanged", apigen.Dirty, func(b *codeEnv) {
		b.git("update-index", "--assume-unchanged", "b.txt")
		b.write("b.txt", "local only\n")
	})
	check("skip-worktree", apigen.Dirty, func(b *codeEnv) {
		b.git("update-index", "--skip-worktree", "b.txt")
		b.write("b.txt", "local only\n")
	})
	check("上级是文件", apigen.Collision, func(b *codeEnv) { exclude(b, "cache"); b.write("cache", "ignored\n") })
	check("上级是链接", apigen.Collision, func(b *codeEnv) {
		exclude(b, "cache")
		require.NoError(t, os.Symlink("/tmp", filepath.Join(b.repo, "cache")))
	})
	check("位置上是装着文件的目录", apigen.Collision, func(b *codeEnv) { exclude(b, "cache"); b.write("cache/x/y", "ignored\n") })
	check("合并做到一半", apigen.Dirty, func(b *codeEnv) { b.write(".git/MERGE_HEAD", b.git("rev-parse", "HEAD")+"\n") })
}

// 游离 HEAD 上只有 reflog 找得到的提交，放回之后仍有 ref 指着。
func TestKeepRestoreKeepsReplacedCommit(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.commit("done.txt", "committed\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	b := newCodeEnv(t, origin)
	b.git("checkout", "-q", "--detach")
	lone := b.commit("work.txt", "agent\n")
	require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
	assert.Contains(t, b.git("for-each-ref", "--format=%(objectname)", "refs/oryn/kept/kpr_1/before"), lone)
}

// 工作树的目录名不能直接当分支名。
func TestKeepRestoreOddWorktreeNames(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	for i, name := range []string{"my tree", "a..b", "x~1^?*[y", "end.lock", "中文 目录"} {
		dir := filepath.Join(filepath.Dir(a.rt.home), "wt", name)
		a.git("worktree", "add", "-q", "--detach", dir)
		writeFile(t, filepath.Join(dir, "w.txt"), strconv.Itoa(i))
	}
	var c keptCopy
	a.keep(&c, "workspace/repo")
	b := newCodeEnv(t, origin)
	res := b.restore(&c, apigen.KeptRestoreModeAuto)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State)
	assert.Equal(t, []string{"restored/worktree-a-b", "restored/worktree-end", "restored/worktree-my-tree", "restored/worktree-x-1----y", "restored/worktree-中文-目录"}, res.Created)
}

// 另一个工作树正用着的分支不挪动。
func TestKeepRestoreBranchInUse(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	a.git("branch", "side")
	a.git("checkout", "-q", "side")
	a.commit("side.txt", "side\n")
	a.git("checkout", "-q", "main")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	b := newCodeEnv(t, origin)
	b.git("branch", "side")
	wt := filepath.Join(filepath.Dir(b.rt.home), "wt")
	b.git("worktree", "add", "-q", wt, "side")
	require.Equal(t, []string{"restored/side"}, b.restore(&c, apigen.KeptRestoreModeAuto).Created)
	assert.Empty(t, gitIn(t, b.rt.home, wt, "status", "--porcelain"))
}

// 仓库还在、git 打不开或读不全：报出来，不当成仓库没了或没有内容，也不当成刚建的空仓库。
func TestKeepReposDamaged(t *testing.T) {
	origin := keepOrigin(t)
	for name, damage := range map[string]func(git string) error{
		"HEAD 为空":    func(g string) error { return os.WriteFile(filepath.Join(g, "HEAD"), nil, 0o644) },
		"HEAD 丢失":    func(g string) error { return os.Remove(filepath.Join(g, "HEAD")) },
		"objects 丢失": func(g string) error { return os.RemoveAll(filepath.Join(g, "objects")) },
		"读不了":        func(g string) error { return os.Chmod(g, 0) },
		"当前分支为空":     func(g string) error { return os.WriteFile(filepath.Join(g, "refs/heads/main"), nil, 0o644) },
		"当前分支丢失":     func(g string) error { return os.Remove(filepath.Join(g, "refs/heads/main")) },
		"游离在读不出的提交": func(g string) error {
			return os.WriteFile(filepath.Join(g, "HEAD"), []byte(strings.Repeat("ab", 20)+"\n"), 0o644)
		},
		"另一分支为空": func(g string) error { return os.WriteFile(filepath.Join(g, "refs/heads/side"), nil, 0o644) },
		"提交读不出来": func(g string) error {
			b, err := os.ReadFile(filepath.Join(g, "refs/heads/main"))
			if err != nil {
				return err
			}
			s := strings.TrimSpace(string(b))
			return os.Remove(filepath.Join(g, "objects", s[:2], s[2:]))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCodeEnv(t, origin)
			e.git("branch", "side")
			e.git("checkout", "-q", "side")
			e.commit("side.txt", "side\n")
			e.git("checkout", "-q", "main")
			e.commit("done.txt", "committed\n")
			g := filepath.Join(e.repo, ".git")
			t.Cleanup(func() { _ = os.Chmod(g, 0o755) })
			require.NoError(t, damage(g))
			k, ok := e.list()["workspace/repo"]
			require.True(t, ok, "仍在清单里")
			require.NotNil(t, k.Problem)
			assert.Equal(t, apigen.OrbKeepRepoProblemFailed, *k.Problem)
			assert.NotEmpty(t, *k.Detail)
		})
	}
	t.Run("刚建的与孤立分支不算坏", func(t *testing.T) {
		e := newCodeEnv(t, origin)
		e.git("checkout", "-q", "--orphan", "fresh")
		k := e.list()["workspace/repo"]
		assert.Nil(t, k.Problem)
		assert.Nil(t, k.Head)
	})
}

// 上级路径现在是指向仓库外的链接、放回会把它换成目录：写入失败时不能顺着链接删到外面的同名文件。
func TestKeepRestoreUndoStaysInside(t *testing.T) {
	origin := keepOrigin(t)
	outside := t.TempDir()
	seed := newCodeEnv(t, origin)
	require.NoError(t, os.Symlink(outside, filepath.Join(seed.repo, "data")))
	seed.git("add", "data")
	seed.git("commit", "-q", "-m", "link")
	seed.git("push", "-q", "origin", "main")
	a := newCodeEnv(t, origin)
	require.NoError(t, os.Remove(filepath.Join(a.repo, "data")))
	a.write("data/keep.txt", "kept\n")
	a.write("locked/new.txt", "new\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	writeFile(t, filepath.Join(outside, "keep.txt"), "outside\n")
	for name, block := range map[string]func(b *codeEnv) (undo func()){
		"锁被占着": func(b *codeEnv) func() {
			b.write(".git/index.lock", "")
			return func() { require.NoError(t, os.Remove(filepath.Join(b.repo, ".git/index.lock"))) }
		},
		"写不下": func(b *codeEnv) func() {
			require.NoError(t, os.Mkdir(filepath.Join(b.repo, "locked"), 0o555))
			return func() { require.NoError(t, os.Remove(filepath.Join(b.repo, "locked"))) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newCodeEnv(t, origin)
			before := b.state()
			unblock := block(b)
			code, out := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
			require.NotEqual(t, http.StatusOK, code, string(out))
			unblock()
			got, err := os.ReadFile(filepath.Join(outside, "keep.txt"))
			require.NoError(t, err)
			assert.Equal(t, "outside\n", string(got))
			assert.Equal(t, before, b.state())
			assert.NoFileExists(t, b.rt.keepJournalPath())
			assert.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
			assert.Equal(t, a.state(), b.state())
			assert.FileExists(t, filepath.Join(outside, "keep.txt"))
		})
	}
}

// 重新克隆过的仓库里找不到之前存下的提交，还在的仓库里找得到；只问一声不取内容。
func TestKeepPackAsksOnly(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	sha := a.commit("done.txt", "committed\n")
	ask := func(e *codeEnv) (int, []byte) {
		req, _ := json.Marshal(apigen.OrbKeepPackRequest{Path: "workspace/repo", Want: []string{}, Have: []string{sha}})
		return e.call("POST", "/keep/repos/pack", req)
	}
	code, b := ask(a)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, b, 32, "空的 pack")
	code, b = ask(newCodeEnv(t, origin))
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, string(b), "keep_have_missing")
}

// 放回只动这个仓库：成功、中断后接着做、目标路径上有链接、分支名带 ..，都不碰外面的文件。
func TestKeepRestoreStaysInside(t *testing.T) {
	origin := keepOrigin(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "keep.txt"), "outside\n")
	seed := newCodeEnv(t, origin)
	require.NoError(t, os.Symlink(outside, filepath.Join(seed.repo, "data")))
	seed.git("add", "data")
	seed.git("commit", "-q", "-m", "link")
	seed.git("push", "-q", "origin", "main")
	a := newCodeEnv(t, origin)
	require.NoError(t, os.Remove(filepath.Join(a.repo, "data")))
	a.write("data/keep.txt", "kept\n")
	a.commit("done.txt", "committed\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	t.Cleanup(func() { testHookKeepRestore = nil })
	untouched := func(t *testing.T) {
		t.Helper()
		ents, err := os.ReadDir(outside)
		require.NoError(t, err)
		require.Len(t, ents, 1)
		got, err := os.ReadFile(filepath.Join(outside, "keep.txt"))
		require.NoError(t, err)
		assert.Equal(t, "outside\n", string(got))
	}
	t.Run("链接换成目录", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
		assert.Equal(t, a.state(), b.state())
		untouched(t)
	})
	t.Run("中断后接着做", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		testHookKeepRestore = func(string) error { return errors.New("killed") }
		_, _ = b.restoreCode(&c, apigen.KeptRestoreModeAuto)
		testHookKeepRestore = nil
		require.NoError(t, b.rt.finishKeepRestore(t.Context(), true))
		assert.Equal(t, a.state(), b.state())
		untouched(t)
	})
	t.Run("目录换成链接", func(t *testing.T) {
		origin := keepOrigin(t) // 会往远端推，不和别的子用例共用
		b := newCodeEnv(t, origin)
		b.write("data/keep.txt", "dir\n")
		b.git("add", "data")
		b.git("commit", "-q", "-m", "dir")
		b.git("push", "-q", "origin", "main")
		link := newCodeEnv(t, origin)
		link.git("rm", "-q", "-r", "data")
		require.NoError(t, os.Symlink(outside, filepath.Join(link.repo, "data")))
		var lc keptCopy
		link.keep(&lc, "workspace/repo")
		to := newCodeEnv(t, origin)
		testHookKeepRestore = func(s string) error {
			if s == "head" {
				return errors.New("killed")
			}
			return nil
		}
		_, _ = to.restoreCode(&lc, apigen.KeptRestoreModeAuto)
		testHookKeepRestore = nil
		require.NoError(t, to.rt.finishKeepRestore(t.Context(), true))
		assert.Equal(t, link.state(), to.state())
		untouched(t)
	})
	for name, rel := range map[string]string{"目标是链接": "workspace/repo", "上级是链接": "workspace"} {
		t.Run(name, func(t *testing.T) {
			b := newCodeEnv(t, origin)
			at := filepath.Join(filepath.Dir(filepath.Dir(b.repo)), rel)
			require.NoError(t, os.RemoveAll(at))
			require.NoError(t, os.Symlink(outside, at))
			code, out := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
			assert.Equal(t, http.StatusConflict, code, string(out))
			assert.Contains(t, string(out), "keep_path_blocked")
			untouched(t)
		})
	}
	t.Run("分支名带上级路径", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		bad := c
		bad.repo.Branch = new("../../../../victim")
		code, _ := b.restoreCode(&bad, apigen.KeptRestoreModeAuto)
		assert.Equal(t, http.StatusBadRequest, code)
		assert.NoFileExists(t, b.rt.keepJournalPath())
	})
	// git 自己会顺着 git 目录里的链接写：直接放回时拒绝，中断之后才换成链接的不续做，都不改链接那头
	for _, name := range []string{"refs/heads", "refs", "logs", "index", "config", "packed-refs", "shallow", "FETCH_HEAD", "modules", "."} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("git 目录里的链接/%s/中断之后=%v", name, late), func(t *testing.T) {
				b := newCodeEnv(t, origin)
				if late {
					testHookKeepRestore = func(string) error { return errors.New("killed") }
					_, _ = b.restoreCode(&c, apigen.KeptRestoreModeAuto)
					testHookKeepRestore = nil
					require.FileExists(t, b.rt.keepJournalPath(), "确实中断在半途")
				}
				elsewhere := filepath.Join(t.TempDir(), "moved")
				at := filepath.Join(b.repo, ".git", filepath.FromSlash(name))
				if err := os.Rename(at, elsewhere); errors.Is(err, fs.ErrNotExist) { // 这个仓库里还没有它
					writeFile(t, elsewhere, "someone else's\n")
				} else {
					require.NoError(t, err)
				}
				require.NoError(t, os.Symlink(elsewhere, at))
				before := snapshotDir(t, elsewhere)
				if late {
					require.NoError(t, b.rt.finishKeepRestore(t.Context(), true))
					assert.NoFileExists(t, b.rt.keepJournalPath())
				}
				code, out := b.restoreCode(&c, apigen.KeptRestoreModeAuto)
				assert.Equal(t, http.StatusConflict, code, string(out))
				assert.Contains(t, string(out), "keep_path_blocked")
				assert.Equal(t, before, snapshotDir(t, elsewhere))
			})
		}
	}
	t.Run("中断之后仓库换成链接", func(t *testing.T) {
		b := newCodeEnv(t, origin)
		testHookKeepRestore = func(string) error { return errors.New("killed") }
		_, _ = b.restoreCode(&c, apigen.KeptRestoreModeAuto)
		testHookKeepRestore = nil
		require.FileExists(t, b.rt.keepJournalPath(), "确实中断在半途")
		elsewhere := filepath.Join(t.TempDir(), "moved")
		require.NoError(t, os.Rename(b.repo, elsewhere))
		require.NoError(t, os.Symlink(elsewhere, b.repo))
		before := snapshotDir(t, elsewhere)
		require.NoError(t, b.rt.finishKeepRestore(t.Context(), true))
		assert.Equal(t, before, snapshotDir(t, elsewhere))
	})
}

// snapshotDir 是一个文件或目录下每个文件的内容。
func snapshotDir(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	}))
	return out
}

// 基于远端分支的提交存过之后，那个分支合并、删除、本地也清掉了：增量会缺提交，要求重存完整的一份，完整的一份能单独放回。
func TestKeepPackAfterRemoteBranchDeleted(t *testing.T) {
	origin := keepOrigin(t)
	e := newCodeEnv(t, origin)
	e.git("checkout", "-q", "-b", "feature")
	base := e.commit("a.txt", "pushed\n")
	e.git("push", "-q", "-u", "origin", "feature")
	e.commit("a.txt", "local\n")
	var c keptCopy
	e.keep(&c, "workspace/repo")
	assert.Equal(t, []string{base}, c.repo.Bases)

	gitIn(t, e.rt.home, origin, "branch", "-D", "feature")
	e.git("fetch", "-q", "--prune")
	e.write("a.txt", "more\n")
	k := e.list()["workspace/repo"]
	req, _ := json.Marshal(apigen.OrbKeepPackRequest{Path: "workspace/repo", Want: keepWant(k), Have: keepWant(c.repo), Bases: c.repo.Bases})
	code, b := e.call("POST", "/keep/repos/pack", req)
	require.Equal(t, http.StatusConflict, code)
	assert.Contains(t, string(b), "keep_bases_gone")

	var whole keptCopy
	e.keep(&whole, "workspace/repo")
	fresh := newCodeEnv(t, origin)
	res := fresh.restore(&whole, apigen.KeptRestoreModeAuto)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, res.State, "%+v", res)
	assert.Equal(t, e.git("log", "--format=%H", "-3"), fresh.git("log", "--format=%H", "-3"))
	got, err := os.ReadFile(filepath.Join(fresh.repo, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "more\n", string(got))
}
