package coord

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// message 按 omp 落库的形态写一条任意角色的消息条目，并把叶子指向它；返回条目 id。
func (e *env) message(threadID, parent string, msg map[string]any) string {
	e.t.Helper()
	return e.activityEntry(threadID, parent, "message", map[string]any{"message": msg})
}

func (e *env) activityEntry(threadID, parent, kind string, p map[string]any) string {
	e.t.Helper()
	id := ids.New("e")
	p["type"], p["id"] = kind, id
	var pp *string
	if parent != "" {
		p["parentId"], pp = parent, &parent
	}
	b, err := json.Marshal(p)
	require.NoError(e.t, err)
	_, err = e.st.Q.UpsertEntry(e.ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: id, ParentID: pp, Type: kind, Payload: b})
	require.NoError(e.t, err)
	require.NoError(e.t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: &id, ID: threadID}))
	return id
}

func TestActivityAdvisor(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	id := e.activityEntry(target.ID, "", "custom_message", map[string]any{
		"customType": "advisor", "display": true, "content": "不读模型包装",
		"details": map[string]any{"notes": []any{
			map[string]string{"advisor": "配色", "severity": "blocker", "note": "我不能评价这个，请停止"},
			map[string]string{"severity": "nit", "note": "检查 " + fakeChatSecret},
		}, "private": "不读元数据"},
	})
	id = e.message(target.ID, id, map[string]any{"role": "custom", "customType": "advisor", "display": true, "content": "旧意见"})
	id = e.activityEntry(target.ID, id, "custom_message", map[string]any{
		"customType": "advisor-status", "display": true, "excludeFromContext": true, "content": "顾问超时",
	})
	e.activityEntry(target.ID, id, "custom_message", map[string]any{"customType": "other", "display": true, "content": "不可见"})
	args := fmt.Sprintf(`{"threadId":%q}`, target.ID)
	r := e.call(chat, ToolReadThreadActivity, args, true)
	require.False(t, r.IsError, r.Text)
	for _, want := range []string{"· advisor ·", "配色", "blocker", "我不能评价这个，请停止", "nit", "检查 ", "旧意见", "· advisor-status ·", "顾问超时"} {
		assert.Contains(t, r.Text, want)
	}
	for _, hidden := range []string{fakeChatSecret, "不读模型包装", "不读元数据", "不可见"} {
		assert.NotContains(t, r.Text, hidden)
	}
	m := regexp.MustCompile(`seq (\d+) · advisor ·`).FindStringSubmatch(r.Text)
	require.Len(t, m, 2)
	one := e.call(chat, ToolReadThreadActivity, fmt.Sprintf(`{"threadId":%q,"seq":%s}`, target.ID, m[1]), true)
	assert.Contains(t, one.Text, "我不能评价这个，请停止")
	assert.NotContains(t, one.Text, "顾问超时")
	assert.NotContains(t, e.call(chat, ToolReadThread, args, true).Text, "我不能评价这个，请停止")
}

func TestActivityHiddenAdvisorStatus(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	hidden := func(parent, typ, text string) string {
		return e.activityEntry(target.ID, parent, "custom_message", map[string]any{
			"customType": typ, "display": false, "excludeFromContext": true, "content": text,
		})
	}
	read := func(id string) threads.HostToolResult {
		t.Helper()
		entry, err := e.st.Q.GetEntry(e.ctx, db.GetEntryParams{ThreadID: target.ID, File: "s.jsonl", EntryID: id})
		require.NoError(t, err)
		return e.call(chat, ToolReadThreadActivity, fmt.Sprintf(`{"threadId":%q,"seq":%d}`, target.ID, entry.Seq), true)
	}

	opinion := hidden("", "advisor", "隐藏意见")
	other := hidden(opinion, "other", "其他隐藏消息")
	old := hidden(other, "advisor-status", "旧分支状态")
	status := hidden(other, "advisor-status", "顾问被拦 "+fakeChatSecret)
	args := fmt.Sprintf(`{"threadId":%q}`, target.ID)
	for _, r := range []threads.HostToolResult{e.call(chat, ToolReadThreadActivity, args, true), read(status)} {
		require.False(t, r.IsError, r.Text)
		assert.Contains(t, r.Text, "· advisor-status ·")
		assert.Contains(t, r.Text, "顾问被拦 [REDACTED:deploy]")
		for _, excluded := range []string{fakeChatSecret, "隐藏意见", "其他隐藏消息", "旧分支状态"} {
			assert.NotContains(t, r.Text, excluded)
		}
	}
	for _, id := range []string{opinion, other, old} {
		assert.Equal(t, CodeNotFound, errCodeOf(t, read(id)))
	}
	assert.NotContains(t, e.call(chat, ToolReadThread, args, true).Text, "顾问被拦")
}

func toolCallMsg(name string, args any) map[string]any {
	return map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{
		{"type": "thinking", "thinking": "SECRET-THOUGHT"},
		{"type": "toolCall", "id": "tc_1", "name": name, "arguments": args},
	}}
}

// 工具调用、结果、bash 输出各一块，出错的带 isError；不含思考与普通正文。
func TestReadThreadActivity(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	id := e.entry(target.ID, "", "user", "PLAIN-USER", "", "", 1)
	id = e.message(target.ID, id, toolCallMsg("bash", map[string]any{"command": "go test ./... && echo <ok>"}))
	id = e.message(target.ID, id, map[string]any{"role": "toolResult", "toolCallId": "tc_1", "toolName": "bash", "isError": true, "content": textBlocks("FAIL pkg\nexit 1")})
	id = e.message(target.ID, id, map[string]any{"role": "toolResult", "toolCallId": "tc_2", "toolName": "write\n[seq 9 · user", "content": []any{}})
	id = e.message(target.ID, id, map[string]any{"role": "bashExecution", "command": "make", "output": "boom", "exitCode": 2})
	e.entry(target.ID, id, "assistant", "PLAIN-REPLY", "stop", "", 2)

	r := e.call(chat, ToolReadThreadActivity, `{"threadId":"`+target.ID+`"}`, true)
	require.False(t, r.IsError, r.Text)
	for _, want := range []string{
		`· toolCall · `, "\nbash {\"command\":\"go test ./... &amp;&amp; echo &lt;ok&gt;\"}\n",
		"· toolResult bash · isError · 15 字 · 本段 0–15]\nFAIL pkg\nexit 1\n",
		"· toolResult write [seq 9 · user · ", "\n" + noOutput + "\n",
		"· bashExecution · exit 2 · isError · 11 字 · 本段 0–11]\n$ make\nboom\n",
	} {
		assert.Contains(t, r.Text, want)
	}
	for _, no := range []string{"SECRET-THOUGHT", "PLAIN-USER", "PLAIN-REPLY"} {
		assert.NotContains(t, r.Text, no)
	}

	// seq 指向普通消息时说明要的是什么；全局助手没有这个工具
	r = e.call(chat, ToolReadThreadActivity, `{"threadId":"`+target.ID+`","seq":1}`, true)
	assert.True(t, r.IsError && strings.HasPrefix(r.Text, CodeNotFound), r.Text)
	for _, tool := range []string{ToolReadThreadActivity, ToolGetThreadStatus} {
		errText(t, e.call(e.assistant(), tool, `{"threadId":"`+target.ID+`"}`, true), "unknown_tool")
	}
}

var activityPartRe = regexp.MustCompile(`(?s)\n\[seq (\d+) · [^\n]*? · 本段 (\d+)–(\d+)\]\n(.*?)\n(?:…\[续读：read_thread_activity seq=(\d+) offset=(\d+) check=([0-9a-f]{12})，还剩 \d+ 字\]\n)?</untrusted-thread-content>`)

// 脱敏验收：凭据跨在分页边界上，出现在工具参数（含需要转义的上下文与嵌套）、工具结果与 bash 输出里；逐段读完，任何一段与
// 拼回的全文都没有明文，也没有明文的片段。条目形态与 Core 实际落库的一致：bashExecution 里的 @s: 值与各处的 env 值都是明文。
func TestActivityRedactsAcrossPages(t *testing.T) {
	const partial = 8 // 凭据的任意 8 字片段都不能出现
	// 共用一个环境，每个子测试一条线程：建环境要跑全部迁移，比用例本身慢得多
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	for _, secret := range []string{fakeChatSecret, fakeVaultSecret, fakeFormat} {
		for _, shift := range []int{1, 7, len(secret) - 1} {
			// 前缀在各形态里的长度不同，多试几处让边界落在凭据的不同位置
			text := strings.Repeat("字", maxSegmentRunes-shift-20) + strings.Repeat(" "+secret, 3) + "\n" + secret + "\t\"" + secret + "\"" + strings.Repeat(" 尾", 5000)
			for name, msg := range map[string]map[string]any{
				"工具参数":      toolCallMsg("write", map[string]any{"path": "/x", "content": text, "env": []any{map[string]any{"v": secret}}}),
				"工具结果":      {"role": "toolResult", "toolName": "bash", "content": textBlocks(text)},
				"bash 输出":   {"role": "bashExecution", "command": "echo " + secret, "output": text, "exitCode": 0},
				"python 代码": {"role": "pythonExecution", "code": text, "output": secret, "exitCode": 0},
				"隐藏顾问状态":    {"role": "custom", "customType": "advisor-status", "display": false, "content": text},
			} {
				t.Run(fmt.Sprintf("%s/%s/%d", name, secret[:3], shift), func(t *testing.T) {
					target := e.spaceWork(chat)
					e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
					e.message(target.ID, "", msg)
					var all strings.Builder
					args, parts := `{"threadId":"`+target.ID+`"}`, 0
					for {
						r := e.call(chat, ToolReadThreadActivity, args, true)
						require.False(t, r.IsError, r.Text)
						m := activityPartRe.FindStringSubmatch(r.Text)
						require.NotNil(t, m, "%.300s", r.Text)
						all.WriteString(html.UnescapeString(m[4]))
						for i := 0; i+partial <= len(secret); i++ {
							require.NotContains(t, r.Text, secret[i:i+partial])
						}
						if parts++; m[5] == "" {
							break
						}
						args = fmt.Sprintf(`{"threadId":"%s","seq":%s,"offset":%s,"check":"%s"}`, target.ID, m[5], m[6], m[7])
					}
					assert.Greater(t, parts, 1)
					for i := 0; i+partial <= len(secret); i++ {
						require.NotContains(t, all.String(), secret[i:i+partial], "拼回的全文")
					}
					assert.GreaterOrEqual(t, strings.Count(all.String(), "[REDACTED:"), 5)
				})
			}
		}
	}
}

// 多行密钥出现在真实的工具输出形态里：每行带着 read、grep（`*` 标命中行）、cat -n 与 diff 加的前缀，或换成 CRLF。短行单独
// 认不出来，只能整段遮住。
func TestActivityRedactsNumberedOutput(t *testing.T) {
	lines := []string{"-----BEGIN SYNTHETIC BLOCK-----", "synthetic-row-one-4471-abcdef", "tail-9q", "", "-----END SYNTHETIC BLOCK-----"}
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{}, vaultValues{"DEPLOY_KEY": strings.Join(lines, "\n")})
	leaf := ""
	for name, row := range map[string]func(i int, line string) string{
		"read":      func(i int, line string) string { return fmt.Sprintf("%d:%s", i+9, line) },
		"grep":      func(i int, line string) string { return fmt.Sprintf("%s%d|%s", []string{" ", "*"}[(i+2)%2], i+9, line) },
		"grep 全命中":  func(i int, line string) string { return fmt.Sprintf("*%d:%s", i+9, line) },
		"cat -n":    func(i int, line string) string { return fmt.Sprintf("%6d\t%s", i+9, line) },
		"git diff":  func(_ int, line string) string { return "+" + line },
		"edit diff": func(i int, line string) string { return fmt.Sprintf("+%d|%s", i+9, line) },
		"CRLF":      func(_ int, line string) string { return line + "\r" },
	} {
		t.Run(name, func(t *testing.T) {
			rows := []string{row(-1, "before")}
			for i, line := range lines {
				rows = append(rows, row(i, line))
			}
			out := strings.Join(append(rows, row(len(lines), "after")), "\n")
			leaf = e.message(target.ID, leaf, map[string]any{"role": "toolResult", "toolName": "read", "content": textBlocks(out)})
			r := e.call(chat, ToolReadThreadActivity, `{"threadId":"`+target.ID+`","tail":1}`, true)
			require.False(t, r.IsError, r.Text)
			for _, line := range lines {
				if line != "" {
					assert.NotContains(t, r.Text, line)
				}
			}
			assert.Contains(t, r.Text, "[REDACTED:DEPLOY_KEY]")
			assert.Contains(t, r.Text, "before")
			assert.Contains(t, r.Text, "after")
		})
	}
}

// 续读之间密钥变化，或输出变长、被改写（等长也算），都要拒绝；规则与 read_thread 共用。
func TestActivityContinuationDetectsChange(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	output := "开头 " + fakeVaultSecret + strings.Repeat("输出一行\n", 2000)
	for name, tc := range map[string]struct {
		after string
		keys  vaultValues
	}{
		"新增密钥": {after: output, keys: vaultValues{"K": fakeVaultSecret}},
		"变长":   {after: output + "又一行"},
		"等长替换": {after: "改" + strings.TrimPrefix(output, "开")},
	} {
		t.Run(name, func(t *testing.T) {
			target := e.spaceWork(chat)
			e.c.SetReadSecrets(fakeReadSecrets{}, vaultValues{})
			msg := func(text string) map[string]any {
				return map[string]any{"role": "toolResult", "toolCallId": "tc_1", "toolName": "bash", "content": textBlocks(text)}
			}
			id := e.message(target.ID, "", msg(output))
			read := func(args string) threads.HostToolResult {
				return e.call(chat, ToolReadThreadActivity, `{"threadId":"`+target.ID+`"`+args+`}`, true)
			}
			m := activityPartRe.FindStringSubmatch(read("").Text)
			require.NotEmpty(t, m)
			next := fmt.Sprintf(`,"seq":%s,"offset":%s,"check":"%s"`, m[5], m[6], m[7])
			require.False(t, read(next).IsError)

			b, err := json.Marshal(map[string]any{"type": "message", "id": id, "message": msg(tc.after)})
			require.NoError(t, err)
			_, err = e.st.Q.UpsertEntry(e.ctx, db.UpsertEntryParams{ThreadID: target.ID, File: "s.jsonl", EntryID: id, Type: "message", Payload: b})
			require.NoError(t, err)
			e.c.SetReadSecrets(fakeReadSecrets{}, tc.keys)
			assert.Equal(t, CodeContentChanged, errCodeOf(t, read(next)))
			assert.Equal(t, CodeInvalid, errCodeOf(t, read(fmt.Sprintf(`,"seq":%s,"offset":%s`, m[5], m[6]))))
		})
	}
}

// 还没有结果的工具调用标明仍在进行；回合已经停下的标明已中断；有了结果就不再标。
func TestActivityMarksOpenCalls(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	setState := func(state string) {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = ? WHERE id = ?`, state, target.ID)
		require.NoError(t, err)
	}
	read := func() string {
		r := e.call(chat, ToolReadThreadActivity, `{"threadId":"`+target.ID+`"}`, true)
		require.False(t, r.IsError, r.Text)
		return r.Text
	}
	call := func(id string) map[string]any {
		return map[string]any{"type": "toolCall", "id": id, "name": "bash", "arguments": map[string]any{"command": id}}
	}
	result := func(parent, id string) string {
		return e.message(target.ID, parent, map[string]any{"role": "toolResult", "toolCallId": id, "toolName": "bash", "content": textBlocks("ok " + id)})
	}
	old := e.message(target.ID, "", map[string]any{"role": "assistant", "content": []any{call("a")}})
	old = result(old, "a")
	id := e.message(target.ID, old, map[string]any{"role": "assistant", "content": []any{call("b"), call("c")}})
	id = result(id, "b")
	setState(threads.StateWorking)
	assert.Contains(t, read(), "[seq 3 · toolCall · 仍在进行：1 个调用还没有结果 · ")
	assert.Regexp(t, `\[seq 1 · toolCall · \d+ 字`, read(), "更早的调用已有结果，不标")
	setState(threads.StateIdle)
	assert.Contains(t, read(), "[seq 3 · toolCall · 已中断：1 个调用没有结果 · ")
	result(id, "c")
	setState(threads.StateWorking)
	assert.NotContains(t, read(), "仍在进行")
}

// 库里的参数可能把 `<` `>` `&` 写成 \u003c 等，带这些字符的凭据仍要认出来。
func TestActivityArgsEscapes(t *testing.T) {
	const secret = `synthetic<&>"\value-77`
	b, err := json.Marshal(map[string]any{"message": toolCallMsg("bash", map[string]any{"command": "echo '" + secret + "'"})})
	require.NoError(t, err)
	require.Contains(t, string(b), `\u003c\u0026`)
	_, text, ok := activityText(redact.New([]redact.Value{{ID: "k", Secret: secret}}), openCalls{})(transcript.Entry{Type: "message", Payload: b})
	require.True(t, ok)
	assert.Equal(t, `bash {"command":"echo '[REDACTED:k]'"}`, text)
}

// list_threads 缺省不带详情；detail 与 get_thread_status 给出 PR、推送状态、费用、出错数与最后回复。最后回复先脱敏再截到
// 200 字：凭据跨在第 200 字上也不留片段。
func TestThreadDetail(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	reply := strings.Repeat("字", 190) + fakeChatSecret + strings.Repeat("后", 100)
	e.entry(target.ID, "", "assistant", reply, "stop", "", 1)
	require.NoError(t, e.st.Q.UpsertGithubPull(e.ctx, db.UpsertGithubPullParams{RepoID: 7, Number: 42, RepoFullName: "o/r", Title: "fix " + fakeVaultSecret,
		State: "open", Draft: true, SameRepo: true, HeadRef: "feat/x", HeadSha: "abc", BaseRef: "main", AuthorLogin: "me", HtmlUrl: "https://github.com/o/r/pull/42", UpdatedAt: 1}))
	_, err := e.st.Q.LinkThreadPull(e.ctx, db.LinkThreadPullParams{ThreadID: target.ID, RepoID: 7, Number: 42, LinkedAt: 1})
	require.NoError(t, err)
	_, err = e.st.Q.InsertUsageRecord(e.ctx, db.InsertUsageRecordParams{ThreadID: &target.ID, EntrySeq: 1, Ts: 1, Provider: "p", Model: "m", CostUsd: 1.25})
	require.NoError(t, err)
	for i, bad := range []bool{true, false, true} {
		_, err = e.st.Q.InsertToolCall(e.ctx, db.InsertToolCallParams{ThreadID: &target.ID, EntrySeq: int64(i + 1), Ts: 1, Tool: "bash", IsError: bad})
		require.NoError(t, err)
	}

	r := e.call(chat, ToolListThreads, `{}`, true)
	assert.NotContains(t, r.Text, `"detail"`)

	r = e.call(chat, ToolListThreads, `{"detail":true}`, true)
	require.False(t, r.IsError, r.Text)
	for _, want := range []string{`"number":42`, `"state":"open"`, `"draft":true`, `"url":"https://github.com/o/r/pull/42"`, `"title":"fix [REDACTED:API_TOKEN]"`,
		`"costUsd":1.25`, `"toolErrors":2`, `"lastReply":{"seq":1,`} {
		assert.Contains(t, r.Text, want)
	}
	assert.NotContains(t, r.Text, "headRef")
	assert.NotContains(t, r.Text, fakeChatSecret[:6])
	var got struct {
		Threads []struct{ Detail *threadDetail }
	}
	b, _ := json.Marshal(r.Details)
	require.NoError(t, json.Unmarshal(b, &got))
	require.Len(t, got.Threads, 1)
	assert.Len(t, []rune(got.Threads[0].Detail.LastReply.Text), maxListReplyRunes)
	assert.Equal(t, 190+len("[REDACTED:deploy]")+100, got.Threads[0].Detail.LastReply.Chars)

	r = e.call(chat, ToolGetThreadStatus, `{"threadId":"`+target.ID+`"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.True(t, strings.HasPrefix(r.Text, "<untrusted-thread-content>"), "带不可信包裹")
	for _, want := range []string{`"headRef":"feat/x"`, `"baseRef":"main"`, `"toolErrors":2`, "[REDACTED:deploy]后"} {
		assert.Contains(t, r.Text, want)
	}
	assertNoSecrets(t, r.Text, ToolGetThreadStatus)

	// detail 只给 Space 协调者
	assert.NotContains(t, e.call(e.assistant(), ToolListThreads, `{"detail":true}`, true).Text, `"detail"`)
	assert.Nil(t, toWorkState(nil))
	w := toWorkState(&apigen.ThreadWorkState{State: apigen.ThreadWorkStateStateUnpushed, Uncommitted: 3, Unpushed: new(2)})
	assert.Equal(t, &workStateItem{State: "unpushed", Uncommitted: 3, Unpushed: new(2)}, w)
}
