package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// undoFixture 是一个主仓库（需要时加关联仓库），按线上的做法拍每一轮的首尾。
type undoFixture struct {
	t     *testing.T
	r     *Runtime
	top   string
	repos []turnRepo
}

func newUndoFixture(t *testing.T, files map[string]string) *undoFixture {
	t.Helper()
	r, top := newTurnRepo(t)
	r.log = slog.New(slog.DiscardHandler)
	f := &undoFixture{t: t, r: r, top: top, repos: []turnRepo{{top: top}}}
	for p, s := range files {
		f.write(p, s)
	}
	f.git("add", "-A")
	f.git("commit", "-q", "--allow-empty", "-m", "base")
	return f
}

func (f *undoFixture) git(args ...string) string {
	f.t.Helper()
	return gitIn(f.t, f.r.home, f.top, args...)
}
func (f *undoFixture) path(p string) string { return filepath.Join(f.top, filepath.FromSlash(p)) }
func (f *undoFixture) write(p, s string)    { f.t.Helper(); writeFile(f.t, f.path(p), s) }
func (f *undoFixture) remove(p string)      { f.t.Helper(); require.NoError(f.t, os.RemoveAll(f.path(p))) }
func (f *undoFixture) link(target, p string) {
	f.t.Helper()
	require.NoError(f.t, os.Symlink(target, f.path(p)))
}

func (f *undoFixture) chmod(p string, m fs.FileMode) {
	f.t.Helper()
	require.NoError(f.t, os.Chmod(f.path(p), m))
}

func (f *undoFixture) perm(p string) fs.FileMode {
	f.t.Helper()
	st, err := os.Lstat(f.path(p))
	require.NoError(f.t, err)
	return st.Mode().Perm()
}

// read 是文件内容；不在时为 "<none>"。
func (f *undoFixture) read(p string) string {
	f.t.Helper()
	b, err := os.ReadFile(f.path(p))
	if errors.Is(err, fs.ErrNotExist) {
		return "<none>"
	}
	require.NoError(f.t, err)
	return string(b)
}

// disk 是整个工作区（不含 .git）的样子：路径、类型、权限与内容。
func (f *undoFixture) disk() map[string]string {
	f.t.Helper()
	m := map[string]string{}
	require.NoError(f.t, filepath.WalkDir(f.top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(f.top, p)
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() {
			m[rel+"/"] = ""
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(p)
			m[rel] = "-> " + to
			return err
		}
		b, err := os.ReadFile(p)
		m[rel] = st.Mode().String() + " " + string(b)
		return err
	}))
	return m
}

func (f *undoFixture) shoot(turn, phase string, others turnOthers) {
	f.t.Helper()
	file := filepath.Join(f.r.home, ".oryn", "threads", thread1, "turn-segments", turn)
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal(err)
	}
	note := turnNote{thread: thread1, others: others, segment: string(b)}
	if phase != "end" {
		note.previous, note.segment = note.segment, fmt.Sprint(time.Now().UnixNano())
		writeFile(f.t, file, note.segment)
	}
	for _, repo := range f.repos {
		tree, reason := f.r.captureTree(f.t.Context(), repo.top)
		require.Empty(f.t, reason)
		head, err := f.r.headMark(f.t.Context(), repo.top)
		require.NoError(f.t, err)
		note.head = head
		require.NoError(f.t, f.r.saveSnapshot(f.t.Context(), repo.top, turn, phase, tree, "", note))
	}
}

func (f *undoFixture) turn(id string, act func()) {
	f.t.Helper()
	f.shoot(id, "start", turnOthers{})
	act()
	f.shoot(id, "end", turnOthers{})
}

func (f *undoFixture) preview(turns ...string) apigen.TurnUndoPreview {
	f.t.Helper()
	p, _, err := f.r.previewUndo(f.t.Context(), f.repos, turns)
	require.NoError(f.t, err)
	return p
}

// status 是预览里各项的状态，如 "modify ready"、"delete blocked ignored"；合并过的带 "+"。
func status(p apigen.TurnUndoPreview) map[string]string {
	m := map[string]string{}
	for _, repo := range p.Repos {
		for _, it := range repo.Items {
			s := string(it.File.Action) + " " + string(it.Status)
			if it.Reason != nil {
				s += " " + string(*it.Reason)
			}
			if it.Merged {
				s += "+"
			}
			name := it.File.Path
			if repo.Mount != nil {
				name = *repo.Mount + ":" + name
			}
			m[name] = s
		}
	}
	return m
}

func undoAll(p apigen.TurnUndoPreview, turns ...string) apigen.TurnUndoRequest {
	req := apigen.TurnUndoRequest{Turns: turns, Token: p.Token}
	for _, repo := range p.Repos {
		sel := apigen.TurnUndoSelection{Mount: repo.Mount}
		for _, it := range repo.Items {
			if it.Status == apigen.TurnUndoReady {
				sel.Paths = append(sel.Paths, it.File.Path)
			}
		}
		req.Select = append(req.Select, sel)
	}
	return req
}

// undo 撤回能撤的全部文件。
func (f *undoFixture) undo(turns ...string) apigen.TurnUndoRecord {
	f.t.Helper()
	rec, err := f.r.undoTurns(f.t.Context(), f.repos, undoAll(f.preview(turns...), turns...))
	require.NoError(f.t, err)
	f.clean()
	return rec
}

func (f *undoFixture) restore(id string) apigen.TurnUndoRestoreResult {
	f.t.Helper()
	res, err := f.r.restoreUndo(f.t.Context(), f.repos, id)
	require.NoError(f.t, err)
	f.clean()
	return res
}

// clean 确认没有留下临时文件、暂存目录或没做完的日志。
func (f *undoFixture) clean() {
	f.t.Helper()
	for p := range f.disk() {
		require.NotContains(f.t, p, undoTemp)
	}
	left, _ := os.ReadDir(f.r.tmpDir())
	for _, e := range left { // 留着给下一次拍摄用的索引不算
		require.True(f.t, strings.HasPrefix(e.Name(), turnIndexPrefix), e.Name())
	}
	st, err := f.r.readUndoState()
	require.NoError(f.t, err)
	require.Nil(f.t, st.Job)
}

func code(err error) string {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.code
	}
	return fmt.Sprint(err)
}

// lines 是二十行的文件，edit 换掉其中几行。
func lines(edit map[int]string) string {
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		s := edit[i]
		if s == "" {
			s = fmt.Sprintf("line %d", i)
		}
		b.WriteString(s + "\n")
	}
	return b.String()
}

func TestTurnUndoMiddleTurn(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": lines(nil), "gone.txt": "bye\n", "keep.txt": "k\n", "sub/other.txt": "o\n"})
	f.write("loose.txt", "mine\n")
	f.turn("t1", func() {
		f.write("a.txt", lines(map[int]string{3: "TURN1"}))
		f.write("sub/new/n.txt", "new\n")
		f.remove("gone.txt")
		f.write("loose.txt", "mine\nagent\n")
	})
	f.write("a.txt", lines(map[int]string{3: "TURN1", 10: "HUMAN"}))
	f.turn("t2", func() {
		f.write("a.txt", lines(map[int]string{3: "TURN1", 10: "HUMAN", 17: "TURN2"}))
		f.write("later.txt", "2\n")
	})
	f.git("add", "keep.txt", "a.txt")
	f.write("staged.txt", "s\n")
	f.git("add", "staged.txt")
	index, err := os.ReadFile(f.path(".git/index"))
	require.NoError(t, err)
	head := f.git("rev-parse", "HEAD")
	before := f.disk()

	p := f.preview("t1")
	assert.Equal(t, map[string]string{
		"a.txt": "modify ready+", "sub/new/n.txt": "delete ready", "gone.txt": "create ready", "loose.txt": "modify ready",
	}, status(p))
	assert.Equal(t, before, f.disk(), "预览不改工作区")
	rec := f.undo("t1")

	assert.Equal(t, lines(map[int]string{10: "HUMAN", 17: "TURN2"}), f.read("a.txt"), "后面一轮与两轮之间的手改都保住")
	assert.Equal(t, "2\n", f.read("later.txt"))
	assert.Equal(t, "bye\n", f.read("gone.txt"))
	assert.Equal(t, "mine\n", f.read("loose.txt"), "未跟踪文件里 agent 的部分退回")
	assert.NoDirExists(t, f.path("sub/new"), "因此空了的目录一并清掉")
	assert.Equal(t, "o\n", f.read("sub/other.txt"))
	now, err := os.ReadFile(f.path(".git/index"))
	require.NoError(t, err)
	assert.Equal(t, index, now, "暂存区逐字节不变")
	assert.Equal(t, head, f.git("rev-parse", "HEAD"))
	assert.Equal(t, map[string]string{
		"a.txt": "modify done", "sub/new/n.txt": "delete done", "gone.txt": "create done", "loose.txt": "modify done",
	}, status(f.preview("t1")))

	// 恢复：回到撤回之前，撤回之后的新改动保住
	f.write("later.txt", "after undo\n")
	f.write("a.txt", lines(map[int]string{7: "AFTER", 10: "HUMAN", 17: "TURN2"}))
	assert.Equal(t, apigen.TurnUndoRestoreResult{Restored: 4, Kept: []apigen.TurnUndoSelection{}}, f.restore(rec.ID))
	assert.Equal(t, lines(map[int]string{3: "TURN1", 7: "AFTER", 10: "HUMAN", 17: "TURN2"}), f.read("a.txt"))
	assert.Equal(t, "new\n", f.read("sub/new/n.txt"))
	assert.Equal(t, "<none>", f.read("gone.txt"))
	assert.Equal(t, "mine\nagent\n", f.read("loose.txt"))
	assert.Equal(t, "after undo\n", f.read("later.txt"))
	assert.Empty(t, f.git("for-each-ref", "refs/oryn/undos"), "全部恢复后不再占着内容")
	_, err = f.r.restoreUndo(t.Context(), f.repos, rec.ID)
	assert.Equal(t, "not_found", code(err))
}

func TestTurnUndoConflicts(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": lines(nil), "near.txt": lines(nil), "b.bin": "\x00\x01\x02", "c.txt": "c\n", "d.txt": "d\n", "moved.txt": lines(nil)})
	f.turn("t", func() {
		f.write("a.txt", lines(map[int]string{5: "AGENT"}))
		f.write("near.txt", lines(map[int]string{5: "AGENT"}))
		f.write("b.bin", "\x00\x01\x03")
		f.write("c.txt", "c2\n")
		f.write("d.txt", "d2\n")
		f.write("e.txt", "new\n")
		f.write("moved.txt", lines(map[int]string{5: "AGENT"}))
	})
	f.write("a.txt", lines(map[int]string{5: "HUMAN"}))                // 同一行
	f.write("near.txt", lines(map[int]string{5: "AGENT", 6: "HUMAN"})) // 紧邻的行
	f.write("b.bin", "\x00\x09\x09")
	f.remove("d.txt")
	f.write("e.txt", "new\nmore\n")
	require.NoError(t, os.Rename(f.path("moved.txt"), f.path("elsewhere.txt"))) // 之后被改了名：不去猜
	before := f.disk()
	assert.Equal(t, map[string]string{
		"a.txt": "modify conflict", "near.txt": "modify conflict", "b.bin": "modify conflict", "c.txt": "modify ready",
		"d.txt": "modify conflict", "e.txt": "delete conflict", "moved.txt": "modify conflict",
	}, status(f.preview("t")))

	// 点名撤冲突的文件：没有强制覆盖
	p := f.preview("t")
	_, err := f.r.undoTurns(t.Context(), f.repos, apigen.TurnUndoRequest{Turns: []string{"t"}, Token: p.Token, Select: []apigen.TurnUndoSelection{{Paths: []string{"c.txt", "a.txt"}}}})
	assert.Equal(t, "invalid_request", code(err))
	assert.Equal(t, before, f.disk())

	f.undo("t")
	before["c.txt"] = strings.Replace(before["c.txt"], "c2", "c", 1)
	assert.Equal(t, before, f.disk(), "冲突的文件一个字节也没动")
}

func TestTurnUndoKinds(t *testing.T) {
	bin := make([]byte, 256)
	for i := range bin {
		bin[i] = byte(i)
	}
	f := newUndoFixture(t, nil)
	f.write("img.bin", string(bin))
	f.write("run.sh", "#!/bin/sh\n")
	f.chmod("run.sh", 0o755)
	f.write("plain.sh", "x\n")
	f.link("run.sh", "ln")
	f.write("secret.txt", "s\n")
	f.chmod("secret.txt", 0o600)
	f.write("gone600.txt", "s\n")
	f.chmod("gone600.txt", 0o600)
	f.write("late.bin", strings.Repeat("a", 9000)+"\x00\n1\n2\n3\n4\n5\n6\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "kinds")
	odd := "中文 名\t\"引号\\ \n字.txt"
	f.turn("t", func() {
		f.write("img.bin", "\x00zzz")
		f.chmod("run.sh", 0o644)
		f.chmod("plain.sh", 0o755)
		f.remove("ln")
		f.link("plain.sh", "ln")
		f.write("secret.txt", "s2\n")
		f.remove("gone600.txt")
		f.write(odd, "u\n")
		f.write("late.bin", strings.Repeat("a", 9000)+"\x00\nA\n2\n3\n4\n5\n6\n")
	})
	f.write("late.bin", strings.Repeat("a", 9000)+"\x00\nA\n2\n3\n4\n5\nB\n")
	assert.Equal(t, "modify conflict", status(f.preview("t"))["late.bin"], "靠后才出现 NUL 的二进制也不按行合并")
	rec := f.undo("t")
	assert.Equal(t, string(bin), f.read("img.bin"))
	assert.Equal(t, fs.FileMode(0o755), f.perm("run.sh"))
	assert.Equal(t, fs.FileMode(0o644), f.perm("plain.sh"), "只改权限的文件也算")
	to, err := os.Readlink(f.path("ln"))
	require.NoError(t, err)
	assert.Equal(t, "run.sh", to)
	assert.Equal(t, "s\n", f.read("secret.txt"))
	assert.Equal(t, fs.FileMode(0o600), f.perm("secret.txt"), "原地改的沿用现在的权限")
	assert.Equal(t, "s\n", f.read("gone600.txt"))
	assert.Equal(t, fs.FileMode(0o644), f.perm("gone600.txt"), "git 只记可执行位，删掉的放回来是普通权限")
	assert.NoFileExists(t, f.path(odd))
	f.restore(rec.ID)
	assert.Equal(t, "u\n", f.read(odd))
	assert.Equal(t, fs.FileMode(0o644), f.perm("run.sh"))
	assert.Equal(t, fs.FileMode(0o755), f.perm("plain.sh"))
}

// 撤回删掉的私密文件，恢复时要带着原来的权限回来。
func TestTurnUndoRestoresPermissions(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"old.key": strings.Repeat("k\n", 20)})
	f.turn("t", func() {
		f.write("new.key", "k\n")
		f.chmod("new.key", 0o600)
		require.NoError(t, os.Rename(f.path("old.key"), f.path("moved.key")))
		f.chmod("moved.key", 0o600)
	})
	rec := f.undo("t")
	assert.NoFileExists(t, f.path("new.key"))
	assert.Equal(t, fs.FileMode(0o600), f.perm("old.key"), "改回原名的沿用现在的权限，不放宽")
	f.restore(rec.ID)
	assert.Equal(t, fs.FileMode(0o600), f.perm("new.key"))
	assert.Equal(t, fs.FileMode(0o600), f.perm("moved.key"))
}

func TestTurnUndoRename(t *testing.T) {
	setup := func(t *testing.T) *undoFixture {
		f := newUndoFixture(t, map[string]string{"dir/old.txt": lines(nil), "x.txt": "x\n"})
		f.turn("t", func() {
			f.write("dir2/new.txt", lines(map[int]string{2: "EDIT"}))
			f.remove("dir")
		})
		return f
	}
	t.Run("一起改回原名", func(t *testing.T) {
		f := setup(t)
		p := f.preview("t")
		require.Len(t, p.Repos[0].Items, 1, "新旧名字是一件事")
		it := p.Repos[0].Items[0].File
		assert.Equal(t, apigen.TurnUndoRename, it.Action)
		assert.Equal(t, "dir2/new.txt", it.Path)
		assert.Equal(t, new("dir/old.txt"), it.OldPath)
		rec := f.undo("t")
		assert.Equal(t, lines(nil), f.read("dir/old.txt"))
		assert.NoDirExists(t, f.path("dir2"))
		f.restore(rec.ID)
		assert.NoDirExists(t, f.path("dir"))
		assert.Equal(t, lines(map[int]string{2: "EDIT"}), f.read("dir2/new.txt"))
	})
	t.Run("新名在别处又被改过", func(t *testing.T) {
		f := setup(t)
		f.write("dir2/new.txt", lines(map[int]string{2: "EDIT", 15: "HUMAN"}))
		assert.Equal(t, map[string]string{"dir2/new.txt": "rename ready+"}, status(f.preview("t")))
		f.undo("t")
		assert.Equal(t, lines(map[int]string{15: "HUMAN"}), f.read("dir/old.txt"))
		assert.Equal(t, "<none>", f.read("dir2/new.txt"), "不能多出一份")
	})
	for name, later := range map[string]func(f *undoFixture){
		"同一处又被改过": func(f *undoFixture) { f.write("dir2/new.txt", lines(map[int]string{2: "HUMAN"})) },
		"新名又被删掉":  func(f *undoFixture) { f.remove("dir2/new.txt") },
		"旧名又有了文件": func(f *undoFixture) { f.write("dir/old.txt", "again\n") },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			later(f)
			assert.Equal(t, map[string]string{"dir2/new.txt": "rename conflict"}, status(f.preview("t")), "两个名字要么都撤要么都不撤")
		})
	}
}

func TestTurnUndoLeavesUnseenFiles(t *testing.T) {
	f := newUndoFixture(t, map[string]string{".gitignore": "*.env\n", "x.txt": "x\n", "was.log": "w\n", "d/in.txt": "1\n"})
	f.write("a.env", "K=1\n")
	f.turn("t", func() {
		f.write("a.env", "K=2\n")
		f.write("x.txt", "x2\n")
		f.write("gen.log", "g\n")
		f.remove("was.log")
		f.write("d/in.txt", "2\n")
	})
	// 新增的后来被忽略了；删掉的位置后来有了被忽略的同名文件；目录换成了指向仓库外的链接
	f.write(".gitignore", "*.env\n*.log\n")
	f.write("gen.log", "later\n")
	f.git("rm", "-q", "--cached", "was.log")
	f.write("was.log", "mine\n")
	outside := filepath.Join(f.r.home, "outside")
	writeFile(t, filepath.Join(outside, "in.txt"), "2\n")
	f.remove("d")
	f.link(outside, "d")
	p := f.preview("t")
	assert.Equal(t, map[string]string{
		"x.txt": "modify ready", "gen.log": "delete blocked ignored", "was.log": "create blocked ignored", "d/in.txt": "modify conflict",
	}, status(p), "被忽略的 a.env 不在快照里，不出现")
	f.undo("t")
	assert.Equal(t, "K=2\n", f.read("a.env"))
	assert.Equal(t, "later\n", f.read("gen.log"))
	assert.Equal(t, "mine\n", f.read("was.log"))
	b, err := os.ReadFile(filepath.Join(outside, "in.txt"))
	require.NoError(t, err)
	assert.Equal(t, "2\n", string(b), "不写到仓库外面")
}

// 要放回的文件，它的上级目录后来换成了链接。
func TestTurnUndoCreateUnderLink(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"d/in.txt": "1\n", "x.txt": "x\n"})
	outside := filepath.Join(f.r.home, "outside")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	f.turn("t", func() { f.remove("d"); f.write("x.txt", "2\n") })
	f.link(outside, "d")
	assert.Equal(t, map[string]string{"d/in.txt": "create blocked path", "x.txt": "modify ready"}, status(f.preview("t")))
	f.undo("t")
	left, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestTurnUndoContentGitCannotHold(t *testing.T) {
	f := newUndoFixture(t, nil)
	f.git("config", "core.autocrlf", "input")
	f.write("w.txt", "a\r\nb\r\n")
	f.write("up.txt", "ABC\n")
	f.write(".gitattributes", "up.txt filter=case\n")
	f.git("config", "filter.case.clean", "tr A-Z a-z")
	f.git("config", "filter.case.smudge", "tr a-z A-Z")
	f.write("marked.txt", "1\n")
	f.git("add", "-A")
	f.git("commit", "-qm", "odd")
	f.turn("t", func() {
		f.write("w.txt", "a\r\nb\r\nc\r\n")
		f.write("up.txt", "ABCD\n")
		f.write("marked.txt", "2\n")
		f.git("add", "marked.txt")
	})
	f.git("update-index", "--assume-unchanged", "marked.txt")
	f.write("marked.txt", "hidden from git\n")
	assert.Equal(t, map[string]string{
		"w.txt": "modify blocked content", "up.txt": "modify ready", "marked.txt": "modify blocked content",
	}, status(f.preview("t")))
	f.undo("t")
	assert.Equal(t, "a\r\nb\r\nc\r\n", f.read("w.txt"))
	assert.Equal(t, "ABC\n", f.read("up.txt"), "经过过滤器写出原来的内容")
	assert.Equal(t, "hidden from git\n", f.read("marked.txt"))
}

func TestTurnUndoLFS(t *testing.T) {
	requireGitLFS(t)
	f := newUndoFixture(t, nil)
	f.git("lfs", "install", "--local", "--skip-repo")
	f.write(".gitattributes", "*.big filter=lfs diff=lfs merge=lfs -text\n")
	one, two := strings.Repeat("v1", 1000), strings.Repeat("v2", 1000)
	f.write("m.big", one)
	f.git("add", "-A")
	f.git("commit", "-qm", "lfs")
	f.turn("t", func() { f.write("m.big", two) })
	f.undo("t")
	assert.Equal(t, one, f.read("m.big"), "写回的是真内容，不是指针")
}

func TestTurnUndoSubmodule(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"x.txt": "x\n"})
	f.turn("t", func() {
		f.write("sub/f", "1\n")
		gitIn(t, f.r.home, f.path("sub"), "init", "-q")
		gitIn(t, f.r.home, f.path("sub"), "add", "f")
		gitIn(t, f.r.home, f.path("sub"), "commit", "-qm", "inner")
		f.write("x.txt", "2\n")
	})
	assert.Equal(t, map[string]string{"sub": "delete blocked submodule", "x.txt": "modify ready"}, status(f.preview("t")))
	f.undo("t")
	assert.Equal(t, "1\n", f.read("sub/f"))
}

// 文件与同名目录互换：两边一起撤，写的顺序也不能互相挡着。
func TestTurnUndoFileBecomesDirectory(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a": "file\n", "b/one": "1\n", "b/two": "2\n"})
	f.turn("t", func() {
		f.remove("a")
		f.write("a/in", "in\n")
		f.remove("b")
		f.write("b", "something else entirely\n")
	})
	after := f.disk()
	require.Len(t, f.preview("t").Repos[0].Items, 2)
	rec := f.undo("t")
	assert.Equal(t, "file\n", f.read("a"))
	assert.Equal(t, "1\n", f.read("b/one"))
	assert.Equal(t, "2\n", f.read("b/two"))
	f.restore(rec.ID)
	assert.Equal(t, after, f.disk())
}

func TestTurnUndoCommitted(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": lines(nil)})
	f.turn("t", func() {
		f.write("a.txt", lines(map[int]string{3: "T"}))
		f.git("commit", "-qam", "agent")
	})
	head := f.git("rev-parse", "HEAD")
	f.undo("t")
	assert.Equal(t, head, f.git("rev-parse", "HEAD"))
	assert.Equal(t, "M a.txt", f.git("status", "--porcelain"), "历史不动，工作区多出一份反向改动")
	assert.Equal(t, lines(nil), f.read("a.txt"))
}

// 这一轮里 HEAD 因提交以外的原因移动过，整个分支的差异都会算进来，不能撤。
func TestTurnUndoHeadMoved(t *testing.T) {
	for _, tc := range []struct {
		name  string
		moved bool
		act   func(f *undoFixture)
	}{
		{"提交", false, func(f *undoFixture) { f.write("b", "x\n"); f.git("add", "b"); f.git("commit", "-qm", "w") }},
		{"改写刚才的提交", false, func(f *undoFixture) {
			f.write("b", "x\n")
			f.git("add", "b")
			f.git("commit", "-qm", "w")
			f.write("b", "y\n")
			f.git("commit", "-qa", "--amend", "-m", "w2")
		}},
		{"新建分支再提交", false, func(f *undoFixture) {
			f.git("checkout", "-qb", "new")
			f.write("b", "x\n")
			f.git("add", "b")
			f.git("commit", "-qm", "w")
		}},
		{"收起再放回", false, func(f *undoFixture) { f.write("a", "z\n"); f.git("stash", "-q"); f.git("stash", "pop", "-q") }},
		{"切到已有分支", true, func(f *undoFixture) { f.git("checkout", "-q", "feat") }},
		{"合并", true, func(f *undoFixture) { f.git("merge", "-q", "feat") }},
		{"重置", true, func(f *undoFixture) { f.git("reset", "-q", "--hard", "feat") }},
		{"变基", true, func(f *undoFixture) {
			f.write("b", "x\n")
			f.git("add", "b")
			f.git("commit", "-qm", "w")
			f.git("rebase", "-q", "feat")
		}},
		{"切走又切回来", true, func(f *undoFixture) {
			f.git("checkout", "-q", "feat")
			f.git("checkout", "-q", "main")
			f.write("a", "z\n")
		}},
		{"移动记录被清空", true, func(f *undoFixture) { f.write("a", "z\n"); f.git("reflog", "expire", "--expire=all", "--all") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"a": "1\n"})
			f.git("checkout", "-qb", "feat")
			for i := range 5 {
				f.write(fmt.Sprintf("f%d", i), "feat\n")
			}
			f.git("add", "-A")
			f.git("commit", "-qm", "feat")
			f.git("checkout", "-q", "main")
			f.turn("t", func() { tc.act(f) })
			p := f.preview("t")
			if !tc.moved {
				assert.Empty(t, p.Repos[0].Unavailable)
				return
			}
			assert.Equal(t, []apigen.TurnUndoMissingTurn{{Turn: "t", Reason: apigen.TurnUndoHeadMoved}}, p.Repos[0].Unavailable)
			assert.Empty(t, p.Repos[0].Items)
		})
	}
	t.Run("没有移动记录时只看提交有没有变", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a": "1\n"})
		f.git("config", "core.logAllRefUpdates", "false")
		require.NoError(t, os.RemoveAll(f.path(".git/logs")))
		f.turn("same", func() { f.write("a", "2\n") })
		f.turn("moved", func() { f.git("commit", "-qam", "w") })
		assert.Empty(t, f.preview("same").Repos[0].Unavailable)
		assert.Equal(t, apigen.TurnUndoHeadMoved, f.preview("moved").Repos[0].Unavailable[0].Reason)
	})
	t.Run("还没有提交的仓库", func(t *testing.T) {
		r, top := newTurnRepo(t)
		r.log = slog.New(slog.DiscardHandler)
		f := &undoFixture{t: t, r: r, top: top, repos: []turnRepo{{top: top}}}
		f.turn("t", func() { f.write("a", "1\n"); f.git("add", "a"); f.git("commit", "-qm", "first") })
		assert.Equal(t, map[string]string{"a": "delete ready"}, status(f.preview("t")))
	})
}

func TestTurnUndoSeveralTurns(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": lines(nil), "n1.txt": lines(nil)})
	f.turn("t1", func() {
		f.write("a.txt", lines(map[int]string{3: "R1"}))
		require.NoError(t, os.Rename(f.path("n1.txt"), f.path("n2.txt")))
	})
	f.turn("t2", func() {
		f.write("a.txt", lines(map[int]string{3: "R2"}))
		f.write("n2.txt", lines(map[int]string{4: "R2"}))
	})
	f.write("a.txt", lines(map[int]string{3: "R2", 18: "HUMAN"}))
	f.turn("t3", func() {
		f.write("a.txt", lines(map[int]string{3: "R2", 12: "R3", 18: "HUMAN"}))
		require.NoError(t, os.Rename(f.path("n2.txt"), f.path("n3.txt")))
	})
	assert.Equal(t, "modify conflict", status(f.preview("t1"))["a.txt"], "同一行后来又被别的轮次改过，单撤最早那轮算冲突")
	p := f.preview("t1", "t2", "t3")
	assert.Equal(t, map[string]string{"a.txt": "modify ready+", "n3.txt": "rename ready"}, status(p))
	assert.Equal(t, []string{"t1", "t2", "t3"}, p.Repos[0].Items[0].File.Turns)
	assert.Equal(t, new("n1.txt"), p.Repos[0].Items[1].File.OldPath)
	after := f.disk()
	rec := f.undo("t3", "t1", "t2")
	assert.Equal(t, lines(map[int]string{18: "HUMAN"}), f.read("a.txt"), "几轮之间手动改的保住")
	assert.Equal(t, lines(nil), f.read("n1.txt"))
	assert.Equal(t, "<none>", f.read("n3.txt"))
	f.restore(rec.ID)
	assert.Equal(t, after, f.disk())
}

// 几轮里有一处撤不干净，这个文件就整个不动，不能停在中间某一轮的样子。
func TestTurnUndoSeveralTurnsAllOrNothingPerFile(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": lines(nil), "b.txt": "b\n"})
	f.turn("t1", func() { f.write("a.txt", lines(map[int]string{3: "R1"})) })
	f.turn("t2", func() { f.write("a.txt", lines(map[int]string{3: "R1", 15: "R2"})); f.write("b.txt", "b2\n") })
	f.write("a.txt", lines(map[int]string{3: "HUMAN", 15: "R2"}))
	assert.Equal(t, map[string]string{"a.txt": "modify conflict", "b.txt": "modify ready"}, status(f.preview("t1", "t2")))
	f.undo("t1", "t2")
	assert.Equal(t, lines(map[int]string{3: "HUMAN", 15: "R2"}), f.read("a.txt"))
}

// 预览之后工作区有任何变化，一个文件都不写。
func TestTurnUndoStale(t *testing.T) {
	for name, act := range map[string]func(f *undoFixture){
		"清单里的文件":   func(f *undoFixture) { f.write("a.txt", "3\n") },
		"清单外的文件":   func(f *undoFixture) { f.write("other.txt", "o\n") },
		"另一台设备先撤了": func(f *undoFixture) { f.undo("t") },
		"被忽略的文件挡住位置": func(f *undoFixture) {
			f.write(".git/info/exclude", "gone.txt\n")
			f.write("gone.txt", "mine\n")
		},
		"只改了权限": func(f *undoFixture) { f.chmod("a.txt", 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "gone.txt": "g\n"})
			f.turn("t", func() { f.write("a.txt", "2\n"); f.git("rm", "-qf", "gone.txt") })
			req := undoAll(f.preview("t"), "t")
			act(f)
			before := f.disk()
			_, err := f.r.undoTurns(t.Context(), f.repos, req)
			assert.Equal(t, "turn_undo_stale", code(err))
			assert.Equal(t, before, f.disk())
		})
	}
}

func hookUndo(t *testing.T, fn func(step string)) {
	testHookTurnUndo = fn
	t.Cleanup(func() { testHookTurnUndo = nil })
}

// 核对之后、换上之前有人改了其中一个文件：已经换上的退回去，那个人的改动留着。
func TestTurnUndoTouchedWhileWriting(t *testing.T) {
	for name, tc := range map[string]struct {
		act  func(f *undoFixture)
		path string // 被动的那个，也是动手的时刻：正要换它之前
		want string
	}{
		"改了要换的文件":  {func(f *undoFixture) { f.write("m.txt", "human\n") }, "m.txt", "human\n"},
		"改了要删的文件":  {func(f *undoFixture) { f.write("z-new.txt", "human\n") }, "z-new.txt", "human\n"},
		"占了要放回的位置": {func(f *undoFixture) { f.write("y-gone.txt", "human\n") }, "y-gone.txt", "human\n"},
		"上级目录换成了链接": {func(f *undoFixture) {
			f.remove("w")
			f.link(filepath.Join(f.r.home, "outside"), "w")
		}, "w/in.txt", "outside\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"b.txt": "1\n", "m.txt": "1\n", "y-gone.txt": "1\n", "w/in.txt": "1\n"})
			f.turn("t", func() {
				f.write("b.txt", "2\n")
				f.write("m.txt", "2\n")
				f.write("a-new.txt", "2\n")
				f.write("z-new.txt", "2\n")
				f.remove("y-gone.txt")
				f.write("w/in.txt", "2\n")
			})
			outside := filepath.Join(f.r.home, "outside")
			writeFile(t, filepath.Join(outside, "in.txt"), "outside\n")
			before := f.disk()
			req := undoAll(f.preview("t"), "t")
			acted := false
			hookUndo(t, func(step string) {
				if step == "commit "+tc.path && !acted {
					acted = true
					require.NoFileExists(t, f.path("a-new.txt"), "已经换上了一部分")
					tc.act(f)
				}
			})
			_, err := f.r.undoTurns(t.Context(), f.repos, req)
			testHookTurnUndo = nil
			assert.Equal(t, "turn_undo_changed", code(err))
			assert.Equal(t, tc.want, f.read(tc.path))
			for p, want := range before { // 其余的都退回原样
				if !strings.HasPrefix(p, "w") && p != tc.path {
					assert.Equal(t, want, f.disk()[p], p)
				}
			}
			left, err := os.ReadDir(outside)
			require.NoError(t, err)
			assert.Len(t, left, 1, "不写到仓库外面")
			f.clean()
			assert.Empty(t, f.git("for-each-ref", "refs/oryn/undos"))
		})
	}
}

// 在每一步被杀，下次启动都退回撤回之前；中断后被别人改过的不碰。
func TestTurnUndoKilled(t *testing.T) {
	setup := func(t *testing.T) (*undoFixture, map[string]string) {
		f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "b.txt": lines(nil), "gone/g.txt": "g\n", "old.txt": lines(nil), "swap/x.txt": "x\n"})
		f.turn("t", func() {
			f.remove("swap")
			f.write("swap", "now a file\n")
			f.write("a.txt", "2\n")
			f.write("b.txt", lines(map[int]string{3: "T"}))
			f.write("new/n.txt", "n\n")
			f.chmod("new/n.txt", 0o600)
			f.remove("gone")
			require.NoError(t, os.Rename(f.path("old.txt"), f.path("moved.txt")))
		})
		f.write("b.txt", lines(map[int]string{3: "T", 14: "HUMAN"}))
		return f, f.disk()
	}
	files := func(disk map[string]string) map[string]string { // 建了目录还没放进文件就被杀，会留下空目录，不要紧
		maps.DeleteFunc(disk, func(p, _ string) bool { return strings.HasSuffix(p, "/") })
		return disk
	}
	// 进程被杀时 defer 不会跑：在那一刻存下整个家目录，之后换回去
	kill := func(t *testing.T, f *undoFixture, run func() error, at int) bool {
		n, killed := 0, false
		image := filepath.Join(t.TempDir(), "home")
		hookUndo(t, func(string) {
			if n++; n == at {
				out, err := exec.Command("cp", "-a", f.r.home, image).CombinedOutput()
				require.NoError(t, err, string(out))
				panic("killed")
			}
		})
		func() {
			defer func() {
				testHookTurnUndo = nil
				if recover() != nil {
					killed = true
					require.NoError(t, os.RemoveAll(f.r.home))
					require.NoError(t, os.Rename(image, f.r.home))
				}
			}()
			require.NoError(t, run())
		}()
		return killed
	}
	boot := func(f *undoFixture) apigen.TurnUndoInterrupted {
		f.t.Helper()
		// orbd 启动时会清空的暂存目录
		require.NoError(f.t, os.RemoveAll(f.r.tmpDir()))
		require.NoError(f.t, f.r.finishTurnUndo(f.t.Context()))
		f.clean()
		st, err := f.r.readUndoState()
		require.NoError(f.t, err)
		require.NotNil(f.t, st.Interrupted)
		return *st.Interrupted
	}
	t.Run("撤回", func(t *testing.T) {
		at := 1
		for ; ; at++ {
			f, before := setup(t)
			req := undoAll(f.preview("t"), "t")
			if !kill(t, f, func() error { _, err := f.r.undoTurns(t.Context(), f.repos, req); return err }, at) {
				break
			}
			in := boot(f)
			assert.Equal(t, files(before), files(f.disk()), "第 %d 步被杀", at)
			assert.False(t, in.Restore)
			assert.Empty(t, in.Left)
			assert.Equal(t, []string{"t"}, in.Turns)
			f.undo("t") // 之后照常能撤
			assert.Equal(t, "1\n", f.read("a.txt"))
		}
		assert.Greater(t, at, 10, "每个文件的写入都断过")
	})
	t.Run("恢复", func(t *testing.T) {
		at := 1
		for ; ; at++ {
			f, _ := setup(t)
			rec := f.undo("t")
			undone := f.disk()
			if !kill(t, f, func() error { _, err := f.r.restoreUndo(t.Context(), f.repos, rec.ID); return err }, at) {
				break
			}
			assert.True(t, boot(f).Restore)
			assert.Equal(t, files(undone), files(f.disk()), "第 %d 步被杀", at)
			assert.Equal(t, len(rec.Repos[0].Files), f.restore(rec.ID).Restored)
		}
		assert.Greater(t, at, 10)
	})
	t.Run("没有重启就又来撤", func(t *testing.T) {
		f, _ := setup(t)
		req := undoAll(f.preview("t"), "t")
		require.True(t, kill(t, f, func() error { _, err := f.r.undoTurns(t.Context(), f.repos, req); return err }, 9))
		require.NoError(t, os.RemoveAll(f.r.tmpDir()))
		_, err := f.r.undoTurns(t.Context(), f.repos, req)
		require.NoError(t, err, "先退回原样，再从头撤")
		assert.Equal(t, "1\n", f.read("a.txt"))
		assert.Equal(t, lines(map[int]string{14: "HUMAN"}), f.read("b.txt"))
		f.clean()
	})
	t.Run("收拾到一半又被杀", func(t *testing.T) {
		at := 1
		for ; ; at++ {
			f, before := setup(t)
			req := undoAll(f.preview("t"), "t")
			hookUndo(t, func(step string) {
				if step == "record" {
					panic("killed")
				}
			})
			assert.Panics(t, func() { _, _ = f.r.undoTurns(t.Context(), f.repos, req) })
			if !kill(t, f, func() error { return f.r.finishTurnUndo(t.Context()) }, at) {
				break
			}
			assert.Empty(t, boot(f).Left)
			assert.Equal(t, files(before), files(f.disk()), "收拾到第 %d 步被杀", at)
		}
		assert.Greater(t, at, 10)
	})
	t.Run("中断后有人改过", func(t *testing.T) {
		f, before := setup(t)
		req := undoAll(f.preview("t"), "t")
		hookUndo(t, func(step string) {
			if step == "record" { // 文件全换上了，还没记成
				panic("killed")
			}
		})
		assert.Panics(t, func() { _, _ = f.r.undoTurns(t.Context(), f.repos, req) })
		testHookTurnUndo = nil
		f.write("a.txt", "after the crash\n")
		in := boot(f)
		assert.Equal(t, []apigen.TurnUndoSelection{{Paths: []string{"a.txt"}}}, in.Left)
		before["a.txt"] = strings.Replace(before["a.txt"], "2\n", "after the crash\n", 1)
		assert.Equal(t, before, f.disk())
	})
}

func TestTurnUndoRestoreKeepsLaterEdits(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	f.turn("t", func() { f.write("a.txt", "2\n"); f.write("b.txt", "2\n"); f.write("c.txt", "2\n") })
	rec := f.undo("t")
	f.write("a.txt", "human\n")
	f.write("c.txt", "human\n")
	assert.Equal(t, apigen.TurnUndoRestoreResult{Restored: 1, Kept: []apigen.TurnUndoSelection{{Paths: []string{"a.txt", "c.txt"}}}}, f.restore(rec.ID))
	assert.Equal(t, "human\n", f.read("a.txt"))
	assert.Equal(t, "2\n", f.read("b.txt"))
	assert.Equal(t, "human\n", f.read("c.txt"))
	// 没恢复成的留着，b 不再动；主人改回去之后还能恢复
	f.write("b.txt", "human\n")
	f.write("a.txt", "1\n")
	f.remove("c.txt")
	assert.Equal(t, 2, f.restore(rec.ID).Restored)
	assert.Equal(t, "2\n", f.read("a.txt"))
	assert.Equal(t, "human\n", f.read("b.txt"))
	assert.Equal(t, "2\n", f.read("c.txt"))
}

func TestTurnUndoLinkedRepos(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	lib := filepath.Join(f.r.home, "lib")
	gitIn(t, f.r.home, f.r.home, "init", "-q", "-b", "main", lib)
	writeFile(t, filepath.Join(lib, "l.txt"), "1\n")
	gitIn(t, f.r.home, lib, "add", "-A")
	gitIn(t, f.r.home, lib, "commit", "-qm", "base")
	f.repos = append(f.repos, turnRepo{mount: "lib", top: lib})
	other := filepath.Join(f.r.home, "other") // 这一轮之后才挂上的
	gitIn(t, f.r.home, f.r.home, "init", "-q", "-b", "main", other)
	f.turn("t", func() { f.write("a.txt", "2\n"); writeFile(t, filepath.Join(lib, "l.txt"), "2\n") })
	f.repos = append(f.repos, turnRepo{mount: "other", top: other})
	read := func() string {
		b, err := os.ReadFile(filepath.Join(lib, "l.txt"))
		require.NoError(t, err)
		return string(b)
	}

	p := f.preview("t")
	assert.Equal(t, map[string]string{"a.txt": "modify ready", "lib:l.txt": "modify ready"}, status(p))
	assert.Equal(t, apigen.TurnUndoMissing, p.Repos[2].Unavailable[0].Reason, "没有快照的仓库写明原因，其余照常")

	// 后一个仓库写不成，前一个已经写好的也退回
	hookUndo(t, func(step string) {
		if step == "commit l.txt" {
			writeFile(t, filepath.Join(lib, "l.txt"), "human\n")
		}
	})
	_, err := f.r.undoTurns(t.Context(), f.repos, undoAll(p, "t"))
	testHookTurnUndo = nil
	assert.Equal(t, "turn_undo_changed", code(err))
	assert.Equal(t, "2\n", f.read("a.txt"))
	assert.Equal(t, "human\n", read())

	writeFile(t, filepath.Join(lib, "l.txt"), "2\n")
	rec := f.undo("t")
	assert.Equal(t, "1\n", f.read("a.txt"))
	assert.Equal(t, "1\n", read())
	f.restore(rec.ID)
	assert.Equal(t, "2\n", f.read("a.txt"))
	assert.Equal(t, "2\n", read())
}

func TestTurnUndoSelection(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	f.turn("t", func() { f.write("a.txt", "2\n"); f.write("b.txt", "2\n") })
	p := f.preview("t")
	for name, sel := range map[string][]apigen.TurnUndoSelection{
		"空的":     {},
		"没有这个文件": {{Paths: []string{"nope"}}},
		"没有这个仓库": {{Mount: new("lib"), Paths: []string{"a.txt"}}},
		"重复":     {{Paths: []string{"a.txt", "a.txt"}}},
	} {
		_, err := f.r.undoTurns(t.Context(), f.repos, apigen.TurnUndoRequest{Turns: []string{"t"}, Token: p.Token, Select: sel})
		assert.Equal(t, "invalid_request", code(err), name)
	}
	rec, err := f.r.undoTurns(t.Context(), f.repos, apigen.TurnUndoRequest{Turns: []string{"t"}, Token: p.Token, Select: []apigen.TurnUndoSelection{{Paths: []string{"b.txt"}}}})
	require.NoError(t, err)
	assert.Equal(t, "2\n", f.read("a.txt"), "没选的不动")
	assert.Equal(t, "1\n", f.read("b.txt"))
	require.Len(t, rec.Repos[0].Files, 1)
	assert.Equal(t, map[string]string{"a.txt": "modify ready", "b.txt": "modify done"}, status(f.preview("t")))
}

// 旧版本拍的快照没有记过 HEAD，看得到但撤不了。
func TestTurnUndoUnavailable(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	for _, phase := range []string{"start", "end"} {
		tree, reason := f.r.captureTree(t.Context(), f.top)
		require.Empty(t, reason)
		require.NoError(t, f.r.saveSnapshot(t.Context(), f.top, "old", phase, tree, "", turnNote{}))
		f.write("a.txt", "2\n")
	}
	require.NoError(t, f.r.saveSnapshot(t.Context(), f.top, "slow", "start", "", "timeout", turnNote{}))
	f.shoot("open", "start", turnOthers{})
	got := map[string]apigen.TurnUndoReason{}
	for _, u := range f.preview("old", "slow", "open", "never").Repos[0].Unavailable {
		got[u.Turn] = u.Reason
	}
	assert.Equal(t, map[string]apigen.TurnUndoReason{
		"old": apigen.TurnUndoLegacy, "slow": apigen.TurnUndoTimeout, "open": apigen.TurnUndoIncomplete, "never": apigen.TurnUndoMissing,
	}, got)
}

func TestTurnUndoSurvivesGC(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	f.write("loose.txt", "never committed\n")
	f.turn("t", func() { f.remove("loose.txt"); f.write("a.txt", "2\n"); f.write("made.txt", "made\n") })
	f.git("gc", "-q", "--prune=now")
	rec := f.undo("t")
	assert.Equal(t, "never committed\n", f.read("loose.txt"))
	f.git("gc", "-q", "--prune=now")
	f.restore(rec.ID)
	assert.Equal(t, "made\n", f.read("made.txt"))

	clone := filepath.Join(f.r.home, "clone")
	gitIn(t, f.r.home, f.r.home, "clone", "-q", "file://"+f.top, clone)
	p, _, err := f.r.previewUndo(t.Context(), []turnRepo{{top: clone}}, []string{"t"})
	require.NoError(t, err)
	assert.Equal(t, apigen.TurnUndoMissing, p.Repos[0].Unavailable[0].Reason, "重新克隆的仓库里没有快照")
}

func TestTurnUndoKeepsRecentRecords(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	f.turn("t", func() { f.write("a.txt", "2\n") })
	first := f.undo("t")
	st, err := f.r.readUndoState()
	require.NoError(t, err)
	for len(st.Undos) < undoKeep {
		st.Undos = append(st.Undos, undoRecord{ID: fmt.Sprint(len(st.Undos)), Turns: []string{"x"}})
	}
	require.NoError(t, f.r.writeUndoState(st))
	f.turn("t2", func() { f.write("a.txt", "3\n") })
	last := f.undo("t2")
	st, err = f.r.readUndoState()
	require.NoError(t, err)
	assert.Len(t, st.Undos, undoKeep)
	assert.False(t, slices.ContainsFunc(st.Undos, func(u undoRecord) bool { return u.ID == first.ID }))
	refs := f.git("for-each-ref", "--format=%(refname)", undoRefs)
	assert.NotContains(t, refs, first.ID)
	assert.Contains(t, refs, last.ID)
}

// agent 的工作目录空了也留着，删掉之后它就没有落脚的地方了。
func TestTurnUndoKeepsWorkdir(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"x.txt": "x\n"})
	f.turn("t", func() { f.write("app/src/a.txt", "1\n"); f.write("app2/a.txt", "1\n") })
	f.r.threads = map[string]*thread{"t": {sup: &supervisor{spec: startSpec{cwd: f.path("app")}}}}
	f.undo("t")
	assert.DirExists(t, f.path("app"))
	assert.NoDirExists(t, f.path("app/src"))
	assert.NoDirExists(t, f.path("app2"))
}

// 家目录本身是仓库时，Oryn 自己的目录也在快照里，但不能改。
func TestTurnUndoProtectsOrynDir(t *testing.T) {
	f := newUndoFixture(t, nil)
	f.r.home = f.top
	f.write(".oryn/mine", "1\n")
	f.write("a.txt", "1\n")
	f.git("add", ".oryn/mine", "a.txt")
	f.git("commit", "-qm", "home")
	f.turn("t", func() { f.write(".oryn/mine", "2\n"); f.write("a.txt", "2\n") })
	got := status(f.preview("t"))
	assert.Equal(t, "modify blocked path", got[".oryn/mine"])
	assert.Equal(t, "modify ready", got["a.txt"])
}

func TestTurnSpans(t *testing.T) {
	var s turnSpans
	top := t.TempDir()
	in := func(p string) string { return filepath.Join(top, p) }
	s.saved(in("before")) // 没有哪一轮在跑
	s.begin("a")
	s.saving(in("dir"), in("dir"))()
	s.saved(filepath.Join(filepath.Dir(top), "elsewhere"))
	o := s.end("a")
	assert.False(t, o.shared)
	assert.Equal(t, []string{"dir"}, o.under(top))
	assert.True(t, savedPath(o.under(top), "dir/x"))
	assert.False(t, savedPath(o.under(top), "dirx"))

	s.begin("b")
	assert.Empty(t, s.end("b").under(top), "不把上一轮的算进来")

	s.begin("a")
	s.begin("b")
	assert.True(t, s.end("a").shared, "别的线程还在跑")
	s.begin("a")
	s.end("b")
	assert.True(t, s.end("a").shared, "别的线程中途才停")
	s.begin("a")
	assert.False(t, s.end("a").shared)
	s.begin("b")
	s.drop("b") // 进程重启，那一轮没有收尾
	s.begin("a")
	assert.False(t, s.end("a").shared)

	assert.Equal(t, []string{"."}, s.end("unknown").under(top), "接不上的一轮按说不清处理")
	s.begin("a")
	s.saved(filepath.Dir(top)) // 动了装着整个仓库的目录
	assert.Equal(t, []string{"."}, s.end("a").under(top))
	s.begin("a")
	for i := range maxSavedPaths + 1 {
		s.saved(in(fmt.Sprint(i)))
	}
	assert.Equal(t, []string{"."}, s.end("a").under(top))
}

// 从接口走一遍：拍摄经本机 socket，主人存文件、另一个线程在跑都记进预览。
func TestTurnUndoHTTP(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)
	gitIn(t, rt.home, f.repo, "add", "-A")
	gitIn(t, rt.home, f.repo, "commit", "-qm", "clean")
	setWorkdir(rt, f.repo)
	startAgent(t, cp, thread1, nil)
	other := strings.Replace(thread1, thread1[len(thread1)-1:], "z", 1)
	shoot := func(thread, turn, phase string) {
		t.Helper()
		if phase == "start" {
			writeFile(t, rt.segmentPath(thread, turn), "k")
		}
		p := fmt.Appendf(nil, `{"threadId":%q,"turn":%q,"phase":%q,"token":"k","segment":"k"}`, thread, turn, phase)
		for _, m := range []string{"snapshot.capture", "snapshot.confirm"} {
			_, err := rt.snapshotCall(context.Background(), m, p)
			require.NoError(t, err)
		}
	}
	write := func(p, s string) { writeFile(t, filepath.Join(f.repo, p), s) }
	shoot(thread1, "one", "start")
	write("made.txt", "agent\n")
	shoot(thread1, "one", "end")
	shoot(thread1, "two", "start")
	write("two.txt", "agent\n")
	resp, body := o.do(http.MethodPut, "/fs/file", url.Values{"path": {filepath.Join(f.repo, "mine.txt")}}, strings.NewReader("mine\n"), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	shoot(thread1, "two", "end")
	rt.turns.begin(other)
	shoot(thread1, "three", "start")
	write("three.txt", "agent\n")
	shoot(thread1, "three", "end")

	preview := func(turns ...string) (p apigen.TurnUndoPreview) {
		t.Helper()
		o.json(http.MethodPost, "/git/turn-undo/preview", nil, apigen.TurnUndoPreviewRequest{Turns: turns}, http.StatusOK, &p)
		return p
	}
	assert.False(t, preview("one").Repos[0].Mixed)
	two := preview("two").Repos[0]
	assert.True(t, two.Mixed)
	saved := map[string]bool{}
	for _, it := range two.Items {
		saved[it.File.Path] = it.Saved
	}
	assert.Equal(t, map[string]bool{"mine.txt": true, "two.txt": false}, saved)
	assert.True(t, preview("three").Repos[0].Mixed, "同一环境有别的线程在跑")

	p := preview("one")
	var d apigen.GitFileDiff
	o.json(http.MethodGet, "/git/turn-undo/diff", url.Values{"from": {*p.Repos[0].Now}, "to": {*p.Repos[0].Target}, "path": {"made.txt"}}, nil, http.StatusOK, &d)
	assert.Contains(t, d.Patch, "-agent")
	o.json(http.MethodGet, "/git/turn-undo/diff", url.Values{"from": {"HEAD"}, "to": {*p.Repos[0].Target}, "path": {"made.txt"}}, nil, http.StatusBadRequest, nil)
	o.json(http.MethodPost, "/git/turn-undo/preview", nil, apigen.TurnUndoPreviewRequest{Turns: []string{"../x"}}, http.StatusBadRequest, nil)

	o.json(http.MethodPost, "/git/turn-undo", nil, undoAll(p, "one"), http.StatusConflict, nil) // 别的线程还在跑
	assert.FileExists(t, filepath.Join(f.repo, "made.txt"))
	rt.turns.end(other)
	var rec apigen.TurnUndoRecord
	o.json(http.MethodPost, "/git/turn-undo", nil, undoAll(p, "one"), http.StatusOK, &rec)
	assert.NoFileExists(t, filepath.Join(f.repo, "made.txt"))
	o.json(http.MethodPost, "/git/turn-undo", nil, undoAll(p, "one"), http.StatusConflict, nil)

	var list apigen.GitTurnList
	o.json(http.MethodGet, "/git/turns", nil, nil, http.StatusOK, &list)
	require.Len(t, list.Turns, 3)
	assert.Equal(t, []apigen.GitTurnRepo{{Files: 2}}, list.Turns[1].Repos)
	for range 2 { // 第二次走缓存
		var counted apigen.GitTurnList
		o.json(http.MethodGet, "/git/turns", url.Values{"lines": {list.Turns[1].Turn}}, nil, http.StatusOK, &counted)
		assert.Equal(t, []apigen.GitTurnRepo{{Files: 2, Additions: new(2), Deletions: new(0), Paths: []string{"mine.txt", "two.txt"}}}, counted.Turns[1].Repos)
		assert.Nil(t, counted.Turns[0].Repos[0].Additions, "没点到的不数")
	}
	require.Len(t, list.Undos, 1)
	assert.Equal(t, "made.txt", list.Undos[0].Repos[0].Files[0].Path)

	assert.Equal(t, f.repo, p.Repos[0].Root)
	var undos apigen.GitTurnList
	o.json(http.MethodGet, "/git/turns", url.Values{"undos": {"true"}}, nil, http.StatusOK, &undos)
	assert.Equal(t, apigen.GitTurnList{Turns: []apigen.GitTurn{}, Undos: list.Undos}, undos)

	var back apigen.TurnUndoRestoreResult
	o.json(http.MethodPost, "/git/turn-undo/restore", nil, apigen.TurnUndoRestoreRequest{ID: rec.ID}, http.StatusOK, &back)
	assert.Equal(t, 1, back.Restored)
	assert.FileExists(t, filepath.Join(f.repo, "made.txt"))
}

// 撤回写到一半时开始的下一轮，要等写完才起拍（工具等起拍回执才执行）。
func TestTurnUndoHoldsNextTurn(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)
	startAgent(t, cp, thread1, nil)
	unlock := rt.lockUndo()
	done := make(chan error, 1)
	go func() {
		_, err := rt.snapshotCall(context.Background(), "snapshot.capture", fmt.Appendf(nil, `{"threadId":%q,"turn":"t","phase":"start","token":"k"}`, thread1))
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	writeFile(t, filepath.Join(f.repo, "written-last.txt"), "x\n")
	unlock()
	require.NoError(t, <-done)
	trees := rt.lookupThread(thread1).snapshot.trees
	require.Len(t, trees, 1)
	assert.Equal(t, "x", gitIn(t, rt.home, f.repo, "show", trees[0].tree+":written-last.txt"))

	// 反过来：这一轮已经起拍，控制面看过之后才到的撤回与恢复不写
	_, err := rt.undoTurns(t.Context(), nil, apigen.TurnUndoRequest{Turns: []string{"t"}})
	assert.Equal(t, "agent_working", code(err))
	_, err = rt.restoreUndo(t.Context(), nil, "x")
	assert.Equal(t, "agent_working", code(err))
	rt.turns.spans[thread1].at = time.Now().Add(-turnFresh) // 没有收尾的一轮不会一直挡着
	_, err = rt.restoreUndo(t.Context(), nil, "x")
	assert.Equal(t, "not_found", code(err))
	rt.turns.begin(thread1)
	rt.turns.stop(thread1) // agent 进程没了，不会再有收尾
	_, err = rt.restoreUndo(t.Context(), nil, "x")
	assert.Equal(t, "not_found", code(err))
}

// 冲突的文件给出这几轮里最后改它的那一轮之后的样子：再晚的一轮拍下的已经包含了别人的改动，看不出冲突在哪。
func TestTurnUndoConflictBase(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	f.turn("t1", func() { f.write("a.txt", "agent\n") })
	f.write("a.txt", "human\n")
	f.turn("t2", func() { f.write("b.txt", "agent\n") })
	p := f.preview("t1", "t2")
	require.Equal(t, "modify conflict", status(p)["a.txt"])
	end := *p.Repos[0].Items[0].End
	assert.Equal(t, "agent", f.git("show", end+":a.txt"))
}

// 算方案时又开始了新的一轮：它等不及就会直接用工具，所以撤回让路，一个文件都不写。
func TestTurnUndoYieldsToNextTurn(t *testing.T) {
	for method, params := range map[string]string{
		"snapshot.capture": fmt.Sprintf(`{"threadId":%q,"turn":"t2","phase":"start","token":"k"}`, thread1),
		"undo.notice":      `{"turns":[{"id":"t1","text":"x"}],"told":[]}`, // 等不到说明的一轮不知道文件变了
	} {
		t.Run(method, func(t *testing.T) { undoYields(t, method, params) })
	}
}

func undoYields(t *testing.T, method, params string) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	startAgent(t, cp, thread1, nil)
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n"})
	f.r = rt // 拍摄与撤回用同一个 HOME 里的段号
	f.turn("t1", func() { f.write("a.txt", "2\n"); f.write("b.txt", "2\n") })
	setWorkdir(rt, f.top)
	before := f.disk()
	done := make(chan error, 1)
	hookUndo(t, func(step string) {
		if step != "ready" {
			return
		}
		go func() {
			_, err := rt.handleSock(context.Background(), method, []byte(params), nil)
			done <- err
		}()
		require.Eventually(t, func() bool { return rt.turns.waiting.Load() == 1 }, 10*time.Second, time.Millisecond)
	})
	p, _, err := rt.previewUndo(t.Context(), f.repos, []string{"t1"})
	require.NoError(t, err)
	_, err = rt.undoTurns(t.Context(), f.repos, undoAll(p, "t1"))
	testHookTurnUndo = nil
	require.Equal(t, "agent_working", code(err))
	require.NoError(t, <-done)
	assert.Equal(t, before, f.disk())
	st, err := rt.readUndoState()
	require.NoError(t, err)
	assert.Nil(t, st.Job)
	assert.Empty(t, st.Undos)
}

// 一轮收尾之后，没有新的用户消息又接着干：之后的改动接着算这一轮，一次撤回不漏；紧接着的下一轮也照常。
func TestTurnUndoResumed(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跑不了扩展")
	}
	for name, tc := range map[string]struct {
		steps string
		files int // u1 能撤的文件数
		mixed bool
		next  int // u2 能撤的文件数
	}{
		"顾问插话，只补一句":      {"user:u1 write:a.txt say end say end", 1, false, 0},
		"顾问插话，只看了看":      {"user:u1 write:a.txt say end read say end", 1, false, 0},
		"顾问插话，改新文件":      {"user:u1 write:a.txt say end write:b.txt say end", 2, false, 0},
		"顾问插话，改同一个文件":    {"user:u1 write:a.txt say end write:a.txt say end", 1, false, 0},
		"还没收尾时后台任务唤醒":    {"user:u1 write:a.txt say pause write:b.txt say end", 2, false, 0},
		"收尾后后台任务唤醒":      {"user:u1 write:a.txt say pause say end write:b.txt say end", 2, false, 0},
		"换进程后唤醒，改文件":     {"user:u1 write:a.txt say end restart write:b.txt say end", 2, false, 0},
		"换进程后唤醒，只补一句":    {"user:u1 write:a.txt say end restart say end", 1, false, 0},
		"做到一半换了进程":       {"user:u1 write:a.txt restart write:b.txt say end", 2, true, 0}, // 中断期间是谁改的说不清
		"换进程后主人发了新消息":    {"user:u1 write:a.txt say end restart user:u2 write:b.txt say end", 1, false, 1},
		"接着是技能开启的一轮":     {"user:u1 write:a.txt say end skill write:b.txt say end", 1, false, 0},
		"接着是主人的下一条消息":    {"user:u1 write:a.txt say end user:u2 write:b.txt say end", 1, false, 1},
		"插话改过之后主人又发了新消息": {"user:u1 write:a.txt say end write:b.txt say end user:u2 write:c.txt say end", 2, false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			rt := startRuntime(t, cp, nil)
			f := newGitFixture(t, rt.home)
			setWorkdir(rt, f.repo)
			startAgent(t, cp, thread1, nil)
			cmd := exec.CommandContext(t.Context(), bun, append([]string{"testdata/turn_resumed.ts", rt.extensionPath(), f.repo}, strings.Fields(tc.steps)...)...)
			cmd.Env = append(os.Environ(), "HOME="+rt.home, "ORYN_THREAD_ID="+thread1, "ORYN_ARTIFACT_SOCK="+orbsock.Path(rt.home), "ORYN_RUNNER=0")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.NotContains(t, string(out), "failed")

			assert.False(t, rt.turns.running(), "收尾之后不再挡着撤回与恢复")
			repos := []turnRepo{{top: f.repo}}
			for turn, files := range map[string]int{"u1": tc.files, "u2": tc.next} {
				if files == 0 {
					continue
				}
				p, _, err := rt.previewUndo(t.Context(), repos, []string{turn})
				require.NoError(t, err)
				assert.Empty(t, p.Repos[0].Unavailable, turn)
				assert.Len(t, p.Repos[0].Items, files, turn)
				if turn == "u1" {
					assert.Equal(t, tc.mixed, p.Repos[0].Mixed)
				}
			}
		})
	}
}

// 清单打开之后这一轮又动了手：旧清单作废，一个文件都不写；之前撤过的照样能恢复。
func TestTurnUndoResumedStalesOpenList(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	f.turn("t1", func() { f.write("a.txt", "2\n"); f.write("b.txt", "2\n") })
	p := f.preview("t1")
	one := undoAll(p, "t1")
	one.Select[0].Paths = []string{"b.txt"}
	rec, err := f.r.undoTurns(t.Context(), f.repos, one)
	require.NoError(t, err)

	open := undoAll(f.preview("t1"), "t1")
	f.wake("t1", func() { f.write("a.txt", "3\n") })
	before := f.disk()
	_, err = f.r.undoTurns(t.Context(), f.repos, open)
	assert.Equal(t, "turn_undo_stale", code(err))
	assert.Equal(t, before, f.disk())
	f.restore(rec.ID)
	assert.Equal(t, "2\n", f.read("b.txt"))
}

func TestTurnUndoMissingProof(t *testing.T) {
	for _, fault := range []string{"legacy", "missing", "wrong-ref", "before-write", "ref-before-write"} {
		t.Run(fault, func(t *testing.T) {
			f := newUndoFixture(t, nil)
			setWorkdir(f.r, f.top)
			f.turn("t", func() { f.write("first", "1\n") })
			open := undoAll(f.preview("t"), "t")
			require.Equal(t, []string{"first"}, open.Select[0].Paths)
			switch fault {
			case "before-write", "ref-before-write":
				hookUndo(t, func(step string) {
					if step != "ready" {
						return
					}
					if fault == "ref-before-write" {
						f.git("update-ref", "-d", snapshotPrefix+"t/end")
					} else {
						writeFile(t, f.r.segmentPath(thread1, "t"), "another")
					}
				})
				_, err := f.r.undoTurns(t.Context(), f.repos, open)
				assert.Error(t, err)
				assert.FileExists(t, f.path("first"))
				return
			case "legacy":
				// 升级前有 HEAD、没有独立段号的记录。两棵树和引用都完整。
				idx, err := f.r.readSnapshotIndex(t.Context(), f.top)
				require.NoError(t, err)
				var records []map[string]any
				require.NoError(t, json.Unmarshal([]byte(f.git("cat-file", "blob", idx.oid)), &records))
				delete(records[0], "segment")
				data, err := json.Marshal(records)
				require.NoError(t, err)
				oid, _, err := f.r.gitOK(t.Context(), f.top, data, 4096, "hash-object", "-w", "--stdin")
				require.NoError(t, err)
				f.git("update-ref", snapshotIndexRef, strings.TrimSpace(string(oid)))
			case "missing":
				require.NoError(t, os.RemoveAll(filepath.Join(f.r.home, ".oryn", "threads", thread1, "turn-segments")))
			case "wrong-ref":
				f.git("update-ref", snapshotPrefix+"t/end", snapshotPrefix+"t/start")
			}
			list, err := f.r.gitTurns(httptest.NewRequest("GET", "/git/turns", nil))
			require.NoError(t, err)
			assert.NotNil(t, list.Turns[0].Repos[0].Reason)
			assert.NotEmpty(t, f.preview("t").Repos[0].Unavailable)
			_, err = f.r.undoTurns(t.Context(), f.repos, open)
			assert.Error(t, err)
			assert.FileExists(t, f.path("first"))
		})
	}
}

// 真实扩展在重开和写失败原因时都撞上 Git 锁。先让工具落盘，再让进程退出，不发收尾通知。
func TestTurnUndoLostResume(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("需要 bun 执行 agent 扩展")
	}
	for _, last := range []string{"exit", "end", "readonly", "no-space"} {
		t.Run(last, func(t *testing.T) {
			cp := newFakeCP(t)
			rt := startRuntime(t, cp, nil)
			top := newGitFixture(t, rt.home).repo
			setWorkdir(rt, top)
			lib := rt.linkedMountDir("lib")
			gitIn(t, rt.home, rt.home, "clone", "-q", top, lib)
			rel, err := filepath.Rel(top, filepath.Join(lib, "other"))
			require.NoError(t, err)
			writeFile(t, rt.linkedReposPath(), `[{"mount":"lib","ok":true}]`)
			startAgent(t, cp, thread1, nil)
			steps := []string{"testdata/turn_resumed.ts", rt.extensionPath(), top, "user:u", "write:first", "write:" + rel, "say", "end", "lock"}
			if last == "readonly" || last == "no-space" {
				steps = append(steps, last)
			}
			stop := "exit"
			if last == "end" {
				stop = "end"
			}
			cmd := exec.CommandContext(t.Context(), bun, append(steps, "write:later", stop)...)
			cmd.Env = append(os.Environ(), "HOME="+rt.home, "ORYN_THREAD_ID="+thread1, "ORYN_ARTIFACT_SOCK="+orbsock.Path(rt.home), "ORYN_RUNNER=0")
			out, err := cmd.CombinedOutput()
			if last == "readonly" {
				require.NoError(t, os.Chmod(filepath.Join(rt.home, ".oryn", "threads", thread1, "turn-segments"), 0o700))
			}
			if stop == "exit" {
				require.Equal(t, 23, cmd.ProcessState.ExitCode(), "%s", out)
			} else {
				require.NoError(t, err, "%s", out)
			}
			require.Contains(t, string(out), "snapshot.confirm")
			if last == "no-space" {
				require.Contains(t, string(out), "ENOSPC")
			}
			require.FileExists(t, filepath.Join(top, "later"))
			require.NoError(t, os.Remove(filepath.Join(top, ".git/refs/oryn/turn-index.lock")))
			repos := []turnRepo{{top: top}, {mount: "lib", top: lib}}
			if last == "end" {
				p, _, err := rt.previewUndo(t.Context(), repos, []string{"u"})
				require.NoError(t, err)
				assert.Empty(t, p.Repos[1].Unavailable, "主仓库失败不能连累关联仓库")
			}

			// 全新的运行时只读同一个 HOME 和仓库，不沿用内存里的失败标记。
			fresh := &Runtime{home: rt.home, bins: newBinResolver(os.Getenv("PATH"), rt.home), log: rt.log}
			setWorkdir(fresh, top)
			list, err := fresh.gitTurns(httptest.NewRequest("GET", "/git/turns", nil))
			require.NoError(t, err)
			require.Len(t, list.Turns, 1)
			assert.NotNil(t, list.Turns[0].Repos[0].Reason)
			f := &undoFixture{t: t, r: fresh, repos: repos, top: top}
			p := f.preview("u")
			assert.NotEmpty(t, p.Repos[0].Unavailable)
			assert.Empty(t, p.Repos[0].Items)
			if last == "end" {
				assert.Equal(t, "delete ready", status(p)["lib:other"])
			}
			req := undoAll(p, "u")
			req.Select[0].Paths = []string{"first"}
			_, err = fresh.undoTurns(t.Context(), repos, req)
			assert.Error(t, err)
			assert.FileExists(t, f.path("first"))
			if last == "end" {
				f.undo("u")
				assert.NoFileExists(t, filepath.Join(lib, "other"))
			}
		})
	}
}

// 收尾后又动手的这一段也算在跑：控制面看过之后才到的撤回与恢复不写。没能写进快照记录时，先当那一轮不能撤。
func TestTurnUndoResumedGuards(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	top := newGitFixture(t, rt.home).repo
	f := &undoFixture{t: t, r: rt, top: top, repos: []turnRepo{{top: top}}}
	f.turn("t1", func() { f.write("a.txt", "2\n") })
	setWorkdir(rt, top)
	startAgent(t, cp, thread1, nil)
	report := func(phase string) error {
		params := fmt.Appendf(nil, `{"threadId":%q,"turn":"t1","phase":%q,"token":"k"}`, thread1, phase)
		_, err := rt.handleSock(t.Context(), "snapshot.capture", params, nil)
		require.NoError(t, err)
		_, err = rt.handleSock(t.Context(), "snapshot.confirm", params, nil)
		return err
	}
	why := func() []apigen.TurnUndoMissingTurn {
		p, _, err := rt.previewUndo(t.Context(), f.repos, []string{"t1"})
		require.NoError(t, err)
		return p.Repos[0].Unavailable
	}
	lock := f.path(".git/refs/oryn/turn-index.lock") // 引用暂时写不了
	require.NoError(t, os.WriteFile(lock, nil, 0o644))
	require.Error(t, report("resume"))
	_, err := rt.undoTurns(t.Context(), f.repos, apigen.TurnUndoRequest{Turns: []string{"t0"}})
	assert.Equal(t, "agent_working", code(err))
	_, err = rt.restoreUndo(t.Context(), f.repos, "x")
	assert.Equal(t, "agent_working", code(err))
	require.NoError(t, os.Remove(lock))
	assert.Equal(t, []apigen.TurnUndoMissingTurn{{Turn: "t1", Reason: apigen.TurnUndoResumed}}, why())
	f.write("b.txt", "2\n")
	require.NoError(t, report("end"))
	assert.False(t, rt.turns.running())
	assert.Equal(t, []apigen.TurnUndoMissingTurn{{Turn: "t1", Reason: apigen.TurnUndoMisaligned}}, why(), "收拍时补上，之后靠快照记录挡着")
}
