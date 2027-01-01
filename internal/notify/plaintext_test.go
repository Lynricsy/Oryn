package notify

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestPlainSummaryMarkdown(t *testing.T) {
	cases := []struct {
		name, md, want string
	}{
		{"行内强调与代码", "主人，✅ **PR #55 已合并**，提交 `61388fcc`，~~旧方案~~ *已废弃*", "主人，✅ PR #55 已合并，提交 61388fcc，旧方案 已废弃"},
		{"链接与图片", "见 [PR #57](https://github.com/x/y/pull/57) 与 ![](https://a.b/c/shot.png?x=1) ![截图](a.png)", "见 PR #57 与 shot.png 截图"},
		{"站内引用 autolink", "打开 <oryn://thread/T-1> 或 <https://a.b>", "打开 thread/T-1 或 https://a.b"},
		{"标题、段落与软换行", "# 结果\n\n第一行\n第二行\n\n> 引用", "结果\n第一行\n第二行\n引用"},
		{"列表", "- **版本**：已升级\n- 卡 #2\n  1. 子项\n\n3. 三\n4. 四", "• 版本：已升级\n• 卡 #2\n1. 子项\n3. 三\n4. 四"},
		{"任务列表", "- [ ] 待办\n- [x] 完成", "• ☐ 待办\n• ☑ 完成"},
		{"表格", "| 项目 | 状态 |\n|---|---|\n| main | `211ee80` |\n| 上游 | |", "项目 · 状态\nmain · 211ee80\n上游"},
		{"代码块只留首行", "运行：\n\n```bash\n\ngo test ./...\ngo vet ./...\n```\n\n```\nonly\n```", "运行：\ngo test ./... …\nonly"},
		{"转义与实体", `1\*2 &amp; 3 \[x\]`, "1*2 & 3 [x]"},
		{"HTML 与分隔线丢弃", "前<br>后\n\n---\n\n<div>块</div>\n\n尾", "前后\n尾"},
		{"空白折叠", "a    b\t c  ", "a b c"},
		{"空", "  \n ", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, plainSummary(c.md, 300), "plainSummary(%q)", c.md)
		})
	}
}

func TestResultExcerptProse(t *testing.T) {
	const table = "| 名字 | 断点续传 |\n|---|---|\n| 甲 | 支持 |"
	for _, c := range []struct{ name, md, want string }{
		{"流程图居中", "滚到底再取。\n\n![改完的首页](home.png)\n\n```mermaid\nflowchart LR\nA --> B\n```\n\n改的是 `src/list.ts`。", "滚到底再取。 改的是 src/list.ts。"},
		{"仅代码块", "```bash\ngo test ./...\ngo vet ./...\n```", "go test ./... …"},
		{"开头图片", "![原界面](a.png) 见 [上线说明](release.md)。", "见 上线说明。"},
		{"表格接正文", table + "\n\n断线后从上次的位置继续。", "断线后从上次的位置继续。"},
		{"仅表格", table, "名字 · 断点续传 甲 · 支持"},
		{"仅图片", "![完成截图](ok.png)", "完成截图"},
		{"带链接的图片", "[![图预览](p.png)](full.png)\n\n修好了。", "修好了。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ResultExcerpt(c.md)
			t.Logf("摘要：%s", got)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestPlainSummaryTruncatesByLine(t *testing.T) {
	long := strings.Repeat("长", 50)
	cases := []struct {
		name, md string
		max      int
		want     string
	}{
		{"整行放得下", "一\n二\n三", 5, "一\n二\n三"},
		{"剩余太少：上一行以省略号收尾", "第一行内容\n" + long, 10, "第一行内容…"},
		{"剩余足够：截半行", "短\n" + long, 20, "短\n" + strings.Repeat("长", 17) + "…"},
		{"首行超长", long, 10, strings.Repeat("长", 9) + "…"},
		{"上一行已占满", "一二三四五\n六", 5, "一二三四…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := plainSummary(c.md, c.max)
			assert.Equal(t, c.want, got)
			assert.LessOrEqual(t, utf8.RuneCountInString(got), c.max)
		})
	}
}

func TestPlainOneLine(t *testing.T) {
	assert.Equal(t, "标题 • 甲 • 乙", plainOneLine("## 标题\n- 甲\n- **乙**", 100))
	assert.Equal(t, "标题 •…", plainOneLine("## 标题\n- 甲\n- **乙**", 5))
}
