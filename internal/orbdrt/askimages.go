package orbdrt

// ask 表单图片本地化：omp 的 form 帧（ask 工具 / ui.formDialog 的原始 HTML）里 `<img src>` 可以是 agent 进程能读到的
// 任意本机路径，而网页取图走 fs/file，只能读 $HOME 之下（runner 为线程工作目录）。转发前把落在 $HOME 之外的
// 本机图片（如 /tmp/shot.png）复制到线程会话目录 `ask-img/<sha256><ext>`，并把 src 改写为 `~/…`，网页照常读取，
// 安全边界不变；原文件之后被删也不影响这张表单。orbd 与 agent 同一用户运行，复制不扩大可读范围。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	xhtml "golang.org/x/net/html"
)

const (
	// askImgDir 是线程会话目录下存放本地化图片的子目录。
	askImgDir = "ask-img"
	// askImgMaxBytes 是单张本地化图片的上限，超出的保持原样（网页显示加载失败占位）。
	askImgMaxBytes = 32 << 20
)

// askImgExts 是会被本地化的图片扩展名：网页只渲染栅格图与（清洗后的）SVG。
var askImgExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".avif": true, ".svg": true,
}

var (
	askURLSchemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	askImgTagRe    = regexp.MustCompile(`(?i)<img`)
)

// localizeAskImages 改写 extension_ui_request 的 form html 帧；其它帧、无需改写或解析失败时原样返回。
func (t *thread) localizeAskImages(frame []byte) []byte {
	if t.r.runner != nil {
		return frame
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return frame
	}
	var method, doc string
	if json.Unmarshal(m["method"], &method) != nil || method != "form" ||
		json.Unmarshal(m["html"], &doc) != nil {
		return frame
	}
	out, changed := t.r.rewriteAskImages(doc, t.cwd(), t.dir)
	if !changed {
		return frame
	}
	h, err := marshalNoEscape(out)
	if err != nil {
		return frame
	}
	m["html"] = h
	nf, err := marshalNoEscape(m)
	if err != nil {
		return frame
	}
	return nf
}

// marshalNoEscape 编码 JSON 且不把 <、>、& 转义成 \u003c 等（HTML 原样，帧更小也更易读）；不带结尾换行。
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// rewriteAskImages 把 doc 中落在 $HOME 之外的本机图片复制进 sessionDir/ask-img 并改写 src；
// cwd 是 agent 的工作目录（相对路径的基准，空串时不处理相对路径）。
func (r *Runtime) rewriteAskImages(doc, cwd, sessionDir string) (string, bool) {
	if !askImgTagRe.MatchString(doc) {
		return doc, false
	}
	homeReal, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return doc, false
	}
	dest := filepath.Join(sessionDir, askImgDir)
	// 目标目录本身须在 $HOME 之下（词法与展开后都是），否则改写后网页同样读不到
	destRel, err := filepath.Rel(r.home, dest)
	if err != nil || destRel == ".." || strings.HasPrefix(destRel, "../") {
		return doc, false
	}
	if real, err := evalExisting(dest); err != nil {
		return doc, false
	} else if _, ok := relTo(homeReal, real); !ok {
		return doc, false
	}
	// 用 HTML 分词器切出真正的 <img> 标签（注释、textarea 内的文字、属性值里的 `>` 都不会误判），
	// 逐个 token 的原始字节拼回原文，只替换 src 的值
	z := xhtml.NewTokenizer(strings.NewReader(doc))
	var b strings.Builder
	b.Grow(len(doc))
	changed := false
	for {
		tt := z.Next()
		raw := string(z.Raw())
		if tt == xhtml.ErrorToken {
			if z.Err() != io.EOF {
				return doc, false
			}
			b.WriteString(raw)
			break
		}
		if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
			if name, _ := z.TagName(); string(name) == "img" {
				if s, ok := imgSrcSpan(raw); ok {
					if file, ok := r.copyAskImage(html.UnescapeString(raw[s.vs:s.ve]), cwd, homeReal, dest); ok {
						val := `"~/` + html.EscapeString(filepath.ToSlash(filepath.Join(destRel, file))) + `"`
						raw = raw[:s.qs] + val + raw[s.qe:]
						changed = true
					}
				}
			}
		}
		b.WriteString(raw)
	}
	if !changed {
		return doc, false
	}
	return b.String(), true
}

// srcSpan 是 src 属性值在原始标签里的位置：[vs, ve) 是值本身，[qs, qe) 连同引号（无引号时与值相同）。
type srcSpan struct{ vs, ve, qs, qe int }

// imgSrcSpan 按属性逐个扫描原始 `<img …>` 标签，返回第一个 src 属性（同名属性以第一个为准，同 HTML 规范）的位置。
// 引号内的内容整体跳过，alt="… src=… " 这样的文字不会被当成属性。
func imgSrcSpan(tag string) (srcSpan, bool) {
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }
	i := len("<img")
	for i < len(tag) {
		for i < len(tag) && (isSpace(tag[i]) || tag[i] == '/') {
			i++
		}
		if i >= len(tag) || tag[i] == '>' {
			break
		}
		ns := i
		for i < len(tag) && !isSpace(tag[i]) && tag[i] != '=' && tag[i] != '>' && tag[i] != '/' {
			i++
		}
		name := strings.ToLower(tag[ns:i])
		j := i
		for j < len(tag) && isSpace(tag[j]) {
			j++
		}
		if j >= len(tag) || tag[j] != '=' {
			// 无值属性
			i = j
			continue
		}
		j++
		for j < len(tag) && isSpace(tag[j]) {
			j++
		}
		var s srcSpan
		if j < len(tag) && (tag[j] == '"' || tag[j] == '\'') {
			k := strings.IndexByte(tag[j+1:], tag[j])
			if k < 0 {
				break
			}
			s = srcSpan{vs: j + 1, ve: j + 1 + k, qs: j, qe: j + 2 + k}
		} else {
			e := j
			for e < len(tag) && !isSpace(tag[e]) && tag[e] != '>' {
				e++
			}
			s = srcSpan{vs: j, ve: e, qs: j, qe: e}
		}
		if name == "src" {
			return s, true
		}
		i = s.qe
	}
	return srcSpan{}, false
}

// copyAskImage 解析 src 为本机路径；是 $HOME 之外、白名单扩展名、不超过上限的普通文件时，按内容哈希复制到 dest，
// 返回文件名。其余情况（外链、data:、$HOME 内路径、读取失败）返回 false，src 保持原样。
func (r *Runtime) copyAskImage(src, cwd, homeReal, dest string) (string, bool) {
	p := strings.TrimSpace(src)
	switch {
	case strings.HasPrefix(strings.ToLower(p), "file:"):
		// file:///tmp/a.png 与 file://localhost/tmp/a.png；其它主机名不是本机文件
		u, err := url.Parse(p)
		if err != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || !strings.HasPrefix(u.Path, "/") {
			return "", false
		}
		p = u.Path
	case askURLSchemeRe.MatchString(p):
		return "", false
	}
	switch {
	case p == "":
		return "", false
	case p == "~" || strings.HasPrefix(p, "~/"):
		p = filepath.Join(r.home, strings.TrimPrefix(p, "~"))
	case !filepath.IsAbs(p):
		if cwd == "" {
			return "", false
		}
		p = filepath.Join(cwd, p)
	}
	ext := strings.ToLower(filepath.Ext(p))
	if !askImgExts[ext] {
		return "", false
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	if _, inHome := relTo(homeReal, real); inHome {
		return "", false
	}
	// 先按路径检查类型与大小：FIFO、设备文件在打开时就可能阻塞，而这里在 omp 输出的读取循环上。
	// 非阻塞打开再复查一次，覆盖检查与打开之间被换成 FIFO 的情况（对普通文件无影响）。
	if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() || st.Size() > askImgMaxBytes {
		return "", false
	}
	f, err := os.OpenFile(real, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, askImgMaxBytes+1))
	if err != nil || len(data) > askImgMaxBytes {
		return "", false
	}
	sum := sha256.Sum256(data)
	name := hex.EncodeToString(sum[:]) + ext
	target := filepath.Join(dest, name)
	if _, err := os.Stat(target); err == nil {
		return name, true
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return "", false
	}
	tmp, err := os.CreateTemp(dest, ".tmp-*")
	if err != nil {
		return "", false
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", false
	}
	if err := tmp.Close(); err != nil {
		return "", false
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return "", false
	}
	return name, true
}
