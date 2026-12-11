package rooms

import (
	"bytes"
	"strings"
)

// maskCode 把 Markdown 代码里的内容换成空格，供点名解析使用：代码里的 `@所有人`、`@名字` 与裸全名不叫醒任何人。
// 认两种代码（与房间时间线的 Markdown 渲染一致）：
//   - 围栏代码块：行首至多 3 个空格后接 ≥3 个 ` 或 ~（` 围栏的信息串里不能有 `），到同字符、不短于开头的围栏行为止，
//     没有结束围栏时到正文末尾；引用块（`>`）里的围栏同样认，引用层数少于开头时围栏随之结束。围栏行本身也屏蔽。
//   - 行内代码：n 个 ` 开头，到下一串恰好 n 个 ` 为止，不跨空行；找不到结束串时这串 ` 按普通字符处理。
//
// 缩进代码块不认：列表里的续行同样是缩进，认错会吞掉真正的点名。
// 屏蔽逐字节换成空格、保留换行，长度与行结构不变；没有代码时原样返回。
func maskCode(text string) string {
	if !strings.ContainsAny(text, "`~") {
		return text
	}
	b := []byte(text)
	maskFences(b)
	maskInline(b)
	return string(b)
}

// maskFences 屏蔽 b 里的围栏代码块（含围栏行）。
func maskFences(b []byte) {
	var (
		inFence   bool
		fenceChar byte
		fenceLen  int
		fenceQ    int // 开头围栏所在的引用层数
	)
	for start := 0; start < len(b); {
		end := start
		for end < len(b) && b[end] != '\n' {
			end++
		}
		depth, content := quotePrefix(b, start, end)
		if inFence && depth < fenceQ {
			inFence = false
		}
		switch {
		case inFence:
			if c, n, rest := fenceRun(b, content, end); c == fenceChar && n >= fenceLen && blank(b[rest:end]) {
				inFence = false
			}
			blankOut(b[content:end])
		default:
			if c, n, rest := fenceRun(b, content, end); n >= 3 && (c == '~' || bytes.IndexByte(b[rest:end], '`') < 0) {
				inFence, fenceChar, fenceLen, fenceQ = true, c, n, depth
				blankOut(b[content:end])
			}
		}
		start = end + 1
	}
}

// quotePrefix 返回 b[start:end] 这一行的引用层数，以及去掉引用标记后正文的起点：每层是至多 3 个空格、`>` 与一个可选空格。
func quotePrefix(b []byte, start, end int) (depth, content int) {
	i := start
	for {
		j := skipSpaces(b, i, end, 3)
		if j >= end || b[j] != '>' {
			return depth, i
		}
		depth++
		i = j + 1
		if i < end && b[i] == ' ' {
			i++
		}
	}
}

// fenceRun 读 b[at:end] 开头的围栏：至多 3 个空格后一串相同的 ` 或 ~，返回字符、长度与这串之后的位置；不是围栏时长度为 0。
func fenceRun(b []byte, at, end int) (byte, int, int) {
	i := skipSpaces(b, at, end, 3)
	if i >= end || (b[i] != '`' && b[i] != '~') {
		return 0, 0, i
	}
	c, j := b[i], i
	for j < end && b[j] == c {
		j++
	}
	return c, j - i, j
}

// skipSpaces 从 i 起跳过至多 limit 个空格（不越过 end）。
func skipSpaces(b []byte, i, end, limit int) int {
	for n := 0; n < limit && i < end && b[i] == ' '; n++ {
		i++
	}
	return i
}

// maskInline 屏蔽 b 里的行内代码（含两端的反引号）。围栏代码块已先换成空格，里面不再有反引号。
func maskInline(b []byte) {
	for i := 0; i < len(b); {
		if b[i] != '`' {
			i++
			continue
		}
		n := runLen(b, i)
		closeAt := -1
		for j := i + n; j < len(b); {
			if b[j] == '\n' && blankLineAt(b, j+1) {
				break
			}
			if b[j] != '`' {
				j++
				continue
			}
			m := runLen(b, j)
			if m == n {
				closeAt = j
				break
			}
			j += m
		}
		if closeAt < 0 {
			i += n
			continue
		}
		blankOut(b[i : closeAt+n])
		i = closeAt + n
	}
}

// runLen 返回 b[i:] 开头那一串反引号的长度。
func runLen(b []byte, i int) int {
	j := i
	for j < len(b) && b[j] == '`' {
		j++
	}
	return j - i
}

// blankLineAt 报告从 i 开始的这一行是否只有空白（含正文末尾的空行）。
func blankLineAt(b []byte, i int) bool {
	end := i
	for end < len(b) && b[end] != '\n' {
		end++
	}
	return blank(b[i:end])
}

// blank 报告 s 是否只含空格与制表符（含空串）。
func blank(s []byte) bool {
	for _, c := range s {
		if c != ' ' && c != '\t' && c != '\r' {
			return false
		}
	}
	return true
}

// blankOut 把 s 里除换行外的字节都换成空格（多字节字符的每个字节各换一个空格，结果仍是合法 UTF-8）。
func blankOut(s []byte) {
	for i, c := range s {
		if c != '\n' {
			s[i] = ' '
		}
	}
}
