package orbdrt

import (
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

// handleGitTurnShip 实现 GET /git/turn-ship。
func (r *Runtime) handleGitTurnShip(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	base := q.Get("base")
	if base != "" && !validBase(base) {
		writeErr(w, badRequest("invalid base %q", base))
		return
	}
	res := apigen.GitTurnShip{Repos: []apigen.GitTurnShipRepo{}}
	err := r.eachTurnRepo(req, func(ctx context.Context, repo turnRepo, s *snapshotTurn) error {
		if s.Reason != "" || s.End == "" || s.Start == s.End {
			return nil
		}
		name := base
		if repo.mount != "" {
			name = "" // base 是主仓库的
		}
		out, err := r.turnShipRepo(ctx, repo, s, name)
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
	res := apigen.GitTurnShipped{Repos: []apigen.GitTurnShippedRepo{}}
	err := r.eachTurnRepo(req, func(ctx context.Context, repo turnRepo, s *snapshotTurn) error {
		out, err := r.turnShippedRepo(ctx, repo, s)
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
	ahead := map[string]bool{}
	var early map[string]bool
	if head != "" {
		if res.Ahead, ahead, err = r.unpushed(ctx, repo.top, head); err != nil {
			return res, err
		}
		res.Beyond = res.Ahead
		if res.Base != nil {
			if res.Beyond, err = r.countCommits(ctx, repo.top, head, "--not", res.Base.Ref); err != nil {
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
		f := apigen.GitTurnShipFile{Path: p, Earlier: early[p], State: apigen.Landed}
		switch {
		case dirty[p]:
			f.State = apigen.ToCommit
		case ahead[p]:
			f.State = apigen.ToPush
		}
		res.Files = append(res.Files, f)
	}
	slices.SortFunc(res.Files, func(a, b apigen.GitTurnShipFile) int { return strings.Compare(a.Path, b.Path) })
	return res, nil
}

func (r *Runtime) turnShippedRepo(ctx context.Context, repo turnRepo, s *snapshotTurn) (apigen.GitTurnShippedRepo, error) {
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
	out, _, err := r.gitOK(ctx, repo.top, nil, 64<<10, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", s.Tip, "refs/remotes/origin/")
	if err != nil {
		return res, err
	}
	res.Pushed = len(out) > 0
	// 切换、合并、变基过就分不清哪些是这次提交的
	if s.Base == "" || s.Moved || !s.Noted {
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

// unpushed 是 head 上还没推到 origin 的提交数，以及它们动过的路径。
func (r *Runtime) unpushed(ctx context.Context, top, head string) (int, map[string]bool, error) {
	n, err := r.countCommits(ctx, top, head, "--not", "--remotes=origin")
	if err != nil || n == 0 {
		return 0, map[string]bool{}, err
	}
	names, err := r.nameSet(ctx, top, "log", "--format=", "--no-ext-diff", "--no-renames", "-m", "--name-only", "-z", "--ignore-submodules=none", head, "--not", "--remotes=origin", "--")
	return n, names, err
}

func (r *Runtime) countCommits(ctx context.Context, top string, revs ...string) (int, error) {
	out, _, err := r.gitOK(ctx, top, nil, 64, append(append([]string{"rev-list", "--count"}, revs...), "--")...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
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
