package ownermem

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// baseTS 是测试条目的起始时间（毫秒）；第 seq 条的时间是 baseTS + seq 秒。
const baseTS = int64(1_763_337_600_000) // 2025-11-17T00:00:00Z

// ent 构造一条主会话 message 条目；content 可为字符串或块数组。
func ent(seq int64, role string, content any) transcript.Entry {
	b, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": role, "content": content}})
	ts := baseTS + seq*1000
	return transcript.Entry{Seq: seq, File: "s.jsonl", EntryID: fmt.Sprintf("e%d", seq), Type: "message", TS: &ts, Payload: b}
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func blocks(bs ...map[string]any) []map[string]any { return bs }

func thinking(s string) map[string]any { return map[string]any{"type": "thinking", "thinking": s} }

func toolCall(name string) map[string]any {
	return map[string]any{"type": "toolCall", "id": "c1", "name": name, "arguments": map[string]any{"cmd": "secret-tool-arg"}}
}

func contents(cs []Chunk) []string {
	var out []string
	for _, c := range cs {
		for _, it := range c.Items {
			out = append(out, it.Content)
		}
	}
	return out
}

// TestBuildConv：助手对话按主人回合切 item，带上一条助手回复与尾部回复；工具调用、结果、thinking、自动消息、标签块都不进入。
func TestBuildConv(t *testing.T) {
	branch := []transcript.Entry{
		ent(1, "user", "你好<system-reminder>\nreminder body\n</system-reminder>，帮我规划 Oryn 发版"),
		ent(2, "assistant", blocks(thinking("想一想"), text("先跑测试"), toolCall("bash"))),
		ent(3, "toolResult", blocks(text("tool output"))),
		ent(4, "assistant", blocks(text("测试通过，可以发版。"))),
		ent(5, "user", "[Oryn thread report · automatic] t9 is now idle."),
		ent(6, "assistant", blocks(text("收到回报，一切正常。"))),
		ent(7, "user", blocks(text("好的，就这么做"), map[string]any{"type": "image"})),
		ent(8, "assistant", blocks(toolCall("read"))),
		ent(9, "assistant", "已安排。"),
		{Seq: 10, File: "s/sub.jsonl", EntryID: "x", Type: "message", Payload: ent(10, "user", "子 agent 消息").Payload},
		{Seq: 11, File: "s.jsonl", EntryID: "e11", Type: "model_change", Payload: json.RawMessage(`{"type":"model_change"}`)},
	}
	meta := ThreadMeta{ID: "c1", Kind: "assistant", Title: "发版规划"}
	cs := Build(meta, branch, nil)
	require.Len(t, cs, 1)
	c := cs[0]
	assert.Equal(t, 0, c.Idx)
	assert.Equal(t, "conv:c1:0", c.DocumentID)
	assert.Equal(t, int64(1), c.SeqFrom)
	assert.Equal(t, int64(9), c.SeqTo)
	assert.Len(t, c.Hash, 64)
	assert.Equal(t, []string{
		"主人：你好，帮我规划 Oryn 发版",
		"助手（上一条）：收到回报，一切正常。\n主人：好的，就这么做",
		"助手：已安排。",
	}, contents(cs))

	assert.Equal(t, map[string]string{"seqs": "1", "roles": "owner", "thread": "c1"}, c.Items[0].Metadata)
	assert.Equal(t, map[string]string{"seqs": "6,7", "roles": "assistant,owner", "thread": "c1"}, c.Items[1].Metadata)
	assert.Equal(t, map[string]string{"seqs": "9", "roles": "assistant", "thread": "c1"}, c.Items[2].Metadata)
	for _, it := range c.Items {
		assert.Equal(t, "conv:c1:0", it.DocumentID)
		assert.Equal(t, []string{"src:assistant"}, it.Tags)
		assert.Equal(t, []Entity{{Text: "主人"}}, it.Entities)
		assert.Equal(t, "主人与全局助手的对话「发版规划」", it.Context)
	}
	assert.Equal(t, "2025-11-17T00:00:01Z", c.Items[0].Timestamp)
	assert.Equal(t, "2025-11-17T00:00:06Z", c.Items[1].Timestamp)

	all := strings.Join(contents(cs), "\n")
	for _, bad := range []string{"reminder", "想一想", "先跑测试", "tool output", "secret-tool-arg", "[Oryn", "子 agent"} {
		assert.NotContains(t, all, bad)
	}

	space := Build(ThreadMeta{ID: "s1", Kind: "space"}, branch[:1], nil)
	require.Len(t, space, 1)
	assert.Equal(t, "conv:s1:0", space[0].DocumentID)
	assert.Equal(t, "主人与 Space 协调助手的对话", space[0].Items[0].Context)
}

// TestBuildMainSpeech：M41 主线切换之后助手一侧只取已落库的话（tell_owner 按调用 id、兜底按锚点），草稿与被拒绝的
// tell_owner 丢弃，相邻的已发送消息合并；之前的回合按正文。
func TestBuildMainSpeech(t *testing.T) {
	say := func(id, s string) map[string]any {
		return map[string]any{"type": "toolCall", "id": id, "name": transcript.ToolTellOwner, "arguments": map[string]any{"text": s}}
	}
	branch := []transcript.Entry{
		ent(1, "user", "旧问题"),
		ent(2, "assistant", "旧回答"),
		ent(3, "user", "看看 CI"),
		ent(4, "assistant", blocks(text("草稿一"), say("c1", "开始看了"))),
		ent(5, "toolResult", blocks(text("ok"))),
		ent(6, "assistant", blocks(text("草稿二"), say("c3", "被拒绝的超长消息"), say("c2", "CI 挂在 lint"))),
		ent(7, "user", "那部署呢"),
		ent(8, "assistant", "部署好了"),
		ent(9, "user", "还有吗"),
		ent(10, "assistant", blocks(say("c4", "又一条被拒绝的"))),
	}
	sp := &transcript.Speech{
		Since:   baseTS + 3000,
		Said:    map[string]string{"c1": "开始看了", "c2": "CI 挂在 lint"},
		Anchors: map[string]string{"e8": "部署好了"},
	}
	cs := Build(ThreadMeta{ID: "m", Kind: "assistant", Title: "主线", Speech: sp}, branch, nil)
	assert.Equal(t, []string{
		"主人：旧问题",
		"助手（上一条）：旧回答\n主人：看看 CI",
		"助手（上一条）：开始看了\n\nCI 挂在 lint\n主人：那部署呢",
		"助手（上一条）：部署好了\n主人：还有吗",
	}, contents(cs))
	assert.Equal(t, "4,7", cs[0].Items[2].Metadata["seqs"], "合并的行保留第一条的 seq")
	all := strings.Join(contents(cs), "\n")
	assert.NotContains(t, all, "草稿")
	assert.NotContains(t, all, "被拒绝")
}

// TestBuildThread：工作线程一块一个 item，自动消息标为「自动消息」并截断，块头含标题、项目、状态与 PR。
func TestBuildThread(t *testing.T) {
	code := "```go\n" + strings.Repeat("x := 1\n", 10) + "```"
	auto := "[Oryn GitHub event on a/b#1 — delivered automatically, not typed by the owner] " + strings.Repeat("事", 400)
	branch := []transcript.Entry{
		ent(1, "user", auto),
		ent(2, "assistant", "我看到了事件"),
		ent(3, "user", "修一下这个 bug"),
		ent(4, "assistant", blocks(toolCall("edit"))),
		ent(5, "toolResult", "ok"),
		ent(6, "assistant", "已修复，代码如下：\n"+code+"\n短的：\n```\na\nb\n```\n完成"),
	}
	meta := ThreadMeta{ID: "w1", Kind: "work", Title: "修 bug", ProjectID: "PRJ1", ProjectName: "Oryn", Shipped: true, Archived: true, Pulls: []int64{12, 15}}
	cs := Build(meta, branch, nil)
	require.Len(t, cs, 1)
	require.Len(t, cs[0].Items, 1)
	it := cs[0].Items[0]
	autoLine := strings.SplitN(it.Content, "\n", 2)[0]
	assert.True(t, strings.HasPrefix(autoLine, "自动消息：[Oryn GitHub event"))
	assert.True(t, strings.HasSuffix(autoLine, "……（截断）"))
	assert.Equal(t, 300, utf8.RuneCountInString(strings.TrimSuffix(strings.TrimPrefix(autoLine, "自动消息："), "……（截断）")))
	assert.True(t, strings.HasSuffix(it.Content,
		"\nagent：我看到了事件\n主人：修一下这个 bug\nagent：已修复，代码如下：\n（代码 10 行，已省略）\n短的：\n```\na\nb\n```\n完成"), it.Content)
	assert.Equal(t, map[string]string{"seq_from": "1", "seq_to": "6", "roles": "owner,agent,auto", "thread": "w1"}, it.Metadata)
	assert.Equal(t, []string{"src:thread", "project:prj1"}, it.Tags)
	assert.Equal(t, "线程「修 bug」 · 项目 Oryn · 已交付 · PR #12, #15", it.Context)
	assert.Equal(t, "thread:w1:0", it.DocumentID)
	assert.Equal(t, "2025-11-17T00:00:01Z", it.Timestamp)
	assert.NotContains(t, it.Content, "x := 1")

	id := func(s string) string { return s }
	assert.Equal(t, "线程 · 已归档", threadContext(ThreadMeta{Archived: true}, id, true))
	assert.Equal(t, "线程「a」 · 项目 p1 · 出错", threadContext(ThreadMeta{Title: "a", ProjectID: "p1", State: "error"}, id, true))
	assert.Equal(t, "线程「a」 · 项目 p1", threadContext(ThreadMeta{Title: "a", ProjectID: "p1", State: "error"}, id, false))
	noProj := Build(ThreadMeta{ID: "w2", Kind: "work"}, branch[2:3], nil)
	require.Len(t, noProj, 1)
	assert.Equal(t, []string{"src:thread"}, noProj[0].Items[0].Tags)
	assert.Equal(t, "线程 · 进行中", noProj[0].Items[0].Context)
}

// TestBuildTruncation：主人消息截到 2000 字，回复截到 600 字，均加截断标记；标签块各种写法都被去掉。
func TestBuildTruncation(t *testing.T) {
	branch := []transcript.Entry{
		ent(1, "user", "<system-notice kind=\"x\">n</system-notice>\n<skill name=\"go\">\nskill body\n</skill>\n"+strings.Repeat("主", 2100)+"<advisory>a</advisory><task-result id=\"1\">r</task-result><system>s</system>"),
		ent(2, "assistant", strings.Repeat("答", 700)),
	}
	cs := Build(ThreadMeta{ID: "c", Kind: "assistant"}, branch, nil)
	got := contents(cs)
	require.Len(t, got, 2)
	assert.Equal(t, "主人："+strings.Repeat("主", 2000)+"……（截断）", got[0])
	assert.Equal(t, "助手："+strings.Repeat("答", 600)+"……（截断）", got[1])

	got = contents(Build(ThreadMeta{ID: "c", Kind: "assistant"}, []transcript.Entry{
		ent(1, "user", "<system-notice>n</system-notice>看看<advisory>a</advisory>这个<task-result>r</task-result>"),
	}, nil))
	assert.Equal(t, []string{"主人：看看这个"}, got)
}

// done 是说完的一段答复，work 是为调用工具而停下的中途说明。
func done(seq int64, s string) transcript.Entry { return stopped(seq, "stop", s) }

func work(seq int64, s string) transcript.Entry { return stopped(seq, "toolUse", s) }

func stopped(seq int64, stop, s string) transcript.Entry {
	e := ent(seq, "assistant", s)
	e.Payload, _ = json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "stopReason": stop, "content": s}})
	return e
}

// 顾问提醒后的更正与它更正的结论都记；结论再长也挤不掉更正，中途说明不记，别的轮次不混进来。从合并的那一行起重新清洗，得到的
// 行相同（增量提取靠它）。
func TestBuildKeepsConclusionAndCorrection(t *testing.T) {
	long := strings.Repeat("答", 700)
	for _, c := range []struct {
		name, kind string
		branch     []transcript.Entry
		want       []string // 最后一个 item 里依次出现
		not        []string
		seq        int64 // 合并的行的 seq
	}{
		{"对话", "assistant", []transcript.Entry{ent(1, "user", "问"), work(2, "先看看"), done(3, "三个文件都改了"), work(4, "再核对"), done(5, "是两个文件")},
			[]string{"三个文件都改了", "是两个文件"}, []string{"先看看", "再核对"}, 3},
		{"工作线程", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "三个文件都改了"), done(3, "是两个文件"), work(4, "再核对")},
			[]string{"三个文件都改了", "是两个文件"}, []string{"再核对"}, 2},
		{"结论很长", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "都改了"+long), done(3, "是两个文件")},
			[]string{"都改了", "…", "是两个文件"}, []string{strings.Repeat("答", 600)}, 2},
		{"自动消息引出的另一轮", "assistant", []transcript.Entry{ent(1, "user", "问"), done(2, "三个文件都改了"), ent(3, "user", "[Oryn scheduled run]"), done(4, "定时跑完"), done(5, "补一句")},
			[]string{"定时跑完", "补一句"}, []string{"三个文件"}, 4},
		{"很多段短的都放得下", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "甲"), done(3, "乙"), done(4, "丙"), done(5, "丁"), done(6, "戊"), done(7, "己"), done(8, "庚")},
			[]string{"甲", "乙", "丙", "丁", "戊", "己", "庚"}, []string{"…"}, 2},
		{"补了很多段", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"+long), done(3, "二"+long), done(4, "三"+long), done(5, "四"+long), done(6, "五"+long), done(7, "六"+long), done(8, "七"+long), done(9, "最后一句")},
			[]string{"结论", "四", "五", "六", "七", "最后一句"}, []string{"二", "三"}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			clean := func(branch []transcript.Entry) row {
				rc := rowCleaner{redact: func(s string) string { return s }, keepAuto: c.kind == "work"}
				for _, e := range branch {
					rc.add(e)
				}
				n := 0
				for _, r := range rc.rows {
					n += utf8.RuneCountInString(r.text)
				}
				assert.Equal(t, n, rc.runes)
				return rc.rows[len(rc.rows)-1]
			}
			got := clean(c.branch)
			assert.Equal(t, c.seq, got.seq)
			assert.LessOrEqual(t, utf8.RuneCountInString(got.text), replyRunes)
			assert.Equal(t, got, clean(c.branch[c.seq-1:]))
			items := contents(Build(ThreadMeta{ID: "c", Kind: c.kind}, c.branch, nil))
			body := items[len(items)-1]
			for _, n := range c.not {
				assert.NotContains(t, body, n)
			}
			for _, w := range c.want {
				i := strings.Index(body, w)
				require.GreaterOrEqual(t, i, 0, "%q 不在 %q 里", w, body)
				body = body[i+len(w):]
			}
		})
	}
}

func custom(seq int64, typ, attribution, args string) transcript.Entry {
	e := ent(seq, "", nil)
	e.Type = "custom_message"
	details := map[string]any{"name": "review", "path": "/skills/review/SKILL.md", "prompt": strings.TrimSpace("/skill:review " + args)}
	if args != "" {
		details["args"] = args
	}
	e.Payload, _ = json.Marshal(map[string]any{"type": "custom_message", "customType": typ, "attribution": attribution, "content": "技能正文\n" + args, "details": details})
	return e
}

func skill(seq int64, args string) transcript.Entry { return custom(seq, "skill-prompt", "user", args) }

// 主人运行技能就是主人说了一句话：记他自己写的要求，没写只记技能名，正文不写入；前后两轮的答复各有 600 字。自动触发的、
// agent 自己载入的都不算主人的话。
func TestBuildOwnerSkill(t *testing.T) {
	a, b := strings.Repeat("甲", 600), strings.Repeat("乙", 600)
	// 控制面追加在末尾、给 agent 读的块
	tails := "<oryn-draft-edits>\nThe user edited these drafts.\n<draft kind=\"doc\" title=\"稿\">\n助手写的草稿\n</draft>\n</oryn-draft-edits>" +
		"\n\n<oryn-attachments>\nThe user attached these files.\n- /home/user/a.png (image/png, 3 bytes)\n</oryn-attachments>"
	for _, c := range []struct {
		name, kind string
		branch     []transcript.Entry
		want       []string
	}{
		{"工作线程", "work", []transcript.Entry{ent(1, "user", "问"), done(2, a), skill(3, "只看登录"), work(4, "先看看"), done(5, b)},
			[]string{"主人：问\nagent：" + a + "\n主人：只看登录\nagent：" + b}},
		{"对话", "assistant", []transcript.Entry{ent(1, "user", "问"), done(2, a), skill(3, "只看登录"), done(4, b)},
			[]string{"主人：问", "助手（上一条）：" + a + "\n主人：只看登录", "助手：" + b}},
		{"没写要求", "work", []transcript.Entry{ent(1, "user", "问"), skill(2, ""), done(3, "看完了")},
			[]string{"主人：问\n主人：（运行技能 review）\nagent：看完了"}},
		{"只附了文件、改了草稿", "work", []transcript.Entry{skill(1, tails), done(2, "看完了")},
			[]string{"主人：（运行技能 review）\nagent：看完了"}},
		{"写了要求又附了文件、改了草稿", "work", []transcript.Entry{skill(1, "只看登录\n\n"+tails), done(2, "看完了")},
			[]string{"主人：只看登录\nagent：看完了"}},
		{"要求清洗后什么也不剩", "assistant", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"), skill(3, "<system-reminder>注入</system-reminder>"), done(4, "看完了")},
			[]string{"主人：问", "助手（上一条）：结论\n主人：（运行技能 review）", "助手：看完了"}},
		{"只靠技能提问", "work", []transcript.Entry{skill(1, "只看登录"), done(2, "看完了")},
			[]string{"主人：只看登录\nagent：看完了"}},
		{"与普通主人消息一样清洗", "work", []transcript.Entry{skill(1, "<system-reminder>注入</system-reminder>用 sk-1 登录"+strings.Repeat("长", 2000))},
			[]string{"主人：用 [密钥] 登录" + strings.Repeat("长", 2000-9) + truncMark}},
		{"自动触发", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"), skill(3, "[Oryn scheduled run 3 · automatic] 跑日报"), done(4, "跑完")},
			[]string{"主人：问\nagent：结论\n自动消息：[Oryn scheduled run 3 · automatic] 跑日报\nagent：跑完"}},
		{"只有自动触发", "work", []transcript.Entry{skill(1, "[Oryn scheduled run 3 · automatic] 跑日报"), done(2, "跑完")}, nil},
		{"对话里自动触发", "assistant", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"), skill(3, "[Oryn scheduled run 3 · automatic] 跑日报"), done(4, "跑完")},
			[]string{"主人：问", "助手：跑完"}},
		{"agent 自己载入的技能", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"), custom(3, "skill-prompt", "agent", "只看登录"), done(4, "补充")},
			[]string{"主人：问\nagent：结论\n\n补充"}},
		{"归属为 user 但不是技能", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"), custom(3, "other", "user", "别的内容"), done(4, "补充")},
			[]string{"主人：问\nagent：结论\n\n补充"}},
		{"只有 agent 载入的技能", "work", []transcript.Entry{custom(1, "skill-prompt", "agent", "只看登录"), done(2, "看完了")}, nil},
		{"顾问意见", "work", []transcript.Entry{ent(1, "user", "问"), done(2, "结论"), custom(3, transcript.AdvisorCustomType, "agent", ""), done(4, "更正")},
			[]string{"主人：问\nagent：结论\n\n更正"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			redact := func(s string) string { return strings.ReplaceAll(s, "sk-1", "[密钥]") }
			assert.Equal(t, c.want, contents(Build(ThreadMeta{ID: "c", Kind: c.kind}, c.branch, redact)))
		})
	}
}

func TestBuildOwnerMessageTails(t *testing.T) {
	const draft = "<oryn-draft-edits>\nThe user edited these drafts from your earlier replies in place. The text below is the current version of each; build on it rather than on your original wording.\n<draft kind=\"doc\" title=\"稿\">\n原稿\n</draft>\n</oryn-draft-edits>"
	const files = "<oryn-attachments>\nThe user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n- /home/user/a.png (image/png, 3 bytes)\n</oryn-attachments>"
	const literal = "示例：\n\n<oryn-attachments>\n文件\n</oryn-attachments>\n\n<oryn-draft-edits>\n原文\n</oryn-draft-edits>"
	for _, tc := range []struct{ name, text, want string }{
		{"只附文件", files, "（仅附件或改稿）"},
		{"只改稿", draft, "（仅附件或改稿）"},
		{"两块", "请看\n\n" + draft + "\n\n" + files, "请看"},
		{"主人写的标签", literal, literal},
		{"原文后另附文件", literal + "\n\n" + files, literal},
		{"原文后另改稿", literal + "\n\n" + draft, literal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := contents(Build(ThreadMeta{ID: "x", Kind: "work"}, []transcript.Entry{ent(1, "user", tc.text)}, nil))
			assert.Equal(t, []string{"主人：" + tc.want}, got)
		})
	}
	branch := []transcript.Entry{ent(1, "user", "问"), done(2, "旧答复"), ent(3, "user", files), done(4, "新答复")}
	assert.Equal(t, []string{"主人：问", "助手（上一条）：旧答复\n主人：（仅附件或改稿）", "助手：新答复"},
		contents(Build(ThreadMeta{ID: "x", Kind: "assistant"}, branch, nil)))
}

// TestBuildNoOwner：没有主人消息（纯自动线程、只剩标签块的消息）或 kind 不认识时返回 nil。
func TestBuildNoOwner(t *testing.T) {
	branch := []transcript.Entry{
		ent(1, "user", "[Oryn scheduled run 3 · automatic]\n跑一下日报"),
		ent(2, "assistant", "日报已生成"),
		ent(3, "user", "<system-reminder>only</system-reminder>"),
	}
	assert.Nil(t, Build(ThreadMeta{ID: "w", Kind: "work"}, branch, nil))
	assert.Nil(t, Build(ThreadMeta{ID: "c", Kind: "assistant"}, branch, nil))
	assert.Nil(t, Build(ThreadMeta{ID: "x", Kind: "other"}, []transcript.Entry{ent(1, "user", "hi")}, nil))
	assert.Equal(t, "conv", SourceKindOf("assistant"))
	assert.Equal(t, "conv", SourceKindOf("space"))
	assert.Equal(t, "thread", SourceKindOf("work"))
	assert.Empty(t, SourceKindOf("other"))
}

// turns 构造 n 个主人回合（seq 从 start 开始），每回合：主人消息、工具调用、自动消息、agent 回复。
func turns(start int64, n int) []transcript.Entry {
	var out []transcript.Entry
	seq := start
	for i := range n {
		out = append(out,
			ent(seq, "user", fmt.Sprintf("第 %d 个问题：", i)+strings.Repeat("问", 300)),
			ent(seq+1, "assistant", blocks(toolCall("bash"))),
			ent(seq+2, "user", "[Oryn thread report · automatic] 子线程完成"),
			ent(seq+3, "assistant", fmt.Sprintf("第 %d 个回答：", i)+strings.Repeat("答", 400)),
		)
		seq += 4
	}
	return out
}

// TestBuildChunks：分块不拆开主人回合，超长单元单独成块；末尾追加消息只改变最后一块（前面块的哈希不变）。
func TestBuildChunks(t *testing.T) {
	meta := ThreadMeta{ID: "w", Kind: "work", Title: "长线程"}
	branch := turns(1, 8)
	cs := Build(meta, branch, nil)
	require.Greater(t, len(cs), 2)
	for i, c := range cs {
		assert.Equal(t, i, c.Idx)
		assert.Equal(t, fmt.Sprintf("thread:w:%d", i), c.DocumentID)
		require.Len(t, c.Items, 1)
		content := c.Items[0].Content
		assert.True(t, strings.HasPrefix(content, "主人：第 "), "块必须从主人回合开头开始")
		// 每个回合的三行都在同一块里。
		assert.Equal(t, strings.Count(content, "主人："), strings.Count(content, "agent："))
		assert.Equal(t, strings.Count(content, "主人："), strings.Count(content, "自动消息："))
		assert.Equal(t, fmt.Sprint(c.SeqFrom), c.Items[0].Metadata["seq_from"])
		assert.Equal(t, fmt.Sprint(c.SeqTo), c.Items[0].Metadata["seq_to"])
		if strings.Count(content, "主人：") > 1 {
			assert.LessOrEqual(t, utf8.RuneCountInString(content), chunkRunes+1)
		}
	}
	assert.Equal(t, cs, Build(meta, branch, nil), "构造是确定的")

	// 追加：最后一个回合多一条 agent 回复，再加两个新回合。
	more := append(append([]transcript.Entry{}, branch...), ent(100, "assistant", "补充说明"))
	more = append(more, turns(101, 2)...)
	cs2 := Build(meta, more, nil)
	require.GreaterOrEqual(t, len(cs2), len(cs))
	for i := 0; i < len(cs)-1; i++ {
		assert.Equal(t, cs[i].Hash, cs2[i].Hash, "块 %d 不应变化", i)
	}
	assert.NotEqual(t, cs[len(cs)-1].Hash, cs2[len(cs)-1].Hash)

	// 交付并关联 PR：状态只写在最后一块，前面的块不变。
	shipped := meta
	shipped.Shipped, shipped.Pulls = true, []int64{7}
	cs3 := Build(shipped, branch, nil)
	require.Len(t, cs3, len(cs))
	for i := range len(cs) - 1 {
		assert.Equal(t, cs[i].Hash, cs3[i].Hash, "块 %d 不应变化", i)
		assert.Equal(t, "线程「长线程」", cs3[i].Items[0].Context)
	}
	assert.Equal(t, "线程「长线程」 · 已交付 · PR #7", cs3[len(cs3)-1].Items[0].Context)

	// 超长单元（主人 2000 字 + 回复 600 字）单独成块。
	big := []transcript.Entry{
		ent(1, "user", "短问题"),
		ent(2, "user", strings.Repeat("长", 2100)),
		ent(3, "assistant", strings.Repeat("答", 700)),
		ent(4, "user", "再问"),
	}
	bcs := Build(meta, big, nil)
	require.Len(t, bcs, 3)
	assert.Equal(t, "主人：短问题", bcs[0].Items[0].Content)
	assert.Equal(t, int64(2), bcs[1].SeqFrom)
	assert.Equal(t, int64(3), bcs[1].SeqTo)
	assert.Equal(t, "主人：再问", bcs[2].Items[0].Content)
}

// TestBuildConvChunks：助手对话的块由多个 item 组成；追加主人消息时尾部回复 item 变成新 item 的「上一条」，只影响最后一块。
func TestBuildConvChunks(t *testing.T) {
	meta := ThreadMeta{ID: "c", Kind: "assistant"}
	var branch []transcript.Entry
	for i := range 10 {
		seq := int64(i*2 + 1)
		branch = append(branch, ent(seq, "user", strings.Repeat("问", 300)), ent(seq+1, "assistant", strings.Repeat("答", 500)))
	}
	cs := Build(meta, branch, nil)
	require.Greater(t, len(cs), 2)
	n := 0
	for _, c := range cs {
		for _, it := range c.Items {
			assert.Equal(t, c.DocumentID, it.DocumentID)
			n++
		}
	}
	assert.Equal(t, 11, n, "10 个主人 item + 1 个尾部回复 item")
	last := cs[len(cs)-1].Items
	assert.True(t, strings.HasPrefix(last[len(last)-1].Content, "助手："))

	cs2 := Build(meta, append(append([]transcript.Entry{}, branch...), ent(21, "user", "收到")), nil)
	require.Len(t, cs2, len(cs))
	for i := 0; i < len(cs)-1; i++ {
		assert.Equal(t, cs[i].Hash, cs2[i].Hash)
	}
	tail := cs2[len(cs2)-1].Items
	assert.Equal(t, "助手（上一条）："+strings.Repeat("答", 500)+"\n主人：收到", tail[len(tail)-1].Content)
	assert.Equal(t, "20,21", tail[len(tail)-1].Metadata["seqs"])
}

// TestBuildRedact：全部文本（含标题）先过脱敏；配合 share.RedactText 替换 sk- 密钥、bearer 头与密钥库值。
func TestBuildRedact(t *testing.T) {
	svc := &share.Service{}
	redact := func(s string) string {
		out, _ := svc.RedactText(context.Background(), s)
		return strings.ReplaceAll(out, "hunter2-vault-value", share.RedactPlaceholder)
	}
	branch := []transcript.Entry{
		ent(1, "user", "我的 key 是 sk-test-abcdefghijklmnopqrstuvwx0123，密码 hunter2-vault-value"),
		ent(2, "assistant", `用 curl -H "Authorization: Bearer abcdefghijklmnopqrstuvwxyz012345" 调用`),
	}
	cs := Build(ThreadMeta{ID: "c", Kind: "assistant", Title: "配置 sk-test-abcdefghijklmnopqrstuvwx0123"}, branch, redact)
	got := contents(cs)
	require.Len(t, got, 2)
	assert.Equal(t, "主人：我的 key 是 〔已脱敏〕，密码 〔已脱敏〕", got[0])
	assert.Equal(t, `助手：用 curl -H "〔已脱敏〕" 调用`, got[1])
	assert.Equal(t, "主人与全局助手的对话「配置 〔已脱敏〕」", cs[0].Items[0].Context)
}
