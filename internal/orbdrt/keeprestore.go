package orbdrt

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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
	r.syncs.mu.Lock()
	defer r.syncs.mu.Unlock()
	top, err := r.keepTarget(ctx, k)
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
	p := &restorer{r: r, top: top, k: k, ref: keptRefs + meta.ID + "/"}
	if err := p.importRefs(ctx); err != nil {
		return res, err
	}
	if done, err := r.revParse(ctx, top, p.ref+"applied"); err != nil {
		return res, err
	} else if done != "" { // 上一次的应答没送到
		return apigen.KeptRestoreResult{State: apigen.KeptRestoreResultStateRestored, Branch: k.Branch}, nil
	}
	// 从这里开始改动仓库：控制面断开也做完，不留一半
	return p.apply(context.WithoutCancel(ctx), meta.Mode)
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

// keepTarget 找到要放回的仓库；子模块还没检出时先检出，新环境里没有的仓库新建一个。
func (r *Runtime) keepTarget(ctx context.Context, k apigen.OrbKeepRepo) (string, error) {
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, filepath.FromSlash(k.Path))
	isRepo := func() bool { _, err := os.Lstat(filepath.Join(dir, ".git")); return err == nil }
	if isRepo() {
		return dir, nil
	}
	if k.Submodule != nil && *k.Submodule {
		loc, err := r.locateRepo(ctx, home, filepath.Dir(dir), "", "")
		if err != nil || loc.top == "" {
			return "", errf(http.StatusConflict, "keep_no_parent", "the repository that contains %s is not here", k.Path)
		}
		rel, err := filepath.Rel(loc.top, dir)
		if err != nil {
			return "", err
		}
		if _, err := r.gitLong(ctx, loc.top, nil, nil, "submodule", "update", "--init", "--", literal(rel)); err != nil {
			return "", err
		}
		if isRepo() {
			return dir, nil
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fsError(err)
	}
	if _, err := r.gitLong(ctx, dir, nil, nil, "init", "--quiet"); err != nil {
		return "", err
	}
	if k.Remote != nil {
		if _, err := r.gitLong(ctx, dir, nil, nil, "remote", "add", "origin", "--", *k.Remote); err != nil {
			return "", err
		}
		if len(k.Bases) > 0 { // 取回失败时由 keepConnected 报出来
			_, _ = r.gitLong(ctx, dir, nil, nil, "fetch", "--quiet", "origin")
		}
	}
	return dir, nil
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
	k   apigen.OrbKeepRepo
	ref string // refs/oryn/kept/<id>/
	res apigen.KeptRestoreResult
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
	if mode != apigen.KeptRestoreModeBranch {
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
	} else if err := p.asBranch(ctx); err != nil {
		return p.res, err
	}
	if err := p.otherRefs(ctx); err != nil {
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
	st, err := p.r.gitLong(ctx, p.top, nil, nil, "status", "--porcelain=v1", "-z", "--no-renames", "--ignore-submodules=dirty")
	if err != nil {
		return "", false, err
	}
	for _, f := range gitdiff.NULFields(st.out) {
		if len(f) > 3 {
			p.res.Dirty = append(p.res.Dirty, f[3:])
		}
	}
	if len(p.res.Dirty) > 0 {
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

// choose 给出两边的差异，什么也不改。
func (p *restorer) choose(ctx context.Context, theirs string, inPlace bool) (apigen.KeptRestoreResult, error) {
	p.res.State, p.res.InPlace = apigen.KeptRestoreResultStateChoose, &inPlace
	kept := ""
	if w := keepWant(p.k); len(w) > 0 {
		kept = w[0]
	}
	if kept == "" {
		return p.res, nil
	}
	base := ""
	if p.k.Head != nil {
		base = *p.k.Head
		if theirs != "" {
			res, err := p.r.git(ctx, p.top, nil, 4<<10, "merge-base", theirs, *p.k.Head)
			if err != nil {
				return p.res, err
			}
			if b := strings.TrimSpace(string(res.out)); res.code == 0 && b != "" {
				base = b
			}
		}
	}
	if base == "" {
		var err error
		if base, err = p.r.emptyTree(ctx, p.top); err != nil {
			return p.res, err
		}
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
	p.res.Changes = changes[:min(len(changes), keepMaxPaths)]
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
		return nil
	}
	cur, err := p.rev(ctx, "HEAD^{commit}")
	if err != nil {
		return err
	}
	from := cur
	if from == "" {
		if from, err = p.r.emptyTree(ctx, p.top); err != nil {
			return err
		}
	}
	// 工作区没有改动，所以将要新增却已经存在的都是被忽略的文件：read-tree 会不声不响地盖掉它们
	list, _, err := p.r.diffNames(ctx, p.top, from, want[0])
	if err != nil {
		return err
	}
	for _, c := range list {
		if _, err := os.Lstat(filepath.Join(p.top, filepath.FromSlash(c.Path))); err == nil && c.Status == apigen.KeptChangeStatusAdded {
			p.res.Dirty = append(p.res.Dirty, c.Path)
		}
	}
	if len(p.res.Dirty) > 0 {
		p.res.Reason = new(apigen.Collision)
		return errCollision
	}
	if _, err := p.git(ctx, "read-tree", "-m", "-u", from, want[0]); err != nil {
		return err
	}
	switch {
	case p.k.Branch != nil:
		if p.k.Head != nil {
			if _, err := p.git(ctx, "update-ref", "-m", "oryn: restore", "refs/heads/"+*p.k.Branch, *p.k.Head); err != nil {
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

// restoreIndex 把暂存区换回原来的内容：有暂存的改动时是快照的第二个父提交，否则与 HEAD 相同。
func (p *restorer) restoreIndex(ctx context.Context) error {
	if p.k.Snapshot == nil {
		return nil
	}
	parents, err := p.git(ctx, "rev-list", "--parents", "-n", "1", *p.k.Snapshot)
	if err != nil {
		return err
	}
	index := ""
	for _, s := range strings.Fields(parents)[1:] {
		if p.k.Head == nil || s != *p.k.Head {
			index = s
		}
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
			b, err := p.newBranch(ctx, "restored/worktree-"+f.Name, f.Sha)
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
				if _, err := p.git(ctx, "update-ref", "-m", "oryn: restore", full, f.Sha); err != nil {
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
				} else if ff && full != headRef {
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
