package orbdrt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 撤回与恢复的写入。先把要写的内容全部备齐（占好空间），记下日志，再逐个原子换上；换之前每个文件都再看一眼，和核对时不一样就停下、
// 把已经换过的退回去。进程中途被杀时，日志留在状态文件里，下次启动在 agent 之前退回撤回之前的样子。撤回前后的工作区各是一棵树，
// 由引用留着，恢复靠它们。

const (
	undoRefs = "refs/oryn/undos/"
	// undoKeep 是保留的撤回记录数，与回合快照一致。
	undoKeep = 200
	// undoTemp 是换上之前的临时文件名前缀，与目标在同一文件系统。
	undoTemp = ".oryn-undo-"
)

// undoneFile 是撤回过的一项；Perm 是撤回之前各路径的权限，git 只记可执行位，恢复时靠它。
type undoneFile struct {
	apigen.TurnUndoFile
	Perm map[string]fs.FileMode `json:"perm,omitempty"`
}

type undoRecordRepo struct {
	Mount  string       `json:"mount,omitempty"`
	Top    string       `json:"top"`
	Before string       `json:"before"`
	After  string       `json:"after"`
	Files  []undoneFile `json:"files"`
	Left   []undoLeft   `json:"left,omitempty"`
}

type undoRecord struct {
	ID    string           `json:"id"`
	At    int64            `json:"at"`
	Turns []string         `json:"turns"`
	Repos []undoRecordRepo `json:"repos"`
}

// undoJob 是正在写的一次（撤回或恢复）。
type undoJob struct {
	undoRecord
	Restore string         `json:"restore,omitempty"` // 恢复的是哪次撤回
	Writes  []undoRepoJobs `json:"writes"`            // 与 Repos 一一对应
}

type undoRepoJobs struct {
	Changes []undoChange `json:"changes"`
	Temps   []string     `json:"temps"` // 各改动的临时文件（仓库内相对路径）；删除的为空
}

type undoState struct {
	Restores    []undoRestored              `json:"restores,omitempty"` // 旧到新，供告诉 agent（turnnotice.go）
	Undos       []undoRecord                `json:"undos,omitempty"`
	Job         *undoJob                    `json:"job,omitempty"`
	Interrupted *apigen.TurnUndoInterrupted `json:"interrupted,omitempty"`
}

func (r *Runtime) undoStatePath() string {
	return filepath.Join(r.home, ".oryn", "orbd", "turn-undo.json")
}

func (r *Runtime) readUndoState() (undoState, error) {
	var st undoState
	b, err := os.ReadFile(r.undoStatePath())
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	} else if err != nil {
		return st, fsError(err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("read %s: %w", r.undoStatePath(), err)
	}
	return st, nil
}

func (r *Runtime) writeUndoState(st undoState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(r.undoStatePath(), b, 0o600)
}

// 仅供测试：写入途中每一步之前调用；在里面 panic 等于进程在那一步被杀。
var testHookTurnUndo func(step string)

func undoHook(step string) {
	if testHookTurnUndo != nil {
		testHookTurnUndo(step)
	}
}

// errUndoTouched 表示换上之前有人动了那个文件。
var errUndoTouched = errors.New("changed while it was being written")

// undoWriter 把一个仓库的改动换上去。所有写入都经 os.Root：上级路径中途被换成链接也写不到仓库外面。
type undoWriter struct {
	r       *Runtime
	top     string
	root    *os.Root
	stage   string
	changes []undoChange
	temps   []string
	prints  map[string]fs.FileInfo
	perm    map[string]fs.FileMode
}

// newUndoWriter 备齐要写的内容（检出到临时目录），不动工作区。tree 含有全部要写的内容。
func (r *Runtime) newUndoWriter(ctx context.Context, top, tree string, changes []undoChange, prints map[string]fs.FileInfo, perm map[string]fs.FileMode) (*undoWriter, error) {
	w := &undoWriter{r: r, top: top, changes: slices.Clone(changes), prints: prints, perm: perm}
	slices.SortStableFunc(w.changes, func(a, b undoChange) int { // 先删：文件可能要换成同名目录里的文件
		switch {
		case a.To.none() == b.To.none():
			return strings.Compare(a.Path, b.Path)
		case a.To.none():
			return -1
		}
		return 1
	})
	var paths []string
	for _, c := range w.changes {
		if !c.To.none() {
			paths = append(paths, c.Path)
		}
	}
	var err error
	if w.root, err = os.OpenRoot(top); err != nil {
		return nil, fsError(err)
	}
	if w.stage, err = r.stageTree(ctx, top, tree, paths); err != nil {
		w.root.Close()
		return nil, err
	}
	return w, nil
}

// name 给每处要写的改动定好临时文件名：放在已有的最近一级目录里，写日志之前就定下，被杀之后照着清理。
func (w *undoWriter) name(id string) {
	w.temps = make([]string, len(w.changes))
	for i, c := range w.changes {
		if c.To.none() {
			continue
		}
		dir := pathDir(c.Path)
		for dir != "." {
			if st, err := w.root.Lstat(dir); err == nil && st.IsDir() {
				break
			}
			dir = pathDir(dir)
		}
		w.temps[i] = undoTemp + id + "-" + fmt.Sprint(i)
		if dir != "." {
			w.temps[i] = dir + "/" + w.temps[i]
		}
	}
}

func pathDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return "."
}

// mode 是写入后的权限：沿用这个文件（或改名之前那个）现在的，都没有时用撤回之前记下的，只按 git 记的可执行位调整。
func (w *undoWriter) mode(c undoChange) fs.FileMode {
	perm, was := fs.FileMode(0o644), modeFile
	if st := w.prints[c.Path]; st != nil && st.Mode().IsRegular() {
		perm, was = st.Mode().Perm(), c.From.Mode
	} else if p, ok := w.perm[c.Path]; ok {
		perm, was = p, modeFile
		if p&0o100 != 0 {
			was = modeExec
		}
	} else if st := w.prints[c.Like]; st != nil && st.Mode().IsRegular() {
		perm, was = st.Mode().Perm(), modeFile
		for _, o := range w.changes {
			if o.Path == c.Like {
				was = o.From.Mode
			}
		}
	}
	switch {
	case was == c.To.Mode:
		return perm
	case c.To.Mode == modeExec:
		return perm | (perm&0o444)>>2
	}
	return perm &^ 0o111
}

// place 把内容写成临时文件。之后换上只剩改名，不会因为磁盘满停在一半。
func (w *undoWriter) place() error {
	for i, c := range w.changes {
		if c.To.none() {
			continue
		}
		undoHook("place")
		src := filepath.Join(w.stage, stagedFiles, filepath.FromSlash(c.Path))
		if c.To.Mode == modeLink {
			target, err := os.Readlink(src)
			if err != nil {
				return err
			}
			if err := w.root.Symlink(target, w.temps[i]); err != nil {
				return err
			}
			continue
		}
		if err := w.copy(src, w.temps[i], w.mode(c)); err != nil {
			return err
		}
	}
	return nil
}

func (w *undoWriter) copy(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := w.root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = w.root.Chmod(dst, mode)
	}
	return err
}

// commit 逐个换上。
func (w *undoWriter) commit() error {
	for i, c := range w.changes {
		undoHook("commit " + c.Path)
		if !c.From.none() {
			if st, err := w.root.Lstat(c.Path); err != nil || !samePrint(st, w.prints[c.Path]) {
				return fmt.Errorf("%s: %w", c.Path, errUndoTouched)
			}
		}
		var err error
		switch {
		case c.To.none():
			if err = w.root.Remove(c.Path); err == nil {
				w.dropEmpty(pathDir(c.Path))
			}
		case c.From.none():
			err = w.create(w.temps[i], c.Path)
		default:
			err = w.root.Rename(w.temps[i], c.Path)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// create 把临时文件放到还没有东西的位置；有了就失败，不覆盖。
func (w *undoWriter) create(tmp, path string) error {
	if dir := pathDir(path); dir != "." {
		if err := w.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	err := w.root.Link(tmp, path)
	if err == nil {
		return w.root.Remove(tmp)
	}
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", path, errUndoTouched)
	}
	// 不支持硬链接的文件系统
	if _, serr := w.root.Lstat(path); !errors.Is(serr, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", path, errUndoTouched)
	}
	return w.root.Rename(tmp, path)
}

// dropEmpty 清掉因此空了的上级目录，git 也不记空目录。线程的工作目录留着：删掉之后 agent 就没有落脚的地方了。
func (w *undoWriter) dropEmpty(dir string) {
	for ; dir != "."; dir = pathDir(dir) {
		abs := filepath.Join(w.top, filepath.FromSlash(dir))
		for _, t := range w.r.threadList() {
			if cwd := t.cwd(); cwd != "" && within(cwd, abs) {
				return
			}
		}
		if w.root.Remove(dir) != nil {
			return
		}
	}
}

// close 清掉还没用上的临时文件与暂存的内容。
func (w *undoWriter) close() {
	for _, t := range w.temps {
		if t != "" {
			_ = w.root.Remove(t)
		}
	}
	w.root.Close()
	_ = os.RemoveAll(w.stage)
}

func samePrint(a, b fs.FileInfo) bool {
	return a != nil && b != nil && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

// undoWork 是一个仓库这次要做的事。
type undoWork struct {
	repo    undoRecordRepo
	changes []undoChange
	prints  map[string]fs.FileInfo
	perm    map[string]fs.FileMode // 撤回之前记下的权限（恢复时用）
}

// runUndo 写入 works；失败时工作区退回原样。st 是调用方读到的状态，写完后由 done 记上结果（与去掉日志是同一次写入）。
// 调用方持有 r.undoMu 与 r.syncs.mu。
func (r *Runtime) runUndo(ctx context.Context, st *undoState, turns []string, restore string, works []undoWork, done func(*undoState, undoRecord)) error {
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	job := &undoJob{undoRecord: undoRecord{ID: hex.EncodeToString(id), At: time.Now().UnixMilli(), Turns: turns}, Restore: restore}
	var writers []*undoWriter
	var locks []string
	defer func() {
		for _, w := range writers {
			w.close()
		}
	}()
	for _, k := range works {
		var err error
		if k.repo.After, err = r.changeTree(ctx, k.repo.Top, k.repo.Before, k.changes); err != nil {
			return err
		}
		w, err := r.newUndoWriter(ctx, k.repo.Top, k.repo.After, k.changes, k.prints, k.perm)
		if err != nil {
			return err
		}
		writers = append(writers, w)
		w.name(job.ID)
		for _, c := range w.changes {
			locks = append(locks, filepath.Join(k.repo.Top, filepath.FromSlash(c.Path)))
		}
		job.Repos = append(job.Repos, k.repo)
		job.Writes = append(job.Writes, undoRepoJobs{Changes: w.changes, Temps: w.temps})
	}
	// 从这里起不再因为请求断开而停下
	ctx = context.WithoutCancel(ctx)
	if err := r.pinUndo(ctx, job.undoRecord); err != nil {
		r.unpinUndo(ctx, job.undoRecord)
		return err
	}
	st.Job = job
	if err := r.writeUndoState(*st); err != nil {
		st.Job = nil
		r.unpinUndo(ctx, job.undoRecord)
		return fsError(err)
	}
	err := func() error {
		defer lockPaths(locks...)() // 主人正好在保存其中一个文件时，等它存完再比
		for _, w := range writers {
			if err := w.place(); err != nil {
				return err
			}
		}
		for _, w := range writers {
			if err := w.commit(); err != nil {
				return err
			}
		}
		undoHook("record")
		next := undoState{Undos: slices.Clone(st.Undos), Restores: slices.Clone(st.Restores)}
		done(&next, job.undoRecord)
		if err := r.writeUndoState(next); err != nil {
			return err
		}
		*st = next
		return nil
	}()
	if err == nil {
		return nil
	}
	for _, w := range writers {
		w.close()
	}
	writers = nil
	left, serr := r.settleUndo(ctx, st)
	if serr != nil {
		return errors.Join(err, serr)
	}
	if errors.Is(err, errUndoTouched) || len(left) > 0 {
		return errf(http.StatusConflict, "turn_undo_changed", "files changed while they were being put back; nothing was changed: %v", err)
	}
	return fsError(err)
}

func (r *Runtime) pinUndo(ctx context.Context, rec undoRecord) error {
	for _, repo := range rec.Repos {
		in := fmt.Sprintf("create %s%s/before %s\ncreate %s%s/after %s\n", undoRefs, rec.ID, repo.Before, undoRefs, rec.ID, repo.After)
		if _, _, err := r.gitOK(ctx, repo.Top, []byte(in), 4096, "-c", "core.hooksPath=/dev/null", "update-ref", "--no-deref", "--stdin"); err != nil {
			return err
		}
	}
	return nil
}

// unpinUndo 去掉一次撤回留着的树；去不掉只是多占一点地方。
func (r *Runtime) unpinUndo(ctx context.Context, rec undoRecord) {
	for _, repo := range rec.Repos {
		in := fmt.Sprintf("delete %s%s/before\ndelete %s%s/after\n", undoRefs, rec.ID, undoRefs, rec.ID)
		if _, _, err := r.gitOK(ctx, repo.Top, []byte(in), 4096, "-c", "core.hooksPath=/dev/null", "update-ref", "--no-deref", "--stdin"); err != nil {
			r.log.Debug("could not drop the trees of an undo", "repo", repo.Top, "err", err)
		}
	}
}

// settleUndo 把写到一半的撤回或恢复退回去：还是写入后样子的换回原来的，已经被别人改过的不碰，列在 left 里。
// 做不完时日志留着，下次再做；在那之前不接受新的撤回。
func (r *Runtime) settleUndo(ctx context.Context, st *undoState) (left []apigen.TurnUndoSelection, err error) {
	job := st.Job
	if job == nil {
		return nil, nil
	}
	for i, repo := range job.Repos {
		if _, err := os.Lstat(filepath.Join(repo.Top, ".git")); errors.Is(err, fs.ErrNotExist) {
			continue // 仓库已经不在了
		}
		kept, err := r.settleRepo(ctx, repo, job.ID, job.Writes[i])
		if err != nil {
			return nil, fmt.Errorf("put %s back: %w", repo.Top, err)
		}
		if len(kept) > 0 {
			left = append(left, undoSelection(repo.Mount, kept))
		}
	}
	next := *st
	next.Job = nil
	if err := r.writeUndoState(next); err != nil {
		return nil, fsError(err)
	}
	*st = next
	r.unpinUndo(ctx, job.undoRecord)
	return left, nil
}

func (r *Runtime) settleRepo(ctx context.Context, repo undoRecordRepo, id string, jobs undoRepoJobs) (kept []string, err error) {
	root, err := os.OpenRoot(repo.Top)
	if err != nil {
		return nil, fsError(err)
	}
	for _, t := range jobs.Temps {
		if t != "" {
			// 删不掉只是留下一个多余的文件（或者它所在的目录已经被换掉），不该挡着把主人的文件退回去
			if err := root.Remove(t); err != nil && !errors.Is(err, fs.ErrNotExist) {
				r.log.Warn("could not remove a temporary file of an undo", "repo", repo.Top, "path", t, "err", err)
			}
		}
	}
	root.Close()
	tree, reason := r.captureTree(ctx, repo.Top)
	if reason != "" {
		return nil, fmt.Errorf("could not read the working tree: %s", reason)
	}
	now, err := r.treeEntries(ctx, repo.Top, tree)
	if err != nil {
		return nil, err
	}
	var back []undoChange
	for _, c := range jobs.Changes {
		switch now[c.Path] {
		case c.From:
		case c.To:
			back = append(back, undoChange{Path: c.Path, From: c.To, To: c.From})
		default:
			kept = append(kept, c.Path)
		}
	}
	var prints map[string]fs.FileInfo
	for { // 有的挡着别的：去掉之后重新核对剩下的
		var bad map[string]apigen.TurnUndoItemReason
		if bad, prints, err = r.undoBlocks(ctx, repo.Top, tree, back); err != nil {
			return nil, err
		}
		if len(bad) == 0 {
			break
		}
		kept = append(kept, slices.Collect(maps.Keys(bad))...)
		back = slices.DeleteFunc(back, func(c undoChange) bool { return bad[c.Path] != "" })
	}
	slices.Sort(kept)
	if len(back) == 0 {
		return kept, nil
	}
	perm := map[string]fs.FileMode{}
	for _, f := range repo.Files {
		maps.Copy(perm, f.Perm)
	}
	w, err := r.newUndoWriter(ctx, repo.Top, repo.Before, back, prints, perm)
	if err != nil {
		return nil, err
	}
	defer w.close()
	w.name(id + "-back")
	if err := w.place(); err != nil {
		return nil, err
	}
	return kept, w.commit()
}

// finishTurnUndo 在 orbd 启动时、agent 之前调用：退回上次被杀时写到一半的，并记下来告诉主人。
func (r *Runtime) finishTurnUndo(ctx context.Context) error {
	defer r.lockUndo()()
	st, err := r.readUndoState()
	if err != nil {
		return err
	}
	return r.recoverUndo(ctx, &st)
}

func (r *Runtime) recoverUndo(ctx context.Context, st *undoState) error {
	job := st.Job
	if job == nil {
		return nil
	}
	left, err := r.settleUndo(ctx, st)
	if err != nil {
		return err
	}
	if left == nil {
		left = []apigen.TurnUndoSelection{}
	}
	st.Interrupted = &apigen.TurnUndoInterrupted{At: job.At, Turns: job.Turns, Restore: job.Restore != "", Left: left}
	r.log.Info("put back files of an interrupted undo", "turns", job.Turns, "left", left)
	return fsErrorOrNil(r.writeUndoState(*st))
}

func fsErrorOrNil(err error) error {
	if err == nil {
		return nil
	}
	return fsError(err)
}

func undoSelection(mount string, paths []string) apigen.TurnUndoSelection {
	s := apigen.TurnUndoSelection{Paths: paths}
	if mount != "" {
		s.Mount = &mount
	}
	return s
}
