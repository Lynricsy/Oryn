// Package embedref 是 M51「Agent 输出里的内嵌与引用」的目标规则（docs/plan-m51.md 契约 1、2）：
// 从助手正文里提取 `![说明](目标)` 的目标、按扩展名判定媒体类型、把本地目标解析成绝对路径。
// 纯函数，无 I/O：orbd 的 tailer 用它决定给哪些文件做快照，控制面用它校验上报值、判定分享页上哪些快照可见。
// Web 端 `web/src/lib/embed-target.ts` 按同一套规则实现，两边须一致。
//
// 目标字符串取 CommonMark 链接目的地的值：去掉 `<…>` 尖括号、处理反斜杠转义与字符引用（与 mdast 的 image.url 相同），
// 不做百分号解码、不解析路径。Entry.embeds 的 target 就是它，Web 按它与渲染出的图片节点对号。
package embedref

import (
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	nethtml "golang.org/x/net/html"
)

const (
	// MaxBytes 是单个快照文件的上限（100 MiB）。
	MaxBytes = 100 << 20
	// MaxPerLine 是一行会话 JSONL（一条助手消息）最多上报的快照数。
	MaxPerLine = 16
	// MaxTargetBytes 是 target 字符串的上限；更长的目标不上报，控制面也不接受。
	MaxTargetBytes = 1024
)

// Kind 是媒体大类。
type Kind string

const (
	Image Kind = "image"
	Video Kind = "video"
	Audio Kind = "audio"
)

type media struct {
	mime string
	kind Kind
}

// extMedia 是媒体扩展名白名单（契约 1，不区分大小写）→ MIME。
var extMedia = map[string]media{
	".png": {"image/png", Image}, ".jpg": {"image/jpeg", Image}, ".jpeg": {"image/jpeg", Image},
	".gif": {"image/gif", Image}, ".webp": {"image/webp", Image}, ".avif": {"image/avif", Image},
	".svg": {"image/svg+xml", Image},
	".mp4": {"video/mp4", Video}, ".m4v": {"video/mp4", Video}, ".webm": {"video/webm", Video},
	".mov": {"video/quicktime", Video}, ".ogv": {"video/ogg", Video},
	".mp3": {"audio/mpeg", Audio}, ".wav": {"audio/wav", Audio}, ".ogg": {"audio/ogg", Audio},
	".oga": {"audio/ogg", Audio}, ".opus": {"audio/opus", Audio}, ".flac": {"audio/flac", Audio},
	".m4a": {"audio/mp4", Audio}, ".aac": {"audio/aac", Audio},
}

// mimeKind 是白名单 MIME → 大类（控制面校验 orbd 上报的 mime 用）。
var mimeKind = func() map[string]Kind {
	m := make(map[string]Kind, len(extMedia))
	for _, v := range extMedia {
		m[v.mime] = v.kind
	}
	return m
}()

// KindOfMIME 返回白名单 MIME 的大类；不在白名单里（含带参数、大小写不同的写法）时 ok=false。
func KindOfMIME(mime string) (Kind, bool) {
	k, ok := mimeKind[mime]
	return k, ok
}

// MediaOf 按目标最可能指的路径（PathOf）的扩展名（小写）判定媒体类型。
// 带 scheme 的目标只认 file:（取 URL 的路径）；http(s)、data:、blob:、oryn: 等一律不是本地媒体。
func MediaOf(target string) (mime string, kind Kind, ok bool) {
	return MediaOfName(PathOf(target))
}

// MediaOfName 按原始文件名判定媒体类型，保留文件名里的 # 和 ?。
func MediaOfName(name string) (mime string, kind Kind, ok bool) {
	m, ok := extMedia[strings.ToLower(path.Ext(name))]
	return m.mime, m.kind, ok
}

var schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

var (
	fileURLRe = regexp.MustCompile(`(?i)^file://([^/?#]*)(/[^?#]*)`)
	percentRe = regexp.MustCompile(`(?:%[0-9A-Fa-f]{2})+`)
)

// decodePath 把链接里的路径百分号解码一次。不成对的 `%`、解出来不是合法 UTF-8 或含 NUL 的片段原样保留，从不失败。
func decodePath(p string) string {
	if !strings.Contains(p, "%") {
		return p
	}
	return percentRe.ReplaceAllStringFunc(p, func(run string) string {
		d, err := url.PathUnescape(run)
		if err != nil || !utf8.ValidString(d) || strings.ContainsRune(d, 0) {
			return run
		}
		return d
	})
}

// Paths 返回目标可能指的本地路径（未解析），按尝试顺序去重：打开时取第一个存在的。不是本地路径时为 nil。
//
// 链接按 URL 规则写，所以先去掉 `?` / `#` 之后的部分、解码一次；agent 也常把文件名原样写进链接，名字里本来就有
// `%20`、`#`、`?` 时按 URL 规则找不到文件，再按字面找。`?` / `#` 之后还有 `.`（像文件名的后半截）时才把它算进文件名；
// 之前没有扩展名（`第1集#2.mp4`）时先试完整的名字。文件库的引用是控制面给的完整文件名，不去掉任何部分。file: URL 只有解码后的一种（主机须为空或 localhost、路径须为绝对路径）。
func Paths(target string) []string {
	if strings.ContainsRune(target, 0) {
		return nil
	}
	if m := schemeRe.FindString(target); m != "" {
		f := fileURLRe.FindStringSubmatch(target)
		if f == nil || (f[1] != "" && !strings.EqualFold(f[1], "localhost")) {
			return nil
		}
		return []string{decodePath(f[2])}
	}
	cut := target
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		cut = target[:i]
	}
	if cut == "" {
		return nil
	}
	names := []string{cut}
	if strings.HasPrefix(target, "~/library/") {
		names = []string{target}
	} else if strings.Contains(target[len(cut):], ".") {
		if path.Ext(cut) == "" {
			names = []string{target, cut}
		} else {
			names = []string{cut, target}
		}
	}
	var out []string
	add := func(p string) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, n := range names {
		add(decodePath(n))
	}
	for _, n := range names {
		add(n)
	}
	return out
}

// PathOf 返回目标最可能指的本地路径（Paths 的第一个，未解析）；不是本地路径时为空。
func PathOf(target string) string {
	if ps := Paths(target); len(ps) > 0 {
		return ps[0]
	}
	return ""
}

// Resolve 把目标的各个可能路径（Paths，顺序不变）解析成绝对路径（filepath.Clean 过）：绝对路径、`~` / `~/…`（相对 home）、
// file: URL，以及相对路径（相对 cwd，即会话的工作目录）。home / cwd 为空时对应形式解析不出；带其它 scheme 的目标为 nil。
// 不访问文件系统，不展开符号链接。
func Resolve(target, home, cwd string) []string {
	var out []string
	for _, p := range Paths(target) {
		switch {
		case p == "~" || strings.HasPrefix(p, "~/"):
			if home != "" {
				out = append(out, filepath.Join(home, p[1:]))
			}
		case filepath.IsAbs(p):
			out = append(out, filepath.Clean(p))
		case filepath.IsAbs(cwd):
			out = append(out, filepath.Join(cwd, p))
		}
	}
	return out
}

// MessageTargets 解析一行会话 JSONL（或条目 payload）：是 `type:"message"`、`message.role:"assistant"` 时，
// 依次返回其 `content[]` 中 `type:"text"` 块里全部图片语法的目标（去重，保持首次出现的顺序，不按媒体过滤）；
// 其余行返回 nil。content 是字符串或解析失败时同样返回 nil。
func MessageTargets(line []byte) []string {
	return messageTargets(line, "![", Targets)
}

// recordTool 是线程内的录屏工具；它停止录制的结果以 `details.path` 给出录像文件。
const recordTool = "desktop_record"

// SnapshotTargets 返回一行会话里要做快照的本地目标：助手正文的图片语法（MessageTargets），以及录屏结果里的录像路径。
func SnapshotTargets(line []byte) []string {
	if ts := MessageTargets(line); ts != nil {
		return ts
	}
	return recordingTargets(line)
}

// AskTargets 返回一条助手消息里 `ask` 表单引用的本地图片、视频与音频（`<img src>` 等，以及文字里的图片语法）：答完之后回看，
// 图片仍是提问当时的样子。与 SnapshotTargets 分开：分享页只认那一个，公开范围不因此变大。
func AskTargets(line []byte) []string {
	if !bytes.Contains(line, []byte(`"ask"`)) || !bytes.Contains(line, []byte(`"assistant"`)) {
		return nil
	}
	var m struct {
		Type    string `json:"type"`
		Message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "message" || m.Message.Role != "assistant" {
		return nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Name string `json:"name"`
		// 别的工具的参数形状各异，只解析 ask 的
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(m.Message.Content, &blocks) != nil {
		return nil
	}
	var out []string
	add := func(target string) {
		if target = strings.TrimSpace(target); PathOf(target) != "" && !slices.Contains(out, target) {
			out = append(out, target)
		}
	}
	for _, b := range blocks {
		var args struct {
			HTML string `json:"html"`
		}
		if b.Type != "toolCall" || b.Name != "ask" || json.Unmarshal(b.Arguments, &args) != nil {
			continue
		}
		z := nethtml.NewTokenizer(strings.NewReader(args.HTML))
		for tt := z.Next(); tt != nethtml.ErrorToken; tt = z.Next() {
			switch tt {
			case nethtml.TextToken:
				for _, t := range Targets(string(z.Text())) {
					add(t)
				}
			case nethtml.StartTagToken, nethtml.SelfClosingTagToken:
				switch tok := z.Token(); tok.Data {
				case "img", "video", "audio", "source":
					for _, a := range tok.Attr {
						if a.Key == "src" {
							add(a.Val)
						}
					}
				}
			}
		}
	}
	return out
}

// recordingTargets 取成功的录屏结果里的录像路径：直接调用时在 details 里，经 `write xd://…` 派发时在 details.xdev.inner，
// 经 bash 工具命令调用时在 details.toolCommands[].inner。脚本里的命令各看自己的退出码，与脚本整体成败无关
// （Web 的同一判断在 components/transcript/media-work.ts）。
func recordingTargets(line []byte) []string {
	if !bytes.Contains(line, []byte(`"`+recordTool+`"`)) || !bytes.Contains(line, []byte(`"toolResult"`)) {
		return nil
	}
	type recording struct {
		Path string `json:"path"`
	}
	type dispatch struct {
		Tool     string `json:"tool"`
		ExitCode int    `json:"exitCode"`
		// 别的工具的 details 形状各异，只解析录屏的
		Inner json.RawMessage `json:"inner"`
	}
	var m struct {
		Type    string `json:"type"`
		Message struct {
			Role     string `json:"role"`
			ToolName string `json:"toolName"`
			IsError  bool   `json:"isError"`
			Details  struct {
				recording
				Xdev         dispatch   `json:"xdev"`
				ToolCommands []dispatch `json:"toolCommands"`
			} `json:"details"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "message" || m.Message.Role != "toolResult" {
		return nil
	}
	d := m.Message.Details
	calls := d.ToolCommands
	if !m.Message.IsError {
		if m.Message.ToolName == recordTool && d.Path != "" {
			return []string{d.Path}
		}
		calls = append(calls, d.Xdev)
	}
	var out []string
	for _, c := range calls {
		var rec recording
		if c.Tool == recordTool && c.ExitCode == 0 && json.Unmarshal(c.Inner, &rec) == nil && rec.Path != "" {
			out = append(out, rec.Path)
		}
	}
	return out
}

// MessageLinkTargets 同 MessageTargets，另外收集普通链接的目标。
func MessageLinkTargets(line []byte) []string {
	return messageTargets(line, "](", LinkTargets)
}

// Link 返回指向 target 的 Markdown：媒体（按扩展名）用图片语法内嵌显示，其余用普通链接。文字与目标里的特殊字符都转义，
// 用 LinkTargets 与 Web 解析得到的目标逐字等于 target。
func Link(text, target string) string {
	bang := ""
	if _, _, ok := MediaOfName(target); ok {
		bang = "!"
	}
	return bang + "[" + escapePunct(text, "\\[]`*_<>&!~$") + "](<" + escapePunct(target, "\\<>&") + ">)"
}

func escapePunct(s, set string) string {
	if !strings.ContainsAny(s, set) {
		return s
	}
	var b strings.Builder
	for i := range len(s) {
		if strings.IndexByte(set, s[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func messageTargets(line []byte, marker string, targets func(string) []string) []string {
	// 绝大多数行没有这种语法：先做子串预筛，免得每行都反序列化（`!`、`[` 在 JSON 字符串里不转义）
	if !bytes.Contains(line, []byte(marker)) || !bytes.Contains(line, []byte(`"assistant"`)) {
		return nil
	}
	var m struct {
		Type    string `json:"type"`
		Message *struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "message" || m.Message == nil || m.Message.Role != "assistant" {
		return nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m.Message.Content, &blocks) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, b := range blocks {
		if b.Type != "text" {
			continue
		}
		for _, t := range targets(b.Text) {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// Targets 返回 Markdown 文本里 `![alt](目标 "title")` 的全部目标（按出现顺序，可重复，空目标不计）。
// 围栏代码块（``` 与 ~~~，闭合围栏不短于开启围栏；未闭合的延续到文末）与行内代码 span 里的内容不处理。
// 只认内联形式，不认引用式图片（`![alt][ref]`）；缩进代码块不识别（与列表续行难以区分，误认的后果只是多做一个快照）。
func Targets(text string) []string {
	return targets(text, false)
}

// LinkTargets 同时收集图片和普通链接，用于主线发言里的文件库引用。普通工作线程仍只快照图片语法。
func LinkTargets(text string) []string {
	return targets(text, true)
}

func targets(text string, links bool) []string {
	var out []string
	var fenceCh byte
	fenceN := 0
	paraStart := -1 // 当前段落（非代码、非空行的连续行）起点；-1 = 不在段落里
	flush := func(end int) {
		if paraStart >= 0 {
			out = scanInline(text[paraStart:end], out, links)
			paraStart = -1
		}
	}
	for pos := 0; pos < len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		next := len(text)
		if end < 0 {
			end = len(text)
		} else {
			end += pos
			next = end + 1
		}
		line := text[pos:end]
		switch {
		case fenceN > 0:
			if closesFence(line, fenceCh, fenceN) {
				fenceN = 0
			}
		case strings.TrimSpace(line) == "":
			flush(pos)
		default:
			if ch, n, ok := opensFence(line); ok {
				flush(pos)
				fenceCh, fenceN = ch, n
			} else if paraStart < 0 {
				paraStart = pos
			}
		}
		pos = next
	}
	flush(len(text))
	return out
}

// fenceBody 去掉行首的缩进、引用块标记与一个列表标记，返回可能是围栏的部分。
func fenceBody(line string) string {
	s := strings.TrimLeft(line, " \t>")
	switch {
	case len(s) > 1 && strings.IndexByte("-*+", s[0]) >= 0 && (s[1] == ' ' || s[1] == '\t'):
		s = strings.TrimLeft(s[1:], " \t")
	default:
		i := 0
		for i < len(s) && i < 9 && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && (s[i+1] == ' ' || s[i+1] == '\t') {
			s = strings.TrimLeft(s[i+1:], " \t")
		}
	}
	return s
}

func runLen(s string, i int, c byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == c {
		n++
	}
	return n
}

// opensFence 判定开启围栏：至少 3 个 ` 或 ~；反引号围栏的信息串里不能再有反引号。
func opensFence(line string) (byte, int, bool) {
	s := fenceBody(line)
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return 0, 0, false
	}
	n := runLen(s, 0, s[0])
	if n < 3 || (s[0] == '`' && strings.IndexByte(s[n:], '`') >= 0) {
		return 0, 0, false
	}
	return s[0], n, true
}

// closesFence 判定闭合围栏：同种字符、不短于开启围栏，其后只有空白。
func closesFence(line string, ch byte, n int) bool {
	s := fenceBody(line)
	m := runLen(s, 0, ch)
	return m >= n && strings.TrimSpace(s[m:]) == ""
}

func isPunct(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

// codeSpanEnd 在 s[i] 起的反引号串处尝试匹配行内代码：返回闭合串之后的位置；没有等长的闭合串时 ok=false（反引号按字面）。
func codeSpanEnd(s string, i int) (int, bool) {
	n := runLen(s, i, '`')
	for j := i + n; j < len(s); {
		k := strings.IndexByte(s[j:], '`')
		if k < 0 {
			break
		}
		k += j
		m := runLen(s, k, '`')
		if m == n {
			return k + m, true
		}
		j = k + m
	}
	return i + n, false
}

// scanInline 在一个段落里找图片和可选的普通链接，把目标追加到 out。
func scanInline(s string, out []string, links bool) []string {
	for i := 0; i < len(s); {
		switch s[i] {
		case '\\':
			if i+1 < len(s) && isPunct(s[i+1]) {
				i += 2
			} else {
				i++
			}
		case '`':
			i, _ = codeSpanEnd(s, i)
		case '!', '[':
			start := i
			if s[i] == '!' {
				start++
			}
			if (links || start != i) && start < len(s) && s[start] == '[' {
				if t, end, ok := parseImage(s, start+1); ok {
					if t != "" {
						out = append(out, t)
					}
					i = end
					continue
				}
			}
			i++
		default:
			i++
		}
	}
	return out
}

// parseImage 从 `![` 之后的位置解析 `alt](目的地 标题)`，返回目标值与图片语法之后的位置。
func parseImage(s string, i int) (string, int, bool) {
	// 说明文字：方括号成对嵌套，反斜杠转义与行内代码里的方括号不算
	depth := 1
	for depth > 0 {
		if i >= len(s) {
			return "", 0, false
		}
		switch s[i] {
		case '\\':
			if i+1 < len(s) && isPunct(s[i+1]) {
				i += 2
				continue
			}
		case '`':
			if end, ok := codeSpanEnd(s, i); ok {
				i = end
				continue
			}
			i += runLen(s, i, '`')
			continue
		case '[':
			depth++
		case ']':
			depth--
		}
		i++
	}
	if i >= len(s) || s[i] != '(' {
		return "", 0, false
	}
	i = skipSpace(s, i+1)
	var dest string
	if i < len(s) && s[i] == '<' {
		j := i + 1
		for ; j < len(s) && s[j] != '>'; j++ {
			switch s[j] {
			case '\n', '<':
				return "", 0, false
			case '\\':
				if j+1 < len(s) && isPunct(s[j+1]) {
					j++
				}
			}
		}
		if j >= len(s) {
			return "", 0, false
		}
		dest, i = s[i+1:j], j+1
	} else {
		j, parens := i, 0
	loop:
		for ; j < len(s); j++ {
			c := s[j]
			switch {
			case c <= ' ' || c == 0x7f:
				break loop
			case c == '\\':
				if j+1 < len(s) && isPunct(s[j+1]) {
					j++
				}
			case c == '(':
				parens++
			case c == ')':
				if parens == 0 {
					break loop
				}
				parens--
			}
		}
		if parens != 0 {
			return "", 0, false
		}
		dest, i = s[i:j], j
	}
	// 可选标题：与目的地之间至少一个空白
	if k := skipSpace(s, i); k > i && k < len(s) && (s[k] == '"' || s[k] == '\'' || s[k] == '(') {
		closer := s[k]
		if closer == '(' {
			closer = ')'
		}
		j := k + 1
		for ; j < len(s) && s[j] != closer; j++ {
			if s[j] == '\\' && j+1 < len(s) && isPunct(s[j+1]) {
				j++
			} else if s[k] == '(' && s[j] == '(' {
				return "", 0, false
			}
		}
		if j >= len(s) {
			return "", 0, false
		}
		i = j + 1
	}
	i = skipSpace(s, i)
	if i >= len(s) || s[i] != ')' {
		return "", 0, false
	}
	return unescape(dest), i + 1, true
}

// skipSpace 跳过空格、制表符与至多一个换行（链接目的地与标题之间允许换行，但不能跨段落）。
func skipSpace(s string, i int) int {
	nl := false
	for i < len(s) {
		switch s[i] {
		case ' ', '\t':
		case '\n':
			if nl {
				return i
			}
			nl = true
		default:
			return i
		}
		i++
	}
	return i
}

var entityRe = regexp.MustCompile(`&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// unescape 处理目的地里的反斜杠转义（ASCII 标点）与字符引用，得到 CommonMark 的目的地值。
func unescape(s string) string {
	if strings.IndexByte(s, '\\') < 0 && strings.IndexByte(s, '&') < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && isPunct(s[i+1]):
			i++
			b.WriteByte(s[i])
		case c == '&':
			if m := entityRe.FindString(s[i:]); m != "" && strings.HasPrefix(s[i:], m) {
				b.WriteString(html.UnescapeString(m))
				i += len(m) - 1
			} else {
				b.WriteByte(c)
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
