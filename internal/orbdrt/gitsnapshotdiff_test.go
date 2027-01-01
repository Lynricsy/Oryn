package orbdrt

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func TestGitDiffContext(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	repo := filepath.Join(rt.home, "repo")
	gitIn(t, rt.home, rt.home, "init", "-q", "-b", "main", repo)
	setWorkdir(rt, repo)
	p := filepath.Join(repo, "a.txt")
	const before = "1\n2\n3\n4\nold\n6\n7\n8\n9\n"
	writeFile(t, p, before)
	gitIn(t, rt.home, repo, "add", "a.txt")
	gitIn(t, rt.home, repo, "commit", "-qm", "initial")
	gitIn(t, rt.home, repo, "config", "diff.context", "1")
	writeFile(t, p, strings.Replace(before, "old", "new", 1))
	q := url.Values{"path": {"a.txt"}, "scope": {"uncommitted"}}
	diff := func() string {
		t.Helper()
		var d apigen.GitFileDiff
		o.json(http.MethodGet, "/git/diff", q, nil, http.StatusOK, &d)
		return d.Patch
	}
	assert.Contains(t, diff(), "@@ -2,7 +2,7 @@", "缺省固定三行，不受仓库配置影响")
	q.Set("context", "200")
	assert.Contains(t, diff(), "@@ -1,9 +1,9 @@")
	q.Set("context", "0")
	assert.Contains(t, diff(), "@@ -5 +5 @@")

	// 索引和工作区改动抵消时，两段补丁都要使用指定的上下文。
	gitIn(t, rt.home, repo, "add", "a.txt")
	writeFile(t, p, before)
	assert.Equal(t, 2, strings.Count(diff(), "@@ -5 +5 @@"))
	writeFile(t, filepath.Join(repo, "other.txt"), "untracked\n")
	q.Set("path", "other.txt")
	assert.Contains(t, diff(), "@@ -0,0 +1 @@\n+untracked\n")
}

func TestGitDiffQueryValidation(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	for _, endpoint := range []string{"/git/diff", "/git/snapshot-diff"} {
		for _, invalid := range []string{"", "-1", "201", "1.5", "--stat"} {
			q := url.Values{"turn": {"abc"}, "path": {"a.txt"}, "context": {invalid}}
			res, body := o.do(http.MethodGet, endpoint, q, nil, nil)
			assert.Equal(t, "invalid_request", o.errCode(res, body, http.StatusBadRequest), "%s context=%q", endpoint, invalid)
		}
	}
	for _, q := range []url.Values{
		{}, {"turn": {"../x"}}, {"turn": {strings.Repeat("a", 129)}}, {"turn": {"abc", "xyz"}},
		{"turn": {"abc"}, "from": {""}}, {"turn": {"abc"}, "from": {"../x"}},
		{"turn": {"abc"}, "from": {strings.Repeat("a", 129)}}, {"turn": {"abc"}, "from": {"x", "y"}},
		{"turn": {"abc"}, "root": {rt.home}, "mount": {"lib"}},
		{"turn": {"abc"}, "path": {""}}, {"turn": {"abc"}, "path": {"../x"}},
		{"turn": {"abc"}, "oldPath": {"old"}}, {"turn": {"abc"}, "path": {"p"}, "oldPath": {"../x"}},
	} {
		o.json(http.MethodGet, "/git/snapshot-diff", q, nil, http.StatusBadRequest, nil)
	}
}

func snapshotDiffOf(t *testing.T, o *orbHTTP, q url.Values) apigen.GitSnapshotDiff {
	t.Helper()
	var d apigen.GitSnapshotDiff
	o.json(http.MethodGet, "/git/snapshot-diff", q, nil, http.StatusOK, &d)
	return d
}

func TestGitSnapshotDiff(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)
	mount := rt.linkedMountDir("lib")
	gitIn(t, rt.home, rt.home, "clone", "-q", f.origin, mount)
	git := func(args ...string) string { return gitIn(t, rt.home, mount, args...) }
	const turn = "turn-1_a"
	q := url.Values{"turn": {turn}, "mount": {"lib"}}
	unavailable := func(q url.Values, reason string) {
		t.Helper()
		d := snapshotDiffOf(t, o, q)
		assert.Equal(t, apigen.GitSnapshotDiff{Reason: new(apigen.GitSnapshotReason(reason))}, d)
	}
	unavailable(url.Values{"turn": {turn}, "root": {rt.home}}, "missing")
	unavailable(q, "missing")
	start := git("write-tree")
	require.NoError(t, rt.saveSnapshot(t.Context(), mount, turn, "start", start, "", turnNote{}))
	unavailable(q, "incomplete")
	writeFile(t, filepath.Join(mount, "a.txt"), "from shell\n")
	git("mv", "old.txt", "renamed.txt")
	writeFile(t, filepath.Join(mount, "renamed.txt"), "one\ntwo\nchanged\nfour\nfive\n")
	git("rm", "-q", "del.txt")
	git("add", "-A")
	end := git("write-tree")
	require.NoError(t, rt.saveSnapshot(t.Context(), mount, turn, "end", end, "", turnNote{}))

	// 之后再提交同名文件，旧回合的列表、版本与补丁都只能来自记录的两棵树。
	writeFile(t, filepath.Join(mount, "renamed.txt"), "later\n")
	writeFile(t, filepath.Join(mount, "later.txt"), "later\n")
	git("add", "-A")
	git("commit", "-qm", "later")
	unavailable(url.Values{"turn": {turn}}, "missing")
	list := snapshotDiffOf(t, o, q)
	require.True(t, list.Available)
	assert.Nil(t, list.Diff)
	assert.Equal(t, new(false), list.Truncated)
	require.NotNil(t, list.Files)
	files := filesByPath(apigen.GitStatus{Files: *list.Files})
	require.Len(t, files, 3)
	assert.Equal(t, new(git("rev-parse", end+":a.txt")), files["a.txt"].ContentVersion)
	require.Equal(t, apigen.GitFileChangeStatusDeleted, files["del.txt"].Status)
	assert.Nil(t, files["del.txt"].ContentVersion)
	rename := files["renamed.txt"]
	assert.Equal(t, new("old.txt"), rename.OldPath)
	assert.Equal(t, new(git("rev-parse", end+":renamed.txt")), rename.ContentVersion)
	q.Set("path", "renamed.txt")
	q.Set("oldPath", "old.txt")
	q.Set("context", "0")
	d := snapshotDiffOf(t, o, q)
	require.True(t, d.Available)
	assert.Nil(t, d.Files)
	require.NotNil(t, d.Diff)
	assert.Equal(t, rename.ContentVersion, d.Diff.ContentVersion)
	assert.Contains(t, d.Diff.Patch, "rename from old.txt")
	assert.Contains(t, d.Diff.Patch, "@@ -3 +3 @@")
	assert.Contains(t, d.Diff.Patch, "-three\n+changed\n")
	assert.NotContains(t, d.Diff.Patch, "later")

	require.NoError(t, rt.saveSnapshot(t.Context(), mount, "bad", "start", "", "misaligned", turnNote{}))
	q.Set("turn", "bad")
	unavailable(q, "misaligned")
	require.NoError(t, rt.saveSnapshot(t.Context(), mount, "same", "start", end, "", turnNote{}))
	require.NoError(t, rt.saveSnapshot(t.Context(), mount, "same", "end", end, "", turnNote{}))
	empty := snapshotDiffOf(t, o, url.Values{"turn": {"same"}, "root": {mount}})
	assert.Equal(t, apigen.GitSnapshotDiff{Available: true, Files: &[]apigen.GitFileChange{}, Truncated: new(false)}, empty)
}

// 经 Runner 的授权目录和真实 Git 引用回看。轮次按拍摄顺序，不按名字排。
func TestGitSnapshotRange(t *testing.T) {
	f := newRunnerHome(t)
	f.initRepo(t)
	startRunnerRT(t, f, nil)
	o := newOrbHTTP(t, f.cp, f.rt)
	wd := map[string]string{WorkdirHeader: f.work}
	read := func(q url.Values) apigen.GitSnapshotDiff {
		t.Helper()
		res, body := o.do(http.MethodGet, "/git/snapshot-diff", q, nil, wd)
		require.Equal(t, http.StatusOK, res.StatusCode, string(body))
		var d apigen.GitSnapshotDiff
		require.NoError(t, json.Unmarshal(body, &d))
		return d
	}
	git := func(args ...string) string { return rgit(t, f.work, args...) }
	tree := git("write-tree")
	var journal strings.Builder
	for i, turn := range []string{"z", "middle", "a"} {
		at := int64(i+1) * 100
		save := func(phase string, ms int64) {
			t.Helper()
			note := turnNote{thread: thread1, head: &headMark{At: ms * 1e6}}
			require.NoError(t, f.rt.saveSnapshot(t.Context(), f.work, turn, phase, tree, "", note))
		}
		save("start", at)
		path := filepath.Join(f.work, turn+".txt")
		writeFile(t, path, turn+"\n")
		writeFile(t, filepath.Join(f.work, "README.md"), turn+"\n")
		record := func(p string) {
			fmt.Fprintf(&journal, "{\"type\":\"change\",\"at\":%d,\"path\":%q}\n", at+1, p)
		}
		record(path)
		if turn != "a" { // 前两轮都记过，最后一轮没记。
			record(filepath.Join(f.work, "README.md"))
		}
		git("add", "-A")
		tree = git("write-tree")
		save("end", at+2)
	}
	writeFile(t, filepath.Join(f.home, ".oryn", "threads", thread1, "s1", commitJournal), journal.String())
	writeFile(t, filepath.Join(f.work, "README.md"), "later\n")

	q := url.Values{"from": {"z"}, "turn": {"a"}}
	d := read(q)
	require.True(t, d.Available)
	require.NotNil(t, d.Files)
	require.Len(t, *d.Files, 4)
	assert.ElementsMatch(t, []string{"z.txt", "middle.txt", "a.txt", "README.md"}, d.ByAgent)
	q.Set("path", "README.md")
	file := read(q)
	require.NotNil(t, file.Diff)
	assert.Contains(t, file.Diff.Patch, "\n-hi\n+a\n")
	q.Del("path")
	one := read(url.Values{"turn": {"a"}})
	require.NotNil(t, one.Files)
	assert.Len(t, *one.Files, 2)
	assert.Equal(t, []string{"a.txt"}, one.ByAgent)
	assert.Equal(t, one, read(url.Values{"turn": {"a"}, "from": {"a"}}))
	res, body := o.do(http.MethodGet, "/git/snapshot-diff", url.Values{"from": {"a"}, "turn": {"z"}}, nil, wd)
	assert.Equal(t, "invalid_request", o.errCode(res, body, http.StatusBadRequest))

	// 即使直接用于 diff 的两棵树都还在，两轮各自的另一条引用也必须匹配。
	for _, ref := range []string{"refs/oryn/turns/z/end", "refs/oryn/turns/a/start"} {
		original := git("rev-parse", ref)
		git("update-ref", ref, tree)
		assert.Equal(t, apigen.GitSnapshotDiff{Reason: new(apigen.GitSnapshotReason("misaligned"))}, read(q), ref)
		git("update-ref", ref, original)
	}
	require.NoError(t, f.rt.saveSnapshot(t.Context(), f.work, "late", "start", tree, "", turnNote{}))
	assert.Equal(t, apigen.GitSnapshotDiff{Reason: new(apigen.GitSnapshotIncomplete)}, read(url.Values{"from": {"z"}, "turn": {"late"}}))
	assert.Equal(t, apigen.GitSnapshotDiff{Reason: new(apigen.GitSnapshotMissing)}, read(url.Values{"from": {"gone"}, "turn": {"a"}}))
}

func TestGitSnapshotDiffFileLimit(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	repo := filepath.Join(rt.home, "repo")
	gitIn(t, rt.home, rt.home, "init", "-q", "-b", "main", repo)
	setWorkdir(rt, repo)
	// 直接构造树，不在工作区创建数千个文件。
	start := gitIn(t, rt.home, repo, "write-tree")
	writeFile(t, filepath.Join(repo, "source"), "x\n")
	blob := gitIn(t, rt.home, repo, "hash-object", "-w", "source")
	var entries strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&entries, "100644 blob %s\tf%04d\n", blob, i)
	}
	cmd := exec.Command("git", "-C", repo, "mktree")
	cmd.Stdin = strings.NewReader(entries.String())
	out, err := cmd.Output()
	require.NoError(t, err)
	end := strings.TrimSpace(string(out))
	require.NoError(t, rt.saveSnapshot(t.Context(), repo, "many", "start", start, "", turnNote{}))
	require.NoError(t, rt.saveSnapshot(t.Context(), repo, "many", "end", end, "", turnNote{}))
	list := snapshotDiffOf(t, o, url.Values{"turn": {"many"}})
	require.NotNil(t, list.Files)
	assert.Len(t, *list.Files, 5000)
	assert.Equal(t, new(false), list.Truncated)
	commit := gitIn(t, rt.home, repo, "commit-tree", end, "-m", "many")
	st := statusOf(t, o, url.Values{"scope": {"commit"}, "commit": {commit}})
	assert.Len(t, st.Files, 2000)
	assert.True(t, st.Truncated)
}
