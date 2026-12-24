// Package redact 遮掉文本里的凭据：按格式（常见令牌、私钥、带密码的 URL）与按值（已知密钥的明文）。
//
// 调用顺序固定：取原文 → 脱敏 → 截断 / 分页 / 选行 → 不可信包裹。先截断再脱敏会把凭据切成两半，两半都认不出来。
package redact

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// minAnywhere 是按值脱敏时在任意位置匹配的最短长度（字符）；更短的值只在独立成词时匹配，免得误伤普通文本。
	minAnywhere = 8
	// minValue 是参与按值脱敏的最短长度：再短的值几乎必然误伤，不参与。
	minValue = 4
	// minLine 是多行值里单独参与匹配的行的最短长度（工具输出可能只含其中几行）；minLineDistinct 是这种行至少要有的不同
	// 字符数，排除分隔线。更短的行只在前后各行都对得上时（见 matchLines）才算命中。
	minLine         = 20
	minLineDistinct = 8
	// formatLabel 是只按格式命中、不知道是哪个密钥时的标签。
	formatLabel = "credential"
)

// format 是一种凭据格式：lits 是它的开头，re 从开头处锚定匹配，第 1 个捕获组是凭据本身。先找开头再在那里试正则，
// 长文本里不必逐字节跑正则。
type format struct {
	re   *regexp.Regexp
	lits []string
	// before 报告 s[at:] 的开头之前是否允许出现这种凭据。
	before func(s string, at int) bool
}

// find 返回全部命中的凭据位置 [from, to)，按位置升序、互不重叠。
func (f format) find(s string) [][2]int {
	var out [][2]int
	for _, l := range f.lits {
		for i := 0; ; {
			j := strings.Index(s[i:], l)
			if j < 0 {
				break
			}
			at := i + j
			i = at + len(l)
			if !f.before(s, at) {
				continue
			}
			if m := f.re.FindStringSubmatchIndex(s[at:]); m != nil {
				out = append(out, [2]int{at + m[2], at + m[3]})
				i = max(i, at+m[1])
			}
		}
	}
	if len(f.lits) > 1 {
		slices.SortFunc(out, func(a, b [2]int) int { return a[0] - b[0] })
	}
	return out
}

func pattern(expr string, lits ...string) format {
	return format{regexp.MustCompile(`^(` + expr + `)`), lits, wordStart}
}

// wordStart 除词边界外还认下划线（`my_ghp_…`）与 JSON 转义的换行与制表（`\n`、`\r`、`\t`）：文本里可能嵌着未解码的 JSON 字符串，这时转义
// 字母与凭据之间没有词边界。
func wordStart(s string, at int) bool {
	return at == 0 || !isWord(s[at-1]) || s[at-1] == '_' || escapedSpace(s[:at])
}

// afterScheme 报告 at 之前是 URL 的协议名（2 到 16 个字符，以字母开头）。
func afterScheme(s string, at int) bool {
	for n := 1; n <= 16 && at-n >= 0; n++ {
		c := s[at-n]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if letter && n >= 2 {
			return true
		}
		if !letter && (c < '0' || c > '9') && c != '+' && c != '.' && c != '-' {
			return false
		}
	}
	return false
}

// patterns 是 10 种疑似密钥（与 RokBot 迁移的口径一致）：私钥块、OpenAI / xAI 风格、Anthropic、apikey_、GitHub、
// Slack、AWS Access Key、Google API Key、JWT、Bearer 令牌。
var patterns = []format{
	{regexp.MustCompile(`^(-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$))`), []string{"-----BEGIN "},
		func(string, int) bool { return true }},
	pattern(`(?:sk|xai|rk|pk)-[A-Za-z0-9_-]{20,}\b`, "sk-", "xai-", "rk-", "pk-"),
	pattern(`sk-ant-[A-Za-z0-9_-]{20,}\b`, "sk-ant-"),
	pattern(`apikey_[a-f0-9_]{40,}\b`, "apikey_"),
	pattern(`gh[pousr]_[A-Za-z0-9]{20,}\b`, "ghp_", "gho_", "ghu_", "ghs_", "ghr_"),
	pattern(`xox[abprs]-[A-Za-z0-9-]{10,}\b`, "xox"),
	pattern(`AKIA[0-9A-Z]{16}\b`, "AKIA"),
	pattern(`AIza[0-9A-Za-z_-]{35}\b`, "AIza"),
	pattern(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`, "eyJ"),
	pattern(`(?i:bearer)\s+[A-Za-z0-9._~+/-]{20,}=*`, "Bearer", "bearer", "BEARER"),
}

// threadPatterns 是读线程内容时追加的格式（分享前扫描也认这几种）：GitHub 细粒度令牌、Oryn 自己的令牌、URL 里的密码。
var threadPatterns = []format{
	pattern(`github_pat_[A-Za-z0-9_]{22,}`, "github_pat_"),
	pattern(`(?:opv|oot|odt|ost|ows|owt)_[A-Za-z0-9_-]{43}`, "opv_", "oot_", "odt_", "ost_", "ows_", "owt_"),
	{regexp.MustCompile(`^://[^/\s:@"]*:([^/\s:@"]{4,})@`), []string{"://"}, afterScheme},
}

// Secrets 把疑似密钥（只按格式）替换成 placeholder，返回替换后的文本与替换处数。
func Secrets(s, placeholder string) (string, int) {
	n := 0
	for _, p := range patterns {
		ms := p.find(s)
		if len(ms) == 0 {
			continue
		}
		var b strings.Builder
		last := 0
		for _, m := range ms {
			b.WriteString(s[last:m[0]])
			b.WriteString(placeholder)
			last = m[1]
		}
		b.WriteString(s[last:])
		s = b.String()
		n += len(ms)
	}
	return s, n
}

// Value 是一个已知密钥：ID 写进占位符，Secret 是明文。用 fmt 打印时不出现明文。
type Value struct {
	ID     string
	Secret string
}

func (v Value) String() string   { return "redact.Value(" + v.ID + ")" }
func (v Value) GoString() string { return v.String() }

type needle struct {
	id, text string
	// word 为真时只在独立成词处匹配（两侧不是 ASCII 字母、数字或下划线）。
	word bool
	// base 为真表示这是值的原文（不是它的某种编码）。
	base bool
	// rest 非空时 text 是多行值的首行，rest 是其余各行（去掉首尾空白），须依次接在后面。
	rest []string
}

// Redactor 按格式与按值脱敏。nil 的 Redactor 原样返回文本（不需要脱敏的调用方）。
type Redactor struct {
	needles []needle
	// multi 是多行值的各行（去掉首尾空白），Diff 用它认出被 hunk 边界切断的值。
	multi []multiline
	// index 一趟匹配全部长值与旧值的指纹；needles 里只剩短值与逐行匹配的多行值要各自查找。
	index *index
	// wide 是含空白或非 ASCII 字符的值，hold 是这类旧值的最大长度：流式输出时要多扣住一段（见 Stream）。
	wide []string
	hold int
	// label 与 keep 见 With。
	label string
	keep  func(id, text string) bool
}

type multiline struct {
	id    string
	lines []string
}

// New 建一个 Redactor。每个值除原文外还匹配它的 JSON 转义、百分号编码（各种等价写法由 Text 解码后匹配）与 base64 形态，
// 多行值另按行匹配：整段（各行可以带行号、换了缩进或换行符），以及够长的单独一行。
func New(vals []Value) *Redactor {
	r := &Redactor{index: newIndex(nil)}
	seen := map[string]bool{}
	add := func(id, text string, word, base bool) {
		if !seen[text] {
			seen[text] = true
			r.needles = append(r.needles, needle{id: id, text: text, word: word, base: base})
			if wide(text) {
				r.wide = append(r.wide, text)
			}
		}
	}
	for _, v := range vals {
		s := strings.TrimSpace(v.Secret)
		n := utf8.RuneCountInString(s)
		if n < minValue {
			continue
		}
		word := n < minAnywhere
		for _, form := range []string{s, jsonEscape(s), url.QueryEscape(s), url.PathEscape(s)} {
			add(v.ID, form, word, form == s)
		}
		// 查询串里空格写成 +，其余字符的百分号编码由 Text 解掉
		add(v.ID, strings.ReplaceAll(s, " ", "+"), word, false)
		if !word {
			for _, form := range base64Forms(s) {
				add(v.ID, form, false, false)
			}
		}
		if strings.Contains(s, "\n") {
			lines := strings.Split(s, "\n")
			for i, line := range lines {
				lines[i] = strings.TrimSpace(line)
				if standaloneLine(lines[i]) {
					add(v.ID, lines[i], false, true)
				}
			}
			r.needles = append(r.needles, needle{id: v.ID, text: lines[0], rest: lines[1:]})
			r.multi = append(r.multi, multiline{v.ID, lines})
		}
	}
	r.fill()
	return r
}

// standaloneLine 报告多行值里的一行是否足够特别，单独出现也当作密钥：够长、不是分隔线，也不是 PEM 的首尾行（每个同类
// 密钥都一样）。
func standaloneLine(line string) bool {
	if utf8.RuneCountInString(line) < minLine || strings.HasPrefix(line, "-----BEGIN ") || strings.HasPrefix(line, "-----END ") {
		return false
	}
	distinct := map[rune]struct{}{}
	for _, c := range line {
		distinct[c] = struct{}{}
	}
	return len(distinct) >= minLineDistinct
}

// matchLines 报告 rest 各行是否从 s[at:] 起依次出现，每行前面可以有缩进、标记与行号；返回最后一行的结束位置。
func matchLines(s string, at int, rest []string) (int, bool) {
	for _, line := range rest {
		t := strings.TrimPrefix(strings.TrimLeft(s[at:], " \t"), "\r")
		if !strings.HasPrefix(t, "\n") {
			return 0, false
		}
		t, ok := trimLinePrefix(t[1:], line)
		if !ok {
			return 0, false
		}
		at = len(s) - len(t) + len(line)
	}
	return at, true
}

// trimLinePrefix 去掉行首由工具加上的前缀，直到剩下的文本以 line 开头：依次是缩进、一个标记（grep 的 `*`、diff 的 `+` 与
// `-`）、行号、一个分隔符（`12:`、`12|`、`12\t`、`12→` 等），各部分都可以没有。每去掉一部分就比对一次，因为 line 自己也可能以
// 这些字符开头。
func trimLinePrefix(s, line string) (string, bool) {
	match := func() bool {
		s = strings.TrimLeft(s, " \t")
		if line == "" {
			return strings.HasPrefix(strings.TrimPrefix(s, "\r"), "\n")
		}
		return strings.HasPrefix(s, line)
	}
	if match() {
		return s, true
	}
	if s != "" && strings.IndexByte("*+-", s[0]) >= 0 {
		if s = s[1:]; match() {
			return s, true
		}
	}
	t := strings.TrimLeft(s, "0123456789")
	if len(t) == len(s) {
		return s, false
	}
	if s = t; match() {
		return s, true
	}
	for _, sep := range []string{":", "|", "→", "│", "-", "."} {
		if u, ok := strings.CutPrefix(s, sep); ok {
			s = u
			return s, match()
		}
	}
	return s, false
}

// jsonEscape 是 s 作为 JSON 字符串内容的形态（不转义 HTML 字符，同 JS 的 JSON.stringify）。
func jsonEscape(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return string(b[1 : len(b)-1])
}

type span struct {
	from, to int
	id       string
}

// view 是原文解掉一层转义后的文本；marks 是每处转义之后的位置对应，两个 mark 之间逐字节相同。
type view struct {
	text  string
	marks []mark
}

type mark struct{ at, raw int }

// raw 返回 v.text 的位置 at 在原文里的位置。
func (v view) raw(at int) int {
	i, ok := slices.BinarySearchFunc(v.marks, at, func(m mark, at int) int { return m.at - at })
	if !ok {
		i--
	}
	if i < 0 {
		return at
	}
	return v.marks[i].raw + at - v.marks[i].at
}

// decode 用 unescape 解开 s 里以 lead 开头的转义；没有能解的转义时 ok 为假。unescape 返回转义代表的文本与它的长度，
// 长度为 0 表示不是转义，照原样保留。
func decode(s string, lead byte, unescape func(s string) (string, int)) (v view, ok bool) {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], lead)
		if j < 0 {
			break
		}
		i += j
		text, n := unescape(s[i:])
		if n == 0 {
			i++
			continue
		}
		b.WriteString(s[last:i])
		b.WriteString(text)
		i += n
		last = i
		v.marks = append(v.marks, mark{b.Len(), i})
	}
	if len(v.marks) == 0 {
		return view{}, false
	}
	b.WriteString(s[last:])
	v.text = b.String()
	return v, true
}

// unescapeJSON 解开 s 开头的一个 JSON 转义（含 `\/` 与代理对）。
func unescapeJSON(s string) (string, int) {
	if len(s) < 2 {
		return "", 0
	}
	if i := strings.IndexByte(`"\/bfnrt`, s[1]); i >= 0 {
		return "\"\\/\b\f\n\r\t"[i : i+1], 2
	}
	r, ok := unicodeEscape(s)
	if !ok {
		return "", 0
	}
	if utf16.IsSurrogate(r) {
		if low, ok := unicodeEscape(s[6:]); ok {
			if pair := utf16.DecodeRune(r, low); pair != utf8.RuneError {
				return string(pair), 12
			}
		}
	}
	return string(r), 6
}

// unicodeEscape 解析 s 开头的 `\uXXXX`。
func unicodeEscape(s string) (rune, bool) {
	if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
		return 0, false
	}
	n, err := strconv.ParseUint(s[2:6], 16, 16)
	return rune(n), err == nil
}

// unescapePercent 解开 s 开头的 `%XX`（大小写都认）。
func unescapePercent(s string) (string, int) {
	if len(s) < 3 {
		return "", 0
	}
	n, err := strconv.ParseUint(s[1:3], 16, 8)
	if err != nil {
		return "", 0
	}
	return string([]byte{byte(n)}), 3
}

// find 在 v 里找各个密钥，把命中位置换算到原文后追加到 spans。
func (r *Redactor) find(v view, spans []span) []span {
	s := v.text
	spans = r.lookup(v, spans)
	for _, n := range r.needles {
		if !n.word && n.rest == nil {
			continue
		}
		for i := 0; i < len(s); {
			j := strings.Index(s[i:], n.text)
			if j < 0 {
				break
			}
			from, to := i+j, i+j+len(n.text)
			if n.word && (from > 0 && isWord(s[from-1]) && !escapedSpace(s[:from]) || to < len(s) && isWord(s[to])) {
				i = from + 1
				continue
			}
			if n.rest != nil {
				end, ok := matchLines(s, to, n.rest)
				if !ok {
					i = to
					continue
				}
				to = end
			}
			spans = append(spans, span{v.raw(from), v.raw(to), n.id})
			i = to
		}
	}
	return spans
}

// Text 返回脱敏后的文本：命中已知密钥写成 [REDACTED:<id>]，只按格式命中写成 [REDACTED:credential]。已知密钥在原文、解掉
// 一层 JSON 转义与解掉一层百分号编码的文本里各找一遍；所有命中都换算到原文上，重叠的合并成一处，所以一个值是另一个凭据
// 的一部分时不会留下剩余片段。
func (r *Redactor) Text(s string) string {
	if r == nil || s == "" {
		return s
	}
	return r.mask(s, merge(r.spans(s)), false)
}

// Lines 同 Text，但行数不变：跨行的命中在每一行各留一个占位符，脱敏之后再按行号选行不会错位。
func (r *Redactor) Lines(s string) string {
	if r == nil || s == "" {
		return s
	}
	return r.mask(s, merge(r.spans(s)), true)
}

// spans 找出 s 里的全部命中（未排序，可能重叠）。
func (r *Redactor) spans(s string) []span {
	var spans []span
	if len(r.needles) > 0 || len(r.index.prints) > 0 {
		spans = r.find(view{text: s}, spans)
		if v, ok := decode(s, '\\', unescapeJSON); ok {
			spans = r.find(v, spans)
		}
		if v, ok := decode(s, '%', unescapePercent); ok {
			spans = r.find(v, spans)
		}
	}
	for _, fs := range [][]format{patterns, threadPatterns} {
		for _, f := range fs {
			for _, m := range f.find(s) {
				spans = append(spans, span{from: m[0], to: m[1]})
			}
		}
	}
	if r.keep != nil {
		spans = slices.DeleteFunc(spans, func(sp span) bool { return r.keep(sp.id, s[sp.from:sp.to]) })
	}
	return spans
}

// merge 按位置排序并合并重叠的命中，没有 id 的写成 formatLabel。
func merge(spans []span) []span {
	slices.SortStableFunc(spans, func(a, b span) int { return a.from - b.from })
	out := spans[:0]
	for i := 0; i < len(spans); {
		cur := spans[i]
		for i++; i < len(spans) && spans[i].from < cur.to; i++ {
			cur.to = max(cur.to, spans[i].to)
			if cur.id == "" {
				cur.id = spans[i].id
			}
		}
		if cur.id == "" {
			cur.id = formatLabel
		}
		out = append(out, cur)
	}
	return out
}

// mask 把 s 里的命中（已合并）换成占位符；keepLines 时跨行的命中保留换行，每个非空行各写一个占位符。
func (r *Redactor) mask(s string, spans []span, keepLines bool) string {
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		label := "[REDACTED:" + cmp.Or(r.label, sp.id) + "]"
		b.WriteString(s[last:sp.from])
		b.WriteString(label)
		if keepLines {
			for i, line := range strings.Split(s[sp.from:sp.to], "\n") {
				if i == 0 {
					continue
				}
				b.WriteByte('\n')
				if strings.TrimSpace(line) != "" {
					b.WriteString(label)
				}
			}
		}
		last = sp.to
	}
	b.WriteString(s[last:])
	return b.String()
}

// escapedSpace 报告 s 以 JSON 转义的换行或制表结尾：末尾的字母属于转义，不算单词的一部分。
func escapedSpace(s string) bool {
	return strings.HasSuffix(s, `\n`) || strings.HasSuffix(s, `\r`) || strings.HasSuffix(s, `\t`)
}

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// JSON 返回 v 经 JSON 编码再解码的副本，其中每个字符串值、数字与对象的键都已脱敏（命中的数字变成占位符字符串）。nil 的
// Redactor 原样返回 v。
func (r *Redactor) JSON(v any) (any, error) {
	if r == nil {
		return v, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out, err := decodeJSON(b)
	if err != nil {
		return nil, err
	}
	return r.walk(out), nil
}

var nested = regexp.MustCompile(`\\[\\u/]`)

// decodeJSON 解码 JSON，数字保持原文。
func decodeJSON(b []byte) (v any, err error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	err = dec.Decode(&v)
	return v, err
}

// RawJSON 遮掉 JSON 文本 raw 里的密钥，返回结果与是否改动过；没有改动时原样返回。优先在原文上替换，保留键的顺序与重复的
// 键；替换后不再是合法 JSON（如数字就是密钥）时改为逐个值替换。raw 不是合法 JSON 时按普通文本处理。
func (r *Redactor) RawJSON(raw json.RawMessage) (json.RawMessage, bool) {
	if r == nil || len(raw) == 0 {
		return raw, false
	}
	text := json.RawMessage(r.Text(string(raw)))
	if !json.Valid(raw) {
		return text, !bytes.Equal(text, raw)
	}
	// 没有嵌套的、也没有写成 \u 或 \/ 的转义时，原文与解掉一层转义的文本已经覆盖了每个字符串值，不必逐个值再查
	if !nested.Match(raw) && json.Valid(text) {
		return text, !bytes.Equal(text, raw)
	}
	src := text
	if !json.Valid(src) {
		src = raw
	}
	// 值里嵌着的 JSON 文本要再解一层才认得出来
	before, err1 := decodeJSON(src)
	after, err2 := r.JSON(src)
	if err1 != nil || err2 != nil {
		return json.RawMessage(`"[REDACTED]"`), true // 已验过合法性，实际不会发生
	}
	if !reflect.DeepEqual(before, after) {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if enc.Encode(after) != nil {
			return json.RawMessage(`"[REDACTED]"`), true
		}
		return bytes.TrimSpace(b.Bytes()), true
	}
	return src, !bytes.Equal(src, raw)
}

func (r *Redactor) walk(v any) any {
	switch t := v.(type) {
	case string:
		return r.Text(t)
	case json.Number:
		if s := r.Text(t.String()); s != t.String() {
			return s
		}
	case []any:
		for i := range t {
			t[i] = r.walk(t[i])
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			val := r.walk(t[k])
			key := r.Text(k)
			if key != k {
				delete(t, k)
				// 两个键遮掉后相同时都留下
				for n, base := 2, key; ; n++ {
					if _, taken := t[key]; !taken {
						break
					}
					key = base + "#" + strconv.Itoa(n)
				}
			}
			t[key] = val
		}
	}
	return v
}
