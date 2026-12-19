package glyph

import (
	_ "embed"
	"regexp"
	"strconv"
	"strings"
)

// nerdCatalog 是 Nerd Fonts 3.4.0 的字形名目录（官方 glyphnames.json，MIT），每行 `<class>-<name> <十六进制码点>`。
// 与 oryn-core `packages/coding-agent/src/utils/nerd-font-glyphs.txt` 同一份，更新时一起换。
//
//go:embed nerd-font-glyphs.txt
var nerdCatalog string

// nerdClassOrder 是名字写错类时依次查找的类（与 Core 的 CLASS_ORDER 相同）。
var nerdClassOrder = []string{"md", "cod", "oct", "dev", "fa", "seti"}

// nerdNameRe 是目录名字允许的字符；超出的可能跨行误配。
var nerdNameRe = regexp.MustCompile(`^[a-z0-9_-]+$`)

// NerdByName 把 Nerd Fonts 类名（`nf-md-flask` 或 `md-flask`）解析成它的字形与规范名（`nf-md-flask`），
// 规则与 Core 的 nerdFontGlyph 相同：先精确查，查不到按词取最接近的一个（模型凭记忆写名字，常写错类或词序）。
// 认不出时 ok = false。
func NerdByName(name string) (icon, canonical string, ok bool) {
	key, hex, ok := nerdFind(name)
	if !ok {
		return "", "", false
	}
	cp, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return "", "", false
	}
	return string(rune(cp)), "nf-" + key, true
}

func nerdFind(name string) (key, hex string, ok bool) {
	written := strings.TrimPrefix(strings.TrimSpace(name), "nf-")
	if !nerdNameRe.MatchString(written) {
		return "", "", false
	}
	named, glyph := "", written
	if dash := strings.IndexByte(written, '-'); dash != -1 {
		named, glyph = written[:dash], written[dash+1:]
	}
	glyph = strings.ReplaceAll(glyph, "-", "_")
	if hex, ok := nerdExact(named + "-" + glyph); ok {
		return named + "-" + glyph, hex, true
	}
	return nerdClosest(named, glyph)
}

// nerdExact 查 `<key> <hex>` 一行。
func nerdExact(key string) (string, bool) {
	at := strings.Index(nerdCatalog, "\n"+key+" ")
	if at == -1 {
		return "", false
	}
	rest := nerdCatalog[at+len(key)+2:]
	if nl := strings.IndexByte(rest, '\n'); nl != -1 {
		rest = rest[:nl]
	}
	return rest, true
}

// nerdClosest 是目录里与 glyph 最接近的一项（规则同 Core 的 closest）：候选的词须包含名字的全部词，或全部落在名字的词里且
// 至少占名字的一半；共有词多者胜，其次新增词少，其次类与 named 相同，其次按 nerdClassOrder，最后按目录顺序。
func nerdClosest(named, glyph string) (key, hex string, ok bool) {
	words := map[string]bool{}
	for w := range strings.SplitSeq(glyph, "_") {
		if w != "" {
			words[w] = true
		}
	}
	if len(words) == 0 {
		return "", "", false
	}
	classRank := func(cls string) int {
		if cls == named {
			return 0
		}
		for i, c := range nerdClassOrder {
			if c == cls {
				return i + 1
			}
		}
		return len(nerdClassOrder) + 1
	}
	type best struct {
		key, hex            string
		shared, added, rank int
	}
	var b *best
	for line := range strings.SplitSeq(nerdCatalog, "\n") {
		dash := strings.IndexByte(line, '-')
		if strings.HasPrefix(line, "#") || dash == -1 {
			continue
		}
		space := strings.IndexByte(line[dash:], ' ')
		if space == -1 {
			continue
		}
		space += dash
		candidate := map[string]bool{}
		for w := range strings.SplitSeq(line[dash+1:space], "_") {
			candidate[w] = true
		}
		shared := 0
		for w := range candidate {
			if words[w] {
				shared++
			}
		}
		if shared*2 < len(words) || (shared != len(words) && shared != len(candidate)) {
			continue
		}
		added := len(candidate) - shared
		rank := classRank(line[:dash])
		if b == nil || shared > b.shared || (shared == b.shared && (added < b.added || (added == b.added && rank < b.rank))) {
			b = &best{key: line[:space], hex: line[space+1:], shared: shared, added: added, rank: rank}
		}
	}
	if b == nil {
		return "", "", false
	}
	return b.key, b.hex, true
}
