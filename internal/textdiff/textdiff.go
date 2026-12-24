// Package textdiff 逐行对比两段文本。
package textdiff

import (
	"fmt"
	"strings"
)

const (
	// cellsMax 是逐行对比的格子上限（去掉相同的首尾之后，旧行数 × 新行数）；超出时把中间整段记为替换。
	cellsMax = 4 << 20
	// contextLines 是统一 diff 的上下文行数。
	contextLines = 3
)

// Lines 按换行拆开 s；末尾的换行不算多一行，空串没有行。
func Lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// Unified 是 old → cur 的统一 diff（只有分段，没有文件头）；没有改动时为空串。
func Unified(old, cur string) string {
	ops := diffOps(Lines(old), Lines(cur))
	var out strings.Builder
	// 分段：改动行前后各带 contextLines 行上下文，相距不超过 2*contextLines 的改动并成一段
	n := len(ops)
	for i := 0; i < n; {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(0, i-contextLines)
		end := i
		for j := i; j < n; j++ {
			if ops[j].kind != ' ' {
				end = j
				continue
			}
			if j-end > 2*contextLines {
				break
			}
		}
		stop := min(n, end+contextLines+1)
		hunk := ops[start:stop]
		oldStart, newStart := hunk[0].oldNo, hunk[0].newNo
		oldLen, newLen := 0, 0
		for _, o := range hunk {
			if o.kind != '+' {
				oldLen++
			}
			if o.kind != '-' {
				newLen++
			}
		}
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", hunkRange(oldStart, oldLen), hunkRange(newStart, newLen))
		for _, o := range hunk {
			out.WriteByte(o.kind)
			out.WriteString(o.text)
			out.WriteByte('\n')
		}
		i = stop
	}
	return out.String()
}

func hunkRange(start, n int) string {
	if n == 0 {
		return fmt.Sprintf("%d,0", start-1)
	}
	if n == 1 {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// diffOp 是对比结果的一行：kind 为 ' '（相同）、'-'（删）、'+'（增）；oldNo / newNo 是该行在旧 / 新文件里的行号
// （从 1 起；删行的 newNo、增行的 oldNo 是插入位置之后那一行的行号）。
type diffOp struct {
	kind         byte
	text         string
	oldNo, newNo int
}

// diffOps 按最长公共子序列逐行对比 a 与 b：先去掉相同的首尾，中间段格子数超过 cellsMax 时整段记为替换。
func diffOps(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	ops := make([]diffOp, 0, len(a)+len(b))
	oi, ni := 1, 1
	emit := func(kind byte, text string) {
		ops = append(ops, diffOp{kind: kind, text: text, oldNo: oi, newNo: ni})
		if kind != '+' {
			oi++
		}
		if kind != '-' {
			ni++
		}
	}
	for _, l := range a[:pre] {
		emit(' ', l)
	}
	if len(ma)*len(mb) > cellsMax {
		for _, l := range ma {
			emit('-', l)
		}
		for _, l := range mb {
			emit('+', l)
		}
	} else {
		// lcs[i][j] 是 ma[i:] 与 mb[j:] 的最长公共子序列长度
		w := len(mb) + 1
		lcs := make([]int32, (len(ma)+1)*w)
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				} else {
					lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(ma) || j < len(mb) {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				emit(' ', ma[i])
				i++
				j++
			case i < len(ma) && (j == len(mb) || lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
				emit('-', ma[i])
				i++
			default:
				emit('+', mb[j])
				j++
			}
		}
	}
	for _, l := range a[len(a)-suf:] {
		emit(' ', l)
	}
	return ops
}
