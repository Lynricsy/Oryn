package textdiff

import "slices"

// Part 是三方合并结果里的一段：Change 为假时两边一致，或只有 cur 改过，取 Cur；为真时 mine 改过，要在 Cur 与 Mine 之间选。
type Part struct {
	Cur, Mine []string
	Change    bool
	// Conflict 表示 cur 也改过同一处。
	Conflict bool
}

// edit 是一处改动：base 的 [from, to) 换成 lines。
type edit struct {
	from, to int
	lines    []string
}

func edits(base, next []string) []edit {
	var out []edit
	at, open := 0, false
	for _, o := range diffOps(base, next) {
		if o.kind == ' ' {
			at, open = at+1, false
			continue
		}
		if !open {
			out, open = append(out, edit{from: at, to: at}), true
		}
		e := &out[len(out)-1]
		if o.kind == '-' {
			at++
			e.to = at
		} else {
			e.lines = append(e.lines, o.text)
		}
	}
	return out
}

// side 是 [from, to) 这段 base 在一边的样子；es 是这一边落在其中的改动。
func side(base []string, from, to int, es []edit) []string {
	var out []string
	for _, e := range es {
		out = append(append(out, base[from:e.from]...), e.lines...)
		from = e.to
	}
	return append(out, base[from:to]...)
}

// Merge3 以 base 为共同祖先，把 mine 的改动放到 cur 上。两边改动重叠或紧挨着时算同一处。
func Merge3(base, cur, mine []string) []Part {
	ce, me := edits(base, cur), edits(base, mine)
	var out []Part
	same := func(lines []string) {
		if len(lines) == 0 {
			return
		}
		if n := len(out); n > 0 && !out[n-1].Change {
			out[n-1].Cur = append(out[n-1].Cur, lines...)
			return
		}
		out = append(out, Part{Cur: slices.Clone(lines)})
	}
	at := 0
	for len(ce) > 0 || len(me) > 0 {
		from := len(base)
		if len(ce) > 0 {
			from = ce[0].from
		}
		if len(me) > 0 {
			from = min(from, me[0].from)
		}
		to, ci, mi := from, 0, 0
		for {
			switch {
			case ci < len(ce) && ce[ci].from <= to:
				to = max(to, ce[ci].to)
				ci++
				continue
			case mi < len(me) && me[mi].from <= to:
				to = max(to, me[mi].to)
				mi++
				continue
			}
			break
		}
		same(base[at:from])
		c, m := side(base, from, to, ce[:ci]), side(base, from, to, me[:mi])
		if mi == 0 || slices.Equal(c, m) {
			same(c)
		} else {
			out = append(out, Part{Cur: c, Mine: m, Change: true, Conflict: ci > 0})
		}
		at, ce, me = to, ce[ci:], me[mi:]
	}
	same(base[at:])
	return out
}
