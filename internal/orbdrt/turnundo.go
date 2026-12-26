package orbdrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
)

// 撤回一轮的文件改动：对每个文件比三份内容，这一轮开始时（目标）、结束时（基准）与工作区现在的样子。现在等于结束时就直接
// 换回目标；不等则做三方合并，只退掉这一轮的部分；合不了的算冲突，不动。恢复是同一件事反过来。这个文件只算方案，不改工作区；
// 写入在 turnundo_write.go。
//
// 每一步都按「说不清就不动」处理：磁盘上的内容与 git 看到的对不上、上级路径是符号链接、有被忽略的文件挡着，都不撤。

// treeEntry 是树里的一项；零值表示没有这个路径。
type treeEntry struct {
	Mode string `json:"mode,omitempty"`
	OID  string `json:"oid,omitempty"`
}

const (
	modeFile    = "100644"
	modeExec    = "100755"
	modeLink    = "120000"
	modeGitlink = "160000"
)

func (e treeEntry) none() bool    { return e.Mode == "" }
func (e treeEntry) regular() bool { return e.Mode == modeFile || e.Mode == modeExec }

func noTree(mode, oid string) treeEntry {
	if strings.Trim(mode, "0") == "" {
		return treeEntry{}
	}
	return treeEntry{Mode: mode, OID: oid}
}

// treeEntries 列出整棵树。
func (r *Runtime) treeEntries(ctx context.Context, top, tree string) (map[string]treeEntry, error) {
	out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "--no-replace-objects", "ls-tree", "-r", "-z", "--full-tree", tree)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, errf(http.StatusInternalServerError, "git_failed", "the working tree of %s has too many files", top)
	}
	m := make(map[string]treeEntry)
	for _, rec := range gitdiff.NULFields(out) {
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, fmt.Errorf("unexpected ls-tree record %q", rec)
		}
		m[path] = treeEntry{Mode: f[0], OID: f[2]}
	}
	return m, nil
}

// treeChange 是两棵树之间一个路径的前后两项。
type treeChange struct{ from, to treeEntry }

func (r *Runtime) treeChanges(ctx context.Context, top, from, to string) (map[string]treeChange, error) {
	out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "--no-replace-objects", "diff-tree", "-r", "--raw", "--no-renames", "--no-abbrev", "-z",
		"--ignore-submodules=none", from, to, "--")
	if err != nil {
		return nil, err
	}
	toks := gitdiff.NULFields(out)
	if truncated || len(toks)%2 != 0 {
		return nil, errf(http.StatusInternalServerError, "git_failed", "could not compare the snapshots of %s", top)
	}
	m := make(map[string]treeChange, len(toks)/2)
	for i := 0; i < len(toks); i += 2 {
		f := strings.Fields(strings.TrimPrefix(toks[i], ":"))
		if len(f) != 5 {
			return nil, fmt.Errorf("unexpected diff-tree record %q", toks[i])
		}
		m[toks[i+1]] = treeChange{from: noTree(f[0], f[2]), to: noTree(f[1], f[3])}
	}
	return m, nil
}

// undoStep 是要退掉的一段变化（一轮，或恢复时的一次撤回）：从 to 退回 from。
type undoStep struct {
	turn     string
	from, to string
	units    []undoUnit
	hidden   []string // 见 hiddenBefore
	started  int64    // 这一轮开始的时刻（unix 纳秒）；恢复时为 0
}

// undoUnit 是其中一个文件；改名时 old 是原来的名字，两个名字当成一件事。
type undoUnit struct {
	path, old string
	treeChange
}

func (u undoUnit) paths() []string {
	if u.old != "" {
		return []string{u.path, u.old}
	}
	return []string{u.path}
}

func (r *Runtime) loadUndoStep(ctx context.Context, top, turn, from, to string, limit int, paired func(old, new string) bool) (undoStep, error) {
	s := undoStep{turn: turn, from: from, to: to}
	if from == to {
		return s, nil
	}
	raw, err := r.treeChanges(ctx, top, from, to)
	if err != nil {
		return s, err
	}
	// 改名与界面上的列表用同一次判断
	files, truncated, err := r.changedFiles(ctx, top, gitRange{from: from, to: to}, false, limit)
	if err != nil {
		return s, err
	}
	if truncated {
		return s, errf(http.StatusConflict, "too_many_files", "too many files changed in %s", top)
	}
	for _, f := range files {
		if f.OldPath == nil || f.Status != apigen.GitFileChangeStatusRenamed || (paired != nil && !paired(*f.OldPath, f.Path)) {
			continue
		}
		a, b := raw[*f.OldPath], raw[f.Path]
		if a.from.none() || !a.to.none() || b.to.none() || !b.from.none() {
			continue
		}
		s.units = append(s.units, undoUnit{path: f.Path, old: *f.OldPath, treeChange: treeChange{from: a.from, to: b.to}})
		delete(raw, *f.OldPath)
		delete(raw, f.Path)
	}
	for _, p := range slices.Sorted(maps.Keys(raw)) {
		s.units = append(s.units, undoUnit{path: p, treeChange: raw[p]})
	}
	return s, nil
}

// undoChange 是要对工作区做的一处改动。
type undoChange struct {
	Path string    `json:"path"`
	From treeEntry `json:"from"` // 现在
	To   treeEntry `json:"to"`   // 写成
	Like string    `json:"like,omitempty"`
}

// undoPlan 是一个仓库的方案。changes 按清单里的项分组，键为 TurnUndoItem.File.Path，只有 ready 的有。
type undoPlan struct {
	items   []apigen.TurnUndoItem
	changes map[string][]undoChange
	prints  map[string]fs.FileInfo // 各路径在核对内容之前的样子，写入前再比一次
}

// pathSets 是并查集：改名把两个路径连成一组，几轮里改过同一路径的也在一组，整组一起撤或一起不撤。
type pathSets map[string]string

func (s pathSets) find(p string) string {
	for s[p] != "" && s[p] != p {
		p = s[p]
	}
	return p
}

func (s pathSets) join(paths ...string) {
	for _, p := range paths {
		if a, b := s.find(paths[0]), s.find(p); a != b {
			s[b] = a
		}
	}
}

type undoFailure struct {
	status apigen.TurnUndoItemStatus
	reason apigen.TurnUndoItemReason
}

// undoMerger 按内容合并，相同的三份只算一次。
type undoMerger struct {
	r    *Runtime
	top  string
	seen map[[3]string]string // 冲突时为空
}

// maxUndoMergeBytes：更大的文件不合并，又被改过就算冲突。
const maxUndoMergeBytes = 16 << 20

func (m *undoMerger) blobs(ctx context.Context, now, base, want string) (string, error) {
	key := [3]string{now, base, want}
	if oid, ok := m.seen[key]; ok {
		return oid, nil
	}
	oid, err := m.merge(ctx, now, base, want)
	if err == nil {
		m.seen[key] = oid
	}
	return oid, err
}

func (m *undoMerger) merge(ctx context.Context, now, base, want string) (string, error) {
	for _, oid := range []string{now, base, want} {
		b, truncated, err := m.r.gitOK(ctx, m.top, nil, maxUndoMergeBytes, "--no-replace-objects", "cat-file", "blob", oid)
		if err != nil {
			return "", err
		}
		if truncated || bytes.IndexByte(b, 0) >= 0 {
			return "", nil
		}
	}
	res, err := m.r.git(ctx, m.top, nil, 4096, "--no-replace-objects", "merge-file", "--object-id", "--quiet", now, base, want)
	switch {
	case err != nil:
		return "", err
	case res.code > 0 && res.code < 128:
		return "", nil
	case res.code != 0:
		return "", gitFailure("merge-file", res)
	}
	oid := strings.TrimSpace(string(res.out))
	if !commitHashRe.MatchString(oid) {
		return "", fmt.Errorf("unexpected merge-file output %q", oid)
	}
	return oid, nil
}

// back 把 now 里从 want 到 base 的那部分变化退掉。ok 为假表示冲突。
func (m *undoMerger) back(ctx context.Context, now, base, want treeEntry) (out treeEntry, ok bool, err error) {
	switch {
	case now == want, now == base:
		return want, true, nil
	case !now.regular() || !base.regular() || !want.regular():
		return treeEntry{}, false, nil
	}
	pick := func(now, base, want string) (string, bool) {
		switch {
		case now == base, now == want:
			return want, true
		case base == want:
			return now, true
		}
		return "", false
	}
	if out.Mode, ok = pick(now.Mode, base.Mode, want.Mode); !ok {
		return out, false, nil
	}
	if out.OID, ok = pick(now.OID, base.OID, want.OID); !ok {
		out.OID, err = m.blobs(ctx, now.OID, base.OID, want.OID)
	}
	return out, out.OID != "", err
}

// planUndo 算出把 steps（新到旧）从 now 里退掉要改什么。together 另外把一些路径绑在一起。
func (r *Runtime) planUndo(ctx context.Context, top string, now map[string]treeEntry, nowTree string, steps []undoStep, together [][]string) (undoPlan, error) {
	sets := pathSets{}
	turns := map[string][]string{} // 路径 → 改过它的轮次
	var order []string
	for _, s := range steps {
		for _, u := range s.units {
			for _, p := range u.paths() {
				if turns[p] == nil {
					order = append(order, p)
				}
				if !slices.Contains(turns[p], s.turn) {
					turns[p] = append(turns[p], s.turn)
				}
			}
			sets.join(u.paths()...)
		}
	}
	for _, g := range together {
		sets.join(g...)
	}
	for _, p := range order { // 文件换成了同名目录（或反过来）：拆开撤会互相挡着
		for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p[:i], '/') {
			if turns[p[:i]] != nil {
				sets.join(p, p[:i])
			}
		}
	}
	m := &undoMerger{r: r, top: top, seen: map[[3]string]string{}}
	failed := map[string]undoFailure{}
	for _, s := range steps {
		for _, p := range s.hidden {
			failed[sets.find(p)] = undoFailure{status: apigen.TurnUndoBlocked, reason: apigen.TurnUndoIgnored}
		}
	}
	for { // 组与组互不影响，只有磁盘核对出新的问题时才要重来：别的组原本指望它让出位置
		over := map[string]treeEntry{}
		src := map[string]string{} // 路径上的内容来自现在磁盘上的哪个文件；空串表示没有来处
		merged := map[string]bool{}
		cur := func(p string) treeEntry {
			if e, ok := over[p]; ok {
				return e
			}
			return now[p]
		}
		for _, s := range steps {
			for _, u := range s.units {
				id := sets.find(u.path)
				if _, bad := failed[id]; bad {
					continue
				}
				c := cur(u.path)
				if slices.Contains([]string{u.from.Mode, u.to.Mode, c.Mode, cur(u.old).Mode}, modeGitlink) {
					failed[id] = undoFailure{status: apigen.TurnUndoBlocked, reason: apigen.TurnUndoSubmodule}
					continue
				}
				if u.old != "" {
					o := cur(u.old)
					if c.none() && o == u.from {
						continue // 已经改回原名
					}
					if c.none() || !o.none() {
						failed[id] = undoFailure{status: apigen.TurnUndoConflict}
						continue
					}
				}
				out, ok, err := m.back(ctx, c, u.to, u.from)
				if err != nil {
					return undoPlan{}, err
				}
				if !ok {
					failed[id] = undoFailure{status: apigen.TurnUndoConflict}
					continue
				}
				if c != u.to && out != c {
					merged[id] = true
				}
				if u.old != "" {
					from, moved := src[u.path]
					if !moved {
						from = u.path
					}
					over[u.path], over[u.old], src[u.path], src[u.old] = treeEntry{}, out, "", from
				} else {
					if c.none() || out.none() {
						src[u.path] = ""
					}
					over[u.path] = out
				}
			}
		}
		before := len(failed)
		var changes []undoChange
		for _, p := range order {
			if to, ok := over[p]; ok && to != now[p] {
				if _, bad := failed[sets.find(p)]; !bad {
					c := undoChange{Path: p, From: now[p], To: to}
					if from := src[p]; from != p {
						c.Like = from
					}
					changes = append(changes, c)
				}
			}
		}
		blocked, prints, err := r.undoBlocks(ctx, top, nowTree, changes)
		if err != nil {
			return undoPlan{}, err
		}
		for p, why := range blocked {
			failed[sets.find(p)] = undoFailure{status: apigen.TurnUndoBlocked, reason: why}
		}
		var made []string
		for _, c := range changes {
			if c.From.none() && blocked[c.Path] == "" {
				made = append(made, c.Path)
			}
		}
		moved := map[string]bool{}
		for _, c := range changes {
			moved[c.Like] = true
		}
		for _, c := range changes { // 要删的比这几轮还早就在磁盘上：不是那时新建的，只是快照当时没看见
			if !c.To.none() || moved[c.Path] || prints[c.Path] == nil {
				continue
			}
			id := sets.find(c.Path)
			began := int64(math.MaxInt64)
			for _, s := range steps {
				if slices.ContainsFunc(s.units, func(u undoUnit) bool { return sets.find(u.path) == id }) {
					began = min(began, s.started)
				}
			}
			if existedBefore(filepath.Join(top, filepath.FromSlash(c.Path)), prints[c.Path], began) {
				failed[id] = undoFailure{status: apigen.TurnUndoBlocked, reason: apigen.TurnUndoIgnored}
			}
		}
		if len(made) > 0 { // 放回被忽略的位置，git 就看不见它，之后也恢复不了
			hidden, err := r.ignored(ctx, top, made)
			if err != nil {
				return undoPlan{}, err
			}
			for _, p := range hidden {
				failed[sets.find(p)] = undoFailure{status: apigen.TurnUndoBlocked, reason: apigen.TurnUndoIgnored}
			}
		}
		// git 说已经没有了、磁盘上却还在的（后来才被忽略）：不动它，也不能说成已经撤掉
		for p, to := range over {
			if to.none() && now[p].none() {
				if st, err := os.Lstat(filepath.Join(top, filepath.FromSlash(p))); err == nil && !st.IsDir() {
					failed[sets.find(p)] = undoFailure{status: apigen.TurnUndoBlocked, reason: apigen.TurnUndoIgnored}
				}
			}
		}
		if len(failed) > before {
			continue
		}
		return describeUndo(order, sets, turns, now, changes, failed, merged, steps, prints), nil
	}
}

// describeUndo 把方案整理成清单：一组一项。
func describeUndo(order []string, sets pathSets, turns map[string][]string, now map[string]treeEntry, changes []undoChange,
	failed map[string]undoFailure, merged map[string]bool, steps []undoStep, prints map[string]fs.FileInfo,
) undoPlan {
	plan := undoPlan{changes: map[string][]undoChange{}, prints: prints}
	byID := map[string][]undoChange{}
	for _, c := range changes {
		id := sets.find(c.Path)
		byID[id] = append(byID[id], c)
	}
	members := map[string][]string{}
	var ids []string
	for _, p := range order {
		id := sets.find(p)
		if members[id] == nil {
			ids = append(ids, id)
		}
		members[id] = append(members[id], p)
	}
	for _, id := range ids {
		paths := members[id]
		it := apigen.TurnUndoItem{Status: apigen.TurnUndoReady, Merged: merged[id]}
		it.File.Paths = slices.Sorted(slices.Values(paths))
		for _, s := range steps {
			if slices.ContainsFunc(paths, func(p string) bool { return slices.Contains(turns[p], s.turn) }) {
				it.File.Turns = append(it.File.Turns, s.turn)
			}
		}
		slices.Reverse(it.File.Turns) // 旧到新
		list := byID[id]
		if f, bad := failed[id]; bad {
			it.Status, it.Merged = f.status, false
			if f.reason != "" {
				it.Reason = &f.reason
			}
			list = nil
		} else if len(list) == 0 {
			it.Status, it.Merged = apigen.TurnUndoDone, false
		}
		// 名字与动作：能撤的按要做的事，不能撤的按这几轮做过的事反过来说
		var from, to []string
		if len(list) > 0 {
			for _, c := range list {
				switch {
				case c.To.none():
					from = append(from, c.Path)
				case c.From.none():
					to = append(to, c.Path)
				}
			}
		} else {
			first, last := map[string]treeEntry{}, map[string]treeEntry{}
			for _, s := range steps { // 新到旧
				for _, u := range s.units {
					if sets.find(u.path) != id {
						continue
					}
					for _, p := range u.paths() {
						a, b := u.from, u.to
						if u.old == p {
							b = treeEntry{}
						} else if u.old != "" {
							a = treeEntry{}
						}
						if _, ok := last[p]; !ok {
							last[p] = b
						}
						first[p] = a
					}
				}
			}
			for _, p := range it.File.Paths {
				if first[p].none() && !last[p].none() {
					from = append(from, p)
				} else if !first[p].none() && last[p].none() {
					to = append(to, p)
				}
			}
		}
		switch {
		case len(from) > 0 && len(to) > 0:
			it.File.Path, it.File.OldPath, it.File.Action = from[0], &to[0], apigen.TurnUndoRename
		case len(from) > 0:
			it.File.Path, it.File.Action = from[0], apigen.TurnUndoDelete
		case len(to) > 0:
			it.File.Path, it.File.Action = to[0], apigen.TurnUndoCreate
		default:
			it.File.Path, it.File.Action = paths[0], apigen.TurnUndoModify
			if len(list) > 0 {
				it.File.Path = list[0].Path
			}
		}
		plan.items = append(plan.items, it)
		if len(list) > 0 {
			plan.changes[it.File.Path] = list
		}
	}
	slices.SortFunc(plan.items, func(a, b apigen.TurnUndoItem) int { return strings.Compare(a.File.Path, b.File.Path) })
	return plan
}

// undoBlocks 逐处核对磁盘：树里的内容确实就是磁盘上的内容，写入的位置没有别的东西挡着。返回不能动的路径与原因，
// 以及各路径在核对内容之前的样子。
func (r *Runtime) undoBlocks(ctx context.Context, top, nowTree string, changes []undoChange) (map[string]apigen.TurnUndoItemReason, map[string]fs.FileInfo, error) {
	bad := map[string]apigen.TurnUndoItemReason{}
	prints := map[string]fs.FileInfo{}
	leaving := map[string]bool{}
	for _, c := range changes {
		if c.To.none() {
			leaving[c.Path] = true
		}
	}
	oryn := r.home
	if real, err := filepath.EvalSymlinks(r.home); err == nil {
		oryn = real
	}
	oryn = filepath.Join(oryn, ".oryn")
	p := &restorer{r: r, top: top}
	var files []string
	for _, c := range changes {
		file := filepath.Join(top, filepath.FromSlash(c.Path))
		// 名字不是 UTF-8 的过不了 JSON，会和别的文件混在一起
		if !validRelPath(c.Path) || !utf8.ValidString(c.Path) || within(file, oryn) {
			bad[c.Path] = apigen.TurnUndoPathBlocked
			continue
		}
		if nested(top, c.Path) {
			bad[c.Path] = apigen.TurnUndoSubmodule
			continue
		}
		if c.From.none() {
			in, err := p.inTheWay(c.Path, leaving)
			if err != nil {
				return nil, nil, err
			}
			if in != "" && strings.HasPrefix(c.Path, in+"/") {
				bad[c.Path] = apigen.TurnUndoPathBlocked
			} else if in != "" {
				bad[c.Path] = apigen.TurnUndoIgnored
			} else if r.holdsDir(top, c.Path) {
				bad[c.Path] = apigen.TurnUndoPathBlocked
			}
			continue
		}
		if in, err := p.notDirAbove(c.Path); err != nil {
			return nil, nil, err
		} else if in != "" {
			bad[c.Path] = apigen.TurnUndoPathBlocked
			continue
		}
		st, err := os.Lstat(file)
		if errors.Is(err, fs.ErrNotExist) {
			bad[c.Path] = apigen.TurnUndoContent
			continue
		} else if err != nil {
			return nil, nil, fsError(err)
		}
		prints[c.Path] = st
		switch {
		case c.From.regular() && st.Mode().IsRegular():
			files = append(files, c.Path)
		case c.From.Mode == modeLink && st.Mode()&fs.ModeSymlink != 0:
			want, _, err := r.gitOK(ctx, top, nil, 1<<20, "--no-replace-objects", "cat-file", "blob", c.From.OID)
			if err != nil {
				return nil, nil, err
			}
			if got, err := os.Readlink(file); err != nil || got != string(want) {
				bad[c.Path] = apigen.TurnUndoContent
			}
		default:
			bad[c.Path] = apigen.TurnUndoContent
		}
	}
	if len(files) == 0 {
		return bad, prints, nil
	}
	// 与检出来的逐字节比，不只比存进 git 的内容：换行、LFS、过滤器换过样子，或检出时会换样子的，撤回后就再也恢复不了
	dir, err := r.stageTree(ctx, top, nowTree, files)
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	for _, path := range files {
		same, err := sameContent(filepath.Join(dir, stagedFiles, filepath.FromSlash(path)), filepath.Join(top, filepath.FromSlash(path)))
		if err != nil {
			return nil, nil, err
		}
		if !same {
			bad[path] = apigen.TurnUndoContent
		}
	}
	return bad, prints, nil
}

// holdsDir 报告 path 现在是个目录，而且它或里面有空了也不能去掉的目录：文件放不回这个位置。
func (r *Runtime) holdsDir(top, path string) bool {
	held := false
	root := filepath.Join(top, filepath.FromSlash(path))
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if st, err := d.Info(); err == nil {
			if rel, err := filepath.Rel(top, p); err == nil && r.keepsDir(top, filepath.ToSlash(rel), st) {
				held = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return held
}

// gitDirOf 是 top 这份工作树自己的 git 目录。
func (r *Runtime) gitDirOf(ctx context.Context, top string) (string, error) {
	out, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--absolute-git-dir")
	return strings.TrimSuffix(string(out), "\n"), err
}

// nested 报告 path 是不是在 top 里另一个仓库的目录下：外层还跟踪着那里的文件时，也不能替它改。
func nested(top, path string) bool {
	for dir := pathDir(path); dir != "."; dir = pathDir(dir) {
		if _, err := os.Lstat(filepath.Join(top, filepath.FromSlash(dir), ".git")); err == nil {
			return true
		}
	}
	return false
}

// ignored 是 paths 里现在被忽略、git 也没有跟踪的。
func (r *Runtime) ignored(ctx context.Context, top string, paths []string) ([]string, error) {
	res, err := r.checkIgnore(ctx, top, nil, paths)
	if err == nil && res.code == 128 { // 例如在没检出的子模块里
		res, err = r.checkIgnore(ctx, top, nil, paths, "--no-index")
	}
	if err != nil {
		return nil, err
	}
	if res.code > 1 || res.truncated {
		return nil, gitFailure("check-ignore", res)
	}
	return gitdiff.NULFields(res.out), nil
}

func (r *Runtime) checkIgnore(ctx context.Context, dir string, env map[string]string, paths []string, args ...string) (gitResult, error) {
	args = append(append([]string{"check-ignore"}, args...), "-z", "--stdin")
	return r.gitWithEnv(ctx, dir, env, []byte(strings.Join(paths, "\x00")+"\x00"), maxGitOutput, args...)
}

// hiddenBefore 是这一轮里才出现、但按这一轮开始时的忽略规则本来就看不见的文件：它们可能早就在磁盘上，只是快照没有记
// （这一轮改了 .gitignore，或用 add -f 收进来的），不能当成新建的删掉。
func (r *Runtime) hiddenBefore(ctx context.Context, top string, s undoStep, rulesChanged bool, now map[string]treeEntry, nowTree string) ([]string, error) {
	var added []string
	for _, u := range s.units {
		if u.from.none() || u.old != "" {
			added = append(added, u.path)
		}
	}
	if len(added) == 0 || rulesChanged {
		return added, nil
	}
	rules := map[string]bool{}
	for p := range now {
		if isIgnoreFile(p) {
			rules[p] = true
		}
	}
	diff, err := r.treeChanges(ctx, top, s.from, nowTree)
	if err != nil {
		return nil, err
	}
	for p, c := range diff {
		if isIgnoreFile(p) {
			rules[p] = !c.from.none()
		}
	}
	maps.DeleteFunc(rules, func(_ string, there bool) bool { return !there })
	dir, err := r.stageTree(ctx, top, s.from, slices.Collect(maps.Keys(rules)))
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tree := filepath.Join(dir, stagedFiles)
	if err := os.MkdirAll(tree, 0o700); err != nil {
		return nil, err
	}
	gitDir, err := r.gitDirOf(ctx, top)
	if err != nil {
		return nil, err
	}
	env := map[string]string{"GIT_DIR": gitDir, "GIT_WORK_TREE": tree}
	res, err := r.checkIgnore(ctx, tree, env, added, "--no-index")
	if err != nil {
		return nil, err
	}
	if res.code > 1 || res.truncated {
		return nil, gitFailure("check-ignore", res)
	}
	return gitdiff.NULFields(res.out), nil
}

func isIgnoreFile(p string) bool { return p == ".gitignore" || strings.HasSuffix(p, "/.gitignore") }

func sameContent(a, b string) (bool, error) {
	x, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer x.Close()
	y, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer y.Close()
	p, q := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, e1 := io.ReadFull(x, p)
		m, e2 := io.ReadFull(y, q)
		if !bytes.Equal(p[:n], q[:m]) {
			return false, nil
		}
		for _, err := range []error{e1, e2} {
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				return false, err
			}
		}
		if e1 != nil || e2 != nil {
			return (e1 != nil) == (e2 != nil), nil
		}
	}
}

// undoIndex 建一个装着 tree 的私有索引，返回目录与只作用于它的环境变量。
func (r *Runtime) undoIndex(ctx context.Context, top, tree string) (string, map[string]string, error) {
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(r.tmpDir(), "undo-")
	if err != nil {
		return "", nil, err
	}
	env := map[string]string{"GIT_INDEX_FILE": filepath.Join(dir, "index")}
	if _, err := r.gitLong(ctx, top, env, nil, "--no-replace-objects", "read-tree", tree); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, env, nil
}

// stagedFiles 是临时目录里放检出文件的子目录：仓库里可以有叫 index 的文件，不能和私有索引放在一起。
const stagedFiles = "files"

// stageTree 把 tree 里的 paths 检出到一个临时目录的 stagedFiles 下（经过与 git checkout 相同的转换），返回临时目录，用完由调用方删。
func (r *Runtime) stageTree(ctx context.Context, top, tree string, paths []string) (string, error) {
	dir, env, err := r.undoIndex(ctx, top, tree)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return dir, nil
	}
	out := filepath.Join(dir, stagedFiles)
	if _, err := r.gitLong(ctx, top, env, []byte(strings.Join(paths, "\x00")+"\x00"),
		"--no-replace-objects", "-c", "core.symlinks=true", "checkout-index", "--prefix="+out+"/", "-z", "--stdin"); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// changeTree 返回把 changes 应用到 tree 之后的树。
func (r *Runtime) changeTree(ctx context.Context, top, tree string, changes []undoChange) (string, error) {
	if len(changes) == 0 {
		return tree, nil
	}
	dir, env, err := r.undoIndex(ctx, top, tree)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	var in bytes.Buffer
	for _, c := range changes { // 先删：文件可能要换成同名目录里的文件
		if c.To.none() {
			fmt.Fprintf(&in, "0 %s\t%s\x00", strings.Repeat("0", len(c.From.OID)), c.Path)
		}
	}
	for _, c := range changes {
		if !c.To.none() {
			fmt.Fprintf(&in, "%s %s\t%s\x00", c.To.Mode, c.To.OID, c.Path)
		}
	}
	if _, err := r.gitLong(ctx, top, env, in.Bytes(), "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	res, err := r.gitLong(ctx, top, env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(string(res.out))
	if !commitHashRe.MatchString(out) {
		return "", fmt.Errorf("unexpected write-tree output %q", out)
	}
	return out, nil
}
