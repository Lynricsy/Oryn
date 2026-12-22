package embedref

import (
	"slices"
	"strings"
	"testing"
)

// Link 写出的目标再被解析出来必须逐字相同：文件名里的特殊字符不能让主人看到一条坏链接。
func TestLinkRoundTrip(t *testing.T) {
	for _, name := range []string{
		"a.png", "报告 #1.pdf", "a) b(.md", "a>b<c.txt", `back\slash\*.txt`, "x&amp;y.csv", "&copy;.png", "[1]!`c`.svg", "a?b=1.mp4", "$$IMG1$$.txt", "尾\\",
	} {
		target := "~/library/shared/afl_1/" + name
		md := Link(name, target)
		if got := LinkTargets("看 " + md + " 完"); !slices.Equal(got, []string{target}) {
			t.Errorf("Link(%q) = %s，解析得 %q", name, md, got)
		}
		_, _, media := MediaOfName(name)
		if strings.HasPrefix(md, "!") != media {
			t.Errorf("Link(%q) = %s，媒体用图片语法、其余用链接", name, md)
		}
	}
}

func TestMessageLinkTargets(t *testing.T) {
	line := []byte(`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"![a](x.png) [b](y.pdf) ` + "`[c](z.pdf)`" + `"}]}}`)
	if got := MessageLinkTargets(line); !slices.Equal(got, []string{"x.png", "y.pdf"}) {
		t.Errorf("MessageLinkTargets = %q", got)
	}
	if got := MessageTargets(line); !slices.Equal(got, []string{"x.png"}) {
		t.Errorf("MessageTargets = %q", got)
	}
	if got := MessageLinkTargets([]byte(strings.Replace(string(line), "assistant", "user", 1))); got != nil {
		t.Errorf("用户消息 = %q", got)
	}
}
