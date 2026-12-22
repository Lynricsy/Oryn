// Package redact 遮掉文本里的凭据：按格式（常见令牌、私钥、带密码的 URL）与按值（已知密钥的明文）。
//
// 调用顺序固定：取原文 → 脱敏 → 截断 / 分页 / 选行 → 不可信包裹。先截断再脱敏会把凭据切成两半，两半都认不出来。
package redact

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// minAnywhere 是按值脱敏时在任意位置匹配的最短长度（字符）；更短的值只在独立成词时匹配，免得误伤普通文本。
	minAnywhere = 8
	// minValue 是参与按值脱敏的最短长度：再短的值几乎必然误伤，不参与。
	minValue = 4
	// minLine 是多行值里单独参与匹配的行的最短长度（工具输出常带行号或只含其中几行）。
	minLine = 20
	// formatLabel 是只按格式命中、不知道是哪个密钥时的标签。
	formatLabel = "credential"
)

// pattern 的第 1 个捕获组是凭据本身。前缀除词边界外还认 JSON 转义的换行与制表（`\n`、`\r`、`\t`）：文本里可能嵌着
// 未解码的 JSON 字符串，这时转义字母与凭据之间没有词边界。
func pattern(expr string) *regexp.Regexp {
	return regexp.MustCompile(`(?:\b|\\[nrt])(` + expr + `)`)
}

// patterns 是 10 种疑似密钥（与 RokBot 迁移的口径一致）：私钥块、OpenAI / xAI 风格、Anthropic、apikey_、GitHub、
// Slack、AWS Access Key、Google API Key、JWT、Bearer 令牌。
var patterns = []*regexp.Regexp{
	regexp.MustCompile(`(-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$))`),
	pattern(`(?:sk|xai|rk|pk)-[A-Za-z0-9_-]{20,}\b`),
	pattern(`sk-ant-[A-Za-z0-9_-]{20,}\b`),
	pattern(`apikey_[a-f0-9_]{40,}\b`),
	pattern(`gh[pousr]_[A-Za-z0-9]{24,}\b`),
	pattern(`xox[abprs]-[A-Za-z0-9-]{10,}\b`),
	pattern(`AKIA[0-9A-Z]{16}\b`),
	pattern(`AIza[0-9A-Za-z_-]{35}\b`),
	pattern(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	pattern(`[Bb]earer\s+[A-Za-z0-9._~+/-]{24,}=*`),
}

// threadPatterns 是读线程内容时追加的格式（分享前扫描也认这几种）：GitHub 细粒度令牌、Oryn 自己的令牌、URL 里的密码。
var threadPatterns = []*regexp.Regexp{
	pattern(`github_pat_[A-Za-z0-9_]{22,}`),
	pattern(`(?:opv|oot|odt|ost|ows|owt)_[A-Za-z0-9_-]{43}`),
	regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]{1,15}://[^/\s:@"]*:([^/\s:@"]{4,})@`),
}

// Secrets 把疑似密钥（只按格式）替换成 placeholder，返回替换后的文本与替换处数。
func Secrets(s, placeholder string) (string, int) {
	n := 0
	for _, re := range patterns {
		ms := re.FindAllStringSubmatchIndex(s, -1)
		if len(ms) == 0 {
			continue
		}
		var b strings.Builder
		last := 0
		for _, m := range ms {
			b.WriteString(s[last:m[2]])
			b.WriteString(placeholder)
			last = m[3]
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
}

// Redactor 按格式与按值脱敏。nil 的 Redactor 原样返回文本（不需要脱敏的调用方）。
type Redactor struct{ needles []needle }

// New 建一个 Redactor。每个值除原文外还匹配它的 JSON 转义与百分号编码形态，多行值另按行匹配。
func New(vals []Value) *Redactor {
	r := &Redactor{}
	seen := map[string]bool{}
	add := func(id, text string, word bool) {
		if !seen[text] {
			seen[text] = true
			r.needles = append(r.needles, needle{id: id, text: text, word: word})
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
			add(v.ID, form, word)
		}
		if strings.Contains(s, "\n") {
			for line := range strings.Lines(s) {
				line = strings.TrimSpace(line)
				if utf8.RuneCountInString(line) >= minLine && !strings.ContainsAny(line, " \t") {
					add(v.ID, line, false)
				}
			}
		}
	}
	return r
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

// Text 返回脱敏后的文本：命中已知密钥写成 [REDACTED:<id>]，只按格式命中写成 [REDACTED:credential]。所有命中都在原文上
// 找，重叠的合并成一处，所以一个值是另一个凭据的一部分时不会留下剩余片段。
func (r *Redactor) Text(s string) string {
	if r == nil || s == "" {
		return s
	}
	var spans []span
	for _, n := range r.needles {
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
			spans = append(spans, span{from, to, n.id})
			i = to
		}
	}
	for _, res := range [][]*regexp.Regexp{patterns, threadPatterns} {
		for _, re := range res {
			for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
				spans = append(spans, span{from: m[2], to: m[3]})
			}
		}
	}
	if len(spans) == 0 {
		return s
	}
	slices.SortStableFunc(spans, func(a, b span) int { return a.from - b.from })
	var b strings.Builder
	last := 0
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
		b.WriteString(s[last:cur.from])
		b.WriteString("[REDACTED:" + cur.id + "]")
		last = cur.to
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

// JSON 返回 v 经 JSON 编码再解码的副本，其中每个字符串值都已脱敏（对象的键不动）。nil 的 Redactor 原样返回 v。
func (r *Redactor) JSON(v any) (any, error) {
	if r == nil {
		return v, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return r.walk(out), nil
}

func (r *Redactor) walk(v any) any {
	switch t := v.(type) {
	case string:
		return r.Text(t)
	case []any:
		for i := range t {
			t[i] = r.walk(t[i])
		}
	case map[string]any:
		for k := range t {
			t[k] = r.walk(t[k])
		}
	}
	return v
}
