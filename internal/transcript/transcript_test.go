package transcript

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "重写 testdata 下的金文件")

// msg 构造 message 条目的 payload；content 可为字符串或块数组。
func msg(role string, content any, extra map[string]any) json.RawMessage {
	m := map[string]any{"role": role, "content": content}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(map[string]any{"type": "message", "message": m})
	return b
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func ids(es []Entry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.EntryID)
	}
	return out
}

func TestIsMainFile(t *testing.T) {
	assert.True(t, IsMainFile("2026-01-01_abc.jsonl"))
	assert.False(t, IsMainFile("2026-01-01_abc/sub.jsonl"))
	assert.False(t, IsMainFile("notes.txt"))
}

func TestActiveBranch(t *testing.T) {
	entries := []Entry{
		{Seq: 1, File: "a.jsonl", EntryID: "__title__", Type: "title"},
		{Seq: 2, File: "a.jsonl", EntryID: "__session__", Type: "session"},
		{Seq: 3, File: "a.jsonl", EntryID: "u1", Type: "message"},
		{Seq: 4, File: "a.jsonl", EntryID: "x1", ParentID: new("u1"), Type: "message"},
		{Seq: 5, File: "a.jsonl", EntryID: "x2", ParentID: new("u1"), Type: "message"},
		{Seq: 6, File: "a/sub.jsonl", EntryID: "s1", Type: "message"},
		{Seq: 7, File: "b.jsonl", EntryID: "v1", Type: "message"},
		{Seq: 8, File: "b.jsonl", EntryID: "v2", ParentID: new("v1"), Type: "message"},
		{Seq: 9, File: "b.jsonl", EntryID: "v3", ParentID: new("v1"), Type: "message"},
		{Seq: 10, File: "a.jsonl", EntryID: "x3", ParentID: new("x1"), Type: "message"}, // a 文件的最后一条：旧分支上的迟到条目
	}

	// 叶子在第一个文件：该文件从叶子回溯，b 文件从最后一条回溯；文件按首次出现顺序拼接。
	assert.Equal(t, []string{"u1", "x2", "v1", "v3"}, ids(ActiveBranch(entries, new("x2"))))
	// 叶子在第二个文件：a 文件从其最后一条（x3）回溯。
	assert.Equal(t, []string{"u1", "x1", "x3", "v1", "v2"}, ids(ActiveBranch(entries, new("v2"))))
	// 叶子未知 / 不存在：各文件都从最后一条回溯。
	assert.Equal(t, []string{"u1", "x1", "x3", "v1", "v3"}, ids(ActiveBranch(entries, nil)))
	assert.Equal(t, ids(ActiveBranch(entries, nil)), ids(ActiveBranch(entries, new("nope"))))
	// 明确的空分支（回退到根之前）：当前会话文件（最晚开始的 b）没有条目，更早的文件照常；旧条目仍在输入里可找回。
	assert.Equal(t, []string{"u1", "x1", "x3"}, ids(ActiveBranch(entries, new(""))))

	// 环：遇到已访问的 id 即停止。
	cyc := []Entry{
		{Seq: 1, File: "a.jsonl", EntryID: "c1", ParentID: new("c2")},
		{Seq: 2, File: "a.jsonl", EntryID: "c2", ParentID: new("c1")},
	}
	assert.Equal(t, []string{"c1", "c2"}, ids(ActiveBranch(cyc, nil)))
	// 断链：父不在本文件里即停止。
	broken := []Entry{
		{Seq: 1, File: "a.jsonl", EntryID: "r1"},
		{Seq: 2, File: "a.jsonl", EntryID: "r3", ParentID: new("gone")},
	}
	assert.Equal(t, []string{"r3"}, ids(ActiveBranch(broken, nil)))
	assert.Empty(t, ActiveBranch(nil, nil))
	assert.Empty(t, ActiveBranch(broken, new("")))

	// 旧文件末条写在活动分支之外（迟到的 model_usage，parentId 与 activeLeafId 不同）：按 activeLeafId 定该文件的叶子，同 Web 的 branchPath
	off := []Entry{
		{Seq: 1, File: "a.jsonl", EntryID: "u1", Type: "message"},
		{Seq: 2, File: "a.jsonl", EntryID: "x1", ParentID: new("u1"), Type: "message"},
		{Seq: 3, File: "a.jsonl", EntryID: "x2", ParentID: new("u1"), Type: "message"},
		{Seq: 4, File: "a.jsonl", EntryID: "m", ParentID: new("x1"), Type: "model_usage", Payload: json.RawMessage(`{"type":"model_usage","activeLeafId":"x2"}`)},
		{Seq: 5, File: "b.jsonl", EntryID: "v1", Type: "message"},
	}
	assert.Equal(t, []string{"u1", "x2", "v1"}, ids(ActiveBranch(off, new("v1"))))
	assert.Equal(t, []string{"u1", "x2", "v1"}, ids(ActiveBranch(off, nil)))
	// activeLeafId 为 null：该文件不贡献条目
	off[3].Payload = json.RawMessage(`{"type":"model_usage","activeLeafId":null}`)
	assert.Equal(t, []string{"v1"}, ids(ActiveBranch(off, new("v1"))))
	// 不带 Payload（只取了链路）时照旧沿末条的 parentId 回溯
	off[3].Payload = nil
	assert.Equal(t, []string{"u1", "x1", "m", "v1"}, ids(ActiveBranch(off, new("v1"))))
}

func TestParseMessageAndLineText(t *testing.T) {
	e := Entry{Type: "message", Payload: msg("assistant", []any{
		map[string]any{"type": "thinking", "thinking": "hmm"},
		text("one"),
		map[string]any{"type": "toolCall", "id": "tc1", "name": "bash", "arguments": map[string]any{"command": "ls"}},
		map[string]any{"type": "image", "data": "x", "mimeType": "image/png"},
		text("two"),
	}, nil)}
	m, ok := ParseMessage(e)
	require.True(t, ok)
	assert.Equal(t, "assistant", m.Role)
	assert.Equal(t, "one\ntwo", m.Text)
	assert.Equal(t, "hmm", m.Thinking)
	assert.Equal(t, 1, m.Images)
	require.Len(t, m.ToolCalls, 1)
	assert.Equal(t, "tc1", m.ToolCalls[0].ID)
	assert.Equal(t, "bash", m.ToolCalls[0].Name)
	assert.JSONEq(t, `{"command":"ls"}`, string(m.ToolCalls[0].Args))
	role, txt := LineText(e)
	assert.Equal(t, "assistant", role)
	assert.Equal(t, "one\n<tool bash {\"command\":\"ls\"}>\n<image>\ntwo", txt)

	tr := Entry{Type: "message", Payload: msg("toolResult", []any{text("out")}, map[string]any{"toolName": "bash", "toolCallId": "tc1", "isError": true})}
	m, ok = ParseMessage(tr)
	require.True(t, ok)
	assert.Equal(t, "tc1", m.ToolCallID)
	assert.Equal(t, "bash", m.ToolName)
	assert.True(t, m.IsError)
	role, txt = LineText(tr)
	assert.Equal(t, "toolResult:bash", role)
	assert.Equal(t, "out", txt)

	role, txt = LineText(Entry{Type: "message", Payload: json.RawMessage(`{"message":{"role":"user","content":"plain"}}`)})
	assert.Equal(t, "user", role)
	assert.Equal(t, "plain", txt)

	_, ok = ParseMessage(Entry{Type: "compaction", Payload: json.RawMessage(`{}`)})
	assert.False(t, ok)
	_, ok = ParseMessage(Entry{Type: "message", Payload: json.RawMessage(`{"type":"message"}`)}) // 已被 Public 清空
	assert.False(t, ok)
	role, _ = LineText(Entry{Type: "model_change"})
	assert.Empty(t, role)
}

func TestPublic(t *testing.T) {
	cleared := func(typ string) string { return `{"type":"` + typ + `"}` }

	// 1. 子 agent 文件不公开。
	_, ok := Public(Entry{File: "a/sub.jsonl", Type: "message", Payload: msg("user", "x", nil)})
	assert.False(t, ok)

	// 2. 渲染类型原样保留。
	for _, e := range []Entry{
		{File: "a.jsonl", Type: "message", Payload: msg("assistant", "hi", nil)},
		{File: "a.jsonl", Type: "message", Payload: msg("custom", "shown", map[string]any{"display": true})},
		{File: "a.jsonl", Type: "compaction", Payload: json.RawMessage(`{"summary":"s"}`)},
		{File: "a.jsonl", Type: "custom_message", Payload: json.RawMessage(`{"content":"c","display":true}`)},
		{File: "a.jsonl", Type: "model_change", Payload: json.RawMessage(`{"model":"m"}`)},
	} {
		got, ok := Public(e)
		require.True(t, ok)
		assert.Equal(t, string(e.Payload), string(got.Payload), e.Type)
	}

	// 3. 隐藏类型（含合成的标题槽与会话头）：保留条目与链，清空内容。
	in := Entry{Seq: 3, File: "a.jsonl", EntryID: "l1", ParentID: new("u1"), Type: "label", Payload: json.RawMessage(`{"label":"secret"}`)}
	got, ok := Public(in)
	require.True(t, ok)
	assert.Equal(t, cleared("label"), string(got.Payload))
	assert.Equal(t, in.EntryID, got.EntryID)
	assert.Equal(t, "u1", *got.ParentID)
	assert.Equal(t, `{"label":"secret"}`, string(in.Payload), "不得改写入参")
	got, _ = Public(Entry{File: "a.jsonl", EntryID: "__session__", Type: "session", Payload: json.RawMessage(`{"cwd":"/home/user"}`)})
	assert.Equal(t, cleared("session"), string(got.Payload))

	// 4. display:false 的 custom / hookMessage 消息。
	for _, role := range []string{"custom", "hookMessage"} {
		got, ok = Public(Entry{File: "a.jsonl", Type: "message", Payload: msg(role, "inject", map[string]any{"display": false})})
		require.True(t, ok)
		assert.Equal(t, cleared("message"), string(got.Payload))
	}
	// display:false 只对注入类角色生效。
	got, _ = Public(Entry{File: "a.jsonl", Type: "message", Payload: msg("user", "u", map[string]any{"display": false})})
	assert.NotEqual(t, cleared("message"), string(got.Payload))

	// 5. display:false 的 custom_message。
	got, ok = Public(Entry{File: "a.jsonl", Type: "custom_message", Payload: json.RawMessage(`{"content":"c","display":false}`)})
	require.True(t, ok)
	assert.Equal(t, cleared("custom_message"), string(got.Payload))
}

// 用户消息末尾的写作块改稿块在公开视图里缩成只含 kind / title 的空壳（字符串与块数组两种 content 都处理，附件块保留）；
// 助手消息里同样的字面、没有改稿块的用户消息原样保留。
func TestPublicRedactsDraftEdits(t *testing.T) {
	block := "\n\n<oryn-draft-edits>\nThe user edited these drafts from your earlier replies in place. The text below is the current version of each; build on it rather than on your original wording.\n" +
		"<draft kind=\"email\" title=\"A &quot;B&quot;\">\nBODY-ONE\n</draft>\n<draft kind=\"doc\" title=\"\">\nBODY-TWO with <\\/draft> escaped\n</draft>\n</oryn-draft-edits>"
	attach := "\n\n<oryn-attachments>\n- a.txt (text/plain, 3 bytes)\n</oryn-attachments>"
	want := "hi\n\n<oryn-draft-edits>\n<draft kind=\"email\" title=\"A &quot;B&quot;\">\n</draft>\n<draft kind=\"doc\" title=\"\">\n</draft>\n</oryn-draft-edits>"
	userText := func(e Entry) string {
		r, ok := parseRaw(e)
		require.True(t, ok)
		return blockText(blocks(r.Content))
	}

	got, ok := Public(Entry{File: "a.jsonl", Type: "message", Payload: msg("user", "hi"+block, nil)})
	require.True(t, ok)
	assert.Equal(t, want, userText(got))
	assert.NotContains(t, string(got.Payload), "BODY-")

	got, ok = Public(Entry{File: "a.jsonl", Type: "message", Payload: msg("user", []any{text("hi" + block + attach), map[string]any{"type": "image", "data": "x"}}, nil)})
	require.True(t, ok)
	assert.Equal(t, want+attach, userText(got))
	assert.Contains(t, string(got.Payload), `"type":"image"`)

	for _, p := range []json.RawMessage{msg("assistant", "hi"+block, nil), msg("user", "plain <draft kind=\"email\" title=\"x\">", nil)} {
		got, ok = Public(Entry{File: "a.jsonl", Type: "message", Payload: p})
		require.True(t, ok)
		assert.Equal(t, string(p), string(got.Payload))
	}
}

// 改稿正文或消息正文里单独一行 `<oryn-attachments>`、消息末尾又有真实附件块时，附件块不能从正文里的开标签算起吞掉改稿块的闭标签：
// 条目与实时帧两条路径、字符串与块数组两种 content 都只留草稿空壳与真实附件块；附件块里意外出现的改稿闭标签不被当成改稿块结尾。
// 认出改稿头却没有完整改稿块（边界异常）时失败关闭：改稿头起的内容整段换成空壳，不回退为原文。
func TestPublicRedactsDraftEditsWithAttachmentTag(t *testing.T) {
	head := "\n\n<oryn-draft-edits>\nThe user edited these drafts from your earlier replies in place. The text below is the current version of each; build on it rather than on your original wording.\n" +
		"<draft kind=\"doc\" title=\"T\">\n"
	attach := func(mime string) string {
		return "\n\n<oryn-attachments>\nThe user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n" +
			"- /home/u/.oryn/attachments/T-x/att_1/a.png (" + mime + ", 10 bytes)\n</oryn-attachments>"
	}
	compose := func(user, draftBody, mime string) string {
		return user + head + draftBody + "\n</draft>\n</oryn-draft-edits>" + attach(mime)
	}
	shell := "\n\n<oryn-draft-edits>\n<draft kind=\"doc\" title=\"T\">\n</draft>\n</oryn-draft-edits>"
	cases := []struct{ name, text, want string }{
		{"正文中间一行附件开标签", compose("hi", "SECRET-DRAFT example:\n<oryn-attachments>\nmore SECRET-DRAFT", "image/png"), "hi" + shell + attach("image/png")},
		{"正文末行附件开标签", compose("hi", "SECRET-DRAFT ends with\n<oryn-attachments>", "image/png"), "hi" + shell + attach("image/png")},
		{"消息正文里的附件开标签", compose("hi\n<oryn-attachments>\nsee", "SECRET-DRAFT body", "image/png"), "hi\n<oryn-attachments>\nsee" + shell + attach("image/png")},
		{"附件块里出现改稿闭标签", compose("hi", "SECRET-DRAFT body", "x</oryn-draft-edits>"), "hi" + shell + attach("x</oryn-draft-edits>")},
		{"改稿块缺闭标签", "hi" + head + "SECRET-DRAFT truncated" + attach("image/png"), "hi\n\n<oryn-draft-edits>\n</oryn-draft-edits>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, content := range []any{c.text, []any{text(c.text)}} {
				p := msg("user", content, nil)
				got, ok := Public(Entry{File: "a.jsonl", Type: "message", Payload: p})
				require.True(t, ok)
				assert.NotContains(t, string(got.Payload), "SECRET-DRAFT", "公开条目泄漏改稿正文")
				r, ok := parseRaw(got)
				require.True(t, ok)
				assert.Equal(t, c.want, blockText(blocks(r.Content)))

				var w struct {
					Message json.RawMessage `json:"message"`
				}
				require.NoError(t, json.Unmarshal(p, &w))
				live, ok := PublicLiveMessage(w.Message)
				require.True(t, ok)
				assert.NotContains(t, string(live), "SECRET-DRAFT", "实时帧泄漏改稿正文")
			}
		})
	}
}

func TestSnippet(t *testing.T) {
	assert.Equal(t, "Title Done: item one item two quoted", Snippet("# Title\n\nDone:\n- item one\n* item two\n> quoted", 200))
	assert.Equal(t, "see code after", Snippet("see\n```go\ncode\n```\nafter", 200))
	assert.Equal(t, "#hashtag **bold** -5", Snippet("  #hashtag\n**bold**\n-5", 200))
	assert.Equal(t, "a b c", Snippet("a\t\tb\n\n\nc", 200))
	assert.Equal(t, "nested", Snippet("> - nested", 200))
	assert.Equal(t, "abcd…", Snippet("abcdefgh", 5))
	assert.Equal(t, "你好世…", Snippet("你好世界和平", 4))
	assert.Equal(t, "ab…", Snippet("ab cdef", 4), "截断处的空格被去掉")
	assert.Equal(t, "abcd", Snippet("abcd", 4))
	assert.Empty(t, Snippet("```\n```", 10))
	assert.Empty(t, Snippet("x", 0))
}

// M51 契约 5：摘要里的图片、链接与 oryn:// autolink 降级成文字；行内代码与围栏代码块里不动，$$IMG1$$ 等令牌原样。
func TestSnippetLinks(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"图片取说明", "看 ![登录页截图](/tmp/shot.png) 这里", "看 登录页截图 这里"},
		{"图片没说明取文件名", "![](~/out/demo%20v2.mp4)", "demo%20v2.mp4"},
		{"图片文件名去掉查询与片段", "![](https://x.test/a/b.png?w=1#top)", "b.png"},
		{"尖括号目标与标题", `![ ](<my file.png> "标题")`, "my file.png"},
		{"链接取文字", "改动在 [src/a.ts](src/a.ts) 与 [线程](oryn://thread/T-1)", "改动在 src/a.ts 与 线程"},
		{"oryn autolink", "见 <oryn://artifact/art_01J> 与 <oryn://model/anthropic/claude-x>", "见 artifact/art_01J 与 model/anthropic/claude-x"},
		{"其它 autolink 不变", "<https://x.test>", "<https://x.test>"},
		{"链接文字里的图片", "[![logo](l.png)](https://x.test)", "logo"},
		{"目标里的成对括号", "[wiki](https://x.test/A_(b)) 后", "wiki 后"},
		{"令牌原样", "截图 $$IMG1$$ 与 $$SEC2$$", "截图 $$IMG1$$ 与 $$SEC2$$"},
		{"行内代码不动", "用 `![x](y.png)` 与 ``a ` [b](c)`` 写", "用 `![x](y.png)` 与 ``a ` [b](c)`` 写"},
		{"不成对的反引号只是文字", "a ` [b](c)", "a ` b"},
		{"围栏代码块里不动", "前\n```\n[a](b) <oryn://thread/T-1>\n```\n后 [c](d)", "前 [a](b) <oryn://thread/T-1> 后 c"},
		{"不成链接原样", "[a] (b) [c]( ![d] <oryn://x y>", "[a] (b) [c]( ![d] <oryn://x y>"},
		{"转义的方括号", `\[a](b)`, `\[a](b)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Snippet(tc.in, 200), "Snippet(%q)", tc.in)
		})
	}
}

func TestMarkdownGolden(t *testing.T) {
	toolResult := func(id, name, out string, isErr bool) json.RawMessage {
		return msg("toolResult", []any{text(out)}, map[string]any{"toolCallId": id, "toolName": name, "isError": isErr})
	}
	att := "please check\n\n<oryn-attachments>\nThe user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n" +
		"- /home/user/.oryn/attachments/T-x/att_01HZX3J9Q4W8E5R6T7Y8U9I0OP/report.pdf (application/pdf, 1234 bytes)\n</oryn-attachments>"
	long := strings.Repeat("x", 4100)
	branch := []Entry{
		{Seq: 1, File: "a.jsonl", EntryID: "__title__", Type: "title", Payload: json.RawMessage(`{"type":"title"}`)},
		{Seq: 2, File: "a.jsonl", EntryID: "u1", Type: "message", Payload: msg("user", []any{text(att), map[string]any{"type": "image", "data": "blob:sha256:00", "mimeType": "image/png"}}, nil)},
		{Seq: 3, File: "a.jsonl", EntryID: "a1", Type: "message", Payload: msg("assistant", []any{
			map[string]any{"type": "thinking", "thinking": "Let me look."},
			text("I'll run a command."),
			map[string]any{"type": "toolCall", "id": "t1", "name": "bash", "arguments": map[string]any{"command": "cat notes.md\n| head", "i": "Reading notes"}},
		}, nil)},
		{Seq: 4, File: "a.jsonl", EntryID: "r1", Type: "message", Payload: toolResult("t1", "bash", "Use ```go fences``` and `x`.\n````\nquad\n````", false)},
		{Seq: 5, File: "a.jsonl", EntryID: "a2", Type: "message", Payload: msg("assistant", []any{
			map[string]any{"type": "toolCall", "id": "t2", "name": "read", "arguments": map[string]any{"path": "`odd`.txt"}},
			map[string]any{"type": "toolCall", "id": "t3", "name": "grep", "arguments": map[string]any{"pattern": "TODO"}},
			map[string]any{"type": "toolCall", "id": "t4", "name": "todo", "arguments": map[string]any{}},
		}, nil)},
		{Seq: 6, File: "a.jsonl", EntryID: "r2", Type: "message", Payload: toolResult("t2", "read", "no such file", true)},
		{Seq: 7, File: "a.jsonl", EntryID: "r3", Type: "message", Payload: toolResult("t3", "grep", long, false)},
		{Seq: 8, File: "a.jsonl", EntryID: "m1", Type: "model_change", Payload: json.RawMessage(`{"model":"x"}`)},
		{Seq: 9, File: "a.jsonl", EntryID: "h1", Type: "message", Payload: json.RawMessage(`{"type":"message"}`)}, // 已清空
		{Seq: 10, File: "a.jsonl", EntryID: "a3", Type: "message", Payload: msg("assistant", "Done. All good.", nil)},
		{Seq: 11, File: "a.jsonl", EntryID: "c1", Type: "compaction", Payload: json.RawMessage(`{"summary":"s"}`)},
		{Seq: 12, File: "b.jsonl", EntryID: "u2", Type: "message", Payload: msg("user", "next session", nil)},
		{Seq: 13, File: "b.jsonl", EntryID: "cm", Type: "custom_message", Payload: json.RawMessage(`{"content":"Reminder:\n\nstay on task","display":true}`)},
		{Seq: 14, File: "b.jsonl", EntryID: "b1", Type: "branch_summary", Payload: json.RawMessage(`{"summary":"s"}`)},
		{Seq: 15, File: "b.jsonl", EntryID: "a4", Type: "message", Payload: msg("assistant", []any{text("Answer.")}, nil)},
	}
	var buf bytes.Buffer
	require.NoError(t, Markdown(&buf, MarkdownMeta{Title: "Fix\nthe build", Mode: "snapshot", SharedAt: time.Date(2026, 11, 13, 8, 30, 0, 0, time.FixedZone("CST", 8*3600))}, branch))
	golden := filepath.Join("testdata", "markdown.golden.md")
	if *update {
		require.NoError(t, os.WriteFile(golden, buf.Bytes(), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, string(want), buf.String())

	buf.Reset()
	require.NoError(t, Markdown(&buf, MarkdownMeta{Mode: "live", SharedAt: time.UnixMilli(0)}, nil))
	assert.Equal(t, "# Untitled\n\n> Shared from Oryn · live · 1970-01-01T00:00:00Z\n", buf.String())
}

// TestUserBodyDraftEdits：改稿块（在附件块之前）被剥掉，每份草稿一行 `*[edited draft: 标题]*`，放在附件行之前；空标题用 kind。
func TestUserBodyDraftEdits(t *testing.T) {
	in := "再正式一点" +
		"\n\n<oryn-draft-edits>\nThe user edited these drafts from your earlier replies in place. The text below is the current version of each; build on it rather than on your original wording.\n" +
		"<draft kind=\"email\" title=\"周五 &quot;会议&quot; &lt;改期> &amp; 其它\">\nHi Sam,\n<\\/draft> 不算结束\n</draft>\n" +
		"<draft kind=\"doc\" title=\"\">\n# 文档\n</draft>\n</oryn-draft-edits>" +
		"\n\n<oryn-attachments>\nThe user attached these files.\n- /home/user/.oryn/attachments/T-x/att_1/report.pdf (application/pdf, 1234 bytes)\n</oryn-attachments>"
	assert.Equal(t,
		"再正式一点\n\n*[edited draft: 周五 \"会议\" <改期> & 其它]*\n*[edited draft: doc]*\n*[attachment: report.pdf]*",
		userBody([]block{{Type: "text", Text: in}}))
	// 没有附件块时同样剥掉改稿块
	assert.Equal(t, "hi\n\n*[edited draft: x]*",
		userBody([]block{{Type: "text", Text: "hi\n\n<oryn-draft-edits>\nhead\n<draft kind=\"message\" title=\"x\">\nbody\n</draft>\n</oryn-draft-edits>"}}))
}

// TestIsAutomatedUserText：控制面代发的头行（允许前导空白）算自动消息，其余（含正文中间出现前缀）不算。
func TestIsAutomatedUserText(t *testing.T) {
	for _, s := range []string{
		"[Oryn thread report · automatic] t1 is now idle.",
		"  \n[Oryn message from assistant \"\" (t1) — sent by an agent, not typed by the owner]\n你好",
		"[Oryn scheduled run 3]",
		"[Oryn GitHub event on a/b#1 — delivered automatically, not typed by the owner]",
	} {
		assert.True(t, IsAutomatedUserText(s), s)
	}
	for _, s := range []string{"", "帮我看看 [Oryn thread report", "[Oryn", "[oryn message from x]", "Oryn 的发版"} {
		assert.False(t, IsAutomatedUserText(s), s)
	}
}
