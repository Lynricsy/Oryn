package crosscheck

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 退回去的话：给做的那边的模型看的，写和读放在一起。公开分享不发原文，只发读出来的意见（internal/share/checks.go）。

const backAsk = "Another model checked your work and found something to change. Fix each point below and nothing else, then say briefly what you did about each. If you are sure one of them is wrong, leave the code alone and say why.\n"

// backMessage 写出退回去的话。
func backMessage(checkID string, round int, v apigen.ThreadCheckVerdict, say string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s · round %d · automatic]\n"+backAsk, CheckMessagePrefix, checkID, round)
	writeItems(&b, v.Items)
	if say != "" {
		b.WriteString(ownerAdds + say + "\n")
	}
	return b.String()
}

func writeItems(b *strings.Builder, items []apigen.ThreadCheckItem) {
	for i, it := range items {
		fmt.Fprintf(b, "\n%d. %s", i+1, it.Title)
		if it.Path != nil {
			fmt.Fprintf(b, " (%s", *it.Path)
			if it.Line != nil {
				fmt.Fprintf(b, ":%d", *it.Line)
			}
			b.WriteByte(')')
		}
		if it.Detail != "" {
			b.WriteString("\n   " + strings.ReplaceAll(it.Detail, "\n", "\n   "))
		}
		b.WriteByte('\n')
	}
}

var (
	backHead = regexp.MustCompile(`^\[Oryn check (\S+) · round \d+ · automatic\]\n`)
	backPath = regexp.MustCompile(`^(.*?) \((\S*[./]\S*?)(?::(\d+))?\)$`)
)

// ParseBack 从退回去的话读出是哪一遍检查、列了哪几条意见；不是退回去的话时 ok 为假。给模型的指令与主人补的话不在结果里。
func ParseBack(text string) (checkID string, items []apigen.ThreadCheckItem, ok bool) {
	m := backHead.FindStringSubmatch(text)
	if m == nil {
		return "", nil, false
	}
	list, _, _ := strings.Cut(strings.TrimPrefix(text[len(m[0]):], backAsk), ownerAdds)
	for _, line := range strings.Split(list, "\n") {
		if title, found := strings.CutPrefix(line, strconv.Itoa(len(items)+1)+". "); found {
			it := apigen.ThreadCheckItem{Title: title}
			if p := backPath.FindStringSubmatch(title); p != nil {
				it.Title, it.Path = p[1], &p[2]
				if n, err := strconv.Atoi(p[3]); err == nil {
					it.Line = &n
				}
			}
			items = append(items, it)
			continue
		}
		if detail, found := strings.CutPrefix(line, "   "); found && len(items) > 0 {
			it := &items[len(items)-1]
			if it.Detail != "" {
				it.Detail += "\n"
			}
			it.Detail += detail
		}
	}
	return m[1], items, true
}
