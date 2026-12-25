package orbdrt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
	"github.com/Lynricsy/Oryn/internal/gitindex"
)

// 放回之前与续做之前的核对：凡是不能确定来自留存或放回之前的内容，都当成主人或 agent 的，不覆盖。

// realDirs 确认 home 到 dir 的每一级（在的话）都是真目录：路径上有链接时，放回会落到链接那头。
func realDirs(home, dir string) error {
	rel, err := filepath.Rel(home, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return errf(http.StatusConflict, "keep_path_blocked", "%s is outside the home directory", dir)
	}
	for d := dir; d != home; d = filepath.Dir(d) {
		if st, err := os.Lstat(d); err == nil && !st.IsDir() {
			return errf(http.StatusConflict, "keep_path_blocked", "%s is not a directory here", d)
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return fsError(err)
		}
	}
	return nil
}

// gitDirInside 确认 git 要改写的文件都在这个仓库自己的 git 目录里。git 会顺着其中的符号链接写：refs 是链接时，更新分支改的是
// 链接那头的仓库。
func (r *Runtime) gitDirInside(ctx context.Context, top string) error {
	blocked := func(p string) error {
		return errf(http.StatusConflict, "keep_path_blocked", "%s is a symbolic link", p)
	}
	isLink := func(p string) (bool, error) {
		st, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fsError(err)
		}
		return st.Mode()&fs.ModeSymlink != 0, nil
	}
	if link, err := isLink(filepath.Join(top, ".git")); err != nil {
		return err
	} else if link {
		return blocked(filepath.Join(top, ".git"))
	}
	out, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return err
	}
	dirs := strings.Split(strings.TrimSpace(string(out)), "\n")
	slices.Sort(dirs)
	for _, dir := range slices.Compact(dirs) {
		for _, name := range []string{"index", "config", "packed-refs", "shallow", "FETCH_HEAD", "modules"} {
			if link, err := isLink(filepath.Join(dir, name)); err != nil {
				return err
			} else if link {
				return blocked(filepath.Join(dir, name))
			}
		}
		for _, name := range []string{"refs", "logs"} {
			err := filepath.WalkDir(filepath.Join(dir, name), func(p string, d fs.DirEntry, err error) error {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				if err != nil {
					return fsError(err)
				}
				if d.Type()&fs.ModeSymlink != 0 {
					return blocked(p)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func removedPaths(list []apigen.KeptChange) map[string]bool {
	out := map[string]bool{}
	for _, c := range list {
		if c.Status == apigen.KeptChangeStatusDeleted {
			out[c.Path] = true
		}
	}
	return out
}

// notDirAbove 是 path 的上级路径里第一个不是目录的（文件或符号链接）；没有时为空。
func (p *restorer) notDirAbove(path string) (string, error) {
	parts := strings.Split(path, "/")
	for i := 1; i < len(parts); i++ {
		dir := strings.Join(parts[:i], "/")
		st, err := os.Lstat(filepath.Join(p.top, filepath.FromSlash(dir)))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fsError(err)
		}
		if !st.IsDir() {
			return dir, nil
		}
	}
	return "", nil
}

// inTheWay 找出挡着新增 path 的东西：同名的文件、装着别的文件的同名目录，或上级路径是文件、符号链接。leaving 是会一起移走的。
func (p *restorer) inTheWay(path string, leaving map[string]bool) (string, error) {
	if dir, err := p.notDirAbove(path); err != nil {
		return "", err
	} else if leaving[dir] {
		return "", nil
	} else if dir != "" {
		return dir, nil
	}
	file := filepath.Join(p.top, filepath.FromSlash(path))
	st, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fsError(err)
	}
	if !st.IsDir() {
		return path, nil
	}
	found := ""
	err = filepath.WalkDir(file, func(f string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(p.top, f)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); !leaving[rel] {
			found = rel
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", fsError(err)
	}
	return found, nil
}

// hiddenEdits 是 git status 看不到的改动：标了 assume-unchanged 或 skip-worktree 的文件，内容与暂存区不同。
func (p *restorer) hiddenEdits(ctx context.Context) ([]string, error) {
	res, err := p.r.gitLong(ctx, p.top, nil, nil, "ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range gitdiff.NULFields(res.out) {
		if len(f) < 3 || f[0] != 'S' && (f[0] < 'a' || f[0] > 'z') {
			continue
		}
		path := f[2:]
		st, err := os.Lstat(filepath.Join(p.top, filepath.FromSlash(path)))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue // 稀疏检出里没有取出来的
		}
		if err != nil {
			return nil, fsError(err)
		}
		if !st.Mode().IsRegular() {
			out = append(out, path)
			continue
		}
		want, err := p.git(ctx, "rev-parse", ":0:"+path)
		if err != nil {
			return nil, err
		}
		have, err := p.git(ctx, "hash-object", "--path="+path, "--", filepath.Join(p.top, filepath.FromSlash(path)))
		if err != nil {
			return nil, err
		}
		if have != want {
			out = append(out, path)
		}
	}
	return out, nil
}

// notKept 从新环境没暂存的改动里去掉内容与留存相同的（记在 same），返回其余的。只写对象，不碰暂存区。
func (p *restorer) notKept(ctx context.Context, loose []string) ([]string, error) {
	want := keepWant(p.k)
	if len(want) == 0 {
		return loose, nil
	}
	gitDir, err := p.git(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.r.tmpDir(), 0o700); err != nil {
		return nil, fsError(err)
	}
	dir, err := os.MkdirTemp(p.r.tmpDir(), "keep-")
	if err != nil {
		return nil, fsError(err)
	}
	defer os.RemoveAll(dir)
	idx := filepath.Join(dir, "index")
	if err := gitindex.Copy(filepath.Join(gitDir, "index"), idx); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fsError(err)
	}
	env := map[string]string{"GIT_INDEX_FILE": idx}
	if err := p.stage(ctx, env, loose); err != nil {
		return nil, err
	}
	res, err := p.r.gitLong(ctx, p.top, env, nil, "write-tree")
	if err != nil {
		return nil, err
	}
	p.before.Index = strings.TrimSpace(string(res.out))
	diff, _, err := p.r.diffNames(ctx, p.top, p.before.Index, want[0])
	if err != nil {
		return nil, err
	}
	differs := map[string]bool{}
	for _, d := range diff {
		differs[d.Path] = true
	}
	var rest []string
	for _, f := range loose {
		if differs[f] {
			rest = append(rest, f)
		}
	}
	if len(rest) == 0 {
		p.same = loose
	}
	return rest, nil
}

func (p *restorer) stage(ctx context.Context, env map[string]string, paths []string) error {
	_, err := p.r.gitLong(ctx, p.top, env, []byte(strings.Join(paths, "\x00")+"\x00"),
		"--literal-pathspecs", "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// stageSame 把内容相同的先放进暂存区：read-tree 看到暂存区里已经是留存的内容，就不动这些文件，也不当成会被盖掉的。
func (p *restorer) stageSame(ctx context.Context) error {
	if len(p.same) == 0 {
		return nil
	}
	if err := p.stage(ctx, nil, p.same); err != nil {
		return err
	}
	if tree, err := p.git(ctx, "write-tree"); err != nil {
		return err
	} else if tree != p.before.Index {
		return errf(http.StatusConflict, "keep_files_changed", "files in %s changed while the code was being put back", p.top)
	}
	return nil
}

// putSame 在退回之后把内容相同的文件放回工作区：它们在放回之前就在。
func (p *restorer) putSame(ctx context.Context) error {
	if len(p.same) == 0 {
		return nil
	}
	kept := map[string]bool{}
	res, err := p.r.gitLong(ctx, p.top, nil, nil, "ls-tree", "-r", "-z", "--name-only", keepWant(p.k)[0])
	if err != nil {
		return err
	}
	for _, f := range gitdiff.NULFields(res.out) {
		kept[f] = true
	}
	var write []string
	for _, f := range p.same {
		if kept[f] {
			write = append(write, f)
		} else if err := os.Remove(filepath.Join(p.top, filepath.FromSlash(f))); err != nil && !errors.Is(err, fs.ErrNotExist) { // 放回之前就删掉了的
			return fsError(err)
		}
	}
	if len(write) == 0 {
		return nil
	}
	_, err = p.r.gitLong(ctx, p.top, nil, []byte(strings.Join(write, "\x00")+"\x00"),
		"--literal-pathspecs", "restore", "--worktree", "--source="+keepWant(p.k)[0], "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// readBefore 记下放回之前的样子。
func (p *restorer) readBefore(ctx context.Context) (err error) {
	b := &p.before
	if b.HeadRef, err = p.headRef(ctx); err != nil {
		return err
	}
	if b.Head, err = p.rev(ctx, "HEAD^{commit}"); err != nil {
		return err
	}
	if b.From = b.Head; b.From == "" {
		if b.From, err = p.r.emptyTree(ctx, p.top); err != nil {
			return err
		}
	}
	if p.k.Branch != nil {
		if b.Branch, err = p.rev(ctx, "refs/heads/"+*p.k.Branch); err != nil {
			return err
		}
	}
	return nil
}

// pinBefore 用 ref 指着原来的提交：放回之后仍然找得到。
func (p *restorer) pinBefore(ctx context.Context) error {
	for _, sha := range []string{p.before.Head, p.before.Branch} {
		if sha == "" {
			continue
		}
		if _, err := p.git(ctx, "update-ref", "--no-deref", p.ref+"before/"+sha, sha); err != nil {
			return err
		}
	}
	return nil
}

func (p *restorer) headRef(ctx context.Context) (string, error) {
	res, err := p.r.git(ctx, p.top, nil, 4<<10, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", err
	}
	if res.code > 1 {
		return "", gitFailure("symbolic-ref", res)
	}
	return strings.TrimSpace(string(res.out)), nil
}

// untouched 报告从放回开始到现在，仓库里除了放回写下的（可能只写了一半）没有别的变化：HEAD、分支、暂存区与每个文件都只能是
// 放回之前的样子或留存的样子。
func (p *restorer) untouched(ctx context.Context) (bool, error) {
	want := keepWant(p.k)
	if len(want) == 0 {
		return true, nil
	}
	gitDir, err := p.git(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false, err
	}
	if gitOperation(gitDir) != nil {
		return false, nil
	}
	if ok, err := p.refsUntouched(ctx); err != nil || !ok {
		return false, err
	}
	if ok, err := p.indexUntouched(ctx, want[0]); err != nil || !ok {
		return false, err
	}
	return p.filesUntouched(ctx, want[0])
}

func (p *restorer) refsUntouched(ctx context.Context) (bool, error) {
	kept, target := "", ""
	if p.k.Head != nil {
		kept = *p.k.Head
	}
	ref, err := p.headRef(ctx)
	if err != nil {
		return false, err
	}
	head, err := p.rev(ctx, "HEAD^{commit}")
	if err != nil {
		return false, err
	}
	if head != p.before.Head && head != kept {
		return false, nil
	}
	if p.k.Branch != nil {
		target = "refs/heads/" + *p.k.Branch
		cur, err := p.rev(ctx, target)
		if err != nil {
			return false, err
		}
		if cur != p.before.Branch && cur != kept {
			return false, nil
		}
	}
	return ref == p.before.HeadRef || ref == target, nil
}

func (p *restorer) indexUntouched(ctx context.Context, want string) (bool, error) {
	res, err := p.r.git(ctx, p.top, nil, 4<<10, "write-tree")
	if err != nil {
		return false, err
	}
	if res.code != 0 { // 有没解决的冲突等
		return false, nil
	}
	cur := strings.TrimSpace(string(res.out))
	empty, err := p.r.emptyTree(ctx, p.top)
	if err != nil {
		return false, err
	}
	index, err := p.keptIndex(ctx)
	if err != nil {
		return false, err
	}
	known := []string{p.before.From, p.before.Index, want, index}
	if p.k.Head != nil {
		known = append(known, *p.k.Head)
	} else if cur == empty {
		return true, nil
	}
	for _, k := range known {
		if k == "" {
			continue
		}
		tree, err := p.git(ctx, "rev-parse", k+"^{tree}")
		if err != nil {
			return false, err
		}
		if tree == cur {
			return true, nil
		}
	}
	return false, nil
}

func (p *restorer) filesUntouched(ctx context.Context, want string) (bool, error) {
	list, _, err := p.r.diffNames(ctx, p.top, p.before.From, want)
	if err != nil {
		return false, err
	}
	fromDiff, err := p.differs(ctx, p.before.From)
	if err != nil {
		return false, err
	}
	wantDiff, err := p.differs(ctx, want)
	if err != nil {
		return false, err
	}
	leaving, listed := removedPaths(list), map[string]bool{}
	for _, c := range list {
		listed[c.Path] = true
	}
	for f := range wantDiff {
		if !listed[f] { // 留存里没动过的文件，现在不一样了
			return false, nil
		}
	}
	for _, c := range list {
		file := filepath.Join(p.top, filepath.FromSlash(c.Path))
		if link, err := p.notDirAbove(c.Path); err != nil {
			return false, err
		} else if link != "" { // 上级不是目录：文件不在这里，挡着的那个要么本来就有、要么来自留存（在 list 里，另外核对）
			if !listed[link] {
				return false, nil
			}
			continue
		}
		if c.Status != apigen.KeptChangeStatusDeleted {
			if !wantDiff[c.Path] {
				continue
			}
			if c.Status == apigen.KeptChangeStatusAdded {
				in, err := p.inTheWay(c.Path, leaving)
				if err != nil {
					return false, err
				}
				if in == "" {
					continue
				}
				if in != c.Path {
					return false, nil
				}
			}
		}
		st, err := os.Lstat(file)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return false, fsError(err)
		}
		if c.Status != apigen.KeptChangeStatusAdded && !fromDiff[c.Path] {
			continue // 还是放回之前的
		}
		if c.Status == apigen.KeptChangeStatusDeleted {
			if st.IsDir() { // 它的位置上已经是留存里的目录，里面的文件另外核对
				continue
			}
			return false, nil
		}
		if half, err := p.halfWritten(ctx, want, c.Path, st); err != nil || !half {
			return false, err
		}
	}
	return true, nil
}

// differs 是工作区里与提交（或树）rev 不同的路径，含不在了的；按内容比，不受 assume-unchanged 之类的标记影响。
func (p *restorer) differs(ctx context.Context, rev string) (map[string]bool, error) {
	if err := os.MkdirAll(p.r.tmpDir(), 0o700); err != nil {
		return nil, fsError(err)
	}
	dir, err := os.MkdirTemp(p.r.tmpDir(), "keep-")
	if err != nil {
		return nil, fsError(err)
	}
	defer os.RemoveAll(dir)
	env := map[string]string{"GIT_INDEX_FILE": filepath.Join(dir, "index")}
	if _, err := p.r.gitLong(ctx, p.top, env, nil, "read-tree", rev); err != nil {
		return nil, err
	}
	if _, err := p.r.gitLong(ctx, p.top, env, nil, "update-index", "-q", "--refresh"); err != nil && ctx.Err() != nil {
		return nil, err // 有不同的文件时以非零退出
	}
	res, err := p.r.gitLong(ctx, p.top, env, nil, "diff-files", "--name-only", "-z", "--ignore-submodules=all")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, f := range gitdiff.NULFields(res.out) {
		out[f] = true
	}
	return out, nil
}

// halfWritten 报告文件是不是留存内容的开头一段：git 写到一半被杀的样子。
func (p *restorer) halfWritten(ctx context.Context, want, path string, st fs.FileInfo) (bool, error) {
	if !st.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(filepath.Join(p.top, filepath.FromSlash(path)))
	if err != nil {
		return false, fsError(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := p.r.gitLongCmd(ctx, p.top, nil, "cat-file", "--filters", want+":"+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	same, err := isPrefix(f, out)
	cancel()
	_ = cmd.Wait()
	return same, err
}

// isPrefix 报告 a 的全部内容是不是 b 的开头一段。
func isPrefix(a, b io.Reader) (bool, error) {
	x, y := make([]byte, 32<<10), make([]byte, 32<<10)
	r := bufio.NewReader(a)
	for {
		n, err := io.ReadFull(r, x)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return false, err
		}
		if n == 0 {
			return true, nil
		}
		if _, err := io.ReadFull(b, y[:n]); err != nil || !bytes.Equal(x[:n], y[:n]) {
			return false, nil
		}
	}
}

// checkedOut 是正被某个工作树使用的分支：挪动它会让那个工作树凭空多出改动。
func (p *restorer) checkedOut(ctx context.Context) (map[string]bool, error) {
	res, err := p.r.gitLong(ctx, p.top, nil, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for line := range strings.Lines(string(res.out)) {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(line), "branch "); ok {
			out[ref] = true
		}
	}
	return out, nil
}

// branchPart 把一个目录名变成能用在分支名里的一段。
func branchPart(s string) string {
	s = strings.Map(func(r rune) rune {
		if r <= ' ' || r == 0x7f || strings.ContainsRune(`~^:?*[\/`, r) {
			return '-'
		}
		return r
	}, strings.ToValidUTF8(s, "-"))
	for _, bad := range []string{"..", "@{"} {
		s = strings.ReplaceAll(s, bad, "-")
	}
	s = strings.TrimSuffix(strings.TrimRight(s, "."), ".lock")
	if s == "" {
		return "copy"
	}
	return s
}
