package orbdrt

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/gitindex"
)

// staleIndex 让真实索引像刚克隆、刚恢复的仓库那样：内容与 HEAD 相同，stat 全对不上。
func staleIndex(t *testing.T, r *Runtime, top string) {
	t.Helper()
	gitIn(t, r.home, top, "read-tree", "HEAD")
}

// keepIndex 一直拍到留下了索引：文件刚写好的那一秒里不会留。
func keepIndex(t *testing.T, r *Runtime, top string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不留索引")
	}
	require.Eventually(t, func() bool {
		_, reason := r.captureTree(t.Context(), top)
		_, ok := r.turnIndexes.kept[top]
		return reason == "" && ok
	}, 10*time.Second, 100*time.Millisecond)
}

// 真实索引没刷新过时，只有头一次拍摄读全部文件，之后的每一轮都不再读；主仓库与关联仓库各记各的。
func TestTurnIndexReadsOnce(t *testing.T) {
	r, top := newTurnRepo(t)
	other := filepath.Join(r.home, "other")
	gitIn(t, r.home, r.home, "init", "-q", "-b", "main", other)
	reads := filepath.Join(r.home, "reads")
	repos := []string{top, other}
	for _, dir := range repos {
		// 过滤器在 git 读文件内容时才运行
		gitIn(t, r.home, dir, "config", "filter.count.clean", "echo %f >>"+filepath.ToSlash(reads)+"; cat")
		writeFile(t, filepath.Join(dir, ".gitattributes"), "*.txt filter=count\n")
		for i := range 3 {
			writeFile(t, filepath.Join(dir, fmt.Sprintf("%d.txt", i)), filepath.Base(dir))
		}
		gitIn(t, r.home, dir, "add", "-A")
		gitIn(t, r.home, dir, "commit", "-qm", "base")
		staleIndex(t, r, dir)
		keepIndex(t, r, dir)
	}
	require.NoError(t, os.WriteFile(reads, nil, 0o600))
	for range 2 {
		got := []capturedTurnTree{{top: top}, {top: other}}
		r.captureRepos(t.Context(), got)
		for i, dir := range repos {
			require.Empty(t, got[i].reason)
			require.Equal(t, gitIn(t, r.home, dir, "rev-parse", "HEAD^{tree}"), got[i].tree)
		}
	}
	b, err := os.ReadFile(reads)
	require.NoError(t, err)
	assert.Empty(t, string(b), "没变的文件不再读")

	// 真实索引正被锁着：退回从真实索引开始，全部重读
	writeFile(t, filepath.Join(top, ".git", "index.lock"), "")
	_, reason := r.captureTree(t.Context(), top)
	require.Empty(t, reason)
	b, err = os.ReadFile(reads)
	require.NoError(t, err)
	for i := range 3 {
		assert.Contains(t, string(b), fmt.Sprintf("%d.txt", i))
	}
}

// 有条目的 ctime 落在拍摄的那一秒里就不留：同一秒的下一次改动 git 看不出来。
func TestTurnIndexKeepsOnlySettled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不留索引")
	}
	r, top := newTurnRepo(t)
	writeFile(t, filepath.Join(top, "a.txt"), "a\n")
	gitIn(t, r.home, top, "add", "-A")
	real, err := os.ReadFile(filepath.Join(top, ".git", "index"))
	require.NoError(t, err)
	info, err := gitindex.Inspect(real)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(r.tmpDir(), 0o700))
	idx := filepath.Join(t.TempDir(), "index")
	require.NoError(t, os.WriteFile(idx, real, 0o600))
	second := time.Unix(info.Newest, 0)
	r.keepTurnIndex(top, idx, real, second.Add(999*time.Millisecond))
	require.Empty(t, r.turnIndexes.kept)
	r.keepTurnIndex(top, idx, real, second.Add(1500*time.Millisecond))
	require.Contains(t, r.turnIndexes.kept, top)
}

// 稀疏检出、拆分索引一直走完整做法；拍的树与从头拍的一样。
func TestTurnIndexNotKept(t *testing.T) {
	for name, prepare := range map[string]func(f *undoFixture){
		"稀疏检出": func(f *undoFixture) {
			f.git("config", "core.sparseCheckout", "true")
			f.git("update-index", "--skip-worktree", "a")
		},
		"拆分索引": func(f *undoFixture) { f.git("update-index", "--split-index") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"a": "a\n", "b": "b\n"})
			prepare(f)
			time.Sleep(1200 * time.Millisecond) // 过了「同一秒不留」的那一秒
			f.write("b", "b\n")                 // 内容没变，status 会写回新的 stat
			require.NoError(t, os.Chtimes(f.path("b"), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)))
			time.Sleep(1200 * time.Millisecond)
			_, reason := f.r.captureTree(t.Context(), f.top)
			require.Empty(t, reason)
			require.Empty(t, f.r.turnIndexes.kept)
			f.remove("a")
			tree, reason := f.r.captureTree(t.Context(), f.top)
			require.Empty(t, reason)
			fresh := &Runtime{home: t.TempDir(), bins: f.r.bins}
			whole, reason := fresh.captureTree(t.Context(), f.top)
			require.Empty(t, reason)
			require.Equal(t, whole, tree)
		})
	}
}

// 子模块有自己的真实索引：拍上级仓库时不能顺手刷新它。
func TestTurnIndexLeavesSubmodule(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a": "a\n", "same": "same\n"})
	sub := filepath.Join(f.top, "sub")
	gitIn(t, f.r.home, f.r.home, "clone", "-q", f.top, sub)
	f.git("add", "sub")
	f.git("commit", "-qm", "sub")
	staleIndex(t, f.r, sub)
	index := func() string {
		b, err := os.ReadFile(filepath.Join(sub, ".git", "index"))
		require.NoError(t, err)
		return string(b)
	}
	before := index()
	writeFile(t, filepath.Join(sub, "a"), "changed inside\n")
	first, reason := f.r.captureTree(t.Context(), f.top)
	require.Empty(t, reason)
	require.True(t, before == index(), "子模块的真实索引没动")
	gitIn(t, f.r.home, sub, "commit", "-qam", "inside")
	next, reason := f.r.captureTree(t.Context(), f.top)
	require.Empty(t, reason)
	require.Equal(t, "sub", f.git("diff", "--name-only", first, next), "子模块换了提交仍拍得到")
}

// 留着索引时，每种改动拍出来的都与从真实索引从头拍的一样，真实索引、暂存区与工作区不动。
func TestTurnIndexSameTree(t *testing.T) {
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, c := range []struct {
		name string
		act  func(t *testing.T, f *undoFixture)
		want string // 与 HEAD 相比拍到的改动（main 上的那次提交）
	}{
		{"没有改动", func(*testing.T, *undoFixture) {}, ""},
		{"改内容但大小和修改时间不变", func(t *testing.T, f *undoFixture) {
			f.write("a.txt", "AAAA\n")
			require.NoError(t, os.Chtimes(f.path("a.txt"), old, old))
		}, "M a.txt"},
		{"大小和修改时间不变，仓库还关掉了 ctime 比较", func(t *testing.T, f *undoFixture) {
			f.git("config", "core.trustctime", "false")
			f.git("config", "core.checkStat", "minimal")
			f.write("a.txt", "AAAA\n")
			require.NoError(t, os.Chtimes(f.path("a.txt"), old, old))
		}, "M a.txt"},
		{"删文件、加文件", func(_ *testing.T, f *undoFixture) {
			f.remove("dir")
			f.write("new.txt", "new\n")
		}, "D dir/b.txt\nA new.txt"},
		{"切分支", func(_ *testing.T, f *undoFixture) {
			f.git("switch", "-q", "-f", "side")
			f.write("a.txt", "on side\n")
		}, "M a.txt\nD dir/b.txt\nA side.txt"},
		{"暂存了一部分", func(_ *testing.T, f *undoFixture) {
			f.write("a.txt", "staged\n")
			f.write("x.log", "ignored but staged\n")
			f.git("add", "-f", "a.txt", "x.log")
			f.git("rm", "-q", "--cached", "forced.log")
			f.write("a.txt", "not staged\n")
			f.write("dir/b.txt", "not staged\n")
		}, "M a.txt\nM dir/b.txt\nD forced.log\nA x.log"},
		{"让 git 不看某个文件", func(_ *testing.T, f *undoFixture) {
			f.git("update-index", "--assume-unchanged", "a.txt")
			f.write("a.txt", "hidden\n")
		}, ""},
		{"用户的 git 正锁着索引", func(_ *testing.T, f *undoFixture) {
			f.write(".git/index.lock", "")
			f.write("a.txt", "locked\n")
		}, "M a.txt"},
		{"留的索引坏了", func(t *testing.T, f *undoFixture) {
			p := f.r.turnIndexPath(f.top)
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			at := strings.Index(string(b), "forced.log")
			require.Greater(t, at, 0)
			b[at-10] ^= 0xff // 没改过的文件的对象 id：stat 对得上，git 自己发现不了
			require.NoError(t, os.WriteFile(p, b, 0o600))
			f.write("a.txt", "after damage\n")
		}, "M a.txt"},
		{"留的索引没了", func(t *testing.T, f *undoFixture) {
			require.NoError(t, os.Remove(f.r.turnIndexPath(f.top)))
			f.write("a.txt", "after loss\n")
		}, "M a.txt"},
		{"留的索引换成了别的", func(t *testing.T, f *undoFixture) {
			p := f.r.turnIndexPath(f.top)
			require.NoError(t, os.Remove(p))
			f.git("read-tree", "--index-output="+p, "side")
			f.write("a.txt", "after swap\n")
		}, "M a.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newUndoFixture(t, map[string]string{".gitignore": "*.log\n", "a.txt": "aaaa\n", "dir/b.txt": "b\n"})
			f.write("forced.log", "tracked though ignored\n")
			f.git("add", "-f", "forced.log")
			f.git("commit", "-q", "--amend", "-m", "base")
			f.git("switch", "-q", "-c", "side")
			f.write("side.txt", "side\n")
			f.git("rm", "-q", "dir/b.txt")
			f.git("add", "side.txt")
			f.git("commit", "-qm", "side")
			f.git("switch", "-q", "main")
			require.NoError(t, os.Chtimes(f.path("a.txt"), old, old))
			staleIndex(t, f.r, f.top)
			keepIndex(t, f.r, f.top)
			c.act(t, f)

			real := func() string {
				b, err := os.ReadFile(f.path(".git/index"))
				require.NoError(t, err)
				return string(b)
			}
			index, disk := real(), f.disk()
			fresh := &Runtime{home: t.TempDir(), bins: f.r.bins} // 自己的家目录：不碰 f.r 留着的那一份
			whole, reason := fresh.captureTree(t.Context(), f.top)
			require.Empty(t, reason)
			for range 2 {
				tree, reason := f.r.captureTree(t.Context(), f.top)
				require.Empty(t, reason)
				assert.Equal(t, whole, tree)
				assert.Equal(t, c.want, strings.ReplaceAll(f.git("diff", "--no-renames", "--name-status", "main", tree), "\t", " "))
			}
			assert.True(t, index == real(), "真实索引没动")
			assert.Equal(t, disk, f.disk())
		})
	}
}

// git 只比较到秒：同一秒里先拍再改，大小和修改时间又都不变的，也不能漏。
func TestTurnIndexSameSecond(t *testing.T) {
	r, top := newTurnRepo(t)
	file, old := filepath.Join(top, "a.txt"), time.Now().Add(-time.Hour).Truncate(time.Second)
	write := func(s string) {
		writeFile(t, file, s)
		require.NoError(t, os.Chtimes(file, old, old))
	}
	write("0000")
	gitIn(t, r.home, top, "add", "-A")
	gitIn(t, r.home, top, "commit", "-qm", "base")
	staleIndex(t, r, top)
	if runtime.GOOS != "windows" {
		keepIndex(t, r, top)
	}
	for i, end := 0, time.Now().Add(1500*time.Millisecond); time.Now().Before(end); i++ {
		// 隔一次改回 HEAD 的内容：只有这时条目才算没改、stat 才会更新
		want := "0000"
		if i%2 == 1 {
			want = fmt.Sprintf("%04d", i)
		}
		write(want)
		tree, reason := r.captureTree(t.Context(), top)
		require.Empty(t, reason)
		require.Equal(t, want, gitIn(t, r.home, top, "show", tree+":a.txt"))
	}
}

// 撤回、恢复的结果与每次都从头拍的一样。
func TestTurnIndexUndo(t *testing.T) {
	run := func(keep bool) []map[string]string {
		f := newUndoFixture(t, map[string]string{"edit": "1\n2\n3\n", "gone": "gone\n", "staged": "old\n", "same": "aaaa\n", "rest": "rest\n"})
		staleIndex(t, f.r, f.top)
		shoot := func(turn, phase string) {
			if keep {
				keepIndex(t, f.r, f.top)
			} else {
				f.r.turnIndexes.kept = nil
			}
			f.shoot(turn, phase, turnOthers{})
		}
		f.write("staged", "by owner\n")
		f.git("add", "staged")
		shoot("t1", "start")
		st, err := os.Stat(f.path("same"))
		require.NoError(t, err)
		f.write("same", "bbbb\n")
		require.NoError(t, os.Chtimes(f.path("same"), st.ModTime(), st.ModTime()))
		f.write("edit", "1\n2\nthree\n")
		f.remove("gone")
		f.write("made", "made\n")
		f.write("staged", "by agent\n")
		shoot("t1", "end")
		shoot("t2", "start")
		f.write("edit", "one\n2\nthree\n")
		shoot("t2", "end")
		out := []map[string]string{f.disk()}
		rec := f.undo("t1")
		out = append(out, f.disk())
		f.restore(rec.ID)
		return append(out, f.disk())
	}
	got := run(true)
	require.Equal(t, run(false), got)
	content := func(m map[string]string, p string) string {
		_, s, _ := strings.Cut(m[p], " ")
		return s
	}
	assert.Equal(t, "one\n2\n3\n", content(got[1], "edit"), "只撤 t1 的那一处")
	assert.Equal(t, "gone\n", content(got[1], "gone"))
	assert.Equal(t, "by owner\n", content(got[1], "staged"))
	assert.Equal(t, "aaaa\n", content(got[1], "same"))
	assert.NotContains(t, got[1], "made")
	assert.Equal(t, got[0], got[2])
}
