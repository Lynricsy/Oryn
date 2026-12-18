package artifacts

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// mdImageRe 找出 Markdown 的行内图片引用 `![alt](目标`。
var mdImageRe = regexp.MustCompile(`!\[[^\]]*\]\(([^)\s]+)`)

// validateDocument 校验文档 artifact：文件集合与图片（checkDocumentFiles）；document.md 是 UTF-8；行内图片引用的
// 本地路径都在这个版本里（围栏代码块里的不算）。
func validateDocument(files map[string][]byte) []Problem {
	const entry = EntryDocument
	var ps problems
	checkDocumentFiles(files, &ps)
	md, ok := files[entry]
	if !ok {
		return ps
	}
	if !utf8.Valid(md) {
		ps.add(entry, "不是合法的 UTF-8；用 UTF-8 编码重写。")
		return ps
	}
	fence := ""
	for i, line := range strings.Split(string(md), "\n") {
		if marker := fenceMarker(line); marker != "" {
			switch {
			case fence == "":
				fence = marker
			case marker[0] == fence[0] && len(marker) >= len(fence) && strings.Trim(strings.TrimSpace(line), marker[:1]) == "":
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		for _, m := range mdImageRe.FindAllStringSubmatch(line, -1) {
			target := m[1]
			lower := strings.ToLower(target)
			if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "data:") {
				continue
			}
			if p := localRef(target); p == entry || !hasFile(files, p) {
				ps.add(entry+":"+strconv.Itoa(i+1), "图片 %s 不在这个版本里；把图片放进 images/ 一起写入，或改成版本里已有的路径。", target)
			}
		}
	}
	return ps
}

// checkDocumentFiles 检查文档 artifact 的文件集合：入口必须在；其余文件只能是 images/ 下的 png、jpg、jpeg、gif，
// 且文件头与扩展名一致。
func checkDocumentFiles(files map[string][]byte, ps *problems) {
	checkEntry(EntryDocument, files, ps)
	for _, p := range extraFiles(EntryDocument, files) {
		want, ok := imageExts[strings.ToLower(path.Ext(p))]
		if !strings.HasPrefix(p, imagesDir) || !ok {
			ps.add(p, "文档 artifact 只能有 %s 与 images/ 下的 png、jpg、gif 图片；去掉这个文件，或把图片挪到 images/ 下。", EntryDocument)
			continue
		}
		switch got := sniffImage(files[p]); got {
		case want:
		case "":
			ps.add(p, "扩展名是 %s，但文件内容不是 %s 图片。", path.Ext(p), want)
		default:
			ps.add(p, "扩展名是 %s，但文件内容是 %s 图片；把扩展名改成与内容一致。", path.Ext(p), got)
		}
	}
}

func hasFile(files map[string][]byte, p string) bool {
	_, ok := files[p]
	return ok
}

// fenceMarker 返回行首（最多 3 个空格缩进）的围栏代码块标记（``` 或 ~~~ 的连续串）；不是围栏行返回空串。
func fenceMarker(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 {
		return ""
	}
	c := trimmed[0]
	if c != '`' && c != '~' {
		return ""
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == c {
		n++
	}
	if n < 3 {
		return ""
	}
	return trimmed[:n]
}

// localRef 把图片引用的目标规整成版本里的路径：去掉尖括号、开头的 ./、查询串与片段，再做百分号解码。
func localRef(target string) string {
	t := strings.TrimSuffix(strings.TrimPrefix(target, "<"), ">")
	t = strings.TrimPrefix(t, "./")
	if i := strings.IndexAny(t, "?#"); i >= 0 {
		t = t[:i]
	}
	if u, err := url.PathUnescape(t); err == nil {
		t = u
	}
	return t
}

// guideDocument 是 document 主题。
const guideDocument = `# 文档 artifact

文档是一份 Markdown，Oryn 用内置的查看器显示，用户可以直接在里面改文字，也能导出成 Word 或 Markdown。

## 创建与修改

- create_artifact 带 type: "document"，files 里给 document.md（入口文件）；不要给 html。
- 图片放在 images/ 下（只收 .png、.jpg、.jpeg、.gif，文件内容必须与扩展名一致；不收 SVG），在 document.md 里用相对路径引用：![图表](images/chart.png)。引用的图片必须在同一个版本里。http(s) 图片显示不出来（沙箱只放行少数 CDN），不要用。
- 文档 artifact 里只能有 document.md 与 images/ 下的图片，别的文件会被拒。
- 改文字时先 read_artifact（缺省读 document.md），再用 update_artifact 的 edits（缺省改 document.md）或 files 整个替换 document.md，带上 baseVersion。
- 用户在查看器里改过的文字会成为新版本（作者是用户）；改之前一定先读最新版本。

## 能显示的 Markdown

文档与对话里的 Markdown 是同一套渲染。

- 基础：标题（# 到 ######）、段落、强调（*斜体*、**加粗**）、~~删除线~~、` + "`行内代码`" + `、链接、有序列表、无序列表、任务列表（- [ ] / - [x]）、引用（>）、表格（GFM 管道表格）、分隔线（---）、图片。
- 代码块：围栏代码块带语言名会高亮；` + "```" + `diff 后面加路径（` + "```" + `diff src/app.ts）时路径显示成代码块标题。
- 富块：写法是 :::name 标题 开头、单独一行 ::: 结尾，块里照常写 Markdown。块里再嵌块时，外层用更多冒号（::::tabs 包 :::tab）。名字：
  - note、tip、important、warning、caution、insight：告示框（说明、提示、重点、警告、危险、洞见）。
  - details：折叠块，标题是摘要，点开才看到内容。
  - tabs 包若干 tab：标签页，每个 tab 的标题是标签名。
  - columns 包若干 column：并排分栏。
  - cards 包若干 card：卡片网格。
  - steps：步骤，块里写列表，每项一步；列表项开头的 [x] / [ ] 标出已完成 / 未完成。
  - stats：数字卡片，块里写列表，每项「值 · 说明」或「前 → 后 · 说明」。
  - tree：目录树，块里写嵌套列表，目录以 / 结尾。
- GitHub 告示：> [!NOTE]、> [!TIP]、> [!IMPORTANT]、> [!WARNING]、> [!CAUTION] 开头的引用显示成告示框。
- 脚注：正文写 [^1]，文末写 [^1]: 脚注内容。
- 数学：行内 $…$，独立一段 $$…$$，用 KaTeX 排版（LaTeX 语法）。
- 图：` + "```" + `mermaid 代码块显示成流程图、时序图等。
- 行内 HTML：只认 <kbd>（按键，如 <kbd>Ctrl</kbd>+<kbd>C</kbd>）与 <mark>（高亮）。
- 开头的 YAML frontmatter（--- 包起来的一段）显示成字段表。
- 标题自动带锚点，用 [见上文](#标题文字) 链到某一节。

不显示：其它原生 HTML（会被忽略）。需要更自由的版式时做成普通页面 artifact。

导出 Word 时，富块变成带标签的段落，数学公式与 mermaid 图以源码导出，脚注编号后列在文末。

## 写作建议

- 用一个 # 一级标题开头，下面用 ## 分节；段落不要太长。
- 表格的每一行列数一致；代码块写上语言名（` + "```" + `go、` + "```" + `ts）。
- 富块用来分层，不要每段都套；告示框只放真正要提醒的话。
- 每个 ::: 块都要闭合：结尾行的冒号数与开块行相同。没闭合的块会一直延伸到文末；写入结果会带 warnings 指出开块行，也可以用 check_artifact 检查。
`
