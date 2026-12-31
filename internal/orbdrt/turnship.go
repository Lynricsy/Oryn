package orbdrt

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
)

// 交付一轮的改动前后要知道的事。提交和推送都由 agent 做，这里只读：
// 交付前看这一轮的每个文件交付了没有、会不会带上更早的改动；交付后看那一轮实际提交了哪些文件、推上去没有。

// featureTurnShip 是上面两件事的 hello 特性（/git/turn-ship、/git/turn-shipped）；有 turn-undo 的才有。
const featureTurnShip = "turn-ship"

const remoteRefs = "refs/remotes/origin/"

// handleGitTurnShip 实现 GET /git/turn-ship。
func (r *Runtime) handleGitTurnShip(w http.ResponseWriter, req *http.Request) {
	bases, err := shipBases(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	res := apigen.GitTurnShip{Repos: []apigen.GitTurnShipRepo{}}
	err = r.eachTurnRepo(req, func(ctx context.Context, repo turnRepo, s *snapshotTurn) error {
		if s.Reason != "" || s.End == "" || s.Start == s.End {
			return nil
		}
		out, err := r.turnShipRepo(ctx, repo, s, bases[repo.mount])
		if err != nil {
			return err
		}
		if len(out.Files) > 0 {
			res.Repos = append(res.Repos, out)
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleGitTurnShipped 实现 GET /git/turn-shipped。
func (r *Runtime) handleGitTurnShipped(w http.ResponseWriter, req *http.Request) {
	bases, err := shipBases(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	res := apigen.GitTurnShipped{Repos: []apigen.GitTurnShippedRepo{}}
	err = r.eachTurnRepo(req, func(ctx context.Context, repo turnRepo, s *snapshotTurn) error {
		out, err := r.turnShippedRepo(ctx, repo, s, bases[repo.mount])
		if err != nil {
			return err
		}
		res.Repos = append(res.Repos, out)
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// shipBases 是各仓库的基线：base 是主仓库的，bases 每项是「挂载名:分支」。
func shipBases(req *http.Request) (map[string]string, error) {
	q := req.URL.Query()
	m := map[string]string{"": q.Get("base")}
	for _, v := range q["bases"] {
		mount, base, ok := strings.Cut(v, ":")
		if !ok || mount == "" {
			return nil, badRequest("invalid bases %q", v)
		}
		m[mount] = base
	}
	for _, base := range m {
		if base != "" && !validBase(base) {
			return nil, badRequest("invalid base %q", base)
		}
	}
	return m, nil
}

// eachTurnRepo 对记着这一轮的每个仓库各调用一次 fn。
func (r *Runtime) eachTurnRepo(req *http.Request, fn func(context.Context, turnRepo, *snapshotTurn) error) error {
	turns := req.URL.Query()["turn"]
	if len(turns) != 1 || !validSnapshotTurn(turns[0]) {
		return badRequest("invalid turn")
	}
	repos, err := r.turnRepos(req)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		idx, err := r.readSnapshotIndex(req.Context(), repo.top)
		if err != nil {
			return err
		}
		if s := idx.find(turns[0]); s != nil {
			if err := fn(req.Context(), repo, s); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Runtime) turnShipRepo(ctx context.Context, repo turnRepo, s *snapshotTurn, base string) (apigen.GitTurnShipRepo, error) {
	res := apigen.GitTurnShipRepo{Mount: mountPtr(repo.mount), Mixed: s.Mixed, Files: []apigen.GitTurnShipFile{}}
	turn, err := r.treeNames(ctx, repo.top, s.Start, s.End)
	if err != nil || len(turn) == 0 {
		return res, err
	}
	head, err := r.revParse(ctx, repo.top, "HEAD^{commit}")
	if err != nil {
		return res, err
	}
	branch, err := r.git(ctx, repo.top, nil, 4<<10, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return res, err
	}
	if b := strings.TrimSpace(string(branch.out)); branch.code == 0 && b != "" {
		res.Branch = &b
	}
	if res.Base, err = r.resolveBase(ctx, repo.top, base, head); err != nil {
		return res, err
	}
	dirty, err := r.dirtyNames(ctx, repo.top)
	if err != nil {
		return res, err
	}
	var ahead, beyond map[string]bool
	var early map[string]bool
	if head != "" {
		if res.Ahead, ahead, err = r.commitsBeyond(ctx, repo.top, head, "--remotes=origin"); err != nil {
			return res, err
		}
		res.Beyond, beyond = res.Ahead, ahead
		if res.Base != nil {
			if res.Beyond, beyond, err = r.commitsBeyond(ctx, repo.top, head, res.Base.Ref); err != nil {
				return res, err
			}
		}
		if s.Base != "" {
			// 起拍时就和当时的提交不一样，而且到现在还没提交成起拍时的样子：这一轮之前的改动还在里面
			before, err := r.treeNames(ctx, repo.top, s.Base+"^{tree}", s.Start)
			if err != nil {
				return res, err
			}
			still, err := r.treeNames(ctx, repo.top, head+"^{tree}", s.Start)
			if err != nil {
				return res, err
			}
			early = map[string]bool{}
			for p := range before {
				early[p] = still[p]
			}
		}
	}
	res.Unsure = early == nil
	for p := range turn {
		f := apigen.GitTurnShipFile{Path: p, Earlier: early[p], State: apigen.GitTurnShipFileStateLanded}
		switch {
		case dirty[p]:
			f.State = apigen.GitTurnShipFileStateToCommit
		case ahead[p]:
			f.State = apigen.GitTurnShipFileStateToPush
		case beyond[p] || res.Base == nil || !strings.HasPrefix(res.Base.Ref, remoteRefs):
			f.State = apigen.GitTurnShipFileStatePushed
		}
		res.Files = append(res.Files, f)
	}
	slices.SortFunc(res.Files, func(a, b apigen.GitTurnShipFile) int { return strings.Compare(a.Path, b.Path) })
	return res, nil
}

func (r *Runtime) turnShippedRepo(ctx context.Context, repo turnRepo, s *snapshotTurn, base string) (apigen.GitTurnShippedRepo, error) {
	res := apigen.GitTurnShippedRepo{Mount: mountPtr(repo.mount), Left: []string{}}
	if s.Reason != "" || s.End == "" || s.Tip == "" {
		return res, nil
	}
	left, err := r.treeNames(ctx, repo.top, s.Tip+"^{tree}", s.End)
	if err != nil {
		return res, err
	}
	res.Known, res.Left = true, sortedNames(left)
	res.Moved = s.Tip != s.Base
	if err := r.shipLanding(ctx, repo.top, s, base, &res); err != nil {
		return res, err
	}
	if s.Base == "" || s.Gap || !s.Noted {
		return res, nil
	}
	if s.Moved {
		res.Committed = r.rebasedFiles(ctx, repo.top, s)
		return res, nil
	}
	committed, err := r.treeNames(ctx, repo.top, s.Base+"^{tree}", s.Tip+"^{tree}")
	if err != nil {
		return res, err
	}
	names := sortedNames(committed)
	res.Committed = names
	return res, nil
}

// shipLanding 看这次的提交到了哪里：origin 的某个分支、基线，还是和基线冲突。
// 之后又变基过的，收尾时的提交不在当前分支上了：HEAD 上找得到重写后的每个提交才按重写后的认，否则按原来的提交认。
func (r *Runtime) shipLanding(ctx context.Context, top string, s *snapshotTurn, base string, res *apigen.GitTurnShippedRepo) error {
	at := s.Tip
	head, err := r.revParse(ctx, top, "HEAD^{commit}")
	if err != nil {
		return err
	}
	env := envList(r.baseEnv())
	current := false // 当前分支上还有这次的提交
	if head != "" {
		current = r.isAncestor(ctx, top, env, s.Tip, head)
		if !current && s.Base != "" {
			// 变基会留着作者、作者时间和标题；解决冲突会改内容，所以不比补丁
			// 新的在前，每项是「哈希 作者 时间 标题」
			commits := func(to string) ([]string, error) {
				out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "log", "-z", "--topo-order", "--no-merges", "--format=%H %ae %at %s", s.Base+".."+to, "--")
				if err == nil && truncated {
					err = errTooManyNames
				}
				return gitdiff.NULFields(out), err
			}
			was, err := commits(s.Tip)
			if err != nil {
				return err
			}
			now, err := commits(head)
			if err != nil {
				return err
			}
			left := map[string]bool{}
			for _, c := range was {
				_, id, _ := strings.Cut(c, " ")
				left[id] = true
			}
			newest := ""
			for _, c := range now {
				hash, id, _ := strings.Cut(c, " ")
				if left[id] {
					delete(left, id)
					newest = cmp.Or(newest, hash)
				}
			}
			// 核对重写后的那个提交，不是 HEAD：后面可能又有没推的提交
			if current = newest != "" && len(left) == 0; current {
				at = newest
			}
		}
	}
	if head == s.Tip {
		// 停在合并、变基的半路：HEAD 可能正好是基线，不能当成推上去了
		stuck, err := r.nameSet(ctx, top, "diff", "--name-only", "-z", "--diff-filter=U")
		if err != nil {
			return err
		}
		if len(stuck) > 0 {
			res.Conflicts = sortedNames(stuck)
			return nil
		}
	}
	out, _, err := r.gitOK(ctx, top, nil, 64<<10, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", at, "refs/remotes/origin/")
	if err != nil {
		return err
	}
	res.Pushed = len(out) > 0
	b, err := r.resolveBase(ctx, top, base, at)
	if err != nil || b == nil || !strings.HasPrefix(b.Ref, remoteRefs) {
		return err
	}
	if res.Landed = r.isAncestor(ctx, top, env, at, b.Ref); res.Landed || !current {
		return nil
	}
	// 只在对象库里试合，不碰工作区；退出码 1 是有冲突，其余（没有共同祖先等）说不清，不报
	try, err := r.git(ctx, top, nil, maxGitOutput, "merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", head, b.Ref)
	if err != nil {
		return err
	}
	if fields := gitdiff.NULFields(try.out); try.code == 1 && !try.truncated && len(fields) > 1 {
		res.Conflicts = fields[1:]
	}
	return nil
}

// treeNames 是两棵树之间不一样的路径；改名算一删一增。
func (r *Runtime) treeNames(ctx context.Context, top, from, to string) (map[string]bool, error) {
	return r.nameSet(ctx, top, "diff-tree", "-r", "--no-ext-diff", "--no-renames", "--name-only", "-z", "--ignore-submodules=none", from, to, "--")
}

// dirtyNames 是还没提交的路径，含新建的。
func (r *Runtime) dirtyNames(ctx context.Context, top string) (map[string]bool, error) {
	names := map[string]bool{}
	out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, errTooManyNames
	}
	for _, rec := range gitdiff.NULFields(out) {
		if len(rec) > 3 {
			names[rec[3:]] = true
		}
	}
	return names, nil
}

// commitsBeyond 是 head 上不在 not（一个引用，或 --remotes=origin）里的提交数，以及它们动过的路径。
func (r *Runtime) commitsBeyond(ctx context.Context, top, head, not string) (int, map[string]bool, error) {
	out, _, err := r.gitOK(ctx, top, nil, 64, "rev-list", "--count", head, "--not", not, "--")
	if err != nil {
		return 0, nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || n == 0 {
		return 0, nil, err
	}
	names, err := r.nameSet(ctx, top, "log", "--format=", "--no-ext-diff", "--no-renames", "-m", "--name-only", "-z", "--ignore-submodules=none", head, "--not", not, "--")
	return n, names, err
}

var errTooManyNames = errf(http.StatusInternalServerError, "git_failed", "too many changed files")

func (r *Runtime) nameSet(ctx context.Context, top string, args ...string) (map[string]bool, error) {
	out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, args...)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, errTooManyNames
	}
	names := map[string]bool{}
	for _, p := range gitdiff.NULFields(out) {
		names[p] = true
	}
	return names, nil
}

func sortedNames(m map[string]bool) []string {
	names := make([]string, 0, len(m))
	for p := range m {
		names = append(names, p)
	}
	slices.Sort(names)
	return names
}
