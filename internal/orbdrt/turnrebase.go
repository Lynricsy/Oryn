package orbdrt

import (
	"context"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/gitdiff"
)

// 只留两次拍摄在 HEAD 日志里的位置。读交付结果时再查提交关系，不拖慢每一轮的收拍。
type shipLog struct {
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	First string `json:"first"`
	Last  string `json:"last"`
}

// rebasedFiles 只承认「本轮线性提交 → 换到新基线 → 逐个重放 → 结束」。不把变基目标本身算进去。
func (r *Runtime) rebasedFiles(ctx context.Context, top string, s *snapshotTurn) []string {
	if s.Log == nil || !commitHashRe.MatchString(s.Base) || !commitHashRe.MatchString(s.Tip) {
		return nil
	}
	out, cut, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-path", "logs/HEAD")
	if err != nil || cut {
		return nil
	}
	from := headMark{Head: s.Base, Size: s.Log.Start, Tail: s.Log.First}
	to := headMark{Head: s.Tip, Size: s.Log.End, Tail: s.Log.Last, log: strings.TrimSuffix(string(out), "\n")}
	base, action, target := s.Base, "", ""
	var local, replay []string
	files := map[string]bool{}
	// 先推了一部分、别人又推、再变基时，已在目标上的那一段单独算。两段改同一路径则无法直接取并集。
	add := func(from, to string) bool {
		names, err := r.treeNames(ctx, top, from+"^{tree}", to+"^{tree}")
		if err != nil {
			return false
		}
		for name := range names {
			if files[name] {
				return false
			}
			files[name] = true
		}
		return true
	}
	count, verified := 0, 0
	ok := walkHead(&from, &to, func(old, next, why string) bool {
		if action == "" {
			if old == next {
				return true
			}
			if why == "commit" || strings.HasPrefix(why, "commit:") {
				local = append(local, next)
				return true
			}
			prefix, _, start := strings.Cut(why, " (start): checkout ")
			if !start || (prefix != "rebase" && prefix != "pull --rebase" && !strings.HasPrefix(prefix, "pull --rebase ")) || len(local) == 0 || count >= 8 {
				return false
			}
			action, target = prefix, next
			return true
		}
		if strings.HasPrefix(why, action+" (pick):") || strings.HasPrefix(why, action+" (continue):") {
			replay = append(replay, next)
			return true
		}
		if old != next || !strings.HasPrefix(why, action+" (finish): returning to ") || len(replay) == 0 || len(replay) > len(local) {
			return false
		}
		before, ok := r.linearShip(ctx, top, base, local)
		if !ok {
			return false
		}
		after, ok := r.linearShip(ctx, top, target, replay)
		if !ok {
			return false
		}
		shared := len(local) - len(replay)
		if !slices.Equal(before[shared:], after) {
			return false
		}
		// 少掉的只能是目标里已有的前缀，不能靠相同的标题认作已推。
		fork := base
		if shared > 0 {
			fork = local[shared-1]
		}
		mb, cut, err := r.gitOK(ctx, top, nil, 256, "--no-replace-objects", "merge-base", "--all", local[len(local)-1], target)
		if err != nil || cut || strings.TrimSpace(string(mb)) != fork || (shared > 0 && !add(base, fork)) {
			return false
		}
		count++
		verified = len(replay)
		base, local, action, replay = target, replay, "", nil
		return true
	})
	if !ok || action != "" || count == 0 {
		return nil
	}
	if len(local) > verified {
		if _, ok := r.linearShip(ctx, top, local[verified-1], local[verified:]); !ok {
			return nil
		}
	}
	if !add(base, s.Tip) {
		return nil
	}
	return sortedNames(files)
}

// linearShip 验证每个 HEAD 落点确实是上一个的单亲子提交。作者、时间和标题只用来排除不一致，不能用来挑提交。
func (r *Runtime) linearShip(ctx context.Context, top, base string, commits []string) ([]string, bool) {
	out, cut, err := r.gitOK(ctx, top, nil, maxGitOutput, "--no-replace-objects", "log", "--first-parent", "--reverse", "-z", "--format=%H%x00%P%x00%ae %at %s", base+".."+commits[len(commits)-1], "--")
	if err != nil || cut {
		return nil, false
	}
	lines := gitdiff.NULFields(out)
	if len(lines) != len(commits)*3 {
		return nil, false
	}
	for i, hash := range commits {
		if lines[3*i] != hash || lines[3*i+1] != base {
			return nil, false
		}
		lines[i], base = lines[3*i+2], hash
	}
	return lines[:len(commits)], true
}
