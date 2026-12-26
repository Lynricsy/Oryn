package embedref

import (
	"encoding/json"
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
		{"a?b", "", "", false},
		{"a.html?img=b.png", "", "", false},
		{"clip%20a.mp4?t=1#x", "video/mp4", Video, true},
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

// 与 Web 的 embed-target.test.ts「localPaths」同一张表：两边的候选路径与顺序须一致。
func TestPaths(t *testing.T) {
	for target, want := range map[string][]string{
		"src/a.ts#L42":                 {"src/a.ts"},
		"out/兰音Reine%20-%20MV.mp4":     {"out/兰音Reine - MV.mp4", "out/兰音Reine%20-%20MV.mp4"},
		"out/%E5%85%B0%20a.png":        {"out/兰 a.png", "out/%E5%85%B0%20a.png"},
		"out/a%2520b.md":               {"out/a%20b.md", "out/a%2520b.md"},
		"out/100%.md":                  {"out/100%.md"},
		"out/100% a%20b.md":            {"out/100% a b.md", "out/100% a%20b.md"},
		"out/%ff%zz%00.md":             {"out/%ff%zz%00.md"},
		"out/a%23b%3Fc.md?raw=1#L4":    {"out/a#b?c.md", "out/a%23b%3Fc.md"},
		"out/第1集#2.mp4":                {"out/第1集#2.mp4", "out/第1集"},
		"docs/a.md#v1.2":               {"docs/a.md", "docs/a.md#v1.2"},
		"file:///tmp/a%20b.png?x#y":    {"/tmp/a b.png"},
		"file:///tmp/100%.png":         {"/tmp/100%.png"},
		"file://evil.example/a.png":    nil,
		"~/library/shared/x/a #1":      {"~/library/shared/x/a #1"},
		"~/library/shared/x/a%20b.mp4": {"~/library/shared/x/a b.mp4", "~/library/shared/x/a%20b.mp4"},
		"https://e.com/a%20b.png":      nil,
		"#a.b":                         nil,
	} {
		if got := Paths(target); !slices.Equal(got, want) {
			t.Errorf("Paths(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestResolve(t *testing.T) {
	const home, cwd = "/home/u", "/home/u/repo"
	tests := []struct {
		target, home, cwd string
		want              []string
	}{
		{"/tmp/../tmp/a.png", home, cwd, []string{"/tmp/a.png"}},
		{"~/a.png", home, cwd, []string{"/home/u/a.png"}},
		{"~", home, cwd, []string{"/home/u"}},
		{"~/a.png", "", cwd, nil},
		{"docs/a.png#frag", home, cwd, []string{"/home/u/repo/docs/a.png"}},
		{"../x/a%20b.png?q", home, cwd, []string{"/home/u/x/a b.png", "/home/u/x/a%20b.png"}},
		{"a.png", home, "", nil},
		{"a.png", home, "rel", nil},
		{"file:///tmp/a%20b.png", home, cwd, []string{"/tmp/a b.png"}},
		{"file:a.png", home, cwd, nil},
		{"http://e.com/a.png", home, cwd, nil},
		{"~user/a.png", home, cwd, []string{"/home/u/repo/~user/a.png"}},
		{"a\x00.png", home, cwd, nil},
	}
	for _, tc := range tests {
		if got := Resolve(tc.target, tc.home, tc.cwd); !slices.Equal(got, tc.want) {
			t.Errorf("Resolve(%q, %q, %q) = %q, want %q", tc.target, tc.home, tc.cwd, got, tc.want)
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

func TestAskTargets(t *testing.T) {
	ask := func(name, html string) string {
		args, _ := json.Marshal(map[string]string{"html": html})
		return `{"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","name":"` + name + `","arguments":` + string(args) + `}]}}`
	}
	html := `<p>看 ![图](b.png)</p><IMG SRC="docs/a.png" alt="x"><img src="https://e.com/w.png"><img src="data:image/png;base64,AA"><video><source src="~/v.mp4"></video><img src=docs/a.png>`
	if got, want := AskTargets([]byte(ask("ask", html))), []string{"b.png", "docs/a.png", "~/v.mp4"}; !slices.Equal(got, want) {
		t.Errorf("AskTargets = %q, want %q", got, want)
	}
	if got := AskTargets([]byte(ask("render_html", html) + " ")); got != nil {
		t.Errorf("别的工具也取了：%q", got)
	}
	// 分享页按 SnapshotTargets 判断哪些快照公开：提问里的图片不在其中
	if got := SnapshotTargets([]byte(ask("ask", html))); got != nil {
		t.Errorf("SnapshotTargets = %q, want none", got)
	}
}
