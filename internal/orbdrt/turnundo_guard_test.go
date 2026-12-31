package orbdrt

import (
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

// 撤回没写成时只退自己写过的：主人恰好写出、删成同样的结果，也不能认成自己的。
func TestTurnUndoLeavesWhatItDidNotWrite(t *testing.T) {
	setup := func(t *testing.T) (*undoFixture, apigen.TurnUndoRequest) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "z-gone.txt": "g\n"})
		f.turn("t", func() {
			f.write("a.txt", "2\n")
			f.write("b-new.txt", "n\n")
			f.write("c-new.txt", "n\n")
			f.remove("z-gone.txt")
		})
		return f, undoAll(f.preview("t"), "t")
	}
	t.Run("主人先写出同样的文件", func(t *testing.T) {
		f, req := setup(t)
		hookUndo(t, func(step string) {
			if step == "commit z-gone.txt" {
				f.write("z-gone.txt", "g\n")
				f.chmod("z-gone.txt", 0o600)
			}
		})
		_, err := f.r.undoTurns(t.Context(), f.repos, req)
		assert.Equal(t, "turn_undo_changed", code(err))
		assert.Equal(t, os.FileMode(0o600), f.perm("z-gone.txt"))
		assert.Equal(t, "2\n", f.read("a.txt"))
		assert.Equal(t, "n\n", f.read("b-new.txt"))
		f.clean()
	})
	t.Run("主人先删掉了要删的", func(t *testing.T) {
		f, req := setup(t)
		hookUndo(t, func(step string) {
			if step == "commit b-new.txt" {
				f.remove("c-new.txt")
			}
		})
		_, err := f.r.undoTurns(t.Context(), f.repos, req)
		assert.Equal(t, "turn_undo_changed", code(err))
		assert.NoFileExists(t, f.path("c-new.txt"))
		assert.Equal(t, "n\n", f.read("b-new.txt"))
		f.clean()
	})
}

// 快照里多出来的文件不一定是新建的：可能早就在磁盘上，只是那时被忽略。
func TestTurnUndoKeepsFilesThatWereHidden(t *testing.T) {
	for name, act := range map[string]func(f *undoFixture){
		"改了 .gitignore": func(f *undoFixture) { f.write(".gitignore", "*.tmp\n") },
		"改了 info/exclude": func(f *undoFixture) {
			f.write(".gitignore", "*.tmp\n")
			f.write(".git/info/exclude", "")
		},
		"强行收进仓库": func(f *undoFixture) { f.git("add", "-f", "secret.env", "sub/secret.env") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"a.txt": "1\n", ".gitignore": "secret.env\n*.tmp\n"})
			if strings.Contains(name, "exclude") {
				f.write(".gitignore", "*.tmp\n")
				f.write(".git/info/exclude", "secret.env\n")
			}
			f.write("secret.env", "KEY=1\n")
			f.write("sub/secret.env", "KEY=2\n")
			f.turn("t", func() { act(f); f.write("a.txt", "2\n") })
			p := f.preview("t")
			assert.Equal(t, "delete blocked ignored", status(p)["secret.env"])
			assert.Equal(t, "delete blocked ignored", status(p)["sub/secret.env"])
			f.undo("t")
			assert.Equal(t, "1\n", f.read("a.txt"))
			assert.Equal(t, "KEY=1\n", f.read("secret.env"))
			assert.Equal(t, "KEY=2\n", f.read("sub/secret.env"))
		})
	}
	t.Run("真是新建的照常撤", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n", ".gitignore": "secret.env\n"})
		f.turn("t", func() { f.write(".gitignore", "secret.env\n*.tmp\n"); f.write("sub/new.txt", "n\n") })
		assert.Equal(t, "delete ready", status(f.preview("t"))["sub/new.txt"])
	})
}

// 放回去就被忽略的文件，git 看不见，之后也恢复不了：不放。仍被跟踪的不受影响。
func TestTurnUndoDoesNotCreateIgnored(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "tracked.log": "t\n"})
	f.write("x.log", "x\n")
	f.turn("t", func() { f.write("a.txt", "2\n"); f.remove("x.log"); f.remove("tracked.log") })
	f.write(".git/info/exclude", "*.log\n")
	assert.Equal(t, map[string]string{"a.txt": "modify ready", "x.log": "create blocked ignored", "tracked.log": "create ready"}, status(f.preview("t")))
	f.undo("t")
	assert.NoFileExists(t, f.path("x.log"))
	assert.Equal(t, "t\n", f.read("tracked.log"))
}

// 分两轮的一删一增内容相同：分开撤的两件事，恢复时看上去是一次改名，不能做两遍。
func TestTurnUndoRestoresWhatLooksLikeARename(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"b.txt": lines(nil)})
	f.turn("one", func() { f.remove("b.txt") })
	f.turn("two", func() { f.write("a.txt", lines(nil)) })
	rec := f.undo("one", "two")
	assert.Equal(t, lines(nil), f.read("b.txt"))
	res := f.restore(rec.ID)
	assert.Empty(t, res.Kept)
	assert.NoFileExists(t, f.path("b.txt"))
	assert.Equal(t, lines(nil), f.read("a.txt"))
}

// 目录里后来又建了一个仓库：外层还跟踪着其中的文件，也不替它改。
func TestTurnUndoLeavesNestedRepo(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "d/e/f.txt": "1\n"})
	f.turn("t", func() { f.write("a.txt", "2\n"); f.write("d/e/f.txt", "2\n") })
	gitIn(t, f.r.home, f.path("d"), "init", "-q")
	assert.Equal(t, map[string]string{"a.txt": "modify ready", "d/e/f.txt": "modify blocked submodule"}, status(f.preview("t")))
	f.undo("t")
	assert.Equal(t, "2\n", f.read("d/e/f.txt"))
}

// 原来的位置换成了另一份仓库：内容碰巧一样也不照旧记录写。
func TestTurnUndoReplacedRepo(t *testing.T) {
	swap := func(t *testing.T, f *undoFixture) {
		clone := filepath.Join(f.r.home, "clone")
		gitIn(t, f.r.home, f.r.home, "clone", "-q", f.top, clone)
		require.NoError(t, os.RemoveAll(f.top))
		require.NoError(t, os.Rename(clone, f.top))
	}
	setup := func(t *testing.T) *undoFixture {
		f := newUndoFixture(t, map[string]string{"x.txt": "x\n"})
		f.turn("t", func() { f.git("rm", "-q", "x.txt"); f.git("commit", "-qm", "drop") })
		return f
	}
	t.Run("中断之后", func(t *testing.T) {
		f := setup(t)
		req := undoAll(f.preview("t"), "t")
		hookUndo(t, func(step string) {
			if step == "record" {
				panic("killed")
			}
		})
		assert.Panics(t, func() { _, _ = f.r.undoTurns(t.Context(), f.repos, req) })
		testHookTurnUndo = nil
		swap(t, f)
		f.git("checkout", "-q", "HEAD~1")
		require.NoError(t, os.RemoveAll(f.r.tmpDir()))
		require.NoError(t, f.r.finishTurnUndo(t.Context()))
		assert.Equal(t, "x\n", f.read("x.txt"))
		f.clean()
	})
	t.Run("恢复时", func(t *testing.T) {
		f := setup(t)
		rec := f.undo("t")
		swap(t, f)
		f.git("checkout", "-q", "HEAD~1")
		res := f.restore(rec.ID)
		assert.Zero(t, res.Restored)
		assert.Equal(t, []apigen.TurnUndoSelection{{Paths: []string{"x.txt"}}}, res.Kept)
		assert.Equal(t, "x\n", f.read("x.txt"))
	})
}

// 每一轮都没超过上限、合起来超过的：能撤就一定能恢复，中途失败也能退回。
func TestTurnUndoManyFilesTogether(t *testing.T) {
	defer func(n int) { maxSnapshotFiles = n }(maxSnapshotFiles)
	maxSnapshotFiles = 10
	files := map[string]string{}
	for i := range 16 {
		files[fmt.Sprintf("f%02d.txt", i)] = "1\n"
	}
	f := newUndoFixture(t, files)
	for n, turn := range []string{"one", "two"} {
		f.turn(turn, func() {
			for i := range 8 {
				f.write(fmt.Sprintf("f%02d.txt", n*8+i), "2\n")
			}
		})
		f.git("commit", "-qam", turn)
	}
	before := f.disk()
	req := undoAll(f.preview("one", "two"), "one", "two")
	hookUndo(t, func(step string) {
		if step == "commit f15.txt" {
			f.write("f15.txt", "2\n")
			testHookTurnUndo = nil
		}
	})
	_, err := f.r.undoTurns(t.Context(), f.repos, req)
	assert.Equal(t, "turn_undo_changed", code(err))
	assert.Equal(t, before, f.disk())

	rec, err := f.r.undoTurns(t.Context(), f.repos, req)
	require.NoError(t, err)
	assert.Equal(t, 16, f.restore(rec.ID).Restored)
	assert.Equal(t, before, f.disk())
}

// 权限跟着内容走：改过几次名、名字又给了别的文件的，不沿用那个不相干文件的权限。
func TestTurnUndoPermissionsFollowContent(t *testing.T) {
	t.Run("名字被别的文件用了", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": lines(nil)})
		f.chmod("a.txt", 0o600)
		move := func(a, b string) func() {
			return func() { require.NoError(t, os.Rename(f.path(a), f.path(b))) }
		}
		f.turn("one", move("a.txt", "b.txt"))
		f.turn("two", move("b.txt", "c.txt"))
		f.turn("three", func() { f.write("b.txt", "unrelated\n") })
		f.undo("one", "two", "three")
		assert.Equal(t, lines(nil), f.read("a.txt"))
		assert.Equal(t, os.FileMode(0o600), f.perm("a.txt"))
		assert.NoFileExists(t, f.path("b.txt"))
	})
	t.Run("恢复成撤回之前的权限", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"run.sh": "1\n", "seen.sh": "1\n"})
		f.turn("t", func() { f.chmod("run.sh", 0o740); f.chmod("seen.sh", 0o740) })
		rec := f.undo("t")
		assert.Equal(t, os.FileMode(0o640), f.perm("run.sh"))
		f.chmod("seen.sh", 0o600) // 撤回之后主人收紧了，恢复不能再放开
		f.restore(rec.ID)
		assert.Equal(t, os.FileMode(0o740), f.perm("run.sh"))
		assert.Equal(t, os.FileMode(0o700), f.perm("seen.sh"))
	})
	t.Run("私密目录空了也留着", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
		f.turn("t", func() { f.write("priv/x.txt", "x\n"); f.chmod("priv", 0o700) })
		rec := f.undo("t")
		assert.NoFileExists(t, f.path("priv/x.txt"))
		f.restore(rec.ID)
		assert.Equal(t, os.FileMode(0o700), f.perm("priv"))
	})
}

// 名字不是 UTF-8 的文件过了 JSON 会变成另一个名字：不撤，更不能撤到那个名字的文件上。
func TestTurnUndoNamesOutsideUTF8(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	f.turn("t", func() {
		if os.WriteFile(f.path("n\xff"), []byte("1\n"), 0o644) != nil {
			t.Skip("文件系统不收这样的名字")
		}
		f.write("n\ufffd", "2\n")
	})
	p := f.preview("t")
	assert.Equal(t, "delete blocked path", status(p)["n\xff"])
	f.undo("t")
	assert.FileExists(t, f.path("n\xff"))
	assert.NoFileExists(t, f.path("n\ufffd"))
}

// 检出会换样子的文件，撤回后就换不回原样：不撤。
func TestTurnUndoCheckoutWouldChangeIt(t *testing.T) {
	f := newUndoFixture(t, map[string]string{".gitattributes": "*.txt text eol=crlf\n", "b.md": "1\n"})
	f.write("a.txt", "1\n")
	f.turn("t", func() { f.write("a.txt", "2\n"); f.write("b.md", "2\n") })
	assert.Equal(t, map[string]string{"a.txt": "modify blocked content", "b.md": "modify ready"}, status(f.preview("t")))
	f.undo("t")
	assert.Equal(t, "2\n", f.read("a.txt"))
}

// 一个仓库全部恢复之后就不再留着它的两棵树，别的仓库还有没恢复的也一样。
func TestTurnUndoDropsRestoredTrees(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	lib := filepath.Join(f.r.home, "lib")
	gitIn(t, f.r.home, f.r.home, "init", "-q", "-b", "main", lib)
	writeFile(t, filepath.Join(lib, "l.txt"), "1\n")
	gitIn(t, f.r.home, lib, "add", ".")
	gitIn(t, f.r.home, lib, "commit", "-qm", "base")
	f.repos = append(f.repos, turnRepo{mount: "lib", top: lib})
	f.turn("t", func() { f.write("a.txt", "2\n"); writeFile(t, filepath.Join(lib, "l.txt"), "2\n") })
	rec := f.undo("t")
	writeFile(t, filepath.Join(lib, "l.txt"), "human\n")
	require.Equal(t, 1, f.restore(rec.ID).Restored)
	assert.Empty(t, f.git("for-each-ref", "refs/oryn/undos"))
	assert.NotEmpty(t, gitIn(t, f.r.home, lib, "for-each-ref", "refs/oryn/undos"))
	writeFile(t, filepath.Join(lib, "l.txt"), "1\n")
	assert.Equal(t, 1, f.restore(rec.ID).Restored)
	assert.Empty(t, gitIn(t, f.r.home, lib, "for-each-ref", "refs/oryn/undos"))
}

// 上传得久、整轮都落在它中间的，也要算作这一轮里主人存过。
func TestTurnSpansLongSave(t *testing.T) {
	var s turnSpans
	done := s.saving("/r/big")
	s.begin("t")
	assert.Equal(t, []string{"/r/big"}, s.end("t").saved)
	done()
	s.begin("t")
	assert.Empty(t, s.end("t").saved)
}

// 主人在拍完起点、还没确认的空当里存的文件，也算这一轮里存过。
func TestTurnUndoNotesSaveBeforeConfirm(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)
	startAgent(t, cp, thread1, nil)
	writeFile(t, rt.segmentPath(thread1, "t"), "k")
	call := func(method, phase string) {
		t.Helper()
		_, err := rt.snapshotCall(t.Context(), method, fmt.Appendf(nil, `{"threadId":%q,"turn":"t","phase":%q,"token":"k","segment":"k"}`, thread1, phase))
		require.NoError(t, err)
	}
	call("snapshot.capture", "start")
	done := rt.turns.saving(filepath.Join(f.repo, "mine.txt"))
	writeFile(t, filepath.Join(f.repo, "mine.txt"), "x\n")
	done()
	call("snapshot.confirm", "start")
	call("snapshot.capture", "end")
	call("snapshot.confirm", "end")
	p, _, err := rt.previewUndo(t.Context(), []turnRepo{{top: f.repo}}, []string{"t"})
	require.NoError(t, err)
	require.Len(t, p.Repos[0].Items, 1)
	assert.True(t, p.Repos[0].Items[0].Saved)
}

// killUndo 让撤回在 step 那一步被杀，然后收拾（as 在两者之间，相当于进程停着的时候）。
func killUndo(t *testing.T, f *undoFixture, turn, step string, as func()) apigen.TurnUndoInterrupted {
	t.Helper()
	req := undoAll(f.preview(turn), turn)
	hookUndo(t, func(s string) {
		if s == step {
			panic("killed")
		}
	})
	assert.Panics(t, func() { _, _ = f.r.undoTurns(t.Context(), f.repos, req) }, "没有走到 %s", step)
	testHookTurnUndo = nil
	as()
	require.NoError(t, os.RemoveAll(f.r.tmpDir()))
	require.NoError(t, f.r.finishTurnUndo(t.Context()))
	f.clean()
	st, err := f.r.readUndoState()
	require.NoError(t, err)
	return *st.Interrupted
}

// 被杀之后、重启之前主人写的、改过权限的，都不是撤回写的那一份。
func TestTurnUndoKilledThenTouched(t *testing.T) {
	t.Run("还没写就被杀，主人自己写了同样的", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"x.txt": "x\n"})
		f.turn("t", func() { f.remove("x.txt") })
		in := killUndo(t, f, "t", "link x.txt", func() { f.write("x.txt", "x\n") })
		assert.Equal(t, "x\n", f.read("x.txt"))
		assert.Equal(t, []apigen.TurnUndoSelection{{Paths: []string{"x.txt"}}}, in.Left)
	})
	t.Run("写成之后主人收紧了权限", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
		f.turn("t", func() { f.write("a.txt", "2\n") })
		in := killUndo(t, f, "t", "record", func() { f.chmod("a.txt", 0o600) })
		assert.Equal(t, os.FileMode(0o600), f.perm("a.txt"))
		assert.Equal(t, []apigen.TurnUndoSelection{{Paths: []string{"a.txt"}}}, in.Left)
	})
}

// 规则后来又变了、或规则本身不在快照里时，本来就在磁盘上的文件同样不删。
func TestTurnUndoKeepsFilesHiddenByOtherRules(t *testing.T) {
	check := func(t *testing.T, f *undoFixture) {
		t.Helper()
		assert.Equal(t, "delete blocked ignored", status(f.preview("t"))["secret.env"])
		f.undo("t")
		assert.Equal(t, "KEY=1\n", f.read("secret.env"))
		assert.NoFileExists(t, f.path("new.txt"), "真是新建的照常撤")
	}
	t.Run("规则在这一轮之后才改", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
		f.write(".git/info/exclude", "secret.env\n")
		f.turn("t", func() { f.write("secret.env", "KEY=1\n"); f.git("add", "-f", "secret.env") })
		f.write(".git/info/exclude", "")
		assert.Equal(t, "delete blocked ignored", status(f.preview("t"))["secret.env"], "说不清当时的规则就不删")
	})
	t.Run("不进快照的 .gitignore", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
		f.write(".gitignore", ".gitignore\nsecret.env\n")
		f.write("secret.env", "KEY=1\n")
		time.Sleep(100 * time.Millisecond)
		f.turn("t", func() { f.write(".gitignore", ".gitignore\n"); f.write("new.txt", "n\n") })
		f.write("secret.env", "KEY=1\n") // 之后又动过，靠创建时间认
		if existed := existedBefore(f.path("secret.env"), lstat(t, f.path("secret.env")), time.Now().UnixNano()+int64(time.Hour)); !existed {
			t.Skip("文件系统不记时间")
		}
		check(t, f)
	})
	t.Run("仓库外的忽略文件", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
		rules := filepath.Join(f.r.home, "ignore")
		writeFile(t, rules, "secret.env\n")
		f.git("config", "core.excludesFile", rules)
		f.turn("t", func() { f.write("secret.env", "KEY=1\n"); writeFile(t, rules, "") })
		assert.Equal(t, "delete blocked ignored", status(f.preview("t"))["secret.env"])
	})
}

func lstat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	st, err := os.Lstat(p)
	require.NoError(t, err)
	return st
}

// 目录要换回同名文件，但那个目录是线程的工作目录、或设了特别权限：预览时就说撤不了，不去掉它。
func TestTurnUndoKeepsProtectedDirInTheWay(t *testing.T) {
	for name, protect := range map[string]func(f *undoFixture){
		"工作目录": func(f *undoFixture) {
			f.r.threads = map[string]*thread{"x": {sup: &supervisor{spec: startSpec{cwd: f.path("app/sub")}}}}
		},
		"私密目录": func(f *undoFixture) { f.chmod("app/sub", 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"app": "file\n", "b.txt": "1\n"})
			f.turn("t", func() { f.remove("app"); f.write("app/sub/x.txt", "x\n"); f.write("b.txt", "2\n") })
			protect(f)
			for _, it := range f.preview("t").Repos[0].Items {
				if it.File.Path != "b.txt" {
					assert.Equal(t, apigen.TurnUndoBlocked, it.Status)
				}
			}
			f.undo("t")
			assert.Equal(t, "1\n", f.read("b.txt"))
			assert.Equal(t, "x\n", f.read("app/sub/x.txt"))
		})
	}
}

// 同一仓库的几份工作树共用引用：原来的位置换成了另一份，也不照旧记录写。
func TestTurnUndoReplacedWorktree(t *testing.T) {
	setup := func(t *testing.T) (f *undoFixture, swap func()) {
		f = newUndoFixture(t, map[string]string{"x.txt": "x\n"})
		wt, main := filepath.Join(f.r.home, "wt"), f.top
		f.git("worktree", "add", "-q", "--detach", wt)
		f.top, f.repos = wt, []turnRepo{{top: wt}}
		f.turn("t", func() { f.remove("x.txt") })
		return f, func() {
			gitIn(t, f.r.home, main, "worktree", "move", wt, wt+"-moved")
			gitIn(t, f.r.home, main, "worktree", "add", "-q", "--detach", wt)
		}
	}
	kept := []apigen.TurnUndoSelection{{Paths: []string{"x.txt"}}}
	t.Run("中断之后", func(t *testing.T) {
		f, swap := setup(t)
		in := killUndo(t, f, "t", "record", swap)
		assert.Equal(t, "x\n", f.read("x.txt"))
		assert.Equal(t, kept, in.Left, "没能退回的要告诉主人")
	})
	t.Run("恢复时", func(t *testing.T) {
		f, swap := setup(t)
		rec := f.undo("t")
		swap()
		res := f.restore(rec.ID)
		assert.Zero(t, res.Restored)
		assert.Equal(t, kept, res.Kept)
		assert.Equal(t, "x\n", f.read("x.txt"))
	})
}

// 放回来的文件因为一起放回来的 .gitignore 又看不见了，也能一次恢复。
func TestTurnUndoRestoresIgnoredAgain(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	f.write(".gitignore", "x.log\n")
	f.write("x.log", "x\n")
	f.git("add", "-f", ".gitignore", "x.log")
	f.git("commit", "-qm", "log")
	f.turn("t", func() { f.git("rm", "-q", "x.log"); f.write(".gitignore", "") })
	rec := f.undo("t")
	require.Equal(t, "x\n", f.read("x.log"))
	res := f.restore(rec.ID)
	assert.Empty(t, res.Kept)
	assert.NoFileExists(t, f.path("x.log"))
	assert.Empty(t, f.read(".gitignore"))
}

// 撤回之后有个目录换成了链接：那里面的留着，别的照常恢复。
func TestTurnUndoRestoresAroundLink(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"b.txt": "1\n", "d/x.txt": "1\n"})
	f.turn("t", func() { f.write("b.txt", "2\n"); f.write("d/x.txt", "2\n") })
	rec := f.undo("t")
	other := filepath.Join(f.r.home, "other")
	writeFile(t, filepath.Join(other, "x.txt"), "1\n")
	require.NoError(t, os.RemoveAll(f.path("d")))
	require.NoError(t, os.Symlink(other, f.path("d")))
	res := f.restore(rec.ID)
	assert.Equal(t, 1, res.Restored)
	assert.Equal(t, "2\n", f.read("b.txt"))
	assert.Equal(t, []apigen.TurnUndoSelection{{Paths: []string{"d/x.txt"}}}, res.Kept)
	b, err := os.ReadFile(filepath.Join(other, "x.txt"))
	require.NoError(t, err)
	assert.Equal(t, "1\n", string(b), "不写到仓库外面")
}

// 只恢复了一部分之后再恢复，不把看着像改名的两件事牵在一起。
func TestTurnUndoRestoreInTwoSteps(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"old.txt": lines(nil)})
	f.turn("one", func() { f.remove("old.txt") })
	f.turn("two", func() { f.write("new.txt", lines(nil)) })
	rec := f.undo("one", "two")
	f.write("old.txt", "human\n") // 恢复时冲突：只有 new.txt 能恢复
	res := f.restore(rec.ID)
	assert.Equal(t, 1, res.Restored)
	assert.Equal(t, []apigen.TurnUndoSelection{{Paths: []string{"old.txt"}}}, res.Kept)
	assert.Equal(t, "human\n", f.read("old.txt"))
	f.write("old.txt", lines(nil))
	assert.Equal(t, 1, f.restore(rec.ID).Restored)
	assert.NoFileExists(t, f.path("old.txt"))
	assert.Equal(t, lines(nil), f.read("new.txt"))
}

// 仓库一时看不了时留着日志，不当成已经换掉。
func TestTurnUndoKeepsJournalWhenRepoUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受目录权限限制")
	}
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	box := filepath.Join(f.r.home, "box")
	require.NoError(t, os.Mkdir(box, 0o755))
	require.NoError(t, os.Rename(f.top, filepath.Join(box, "repo")))
	f.top = filepath.Join(box, "repo")
	f.repos = []turnRepo{{top: f.top}}
	f.turn("t", func() { f.write("a.txt", "2\n") })
	req := undoAll(f.preview("t"), "t")
	hookUndo(t, func(s string) {
		if s == "record" {
			panic("killed")
		}
	})
	assert.Panics(t, func() { _, _ = f.r.undoTurns(t.Context(), f.repos, req) })
	testHookTurnUndo = nil
	require.NoError(t, os.Chmod(box, 0))
	t.Cleanup(func() { _ = os.Chmod(box, 0o755) })
	require.Error(t, f.r.finishTurnUndo(t.Context()))
	require.NoError(t, os.Chmod(box, 0o755))
	require.NoError(t, f.r.finishTurnUndo(t.Context()))
	assert.Equal(t, "2\n", f.read("a.txt"))
	f.clean()
}

// 撤回记录跟着家目录走：换环境或保存后释放再恢复，仍能恢复、仍能告诉 agent。
func TestTurnUndoStateIsArchived(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	rel, err := filepath.Rel(f.r.home, f.r.undoStatePath())
	require.NoError(t, err)
	for _, skip := range f.r.wsManaged() {
		assert.False(t, within(filepath.Join("/", rel), filepath.Join("/", skip)), "归档不收 %s", skip)
	}
}
