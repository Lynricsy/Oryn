package orbdrt

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// syncIndexFixture 是一个「文件与索引落在同一秒」的仓库，时间全部钉死，不依赖时钟。
type syncIndexFixture struct {
	r         *Runtime
	top       string
	gitDir    string
	syncIndex string
	second    time.Time
}

func (f syncIndexFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	return gitIn(t, f.r.home, f.top, args...)
}

// write 写入并把 mtime 拨回那一秒。
func (f syncIndexFixture) write(t *testing.T, name, data string) {
	t.Helper()
	p := filepath.Join(f.top, name)
	writeFile(t, p, data)
	require.NoError(t, os.Chtimes(p, f.second, f.second))
}

// pinIndex 把真实索引的 mtime 拨回那一秒，等价于「索引写入后同一秒内文件又被改写」。
func (f syncIndexFixture) pinIndex(t *testing.T) {
	t.Helper()
	require.NoError(t, os.Chtimes(filepath.Join(f.gitDir, "index"), f.second, f.second))
}

func newSyncIndexFixture(t *testing.T, layout string) syncIndexFixture {
	t.Helper()
	home := t.TempDir()
	f := syncIndexFixture{
		r:      &Runtime{home: home, bins: newBinResolver(os.Getenv("PATH"), home)},
		top:    filepath.Join(home, "workspace", "repo"),
		second: time.Now().Add(-time.Hour).Truncate(time.Second),
	}
	gitIn(t, home, home, "init", "-q", "-b", "main", f.top)
	// ctime 与 inode 无法指定，让 git 不比较它们；真实场景里同一秒的 ctime 相等、删除后重建常拿回同一个 inode。
	f.git(t, "config", "core.trustctime", "false")
	f.git(t, "config", "core.checkStat", "minimal")
	writeFile(t, filepath.Join(f.top, "a.txt"), "orig\n")
	writeFile(t, filepath.Join(f.top, "keep.txt"), "keep\n")
	f.git(t, "add", "-A")
	f.git(t, "commit", "-q", "-m", "base")
	switch layout {
	case "main":
	case "worktree":
		wt := filepath.Join(home, "workspace", "wt")
		f.git(t, "worktree", "add", "-q", "-b", "wt", wt)
		f.top = wt
	case "linked":
		// 关联仓库的位置；git 目录另放一处，检出里的 .git 是指向它的文件
		linked := filepath.Join(home, "workspace", "linked", "core")
		gitIn(t, home, home, "clone", "-q", "-c", "core.trustctime=false", "-c", "core.checkStat=minimal",
			"--separate-git-dir", filepath.Join(home, "core.git"), f.top, linked)
		f.top = linked
	default:
		t.Fatalf("unknown layout %q", layout)
	}
	f.gitDir = f.git(t, "rev-parse", "--absolute-git-dir")
	f.syncIndex = filepath.Join(f.gitDir, syncIndexName)
	f.write(t, "a.txt", "orig\n")
	f.write(t, "keep.txt", "keep\n")
	f.git(t, "update-index", "--refresh")
	f.pinIndex(t)
	return f
}

// snapshot 做一次同步快照，核对真实索引一个字节、一个时间戳都没动，返回快照状态。
func (f syncIndexFixture) snapshot(t *testing.T) (snap string, dirty bool) {
	t.Helper()
	index := filepath.Join(f.gitDir, "index")
	read := func() (string, time.Time) {
		b, err := os.ReadFile(index)
		if os.IsNotExist(err) {
			return "", time.Time{}
		}
		require.NoError(t, err)
		fi, err := os.Stat(index)
		require.NoError(t, err)
		return string(b), fi.ModTime()
	}
	data, mtime := read()
	st, err := f.r.syncSnapshot(t.Context(), f.top)
	require.NoError(t, err)
	gotData, gotMtime := read()
	assert.Equal(t, data, gotData, "真实索引的内容被改动")
	assert.Equal(t, mtime, gotMtime, "真实索引的 mtime 被改动")
	return st.Snapshot, st.Dirty
}

// git 只比较到秒的 stat；与索引条目同一秒、长度也相同的改写，靠「条目 mtime 不早于索引文件 mtime」才会复查内容。
// 同步 index 的初值若带着复制时的 mtime，第一次同步就漏掉这个改动，而且因为它跨轮保留，之后每次同步都是旧内容。
func TestSyncIndexSameSecondChanges(t *testing.T) {
	for _, layout := range []string{"main", "worktree", "linked"} {
		t.Run(layout, func(t *testing.T) {
			t.Run("等长改写", func(t *testing.T) {
				f := newSyncIndexFixture(t, layout)
				f.write(t, "a.txt", "four\n")
				snap, dirty := f.snapshot(t)
				assert.True(t, dirty)
				assert.Equal(t, "four", f.git(t, "show", snap+":a.txt"))
				// 复查只发生在初始化那一次：同步 index 重写后比文件新，之后没有变化的轮次不再读取文件
				before, err := os.Stat(f.syncIndex)
				require.NoError(t, err)
				assert.True(t, before.ModTime().After(f.second.Add(time.Second)), "同步 index 没有在复查后重写")
				again, _ := f.snapshot(t)
				assert.Equal(t, snap, again)
				after, err := os.Stat(f.syncIndex)
				require.NoError(t, err)
				assert.Equal(t, before.ModTime(), after.ModTime())

				// 提交之后快照就是 HEAD；漏掉改动时会多出一份把提交改回旧内容的「未提交改动」
				f.git(t, "add", "a.txt")
				f.git(t, "commit", "-q", "-m", "edit")
				snap, dirty = f.snapshot(t)
				assert.False(t, dirty)
				assert.Equal(t, f.git(t, "rev-parse", "HEAD"), snap)
			})
			t.Run("只改权限位", func(t *testing.T) {
				f := newSyncIndexFixture(t, layout)
				require.NoError(t, os.Chmod(filepath.Join(f.top, "a.txt"), 0o755))
				snap, _ := f.snapshot(t)
				assert.Equal(t, "mode change 100644 => 100755 a.txt", f.git(t, "diff", "--summary", "HEAD", snap))
			})
			t.Run("删除后重建", func(t *testing.T) {
				f := newSyncIndexFixture(t, layout)
				require.NoError(t, os.Remove(filepath.Join(f.top, "a.txt")))
				f.write(t, "a.txt", "anew\n")
				snap, _ := f.snapshot(t)
				assert.Equal(t, "anew", f.git(t, "show", snap+":a.txt"))
				assert.Equal(t, "a.txt", f.git(t, "diff", "--name-only", "HEAD", snap))
			})
			t.Run("索引不存在", func(t *testing.T) {
				f := newSyncIndexFixture(t, layout)
				require.NoError(t, os.Remove(filepath.Join(f.gitDir, "index")))
				f.write(t, "a.txt", "four\n")
				snap, _ := f.snapshot(t)
				assert.Equal(t, "four", f.git(t, "show", snap+":a.txt"))
				assert.Equal(t, "a.txt", f.git(t, "diff", "--name-only", "HEAD", snap))
			})
		})
	}
}

// 旧版本留下的同步 index 可能已经漏了改动且不会自愈：升级后的第一次同步必须重新初始化，不能沿用它；
// 上次复制到一半留下的临时文件也不能挡住初始化。
func TestSyncIndexDiscardsLegacy(t *testing.T) {
	f := newSyncIndexFixture(t, "main")
	f.write(t, "a.txt", "four\n")
	b, err := os.ReadFile(filepath.Join(f.gitDir, "index"))
	require.NoError(t, err)
	legacy := filepath.Join(f.gitDir, "oryn-sync.index")
	writeFile(t, legacy, string(b))
	writeFile(t, f.syncIndex+".seed", "partial")

	snap, _ := f.snapshot(t)
	assert.Equal(t, "four", f.git(t, "show", snap+":a.txt"))
	assert.NoFileExists(t, legacy)
	assert.NoFileExists(t, f.syncIndex+".seed")
}
