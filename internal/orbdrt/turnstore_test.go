package orbdrt

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTurnRepo(t *testing.T) (*Runtime, string) {
	t.Helper()
	home := t.TempDir()
	top := filepath.Join(home, "repo")
	gitIn(t, home, home, "init", "-q", "-b", "main", top)
	return &Runtime{home: home, bins: newBinResolver(os.Getenv("PATH"), home)}, top
}

func TestTurnStoreWorkingTree(t *testing.T) {
	r, top := newTurnRepo(t)
	ctx := t.Context()
	git := func(args ...string) string { return gitIn(t, r.home, top, args...) }
	write := func(name, text string) { writeFile(t, filepath.Join(top, name), text) }
	write(".gitignore", "*.log\n")
	write("tracked.log", "committed\n")
	write("mixed", "original\n")
	git("add", "-f", "tracked.log", "mixed", ".gitignore")
	git("commit", "-qm", "base")
	write("staged.log", "added to index\n")
	write("mixed", "in index\n")
	git("add", "-f", "mixed", "staged.log")
	write("mixed", "in worktree\n")
	write("ignored.log", "not visible\n")
	write("untracked", "before\n")

	capture := func(phase string) string {
		t.Helper()
		status := func() []byte { return wsGitRaw(t, top, "status", "--porcelain=v2", "-z", "-uall") }
		index := func() []byte {
			b, err := os.ReadFile(filepath.Join(top, ".git", "index"))
			require.NoError(t, err)
			return b
		}
		before, staged := status(), index()
		tree, reason := r.captureTree(ctx, top)
		require.Empty(t, reason)
		require.NoError(t, r.saveSnapshot(ctx, top, "run_1-A", phase, tree, "", turnNote{}))
		require.Equal(t, staged, index())
		require.Equal(t, before, status())
		return tree
	}
	start := capture("start")
	require.Equal(t, "in worktree", git("show", start+":mixed"))
	require.Equal(t, "added to index", git("show", start+":staged.log"))
	require.Equal(t, "before", git("show", start+":untracked"))
	require.Empty(t, git("ls-tree", start, "ignored.log"))
	_, reason := r.snapshotRange(ctx, top, "run_1-A")
	require.Equal(t, "incomplete", reason)
	if runtime.GOOS == "windows" {
		write("from-shell", "written\n")
	} else {
		cmd := exec.CommandContext(ctx, "bash", "-c", "echo written >from-shell")
		cmd.Dir = top
		require.NoError(t, cmd.Run())
	}
	write("tracked.log", "still tracked\n")
	write("ignored.log", "still invisible\n")
	require.NoError(t, os.Remove(filepath.Join(top, "untracked")))
	end := capture("end")
	write("from-shell", "later change\n")
	got, reason := r.snapshotRange(ctx, top, "run_1-A")
	require.Empty(t, reason)
	require.Equal(t, gitRange{from: start, to: end}, got)
	require.Equal(t, "written", git("show", got.to+":from-shell"))
	require.Equal(t, "from-shell\ntracked.log\nuntracked", git("diff", "--name-only", got.from, got.to))
}

// git 只比较到秒的 stat；与索引条目同一秒、长度也相同的改写，靠「条目 mtime 不早于索引文件 mtime」才会复查内容。
// 索引副本若带着拍摄时的 mtime，这一轮的改动会漏掉，等到真实索引下次被重写时又算进后面的回合。
func TestTurnStoreSameSecondEdit(t *testing.T) {
	r, top := newTurnRepo(t)
	ctx := t.Context()
	file, index := filepath.Join(top, "a.txt"), filepath.Join(top, ".git", "index")
	// 用固定的时间戳代替「碰巧落在同一秒」；ctime 无法指定，让 git 不比较它。
	second := time.Now().Add(-time.Hour).Truncate(time.Second)
	gitIn(t, r.home, top, "config", "core.trustctime", "false")
	writeFile(t, file, "orig\n")
	require.NoError(t, os.Chtimes(file, second, second))
	gitIn(t, r.home, top, "add", "a.txt")
	require.NoError(t, os.Chtimes(index, second, second))

	changed := func(turn string, act func()) string {
		t.Helper()
		for _, phase := range []string{"start", "end"} {
			tree, reason := r.captureTree(ctx, top)
			require.Empty(t, reason)
			require.NoError(t, r.saveSnapshot(ctx, top, turn, phase, tree, "", turnNote{}))
			if phase == "start" {
				act()
			}
		}
		got, reason := r.snapshotRange(ctx, top, turn)
		require.Empty(t, reason)
		return gitIn(t, r.home, top, "diff", "--name-only", got.from, got.to)
	}
	assert.Equal(t, "a.txt", changed("edit", func() {
		writeFile(t, file, "four\n")
		require.NoError(t, os.Chtimes(file, second, second))
	}))
	// 下一轮只暂存别的文件，git 随之重写真实索引；上一轮的改动不能到这时才出现。
	assert.Equal(t, "b.txt", changed("next", func() {
		writeFile(t, filepath.Join(top, "b.txt"), "new\n")
		gitIn(t, r.home, top, "add", "b.txt")
	}))
}

func TestTurnStoreLimits(t *testing.T) {
	r, top := newTurnRepo(t)
	ctx := t.Context()
	// 用 5001 个已暂存、工作区中又被删掉的路径触发限额，不在磁盘创建几千个文件。
	run := func(input string, args ...string) string {
		t.Helper()
		out, _, err := r.gitOK(ctx, top, []byte(input), 1024, args...)
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	empty := run("", "mktree")
	blob := run("data", "hash-object", "-w", "--stdin")
	var entries strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&entries, "100644 blob %s\tf%04d\n", blob, i)
	}
	atLimit := run(entries.String(), "mktree")
	fmt.Fprintf(&entries, "100644 blob %s\tf5000\n", blob)
	overLimit := run(entries.String(), "mktree")
	for _, tc := range []struct{ turn, tree, want string }{{"at", atLimit, ""}, {"over", overLimit, "too_many_files"}} {
		t.Run(tc.turn, func(t *testing.T) {
			gitIn(t, r.home, top, "read-tree", tc.tree)
			tree, reason := r.captureTree(ctx, top)
			require.Equal(t, tc.want, reason)
			if tc.want == "" {
				require.Equal(t, empty, tree)
			} else {
				require.Empty(t, tree)
			}
			// 即使两边拍摄时各自干净（如中间换了分支），净改动也须单独检查。
			require.NoError(t, r.saveSnapshot(ctx, top, tc.turn, "start", empty, "", turnNote{}))
			require.NoError(t, r.saveSnapshot(ctx, top, tc.turn, "end", tc.tree, "", turnNote{}))
			_, reason = r.snapshotRange(ctx, top, tc.turn)
			require.Equal(t, tc.want, reason)
		})
	}
}

func TestTurnStoreFailures(t *testing.T) {
	r, top := newTurnRepo(t)
	ctx := t.Context()
	expired, cancel := context.WithDeadline(ctx, time.Unix(0, 0))
	defer cancel()
	_, reason := r.captureTree(expired, top)
	require.Equal(t, "timeout", reason)
	start, reason := r.captureTree(ctx, top)
	require.Empty(t, reason)
	writeFile(t, filepath.Join(top, "x"), "new\n")
	end, reason := r.captureTree(ctx, top)
	require.Empty(t, reason)
	check := func(turn, want string) {
		t.Helper()
		got, why := r.snapshotRange(ctx, top, turn)
		require.Equal(t, want, why)
		require.Equal(t, gitRange{}, got)
	}
	check("none", "missing")
	require.NoError(t, r.saveSnapshot(ctx, top, "failed", "start", "", "timeout", turnNote{}))
	require.NoError(t, r.saveSnapshot(ctx, top, "failed", "end", end, "", turnNote{}))
	check("failed", "timeout")
	require.NoError(t, r.saveSnapshot(ctx, top, "late", "end", end, "", turnNote{}))
	require.NoError(t, r.saveSnapshot(ctx, top, "late", "start", start, "", turnNote{}))
	check("late", "incomplete")
	for _, id := range []string{"dup", "invalidated", "corrupt"} {
		require.NoError(t, r.saveSnapshot(ctx, top, id, "start", start, "", turnNote{}))
		require.NoError(t, r.saveSnapshot(ctx, top, id, "end", end, "", turnNote{}))
	}
	require.NoError(t, r.saveSnapshot(ctx, top, "dup", "start", end, "", turnNote{}))
	require.NoError(t, r.saveSnapshot(ctx, top, "dup", "end", start, "", turnNote{}))
	check("dup", "misaligned")
	require.Equal(t, start, gitIn(t, r.home, top, "rev-parse", "refs/oryn/turns/dup/start"))
	require.NoError(t, r.saveSnapshot(ctx, top, "invalidated", "end", "", "misaligned", turnNote{}))
	check("invalidated", "misaligned")
	gitIn(t, r.home, top, "update-ref", "refs/oryn/turns/corrupt/end", start)
	check("corrupt", "misaligned")
	for _, bad := range []string{"", "../main", "a\ndelete refs/heads/main", strings.Repeat("a", 129)} {
		require.Error(t, r.saveSnapshot(ctx, top, bad, "start", start, "", turnNote{}))
	}
	require.Error(t, r.saveSnapshot(ctx, top, "unsafe", "start", start+"\ndelete refs/heads/main", "", turnNote{}))
	gitIn(t, r.home, top, "update-ref", "refs/oryn/turn-index", start)
	check("dup", "git_error")
	require.Error(t, r.saveSnapshot(ctx, top, "another", "start", start, "", turnNote{}))
}

func TestTurnStoreRetention(t *testing.T) {
	r, top := newTurnRepo(t)
	ctx := t.Context()
	tree, why := r.captureTree(ctx, top)
	require.Empty(t, why)
	require.NoError(t, r.saveSnapshot(ctx, top, "zOld", "start", tree, "", turnNote{}))
	require.NoError(t, r.saveSnapshot(ctx, top, "aKeep", "start", tree, "", turnNote{}))
	// 批量补齐 200 轮，避免为每个失败记录都派生一组 Git 进程。
	idx, err := r.readSnapshotIndex(ctx, top)
	require.NoError(t, err)
	for i := range 198 {
		idx.turns = append(idx.turns, snapshotTurn{Turn: fmt.Sprintf("failed%d", i), Reason: "timeout"})
	}
	require.NoError(t, r.writeSnapshotIndex(ctx, top, idx, ""))
	require.NoError(t, r.saveSnapshot(ctx, top, "zOld", "end", tree, "", turnNote{}))
	gitIn(t, r.home, top, "pack-refs", "--all", "--prune")
	_, why = r.snapshotRange(ctx, top, "zOld")
	require.Empty(t, why)
	require.NoError(t, r.saveSnapshot(ctx, top, "new", "start", tree, "", turnNote{}))
	_, why = r.snapshotRange(ctx, top, "zOld")
	require.Equal(t, "missing", why)
	require.Empty(t, gitIn(t, r.home, top, "for-each-ref", "refs/oryn/turns/zOld/"))
	require.NoError(t, r.saveSnapshot(ctx, top, "aKeep", "end", tree, "", turnNote{}))
	_, why = r.snapshotRange(ctx, top, "aKeep")
	require.Empty(t, why)
	_, why = r.snapshotRange(ctx, top, "failed0")
	require.Equal(t, "timeout", why)
}
