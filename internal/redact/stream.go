package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// maxHeld 是扣住未发的文本上限：超过后不再逐次重扫，只等整段结束（例如正文里提到私钥首行却一直没有尾行）。
const maxHeld = 64 << 10

// Stream 对陆续到达的文本脱敏。一段文本只有在后续内容不可能把它变成密钥的一部分时才放出，所以一个值不论从哪里切成几段都
// 不会漏出前半截。放出的部分不会再改；扣住的尾巴由调用方在整段结束时改用完整文本补上。
//
// 值与各种令牌格式都不含空白，因此通常只扣住最后一个没写完的词；含空白的值、私钥块与 Bearer 头另外处理。
type Stream struct {
	r   *Redactor
	buf string
}

// Stream 开始一段新文本。
func (r *Redactor) Stream() *Stream { return &Stream{r: r} }

var bearerTail = regexp.MustCompile(`[Bb]earer\s*$`)

// Write 追加 delta，返回现在可以放出的文本（可能为空）。
func (st *Stream) Write(delta string) string {
	st.buf += delta
	if !wide(delta) || len(st.buf) > maxHeld {
		return ""
	}
	s := st.buf
	cut := len(s)
	for cut > 0 && !boundary(s[cut-1]) {
		cut--
	}
	if st.r.hold > 0 {
		cut = min(cut, max(0, len(s)-st.r.hold+1))
		for cut > 0 && cut < len(s) && !utf8.RuneStart(s[cut]) {
			cut--
		}
	}
	for _, w := range st.r.wide {
		cut = min(cut, heldPrefix(s, w))
	}
	for _, m := range st.r.multi {
		cut = min(cut, heldLines(s, m.lines))
	}
	cut = min(cut, heldPEM(s))
	if m := bearerTail.FindStringIndex(s[:cut]); m != nil {
		cut = m[0]
	}
	spans := merge(st.r.spans(s))
	for i := len(spans) - 1; i >= 0; i-- {
		if spans[i].from < cut && spans[i].to > cut {
			cut = spans[i].from
		}
	}
	for len(spans) > 0 && spans[len(spans)-1].to > cut {
		spans = spans[:len(spans)-1]
	}
	st.buf = strings.Clone(s[cut:])
	return st.r.mask(s[:cut], spans, false)
}

// Partial 返回还没写完的文本 s 里现在可以公开的部分（末尾没写完的词扣住）。
func (r *Redactor) Partial(s string) string { return r.Stream().Write(s) }

// heldPrefix 返回 s 末尾最早的、可能是 w 开头的位置；没有时为 len(s)。
func heldPrefix(s, w string) int {
	for p := max(0, len(s)-len(w)+1); p < len(s); p++ {
		if s[p] == w[0] && strings.HasPrefix(w, s[p:]) {
			return p
		}
	}
	return len(s)
}

// heldLines 在 s 里已经出现多行值的首行、之后的文本还不足以排除整段时，返回首行的位置。
func heldLines(s string, lines []string) int {
	if lines[0] == "" {
		return len(s)
	}
	size := 0
	for _, l := range lines {
		size += len(l) + 16 // 工具加的行号、缩进
	}
	if p := strings.LastIndex(s, lines[0]); p >= 0 && len(s)-p < size {
		if _, ok := matchLines(s, p+len(lines[0]), lines[1:]); !ok {
			return p
		}
	}
	return len(s)
}

// heldPEM 返回还没到尾行的私钥块（或没写完的首行）的位置；没有时为 len(s)。
func heldPEM(s string) int {
	p := strings.LastIndex(s, "-----BEGIN")
	if p < 0 {
		return len(s)
	}
	head := strings.Index(s[p+10:], "-----")
	if head < 0 && len(s)-p < 64 {
		return p
	}
	if head >= 0 && strings.HasSuffix(s[p+10:p+10+head], "PRIVATE KEY") && !strings.Contains(s[p+10+head:], "PRIVATE KEY-----") {
		return p
	}
	return len(s)
}
