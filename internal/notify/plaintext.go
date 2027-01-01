package notify

// 通知正文的 Markdown → 纯文本：系统通知（iOS / Android / Web Push）、Telegram 等渠道都只显示纯文本，原样转发会留下
// `**`、反引号、表格竖线与链接目标。这里用 CommonMark + GFM（表格、删除线、任务列表）解析器逐个节点转换，在原文
// 还完整时生成摘要（落库的 body 即各渠道共用的正文），而不是事后逐行剥符号：
//   - 段落、标题、引用保留为独立的行；段内换行按前端（remark-breaks）口径也算换行；
//   - 列表项前缀 `• `，有序列表保留编号，任务列表用 ☐ / ☑；
//   - 加粗、斜体、删除线、行内代码只留文字；链接留文字，图片留说明（没有时取目标文件名），`<oryn://k/id>` 留 `k/id`；
//   - 表格每行一行，单元格以 ` · ` 连接；代码块只留第一行非空内容，后面还有内容时以 ` …` 结尾；HTML 与分隔线丢弃。

import (
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	gmtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// mdParser 是无状态、可并发使用的解析器（不含 Linkify：裸网址本来就是文字）。
var mdParser = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.TaskList)).Parser()

// minTailRunes 是截断时把超长的一行截半放进摘要的最少剩余字数；剩余更少时直接以 "…" 收尾。
const minTailRunes = 12

// plainSummary 把 Markdown 转成多行纯文本并按行截断到至多 maxRunes 个字符（被截断时以 "…" 结尾）。
func plainSummary(md string, maxRunes int) string {
	return truncateLines(plainLines(md), maxRunes)
}

func truncateLines(lines []string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	var b strings.Builder
	n := 0
	for i, l := range lines {
		sep := min(i, 1)
		r := utf8.RuneCountInString(l)
		if n+sep+r <= maxRunes {
			if sep == 1 {
				b.WriteByte('\n')
			}
			b.WriteString(l)
			n += sep + r
			continue
		}
		if room := maxRunes - n - sep; i == 0 || room >= minTailRunes {
			if sep == 1 {
				b.WriteByte('\n')
			}
			b.WriteString(cutRunes(l, room))
			return b.String()
		}
		return endWithEllipsis(b.String(), maxRunes)
	}
	return b.String()
}

// ResultExcerpt 把完成通知里的结论压成收件箱的一行。
func ResultExcerpt(md string) string {
	return strings.ReplaceAll(truncateLines(conclusionLines(md), 400), "\n", " ")
}

// Plain 把 agent 写的 Markdown 提问转成纯文本，不截断。
func Plain(md string) string { return strings.Join(plainLines(md), "\n") }

// plainWhole 同 Plain，另报告转换有没有丢内容：代码块只留第一行、HTML 会丢弃，有这些时为假。
func plainWhole(md string) (string, bool) {
	whole := true
	_ = ast.Walk(mdParser.Parse(gmtext.NewReader([]byte(md))), func(n ast.Node, _ bool) (ast.WalkStatus, error) {
		switch n.Kind() {
		case ast.KindFencedCodeBlock, ast.KindCodeBlock, ast.KindHTMLBlock, ast.KindRawHTML:
			whole = false
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return Plain(md), whole
}

// plainOneLine 同 plainSummary，但各行以空格连成一行（适合「发言人：内容」这类单行摘要）。
func plainOneLine(md string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	return cutRunes(strings.Join(plainLines(md), " "), maxRunes)
}

// cutRunes 把 s 截到至多 n 个字符：超出时保留前 n-1 个字符（去掉尾部空白）并接 "…"。
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)[:max(n-1, 0)]
	return strings.TrimRight(string(r), " ") + "…"
}

// endWithEllipsis 让已截断的摘要以 "…" 结尾且不超过 maxRunes 个字符。
func endWithEllipsis(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) >= maxRunes {
		r = r[:max(maxRunes-1, 0)]
	}
	return strings.TrimRight(string(r), " ") + "…"
}

// plainLines 返回 Markdown 的纯文本行（每行已折叠空白、去掉空行）。
func plainLines(md string) []string {
	return renderLines(md, false)
}

// 只有完成结论优先取正文；提问、主线消息和 GitHub 事件仍原样转纯文本。
func conclusionLines(md string) []string {
	return renderLines(md, true)
}

func renderLines(md string, prose bool) []string {
	if strings.TrimSpace(md) == "" {
		return nil
	}
	src := []byte(md)
	root := mdParser.Parse(gmtext.NewReader(src))
	w := plainWriter{src: src, prose: prose}
	w.block(root, "")
	if prose && len(w.lines) == 0 {
		// 整篇只有图表或代码时，在同一棵树上按原规则取摘要。
		w.prose = false
		w.block(root, "")
	}
	return w.lines
}

type plainWriter struct {
	src   []byte
	lines []string
	prose bool
}

// emit 把一段可能含换行的文字按行加入结果；prefix 只加在第一行非空行前（列表标记）。
func (w *plainWriter) emit(s, prefix string) {
	for l := range strings.SplitSeq(s, "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" {
			continue
		}
		w.lines = append(w.lines, prefix+l)
		prefix = ""
	}
}

// block 转换块级节点；prefix 是尚未用掉的列表标记（列表项的第一个块用它）。
func (w *plainWriter) block(n ast.Node, prefix string) {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock, *ast.Heading:
		w.emit(w.inline(n), prefix)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		if !w.prose {
			w.code(n, prefix)
		}
	case *ast.HTMLBlock, *ast.ThematicBreak:
	case *ast.List:
		num := n.Start
		for item := n.FirstChild(); item != nil; item = item.NextSibling() {
			marker := "• "
			if n.IsOrdered() {
				marker = strconv.Itoa(num) + ". "
				num++
			}
			w.children(item, marker)
		}
	case *east.Table:
		if w.prose {
			return
		}
		for row := n.FirstChild(); row != nil; row = row.NextSibling() {
			var cells []string
			for c := row.FirstChild(); c != nil; c = c.NextSibling() {
				if v := strings.Join(strings.Fields(w.inline(c)), " "); v != "" {
					cells = append(cells, v)
				}
			}
			w.emit(strings.Join(cells, " · "), "")
		}
	default:
		w.children(n, prefix)
	}
}

// children 依次转换子块；prefix 只交给第一个产生了行的子块。
func (w *plainWriter) children(n ast.Node, prefix string) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		before := len(w.lines)
		w.block(c, prefix)
		if len(w.lines) > before {
			prefix = ""
		}
	}
}

// code 只留代码块第一行非空内容，后面还有内容时以 " …" 结尾。
func (w *plainWriter) code(n ast.Node, prefix string) {
	lines := n.Lines()
	first := ""
	more := false
	for i := range lines.Len() {
		seg := lines.At(i)
		l := strings.TrimSpace(string(seg.Value(w.src)))
		if l == "" {
			continue
		}
		if first == "" {
			first = l
			continue
		}
		more = true
		break
	}
	if more {
		first += " …"
	}
	w.emit(first, prefix)
}

// inline 返回行内内容的纯文本（软换行与硬换行都是 "\n"）。
func (w *plainWriter) inline(n ast.Node) string {
	var b strings.Builder
	w.inlineTo(&b, n)
	return b.String()
}

func (w *plainWriter) inlineTo(b *strings.Builder, n ast.Node) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			b.Write(unescape(c.Segment.Value(w.src)))
			if c.SoftLineBreak() || c.HardLineBreak() {
				b.WriteByte('\n')
			}
		case *ast.String:
			b.Write(c.Value)
		case *ast.CodeSpan:
			for t := c.FirstChild(); t != nil; t = t.NextSibling() {
				if s, ok := t.(*ast.Text); ok {
					b.Write(s.Segment.Value(w.src))
				}
			}
		case *ast.AutoLink:
			b.WriteString(strings.TrimPrefix(string(c.Label(w.src)), "oryn://"))
		case *ast.Image:
			if w.prose {
				continue
			}
			alt := strings.TrimSpace(w.inline(c))
			if alt == "" {
				alt = targetName(string(c.Destination))
			}
			b.WriteString(alt)
		case *ast.Link:
			label := w.inline(c)
			if strings.TrimSpace(label) == "" {
				if w.prose && c.HasChildren() {
					continue // 只有图片的链接不应留下目标地址。
				}
				label = string(c.Destination)
			}
			b.WriteString(label)
		case *ast.RawHTML:
		case *east.TaskCheckBox:
			if c.IsChecked {
				b.WriteString("☑ ")
			} else {
				b.WriteString("☐ ")
			}
		default:
			w.inlineTo(b, c)
		}
	}
}

// unescape 去掉反斜杠转义并解析字符实体（`\*` → `*`、`&amp;` → `&`）。
func unescape(v []byte) []byte {
	return util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
}

// targetName 取链接目标的文件名（去掉查询串与锚点）。
func targetName(target string) string {
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		target = target[:i]
	}
	if target = strings.TrimRight(target, "/"); target == "" {
		return ""
	}
	return path.Base(target)
}
