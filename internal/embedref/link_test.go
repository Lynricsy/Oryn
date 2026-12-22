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

func TestMatchesContent(t *testing.T) {
	const png, html = "\x89PNG\r\n\x1a\n", "<!doctype html><script>alert(1)</script>"
	ftyp := func(brand string) string { return "\x00\x00\x00\x18ftyp" + brand + "\x00\x00\x00\x00" }
	for _, tc := range []struct {
		mime, head string
		want       bool
	}{
		{"image/png", png, true},
		{"image/png", "\xff\xd8\xff\xe0", true}, // 扩展名写错的真图片
		{"image/avif", ftyp("avif"), true},
		{"image/png", html, false},
		{"image/png", ftyp("isom"), false},
		{"image/svg+xml", "<?xml version=\"1.0\"?>\n<svg xmlns=\"x\"/>", true},
		{"image/svg+xml", html, false},
		{"video/mp4", ftyp("isom"), true},
		{"video/quicktime", ftyp("qt  "), true},
		{"video/quicktime", "\x00\x00\x00\x08wide\x00\x00\x00\x00", true},
		{"video/webm", "\x1a\x45\xdf\xa3\x01", true},
		{"video/mp4", html, false},
		{"video/mp4", ftyp("avif"), false},
		{"video/mp4", "", false},
		{"audio/mpeg", "\xff\xfb\x90\x00", true},
		{"audio/mpeg", "ID3\x03", true},
		{"audio/wav", "RIFF\x00\x00\x00\x00WAVEfmt ", true},
		{"audio/flac", "fLaC", true},
		{"audio/ogg", "OggS", true},
		{"audio/mpeg", html, false},
		{"text/html", html, false},
	} {
		if got := MatchesContent(tc.mime, []byte(tc.head)); got != tc.want {
			t.Errorf("MatchesContent(%s, %q) = %v", tc.mime, tc.head, got)
		}
	}
}
