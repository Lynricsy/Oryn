package transcript

import (
	"bytes"
	"html"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// ExportDocument 把私有导出的消息依次写入同一份 Markdown 或离线 HTML。
// 每段正文单独交给 goldmark，原始 HTML 不放行；折叠区由导出器自己生成。
type ExportDocument struct {
	out  *bytes.Buffer
	html bool
	role string
}

// NewExportDocument 写入文档头。下载后仍由文件内的 CSP 限制资源加载。
func NewExportDocument(out *bytes.Buffer, title string, asHTML bool) *ExportDocument {
	d := &ExportDocument{out: out, html: asHTML}
	title = oneLine(title)
	if asHTML {
		out.WriteString(`<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none';style-src 'unsafe-inline';base-uri 'none';form-action 'none'"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + html.EscapeString(title) + `</title><style>body{max-width:52rem;margin:auto;padding:2rem;font:1rem/1.6 system-ui;overflow-wrap:anywhere}pre{white-space:pre-wrap}summary{cursor:pointer}</style></head><body>`)
	}
	d.heading(1, title)
	return d
}

func (d *ExportDocument) heading(level int, text string) {
	if d.html {
		tag := "h2"
		if level == 1 {
			tag = "h1"
		}
		d.out.WriteString("<" + tag + ">" + html.EscapeString(text) + "</" + tag + ">\n")
	} else {
		d.out.WriteString(strings.Repeat("#", level) + " " + text + "\n\n")
	}
}

// Add 保留消息块顺序；结果单独折叠，范围从结果开始或多个工具并行时也不会丢失。
func (d *ExportDocument) Add(e Entry) error {
	r, ok := parseRaw(e)
	if !ok {
		return nil
	}
	bs := blocks(r.Content)
	switch r.Role {
	case "user":
		d.heading(2, "User")
		d.role = r.Role
		return d.body(blockText(bs))
	case "assistant":
		for _, b := range bs {
			if b.Type != "text" && b.Type != "toolCall" {
				continue
			}
			if d.role != r.Role {
				d.heading(2, "Assistant")
				d.role = r.Role
			}
			if b.Type == "toolCall" {
				label := strings.TrimSpace(oneLine(b.Name) + " " + toolSummary(b.Arguments))
				d.details(label, string(b.Arguments), "json")
			} else if err := d.body(b.Text); err != nil {
				return err
			}
		}
	case "toolResult":
		label := "Result"
		if r.IsError {
			label = "Error"
		}
		body := resultText(bs)
		n := 0
		for i := range body {
			if n == maxResultRunes {
				body = body[:i] + "\n… (truncated)"
				break
			}
			n++
		}
		d.details(label+": "+oneLine(r.ToolName), body, "text")
	}
	return nil
}

func (d *ExportDocument) body(text string) error {
	if d.html {
		return exportMarkdown.Convert([]byte(text), d.out)
	}
	d.out.WriteString(text)
	d.out.WriteString("\n\n")
	return nil
}

func (d *ExportDocument) details(label, value, language string) {
	d.out.WriteString("<details><summary>" + html.EscapeString(label) + "</summary>\n\n")
	if d.html {
		d.out.WriteString("<pre>" + html.EscapeString(value) + "</pre>")
	} else {
		fence := strings.Repeat("`", max(3, longestRun(value, '`')+1))
		d.out.WriteString(fence + language + "\n" + value + "\n" + fence)
	}
	d.out.WriteString("\n\n</details>\n\n")
}

// Close 补齐 HTML 尾部。
func (d *ExportDocument) Close() {
	if d.html {
		d.out.WriteString("</body></html>\n")
	}
}

// 离线文件只保留链接文字与图片替代文字，不写出 src 或 href。
type offlineLinks struct{}

func (offlineLinks) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	label := func(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if a, ok := n.(*ast.AutoLink); ok && entering {
			_, err := w.WriteString(html.EscapeString(string(a.Label(src))))
			return ast.WalkContinue, err
		}
		return ast.WalkContinue, nil
	}
	reg.Register(ast.KindLink, label)
	reg.Register(ast.KindImage, label)
	reg.Register(ast.KindAutoLink, label)
}

var exportMarkdown = goldmark.New(goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(offlineLinks{}, 100))))
