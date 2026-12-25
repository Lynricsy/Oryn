package orbdrt

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
)

// 把留存的代码放回新环境里的仓库。先把对象与 refs/oryn/kept/<id>/* 导入（不影响任何分支与文件），再按方式处理：没有冲突时
// 恢复成原来的样子；远端有新提交、工作区已有改动等情况下什么也不改，由主人选。

const keptRefs = "refs/oryn/kept/"

func (r *Runtime) handleKeepRestore(w http.ResponseWriter, req *http.Request) {
	res, err := r.keepRestore(req.Context(), req.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (r *Runtime) keepRestore(ctx context.Context, body io.Reader) (res apigen.KeptRestoreResult, err error) {
	tr := tar.NewReader(body)
	h, err := tr.Next()
	if err != nil || h.Name != "meta.json" {
		return res, badRequest("meta.json must come first")
	}
	var meta apigen.OrbKeepRestoreMeta
	if err := json.NewDecoder(tr).Decode(&meta); err != nil {
		return res, badRequest("invalid meta.json: %v", err)
	}
	k := meta.Repo
	if !validThreadID(meta.ID) || !filepath.IsLocal(filepath.FromSlash(k.Path)) || !meta.Mode.Valid() {
		return res, badRequest("invalid request")
	}
	for _, s := range append(keepWant(k), k.Bases...) {
		if !shaRE.MatchString(s) {
			return res, badRequest("invalid object id")
		}
	}
	if k.Branch != nil { // 之后会拿它拼文件路径（dropLocks）
		if res2, err := r.git(ctx, r.home, nil, 4<<10, "check-ref-format", "refs/heads/"+*k.Branch); err != nil {
			return res, err
		} else if res2.code != 0 {
			return res, badRequest("invalid branch name")
		}
	}
	r.syncs.mu.Lock()
	defer r.syncs.mu.Unlock()
	compare := meta.Mode == apigen.KeptRestoreModeCompare // 只往仓库里加对象，别的都不写
	var top string
	if compare {
		var empty bool
		if top, empty, err = r.keepExisting(ctx, k); err == nil && top == "" { // 仓库不在，没有可比的
			res.State = apigen.KeptRestoreResultStateReady
			if !empty { // 目录里另有文件，放回不会盖掉它们
				res.State, res.Reason, res.InPlace = apigen.KeptRestoreResultStateChoose, new(apigen.Dirty), new(false)
			}
			_, err = io.Copy(io.Discard, body)
			return res, err
		}
	} else if err = r.finishKeepRestore(ctx, false); err == nil {
		top, err = r.keepTarget(ctx, k)
	}
	if err != nil {
		return res, err
	}
	gd, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return res, err
	}
	gitDir := strings.TrimSpace(string(gd))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return res, badRequest("read body: %v", err)
		}
		if oid, ok := strings.CutPrefix(h.Name, "lfs/"); ok {
			if len(oid) != 64 || !shaRE.MatchString(oid) {
				return res, badRequest("invalid entry %q", h.Name)
			}
			if compare { // 差异里只有 LFS 指针
				continue
			}
			if err := writeLfsObject(lfsObjectPath(gitDir, oid), tr); err != nil {
				return res, fsError(err)
			}
			continue
		}
		if err := r.indexPack(ctx, top, tr); err != nil {
			return res, err
		}
	}
	if err := r.keepConnected(ctx, top, k); err != nil {
		return res, err
	}
	p := &restorer{r: r, top: top, id: meta.ID, k: k, ref: keptRefs + meta.ID + "/"}
	if compare {
		return p.compare(ctx)
	}
	if err := p.importRefs(ctx); err != nil {
		return res, err
	}
	if done, err := r.revParse(ctx, top, p.ref+"applied"); err != nil {
		return res, err
	} else if done != "" { // 上一次的应答没送到
		return apigen.KeptRestoreResult{State: apigen.KeptRestoreResultStateRestored, Branch: k.Branch}, nil
	}
	// 从这里开始改动仓库：控制面断开也做完；orbd 中途被杀的，启动时接着做完（finishKeepRestore）
	return p.run(context.WithoutCancel(ctx), meta.Mode)
}

// keepJournal 是正在放回的一份：内容此时都已经在仓库里，只凭它就能接着做完。
type keepJournal struct {
	ID   string                 `json:"id"`
	Top  string                 `json:"top"`
	Mode apigen.KeptRestoreMode `json:"mode"`
	Repo apigen.OrbKeepRepo     `json:"repo"`
	keepBefore
}

// keepBefore 是放回之前的样子：续做与写入前据此确认没有别人动过。
type keepBefore struct {
	From    string `json:"from,omitempty"`    // HEAD 的提交；还没有提交时是空树
	HeadRef string `json:"headRef,omitempty"` // HEAD 指着的分支；游离时为空
	Head    string `json:"head,omitempty"`    // HEAD 的提交；还没有提交时为空
	Branch  string `json:"branch,omitempty"`  // 要放回的那个分支原来的提交；没有时为空
	Index   string `json:"index,omitempty"`   // 内容与留存相同的改动先放进暂存区之后的树；没有这样的改动时为空
}

func (r *Runtime) keepJournalPath() string {
	return filepath.Join(r.home, ".oryn", "orbd", "keep-restore.json")
}

// 仅供测试：放回途中每一步之前调用，返回错误等于在那一步被杀。
var testHookKeepRestore func(step string) error

func keepStep(step string) error {
	if testHookKeepRestore != nil {
		return testHookKeepRestore(step)
	}
	return nil
}

// run 记下日志再改动仓库，做完才删。没做完的（被杀、写盘失败）留着日志，下一次接着做。
func (p *restorer) run(ctx context.Context, mode apigen.KeptRestoreMode) (apigen.KeptRestoreResult, error) {
	file := p.r.keepJournalPath()
	p.begin = func() error {
		b, err := json.Marshal(keepJournal{ID: p.id, Top: p.top, Mode: mode, Repo: p.k, keepBefore: p.before})
		if err != nil {
			return err
		}
		return writeFileAtomic(file, b, 0o600)
	}
	res, err := p.apply(ctx, mode)
	if err != nil {
		return res, err
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fsError(err)
	}
	return res, nil
}

// finishKeepRestore 接着做完上一次没做完的放回。orbd 启动时在 agent 之前调用（boot），所以 agent 不会在放回一半的工作区里干活；
// 做不完时留着日志，每次放回之前再试。中断之后有人动过这个仓库就不再续做，也不改任何东西：之后按平常的放回处理，工作区已有
// 改动时由主人选。调用方持有 r.syncs.mu 或还没有别的使用者。
func (r *Runtime) finishKeepRestore(ctx context.Context, boot bool) error {
	file := r.keepJournalPath()
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fsError(err)
	}
	st, err := os.Stat(file)
	if err != nil {
		return fsError(err)
	}
	var j keepJournal
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(j.Top, ".git")); errors.Is(err, os.ErrNotExist) {
		return os.Remove(file) // 仓库已经被删掉
	}
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return fsError(err)
	}
	err = realDirs(home, j.Top)
	if err == nil {
		err = r.gitDirInside(ctx, j.Top)
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.code == "keep_path_blocked" { // 中断之后路径或 git 目录被换成了链接
		r.log.Info("the repository was moved since putting back kept code was interrupted; left as it is", "repo", j.Top, "err", err)
		return os.Remove(file)
	} else if err != nil {
		return err
	}
	p := &restorer{r: r, top: j.Top, id: j.ID, k: j.Repo, ref: keptRefs + j.ID + "/", resume: true, before: j.keepBefore}
	if boot { // 之后的锁可能是 agent 正在用的
		if err := p.dropLocks(ctx, st.ModTime()); err != nil {
			return err
		}
	}
	if j.Mode != apigen.KeptRestoreModeBranch {
		if ok, err := p.untouched(ctx); err != nil {
			return fmt.Errorf("check %s before finishing: %w", j.Top, err)
		} else if !ok {
			r.log.Info("the repository changed since putting back kept code was interrupted; left as it is", "repo", j.Top)
			return os.Remove(file)
		}
	}
	if _, err := p.apply(ctx, j.Mode); err != nil {
		return fmt.Errorf("finish putting back code in %s: %w", j.Top, err)
	}
	r.log.Info("put back kept code that was interrupted", "repo", j.Top)
	return os.Remove(file)
}

// dropLocks 删掉被杀的 git 留下的锁：只删放回开始之后出现的。
func (p *restorer) dropLocks(ctx context.Context, since time.Time) error {
	gitDir, err := p.git(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	common, err := p.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	drop := func(dir string, names ...string) error { // os.Root：不顺着链接走到 git 目录外面
		root, err := os.OpenRoot(dir)
		if err != nil {
			return fsError(err)
		}
		defer root.Close()
		for _, n := range names {
			if st, err := root.Lstat(n); err == nil && !st.ModTime().Before(since) {
				if err := root.Remove(n); err != nil {
					return fsError(err)
				}
			}
		}
		return nil
	}
	if err := drop(gitDir, "index.lock", "HEAD.lock"); err != nil {
		return err
	}
	shared := []string{"config.lock", "packed-refs.lock"}
	if p.k.Branch != nil {
		shared = append(shared, filepath.Join("refs", "heads", filepath.FromSlash(*p.k.Branch)+".lock"))
	}
	return drop(common, shared...)
}

func writeLfsObject(dst string, src io.Reader) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".kept-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), dst)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// keepExisting 是新环境里已有的那个仓库；不在时 top 为空，empty 报告那个位置是不是没有别的文件。
func (r *Runtime) keepExisting(ctx context.Context, k apigen.OrbKeepRepo) (top string, empty bool, err error) {
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return "", false, err
	}
	dir := filepath.Join(home, filepath.FromSlash(k.Path))
	if err := realDirs(home, dir); err != nil {
		return "", false, err
	}
	list, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, fsError(err)
	}
	if !slices.ContainsFunc(list, func(e os.DirEntry) bool { return e.Name() == ".git" }) {
		return "", len(list) == 0, nil
	}
	return dir, false, r.gitDirInside(ctx, dir)
}

// keepTarget 找到要放回的仓库；子模块还没检出时先检出，新环境里没有的仓库新建一个。
func (r *Runtime) keepTarget(ctx context.Context, k apigen.OrbKeepRepo) (string, error) {
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, filepath.FromSlash(k.Path))
	if err := realDirs(home, dir); err != nil {
		return "", err
	}
	isRepo := func() bool { _, err := os.Lstat(filepath.Join(dir, ".git")); return err == nil }
	if isRepo() {
		if err := r.gitDirInside(ctx, dir); err != nil {
			return "", err
		}
		return dir, r.keepOrigin(ctx, dir, k)
	}
	if k.Submodule != nil && *k.Submodule {
		loc, err := r.locateRepo(ctx, home, filepath.Dir(dir), "", "")
		if err != nil || loc.top == "" {
			return "", errf(http.StatusConflict, "keep_no_parent", "the repository that contains %s is not here", k.Path)
		}
		if err := r.gitDirInside(ctx, loc.top); err != nil {
			return "", err
		}
		rel, err := filepath.Rel(loc.top, dir)
		if err != nil {
			return "", err
		}
		if _, err := r.gitLong(ctx, loc.top, nil, nil, "submodule", "update", "--init", "--", literal(rel)); err != nil {
			return "", err
		}
		if isRepo() {
			return dir, r.gitDirInside(ctx, dir)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fsError(err)
	}
	if _, err := r.gitLong(ctx, dir, nil, nil, "init", "--quiet"); err != nil {
		return "", err
	}
	return dir, r.keepOrigin(ctx, dir, k)
}

// keepOrigin 给刚新建（或上次新建到一半）的仓库加上远端并取回；已经有提交或远端的不动。
func (r *Runtime) keepOrigin(ctx context.Context, dir string, k apigen.OrbKeepRepo) error {
	if k.Remote == nil {
		return nil
	}
	if head, err := r.revParse(ctx, dir, "HEAD^{commit}"); err != nil || head != "" {
		return err
	}
	have, _, err := r.gitOK(ctx, dir, nil, 4<<10, "remote")
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(have)) == 0 {
		if _, err := r.gitLong(ctx, dir, nil, nil, "remote", "add", "origin", "--", *k.Remote); err != nil {
			return err
		}
	}
	if len(k.Bases) > 0 { // 取回失败时由 keepConnected 报出来
		_, _ = r.gitLong(ctx, dir, nil, nil, "fetch", "--quiet", "--no-write-fetch-head", "origin")
	}
	return nil
}

func (r *Runtime) indexPack(ctx context.Context, top string, src io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, syncGitTimeout)
	defer cancel()
	cmd := r.gitLongCmd(ctx, top, nil, "index-pack", "--stdin")
	cmd.Stdin = src
	var stderr tailBuffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errf(http.StatusInternalServerError, "git_failed", "git index-pack: %s", strings.TrimSpace(stderr.String()))
	}
	return nil
}

// keepConnected 确认留存依赖的提交都在；远端改写过历史时按编号再取一次。
func (r *Runtime) keepConnected(ctx context.Context, top string, k apigen.OrbKeepRepo) error {
	want := keepWant(k)
	if len(want) == 0 {
		return nil
	}
	check := func() error {
		in := []byte(strings.Join(want, "\n") + "\n")
		remotes, err := r.remoteTips(ctx, top)
		if err != nil {
			return err
		}
		_, err = r.gitLong(ctx, top, nil, append(in, negate(remotes)...), "rev-list", "--objects", "--quiet", "--stdin")
		return err
	}
	err := check()
	if err == nil || len(k.Bases) == 0 {
		return err
	}
	args := []string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head"}
	if out, _, err := r.gitOK(ctx, top, nil, 4<<10, "rev-parse", "--is-shallow-repository"); err == nil && strings.TrimSpace(string(out)) == "true" {
		args = append(args, "--depth=1") // 浅克隆：只补这几个提交，不取回全部历史
	}
	if _, ferr := r.gitLong(ctx, top, nil, nil, append(append(args, "origin"), k.Bases...)...); ferr == nil {
		if err = check(); err == nil {
			return nil
		}
	}
	return errf(http.StatusConflict, "keep_base_missing", "commits this copy builds on are no longer available from the remote: %v", err)
}

var errCollision = errors.New("ignored files are in the way")

type restorer struct {
	r   *Runtime
	top string
	id  string
	k   apigen.OrbKeepRepo
	ref string // refs/oryn/kept/<id>/
	res apigen.KeptRestoreResult
	// begin 在第一处改动之前调用（记下日志）；resume 为真表示接着上一次没做完的做：每一步都可以重复。
	begin  func() error
	resume bool
	before keepBefore
	// same 是新环境里已有的改动中内容与留存一样的：项目 setup 每次都会生成的文件多半如此，不算冲突。
	same []string
}

func (p *restorer) start() error {
	if p.begin == nil {
		return nil
	}
	return errors.Join(p.begin(), keepStep("begin"))
}

func (p *restorer) git(ctx context.Context, args ...string) (string, error) {
	res, err := p.r.gitLong(ctx, p.top, nil, nil, args...)
	return strings.TrimSpace(string(res.out)), err
}

// importRefs 保住导入的对象，也让 agent 能找到它们。
func (p *restorer) importRefs(ctx context.Context) error {
	var in strings.Builder
	set := func(name, sha string) { in.WriteString("update " + p.ref + name + " " + sha + "\n") }
	if p.k.Head != nil {
		set("head", *p.k.Head)
	}
	if p.k.Snapshot != nil {
		set("snapshot", *p.k.Snapshot)
	}
	for i, f := range p.k.Refs {
		set(string(f.Kind)+"/"+strconv.Itoa(i), f.Sha)
	}
	_, err := p.r.gitLong(ctx, p.top, nil, []byte(in.String()), "update-ref", "--no-deref", "--stdin")
	return err
}

func (p *restorer) rev(ctx context.Context, name string) (string, error) {
	return p.r.revParse(ctx, p.top, name)
}

// contains 报告提交 b 是否包含 a。
func (p *restorer) contains(ctx context.Context, a, b string) (bool, error) {
	res, err := p.r.git(ctx, p.top, nil, 4<<10, "merge-base", "--is-ancestor", a, b)
	if err != nil {
		return false, err
	}
	if res.code > 1 {
		return false, gitFailure("merge-base", res)
	}
	return res.code == 0, nil
}

func (p *restorer) apply(ctx context.Context, mode apigen.KeptRestoreMode) (apigen.KeptRestoreResult, error) {
	p.res.State = apigen.KeptRestoreResultStateRestored
	if p.resume && mode != apigen.KeptRestoreModeBranch {
		if err := p.inPlace(ctx); err != nil {
			return p.res, err
		}
	} else if mode != apigen.KeptRestoreModeBranch {
		theirs, inPlace, err := p.conflict(ctx)
		if err != nil {
			return p.res, err
		}
		if p.res.Reason != nil && (mode == apigen.KeptRestoreModeAuto || !inPlace) {
			return p.choose(ctx, theirs, inPlace)
		}
		p.res.Reason, p.res.Dirty = nil, nil
		if err := p.inPlace(ctx); err != nil {
			if errors.Is(err, errCollision) { // 什么也没改
				return p.choose(ctx, theirs, false)
			}
			return p.res, err
		}
	} else {
		if _, theirs, err := p.theirsRev(ctx); err != nil {
			return p.res, err
		} else if list, err := p.keptChanges(ctx, theirs); err != nil {
			return p.res, err
		} else {
			p.setChanges(list)
		}
		if err := p.asBranch(ctx); err != nil {
			return p.res, err
		}
	}
	if err := keepStep("refs"); err != nil {
		return p.res, err
	}
	if err := p.otherRefs(ctx); err != nil {
		return p.res, err
	}
	if err := keepStep("mark"); err != nil {
		return p.res, err
	}
	mark := keepWant(p.k)
	if len(mark) == 0 {
		return p.res, nil
	}
	_, err := p.git(ctx, "update-ref", "--no-deref", p.ref+"applied", mark[0])
	return p.res, err
}

// theirsRev 是新环境里与留存的分支对应的提交：本地同名分支，没有时是远端的。
func (p *restorer) theirsRev(ctx context.Context) (local, theirs string, err error) {
	if p.k.Branch == nil {
		return "", "", nil
	}
	if local, err = p.rev(ctx, "refs/heads/"+*p.k.Branch+"^{commit}"); err != nil || local != "" {
		return local, local, err
	}
	theirs, err = p.rev(ctx, "refs/remotes/origin/"+*p.k.Branch+"^{commit}")
	return "", theirs, err
}

// conflict 找出不能直接放回的原因（res.Reason）；inPlace 报告主人坚持时能不能照原样放回而不丢掉新环境里的内容。
func (p *restorer) conflict(ctx context.Context) (theirs string, inPlace bool, err error) {
	local, theirs, err := p.theirsRev(ctx)
	if err != nil {
		return "", false, err
	}
	st, err := p.r.gitLong(ctx, p.top, nil, nil, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=dirty")
	if err != nil {
		return "", false, err
	}
	var loose []string // 只在工作区里、没有暂存的
	for _, f := range gitdiff.NULFields(st.out) {
		if len(f) > 3 {
			if p.res.Dirty = append(p.res.Dirty, f[3:]); f[0] == ' ' || f[0] == '?' {
				loose = append(loose, f[3:])
			}
		}
	}
	if len(loose) > 0 && len(loose) == len(p.res.Dirty) {
		if p.res.Dirty, err = p.notKept(ctx, loose); err != nil {
			return "", false, err
		}
	}
	hidden, err := p.hiddenEdits(ctx)
	if err != nil {
		return "", false, err
	}
	p.res.Dirty = append(p.res.Dirty, hidden...)
	gitDir, err := p.git(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", false, err
	}
	if len(p.res.Dirty) > 0 || gitOperation(gitDir) != nil { // 变基、合并做到一半时挪动 HEAD 会弄丢它的进度
		p.res.Reason = new(apigen.Dirty)
		return theirs, false, nil
	}
	if theirs == "" || p.k.Head != nil && theirs == *p.k.Head {
		return theirs, true, nil
	}
	if p.k.Head == nil { // 原来还没有提交，新环境里已经有了
		p.res.Reason = new(apigen.Diverged)
		return theirs, false, nil
	}
	ours, err := p.contains(ctx, theirs, *p.k.Head)
	if err != nil || ours {
		return theirs, true, err
	}
	behind, err := p.contains(ctx, *p.k.Head, theirs)
	if err != nil {
		return "", false, err
	}
	p.res.Reason = new(apigen.Diverged)
	if behind {
		p.res.Reason = new(apigen.RemoteAhead)
	}
	inPlace = true
	if local != "" { // 这个分支上有只存在于新环境的提交：照原样放回会让它们没有分支指着
		n, err := p.r.countUnpushed(ctx, p.top, local)
		if err != nil {
			return "", false, err
		}
		inPlace = n == 0
	}
	return theirs, inPlace, nil
}

// base 是两边的共同起点；没有时是空树。
func (p *restorer) base(ctx context.Context, theirs string) (string, error) {
	if p.k.Head == nil {
		return p.r.emptyTree(ctx, p.top)
	}
	if theirs != "" {
		res, err := p.r.git(ctx, p.top, nil, 4<<10, "merge-base", theirs, *p.k.Head)
		if err != nil {
			return "", err
		}
		if b := strings.TrimSpace(string(res.out)); res.code == 0 && b != "" {
			return b, nil
		}
	}
	return *p.k.Head, nil
}

// keptChanges 列出留存的内容相对共同起点改了哪些文件。
func (p *restorer) keptChanges(ctx context.Context, theirs string) ([]apigen.KeptChange, error) {
	w := keepWant(p.k)
	if len(w) == 0 {
		return nil, nil
	}
	base, err := p.base(ctx, theirs)
	if err != nil {
		return nil, err
	}
	list, _, err := p.r.diffNames(ctx, p.top, base, w[0])
	return list, err
}

// compare 判断现在放不放得回去并给出差异，不动工作区、暂存区与任何 ref。
func (p *restorer) compare(ctx context.Context) (apigen.KeptRestoreResult, error) {
	theirs, inPlace, err := p.conflict(ctx)
	if err != nil {
		return p.res, err
	}
	if p.res.Reason == nil && len(keepWant(p.k)) > 0 {
		if _, err := p.plan(ctx); errors.Is(err, errCollision) {
			inPlace = false
		} else if err != nil {
			return p.res, err
		}
	}
	ready := p.res.Reason == nil
	if _, err := p.choose(ctx, theirs, inPlace); err != nil {
		return p.res, err
	}
	if ready {
		p.res.State, p.res.InPlace = apigen.KeptRestoreResultStateReady, nil
	}
	return p.res, nil
}

// choose 给出两边的差异，什么也不改。
func (p *restorer) choose(ctx context.Context, theirs string, inPlace bool) (apigen.KeptRestoreResult, error) {
	p.res.State, p.res.InPlace = apigen.KeptRestoreResultStateChoose, &inPlace
	w := keepWant(p.k)
	if len(w) == 0 {
		return p.res, nil
	}
	kept := w[0]
	base, err := p.base(ctx, theirs)
	if err != nil {
		return p.res, err
	}
	changes, _, err := p.r.diffNames(ctx, p.top, base, kept)
	if err != nil {
		return p.res, err
	}
	touched := map[string]bool{}
	for _, d := range p.res.Dirty {
		touched[d] = true
	}
	if theirs != "" {
		other, _, err := p.r.diffNames(ctx, p.top, base, theirs)
		if err != nil {
			return p.res, err
		}
		for _, c := range other {
			touched[c.Path] = true
		}
		in := []byte(theirs + "\n")
		if p.k.Head != nil {
			in = append(in, "^"+*p.k.Head+"\n"...)
		}
		if p.res.Theirs, err = p.r.commitList(ctx, p.top, in); err != nil {
			return p.res, err
		}
	}
	for i := range changes {
		if touched[changes[i].Path] {
			changes[i].Both = new(true)
		}
	}
	// 两边都改过的排在前面，截断时不会漏掉
	slices.SortStableFunc(changes, func(a, b apigen.KeptChange) int {
		return boolRank(b.Both != nil) - boolRank(a.Both != nil)
	})
	p.setChanges(changes)
	p.res.Dirty = p.res.Dirty[:min(len(p.res.Dirty), keepMaxPaths)]
	const maxPatch = 512 << 10 // 页面一次画得动的量，与配置留底的展示上限相同
	out, cut, err := p.r.gitOK(ctx, p.top, nil, maxPatch, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", base, kept)
	if err != nil {
		return p.res, err
	}
	if !cut {
		p.res.Patch = new(strings.ToValidUTF8(string(out), "\uFFFD"))
	}
	return p.res, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// inPlace 恢复成原来的样子：分支、暂存区与工作区。工作区此刻没有改动。
func (p *restorer) inPlace(ctx context.Context) error {
	want := keepWant(p.k)
	if len(want) == 0 {
		return p.start()
	}
	if p.resume { // 工作区可能只写了一半，暂存区还是原来的：全部以留存的为准
		if _, err := p.git(ctx, "read-tree", "--reset", "-u", want[0]); err != nil {
			return err
		}
		return p.head(ctx)
	}
	list, err := p.plan(ctx)
	if err != nil {
		return err
	}
	p.setChanges(list)
	if err := p.pinBefore(ctx); err != nil {
		return err
	}
	if err := p.start(); err != nil {
		return err
	}
	if err := p.stageSame(ctx); err != nil {
		return p.undo(ctx, list, err)
	}
	if _, err := p.git(ctx, "read-tree", "-m", "-u", p.before.From, want[0]); err != nil {
		return p.undo(ctx, list, err)
	}
	return p.head(ctx)
}

// plan 列出放回原位会改哪些文件，会盖掉没有跟踪的文件时返回 errCollision。不改任何东西。
func (p *restorer) plan(ctx context.Context) ([]apigen.KeptChange, error) {
	if err := p.readBefore(ctx); err != nil {
		return nil, err
	}
	// 工作区没有改动，所以挡着将要新增的文件的都是被忽略的：read-tree 会不声不响地盖掉它们，挡在上级路径的也一样
	list, _, err := p.r.diffNames(ctx, p.top, p.before.From, keepWant(p.k)[0])
	if err != nil {
		return nil, err
	}
	leaving := removedPaths(list)
	for _, c := range list {
		if c.Status != apigen.KeptChangeStatusAdded || slices.Contains(p.same, c.Path) {
			continue
		}
		in, err := p.inTheWay(c.Path, leaving)
		if err != nil {
			return nil, err
		}
		if in != "" && !slices.Contains(p.res.Dirty, in) {
			p.res.Dirty = append(p.res.Dirty, in)
		}
	}
	if len(p.res.Dirty) > 0 {
		p.res.Reason = new(apigen.Collision)
		return nil, errCollision
	}
	return list, nil
}

// undo 在写工作区失败后退回放回之前的样子（多半是写不下）。只有确认写到一半的都来自留存才退；有人同时改了文件时 git 会拒绝，
// 那些改动原样留着。
func (p *restorer) undo(ctx context.Context, list []apigen.KeptChange, cause error) error {
	var ae *apiError
	if errors.As(cause, &ae) && ae.code == "git_busy" { // 没拿到锁，一个字也没写
		return errors.Join(cause, os.Remove(p.r.keepJournalPath()))
	}
	ok, err := p.untouched(ctx)
	if err != nil {
		return errors.Join(cause, err) // 留着日志，下次再核对
	}
	if !ok {
		if err := os.Remove(p.r.keepJournalPath()); err != nil {
			return errors.Join(cause, fsError(err))
		}
		return errf(http.StatusConflict, "keep_files_changed", "files in %s changed while the code was being put back; they were left alone: %v", p.top, cause)
	}
	for _, c := range list {
		if c.Status != apigen.KeptChangeStatusAdded || slices.Contains(p.same, c.Path) {
			continue
		}
		// 上级路径可能还是放回之前的符号链接：只删真在这个位置上的文件，不顺着链接删到别处
		if in, err := p.inTheWay(c.Path, nil); err != nil {
			return errors.Join(cause, err)
		} else if in != c.Path {
			continue
		}
		if err := os.Remove(filepath.Join(p.top, filepath.FromSlash(c.Path))); err != nil {
			return errors.Join(cause, err)
		}
	}
	if _, err := p.git(ctx, "read-tree", "--reset", "-u", p.before.From); err != nil {
		return errors.Join(cause, err)
	}
	if err := p.putSame(ctx); err != nil {
		return errors.Join(cause, err)
	}
	return errors.Join(cause, os.Remove(p.r.keepJournalPath()))
}

// setChanges 记下放回了哪些文件。
func (p *restorer) setChanges(list []apigen.KeptChange) {
	p.res.Changes, p.res.ChangeCount = list[:min(len(list), keepMaxPaths)], new(len(list))
}

// head 让 HEAD、分支与暂存区回到原来的样子。
func (p *restorer) head(ctx context.Context) error {
	if err := keepStep("head"); err != nil {
		return err
	}
	switch {
	case p.k.Branch != nil:
		if p.k.Head != nil {
			if err := p.move(ctx, "refs/heads/"+*p.k.Branch, p.before.Branch); err != nil {
				return err
			}
		}
		if _, err := p.git(ctx, "symbolic-ref", "-m", "oryn: restore", "HEAD", "refs/heads/"+*p.k.Branch); err != nil {
			return err
		}
		if err := p.track(ctx, *p.k.Branch); err != nil {
			return err
		}
		p.res.Branch = p.k.Branch
	case p.k.Head != nil:
		if _, err := p.git(ctx, "update-ref", "--no-deref", "-m", "oryn: restore", "HEAD", *p.k.Head); err != nil {
			return err
		}
	}
	return p.restoreIndex(ctx)
}

// move 把分支从 old 挪到留存的提交；它已经被挪到别处时失败，不盖掉。
func (p *restorer) move(ctx context.Context, ref, old string) error {
	cur, err := p.rev(ctx, ref)
	if err != nil || cur == *p.k.Head {
		return err
	}
	if old == "" {
		old = strings.Repeat("0", len(*p.k.Head))
	}
	_, err = p.git(ctx, "update-ref", "-m", "oryn: restore", ref, *p.k.Head, old)
	return err
}

// restoreIndex 把暂存区换回原来的内容：有暂存的改动时是快照的第二个父提交，否则与 HEAD 相同。
func (p *restorer) restoreIndex(ctx context.Context) error {
	if p.k.Snapshot == nil {
		return nil
	}
	index, err := p.keptIndex(ctx)
	if err != nil {
		return err
	}
	args := []string{"read-tree", "--empty"}
	if index != "" {
		args = []string{"read-tree", index}
	} else if p.k.Head != nil {
		args = []string{"read-tree", *p.k.Head}
	}
	if _, err := p.git(ctx, args...); err != nil {
		return err
	}
	// 有改动的文件会让它以非零退出，只是刷新时间戳
	_, err = p.r.git(ctx, p.top, nil, 64<<10, "-c", "core.hooksPath=/dev/null", "update-index", "-q", "--refresh")
	return err
}

// keptIndex 是留存的暂存区；没有单独暂存的改动时为空。
func (p *restorer) keptIndex(ctx context.Context) (string, error) {
	if p.k.Snapshot == nil {
		return "", nil
	}
	parents, err := p.git(ctx, "rev-list", "--parents", "-n", "1", *p.k.Snapshot)
	if err != nil {
		return "", err
	}
	for _, s := range strings.Fields(parents)[1:] {
		if p.k.Head == nil || s != *p.k.Head {
			return s, nil
		}
	}
	return "", nil
}

// track 让分支像原来一样跟着远端同名分支。
func (p *restorer) track(ctx context.Context, branch string) error {
	if up, err := p.rev(ctx, "refs/remotes/origin/"+branch); err != nil || up == "" {
		return err
	}
	if _, err := p.git(ctx, "config", "branch."+branch+".remote", "origin"); err != nil {
		return err
	}
	_, err := p.git(ctx, "config", "branch."+branch+".merge", "refs/heads/"+branch)
	return err
}

// asBranch 不动工作区：没提交的改动做成一个提交，放进新分支。
func (p *restorer) asBranch(ctx context.Context) error {
	if !p.resume {
		if err := p.start(); err != nil {
			return err
		}
	}
	want := keepWant(p.k)
	if len(want) == 0 {
		return nil
	}
	tip := want[0]
	if p.k.Snapshot != nil {
		args := []string{"commit-tree", "--no-gpg-sign", tip + "^{tree}", "-m", "Uncommitted changes from the previous environment"}
		if p.k.Head != nil {
			args = append(args, "-p", *p.k.Head)
		}
		res, err := p.r.gitLong(ctx, p.top, syncCommitEnv, nil, args...)
		if err != nil {
			return err
		}
		tip = strings.TrimSpace(string(res.out))
	}
	name := "head"
	if p.k.Branch != nil {
		name = *p.k.Branch
	}
	b, err := p.newBranch(ctx, "restored/"+name, tip)
	p.res.Branch = &b
	return err
}

// newBranch 建一个分支；同名的已经指着 sha 时沿用，指着别的时加序号。
func (p *restorer) newBranch(ctx context.Context, name, sha string) (string, error) {
	sha, err := p.rev(ctx, sha+"^{commit}")
	if err != nil {
		return "", err
	}
	for i := 1; ; i++ {
		b := name
		if i > 1 {
			b += "-" + strconv.Itoa(i)
		}
		cur, err := p.rev(ctx, "refs/heads/"+b)
		if err != nil || cur == sha {
			return b, err
		}
		if cur == "" {
			_, err := p.git(ctx, "update-ref", "-m", "oryn: restore", "refs/heads/"+b, sha, strings.Repeat("0", len(sha)))
			return b, err
		}
	}
}

// otherRefs 放回 HEAD 之外的分支、标签、stash 与另外工作树的内容。同名分支有别的内容时另建一个，从不覆盖。
func (p *restorer) otherRefs(ctx context.Context) error {
	st, err := p.r.gitLong(ctx, p.top, nil, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil && len(bytes.TrimSpace(st.out)) > 0 {
		return err
	}
	headRef := strings.TrimSpace(string(st.out))
	inUse, err := p.checkedOut(ctx)
	if err != nil {
		return err
	}
	have, err := p.stashes(ctx)
	if err != nil {
		return err
	}
	for _, f := range slices.Backward(p.k.Refs) { // stash 由旧到新
		switch f.Kind {
		case apigen.KeptRefKindStash:
			if have[f.Sha] {
				continue
			}
			if _, err := p.git(ctx, "stash", "store", "-m", f.Name, f.Sha); err != nil {
				return err
			}
		case apigen.KeptRefKindWorktree:
			b, err := p.newBranch(ctx, "restored/worktree-"+branchPart(f.Name), f.Sha)
			if err != nil {
				return err
			}
			p.res.Created = append(p.res.Created, b)
		default:
			full := "refs/heads/" + f.Name
			if f.Kind == apigen.KeptRefKindTag {
				full = "refs/tags/" + f.Name
			}
			cur, err := p.rev(ctx, full)
			if err != nil {
				return err
			}
			if cur == f.Sha {
				continue
			}
			if cur == "" {
				if _, err := p.git(ctx, "update-ref", "-m", "oryn: restore", full, f.Sha, strings.Repeat("0", len(f.Sha))); err != nil {
					return err
				}
				if f.Kind == apigen.KeptRefKindBranch {
					if err := p.track(ctx, f.Name); err != nil {
						return err
					}
				}
				continue
			}
			if f.Kind == apigen.KeptRefKindBranch {
				if in, err := p.contains(ctx, f.Sha, cur); err != nil {
					return err
				} else if in {
					continue
				}
				if ff, err := p.contains(ctx, cur, f.Sha); err != nil {
					return err
				} else if ff && full != headRef && !inUse[full] {
					if _, err := p.git(ctx, "update-ref", "-m", "oryn: restore", full, f.Sha, cur); err != nil {
						return err
					}
					continue
				}
			}
			b, err := p.newBranch(ctx, "restored/"+f.Name, f.Sha)
			if err != nil {
				return err
			}
			p.res.Created = append(p.res.Created, b)
		}
	}
	slices.Sort(p.res.Created)
	return nil
}

func (p *restorer) stashes(ctx context.Context) (map[string]bool, error) {
	res, err := p.r.git(ctx, p.top, nil, maxGitOutput, "log", "-g", "--format=%H", "refs/stash", "--")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	if res.code == 0 {
		for _, s := range strings.Fields(string(res.out)) {
			out[s] = true
		}
	}
	return out, nil
}
