package repos

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// importRepo 用 git fast-import 写进裸仓库的 main；每段是一个提交的文件指令。
func importRepo(t *testing.T, bare string, commits []string) {
	t.Helper()
	var in strings.Builder
	for i, body := range commits {
		msg := fmt.Sprintf("fix: 第 %d 次", i)
		fmt.Fprintf(&in, "commit refs/heads/main\ncommitter Ann <ann@example.com> %d +0000\ndata %d\n%s\n%s\n", 1_700_000_000+i*3600, len(msg), msg, body)
	}
	path := filepath.Join(t.TempDir(), "in")
	require.NoError(t, os.WriteFile(path, []byte(in.String()), 0o600))
	gitCmd(t, bare, "-c", "alias.imp=!git fast-import --quiet --force < "+path, "imp")
}

func fileText(path, body string) string {
	return fmt.Sprintf("M 100644 inline %q\ndata %d\n%s\n", path, len(body), body)
}

// touched 把一次合入的改动写成 `路径 +增 -删`。
func touched(a apigen.ProjectRepoAnalysis, i int) []string {
	out := []string{}
	c := a.Commits[i].Changes
	for k := 0; k+2 < len(c); k += 3 {
		out = append(out, fmt.Sprintf("%s +%d -%d", a.Files[c[k]].Path, c[k+1], c[k+2]))
	}
	return out
}

func lineCounts(a apigen.ProjectRepoAnalysis) map[string]int {
	out := map[string]int{}
	for _, f := range a.Files {
		if f.Lines == nil {
			out[f.Path] = -1
		} else {
			out[f.Path] = *f.Lines
		}
	}
	return out
}

// 改过名的文件算到现在的名字上，删掉的不写行数，二进制按 0 行；文件名里有空格和中文也认得。
func TestAnalysis(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	importRepo(t, e.fake.BarePath("acme/widgets"), []string{
		fileText("src/old.go", "1\n2\n3\n4\n5\n6\n") + fileText("gone.txt", "x\n"),
		fileText("src/old.go", "1\n2\n3\n4\n5\n6\n7\n") + fileText("图 1.bin", "a\x00b"),
		"R src/old.go lib/new.go\nD gone.txt\n",
		fileText("lib/new.go", "1\n2\n3\n4\n5\n6\n7\n8\n"),
	})
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	a, err := e.svc.Analysis(context.Background(), pid)
	require.NoError(t, err)
	assert.False(t, a.Pending)
	assert.False(t, a.Truncated)
	assert.Equal(t, map[string]int{"lib/new.go": 8, "gone.txt": -1, "图 1.bin": 0}, lineCounts(a))
	require.Len(t, a.Commits, 4)
	assert.Equal(t, "fix: 第 3 次", a.Commits[0].Subject)
	assert.Equal(t, []string{"lib/new.go +1 -0"}, touched(a, 0))
	assert.ElementsMatch(t, []string{"lib/new.go +0 -0", "gone.txt +0 -1"}, touched(a, 1))
	assert.ElementsMatch(t, []string{"lib/new.go +1 -0", "图 1.bin +0 -0"}, touched(a, 2))
	assert.ElementsMatch(t, []string{"lib/new.go +6 -0", "gone.txt +1 -0"}, touched(a, 3))
}

// 合并提交算它带进来的全部改动，并给出 PR 标题、编号与其中第一个提交的标题。
func TestAnalysisMerges(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	sha := historyRepo(t, e.fake.BarePath("acme/widgets"))
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	a, err := e.svc.Analysis(context.Background(), pid)
	require.NoError(t, err)
	at := map[string]int{}
	for i, c := range a.Commits {
		at[c.Sha] = i
	}
	assert.NotContains(t, at, sha["f1"], "只看主线")
	m1, m2 := at[sha["M1"]], at[sha["M2"]]
	assert.Equal(t, "feat: f1", *a.Commits[m1].FirstSubject)
	assert.Len(t, touched(a, m1), 1)
	assert.Equal(t, 9, *a.Commits[m2].Pull)
}

// 第一次在后台算，页面先拿到进度；算过的存下来，重启后不再跑 git log，写坏的行会补上。
func TestAnalysisFillsOnceAndPersists(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	var commits []string
	for i := range statsInline + 1 {
		commits = append(commits, fileText("a.txt", strings.Repeat("x\n", i+1)))
	}
	importRepo(t, e.fake.BarePath("acme/widgets"), commits)
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	ctx := context.Background()
	first, err := e.svc.Analysis(ctx, pid)
	require.NoError(t, err)
	assert.True(t, first.Pending)
	assert.Empty(t, first.Commits)
	assert.Equal(t, statsInline+1, first.Total)

	var want apigen.ProjectRepoAnalysis
	require.Eventually(t, func() bool {
		want, err = e.svc.Analysis(ctx, pid)
		return err == nil && !want.Pending
	}, 20*time.Second, 20*time.Millisecond)
	require.Len(t, want.Commits, statsInline+1)
	assert.Equal(t, []string{"a.txt +1 -0"}, touched(want, 0))

	logs := func() (n int) {
		for _, c := range e.trace.forDir(pid) {
			if a := strings.Join(c[0], " "); strings.Contains(a, " log ") && strings.Contains(a, "--numstat -z") {
				n++
			}
		}
		return n
	}
	before := logs()
	restart := func() { e.svc.analysisCache = map[string]analysisEntry{} }
	restart()
	got, err := e.svc.Analysis(ctx, pid)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, before, logs())

	file := filepath.Join(e.svc.dir(pid), changesFileName)
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, b[:len(b)-20], 0o600)) // 最后一行只写了一半
	for range 2 {
		restart()
		got, err = e.svc.Analysis(ctx, pid)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	assert.Equal(t, before+1, logs(), "只补坏掉的那一次")
}

// 后台没算完就出错：说一次原因就停下，不会一直重算；再请求时接着算完。
func TestAnalysisFillFails(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	var commits []string
	for i := range statsInline + 1 {
		commits = append(commits, fileText("a.txt", strings.Repeat("x\n", i+1)))
	}
	importRepo(t, e.fake.BarePath("acme/widgets"), commits)
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	ctx := context.Background()
	file := filepath.Join(e.svc.dir(pid), changesFileName)
	fill := func() *changesFill {
		e.svc.analysisMu.Lock()
		defer e.svc.analysisMu.Unlock()
		return e.svc.changesFills[e.svc.dir(pid)]
	}
	commitList, err := e.svc.scanLog(ctx, e.svc.dir(pid), "refs/heads/main", true)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(file, 0o700)) // 写不进去
	done, busy, err := e.svc.fillChanges(pid, e.svc.dir(pid), commitList, commitList)
	require.NoError(t, err)
	assert.True(t, busy)
	assert.Zero(t, done)
	require.Eventually(t, func() bool {
		f := fill()
		f.mu.Lock()
		defer f.mu.Unlock()
		return !f.running
	}, 10*time.Second, 5*time.Millisecond)
	require.NoError(t, os.Remove(file))
	_, err = e.svc.Analysis(ctx, pid)
	require.ErrorIs(t, err, errAnalysisFailed)

	require.Eventually(t, func() bool {
		got, err := e.svc.Analysis(ctx, pid)
		return err == nil && !got.Pending && len(got.Commits) == statsInline+1
	}, 20*time.Second, 20*time.Millisecond)
}
