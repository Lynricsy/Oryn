package artifacts

import (
	"fmt"
	"regexp"
	"strings"
)

// 富块（`:::name 标题` … `:::`）的开块行与关块行，与 Core `packages/tui/src/text/markdown/directives.ts`、
// 前端 `web/src/lib/markdown/vocabulary.ts` 同一套规则：缩进至多 3 格、至少 3 个冒号。名字后只能是行尾、空格、
// 制表符或 `[`（RE2 没有前瞻；名字是贪婪匹配，短一截时下一个字符是名字字符，不在这个集合里，所以等价）。
var (
	directiveOpenerRe = regexp.MustCompile(`^ {0,3}(:{3,})[ \t]*([A-Za-z][A-Za-z0-9-]*)(?:[ \t\[]|$)`)
	directiveCloserRe = regexp.MustCompile(`^ {0,3}(:{3,})[ \t]*$`)
)

// directiveNames 是富块词汇（小写名字与别名）；只有它们在顶层开块。
var directiveNames = map[string]bool{
	"note": true, "tip": true, "important": true, "warning": true, "caution": true, "insight": true,
	"details": true, "tabs": true, "tab": true, "columns": true, "column": true, "steps": true,
	"stats": true, "tree": true, "cards": true, "card": true,
	"info": true, "hint": true, "warn": true, "danger": true, "error": true, "fold": true,
	"timeline": true, "metrics": true, "grid": true,
}

// openDirective 是一个没有闭合的富块：Line 是开块行的行号（从 1 起），Opener 是开块行的写法（冒号加名字，如 `:::tabs`）。
type openDirective struct {
	Line   int
	Opener string
}

// warning 是给 agent 看的一句话（写入结果的 warnings 与 check_artifact 的问题行）。
func (d openDirective) warning() string {
	colons := d.Opener[:strings.LastIndexByte(d.Opener, ':')+1]
	return fmt.Sprintf("%s:%d：「%s」没有闭合，块会一直延伸到文末；在块末尾加一行与开块行冒号数相同的 %s。",
		EntryDocument, d.Line, d.Opener, colons)
}

// unclosedDirectives 扫描 document.md，返回没有闭合的富块。顶层只有词汇里的名字开块；围栏代码里的行一律是代码。
// 块体里任何名字的开块行都入栈（免得它的关块行被当成外层的），关块行按 closedIndex 关掉对应的层；关到块自己时
// 块结束。文末仍没关的块延伸到文末，就是没有闭合（它吞掉了之后的全部内容，所以至多一个）。
func unclosedDirectives(md string) []openDirective {
	lines := strings.Split(md, "\n")
	fence := ""
	var open []int // 当前块的冒号数栈，外层在前；空表示在顶层
	var block openDirective
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if fence != "" {
			if closesFence(line, fence) {
				fence = ""
			}
			continue
		}
		if f := fenceOpener(line); f != "" {
			fence = f
			continue
		}
		if open == nil {
			if m := directiveOpenerRe.FindStringSubmatch(line); m != nil && directiveNames[strings.ToLower(m[2])] {
				open = []int{len(m[1])}
				block = openDirective{Line: i + 1, Opener: m[1] + m[2]}
			}
			continue
		}
		if m := directiveCloserRe.FindStringSubmatch(line); m != nil {
			switch at := closedIndex(open, len(m[1])); {
			case at == 0:
				open = nil
			case at > 0:
				open = open[:at]
			}
			continue
		}
		if m := directiveOpenerRe.FindStringSubmatch(line); m != nil {
			open = append(open, len(m[1]))
		}
	}
	if open == nil {
		return nil
	}
	return []openDirective{block}
}

// closedIndex 是 colons 个冒号的关块行关掉的那一层在 open（冒号数，外层在前）里的下标：最内层冒号数相同的，
// 没有就取最内层冒号更少的；都没有时 -1。
func closedIndex(open []int, colons int) int {
	for i := len(open) - 1; i >= 0; i-- {
		if open[i] == colons {
			return i
		}
	}
	for i := len(open) - 1; i >= 0; i-- {
		if open[i] < colons {
			return i
		}
	}
	return -1
}

// fenceOpener 返回这一行打开的围栏代码的标记；反引号围栏的信息串里不能再有反引号。不是围栏开头时返回空串。
func fenceOpener(line string) string {
	marker := fenceMarker(line)
	if marker == "" || marker[0] == '`' && strings.Contains(line[strings.Index(line, marker)+len(marker):], "`") {
		return ""
	}
	return marker
}

// closesFence 报告 line 是否关闭 fence：同一字符、长度不少于开头、其后只有空格与制表符。
func closesFence(line, fence string) bool {
	marker := fenceMarker(line)
	if marker == "" || marker[0] != fence[0] || len(marker) < len(fence) {
		return false
	}
	return strings.Trim(line[strings.Index(line, marker)+len(marker):], " \t") == ""
}

// documentWarnings 是 document.md 里没闭合的富块的提示（写入结果的 warnings）；没有时为 nil。
func documentWarnings(md string) []string {
	var out []string
	for _, d := range unclosedDirectives(md) {
		out = append(out, d.warning())
	}
	return out
}
