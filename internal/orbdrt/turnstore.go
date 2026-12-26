package orbdrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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
	// 不触发 post-index-change 等仓库钩子，也不向真实仓库写入 sharedindex。
	feed := func(stdin []byte, limit int, args ...string) (gitResult, error) {
		args = append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false"}, args...)
		return r.gitWithEnv(ctx, top, map[string]string{"GIT_INDEX_FILE": idx}, stdin, limit, args...)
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
	// 禁用重命名合并，-z 每个路径正好一个 NUL。先限额，避免把巨量未跟踪文件写成对象。
	status, err := run(maxGitOutput, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil || (!status.truncated && status.code != 0) {
		return "", snapshotError(ctx)
	}
	if status.truncated || bytes.Count(status.out, []byte{0}) > limit {
		return "", "too_many_files"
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
	Base string `json:"base,omitempty"`
	Tip  string `json:"tip,omitempty"`
	// Rules 是整轮没变过的树外忽略规则（见 outsideRules）；变过时为空。Started 是起拍的时刻（unix 纳秒）
	Rules   string   `json:"rules,omitempty"`
	Started int64    `json:"started,omitempty"`
	Saved   []string `json:"saved,omitempty"`
	Mixed   bool     `json:"mixed,omitempty"`
	// Resumed 表示收尾之后又动过手：End 之后的改动没有记下来，首尾两棵树说不全这一轮
	Resumed bool `json:"resumed,omitempty"`
}

type snapshotIndex struct {
	oid   string
	turns []snapshotTurn
}

func (idx snapshotIndex) find(turn string) *snapshotTurn {
	for i := range idx.turns {
		if idx.turns[i].Turn == turn {
			return &idx.turns[i]
		}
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
			(s.Start != "" && !commitHashRe.MatchString(s.Start)) || (s.End != "" && !commitHashRe.MatchString(s.End)) {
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
	if top == "" || !validSnapshotTurn(turn) || (phase != "start" && phase != "end") ||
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
		if note.head != nil {
			s.Base = note.head.Head
		}
		refs += "create " + prefix + "start " + tree + "\n"
	case s.Start == "":
		s.Reason = "incomplete"
	case s.End != "":
		if s.End == tree {
			return nil
		}
		s.Reason = "misaligned"
	default:
		if tree != s.Start {
			out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", "--ignore-submodules=none", s.Start, tree, "--")
			if err != nil {
				return err
			}
			if truncated || bytes.Count(out, []byte{0}) > maxSnapshotFiles {
				s.Reason = "too_many_files"
			}
		}
		if s.Reason == "" {
			s.End = tree
			if s.Mark != nil && note.head != nil {
				s.Noted, s.Moved, s.Started = true, headMoved(s.Mark, note.head), s.Mark.At
				if s.Mark.Rules == note.head.Rules {
					s.Rules = s.Mark.Rules
				}
				s.Saved = note.others.under(top)
				s.Mixed = note.others.shared || len(s.Saved) > 0
			}
			s.Mark = nil
			if note.head != nil {
				s.Tip = note.head.Head
			}
			refs += "verify " + prefix + "start " + s.Start + "\ncreate " + prefix + "end " + tree + "\n"
		}
	}
	return r.writeSnapshotIndex(ctx, top, idx, refs)
}

// markResumed 记下 turn 收尾之后又动过手；没有它的记录就不用记。
func (r *Runtime) markResumed(ctx context.Context, top, turn string) error {
	idx, err := r.readSnapshotIndex(ctx, top)
	if err != nil {
		return err
	}
	s := idx.find(turn)
	switch {
	case s == nil || s.Reason != "" || s.Resumed:
		return nil
	case s.End == "": // 上一个进程没来得及收尾，不会再有收拍
		s.Reason = "misaligned"
	default:
		s.Resumed = true
	}
	return r.writeSnapshotIndex(ctx, top, idx, "")
}

func (r *Runtime) snapshotRange(ctx context.Context, top, turn string) (gitRange, string) {
	if top == "" || !validSnapshotTurn(turn) {
		return gitRange{}, "missing"
	}
	idx, err := r.readSnapshotIndex(ctx, top)
	if err != nil {
		return gitRange{}, snapshotError(ctx)
	}
	s := idx.find(turn)
	switch {
	case s == nil:
		return gitRange{}, "missing"
	case s.Reason != "":
		return gitRange{}, s.Reason
	case s.End == "":
		return gitRange{}, "incomplete"
	}
	// 不从孤立引用重组一轮。一次读取两端，确认它们都是直接指向记录中对应树的引用。
	prefix := snapshotPrefix + turn + "/"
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
