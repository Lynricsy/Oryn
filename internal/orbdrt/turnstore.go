package orbdrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/gitindex"
)

const (
	snapshotIndexRef = "refs/oryn/turn-index"
	snapshotPrefix   = "refs/oryn/turns/"
	snapshotKeep     = 200
)

var snapshotTurnRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func validSnapshotTurn(turn string) bool { return snapshotTurnRE.MatchString(turn) }

func snapshotError(ctx context.Context) string {
	if ctx.Err() != nil {
		return "timeout"
	}
	return "git_error"
}

// captureTree 只在这次拍摄的私有目录中写索引。以真实索引为初值，才能保留已跟踪但
// 匹配忽略规则的路径（包括只在暂存区新增的路径）；add -A 以工作区内容覆盖暂存内容。
func (r *Runtime) captureTree(ctx context.Context, top string) (tree, reason string) {
	return r.captureTreeUpTo(ctx, top, maxSnapshotFiles)
}

// captureTreeUpTo 同 captureTree，相对 HEAD 改动的文件至多 limit 个；also 里在磁盘上的文件即使被忽略也收进来。
func (r *Runtime) captureTreeUpTo(ctx context.Context, top string, limit int, also ...string) (tree, reason string) {
	if top == "" {
		return "", "missing"
	}
	out, truncated, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil || truncated {
		return "", snapshotError(ctx)
	}
	src := strings.TrimSuffix(string(out), "\n")
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return "", "git_error"
	}
	tmp, err := os.MkdirTemp(r.tmpDir(), "turn-")
	if err != nil {
		return "", "git_error"
	}
	defer os.RemoveAll(tmp)
	idx := filepath.Join(tmp, "index")
	// 不触发 post-index-change 等仓库钩子，也不向真实仓库写入 sharedindex。ignoreStat 会让刷新过的条目从此不再比较。
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "-c", "core.ignoreStat=false", "-c", "index.skipHash=false"}
	env := map[string]string{"GIT_INDEX_FILE": idx}
	feed := func(stdin []byte, limit int, args ...string) (gitResult, error) {
		return r.gitWithEnv(ctx, top, env, stdin, limit, slices.Concat(flags, args)...)
	}
	run := func(limit int, args ...string) (gitResult, error) { return feed(nil, limit, args...) }
	st, err := os.Lstat(src)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// 新仓库可能连 HEAD 都没有，此时从不存在的临时索引直接 add。
		head, err := r.revParse(ctx, top, "HEAD^{tree}")
		if err != nil {
			return "", snapshotError(ctx)
		}
		if head != "" {
			if res, err := run(4096, "read-tree", head); err != nil || res.code != 0 || res.truncated {
				return "", snapshotError(ctx)
			}
		}
	case err != nil || !st.Mode().IsRegular() || gitindex.Copy(src, idx) != nil:
		return "", "git_error"
	}
	var orig []byte
	var before os.FileInfo // 起点的索引文件；没有真实索引时为 nil，不留副本
	if st != nil {
		if orig, err = os.ReadFile(idx); err != nil {
			return "", "git_error"
		}
		if r.useTurnIndex(top, src, idx, sha256.Sum256(orig)) {
			flags = append(flags, keptIndexArgs...)
		}
		if before, err = os.Lstat(idx); err != nil {
			return "", "git_error"
		}
	}
	began := time.Now()
	// 禁用重命名合并，-z 每个路径正好一个 NUL。先限额，避免把巨量未跟踪文件写成对象。
	// 让 status 把刷新过的 stat 写回这份索引，后面的 add 不必再读一遍；锁落在私有目录里。只有这一条命令这样，且不进子模块看
	// 里面改了什么（拍下的只有它的提交）：git 会在子模块里另起 status，刷新的就是子模块的真实索引了。
	env["GIT_OPTIONAL_LOCKS"] = "1"
	status, err := run(maxGitOutput, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=dirty")
	delete(env, "GIT_OPTIONAL_LOCKS")
	if err != nil || (!status.truncated && status.code != 0) {
		return "", snapshotError(ctx)
	}
	if status.truncated || bytes.Count(status.out, []byte{0}) > limit {
		return "", "too_many_files"
	}
	// 索引换成了另一个文件，说明 status 写回了新的 stat
	if after, err := os.Lstat(idx); before != nil && err == nil && !os.SameFile(before, after) {
		r.keepTurnIndex(top, idx, orig, began)
	}
	if res, err := run(4096, "add", "-A"); err != nil || res.code != 0 || res.truncated {
		return "", snapshotError(ctx)
	}
	var there bytes.Buffer
	in := &restorer{r: r, top: top}
	for _, p := range also { // 上级换成了链接、或成了别的仓库的，git 不收，也不是原来那个文件了
		if above, err := in.notDirAbove(p); err != nil || above != "" || nested(top, p) {
			continue
		}
		if st, err := os.Lstat(filepath.Join(top, filepath.FromSlash(p))); err == nil && !st.IsDir() {
			there.WriteString(p + "\x00")
		}
	}
	if there.Len() > 0 {
		if res, err := feed(there.Bytes(), 4096, "--literal-pathspecs", "add", "-f", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil || res.code != 0 || res.truncated {
			return "", snapshotError(ctx)
		}
	}
	res, err := run(4096, "write-tree")
	tree = strings.TrimSpace(string(res.out))
	if err != nil || res.code != 0 || res.truncated || !commitHashRe.MatchString(tree) {
		return "", snapshotError(ctx)
	}
	return tree, ""
}

// turn-index 是一个由 ref 保活的有序 JSON blob。tree 自身没有时间信息，也无法从
// packed-refs 的文件时间推断先后；按首次记录顺序淘汰，失败的轮次同样占一项。
type snapshotTurn struct {
	Turn   string `json:"turn"`
	Start  string `json:"start,omitempty"`
	End    string `json:"end,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Mark 是起拍时的 HEAD，收拍后换成下面几项。Noted 表示记全了；更早版本拍的没有，撤不了
	Mark  *headMark `json:"mark,omitempty"`
	Noted bool      `json:"noted,omitempty"`
	Moved bool      `json:"moved,omitempty"`
	// Base、Tip 是起拍与收拍时的 HEAD：交付时靠它们看出更早的改动、提交了哪些文件
	Base string   `json:"base,omitempty"`
	Tip  string   `json:"tip,omitempty"`
	Log  *shipLog `json:"shipLog,omitempty"`
	Gap  bool     `json:"shipGap,omitempty"` // 段间切换不影响撤回，但不能把它算成提交
	// Rules 是整轮没变过的树外忽略规则（见 outsideRules）；变过时为空。Started 是起拍的时刻（unix 纳秒）
	Rules   string `json:"rules,omitempty"`
	Started int64  `json:"started,omitempty"`
	// Thread、Ended 是哪个线程的一轮、收拍的时刻：和 Started 一起认出改动日志里属于这一轮的写入（见 agentWrote）
	Thread string   `json:"thread,omitempty"`
	Ended  int64    `json:"ended,omitempty"`
	Saved  []string `json:"saved,omitempty"`
	Mixed  bool     `json:"mixed,omitempty"`
	// 收尾之后同一轮又动起来，到再次收尾之前：Prev 是前面几段合起来的结尾（end 引用仍指着它），
	// From 是这一段开始时的工作区。期间 End 为空，这一轮算没拍完
	Prev string `json:"prev,omitempty"`
	From string `json:"from,omitempty"`
	// Resumed 只见于旧记录：收尾之后又动过手而没有重开，End 之后的改动没有记下来，首尾两棵树说不全这一轮
	Resumed bool `json:"resumed,omitempty"`
	// Segment 与扩展在放行工具前写在仓库外的段号配对。上一段即使留下了完整的引用，也不能撤。
	Segment string `json:"segment,omitempty"`
}

type snapshotIndex struct {
	oid   string
	turns []snapshotTurn
}

func (idx snapshotIndex) position(turn string) int {
	for i := range idx.turns {
		if idx.turns[i].Turn == turn {
			return i
		}
	}
	return -1
}

func (idx snapshotIndex) find(turn string) *snapshotTurn {
	if i := idx.position(turn); i >= 0 {
		return &idx.turns[i]
	}
	return nil
}

func validSnapshotReason(reason string) bool {
	switch reason {
	case "missing", "incomplete", "timeout", "too_many_files", "misaligned", "git_error":
		return true
	}
	return false
}

func (r *Runtime) readSnapshotIndex(ctx context.Context, top string) (snapshotIndex, error) {
	var idx snapshotIndex
	oid, err := r.revParse(ctx, top, snapshotIndexRef)
	if err != nil || oid == "" {
		return idx, err
	}
	out, truncated, err := r.gitOK(ctx, top, nil, 8<<20, "--no-replace-objects", "cat-file", "blob", oid)
	if err != nil {
		return idx, err
	}
	if truncated || json.Unmarshal(out, &idx.turns) != nil || len(idx.turns) == 0 || len(idx.turns) > snapshotKeep {
		return snapshotIndex{}, errors.New("invalid turn index")
	}
	// 仓库里的内容不可信。特别是后面要将淘汰项的名称写入 update-ref 的命令流。
	seen := make(map[string]bool, len(idx.turns))
	for _, s := range idx.turns {
		if !validSnapshotTurn(s.Turn) || seen[s.Turn] ||
			(s.Reason != "" && !validSnapshotReason(s.Reason)) ||
			(s.Start == "" && (s.End != "" || s.Reason == "")) ||
			(s.Start != "" && !commitHashRe.MatchString(s.Start)) || (s.End != "" && !commitHashRe.MatchString(s.End)) ||
			(s.Prev != "" && !commitHashRe.MatchString(s.Prev)) || (s.From != "" && !commitHashRe.MatchString(s.From)) {
			return snapshotIndex{}, errors.New("invalid turn record")
		}
		seen[s.Turn] = true
	}
	idx.oid = oid
	return idx, nil
}

// 索引、首尾树引用和过期引用在一个事务内更新；校验读到的旧 oid，且绝不沿符号引用改写其它分支。
func (r *Runtime) writeSnapshotIndex(ctx context.Context, top string, idx snapshotIndex, refs string) error {
	data, err := json.Marshal(idx.turns)
	if err != nil {
		return err
	}
	out, truncated, err := r.gitOK(ctx, top, data, 4096, "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	oid := strings.TrimSpace(string(out))
	if truncated || !commitHashRe.MatchString(oid) {
		return errors.New("invalid turn index oid")
	}
	if idx.oid == "" {
		refs += "create " + snapshotIndexRef + " " + oid + "\n"
	} else {
		refs += "update " + snapshotIndexRef + " " + oid + " " + idx.oid + "\n"
	}
	_, _, err = r.gitOK(ctx, top, []byte(refs), 4096, "-c", "core.hooksPath=/dev/null", "update-ref", "--no-deref", "--stdin")
	return err
}

// saveSnapshot 由调用方按仓库串行调用。失败是终态；收到重复的首拍时，即使旧记录完整，
// 也不能拿旧首拍去配新尾拍，更不能把旧结果展示成新一轮的结果。
func (r *Runtime) saveSnapshot(ctx context.Context, top, turn, phase, tree, reason string, note turnNote) error {
	if top == "" || !validSnapshotTurn(turn) || (phase != "start" && phase != "resume" && phase != "end") ||
		(reason == "" && !commitHashRe.MatchString(tree)) || (reason != "" && (tree != "" || !validSnapshotReason(reason))) {
		return errors.New("invalid turn snapshot")
	}
	idx, err := r.readSnapshotIndex(ctx, top)
	if err != nil {
		return err
	}
	var refs string
	s := idx.find(turn)
	if s == nil {
		if len(idx.turns) == snapshotKeep {
			old := snapshotPrefix + idx.turns[0].Turn + "/"
			refs = "delete " + old + "start\ndelete " + old + "end\n"
			idx.turns = idx.turns[1:]
		}
		idx.turns = append(idx.turns, snapshotTurn{Turn: turn})
		s = &idx.turns[len(idx.turns)-1]
	} else if s.Reason != "" {
		return nil
	}
	prefix := snapshotPrefix + turn + "/"
	switch {
	case reason != "":
		s.Reason = reason
	case phase == "start" && s.Start != "":
		s.Reason = "misaligned"
	case phase == "start":
		s.Start, s.Mark = tree, note.head
		s.Thread, s.Segment = note.thread, note.segment
		if note.head != nil {
			s.Base = note.head.Head
		}
		refs += "create " + prefix + "start " + tree + "\n"
	case s.Start == "", phase == "end" && s.Prev != "" && s.From == "":
		s.Reason = "incomplete"
	case phase == "resume" && (s.End != "" || s.Segment != note.previous || (s.Segment != "" && s.Thread != note.thread)):
		// 上一次重开或确认可能根本没写进 Git。不能让下一次成功的重开跳过那一段。
		s.Reason = "misaligned"
	case phase == "resume":
		if s.Segment != "" {
			s.Segment = note.segment
		}
		if s.Prev != "" && s.From == "" {
			s.From, s.Mark = tree, note.head
		}
	case s.Segment != "" && (s.Segment != note.segment || s.Thread != note.thread):
		s.Reason = "misaligned"
	case s.End != "":
		if s.End == tree {
			return nil
		}
		s.Reason = "misaligned"
	default:
		end := tree
		if s.Prev != "" {
			if end, err = r.joinTurn(ctx, top, s, tree); err != nil {
				return err
			}
		}
		if end == "" {
			s.Reason = "misaligned"
		} else if end != s.Start {
			out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", "--ignore-submodules=none", s.Start, end, "--")
			if err != nil {
				return err
			}
			if truncated || bytes.Count(out, []byte{0}) > maxSnapshotFiles {
				s.Reason = "too_many_files"
			}
		}
		if s.Reason == "" {
			s.End = end
			first := s.Prev == ""
			if s.Mark != nil && note.head != nil && (first || s.Noted) {
				rules := s.Mark.Rules
				if rules != note.head.Rules || (!first && rules != s.Rules) {
					rules = ""
				}
				if first {
					s.Started = s.Mark.At
				}
				s.Noted, s.Rules = true, rules
				s.Moved = s.Moved || headMoved(s.Mark, note.head)
				if !first && s.Tip != s.Mark.Head {
					s.Gap = true
				}
				if first && s.Moved {
					s.Log = &shipLog{Start: s.Mark.Size, End: note.head.Size, First: s.Mark.Tail, Last: note.head.Tail}
				} else {
					s.Log = nil
				}
				s.Saved = joinSaved(s.Saved, note.others.under(top))
				s.Mixed = s.Mixed || note.others.shared || len(s.Saved) > 0
			} else {
				s.Noted = false
			}
			refs += "verify " + prefix + "start " + s.Start + "\n"
			if first {
				refs += "create " + prefix + "end " + end + "\n"
			} else {
				refs += "update " + prefix + "end " + end + " " + s.Prev + "\n"
			}
			if note.head != nil {
				s.Tip = note.head.Head
				s.Thread, s.Ended = note.thread, note.head.At
			}
			s.Mark, s.Prev, s.From = nil, "", ""
		}
	}
	return r.writeSnapshotIndex(ctx, top, idx, refs)
}

// reopenSnapshot 在已经收尾的一轮又要动文件之前调用：先让原来的结尾作废，之后哪一步没做成、进程或环境在哪一刻没了，
// 这一轮都是「没拍完」，不会拿前一段当整轮。没收尾就中断的也从这里接着记，但中断期间是谁改的说不清。
func (r *Runtime) reopenSnapshot(ctx context.Context, top, turn string) error {
	idx, err := r.readSnapshotIndex(ctx, top)
	if err != nil {
		return err
	}
	s := idx.find(turn)
	switch {
	case s == nil || s.Reason != "":
		return nil
	case s.End != "":
		s.Prev, s.End = s.End, ""
	case s.Prev != "" && s.From == "": // 重开之后什么都没来得及做
		return nil
	default:
		s.Mixed, s.Saved = true, []string{"."}
	}
	return r.writeSnapshotIndex(ctx, top, idx, "")
}

// joinTurn 把又动起来的这一段（s.From 到 tree）接在前面几段的结尾 s.Prev 上，返回整轮的结尾。
// 两段之间的变化（主人改的、撤回掉的、别的轮次的）不进去；和它们落在同一处、分不开时返回空。
func (r *Runtime) joinTurn(ctx context.Context, top string, s *snapshotTurn, tree string) (string, error) {
	added, err := r.treeChanges(ctx, top, s.From, tree)
	if err != nil {
		return "", err
	}
	since, err := r.treeChanges(ctx, top, s.Start, s.From) // 从整轮开头到这一段开头
	if err != nil {
		return "", err
	}
	// 前面几段改过忽略规则：两段之间被它挡着、这一段才露出来的文件，撤回时按整轮开头的规则看不出来，会当成新建的删掉
	for p := range since {
		if !isIgnoreFile(p) {
			continue
		}
		step := undoStep{from: s.From}
		for p, c := range added {
			step.units = append(step.units, undoUnit{path: p, treeChange: c})
		}
		now, err := r.treeEntries(ctx, top, tree)
		if err != nil {
			return "", err
		}
		hidden, err := r.hiddenBefore(ctx, top, step, false, now, tree)
		if err != nil || len(hidden) > 0 {
			return "", err
		}
		break
	}
	if s.From == s.Prev {
		return tree, nil
	}
	between, err := r.treeChanges(ctx, top, s.Prev, s.From)
	if err != nil {
		return "", err
	}
	m := &undoMerger{r: r, top: top, seen: map[[3]string]string{}}
	changes := make([]undoChange, 0, len(added))
	for p, c := range added {
		gap, moved := between[p]
		if !moved {
			changes = append(changes, undoChange{Path: p, From: c.from, To: c.to})
			continue
		}
		to, ok, err := m.back(ctx, gap.from, c.from, c.to)
		if err != nil {
			return "", err
		}
		if ok { // 反过来把两段之间的改动加回去，要正好是这一段的结尾；否则这一段把那些改动抵消掉了，退不干净
			again, clean, err := m.back(ctx, to, gap.from, c.from)
			if err != nil {
				return "", err
			}
			ok = clean && again == c.to
		}
		if !ok {
			if _, differs := since[p]; differs {
				return "", nil
			}
			to = c.to // 已经退回这一轮开头的样子（撤回过），前面几段对它不算数了
		}
		if to != gap.from {
			changes = append(changes, undoChange{Path: p, From: gap.from, To: to})
		}
	}
	end, err := r.changeTree(ctx, top, s.Prev, changes)
	if err != nil {
		return "", err
	}
	// 文件与同名目录互换时，写一个会连带删掉另一个；清单以外的变化不是这一段的，也就接不上
	got, err := r.treeChanges(ctx, top, s.Prev, end)
	if err != nil || len(got) != len(changes) {
		return "", err
	}
	return end, nil
}

// joinSaved 合并两段里主人存过的路径，超出上限时同 turnOthers.under。
func joinSaved(a, b []string) []string {
	n := 0
	var out []string
	for _, p := range slices.Concat(a, b) {
		if slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
		if n += len(p); p == "." || len(out) > maxSavedPaths || n > maxSavedBytes {
			return []string{"."}
		}
	}
	return out
}

func (r *Runtime) segmentPath(thread, turn string) string {
	return filepath.Join(r.home, ".oryn", "threads", thread, "turn-segments", turn)
}

func (r *Runtime) currentSegment(s *snapshotTurn) bool {
	if !validSnapshotTurn(s.Thread) || !validSnapshotTurn(s.Segment) {
		return false
	}
	data, err := os.ReadFile(r.segmentPath(s.Thread, s.Turn))
	return err == nil && string(data) == s.Segment
}

func (r *Runtime) snapshotRange(ctx context.Context, top, turn string) (gitRange, string) {
	if top == "" || !validSnapshotTurn(turn) {
		return gitRange{}, "missing"
	}
	idx, err := r.readSnapshotIndex(ctx, top)
	if err != nil {
		return gitRange{}, snapshotError(ctx)
	}
	return r.checkedSnapshot(ctx, top, idx.find(turn))
}

func (r *Runtime) checkedSnapshot(ctx context.Context, top string, s *snapshotTurn) (gitRange, string) {
	switch {
	case s == nil:
		return gitRange{}, "missing"
	case s.Reason != "":
		return gitRange{}, s.Reason
	case s.End == "":
		return gitRange{}, "incomplete"
	case s.Segment != "" && !r.currentSegment(s):
		return gitRange{}, "misaligned"
	}
	// 不从孤立引用重组一轮。一次读取两端，确认它们都是直接指向记录中对应树的引用。
	prefix := snapshotPrefix + s.Turn + "/"
	out, truncated, err := r.gitOK(ctx, top, nil, 4096, "--no-replace-objects", "for-each-ref", "--sort=refname", "--format=%(refname) %(objecttype) %(objectname) %(symref)", prefix)
	if err != nil || truncated {
		return gitRange{}, snapshotError(ctx)
	}
	want := fmt.Sprintf("%send tree %s \n%sstart tree %s \n", prefix, s.End, prefix, s.Start)
	if string(out) != want {
		return gitRange{}, "misaligned"
	}
	return gitRange{from: s.Start, to: s.End}, ""
}
