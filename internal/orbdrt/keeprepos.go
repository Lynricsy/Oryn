package orbdrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
	"github.com/Lynricsy/Oryn/internal/gitindex"
)

// 没推送的代码的留存（hello 特性 keep-repos）：每轮结束后控制面列出工作区里的仓库各有什么没推送（提交、stash、标签、暂存区与
// 工作区的改动，含未跟踪文件），再取一份只含增量的 pack。全程不碰用户的分支、暂存区、stash 与工作区，不跑钩子。

const (
	featureKeepRepos = "keep-repos"
	// keepSnapshotRef 保住最近一次的快照提交：下一轮的增量以它为起点。
	keepSnapshotRef = "refs/oryn/keep/snapshot"

	// 清单里列出的条数，只用于展示；内容本身不受限制。
	keepMaxCommits = 50
	keepMaxPaths   = 200
)

var (
	shaRE     = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	gitlinkRE = regexp.MustCompile(`^:\d+ 160000 `)
	addErrRE  = regexp.MustCompile(`(?m)^error: (?:open\("(.+?)"\): .*|unable to index file '(.+?)'|'(.+?)/?' does not have a commit checked out)$`)
)

func (r *Runtime) keepRepoRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /keep/repos", r.handleKeepRepos)
	mux.HandleFunc("POST /keep/repos/pack", r.handleKeepPack)
	mux.HandleFunc("GET /keep/repos/lfs", r.handleKeepLfs)
	mux.HandleFunc("POST /keep/repos/restore", r.handleKeepRestore)
}

func (r *Runtime) handleKeepRepos(w http.ResponseWriter, req *http.Request) {
	list, err := r.keepRepos(req.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apigen.OrbKeepRepoList{Repos: list})
}

// keepRepos 逐个仓库取快照。工作目录、关联仓库、~/workspace 下一层的其它仓库，以及它们里面检出了的子模块与嵌套仓库。
func (r *Runtime) keepRepos(ctx context.Context) ([]apigen.OrbKeepRepo, error) {
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return nil, err
	}
	out := []apigen.OrbKeepRepo{}
	type item struct {
		dir string
		sub bool
	}
	workdir := r.currentWorkdir()
	queue := []item{{dir: workdir}}
	for _, m := range r.readyLinkedMounts() {
		queue = append(queue, item{dir: m.Path})
	}
	ents, err := os.ReadDir(filepath.Join(home, "workspace"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range ents {
		dir := filepath.Join(home, "workspace", e.Name())
		if hasGit(dir) {
			queue = append(queue, item{dir: dir})
		}
	}
	r.syncs.mu.Lock() // 与 oryn sync 共用同步 index
	defer r.syncs.mu.Unlock()
	seen := map[string]bool{}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		loc, err := r.locateRepo(ctx, home, it.dir, "", "")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if top := repoAbove(home, it.dir); (err != nil || loc.top == "") && top != "" {
			// 仓库还在，git 打不开（文件损坏、没有权限）：照实报出来，上一份留着
			if !seen[top] {
				seen[top] = true
				out = append(out, brokenRepo(home, top, it.sub, "git cannot open this repository"))
			}
			continue
		}
		if err != nil || loc.top == "" {
			if it.dir == workdir && !emptyDir(workdir) && len(queue) == 0 && len(out) == 0 {
				rel, _ := filepath.Rel(home, workdir)
				out = append(out, sealKeepRepo(apigen.OrbKeepRepo{Path: rel, Problem: new(apigen.OrbKeepRepoProblemNotGit)}))
			}
			continue
		}
		rel, err := filepath.Rel(home, loc.top)
		if err != nil || seen[loc.top] {
			continue
		}
		seen[loc.top] = true
		linked, err := r.isLinkedWorktree(ctx, loc.top)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			out = append(out, brokenRepo(home, loc.top, it.sub, err.Error()))
			continue
		}
		if linked {
			continue // 另外的工作树随它的主仓库一起存
		}
		repo, nested, err := r.keepRepo(ctx, loc.top)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			repo = apigen.OrbKeepRepo{Problem: new(apigen.OrbKeepRepoProblemFailed), Detail: new(err.Error())}
		}
		repo.Path = filepath.ToSlash(rel)
		if it.sub {
			repo.Submodule = new(true)
		}
		out = append(out, sealKeepRepo(repo))
		for _, n := range nested {
			dir := filepath.Join(loc.top, filepath.FromSlash(n.path))
			if hasGit(dir) {
				queue = append(queue, item{dir: dir, sub: n.module})
			}
		}
	}
	return out, nil
}

// hasGit 报告目录里有没有 .git；没有权限看的也算有，由后面的步骤报出来。
func hasGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR)
}

// repoAbove 是 dir 自己或它在家目录之内的上级里最近的、有 .git 的目录。
func repoAbove(home, dir string) string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	for d := real; ; d = filepath.Dir(d) {
		if rel, err := filepath.Rel(home, d); err != nil || !filepath.IsLocal(rel) {
			return ""
		}
		if hasGit(d) {
			return d
		}
	}
}

func brokenRepo(home, top string, sub bool, why string) apigen.OrbKeepRepo {
	rel, _ := filepath.Rel(home, top)
	k := apigen.OrbKeepRepo{Path: filepath.ToSlash(rel), Problem: new(apigen.OrbKeepRepoProblemFailed), Detail: &why}
	if sub {
		k.Submodule = new(true)
	}
	return sealKeepRepo(k)
}

// brokenHead 报告解析不出提交的 HEAD 是不是坏了；刚 init、还没有提交的（或 checkout --orphan）不算。当成没有提交的话，
// 上一份好的留存会被换成没有历史的一份。
func (r *Runtime) brokenHead(ctx context.Context, top string, branch *string) (bool, error) {
	if branch == nil {
		return true, nil // 游离的 HEAD 指着一个读不出来的提交
	}
	for _, name := range []string{"refs/heads/" + *branch, "logs/refs/heads/" + *branch} {
		out, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-path", name)
		if err != nil {
			return false, err
		}
		if _, err := os.Lstat(strings.TrimSpace(string(out))); err == nil {
			return true, nil
		}
	}
	return false, nil
}

func emptyDir(dir string) bool {
	ents, err := os.ReadDir(dir)
	return err != nil || len(ents) == 0
}

// sealKeepRepo 补上空清单与标识。
func sealKeepRepo(k apigen.OrbKeepRepo) apigen.OrbKeepRepo {
	if k.Commits == nil {
		k.Commits = []apigen.KeptCommit{}
	}
	if k.Changes == nil {
		k.Changes = []apigen.KeptChange{}
	}
	if k.Skipped == nil {
		k.Skipped = []apigen.KeptSkip{}
	}
	if k.Refs == nil {
		k.Refs = []apigen.KeptRef{}
	}
	if k.Bases == nil {
		k.Bases = []string{}
	}
	if k.Lfs == nil {
		k.Lfs = []apigen.KeptLfs{}
	}
	k.Tag = ""
	b, _ := json.Marshal(k)
	sum := sha256.Sum256(b)
	k.Tag = hex.EncodeToString(sum[:16])
	return k
}

type nestedRepo struct {
	path   string
	module bool // .gitmodules 里登记的子模块
}

func (r *Runtime) isLinkedWorktree(ctx context.Context, top string) (bool, error) {
	out, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return false, err
	}
	l := strings.Split(strings.TrimSpace(string(out)), "\n")
	return len(l) == 2 && l[0] != l[1], nil
}

// keepRepo 是一个仓库此刻没有推送的内容。
func (r *Runtime) keepRepo(ctx context.Context, top string) (k apigen.OrbKeepRepo, nested []nestedRepo, err error) {
	gd, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return k, nil, err
	}
	gitDir := strings.TrimSpace(string(gd))
	k.Operation = gitOperation(gitDir)
	k.Remote = r.remoteURL(ctx, top)
	head, err := r.revParse(ctx, top, "HEAD^{commit}")
	if err != nil {
		return k, nil, err
	}
	if head != "" {
		k.Head = &head
	}
	if res, err := r.git(ctx, top, nil, 4<<10, "symbolic-ref", "--quiet", "--short", "HEAD"); err != nil {
		return k, nil, err
	} else if b := strings.TrimSpace(string(res.out)); res.code == 0 && b != "" {
		k.Branch = &b
	}
	if head == "" {
		if bad, err := r.brokenHead(ctx, top, k.Branch); err != nil {
			return k, nil, err
		} else if bad {
			return k, nil, errors.New("HEAD does not point at a readable commit")
		}
	}

	snap, unreadable, err := r.keepSnapshot(ctx, top, gitDir, head)
	if err != nil {
		return k, nil, err
	}
	var dirty bool
	if snap != "" {
		headTree := ""
		if head != "" {
			if headTree, err = r.revParse(ctx, top, head+"^{tree}"); err != nil {
				return k, nil, err
			}
		}
		if k.Changes, k.ChangeCount, nested, err = r.keepChanges(ctx, top, headTree, snap); err != nil {
			return k, nil, err
		}
		dirty = true
		k.Snapshot = &snap
	}
	mods, err := r.submodulePaths(ctx, top)
	if err != nil {
		return k, nil, err
	}
	for i := range nested {
		nested[i].module = slices.Contains(mods, nested[i].path)
	}
	for _, m := range mods {
		if !slices.ContainsFunc(nested, func(n nestedRepo) bool { return n.path == m }) {
			nested = append(nested, nestedRepo{path: m, module: true})
		}
	}

	if err := r.keepRefs(ctx, top, gitDir, &k); err != nil {
		return k, nil, err
	}
	want := keepWant(k)
	if len(want) > 0 {
		remotes, err := r.remoteTips(ctx, top)
		if err != nil {
			return k, nil, err
		}
		if err := r.keepCommits(ctx, top, &k, remotes); err != nil {
			return k, nil, err
		}
		if err := r.keepLfs(ctx, top, gitDir, &k, want, remotes); err != nil {
			return k, nil, err
		}
	}
	// 切到了一个旧提交、或停在一次没做完的操作里，也算有内容要存：不存的话新环境里会停在别的地方
	k.Clean = !dirty && k.CommitCount == 0 && len(k.Refs) == 0 && k.Operation == nil
	if k.Clean {
		return apigen.OrbKeepRepo{Clean: true}, nested, nil
	}
	ignored, err := r.keepIgnored(ctx, top)
	if err != nil {
		return k, nil, err
	}
	for _, p := range unreadable {
		k.Skipped = append(k.Skipped, apigen.KeptSkip{Path: p, Reason: apigen.KeptSkipReasonUnreadable})
	}
	for _, p := range ignored {
		k.Skipped = append(k.Skipped, apigen.KeptSkip{Path: p, Reason: apigen.KeptSkipReasonIgnored})
	}
	k.SkippedCount = len(k.Skipped)
	k.Skipped = k.Skipped[:min(len(k.Skipped), keepMaxPaths)]
	return k, nested, nil
}

// keepWant 是要存下的提交。
func keepWant(k apigen.OrbKeepRepo) []string {
	var want []string
	if k.Snapshot != nil {
		want = append(want, *k.Snapshot)
	}
	if k.Head != nil {
		want = append(want, *k.Head)
	}
	for _, f := range k.Refs {
		if !slices.Contains(want, f.Sha) {
			want = append(want, f.Sha)
		}
	}
	return want
}

// gitOperation 是进行到一半的操作。
func gitOperation(gitDir string) *apigen.OrbKeepRepoOperation {
	has := func(name string) bool {
		_, err := os.Lstat(filepath.Join(gitDir, name))
		return err == nil
	}
	switch {
	case has("rebase-merge"), has("rebase-apply") && !has("rebase-apply/applying"):
		return new(apigen.Rebase)
	case has("rebase-apply"):
		return new(apigen.Am)
	case has("MERGE_HEAD"):
		return new(apigen.Merge)
	case has("CHERRY_PICK_HEAD"):
		return new(apigen.CherryPick)
	case has("REVERT_HEAD"):
		return new(apigen.Revert)
	case has("BISECT_LOG"):
		return new(apigen.Bisect)
	}
	return nil
}

// remoteURL 是 origin 的地址，去掉写在里面的凭据。
func (r *Runtime) remoteURL(ctx context.Context, top string) *string {
	res, err := r.git(ctx, top, nil, 16<<10, "config", "--get", "remote.origin.url")
	raw := strings.TrimSpace(string(res.out))
	if err != nil || res.code != 0 || raw == "" {
		return nil
	}
	if u, err := url.Parse(raw); err == nil && u.User != nil && (u.Scheme == "http" || u.Scheme == "https") {
		u.User = nil
		raw = u.String()
	}
	return &raw
}

// keepSnapshot 把暂存区与工作区写成一个提交；两者都与 HEAD 相同时返回空串。unreadable 是没有权限读、没存进去的文件。
func (r *Runtime) keepSnapshot(ctx context.Context, top, gitDir, head string) (snap string, unreadable []string, err error) {
	tree, unreadable, err := r.keepTree(ctx, top, gitDir, head)
	if err != nil {
		return "", nil, err
	}
	headTree := ""
	if head != "" {
		if headTree, err = r.revParse(ctx, top, head+"^{tree}"); err != nil {
			return "", nil, err
		}
	} else if headTree, err = r.emptyTree(ctx, top); err != nil {
		return "", nil, err
	}
	index, err := r.indexTree(ctx, top, gitDir)
	if err != nil {
		return "", nil, err
	}
	if tree == headTree && (index == "" || index == headTree) {
		return "", unreadable, nil
	}
	commit := func(tree, msg string, parents ...string) (string, error) {
		args := []string{"commit-tree", "--no-gpg-sign", tree, "-m", msg}
		for _, p := range parents {
			if p != "" {
				args = append(args, "-p", p)
			}
		}
		res, err := r.gitLong(ctx, top, syncCommitEnv, nil, args...)
		return strings.TrimSpace(string(res.out)), err
	}
	staged := ""
	if index != "" && index != headTree {
		if staged, err = commit(index, "oryn keep index", head); err != nil {
			return "", nil, err
		}
	}
	if snap, err = commit(tree, "oryn keep snapshot", head, staged); err != nil {
		return "", nil, err
	}
	cur, err := r.revParse(ctx, top, keepSnapshotRef)
	if err != nil || cur == snap {
		return snap, unreadable, err
	}
	if _, err = r.gitLong(ctx, top, nil, nil, "update-ref", "--no-deref", keepSnapshotRef, snap); err == nil {
		r.keepReplaced(ctx, top, gitDir, cur, snap, time.Now())
	}
	return snap, unreadable, err
}

// indexTree 把暂存区写成树。在副本上写：write-tree 会改写 index 文件本身。没有暂存区，或有未解决的冲突（写不成树，冲突标记
// 在工作区里）时返回空串。
func (r *Runtime) indexTree(ctx context.Context, top, gitDir string) (string, error) {
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(r.tmpDir(), "keep-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	idx := filepath.Join(dir, "index")
	if err := gitindex.Copy(filepath.Join(gitDir, "index"), idx); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return "", err
	}
	res, err := r.gitWithEnv(ctx, top, map[string]string{"GIT_INDEX_FILE": idx}, nil, 4<<10, "-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false", "write-tree")
	if err != nil || res.code != 0 {
		return "", err
	}
	return strings.TrimSpace(string(res.out)), nil
}

func (r *Runtime) emptyTree(ctx context.Context, top string) (string, error) {
	res, err := r.gitLong(ctx, top, nil, []byte{}, "hash-object", "-t", "tree", "-w", "--stdin")
	return strings.TrimSpace(string(res.out)), err
}

// keepTree 把工作区写成树。读不了的文件跳过并报出来，不让一个文件耽误其余的。
func (r *Runtime) keepTree(ctx context.Context, top, gitDir, head string) (string, []string, error) {
	if head != "" {
		tree, err := r.syncTree(ctx, top, gitDir)
		if err == nil || ctx.Err() != nil {
			return tree, nil, err
		}
	}
	// 还没有提交，或有文件读不了：另用一份临时 index
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(r.tmpDir(), "keep-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	env := map[string]string{"GIT_INDEX_FILE": filepath.Join(dir, "index")}
	if head != "" {
		if _, err := r.gitLong(ctx, top, env, nil, "read-tree", "HEAD"); err != nil {
			return "", nil, err
		}
	}
	var bad []string
	stderr, err := r.addIgnoringErrors(ctx, top, env)
	if err != nil {
		return "", nil, err
	}
	for _, m := range addErrRE.FindAllStringSubmatch(stderr, -1) {
		if p := m[1] + m[2] + m[3]; !slices.Contains(bad, p) {
			bad = append(bad, p)
		}
	}
	sort.Strings(bad)
	res, err := r.gitLong(ctx, top, env, nil, "write-tree")
	return strings.TrimSpace(string(res.out)), bad, err
}

// addIgnoringErrors 执行 add -A --ignore-errors，返回完整的 stderr；没有一个原因认得出来时按失败处理。
func (r *Runtime) addIgnoringErrors(ctx context.Context, top string, env map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, syncGitTimeout)
	defer cancel()
	cmd := r.gitLongCmd(ctx, top, env, "add", "-A", "--ignore-errors", "--", ".")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil && !addErrRE.Match(stderr.Bytes()) {
		return "", errf(http.StatusInternalServerError, "git_failed", "git add: %s", strings.TrimSpace(stderr.String()))
	}
	return stderr.String(), nil
}

// keepChanges 列出快照相对 HEAD 改了哪些文件，以及其中的嵌套仓库。
func (r *Runtime) keepChanges(ctx context.Context, top, headTree, snap string) ([]apigen.KeptChange, int, []nestedRepo, error) {
	if headTree == "" {
		var err error
		if headTree, err = r.emptyTree(ctx, top); err != nil {
			return nil, 0, nil, err
		}
	}
	list, links, err := r.diffNames(ctx, top, headTree, snap)
	if err != nil {
		return nil, 0, nil, err
	}
	var nested []nestedRepo
	for _, p := range links {
		nested = append(nested, nestedRepo{path: p})
	}
	return list[:min(len(list), keepMaxPaths)], len(list), nested, nil
}

// diffNames 是两棵树之间改动的文件；links 是其中新的或变了的 gitlink。
func (r *Runtime) diffNames(ctx context.Context, top, from, to string) (list []apigen.KeptChange, links []string, err error) {
	res, err := r.gitLong(ctx, top, nil, nil, "diff-tree", "-r", "-z", "--no-renames", "--raw", from, to)
	if err != nil {
		return nil, nil, err
	}
	f := gitdiff.NULFields(res.out)
	list = []apigen.KeptChange{}
	for i := 0; i+1 < len(f); i += 2 {
		st := apigen.KeptChangeStatusModified
		switch f[i][len(f[i])-1] {
		case 'A':
			st = apigen.KeptChangeStatusAdded
		case 'D':
			st = apigen.KeptChangeStatusDeleted
		}
		list = append(list, apigen.KeptChange{Path: f[i+1], Status: st})
		if gitlinkRE.MatchString(f[i]) {
			links = append(links, f[i+1])
		}
	}
	return list, links, nil
}

func (r *Runtime) submodulePaths(ctx context.Context, top string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(top, ".gitmodules")); err != nil {
		return nil, nil
	}
	res, err := r.git(ctx, top, nil, 1<<20, "config", "-z", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.path$`)
	if err != nil || res.code != 0 {
		return nil, err // 1 = 没有匹配；写坏的 .gitmodules 当作没有子模块，文件本身照样存下
	}
	var out []string
	for _, kv := range gitdiff.NULFields(res.out) {
		if _, p, ok := strings.Cut(kv, "\n"); ok && filepath.IsLocal(p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// remoteTips 是远端跟踪分支指着的提交：它们以及更早的都已经在远端。
func (r *Runtime) remoteTips(ctx context.Context, top string) ([]string, error) {
	res, err := r.gitLong(ctx, top, nil, nil, "for-each-ref", "--format=%(objectname)", "refs/remotes")
	if err != nil {
		return nil, err
	}
	l := strings.Fields(string(res.out))
	slices.Sort(l)
	return slices.Compact(l), nil
}

func negate(shas []string) string {
	var b strings.Builder
	for _, s := range shas {
		b.WriteString("^" + s + "\n")
	}
	return b.String()
}

// keepRefs 找出指着没推送的提交的分支、标签、stash 与另外的工作树。
func (r *Runtime) keepRefs(ctx context.Context, top, gitDir string, k *apigen.OrbKeepRepo) error {
	res, err := r.gitLong(ctx, top, nil, nil, "rev-list", "--branches", "--tags", "--not", "--remotes")
	if err != nil {
		return err
	}
	unpushed := map[string]bool{}
	for _, s := range strings.Fields(string(res.out)) {
		unpushed[s] = true
	}
	res, err = r.gitLong(ctx, top, nil, nil, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(*objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(res.out)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if len(f) != 3 || !unpushed[f[1]] && !unpushed[f[2]] {
			continue
		}
		ref := apigen.KeptRef{Kind: apigen.KeptRefKindBranch, Sha: f[1]}
		name, isBranch := strings.CutPrefix(f[0], "refs/heads/")
		if !isBranch {
			name, ref.Kind = strings.TrimPrefix(f[0], "refs/tags/"), apigen.KeptRefKindTag
		}
		if ref.Name = name; isBranch && k.Branch != nil && name == *k.Branch {
			continue // HEAD 所在的分支单独记
		}
		k.Refs = append(k.Refs, ref)
	}
	sres, err := r.git(ctx, top, nil, maxGitOutput, "log", "-g", "--format=%H%x00%gs", "refs/stash", "--")
	if err != nil {
		return err
	}
	if sres.code == 0 { // 没有 stash 时 git 以非零退出
		for line := range strings.Lines(string(sres.out)) {
			if sha, msg, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00"); ok {
				k.Refs = append(k.Refs, apigen.KeptRef{Kind: apigen.KeptRefKindStash, Name: msg, Sha: sha})
			}
		}
	}
	return r.keepWorktrees(ctx, top, k)
}

// keepWorktrees 把另外的工作树（git worktree add）各记成一个提交：有没提交的改动时是快照，否则是它没推送的 HEAD。
func (r *Runtime) keepWorktrees(ctx context.Context, top string, k *apigen.OrbKeepRepo) error {
	res, err := r.gitLong(ctx, top, nil, nil, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	for _, f := range gitdiff.NULFields(res.out) {
		dir, ok := strings.CutPrefix(f, "worktree ")
		if !ok || filepath.Clean(dir) == filepath.Clean(top) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			continue // 目录已经删掉，只剩登记
		}
		gd, _, err := r.gitOK(ctx, dir, nil, 64<<10, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return err
		}
		head, err := r.revParse(ctx, dir, "HEAD^{commit}")
		if err != nil || head == "" {
			return err
		}
		tree, bad, err := r.keepTree(ctx, dir, strings.TrimSpace(string(gd)), head)
		if err != nil {
			return err
		}
		for _, p := range bad {
			k.Skipped = append(k.Skipped, apigen.KeptSkip{Path: filepath.Join(filepath.Base(dir), p), Reason: apigen.KeptSkipReasonUnreadable})
		}
		headTree, err := r.revParse(ctx, dir, head+"^{tree}")
		if err != nil {
			return err
		}
		sha := head
		if tree != headTree {
			c, err := r.gitLong(ctx, dir, syncCommitEnv, nil, "commit-tree", "--no-gpg-sign", tree, "-p", head, "-m", "Uncommitted changes in worktree "+filepath.Base(dir))
			if err != nil {
				return err
			}
			sha = strings.TrimSpace(string(c.out))
			ref := "refs/oryn/keep/worktrees/" + hex.EncodeToString([]byte(filepath.Base(dir)))
			if _, err := r.gitLong(ctx, top, nil, nil, "update-ref", "--no-deref", ref, sha); err != nil {
				return err
			}
		} else if n, err := r.countUnpushed(ctx, dir, head); err != nil {
			return err
		} else if n == 0 {
			continue
		}
		k.Refs = append(k.Refs, apigen.KeptRef{Kind: apigen.KeptRefKindWorktree, Name: filepath.Base(dir), Sha: sha})
	}
	return nil
}

func (r *Runtime) countUnpushed(ctx context.Context, top, sha string) (int, error) {
	res, err := r.gitLong(ctx, top, nil, nil, "rev-list", "--count", sha, "--not", "--remotes")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(res.out)))
}

// keepCommits 列出没推送的提交（不含快照与 stash），并算出它们依赖的、远端已有的提交。
func (r *Runtime) keepCommits(ctx context.Context, top string, k *apigen.OrbKeepRepo, remotes []string) error {
	var tips []string
	if k.Head != nil {
		tips = append(tips, *k.Head)
	}
	for _, f := range k.Refs {
		if f.Kind != apigen.KeptRefKindStash {
			tips = append(tips, f.Sha)
		}
	}
	if len(tips) > 0 {
		in := []byte(strings.Join(tips, "\n") + "\n" + negate(remotes))
		res, err := r.gitLong(ctx, top, nil, in, "rev-list", "--count", "--stdin")
		if err != nil {
			return err
		}
		k.CommitCount, _ = strconv.Atoi(strings.TrimSpace(string(res.out)))
		if k.CommitCount > 0 {
			if k.Commits, err = r.commitList(ctx, top, in); err != nil {
				return err
			}
		}
	}
	in := []byte(strings.Join(keepWant(*k), "\n") + "\n" + negate(remotes))
	res, err := r.gitLong(ctx, top, nil, in, "rev-list", "--boundary", "--stdin")
	if err != nil {
		return err
	}
	for _, s := range strings.Fields(string(res.out)) {
		if b, ok := strings.CutPrefix(s, "-"); ok {
			k.Bases = append(k.Bases, b)
		}
	}
	return nil
}

func (r *Runtime) commitList(ctx context.Context, top string, in []byte) ([]apigen.KeptCommit, error) {
	res, err := r.gitLong(ctx, top, nil, in, "log", "--stdin", "--format=%H%x00%s", "-n", strconv.Itoa(keepMaxCommits))
	if err != nil {
		return nil, err
	}
	out := []apigen.KeptCommit{}
	for line := range strings.Lines(string(res.out)) {
		if sha, subj, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00"); ok {
			out = append(out, apigen.KeptCommit{Sha: sha, Subject: strings.ToValidUTF8(subj, "\uFFFD")})
		}
	}
	return out, nil
}

// keepIgnored 是按 .gitignore 没有存的文件；整个目录都被忽略时只给目录。
func (r *Runtime) keepIgnored(ctx context.Context, top string) ([]string, error) {
	res, err := r.gitLong(ctx, top, nil, nil, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, err
	}
	return gitdiff.NULFields(res.out), nil
}

var lfsPointerRE = regexp.MustCompile(`^version https://git-lfs\.github\.com/spec/v1\n(?:[^\n]*\n)*?oid sha256:([0-9a-f]{64})\nsize (\d+)\n`)

func lfsObjectPath(gitDir, oid string) string {
	return filepath.Join(gitDir, "lfs", "objects", oid[:2], oid[2:4], oid)
}

// keepLfs 找出没推送的内容里的 LFS 指针：文件本体不在 git 对象里，要另外存。
func (r *Runtime) keepLfs(ctx context.Context, top, gitDir string, k *apigen.OrbKeepRepo, want, remotes []string) error {
	if _, err := os.Stat(filepath.Join(gitDir, "lfs")); err != nil {
		return nil
	}
	in := []byte(strings.Join(want, "\n") + "\n" + negate(remotes))
	res, err := r.gitLong(ctx, top, nil, in, "rev-list", "--objects", "--no-object-names", "--stdin")
	if err != nil {
		return err
	}
	res, err = r.gitLong(ctx, top, nil, res.out, "cat-file", "--batch-check=%(objecttype) %(objectsize) %(objectname)")
	if err != nil {
		return err
	}
	var small bytes.Buffer
	for line := range strings.Lines(string(res.out)) {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "blob" {
			if n, _ := strconv.Atoi(f[1]); n >= 100 && n < 1024 { // 规范限定指针小于 1024 字节
				small.WriteString(f[2] + "\n")
			}
		}
	}
	if small.Len() == 0 {
		return nil
	}
	res, err = r.gitLong(ctx, top, nil, small.Bytes(), "cat-file", "--batch=%(objectsize)")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for out := res.out; len(out) > 0; {
		line, rest, _ := bytes.Cut(out, []byte{'\n'})
		n, err := strconv.Atoi(string(line))
		if err != nil || len(rest) < n+1 {
			break
		}
		body := rest[:n]
		out = rest[n+1:]
		m := lfsPointerRE.FindSubmatch(body)
		if m == nil || seen[string(m[1])] {
			continue
		}
		oid := string(m[1])
		seen[oid] = true
		size, _ := strconv.ParseInt(string(m[2]), 10, 64)
		if st, err := os.Stat(lfsObjectPath(gitDir, oid)); err != nil || st.Size() != size {
			k.Skipped = append(k.Skipped, apigen.KeptSkip{Path: "LFS " + oid[:12], Reason: apigen.KeptSkipReasonLfsMissing})
			continue
		}
		k.Lfs = append(k.Lfs, apigen.KeptLfs{Oid: oid, Size: size})
	}
	return nil
}

// keepRepoTop 把清单里的路径解析回仓库。
func (r *Runtime) keepRepoTop(ctx context.Context, rel string) (string, error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", badRequest("invalid path")
	}
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, filepath.FromSlash(rel))
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return "", errf(http.StatusNotFound, "not_found", "%s is not a git repository", rel)
	}
	return dir, nil
}

// handleKeepPack 实现 POST /keep/repos/pack：want 能到达、have 与远端都到达不了的对象。pack 自带校验和，半份会被认出来。
func (r *Runtime) handleKeepPack(w http.ResponseWriter, req *http.Request) {
	var body apigen.OrbKeepPackRequest
	if err := json.NewDecoder(io.LimitReader(req.Body, 8<<20)).Decode(&body); err != nil {
		writeErr(w, badRequest("invalid body: %v", err))
		return
	}
	for _, s := range slices.Concat(body.Want, body.Have, body.Bases) {
		if !shaRE.MatchString(s) {
			writeErr(w, badRequest("invalid object id"))
			return
		}
	}
	ctx := req.Context()
	top, err := r.keepRepoTop(ctx, body.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	// 上一份快照不是这一份的祖先，git 只按提交排除时会把没变的文件（未跟踪的大文件等）重新打包一遍：连它的树一起排除
	var trees []string
	if len(body.Have) > 0 {
		out, _, err := r.gitOK(ctx, top, []byte(strings.Join(body.Have, "\n")+"\n"+strings.Join(body.Have, "^{tree}\n")+"^{tree}\n"), 1<<20,
			"cat-file", "--batch-check")
		if err != nil {
			writeErr(w, err)
			return
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for i, l := range lines {
			switch f := strings.Fields(l); {
			case i < len(body.Have) && strings.HasSuffix(l, " missing"):
				writeErr(w, errf(http.StatusConflict, "keep_have_missing", "the previous copy is no longer in this repository"))
				return
			case i >= len(body.Have) && len(f) == 3 && f[1] == "tree":
				trees = append(trees, f[0])
			}
		}
	}
	remotes, err := r.remoteTips(ctx, top)
	if err != nil {
		writeErr(w, err)
		return
	}
	if len(body.Bases) > 0 {
		in := []byte(strings.Join(body.Bases, "\n") + "\n" + negate(remotes))
		if res, err := r.gitLong(ctx, top, nil, in, "rev-list", "--count", "--stdin"); err != nil || strings.TrimSpace(string(res.out)) != "0" {
			writeErr(w, errf(http.StatusConflict, "keep_bases_gone", "the remote no longer has the commits the previous copy builds on"))
			return
		}
	}
	in := strings.Join(body.Want, "\n") + "\n" + negate(body.Have) + negate(trees) + negate(remotes)
	// 先报大小：放不下的，控制面不必收到一半再扔掉
	if res, err := r.gitLong(ctx, top, nil, []byte(in), "rev-list", "--objects", "--disk-usage", "--stdin"); err == nil {
		w.Header().Set(headerKeepSize, strings.TrimSpace(string(res.out)))
	}
	cmd := r.gitLongCmd(ctx, top, nil, "pack-objects", "--revs", "--stdout", "--quiet", "--delta-base-offset")
	cmd.Stdin = strings.NewReader(in)
	var stderr tailBuffer
	cmd.Stderr = &stderr
	w.Header().Set("Content-Type", "application/x-git-packed-objects")
	cw := &wroteWriter{w: w}
	cmd.Stdout = cw
	if err := cmd.Run(); err != nil {
		if cw.n == 0 {
			w.Header().Del("Content-Type")
			writeErr(w, errf(http.StatusInternalServerError, "git_failed", "git pack-objects: %s", strings.TrimSpace(stderr.String())))
			return
		}
		panic(http.ErrAbortHandler)
	}
}

type wroteWriter struct {
	w io.Writer
	n int64
}

func (c *wroteWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

// handleKeepLfs 实现 GET /keep/repos/lfs?path=&oid=。
func (r *Runtime) handleKeepLfs(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	oid := q.Get("oid")
	if len(oid) != 64 || !shaRE.MatchString(oid) {
		writeErr(w, badRequest("invalid oid"))
		return
	}
	top, err := r.keepRepoTop(req.Context(), q.Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	gd, _, err := r.gitOK(req.Context(), top, nil, 64<<10, "rev-parse", "--absolute-git-dir")
	if err != nil {
		writeErr(w, err)
		return
	}
	f, err := os.Open(lfsObjectPath(strings.TrimSpace(string(gd)), oid))
	if err != nil {
		writeErr(w, fsError(err))
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, fsError(err))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	_, _ = io.Copy(w, f)
}
