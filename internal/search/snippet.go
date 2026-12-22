package search

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 片段的取景：命中前留 snippetLead 个字符，整段至多 snippetMax 个字符（按 rune 计，空白折叠之后）。
const (
	snippetLead = 32
	snippetMax  = 160
)

// foldRune 把一个字符折叠成比较用的形式：小写，并去掉变音符（é → e）。与 trigram 分词器的
// `case_sensitive 0 remove_diacritics 1` 同一口径，且一个字符恰好折叠成一个字符，下标不必另做映射。
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	if d := norm.NFD.String(string(r)); d != "" {
		base, _ := utf8.DecodeRuneInString(d)
		r = base
	}
	return unicode.ToLower(r)
}

func foldRunes(rs []rune) []rune {
	out := make([]rune, len(rs))
	for i, r := range rs {
		out[i] = foldRune(r)
	}
	return out
}

// span 是 rune 下标上的 [start, end)。
type span struct{ start, end int }

// firstMatch 返回 hay 里任一词最早出现的 rune 下标，没有命中返回 -1。hay 与 terms 都已折叠。
// 每个词只找到第一次出现就停，后面的词只在当前最早位置之前找：整体与正文长度成线性，不收集全文的命中位置。
func firstMatch(hay []rune, terms [][]rune) int {
	best := -1
	for _, term := range terms {
		if len(term) == 0 {
			continue
		}
		limit := len(hay) - len(term)
		if best >= 0 {
			limit = min(limit, best-1)
		}
		for i := 0; i <= limit; i++ {
			if hay[i] == term[0] && runesEqual(hay[i:i+len(term)], term) {
				best = i
				break
			}
		}
	}
	return best
}

// matchSpans 返回 hay 里各词全部出现位置合并后的区间（升序、互不重叠）。hay 与 terms 都已折叠。
// 只用于已截好的片段（至多 snippetMax 个字符），不要对整篇正文调用。
func matchSpans(hay []rune, terms [][]rune) []span {
	var out []span
	for _, term := range terms {
		if len(term) == 0 {
			continue
		}
		for i := 0; i+len(term) <= len(hay); i++ {
			if hay[i] == term[0] && runesEqual(hay[i:i+len(term)], term) {
				out = append(out, span{i, i + len(term)})
			}
		}
	}
	if len(out) < 2 {
		return out
	}
	// 按起点排序后合并相交 / 相邻的区间；单字词在片段里可有上千个命中，不用插入排序
	slices.SortFunc(out, func(a, b span) int {
		if c := cmp.Compare(a.start, b.start); c != 0 {
			return c
		}
		return cmp.Compare(a.end, b.end)
	})
	merged := out[:1]
	for _, s := range out[1:] {
		last := &merged[len(merged)-1]
		if s.start <= last.end {
			last.end = max(last.end, s.end)
			continue
		}
		merged = append(merged, s)
	}
	return merged
}

func runesEqual(a, b []rune) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// buildSnippet 从正文里截出第一个命中附近的一段：空白（含换行）折叠成单个空格，两端被截断时补 `…`；
// highlights 是片段里全部命中的区间，按 UTF-16 码元计（浏览器字符串的下标）。正文里找不到命中时取开头一段、不带高亮。
// 正文只做线性的折叠与首个命中定位，高亮只在截出的片段里算：长正文里的密集命中不会放大成全文排序。
func buildSnippet(body string, terms [][]rune) (string, []apigen.TextRange) {
	// 先折叠空白：片段与高亮都在折叠后的文本上计算
	src := []rune(collapseSpace(body))
	snippet := cutSnippet(src, max(0, firstMatch(foldRunes(src), terms)))
	sr := []rune(snippet)
	spans := matchSpans(foldRunes(sr), terms)
	ranges := make([]apigen.TextRange, 0, len(spans))
	for _, s := range spans {
		ranges = append(ranges, apigen.TextRange{Start: utf16Len(sr[:s.start]), End: utf16Len(sr[:s.end])})
	}
	return snippet, ranges
}

// cutSnippet 截出 src（已折叠空白）里 first 附近的一段，两端被截断时补 `…`。
func cutSnippet(src []rune, first int) string {
	start := max(0, first-snippetLead)
	end := min(len(src), start+snippetMax)
	// 命中靠近末尾时往前多取，尽量凑满长度
	start = max(0, min(start, end-snippetMax))
	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	b.WriteString(strings.TrimSpace(string(src[start:end])))
	if end < len(src) {
		b.WriteString("…")
	}
	return b.String()
}

// collapseSpace 把连续空白（含换行、制表）折叠成一个空格，并去掉首尾空白。
func collapseSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func utf16Len(rs []rune) int {
	n := 0
	for _, r := range rs {
		n += utf16.RuneLen(r)
	}
	return n
}
