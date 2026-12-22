package coord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 合成凭据：一个按对话密钥登记，一个在密钥库里，一个只能按格式认出。
const (
	fakeChatSecret  = "Zq7-synthetic-chat-91xKd"
	fakeVaultSecret = "synthetic-vault-55TtRr"
	fakeFormat      = "ghp_A1b2C3d4E5f6A1b2C3d4E5f6A1b2C3d4E5f6"
	fakeAll         = fakeChatSecret + " " + fakeVaultSecret + " " + fakeFormat
)

type fakeReadSecrets struct {
	thread string
	err    error
}

func (f fakeReadSecrets) ThreadSecretsStrict(_ context.Context, id string) ([]secrets.ChatValue, error) {
	if f.err != nil {
		return nil, f.err
	}
	if id != f.thread {
		return nil, nil
	}
	return []secrets.ChatValue{{ID: "deploy", Value: fakeChatSecret}}, nil
}

func (f fakeReadSecrets) AllStrict(context.Context) (map[string]string, error) {
	return map[string]string{"API_TOKEN": fakeVaultSecret}, nil
}

// spaceWork 在协调对话 chat 的 Space 里建一条工作线程。
func (e *env) spaceWork(chat apigen.Thread) apigen.Thread {
	e.t.Helper()
	w, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID})
	require.NoError(e.t, err)
	return w
}

func assertNoSecrets(t *testing.T, text, where string) {
	t.Helper()
	for _, s := range []string{fakeChatSecret, fakeVaultSecret, fakeFormat} {
		assert.NotContains(t, text, s, where)
	}
}

// spaceTools 登记 Space 协调者的每个工具。read 为真的会返回线程内容，以 args（<T> 换成目标线程 id）调用时必须经过脱敏。
// 新增工具必须在这里登记：返回线程内容的写上能触发读取的参数。
var spaceTools = map[string]struct {
	read bool
	args string
}{
	ToolListThreads:        {read: true, args: `{"detail":true}`},
	ToolReadThread:         {read: true, args: `{"threadId":"<T>"}`},
	ToolReadThreadActivity: {read: true, args: `{"threadId":"<T>"}`},
	ToolGetThreadStatus:    {read: true, args: `{"threadId":"<T>"}`},
	ToolListSchedules:      {read: true, args: `{}`},
	ToolGetStats:           {read: true, args: `{"kind":"usage","groupBy":"thread"}`},
	ToolCreateThread:       {},
	ToolSendMessage:        {},
	ToolArchiveThread:      {},
	ToolSetSchedule:        {},
	ToolListProjects:       {},
	ToolListModels:         {},
}

func TestSpaceReadToolsRedact(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID, Title: "t " + fakeAll})
	require.NoError(t, err)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	u := e.entry(target.ID, "", "user", "use "+fakeAll, "", "", 1)
	a := e.message(target.ID, u, map[string]any{"role": "bashExecution", "command": "echo " + fakeAll, "output": fakeAll, "exitCode": 0})
	e.entry(target.ID, a, "assistant", "done "+fakeAll, "stop", "", 2)
	args, _ := json.Marshal(map[string]any{"action": "set", "threadId": target.ID, "kind": "every", "every": "1h", "prompt": "go " + fakeVaultSecret + " " + fakeFormat})
	details(t, e.call(chat, ToolSetSchedule, string(args), true))

	seen := map[string]bool{}
	for _, def := range ToolDefs(ToolSet{InSpace: true}) {
		name := def["name"].(string)
		seen[name] = true
		tc, ok := spaceTools[name]
		if !assert.True(t, ok, "%s 没有登记在 spaceTools：返回线程内容的工具必须先脱敏，并在这里登记", name) || !tc.read {
			continue
		}
		r := e.call(chat, name, strings.ReplaceAll(tc.args, "<T>", target.ID), true)
		require.False(t, r.IsError, "%s: %s", name, r.Text)
		d, err := json.Marshal(r.Details)
		require.NoError(t, err)
		assertNoSecrets(t, r.Text, name+" 的文本")
		assertNoSecrets(t, string(d), name+" 的 details")
		if name != ToolGetStats { // 没有用量记录时统计里没有线程标题
			assert.Contains(t, r.Text, "[REDACTED:", "%s 应当读到了含凭据的内容", name)
		}
	}
	for name := range spaceTools {
		assert.True(t, seen[name], "%s 已不在 Space 的工具表里", name)
	}

	for _, url := range []string{"thread://" + target.ID, "thread://"} {
		r := e.readURI(e.row(chat.ID), url)
		require.False(t, r.IsError, r.Content)
		assertNoSecrets(t, r.Content, url)
		assert.Contains(t, r.Content, "[REDACTED:deploy]", url)
	}

	// 全局助手不变
	r := e.call(e.assistant(), ToolReadThread, `{"threadId":"`+target.ID+`"}`, true)
	assert.Contains(t, r.Text, "done "+fakeAll)
}

// 凭据跨在单条上限上：先截断再脱敏会留下认不出来的前半段。
func TestSpaceReadRedactsBeforeTruncating(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	e.entry(target.ID, "", "assistant", strings.Repeat("字", maxSegmentRunes-10)+fakeChatSecret, "stop", "", 1)
	r := e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.NotContains(t, r.Text, fakeChatSecret[:6])
	assert.Contains(t, r.Text, "[REDACTED")
}

// 取不到密钥时拒绝读取，不退回未脱敏的内容。
func TestSpaceReadFailsClosed(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{err: errors.New("db closed")}, fakeReadSecrets{})
	e.entry(target.ID, "", "assistant", "plain body", "stop", "", 1)
	r := e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true)
	assert.True(t, r.IsError)
	assert.True(t, strings.HasPrefix(r.Text, CodeCoordinatorUnavailable+":"), r.Text)
	assert.NotContains(t, r.Text, "plain body")

	// 终态回报保留登记，稍后重投
	details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
	e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: e.report(target.ID).Gen, Status: threads.TurnCompleted, Text: "plain body", HasText: true})
	e.waitReport(target.ID)
	assert.Empty(t, e.sent())
	rep := e.report(target.ID)
	assert.NotNil(t, rep.NextAt)
	assert.Nil(t, rep.SentAt)
}

// 真实密钥库里有一条密文损坏（或换过主密钥）时，那个值已经遮不住：同样拒绝读取，不能跳过它返回明文。
func TestSpaceReadFailsClosedOnUnreadableSecret(t *testing.T) {
	const value = "meadow.lantern.quartz.4471" // 合成值，按格式认不出来
	for name, corrupt := range map[string]string{
		"对话密钥": `UPDATE chat_secrets SET value_enc = x'00'`,
		"密钥库":  `UPDATE secrets SET value_enc = x'00'`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			chat := e.spaceChat(e.space("s", ""))
			target, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID, Title: "title " + value})
			require.NoError(t, err)
			box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
			require.NoError(t, err)
			cs, vault := e.useChatSecrets(), secrets.NewVault(e.st, box)
			e.c.SetReadSecrets(cs, vault)
			e.refer(cs, target, secrets.ChatCreate{Name: "one", Scope: secrets.ChatScopeGlobal, Value: value})
			_, err = vault.Put(e.ctx, "TWO", secrets.ModeEnv, value, nil)
			require.NoError(t, err)
			a := e.entry(target.ID, "", "assistant", "body "+value, "stop", "", 1)
			e.message(target.ID, a, map[string]any{"role": "bashExecution", "command": "env", "output": "body " + value, "exitCode": 0})
			tool := func(name, args string) func() (string, bool) {
				return func() (string, bool) {
					r := e.call(chat, name, strings.ReplaceAll(args, "<T>", target.ID), true)
					return r.Text, r.IsError
				}
			}
			uri := func(query string) func() (string, bool) {
				return func() (string, bool) {
					r := e.readURI(e.row(chat.ID), "thread://"+target.ID+query)
					return r.Content, r.IsError
				}
			}
			reads := map[string]func() (string, bool){
				"read_thread":          tool(ToolReadThread, `{"threadId":"<T>"}`),
				"read_thread 续读":       tool(ToolReadThread, `{"threadId":"<T>","seq":1,"offset":2}`),
				"thread://":            uri(""),
				"thread:// 续读":         uri("?seq=1&offset=2"),
				"list_threads":         tool(ToolListThreads, `{}`),
				"list_threads detail":  tool(ToolListThreads, `{"detail":true}`),
				"get_thread_status":    tool(ToolGetThreadStatus, `{"threadId":"<T>"}`),
				"read_thread_activity": tool(ToolReadThreadActivity, `{"threadId":"<T>"}`),
			}
			for where, read := range reads {
				text, isErr := read()
				require.False(t, isErr, "%s: %s", where, text)
				require.Contains(t, text, "[REDACTED:", where)
			}

			_, err = e.st.DB.ExecContext(e.ctx, corrupt)
			require.NoError(t, err)
			for where, read := range reads {
				text, isErr := read()
				assert.True(t, isErr, where)
				assert.True(t, strings.HasPrefix(text, CodeCoordinatorUnavailable+":"), "%s: %s", where, text)
				assert.Contains(t, text, "tell the owner to re-enter or delete the unreadable secret", where)
				for _, no := range []string{value, "body ", target.Title, "TWO", `"one"`, "/one"} {
					assert.NotContains(t, text, no, "%s：错误里不带内容、标题与密钥名", where)
				}
			}

			// 回报照常送达状态，内容换成原因
			details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
			e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: e.report(target.ID).Gen, Status: threads.TurnCompleted, Text: "body " + value, HasText: true})
			e.waitReport(target.ID)
			got := e.sent()
			require.Len(t, got, 1)
			assert.NotContains(t, got[0], value)
			assert.NotContains(t, got[0], "body ")
			assert.Contains(t, got[0], `"outcome":"completed"`)
			assert.Contains(t, got[0], "re-enter or delete the unreadable secret")
		})
	}
}

func TestSpaceReportsRedact(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	asst := e.assistant()
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	turn := func(ev threads.TurnEvent) string {
		t.Helper()
		ev.ThreadID, ev.Tag = target.ID, e.report(target.ID).Gen
		e.c.TurnEnded(ev)
		e.waitReport(target.ID)
		got := e.sent()
		require.Len(t, got, 1)
		return got[0]
	}
	send := func(from string) {
		t.Helper()
		conv := chat
		if from == "assistant" {
			conv = asst
		}
		details(t, e.call(conv, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
	}

	send("space")
	text := turn(threads.TurnEvent{Status: threads.TurnCompleted, HasText: true, Text: strings.Repeat("字", maxReportRunes-10) + fakeChatSecret})
	assert.NotContains(t, text, fakeChatSecret[:6], "跨在回报上限上的凭据不留前半段")

	send("space")
	text = turn(threads.TurnEvent{Status: threads.TurnError, Error: "auth failed: " + fakeAll})
	assertNoSecrets(t, text, "错误")
	assert.Contains(t, text, "[REDACTED:API_TOKEN]")

	// 工作线程主动回话
	send("space")
	require.NoError(t, e.c.replyToConversation(e.ctx, e.row(target.ID), db.Thread(e.row(chat.ID)), "note "+fakeAll, true))
	got := e.sent()
	require.Len(t, got, 1)
	assertNoSecrets(t, got[0], "回话")

	send("assistant")
	text = turn(threads.TurnEvent{Status: threads.TurnCompleted, HasText: true, Text: "note " + fakeAll})
	assert.Contains(t, text, "note "+fakeAll, "全局助手收到原文")
}

// 已知限制（docs/plan-m56.md「脱敏」）：密钥轮换或删除后控制面不再持有旧值，格式又不像常见凭据时，历史条目里的旧值
// 两种办法都认不出来，Space 协调者会读到明文。这里断言的是现状，不是期望；补上这个缺口时应改成断言不出现。
func TestKnownLimitationRetiredSecretStaysVisible(t *testing.T) {
	const old = "meadow.lantern.quartz.4471" // 合成值，不像任何常见格式
	for name, retire := range map[string]func(*env, *secrets.ChatSecrets, string){
		"轮换": func(e *env, cs *secrets.ChatSecrets, id string) {
			_, _, err := cs.Create(e.ctx, secrets.ChatCreate{Name: id, Scope: secrets.ChatScopeGlobal, Value: "harbor.violet.copper.9023", Overwrite: true})
			require.NoError(e.t, err)
		},
		"删除": func(e *env, cs *secrets.ChatSecrets, id string) {
			ok, _, err := cs.Delete(e.ctx, secrets.ChatScopeGlobal, "", id)
			require.NoError(e.t, err)
			require.True(e.t, ok)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			chat := e.spaceChat(e.space("s", ""))
			target, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID, Title: "t " + old})
			require.NoError(t, err)
			cs := e.useChatSecrets()
			e.c.SetReadSecrets(cs, nil)
			id := e.refer(cs, target, secrets.ChatCreate{Name: "retired", Scope: secrets.ChatScopeGlobal, Value: old})
			b := e.message(target.ID, "", map[string]any{"role": "bashExecution", "command": "true", "output": "env " + old, "exitCode": 0})
			e.entry(target.ID, b, "assistant", "history "+old, "stop", "", 1)
			outputs := func() map[string]string {
				t.Helper()
				out := map[string]string{
					ToolReadThread:         e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true).Text,
					ToolReadThreadActivity: e.call(chat, ToolReadThreadActivity, `{"threadId":"`+target.ID+`"}`, true).Text,
					ToolGetThreadStatus:    e.call(chat, ToolGetThreadStatus, `{"threadId":"`+target.ID+`"}`, true).Text,
					ToolListThreads:        e.call(chat, ToolListThreads, `{"detail":true}`, true).Text,
					"thread://":            e.readURI(e.row(chat.ID), "thread://"+target.ID).Content,
				}
				details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
				e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: e.report(target.ID).Gen, Status: threads.TurnCompleted, Text: "history " + old, HasText: true})
				e.waitReport(target.ID)
				got := e.sent()
				require.Len(t, got, 1)
				out["回报"] = got[0]
				return out
			}
			for where, text := range outputs() {
				assert.NotContains(t, text, old, "%s：现行值必须遮住", where)
				assert.Contains(t, text, "[REDACTED:retired]", where)
			}
			retire(e, cs, id)
			for where, text := range outputs() {
				assert.Contains(t, text, old, "%s：已知限制变了，请更新 docs/plan-m56.md 与本用例", where)
			}
		})
	}
}
