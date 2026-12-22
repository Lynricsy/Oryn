package coord

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func (f fakeReadSecrets) ThreadSecrets(_ context.Context, id string, _ []string) ([]secrets.ChatValue, error) {
	if f.err != nil {
		return nil, f.err
	}
	if id != f.thread {
		return nil, nil
	}
	return []secrets.ChatValue{{ID: "deploy", Value: fakeChatSecret}}, nil
}

func (f fakeReadSecrets) All(context.Context) (map[string]string, error) {
	return map[string]string{"API_TOKEN": fakeVaultSecret}, nil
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
	ToolListThreads:   {read: true, args: `{}`},
	ToolReadThread:    {read: true, args: `{"threadId":"<T>"}`},
	ToolListSchedules: {read: true, args: `{}`},
	ToolGetStats:      {read: true, args: `{"kind":"usage","groupBy":"thread"}`},
	ToolCreateThread:  {},
	ToolSendMessage:   {},
	ToolArchiveThread: {},
	ToolSetSchedule:   {},
	ToolListProjects:  {},
	ToolListModels:    {},
}

func TestSpaceReadToolsRedact(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID, Title: "t " + fakeAll})
	require.NoError(t, err)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	u := e.entry(target.ID, "", "user", "use "+fakeAll, "", "", 1)
	e.entry(target.ID, u, "assistant", "done "+fakeAll, "stop", "", 2)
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
	target := e.work("w")
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	e.entry(target.ID, "", "assistant", strings.Repeat("字", maxMessageRunes-10)+fakeChatSecret, "stop", "", 1)
	r := e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.NotContains(t, r.Text, fakeChatSecret[:6])
	assert.Contains(t, r.Text, "[REDACTED")
}

// 取不到密钥时拒绝读取，不退回未脱敏的内容。
func TestSpaceReadFailsClosed(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.work("w")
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

func TestSpaceReportsRedact(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	asst := e.assistant()
	target := e.work("w")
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
