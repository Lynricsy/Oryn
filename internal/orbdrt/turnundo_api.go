package orbdrt

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
)

// featureTurnUndo 是撤回一轮文件改动的 hello 特性（/git/turns、/git/turn-undo*）；runner 与协调宿主没有。
const featureTurnUndo = "turn-undo"

// 一次最多数这么多轮的行数：界面只要看得见的那几问
const maxLineTurns = 50

const maxUndoTurns = 200

// undoTimeout 是预览与撤回里读工作区、算方案的上限；开始写入之后不再受它限制。
const undoTimeout = 2 * time.Minute

func errStaleUndo() error {
	return errf(http.StatusConflict, "turn_undo_stale", "the working tree changed since the preview; nothing was written")
}

// turnRepo 是线程看得到的一个仓库。
type turnRepo struct{ mount, top string }

// turnRepos 列出主仓库与就绪的关联仓库，与拍快照的范围一致。
func (r *Runtime) turnRepos(req *http.Request) ([]turnRepo, error) {
	root, wd, err := r.scope(req)
	if err != nil {
		return nil, err
	}
	ctx := req.Context()
	var out []turnRepo
	add := func(mount string) error {
		loc, err := r.locateRepo(ctx, root, wd, "", mount)
		if err != nil {
			return err
		}
		if loc.top != "" && !slices.ContainsFunc(out, func(t turnRepo) bool { return t.top == loc.top }) {
			out = append(out, turnRepo{mount: mount, top: loc.top})
		}
		return nil
	}
	if err := add(""); err != nil {
		return nil, err
	}
	if r.runner == nil {
		for _, m := range r.readyLinkedMounts() {
			if err := add(m.MountName); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func mountPtr(m string) *string {
	if m == "" {
		return nil
	}
	return &m
}

// undoReason 是一轮撤不了的原因；能撤时为空。
func (r *Runtime) undoReason(s *snapshotTurn) apigen.TurnUndoReason {
	switch {
	case s == nil:
		return apigen.TurnUndoMissing
	case s.Reason != "":
		return apigen.TurnUndoReason(s.Reason)
	case s.End == "":
		return apigen.TurnUndoIncomplete
	case s.Resumed:
		return apigen.TurnUndoResumed
	case !s.Noted || s.Segment == "":
		return apigen.TurnUndoLegacy
	case !r.currentSegment(s):
		return apigen.TurnUndoResumed
	case s.Moved:
		return apigen.TurnUndoHeadMoved
	}
	return ""
}

// handleGitTurns 实现 GET /git/turns：每一轮在各仓库改了多少文件、能不能撤，以及还没恢复的撤回。只读。
func (r *Runtime) handleGitTurns(w http.ResponseWriter, req *http.Request) {
	res, err := r.gitTurns(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (r *Runtime) gitTurns(req *http.Request) (apigen.GitTurnList, error) {
	res := apigen.GitTurnList{Turns: []apigen.GitTurn{}, Undos: []apigen.TurnUndoRecord{}}
	undosOnly, err := boolQuery(req, "undos", false)
	if err != nil {
		return res, err
	}
	lines := req.URL.Query()["lines"]
	if len(lines) > maxLineTurns {
		return res, badRequest("too many lines")
	}
	var repos []turnRepo
	if !undosOnly {
		if repos, err = r.turnRepos(req); err != nil {
			return res, err
		}
	}
	r.undoMu.RLock()
	defer r.undoMu.RUnlock()
	// 数文件要逐轮比较两棵树，几个一起跑；全部数完再按轮次归拢
	type cell struct {
		turn string
		repo apigen.GitTurnRepo
	}
	var cells []*cell
	g, ctx := errgroup.WithContext(req.Context())
	g.SetLimit(maxStatusRuns)
	for _, repo := range repos {
		idx, err := r.readSnapshotIndex(req.Context(), repo.top)
		if err != nil {
			r.log.Warn("could not list turn snapshots", "repo", repo.top, "err", err)
			continue
		}
		if len(idx.turns) == 0 {
			continue
		}
		// 和预览一样核对两端的引用；列表一次读全，不为每轮另起一个 Git 进程。
		refs, truncated, err := r.gitOK(ctx, repo.top, nil, maxGitOutput, "--no-replace-objects", "for-each-ref", "--format=%(refname) %(objecttype) %(objectname) %(symref)", snapshotPrefix)
		pinned := make(map[string]bool)
		count := make(map[string]int)
		if err == nil && !truncated {
			for line := range strings.Lines(string(refs)) {
				pinned[strings.TrimSuffix(line, "\n")] = true
				turn, _, _ := strings.Cut(strings.TrimPrefix(line, snapshotPrefix), "/")
				count[turn]++
			}
		}
		for _, s := range idx.turns {
			c := &cell{turn: s.Turn, repo: apigen.GitTurnRepo{Mount: mountPtr(repo.mount)}}
			cells = append(cells, c)
			prefix := snapshotPrefix + s.Turn + "/"
			if why := r.undoReason(&s); why != "" {
				c.repo.Reason = &why
			} else if count[s.Turn] != 2 || !pinned[prefix+"start tree "+s.Start+" "] || !pinned[prefix+"end tree "+s.End+" "] {
				c.repo.Reason = new(apigen.TurnUndoMisaligned)
				continue
			}
			if s.Reason != "" || s.End == "" || s.End == s.Start {
				continue
			}
			g.Go(func() error {
				key, diffArgs, withLines := s.Start+s.End, []string{"--name-only"}, slices.Contains(lines, c.turn)
				if withLines {
					key, diffArgs = key+"+", []string{"--raw", "--numstat"}
				}
				if n, ok := r.turnFiles.Load(key); ok { // 两棵树不会变，数过一次就够
					c.repo = withMount(n.(apigen.GitTurnRepo), c.repo)
					return nil
				}
				args := slices.Concat([]string{"diff", "--no-ext-diff", "-M"}, diffArgs, []string{"-z", "--ignore-submodules=none", s.Start, s.End, "--"})
				out, truncated, err := r.gitOK(ctx, repo.top, nil, maxGitOutput, args...)
				if err != nil || truncated {
					c.repo.Reason = new(apigen.TurnUndoReason(snapshotError(ctx)))
					return nil
				}
				n := apigen.GitTurnRepo{}
				if withLines {
					n = turnCounts(out)
				} else {
					n.Files = len(gitdiff.NULFields(out))
				}
				r.turnFiles.Store(key, n)
				c.repo = withMount(n, c.repo)
				return nil
			})
		}
	}
	if err := g.Wait(); err != nil {
		return res, err
	}
	at := map[string]int{}
	for _, c := range cells {
		i, ok := at[c.turn]
		if !ok {
			i = len(res.Turns)
			at[c.turn] = i
			res.Turns = append(res.Turns, apigen.GitTurn{Turn: c.turn})
		}
		res.Turns[i].Repos = append(res.Turns[i].Repos, c.repo)
	}
	st, err := r.readUndoState()
	if err != nil {
		return res, err
	}
	for _, u := range st.Undos {
		res.Undos = append(res.Undos, u.public())
	}
	res.Interrupted = st.Interrupted
	return res, nil
}

// turnPaths 是每一轮最多写出的文件名：列表里只画图标、写名字。
const turnPaths = 3

// turnCounts 从 `--raw --numstat` 数出一轮的净改动。
func turnCounts(out []byte) apigen.GitTurnRepo {
	byPath, order := gitdiff.ParseRawNumstat(out, 0)
	n := apigen.GitTurnRepo{Files: len(order)}
	if len(order) == 0 {
		return n
	}
	lines := func(c *apigen.GitFileChange) (add, del int) {
		if c.Additions != nil {
			add = *c.Additions
		}
		if c.Deletions != nil {
			del = *c.Deletions
		}
		return add, del
	}
	var adds, dels int
	for _, p := range order {
		a, d := lines(byPath[p])
		adds, dels = adds+a, dels+d
	}
	slices.SortStableFunc(order, func(x, y string) int {
		xa, xd := lines(byPath[x])
		ya, yd := lines(byPath[y])
		return cmp.Compare(ya+yd, xa+xd)
	})
	n.Additions, n.Deletions = &adds, &dels
	n.Paths = slices.Clone(order[:min(len(order), turnPaths)])
	return n
}

// withMount 把数出来的几项放进这个仓库的条目。
func withMount(n, repo apigen.GitTurnRepo) apigen.GitTurnRepo {
	n.Mount, n.Reason = repo.Mount, repo.Reason
	return n
}

func (u undoRecord) public() apigen.TurnUndoRecord {
	out := apigen.TurnUndoRecord{ID: u.ID, At: u.At, Turns: u.Turns, Repos: []apigen.TurnUndoRecordRepo{}}
	for _, repo := range u.Repos {
		o := apigen.TurnUndoRecordRepo{Mount: mountPtr(repo.Mount), Files: []apigen.TurnUndoFile{}}
		for _, f := range repo.Files {
			o.Files = append(o.Files, f.TurnUndoFile)
		}
		out.Repos = append(out.Repos, o)
	}
	return out
}

// repoUndo 是一个仓库的预览与它背后的方案。
type repoUndo struct {
	repo  turnRepo
	view  apigen.TurnUndoRepo
	now   string
	plan  undoPlan
	proof []*snapshotTurn
}

func checkUndoTurns(turns []string) error {
	if len(turns) == 0 || len(turns) > maxUndoTurns {
		return badRequest("turns must list 1 to %d turns", maxUndoTurns)
	}
	seen := map[string]bool{}
	for _, t := range turns {
		if !validSnapshotTurn(t) || seen[t] {
			return badRequest("invalid turn %q", t)
		}
		seen[t] = true
	}
	return nil
}

// previewUndo 算出把 turns 从各仓库现在的工作区里退掉的方案。调用方至少共享 r.undoMu。
func (r *Runtime) previewUndo(ctx context.Context, repos []turnRepo, turns []string) (apigen.TurnUndoPreview, []repoUndo, error) {
	res := apigen.TurnUndoPreview{Repos: []apigen.TurnUndoRepo{}}
	var plans []repoUndo
	for _, repo := range repos {
		u, err := r.previewRepo(ctx, repo, turns)
		if err != nil {
			return res, nil, err
		}
		plans = append(plans, u)
		res.Repos = append(res.Repos, u.view)
	}
	var modes []map[string]fs.FileMode // 只改了权限的，树里可能看不出来
	for _, u := range plans {
		m := map[string]fs.FileMode{}
		for p, st := range u.plan.prints {
			m[p] = st.Mode()
		}
		modes = append(modes, m)
	}
	b, err := json.Marshal(struct {
		Turns []string
		Repos []apigen.TurnUndoRepo
		Modes []map[string]fs.FileMode
	}{turns, res.Repos, modes})
	if err != nil {
		return res, nil, err
	}
	sum := sha256.Sum256(b)
	res.Token = hex.EncodeToString(sum[:])
	return res, plans, nil
}

func (r *Runtime) previewRepo(ctx context.Context, repo turnRepo, turns []string) (repoUndo, error) {
	u := repoUndo{repo: repo, view: apigen.TurnUndoRepo{
		Mount: mountPtr(repo.mount), Root: repo.top, Unavailable: []apigen.TurnUndoMissingTurn{}, Items: []apigen.TurnUndoItem{},
	}}
	without := func(turn string, why apigen.TurnUndoReason) {
		u.view.Unavailable = append(u.view.Unavailable, apigen.TurnUndoMissingTurn{Turn: turn, Reason: why})
	}
	idx, err := r.readSnapshotIndex(ctx, repo.top)
	if err != nil {
		for _, turn := range turns {
			without(turn, apigen.TurnUndoReason(snapshotError(ctx)))
		}
		return u, nil
	}
	var steps []undoStep
	var saved []string
	at := map[string]*snapshotTurn{}
	for _, turn := range turns {
		if idx.find(turn) == nil {
			without(turn, apigen.TurnUndoMissing)
		}
	}
	for _, s := range slices.Backward(idx.turns) { // 新到旧
		if !slices.Contains(turns, s.Turn) {
			continue
		}
		if why := r.undoReason(&s); why != "" {
			without(s.Turn, why)
			continue
		}
		// 引用与记录必须对得上，不从记录里的一个编号直接取树
		rng, why := r.snapshotRange(ctx, repo.top, s.Turn)
		if why != "" {
			without(s.Turn, apigen.TurnUndoReason(why))
			continue
		}
		step, err := r.loadUndoStep(ctx, repo.top, s.Turn, rng.from, rng.to, maxSnapshotFiles, nil)
		if err != nil {
			return u, err
		}
		steps = append(steps, step)
		at[s.Turn] = &s
		u.proof = append(u.proof, &s)
		saved = append(saved, s.Saved...)
		u.view.Mixed = u.view.Mixed || s.Mixed
	}
	if !slices.ContainsFunc(steps, func(s undoStep) bool { return len(s.units) > 0 }) {
		return u, nil
	}
	tree, reason := r.captureTree(ctx, repo.top)
	if reason != "" {
		for _, s := range steps {
			without(s.turn, apigen.TurnUndoReason(reason))
		}
		return u, nil
	}
	now, err := r.treeEntries(ctx, repo.top, tree)
	if err != nil {
		return u, err
	}
	rules, err := r.outsideRules(ctx, repo.top)
	if err != nil {
		return u, err
	}
	for i := range steps {
		s := at[steps[i].turn]
		steps[i].started = s.Started
		if steps[i].hidden, err = r.hiddenBefore(ctx, repo.top, steps[i], s.Rules != rules, now, tree); err != nil {
			return u, err
		}
	}
	if u.plan, err = r.planUndo(ctx, repo.top, now, tree, steps, nil); err != nil {
		return u, err
	}
	u.now = tree
	target, err := r.changeTree(ctx, repo.top, tree, u.plan.all())
	if err != nil {
		return u, err
	}
	wrote := r.agentWrote(repo.top, slices.Collect(maps.Values(at))...)
	for i := range u.plan.items {
		it := &u.plan.items[i]
		it.ByAgent = slices.ContainsFunc(it.File.Turns, func(turn string) bool {
			return slices.ContainsFunc(it.File.Paths, func(p string) bool { return wrote[turn][p] })
		})
		it.Saved = slices.ContainsFunc(it.File.Paths, func(p string) bool { return savedPath(saved, p) })
		last := it.File.Turns[len(it.File.Turns)-1]
		it.End = &steps[slices.IndexFunc(steps, func(s undoStep) bool { return s.turn == last })].to
	}
	u.view.Items, u.view.Now, u.view.Target = u.plan.items, &tree, &target
	return u, nil
}

func (p undoPlan) all() []undoChange {
	var out []undoChange
	for _, it := range p.items {
		out = append(out, p.changes[it.File.Path]...)
	}
	return out
}

// pick 是 plan 里选中的几项要做的事与记录。
func (p undoPlan) pick(files []apigen.TurnUndoFile) (changes []undoChange, rec []undoneFile) {
	for _, f := range files {
		one := undoneFile{TurnUndoFile: f, Perm: map[string]fs.FileMode{}}
		for _, c := range p.changes[f.Path] {
			changes = append(changes, c)
			if st := p.prints[c.Path]; st != nil && st.Mode().IsRegular() {
				one.Perm[c.Path] = st.Mode().Perm()
			}
		}
		rec = append(rec, one)
	}
	return changes, rec
}

// handleTurnUndoPreview 实现 POST /git/turn-undo/preview：列出撤回会做什么，不改工作区。
func (r *Runtime) handleTurnUndoPreview(w http.ResponseWriter, req *http.Request) {
	var body apigen.TurnUndoPreviewRequest
	res, err := func() (res apigen.TurnUndoPreview, err error) {
		if err := readJSON(w, req, &body); err != nil {
			return res, err
		}
		if err := checkUndoTurns(body.Turns); err != nil {
			return res, err
		}
		repos, err := r.turnRepos(req)
		if err != nil {
			return res, err
		}
		ctx, cancel := context.WithTimeout(req.Context(), undoTimeout)
		defer cancel()
		if err := r.recoverIfNeeded(ctx); err != nil {
			return res, err
		}
		r.undoMu.RLock()
		defer r.undoMu.RUnlock()
		res, _, err = r.previewUndo(ctx, repos, body.Turns)
		return res, err
	}()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// recoverIfNeeded 先把上次没退完的退回去：工作区停在一半时算出的方案没有意义。
func (r *Runtime) recoverIfNeeded(ctx context.Context) error {
	r.undoMu.RLock()
	st, err := r.readUndoState()
	r.undoMu.RUnlock()
	if err != nil || st.Job == nil {
		return err
	}
	return r.finishTurnUndo(ctx)
}

// lockUndo 独占工作区：不与拍快照、预览、放回没推送的代码和同步同时进行。
func (r *Runtime) lockUndo() (unlock func()) {
	r.undoMu.Lock()
	r.syncs.mu.Lock()
	return func() {
		r.syncs.mu.Unlock()
		r.undoMu.Unlock()
	}
}

// handleTurnUndo 实现 POST /git/turn-undo：选中的要么全部写成，要么都不写。
func (r *Runtime) handleTurnUndo(w http.ResponseWriter, req *http.Request) {
	var body apigen.TurnUndoRequest
	res, err := func() (res apigen.TurnUndoRecord, err error) {
		if err := readJSON(w, req, &body); err != nil {
			return res, err
		}
		if err := checkUndoTurns(body.Turns); err != nil {
			return res, err
		}
		repos, err := r.turnRepos(req)
		if err != nil {
			return res, err
		}
		return r.undoTurns(req.Context(), repos, body)
	}()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// errTurnRunning：控制面看过没有线程在跑之后，又有一轮赶在写入之前开始了。起拍要等撤回写完，所以拿着锁看到的就算数。
var errTurnRunning = errf(http.StatusConflict, "agent_working", "an agent just started working in this environment; try again when it is done")

func (r *Runtime) undoTurns(ctx context.Context, repos []turnRepo, body apigen.TurnUndoRequest) (res apigen.TurnUndoRecord, err error) {
	defer r.lockUndo()()
	if r.turns.running() {
		return res, errTurnRunning
	}
	ctx, cancel := context.WithTimeout(ctx, undoTimeout)
	defer cancel()
	st, err := r.readUndoState()
	if err != nil {
		return res, err
	}
	if err := r.recoverUndo(ctx, &st); err != nil {
		return res, err
	}
	view, plans, err := r.previewUndo(ctx, repos, body.Turns)
	if err != nil {
		return res, err
	}
	if view.Token != body.Token {
		return res, errStaleUndo()
	}
	picked := map[string][]string{}
	for _, s := range body.Select {
		var mount string
		if s.Mount != nil {
			mount = *s.Mount
		}
		if picked[mount] != nil {
			return res, badRequest("mount %q is selected twice", mount)
		}
		picked[mount] = s.Paths
	}
	var works []undoWork
	for _, u := range plans {
		paths := picked[u.repo.mount]
		delete(picked, u.repo.mount)
		var files []apigen.TurnUndoFile
		var left []undoLeft
		for _, it := range u.plan.items {
			if slices.Contains(paths, it.File.Path) {
				if it.Status != apigen.TurnUndoReady {
					return res, badRequest("%s cannot be put back", it.File.Path)
				}
				files = append(files, it.File)
			} else if it.Status != apigen.TurnUndoDone {
				left = append(left, undoLeft{Path: it.File.Path, Turns: it.File.Turns})
			}
		}
		if len(files) != len(paths) {
			return res, badRequest("unknown or repeated path in the selection")
		}
		if len(files) == 0 {
			continue
		}
		changes, rec := u.plan.pick(files)
		works = append(works, undoWork{
			repo:    undoRecordRepo{Mount: u.repo.mount, Top: u.repo.top, Before: u.now, Files: rec, Left: left},
			changes: changes, prints: u.plan.prints, proof: u.proof,
		})
	}
	if len(picked) > 0 || len(works) == 0 {
		return res, badRequest("nothing to put back is selected")
	}
	var dropped []undoRecord
	err = r.runUndo(ctx, &st, body.Turns, "", works, func(st *undoState, rec undoRecord) {
		res = rec.public()
		st.Undos = append(st.Undos, rec)
		if n := len(st.Undos) - undoKeep; n > 0 {
			dropped = slices.Clone(st.Undos[:n])
			st.Undos = slices.Delete(st.Undos, 0, n)
		}
	})
	if err != nil {
		return apigen.TurnUndoRecord{}, err
	}
	for _, rec := range dropped {
		r.unpinUndo(context.WithoutCancel(ctx), rec)
	}
	return res, nil
}

// handleTurnUndoRestore 实现 POST /git/turn-undo/restore：把一次撤回放回来；之后又改过同一处的不动，留在记录里。
func (r *Runtime) handleTurnUndoRestore(w http.ResponseWriter, req *http.Request) {
	var body apigen.TurnUndoRestoreRequest
	res, err := func() (res apigen.TurnUndoRestoreResult, err error) {
		if err := readJSON(w, req, &body); err != nil {
			return res, err
		}
		repos, err := r.turnRepos(req)
		if err != nil {
			return res, err
		}
		return r.restoreUndo(req.Context(), repos, body.ID)
	}()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (r *Runtime) restoreUndo(ctx context.Context, repos []turnRepo, id string) (res apigen.TurnUndoRestoreResult, err error) {
	res.Kept = []apigen.TurnUndoSelection{}
	defer r.lockUndo()()
	if r.turns.running() {
		return res, errTurnRunning
	}
	ctx, cancel := context.WithTimeout(ctx, undoTimeout)
	defer cancel()
	st, err := r.readUndoState()
	if err != nil {
		return res, err
	}
	if err := r.recoverUndo(ctx, &st); err != nil {
		return res, err
	}
	at := slices.IndexFunc(st.Undos, func(u undoRecord) bool { return u.ID == id })
	if at < 0 {
		return res, errf(http.StatusNotFound, "not_found", "this undo was already restored, or is no longer kept")
	}
	rec := st.Undos[at]
	var works []undoWork
	var after []undoRecordRepo // 这次恢复之后还留着的
	var back []undoRestoredFiles
	for _, repo := range rec.Repos {
		work, kept, n := undoWork{}, repo.Files, 0 // 仓库已经不在的整个留着
		here, err := r.pinned(ctx, rec.ID, repo)   // 原来的位置换成了别的仓库时不照着旧记录写
		if err != nil {
			return res, err
		}
		if here && slices.ContainsFunc(repos, func(t turnRepo) bool { return t.top == repo.Top }) {
			if work, kept, n, err = r.planRestore(ctx, repo); err != nil {
				return res, err
			}
		}
		res.Restored += n
		if n > 0 {
			b := undoRestoredFiles{Mount: repo.Mount, Top: repo.Top}
			for _, f := range repo.Files {
				if !slices.ContainsFunc(kept, func(k undoneFile) bool { return k.Path == f.Path }) {
					b.Files = append(b.Files, f.TurnUndoFile)
				}
			}
			back = append(back, b)
		}
		if len(work.changes) > 0 {
			works = append(works, work)
		}
		if len(kept) > 0 {
			var paths []string
			for _, f := range kept {
				paths = append(paths, f.Path)
			}
			res.Kept = append(res.Kept, undoSelection(repo.Mount, paths))
			repo.Files = kept
			after = append(after, repo)
		}
	}
	record := func(st *undoState) {
		st.addRestored(rec.ID, back)
		if len(after) == 0 {
			st.Undos = slices.Delete(st.Undos, at, at+1)
		} else {
			st.Undos[at].Repos = after
		}
	}
	if len(works) > 0 {
		var job undoRecord
		if err := r.runUndo(ctx, &st, rec.Turns, id, works, func(st *undoState, j undoRecord) { job = j; record(st) }); err != nil {
			return apigen.TurnUndoRestoreResult{}, err
		}
		r.unpinUndo(context.WithoutCancel(ctx), job)
	} else if res.Restored > 0 { // 主人自己已经改回来了，只剩记录要去掉
		st.Undos, st.Restores = slices.Clone(st.Undos), slices.Clone(st.Restores)
		record(&st)
		if err := r.writeUndoState(st); err != nil {
			return apigen.TurnUndoRestoreResult{}, fsError(err)
		}
	}
	if res.Restored > 0 { // 全部恢复了的仓库不再留着那两棵树
		rec.Repos = slices.DeleteFunc(slices.Clone(rec.Repos), func(a undoRecordRepo) bool {
			return slices.ContainsFunc(after, func(b undoRecordRepo) bool { return a.Top == b.Top })
		})
		r.unpinUndo(context.WithoutCancel(ctx), rec)
	}
	return res, nil
}

// planRestore 把撤回当成一轮改动再退掉。kept 是不能恢复的，n 是恢复（或已经是恢复后样子）的项数。
func (r *Runtime) planRestore(ctx context.Context, repo undoRecordRepo) (work undoWork, kept []undoneFile, n int, err error) {
	perm := map[string]fs.FileMode{}
	var groups [][]string
	left := map[string]bool{}
	for _, f := range repo.Files {
		groups = append(groups, f.Paths)
		for _, p := range f.Paths {
			left[p] = true
		}
		maps.Copy(perm, f.Perm)
	}
	// 只认撤回时就算一件事的改名：重新推断的可能牵上已经恢复过的，或把两件事并成一件
	step, err := r.loadUndoStep(ctx, repo.Top, "", repo.Before, repo.After, math.MaxInt, func(a, b string) bool {
		return slices.ContainsFunc(groups, func(g []string) bool { return slices.Contains(g, a) && slices.Contains(g, b) })
	})
	if err != nil {
		return work, nil, 0, err
	}
	step.units = slices.DeleteFunc(step.units, func(u undoUnit) bool { return !left[u.path] }) // 之前恢复过的不再动
	// 撤回本身就可能让改动数超过平时拍摄的上限，那也得能恢复
	var put []string // 撤回写过的，放回去后就被忽略的也要看得见
	for _, u := range step.units {
		put = append(put, u.paths()...)
	}
	tree, reason := r.captureTreeUpTo(ctx, repo.Top, maxSnapshotFiles+2*len(step.units), put...)
	if reason != "" {
		return work, nil, 0, errf(http.StatusConflict, "git_failed", "could not read the working tree of %s: %s", repo.Top, reason)
	}
	now, err := r.treeEntries(ctx, repo.Top, tree)
	if err != nil {
		return work, nil, 0, err
	}
	plan, err := r.planUndo(ctx, repo.Top, now, tree, []undoStep{step}, groups)
	if err != nil {
		return work, nil, 0, err
	}
	var files []apigen.TurnUndoFile
	for _, f := range repo.Files {
		// 一组里只有真正变过的路径才在方案里
		i := slices.IndexFunc(plan.items, func(it apigen.TurnUndoItem) bool {
			return slices.ContainsFunc(it.File.Paths, func(p string) bool { return slices.Contains(f.Paths, p) })
		})
		switch {
		case i < 0:
			n++
		case plan.items[i].Status == apigen.TurnUndoReady:
			// 分开撤的一删一增，合起来看可能成了改名：两条记录对着同一项，只做一次
			if !slices.ContainsFunc(files, func(g apigen.TurnUndoFile) bool { return g.Path == plan.items[i].File.Path }) {
				files = append(files, plan.items[i].File)
			}
			n++
		case plan.items[i].Status == apigen.TurnUndoDone:
			n++
		default:
			kept = append(kept, f)
		}
	}
	changes, rec := plan.pick(files)
	return undoWork{
		repo:    undoRecordRepo{Mount: repo.Mount, Top: repo.Top, Before: tree, Files: rec},
		changes: changes, prints: plan.prints, perm: perm,
	}, kept, n, nil
}

// handleTurnUndoDiff 实现 GET /git/turn-undo/diff：预览里一个文件在两棵树之间的差别（撤回会改什么，或这一轮之后又改了什么）。
func (r *Runtime) handleTurnUndoDiff(w http.ResponseWriter, req *http.Request) {
	res, err := func() (res apigen.GitFileDiff, err error) {
		q := req.URL.Query()
		opts, err := parseDiffOptions(q, false)
		if err != nil {
			return res, err
		}
		rng := gitRange{from: q.Get("from"), to: q.Get("to")}
		if !commitHashRe.MatchString(rng.from) || !commitHashRe.MatchString(rng.to) {
			return res, badRequest("from and to must be tree ids")
		}
		root, wd, err := r.scope(req)
		if err != nil {
			return res, err
		}
		top, err := r.requireRepo(req.Context(), root, wd, "", q.Get("mount"))
		if err != nil {
			return res, err
		}
		return r.fileDiff(req.Context(), top, repoState{rng: rng}, opts)
	}()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
