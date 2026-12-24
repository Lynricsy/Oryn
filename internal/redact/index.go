package redact

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"unicode/utf8"
)

// window 是索引用的首部长度（字节）；在任意位置匹配的值都不短于 minAnywhere 个字符，因此不短于它。
const window = 8

// Fingerprint 认出一个已经不在密钥表里的值，而不保存它的明文：Tag 是首 8 字节的带密钥散列的 16 位（只用来挑候选位置，
// 每个取值对应约 2^48 种首部），MAC 是整个值的带密钥摘要。两者都要服务器密钥才能算出，单凭数据库不能逐个试值。
type Fingerprint struct {
	Tag uint16 `json:"t"`
	Len int    `json:"n"`
	MAC []byte `json:"m"`
	// Wide 为真表示值里有空白或非 ASCII 字符：流式输出时不能以这些字符断开（见 Stream）。
	Wide bool `json:"w,omitempty"`
}

// Retired 是一个旧值的全部指纹（原文与各种编码形态各一个）。
type Retired struct {
	ID     string
	Prints []Fingerprint
}

// index 让一趟扫描同时匹配全部长值与指纹：逐字节移动 8 字节的窗口，先查 16 位散列的位图，命中才核对。
type index struct {
	key    []byte
	k1, k2 uint64
	bits   [1 << 10]uint64
	lits   map[uint64][]int
	prints map[uint16][]print
	// tails 是各个值里每个 8 字节片段的位置：截断标记之后的文本若以某个值的尾部开头，据此认出。
	tails map[uint64][]tail
}

type print struct {
	id  string
	fp  Fingerprint
	mac [sha256.Size]byte
}

type tail struct{ needle, at int }

func newIndex(key []byte) *index {
	x := &index{key: key, k1: 0x9e3779b97f4a7c15, k2: 0xbf58476d1ce4e5b9, lits: map[uint64][]int{}, prints: map[uint16][]print{}, tails: map[uint64][]tail{}}
	if key != nil {
		m := hmac.New(sha256.New, key)
		m.Write([]byte("redact-tag-v1"))
		sum := m.Sum(nil)
		x.k1, x.k2 = binary.LittleEndian.Uint64(sum), binary.LittleEndian.Uint64(sum[8:])|1
	}
	return x
}

func (x *index) tag(w uint64) uint16 { return uint16((w ^ x.k1) * x.k2 >> 48) }

func (x *index) mark(t uint16) { x.bits[t>>6] |= 1 << (t & 63) }

func load(s string) uint64 {
	_ = s[window-1]
	return uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 | uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56
}

// scan 对每个首 8 字节可能命中的位置调用 visit。
func (x *index) scan(s string, visit func(at int, w uint64, t uint16)) {
	if len(s) < window {
		return
	}
	w := load(s) << 8
	for i := 0; i+window <= len(s); i++ {
		w = w>>8 | uint64(s[i+window-1])<<56
		if t := x.tag(w); x.bits[t>>6]&(1<<(t&63)) != 0 {
			visit(i, w, t)
		}
	}
}

func digest(key []byte, text string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("redact-value-v1\x00"))
	m.Write([]byte(text))
	return m.Sum(nil)
}

// Fingerprints 返回 secret 的全部指纹；短于 8 个字符的值不生成（可能的取值太少，也容易误伤），返回空。
func Fingerprints(key []byte, secret string) []Fingerprint {
	r := New([]Value{{Secret: secret}})
	x := newIndex(key)
	var out []Fingerprint
	for _, n := range r.needles {
		if n.word || n.rest != nil {
			continue
		}
		out = append(out, Fingerprint{Tag: x.tag(load(n.text)), Len: len(n.text), MAC: digest(key, n.text), Wide: wide(n.text)})
	}
	return out
}

// WithRetired 返回另外认得旧值的 Redactor；key 须与生成指纹时相同。
func (r *Redactor) WithRetired(key []byte, retired []Retired) *Redactor {
	out := *r
	out.index = newIndex(key)
	for _, v := range retired {
		for _, fp := range v.Prints {
			if fp.Len < window || len(fp.MAC) != sha256.Size {
				continue
			}
			p := print{id: v.ID, fp: fp}
			copy(p.mac[:], fp.MAC)
			out.index.prints[fp.Tag] = append(out.index.prints[fp.Tag], p)
			out.index.mark(fp.Tag)
			if fp.Wide {
				out.hold = max(out.hold, fp.Len)
			}
		}
	}
	out.fill()
	return &out
}

// fill 把长值登记进索引。
func (r *Redactor) fill() {
	for i, n := range r.needles {
		if n.word || n.rest != nil {
			continue
		}
		w := load(n.text)
		r.index.lits[w] = append(r.index.lits[w], i)
		r.index.mark(r.index.tag(w))
		if !n.base {
			continue
		}
		for at := 1; at+window <= len(n.text); at++ {
			t := load(n.text[at:])
			r.index.tails[t] = append(r.index.tails[t], tail{i, at})
		}
	}
}

// lookup 在 v 里一趟找出全部长值、旧值，以及截断后剩下的半截。
func (r *Redactor) lookup(v view, spans []span) []span {
	s := v.text
	r.index.scan(s, func(at int, w uint64, t uint16) {
		for _, i := range r.index.lits[w] {
			n := r.needles[i]
			if strings.HasPrefix(s[at:], n.text) {
				spans = append(spans, span{v.raw(at), v.raw(at + len(n.text)), n.id})
			} else if m := common(s[at:], n.text); cutOff(s[at:at+m], s[at+m:], len(n.text)) {
				spans = append(spans, span{v.raw(at), v.raw(at + m), n.id})
			}
		}
		for i := range r.index.prints[t] {
			p := &r.index.prints[t][i]
			if at+p.fp.Len <= len(s) && hmac.Equal(p.mac[:], digest(r.index.key, s[at:at+p.fp.Len])) {
				spans = append(spans, span{v.raw(at), v.raw(at + p.fp.Len), p.id})
			}
		}
	})
	if len(r.index.tails) == 0 {
		return spans
	}
	for _, m := range elided {
		for i := 0; ; {
			j := strings.Index(s[i:], m)
			if j < 0 {
				break
			}
			i += j + len(m)
			if len(s)-i < window {
				break
			}
			for _, t := range r.index.tails[load(s[i:])] {
				if rest := r.needles[t.needle].text[t.at:]; strings.HasPrefix(s[i:], rest) && telling(rest) {
					spans = append(spans, span{v.raw(i), v.raw(i + len(rest)), r.needles[t.needle].id})
				}
			}
		}
	}
	return spans
}

// elided 是截断中段的标记的结尾（`…`、`[…123ch elided…]`、`[...]`），其后的文本可能从一个值的中间开始。
var elided = []string{"…", "...]", "…]", "... "}

func common(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// cutOff 报告 part 是不是一个长 size 的值被截断后剩下的开头：后面跟着截断标记，或者文本（JSON 字符串）到此为止。没有
// 标记时证据弱，要求剩下一半以上。
func cutOff(part, after string, size int) bool {
	if !utf8.ValidString(part) || !telling(part) {
		return false
	}
	if t := strings.TrimLeft(after, " \n"); strings.HasPrefix(t, "…") || strings.HasPrefix(t, "...") || strings.HasPrefix(t, "[…") || strings.HasPrefix(t, "[...") {
		return true
	}
	return (after == "" || after[0] == '"') && len(part) >= max(12, (size+1)/2)
}

// telling 报告片段足以说明它来自密钥而不是普通单词：混有至少两类字符（大写、小写、数字），或者够长。
func telling(s string) bool {
	if len(s) >= 2*window {
		return true
	}
	var upper, lower, digit int
	for i := range len(s) {
		switch c := s[i]; {
		case c >= 'A' && c <= 'Z':
			upper = 1
		case c >= 'a' && c <= 'z':
			lower = 1
		case c >= '0' && c <= '9':
			digit = 1
		}
	}
	return len(s) >= window && upper+lower+digit >= 2
}

// base64Forms 返回 s 编进 base64 之后必然出现的片段：前面有 0、1、2 个别的字节时三种对齐各一段（去掉与相邻字节共用的
// 首尾字符），标准与 URL 两种字母表。
func base64Forms(s string) []string {
	var out []string
	for off, skip := range []int{0, 2, 3} {
		enc := base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("\x00", off) + s))
		text := enc[skip : (off+len(s))*8/6]
		if len(text) < window {
			continue
		}
		out = append(out, text)
		if u := strings.NewReplacer("+", "-", "/", "_").Replace(text); u != text {
			out = append(out, u)
		}
	}
	return out
}

func boundary(c byte) bool { return c <= ' ' || c >= utf8.RuneSelf }

// wide 报告 s 里有能把它断开的字符（见 Stream）。
func wide(s string) bool {
	for i := range len(s) {
		if boundary(s[i]) {
			return true
		}
	}
	return false
}

// With 返回换了标签与筛选的 Redactor：label 非空时所有占位符都写它（不带出密钥名）；keep 非空时每处命中先交给它，返回真
// 的那处保持原样。
func (r *Redactor) With(label string, keep func(id, text string) bool) *Redactor {
	out := *r
	out.label, out.keep = label, keep
	return &out
}

// Kept 报告 With 的筛选是否让这处命中保持原样。
func (r *Redactor) Kept(id, text string) bool { return r.keep != nil && r.keep(id, text) }
