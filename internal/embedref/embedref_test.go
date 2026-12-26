package embedref

import (
	"slices"
	"testing"
)

func TestTargets(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"plain", "看图：![截图](/tmp/a.png) 完", []string{"/tmp/a.png"}},
		{"several", "![a](x.png)\n\n![b](y.mp4)", []string{"x.png", "y.mp4"}},
		{"angle with spaces", "![a](<my shot.png>)", []string{"my shot.png"}},
		{"double quoted title", `![a](a.png "标题")`, []string{"a.png"}},
		{"single quoted title", `![a](a.png 'title')`, []string{"a.png"}},
		{"paren title", `![a](a.png (title))`, []string{"a.png"}},
		{"quote without space is part of target", `![a](a.png"t")`, []string{`a.png"t"`}},
		{"escaped paren", `![a](a\)b.png)`, []string{"a)b.png"}},
		{"balanced parens", `![a](shot(1).png)`, []string{"shot(1).png"}},
		{"entity", `![a](a&amp;b.png)`, []string{"a&b.png"}},
		{"nested brackets in alt", `![a [b] c](x.png)`, []string{"x.png"}},
		{"link inside alt", `![see [it](u)](x.png)`, []string{"x.png"}},
		{"escaped bang", `\![a](x.png)`, nil},
		{"not image link", `[a](x.png)`, nil},
		{"reference style", "![a][r]\n\n[r]: x.png", nil},
		{"empty target", `![a]()`, nil},
		{"space in raw target", `![a](a b.png)`, nil},
		{"inline code", "用 `![a](x.png)` 这样写", nil},
		{"double backtick code", "``a ` ![a](x.png)`` 然后 ![b](y.png)", []string{"y.png"}},
		{"unclosed backtick literal", "a ` ![b](y.png)", []string{"y.png"}},
		{"backtick fence", "```md\n![a](x.png)\n```\n![b](y.png)", []string{"y.png"}},
		{"tilde fence", "~~~\n![a](x.png)\n~~~\n![b](y.png)", []string{"y.png"}},
		{"longer fence needs longer close", "````\n```\n![a](x.png)\n````\n![b](y.png)", []string{"y.png"}},
		{"tilde not closed by backticks", "~~~\n```\n![a](x.png)\n", nil},
		{"unclosed fence runs to end", "```\n![a](x.png)", nil},
		{"fence in list", "- ```\n  ![a](x.png)\n  ```\n- ![b](y.png)", []string{"y.png"}},
		{"fence in quote", "> ```\n> ![a](x.png)\n> ```", nil},
		{"code span not across paragraphs", "a `b\n\n![c](z.png) `", []string{"z.png"}},
		{"newline before title", "![a](x.png\n\"t\")", []string{"x.png"}},
		{"multiline alt", "![a\nb](x.png)", []string{"x.png"}},
		{"duplicates kept", "![a](x.png) ![b](x.png)", []string{"x.png", "x.png"}},
		{"url target", "![a](https://e.com/a.png)", []string{"https://e.com/a.png"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Targets(tc.text); !slices.Equal(got, tc.want) {
				t.Errorf("Targets(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestMediaOf(t *testing.T) {
	tests := []struct {
		target   string
		wantMime string
		wantKind Kind
		wantOK   bool
	}{
		{"a.PNG", "image/png", Image, true},
		{"/x/a.jpeg", "image/jpeg", Image, true},
		{"a.svg", "image/svg+xml", Image, true},
		{"a.mov?raw=1", "video/quicktime", Video, true},
		{"a.webm#t=3", "video/webm", Video, true},
		{"a.m4a", "audio/mp4", Audio, true},
		{"a.oga", "audio/ogg", Audio, true},
		{"file:///tmp/a%20b.mp3", "audio/mpeg", Audio, true},
		{"file://localhost/tmp/a.png", "image/png", Image, true},
		{"file://other/tmp/a.png", "", "", false},
		{"https://e.com/a.png", "", "", false},
		{"data:image/png;base64,AAAA", "", "", false},
		{"blob:sha256:ab.png", "", "", false},
		{"oryn://thread/x.png", "", "", false},
		{"a.txt", "", "", false},
		{"a.png/", "", "", false},
		{"a?b.png", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range tests {
		mime, kind, ok := MediaOf(tc.target)
		if mime != tc.wantMime || kind != tc.wantKind || ok != tc.wantOK {
			t.Errorf("MediaOf(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.target, mime, kind, ok, tc.wantMime, tc.wantKind, tc.wantOK)
		}
	}
}

func TestKindOfMIME(t *testing.T) {
	for mime, want := range map[string]Kind{"video/mp4": Video, "audio/opus": Audio, "image/svg+xml": Image} {
		if k, ok := KindOfMIME(mime); !ok || k != want {
			t.Errorf("KindOfMIME(%q) = (%q, %v), want %q", mime, k, ok, want)
		}
	}
	for _, mime := range []string{"text/html", "VIDEO/MP4", "video/mp4; codecs=x", ""} {
		if _, ok := KindOfMIME(mime); ok {
			t.Errorf("KindOfMIME(%q) ok, want rejected", mime)
		}
	}
}

func TestResolve(t *testing.T) {
	const home, cwd = "/home/u", "/home/u/repo"
	tests := []struct {
		target, home, cwd string
		want              string
		wantOK            bool
	}{
		{"/tmp/../tmp/a.png", home, cwd, "/tmp/a.png", true},
		{"~/a.png", home, cwd, "/home/u/a.png", true},
		{"~", home, cwd, "/home/u", true},
		{"~/a.png", "", cwd, "", false},
		{"docs/a.png#frag", home, cwd, "/home/u/repo/docs/a.png", true},
		{"../x/a.png?q", home, cwd, "/home/u/x/a.png", true},
		{"a.png", home, "", "", false},
		{"a.png", home, "rel", "", false},
		{"file:///tmp/a%20b.png", home, cwd, "/tmp/a b.png", true},
		{"file:a.png", home, cwd, "", false},
		{"http://e.com/a.png", home, cwd, "", false},
		{"~user/a.png", home, cwd, "/home/u/repo/~user/a.png", true},
		{"a\x00.png", home, cwd, "", false},
	}
	for _, tc := range tests {
		got, ok := Resolve(tc.target, tc.home, tc.cwd)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("Resolve(%q, %q, %q) = (%q, %v), want (%q, %v)", tc.target, tc.home, tc.cwd, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestSnapshotTargetsOfRecordings(t *testing.T) {
	result := func(tool, isError, details string) string {
		return `{"type":"message","message":{"role":"toolResult","toolName":"` + tool + `","isError":` + isError + `,"details":` + details + `}}`
	}
	const rec = `{"path":"/home/user/recordings/a.mp4","bytes":9}`
	tests := []struct {
		name string
		line string
		want []string
	}{
		{"stop", result("desktop_record", "false", rec), []string{"/home/user/recordings/a.mp4"}},
		{"start has no path", result("desktop_record", "false", `{}`), nil},
		{"failed stop", result("desktop_record", "true", rec), nil},
		{"xdev dispatch", result("write", "false", `{"xdev":{"tool":"desktop_record","inner":`+rec+`}}`), []string{"/home/user/recordings/a.mp4"}},
		{"bash tool command", result("bash", "false", `{"toolCommands":[{"tool":"read","inner":{"path":"/etc/b.mp4"}},{"tool":"desktop_record","inner":`+rec+`}]}`), []string{"/home/user/recordings/a.mp4"}},
		{"recording inside a failed script", result("bash", "true", `{"toolCommands":[{"tool":"grep","exitCode":0,"inner":{"path":["a","b"]}},{"tool":"desktop_record","exitCode":0,"inner":`+rec+`}]}`), []string{"/home/user/recordings/a.mp4"}},
		{"failed stop inside a script", result("bash", "false", `{"toolCommands":[{"tool":"desktop_record","exitCode":1,"inner":`+rec+`}]}`), nil},
		{"other tool with a path", result("read", "false", `{"path":"/x/a.mp4","note":"desktop_record"}`), nil},
		{"assistant text", `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"![a](a.png)"}]}}`, []string{"a.png"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SnapshotTargets([]byte(tc.line)); !slices.Equal(got, tc.want) {
				t.Errorf("SnapshotTargets(%s) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestMessageTargets(t *testing.T) {
	tests := []struct {
		name string
		line string
		want []string
	}{
		{"assistant text blocks", `{"type":"message","id":"a","message":{"role":"assistant","content":[{"type":"thinking","thinking":"![t](t.png)"},{"type":"text","text":"![a](a.png) ![b](b.mp4)"},{"type":"text","text":"![a](a.png)"}]}}`, []string{"a.png", "b.mp4"}},
		{"user message", `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"![a](a.png)"}]},"x":"assistant"}`, nil},
		{"string content", `{"type":"message","message":{"role":"assistant","content":"![a](a.png)"}}`, nil},
		{"not a message", `{"type":"custom_message","message":{"role":"assistant","content":[{"type":"text","text":"![a](a.png)"}]}}`, nil},
		{"tool call args", `{"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","arguments":{"x":"![a](a.png)"}}]}}`, nil},
		{"invalid json", `{"type":"message","assistant" ![`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MessageTargets([]byte(tc.line)); !slices.Equal(got, tc.want) {
				t.Errorf("MessageTargets = %q, want %q", got, tc.want)
			}
		})
	}
}
