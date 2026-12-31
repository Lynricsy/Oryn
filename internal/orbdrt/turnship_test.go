package orbdrt

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func newShipFixture(t *testing.T, files map[string]string) *undoFixture {
	f := newUndoFixture(t, files)
	setWorkdir(f.r, f.top)
	origin := filepath.Join(t.TempDir(), "origin.git")
	f.git("init", "-q", "--bare", origin)
	f.git("remote", "add", "origin", origin)
	f.git("push", "-q", "origin", "HEAD:main")
	return f
}

func shipGet[T any](f *undoFixture, h http.HandlerFunc, turn string) T {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/x?"+url.Values{"turn": {turn}, "base": {"main"}}.Encode(), nil)
	w := httptest.NewRecorder()
	h(w, req)
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())
	var out T
	require.NoError(f.t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func (f *undoFixture) ship(turn string) (apigen.GitTurnShipRepo, map[string]string) {
	f.t.Helper()
	res := shipGet[apigen.GitTurnShip](f, f.r.handleGitTurnShip, turn)
	require.Len(f.t, res.Repos, 1)
	m := map[string]string{}
	for _, x := range res.Repos[0].Files {
		m[x.Path] = string(x.State)
		if x.Earlier {
			m[x.Path] += " earlier"
		}
	}
	return res.Repos[0], m
}

func (f *undoFixture) shipped(turn string) apigen.GitTurnShippedRepo {
	f.t.Helper()
	res := shipGet[apigen.GitTurnShipped](f, f.r.handleGitTurnShipped, turn)
	require.Len(f.t, res.Repos, 1)
	return res.Repos[0]
}

// 交付前：只列这一轮的文件；这一轮之前就改着没提交的标出来，提交掉之后不再标；提交过、推送过的分得开。
func TestTurnShip(t *testing.T) {
	f := newShipFixture(t, map[string]string{"a": "1\n", "b": "1\n", "c": "1\n", "old": "x\ny\nz\n", "other": "1\n"})
	f.write("b", "主人改的\n")
	f.write("other", "和这一轮无关\n")
	f.write("fresh", "这一轮之前新建\n")
	f.turn("T1", func() {
		f.write("a", "2\n")
		f.write("b", "主人改的\nagent 改的\n")
		f.write("fresh", "又改\n")
		f.write("新 文件", "1\n")
		f.write("c", "2\n")
		f.git("commit", "-q", "-m", "c", "c")
		f.git("mv", "old", "renamed")
	})
	repo, files := f.ship("T1")
	assert.Equal(t, map[string]string{
		"a": "to_commit", "b": "to_commit earlier", "fresh": "to_commit earlier", "新 文件": "to_commit", "c": "to_push",
		"old": "to_commit", "renamed": "to_commit",
	}, files)
	assert.Equal(t, 1, repo.Ahead)
	assert.False(t, repo.Unsure)
	require.NotNil(t, repo.Base)
	assert.Equal(t, "main", repo.Base.Name)

	// 推到别的分支：不再是没推送的，但仍比基线多
	f.git("push", "-q", "origin", "HEAD:feature")
	repo, files = f.ship("T1")
	assert.Equal(t, []int{0, 1}, []int{repo.Ahead, repo.Beyond})
	assert.Equal(t, "pushed", files["c"])

	f.git("push", "-q", "origin", "HEAD:main")
	repo, files = f.ship("T1")
	assert.Equal(t, []int{0, 0}, []int{repo.Ahead, repo.Beyond})
	assert.Equal(t, "landed", files["c"])

	// 主人先把这一轮开始时的样子单独提交了：剩下的只是这一轮的
	now := f.read("b")
	f.write("b", "主人改的\n")
	f.git("commit", "-q", "-m", "b", "b")
	f.write("b", now)
	_, files = f.ship("T1")
	assert.Equal(t, "to_commit", files["b"])
	assert.Equal(t, "to_commit earlier", files["fresh"])
}

// 更早版本拍的快照没记起拍时的提交：说不准，不当成没有。
func TestTurnShipUnsure(t *testing.T) {
	f := newShipFixture(t, map[string]string{"a": "1\n"})
	f.write("a", "2\n")
	f.turn("T1", func() { f.write("a", "3\n") })
	idx, err := f.r.readSnapshotIndex(t.Context(), f.top)
	require.NoError(t, err)
	idx.turns[0].Base, idx.turns[0].Tip = "", ""
	require.NoError(t, f.r.writeSnapshotIndex(t.Context(), f.top, idx, ""))
	repo, files := f.ship("T1")
	assert.True(t, repo.Unsure)
	assert.Equal(t, map[string]string{"a": "to_commit"}, files)
	assert.False(t, f.shipped("T1").Known)
}

// 交付后：提交了哪些、剩下哪些、推上去没有；中途合并过就不说提交了哪些。
func TestTurnShipped(t *testing.T) {
	setup := func(t *testing.T) *undoFixture {
		f := newShipFixture(t, map[string]string{"a": "1\n", "b": "1\n"})
		f.turn("T1", func() { f.write("a", "2\n"); f.write("b", "2\n"); f.write("n", "1\n") })
		return f
	}
	t.Run("新开分支推送，多带一个、少带一个", func(t *testing.T) {
		f := setup(t)
		f.turn("T2", func() {
			f.git("checkout", "-q", "-b", "fix")
			f.write("extra", "1\n")
			f.git("add", "a", "n", "extra")
			f.git("commit", "-q", "-m", "x")
			f.git("push", "-q", "origin", "fix")
		})
		got := f.shipped("T2")
		assert.True(t, got.Known && got.Moved && got.Pushed)
		assert.Equal(t, []string{"a", "extra", "n"}, got.Committed)
		assert.Equal(t, []string{"b"}, got.Left)
	})
	t.Run("提交了没推", func(t *testing.T) {
		f := setup(t)
		f.turn("T2", func() { f.git("commit", "-q", "-am", "x") })
		got := f.shipped("T2")
		assert.True(t, got.Moved)
		assert.False(t, got.Pushed)
		assert.Equal(t, []string{"n"}, got.Left)
	})
	t.Run("用 omp 的提交工具提交", func(t *testing.T) {
		f := setup(t)
		f.turn("T2", func() {
			f.git("add", "a", "n")
			made := f.git("commit-tree", "-p", "HEAD", "-m", "x", f.git("write-tree"))
			f.git("update-ref", "-m", "commit", "HEAD", made)
		})
		assert.Equal(t, []string{"a", "n"}, f.shipped("T2").Committed)
	})
	t.Run("什么都没提交", func(t *testing.T) {
		f := setup(t)
		f.turn("T2", func() {})
		got := f.shipped("T2")
		assert.True(t, got.Known && got.Pushed)
		assert.False(t, got.Moved)
		assert.Equal(t, []string{"a", "b", "n"}, got.Left)
	})
	t.Run("变基后只列自己提交的文件", func(t *testing.T) {
		f := setup(t)
		other := filepath.Join(t.TempDir(), "other")
		f.git("clone", "-q", "-b", "main", f.git("remote", "get-url", "origin"), other)
		require.NoError(t, os.WriteFile(filepath.Join(other, "theirs"), []byte("1\n"), 0o644))
		gitIn(t, f.r.home, other, "add", "-A")
		gitIn(t, f.r.home, other, "commit", "-q", "-m", "theirs")
		gitIn(t, f.r.home, other, "push", "-q", "origin", "main")
		f.turn("T2", func() {
			f.git("add", "-A")
			f.git("commit", "-q", "-m", "x")
			f.git("fetch", "-q", "origin")
			f.git("rebase", "-q", "origin/main")
			f.git("push", "-q", "origin", "HEAD:main")
		})
		got := f.shipped("T2")
		assert.True(t, got.Known && got.Pushed)
		assert.Equal(t, []string{"a", "b", "n"}, got.Committed)
		assert.Empty(t, got.Left)
	})
}

// 直推基线：推到别的分支不算；被拒、合不上时说出冲突的文件；之后变基推上去了要认得出来。
func TestTurnShippedLanding(t *testing.T) {
	// 别人先往基线推了 theirs
	setup := func(t *testing.T, theirs string) *undoFixture {
		f := newShipFixture(t, map[string]string{"a": "1\n", "b": "1\n"})
		f.turn("T1", func() { f.write("a", "我的\n") })
		other := filepath.Join(t.TempDir(), "other")
		f.git("clone", "-q", "-b", "main", f.git("remote", "get-url", "origin"), other)
		require.NoError(t, os.WriteFile(filepath.Join(other, theirs), []byte("别人的\n"), 0o644))
		gitIn(t, f.r.home, other, "commit", "-q", "-am", "theirs")
		gitIn(t, f.r.home, other, "push", "-q", "origin", "main")
		return f
	}
	reject := func(f *undoFixture) {
		f.git("commit", "-q", "-am", "x")
		f.git("push", "-q", "origin", "HEAD:feature")
		_, err := gitTry(f.r.home, f.top, "push", "-q", "origin", "HEAD:main")
		require.Error(f.t, err)
		f.git("fetch", "-q", "origin")
	}
	t.Run("只推到了别的分支", func(t *testing.T) {
		f := setup(t, "b")
		f.turn("T2", func() { reject(f) })
		got := f.shipped("T2")
		assert.Equal(t, []bool{true, true, false}, []bool{got.Known, got.Pushed, got.Landed})
		assert.Nil(t, got.Conflicts)
		_, files := f.ship("T1")
		assert.Equal(t, map[string]string{"a": "pushed"}, files)
	})
	t.Run("有冲突，后来变基推上去了", func(t *testing.T) {
		f := setup(t, "a")
		f.turn("T2", func() { reject(f) })
		got := f.shipped("T2")
		assert.False(t, got.Landed)
		assert.Equal(t, []string{"a"}, got.Conflicts)

		_, err := gitTry(f.r.home, f.top, "rebase", "origin/main")
		require.Error(t, err)
		f.write("a", "两边都要\n")
		f.git("add", "a")
		f.git("-c", "core.editor=true", "rebase", "--continue")
		f.git("push", "-q", "origin", "HEAD:main")
		got = f.shipped("T2")
		assert.True(t, got.Landed)
		assert.Nil(t, got.Conflicts)

		// 之后又有没推的提交，和这次交付无关
		f.write("b", "后来的\n")
		f.git("commit", "-q", "-am", "later")
		got = f.shipped("T2")
		assert.True(t, got.Landed && got.Pushed)
		assert.Nil(t, got.Conflicts)
	})
	t.Run("这次的提交被丢掉，不当成推上去了", func(t *testing.T) {
		f := setup(t, "b")
		f.turn("T2", func() { f.git("commit", "-q", "-am", "x"); f.git("fetch", "-q", "origin") })
		f.git("reset", "-q", "--hard", "origin/main")
		got := f.shipped("T2")
		assert.False(t, got.Landed || got.Pushed)
	})
	t.Run("没推成，切到别人改过同一文件的基线，不当成推上去了", func(t *testing.T) {
		f := setup(t, "b")
		f.turn("T2", func() { reject(f) })
		// 同一个作者、同样的标题，只是另一次提交
		f.git("checkout", "-q", "--detach", "origin/main")
		f.write("a", "别人的\n")
		f.git("commit", "-q", "-am", "x", "--date=2026-01-03T00:00:00Z")
		f.git("push", "-q", "origin", "HEAD:main")
		got := f.shipped("T2")
		assert.False(t, got.Landed)
		assert.Nil(t, got.Conflicts)
	})
	t.Run("停在变基半路", func(t *testing.T) {
		f := setup(t, "a")
		f.turn("T2", func() {
			reject(f)
			_, err := gitTry(f.r.home, f.top, "rebase", "origin/main")
			require.Error(t, err)
		})
		got := f.shipped("T2")
		assert.False(t, got.Landed || got.Pushed)
		assert.Equal(t, []string{"a"}, got.Conflicts)
	})
}

// 索引没刷新过、留着上次拍摄的索引时：同大小、同修改时间但内容变了的文件，交付与撤回都不漏。
func TestTurnShipKeptIndex(t *testing.T) {
	f := newShipFixture(t, map[string]string{"same": "aaaa\n", "edit": "1\n", "rest": "1\n"})
	staleIndex(t, f.r, f.top)
	keepIndex(t, f.r, f.top)
	st, err := os.Stat(f.path("same"))
	require.NoError(t, err)
	f.turn("T1", func() {
		f.write("same", "bbbb\n")
		require.NoError(t, os.Chtimes(f.path("same"), st.ModTime(), st.ModTime()))
		f.write("edit", "2\n")
	})
	_, files := f.ship("T1")
	assert.Equal(t, map[string]string{"same": "to_commit", "edit": "to_commit"}, files)
	assert.Equal(t, map[string]string{"same": "modify ready", "edit": "modify ready"}, status(f.preview("T1")))
	f.undo("T1")
	assert.Equal(t, []string{"aaaa\n", "1\n"}, []string{f.read("same"), f.read("edit")})

	f.write("same", "bbbb\n")
	f.write("edit", "2\n")
	f.turn("T2", func() { f.git("commit", "-q", "-m", "x", "same") })
	got := f.shipped("T2")
	assert.Equal(t, []string{"same"}, got.Committed)
}
