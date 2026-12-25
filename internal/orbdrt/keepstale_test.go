package orbdrt

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 没有忽略的大文件每轮都变：换下来的快照对象过后清掉，环境的磁盘不会一直涨；提交过的、现在的、用户自己留下的都还在。
func TestKeepSnapshotObjectsDoNotPileUp(t *testing.T) {
	e := newCodeEnv(t, "")
	require.NoError(t, os.MkdirAll(e.repo, 0o755))
	e.git("init", "-q", "-b", "main")
	e.commit("a.txt", "a")
	big := func() string {
		b := make([]byte, 24<<20)
		_, _ = rand.Read(b)
		return string(b)
	}
	id := func() string { return e.git("hash-object", "data.db") }
	has := func(id string) bool {
		_, err := os.Stat(filepath.Join(e.repo, ".git", "objects", id[:2], id[2:]))
		return err == nil
	}
	gitDir := filepath.Join(e.repo, ".git")
	e.write("mine.bin", big())
	mine := e.git("hash-object", "-w", "mine.bin") // 用户自己留下的无引用对象
	require.NoError(t, os.Remove(filepath.Join(e.repo, "mine.bin")))

	var ids []string
	for i := range 6 {
		e.write("data.db", big())
		if i == 1 {
			e.git("add", "data.db")
			e.git("commit", "-q", "-m", "data")
		}
		ids = append(ids, id())
		e.list()
	}
	e.rt.keepReplaced(t.Context(), e.repo, gitDir, "", "", time.Now())
	for _, id := range ids {
		assert.True(t, has(id), "刚换下来的先不动")
	}
	e.rt.keepReplaced(t.Context(), e.repo, gitDir, "", "", time.Now().Add(2*keepStaleAge))
	assert.Equal(t, []bool{false, true, false, false, false, true}, []bool{has(ids[0]), has(ids[1]), has(ids[2]), has(ids[3]), has(ids[4]), has(ids[5])})
	assert.True(t, has(mine))
	assert.NotContains(t, e.git("fsck", "--connectivity-only"), "missing")
	assert.False(t, strings.Contains(e.git("status", "--porcelain"), "oryn"))
}

// 没跟踪的大文件存过一次之后，改别的文件只多出改动的那点；几份接起来仍能原样放回。
func TestKeepPackSkipsUnchangedUntracked(t *testing.T) {
	origin := keepOrigin(t)
	a := newCodeEnv(t, origin)
	big := make([]byte, 1<<20)
	_, _ = rand.Read(big)
	a.write("new/blob.bin", string(big))
	a.commit("done.txt", "committed\n")
	var c keptCopy
	a.keep(&c, "workspace/repo")
	for _, s := range []string{"one\n", "two\n"} {
		a.write("a.txt", s)
		a.keep(&c, "workspace/repo")
		assert.Less(t, len(c.packs[len(c.packs)-1]), 10<<10)
	}
	b := newCodeEnv(t, origin)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, b.restore(&c, apigen.KeptRestoreModeAuto).State)
	assert.Equal(t, a.state(), b.state())
}
