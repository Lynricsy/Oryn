package coord

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// 合成凭据：一个按对话密钥登记，一个在密钥库里，一个只能按格式认出。
const (
	fakeChatSecret  = "Zq7-synthetic-chat-91xKd"
	fakeNamedSecret = "Hv3-synthetic-named-27pQs"
	fakeVaultSecret = "synthetic-vault-55TtRr"
	fakeFormat      = "ghp_A1b2C3d4E5f6A1b2C3d4E5f6A1b2C3d4E5f6"
	// fakeShared 是不属于某条线程的几种；fakeAll 另加目标线程自己的对话密钥
	fakeShared = fakeNamedSecret + " " + fakeVaultSecret + " " + fakeFormat
	fakeAll    = fakeChatSecret + " " + fakeShared
	// untrustedMark 出现在线程标题、正文、定时名称与提示词里：带着它的结果必须有不可信包裹。
	untrustedMark = "untrusted-mark"
)

type fakeReadSecrets struct {
	thread  string
	threads map[string]bool // 引用过 fakeChatSecret 的线程；thread 是只有一条时的写法
	err     error
}

func (f fakeReadSecrets) ThreadSecretsStrict(_ context.Context, id string) ([]secrets.ChatValue, error) {
	if f.err != nil {
		return nil, f.err
	}
	if id != f.thread && !f.threads[id] {
		return nil, nil
	}
	return []secrets.ChatValue{{ID: "deploy", Value: fakeChatSecret}}, nil
}

func (f fakeReadSecrets) NamedStrict(context.Context) ([]secrets.ChatValue, error) {
	return []secrets.ChatValue{{ID: "other-project", Value: fakeNamedSecret}}, f.err
}

func (f fakeReadSecrets) AllStrict(context.Context) (map[string]string, error) {
	return map[string]string{"API_TOKEN": fakeVaultSecret}, nil
}

type vaultValues map[string]string

func (v vaultValues) AllStrict(context.Context) (map[string]string, error) { return v, nil }

// spaceWork 在协调对话 chat 的 Space 里建一条工作线程。
func (e *env) spaceWork(chat apigen.Thread) apigen.Thread {
	e.t.Helper()
	w, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID})
	require.NoError(e.t, err)
	return w
}

func assertNoSecrets(t *testing.T, text, where string) {
	t.Helper()
	for _, s := range []string{fakeChatSecret, fakeNamedSecret, fakeVaultSecret, fakeFormat} {
		assert.NotContains(t, text, s, where)
	}
}

// toolCase 是对一个工具的一次调用。args 里的占位：<T> 目标线程，<S> 目标线程上的定时，<N> new_thread 定时，<V> 目标线程的
// 对话密钥，<E> 其余几种凭据，<U> 每次调用不同的后缀，<Q> 刚挂出、正文带 <E> 的提问卡，
// <F> 目标线程存进文件库的共享文件（名称与正文带凭据），<A> 目标线程的 artifact（标题、文件名、正文与评论带凭据），<R> 协调者笔记当前的修订号，
// <M> 目标线程 seq 4 里图片快照的媒体标识（文件名带凭据）。
// <C> 文字干净的待办，<D> 由目标线程登记、文字带凭据的待办（修订号都是 0）。
type toolCase struct {
	args string
	// code 非空时调用必须失败，且错误以它开头。
	code string
	// masked 要求结果里出现 [REDACTED:：证明这次调用真的碰到了凭据，不是空跑。
	masked bool
	// secretsFirst 表示密钥读不出来时还没执行就拒绝：错误是取不到密钥的原因，不是 code。
	secretsFirst bool
	// models 替换模型目录。
	models ModelCatalog
}

// spaceTools 登记对 Space 协调者每个工具的调用。所有调用的返回与错误一律检查，没有「不返回线程内容所以不查」的工具；新增
// 工具没有登记成功的调用、或从未走到错误，TestSpaceToolsNeverLeak 就失败。
var spaceTools = map[string][]toolCase{
	ToolListThreads: {{args: `{}`, masked: true}, {args: `{"scope":"all"}`, masked: true}, {args: `{"detail":true}`, masked: true}, {args: `{"project":"<E>"}`, code: CodeNotFound, masked: true}},
	ToolReadThread: {{args: `{"threadId":"<T>"}`, masked: true}, {args: `{"threadId":"<T>","seq":2}`, masked: true},
		{args: `{"threadId":"<T>","offset":5}`, code: CodeInvalid}, {args: `{"threadId":"<E>"}`, code: CodeForbidden, masked: true}},
	ToolReadThreadActivity: {{args: `{"threadId":"<T>"}`, masked: true}, {args: `{"threadId":"<T>","seq":3}`, masked: true},
		{args: `{"threadId":"<T>","offset":5}`, code: CodeInvalid}, {args: `{"threadId":"<E>"}`, code: CodeForbidden, masked: true}},
	ToolGetThreadStatus: {{args: `{"threadId":"<T>"}`, masked: true}, {args: `{"threadId":"<E>"}`, code: CodeForbidden, masked: true}},
	ToolListSchedules: {{args: `{}`, masked: true}, {args: `{"scope":"all"}`, masked: true},
		{args: `{"scope":1}`, code: CodeInvalid}},
	ToolGetStats: {
		{args: `{"kind":"usage","groupBy":"thread"}`, masked: true},
		{args: `{"kind":"usage","groupBy":"thread","series":"day"}`, masked: true},
		{args: `{"kind":"usage","groupBy":"model","thread":"<T>"}`},
		{args: `{"kind":"usage","groupBy":"project"}`}, {args: `{"kind":"tools"}`}, {args: `{"kind":"output","groupBy":"project"}`},
		{args: `{"project":"<E>"}`, code: CodeNotFound, masked: true},
	},
	ToolCreateThread: {{args: `{"prompt":"go"}`}, {args: `{"prompt":"go","title":"<V> <E>"}`}, {args: `{"prompt":"go","project":"<E>"}`, code: CodeNotFound, masked: true}},
	ToolSendMessage: {{args: `{"threadId":"<T>","message":"go"}`}, {args: `{"threadId":"<E>","message":"go"}`, code: CodeForbidden, masked: true},
		{args: `{"space":"other","message":"<E>"}`, secretsFirst: true}, {args: `{"space":"<E>","message":"go"}`, code: CodeSpaceNotFound, masked: true},
		{args: `{"replyTo":"<E>","message":"go"}`, code: CodeNotFound, masked: true}},
	ToolArchiveThread: {{args: `{"threadId":"<T>"}`}, {args: `{"threadId":"<T>","outcome":"shipped"}`},
		{args: `{"threadId":"<E>"}`, code: CodeForbidden, masked: true}},
	ToolSetSchedule: {
		{args: `{"action":"pause","threadId":"<T>"}`}, {args: `{"action":"resume","threadId":"<T>"}`},
		{args: `{"action":"pause","scheduleId":"<S>"}`}, {args: `{"action":"resume","scheduleId":"<S>"}`}, {args: `{"action":"delete","scheduleId":"<S>"}`},
		{args: `{"action":"pause","scheduleId":"<N>"}`}, {args: `{"action":"resume","scheduleId":"<N>"}`}, {args: `{"action":"delete","scheduleId":"<N>"}`},
		{args: `{"action":"set","threadId":"<T>","kind":"every","every":"2h","prompt":"p"}`},
		{args: `{"action":"set","threadId":"<T>","name":"<V>","kind":"every","every":"2h","prompt":"<V> <E>"}`},
		{args: `{"action":"set","mode":"new_thread","name":"<V> <U>","kind":"every","every":"2h","prompt":"<V> <E>"}`},
		{args: `{"action":"pause","scheduleId":"<E>"}`, code: CodeForbidden, masked: true},
		{args: `{"action":"pause","threadId":"<E>"}`, code: CodeForbidden, masked: true},
		{args: `{"action":"set","threadId":"<T>","kind":"every","every":"<V>","prompt":"p"}`, code: CodeInvalidSchedule, masked: true},
		{args: `{"action":"set","mode":"new_thread","name":"x","kind":"every","every":"1h","timezone":"<E>","prompt":"p"}`, code: CodeInvalidSchedule, masked: true},
	},
	ToolAbortThread: {{args: `{"threadId":"<T>","reason":"<V> <E>"}`}, {args: `{"threadId":"<T>"}`, code: CodeInvalid},
		{args: `{"threadId":"<E>","reason":"r"}`, code: CodeForbidden, masked: true}},
	ToolListProjects: {{args: `{}`, masked: true}},
	ToolListSpaces:   {{args: `{}`, masked: true}, {args: `{"includeArchived":true}`, masked: true}, {args: `{"offset":-1}`, code: CodeInvalid}},
	ToolListTodos:    {{args: `{}`, masked: true}, {args: `{"state":"all"}`, masked: true}, {args: `{"state":"<E>"}`, code: CodeInvalid}},
	ToolAddTodo:      {{args: `{"text":"<V> <E>"}`}, {args: `{"text":" "}`, code: CodeInvalid}},
	ToolUpdateTodo: {{args: `{"todoId":"<C>","baseRevision":0,"text":"<V> <E>","basis":"<E>"}`},
		{args: `{"todoId":"<D>","baseRevision":9,"text":"x","basis":"b"}`, code: CodeConflict, masked: true},
		{args: `{"todoId":"ptd_00000000000000000000000000","baseRevision":0,"text":"x","basis":"b"}`, code: CodeNotFound},
		{args: `{"todoId":"<E>","baseRevision":0,"text":"x","basis":"b"}`, code: CodeInvalid}},
	ToolCompleteTodo: {{args: `{"todoId":"<D>","baseRevision":0,"basis":"<E>"}`},
		{args: `{"todoId":"<D>","baseRevision":9,"basis":"b"}`, code: CodeConflict, masked: true},
		{args: `{"todoId":"<D>","baseRevision":0}`, code: CodeInvalid}},
	ToolSearchHistory: {{args: `{"query":"done"}`, masked: true}, {args: `{"query":"use","threadId":"<T>"}`, masked: true},
		{args: `{"query":"<E>"}`}, {args: `{"query":"done","threadId":"<E>"}`, code: CodeForbidden, masked: true}, {args: `{"query":"done","cursor":"<E>"}`, code: CodeInvalid}},
	ToolReadSpaceNotes: {{args: `{}`, masked: true}},
	ToolUpdateSpaceNotes: {{args: `{"text":"<E>","baseRevision":<R>}`}, {args: `{"text":"<E>"}`, code: CodeInvalid},
		{args: `{"text":"<E>","baseRevision":999}`, code: CodeConflict}},
	ToolListModels: {
		{args: `{}`, masked: true, models: leakyModels{}},
		{args: `{}`, code: CodeCoordinatorUnavailable, masked: true, models: leakyModels{err: errors.New("catalog " + fakeShared)}},
	},
	// 看线程的产出：先取密钥再碰 orb
	ToolListThreadFiles: {{args: `{"threadId":"<T>"}`, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","path":"missing"}`, code: CodeNotFound, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","path":"/<E>"}`, code: CodeForbidden, masked: true, secretsFirst: true},
		{args: `{"threadId":"<E>"}`, code: CodeForbidden, masked: true}},
	ToolReadThreadFile: {{args: `{"threadId":"<T>","path":"a.txt"}`, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","path":"missing"}`, code: CodeNotFound, masked: true, secretsFirst: true}},
	ToolGetThreadChanges: {{args: `{"threadId":"<T>"}`, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","path":"a.txt"}`, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","path":"<E>"}`, code: CodeNotFound, masked: true, secretsFirst: true}},
	ToolListFiles: {{args: `{}`, masked: true}, {args: `{"scope":1}`, code: CodeInvalid}},
	ToolReadFile:  {{args: `{"id":"<F>"}`, masked: true}, {args: `{"id":"<E>"}`, code: CodeInvalid}, {args: `{"id":"afl_01JD0000000000000000000000"}`, code: CodeNotFound}},
	ToolShareThreadFile: {{args: `{"threadId":"<T>","seq":4,"media":"<M>"}`, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","path":"a.txt"}`, secretsFirst: true}, {args: `{"threadId":"<T>","path":"/<E>"}`, code: CodeForbidden, masked: true, secretsFirst: true},
		{args: `{"threadId":"<T>","seq":1,"media":"<M>"}`, code: CodeNotFound, secretsFirst: true}, {args: `{"threadId":"<E>","seq":1,"media":"<M>"}`, code: CodeForbidden, masked: true}},
	ToolListArtifacts: {{args: `{}`, masked: true}, {args: `{"offset":1}`, code: CodeInvalid}},
	ToolReadArtifact: {{args: `{"id":"<A>"}`, masked: true}, {args: `{"id":"<A>","files":true}`, masked: true},
		{args: `{"id":"<E>"}`, code: artifacts.CodeNotFound, masked: true}, {args: `{"id":"<A>","path":"<E>"}`, code: CodeInvalid, masked: true},
		{args: `{"id":"<A>","version":9}`, code: artifacts.CodeNotFound}},
	ToolReadArtifactComments: {{args: `{"id":"<A>"}`, masked: true}, {args: `{"id":"<E>"}`, code: artifacts.CodeNotFound, masked: true}},
	ToolAskOwner:             {{args: `{"question":"use <E>?"}`}, {args: `{"question":"q","recommended":"<E>"}`, code: CodeInvalid}},
	ToolNotifyOwner:          {{args: `{"text":"use <E>"}`}, {args: `{"text":""}`, code: CodeInvalid}},
	// 撤不掉时列出还在等的问题
	ToolWithdrawQuestion: {{args: `{"questionId":"<Q>","reason":"<E>"}`}, {args: `{"questionId":"<Q>x","reason":"r"}`, code: CodeNotFound, masked: true}},
}

// leakyModels 是名称或错误里带凭据的模型目录（与目标线程无关，所以不含它的对话密钥）。
type leakyModels struct{ err error }

func (m leakyModels) Models(context.Context) ([]ModelInfo, error) {
	return []ModelInfo{{Provider: "p", ID: "m", Name: "model " + fakeShared}}, m.err
}

func (leakyModels) BundledAgents(context.Context) ([]agentcfg.AgentSpec, error) { return nil, nil }

// leakySpace 是处处带着凭据的 Space；targets 是引用过 fakeChatSecret 的线程（协调者自己没有引用）。
type leakySpace struct {
	*env
	chat    apigen.Thread
	project string
	targets map[string]bool
	lib     *library.Service
	arts    *artifacts.Service
}

func newLeakySpace(t *testing.T) *leakySpace {
	t.Helper()
	l := &leakySpace{env: newEnv(t, true), project: ids.New("prj"), targets: map[string]bool{}}
	l.c.SetOwnerNotices(&recNotices{})
	repo := "https://user:" + fakeVaultSecret + "@git.example/x.git"
	require.NoError(t, l.st.Q.CreateProject(l.ctx, db.CreateProjectParams{ID: l.project, Name: "web " + fakeShared, RepoUrl: &repo, CreatedAt: 1, UpdatedAt: 1}))
	l.chat = l.spaceChat(l.space("s", l.project))
	l.space("other", "")
	l.c.SetMachines(&spaceOrb{rt: handlerRT{leakyOrb{}}})
	l.lib, _, _ = l.withLibrary()
	l.c.SetTodos(todos.New(todos.Config{Now: l.clk.Now}, l.st))
	l.arts = l.withArtifacts()
	l.readable()
	return l
}

// readable 让密钥读得出来。
func (l *leakySpace) readable() {
	l.c.SetReadSecrets(fakeReadSecrets{threads: l.targets}, fakeReadSecrets{})
}

// target 建一条标题与正文带凭据的线程、两种名称与提示词带凭据的定时与一条用量记录，把协调者的笔记写成带凭据的，返回
// toolCase 占位的替换器。
func (l *leakySpace) target() *strings.Replacer {
	l.t.Helper()
	text := untrustedMark + " " + fakeAll
	w, err := l.th.Create(l.ctx, threads.CreateParams{Prompt: "w", ProjectID: l.project, SpaceID: *l.chat.SpaceID, ParentThreadID: l.chat.ID, Title: "t " + text})
	require.NoError(l.t, err)
	l.targets[w.ID] = true
	// search_history 只取引用表里有记录的线程的密钥
	l.exec(l.t, `INSERT INTO thread_chat_secret_refs (thread_id, secret_id, created_at) VALUES (?, 'deploy', 1)`, w.ID)
	uniq := w.ID[len(w.ID)-12:]
	u := l.entry(w.ID, "", "user", "use "+text, "", "", 1)
	a := l.entry(w.ID, u, "assistant", "done "+text, "stop", "", 2)
	b := l.message(w.ID, a, map[string]any{"role": "bashExecution", "command": "echo " + text, "output": text, "exitCode": 0})
	shot := "/tmp/" + untrustedMark + " " + fakeAll + ".png"
	pic := l.entry(w.ID, b, "assistant", "shot "+text+" ![x](<"+shot+">)", "stop", "", 4)
	media := l.snapshot(w.ID, pic, shot, "image/png", fakePNG)
	own, err := l.sched.PutForThread(l.ctx, w.ID, schedule.Input{Mode: "thread", Name: untrustedMark + " " + fakeChatSecret, Kind: "every", Every: "1h", Prompt: "go " + text}, "user")
	require.NoError(l.t, err)
	fresh, err := l.sched.Put(l.ctx, "", schedule.Input{Mode: "new_thread", SpaceID: *l.chat.SpaceID, ProjectID: l.project, Name: untrustedMark + " " + fakeNamedSecret + " " + uniq,
		Kind: "every", Every: "1h", Prompt: "go " + untrustedMark + " " + fakeShared}, "user")
	require.NoError(l.t, err)
	_, err = l.st.Q.InsertUsageRecord(l.ctx, db.InsertUsageRecordParams{ThreadID: &w.ID, EntrySeq: 1, Ts: l.clk.Now().Add(-time.Minute).UnixMilli(),
		Provider: "p", Model: "m", CostUsd: 1})
	require.NoError(l.t, err)
	file, err := l.lib.Put(l.ctx, library.PutParams{Name: untrustedMark + " " + fakeChatSecret + ".txt", Scope: library.ScopeShared, Source: library.SourceOrb,
		SourceThreadID: w.ID, R: strings.NewReader("key " + text)})
	require.NoError(l.t, err)
	art := l.artifact(l.arts, l.project, w, untrustedMark+" "+fakeChatSecret, "index.html", "<p>"+text+"</p>", fakeVaultSecret+".txt", text)
	_, err = l.arts.Comment(l.ctx, art.ID, artifacts.Anchor{Version: 1, Path: "index.html", Offset: new(0), Tag: new("p"), Text: fakeShared}, "see "+text)
	require.NoError(l.t, err)
	n, err := l.c.loadSpaceNotes(l.ctx, *l.chat.SpaceID)
	require.NoError(l.t, err)
	n, err = l.c.writeSpaceNotes(l.ctx, *l.chat.SpaceID, func(q *db.Queries) (int64, error) {
		return q.SetSpaceAgentNotes(l.ctx, db.SetSpaceAgentNotesParams{SpaceID: *l.chat.SpaceID, Notes: untrustedMark + " " + fakeShared, BaseRevision: n.NotesRevision})
	})
	require.NoError(l.t, err)
	clean, err := l.c.todos.Add(l.ctx, l.project, todos.AddInput{Text: "clean", Origin: apigen.ProjectTodoOriginOwner})
	require.NoError(l.t, err)
	dirty, err := l.c.todos.Add(l.ctx, l.project, todos.AddInput{Text: "todo " + text, Origin: apigen.ProjectTodoOriginAgent, SourceThreadID: w.ID})
	require.NoError(l.t, err)
	return strings.NewReplacer("<M>", media, "<A>", art.ID, "<C>", clean.ID, "<D>", dirty.ID, "<F>", file.ID, "<R>", strconv.FormatInt(n.NotesRevision, 10), "<T>", w.ID, "<S>", own.ID, "<N>", fresh.ID, "<V>", fakeChatSecret, "<E>", fakeShared, "<U>", uniq)
}

func assertToolClean(t *testing.T, r threads.HostToolResult, where string) {
	t.Helper()
	d, err := json.Marshal(r.Details)
	require.NoError(t, err)
	assertNoSecrets(t, r.Text, where+" 的文本")
	assertNoSecrets(t, string(d), where+" 的 details")
	if i := strings.Index(r.Text, untrustedMark); i >= 0 {
		open, end := strings.Index(r.Text, "<untrusted-thread-content"), strings.Index(r.Text, "</untrusted-thread-content>")
		assert.True(t, open >= 0 && open < i && strings.LastIndex(r.Text, untrustedMark) < end, "%s 带着线程内容却不在不可信包裹里：%s", where, r.Text)
	}
}

// Space 协调者的每个宿主工具，成功与失败都不能带出凭据；密钥读不出来时不能带出未核对的内容。
func TestSpaceToolsNeverLeak(t *testing.T) {
	seen := map[string]bool{}
	for _, def := range ToolDefs(ToolSet{InSpace: true, SpaceProject: true}) {
		name := def["name"].(string)
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLeakySpace(t)
			succeeded, failed := false, false
			for _, tc := range spaceTools[name] {
				for _, broken := range []bool{false, true} {
					l.clk.Add(15 * time.Minute) // 不碰 set_schedule 的 10 分钟限速
					repl := l.target()
					l.readable()
					l.c.SetModelCatalog(cmp.Or[ModelCatalog](tc.models, leakyModels{}))
					where := name + " " + tc.args
					if broken {
						where += "（密钥读不出来）"
						l.c.SetReadSecrets(fakeReadSecrets{err: errors.New("db closed")}, fakeReadSecrets{})
					}
					args := repl.Replace(tc.args)
					if strings.Contains(args, "<Q>") {
						asked := details(t, l.call(l.chat, ToolAskOwner, repl.Replace(`{"question":"use <E>?"}`), true))
						args = strings.ReplaceAll(args, "<Q>", asked["questionId"].(string))
					}
					r := l.call(l.chat, name, args, true)
					assertToolClean(t, r, where)
					failed = failed || r.IsError
					if broken {
						assert.NotContains(t, r.Text, untrustedMark, where)
						code := tc.code
						if tc.secretsFirst {
							code = CodeCoordinatorUnavailable
						}
						if code != "" {
							assert.True(t, strings.HasPrefix(r.Text, code+":"), "%s 应当保留错误码：%s", where, r.Text)
						}
						continue
					}
					assert.Equal(t, tc.code != "", r.IsError, "%s: %s", where, r.Text)
					assert.True(t, tc.code == "" || strings.HasPrefix(r.Text, tc.code+":"), "%s: %s", where, r.Text)
					if tc.masked {
						assert.Contains(t, r.Text, "[REDACTED:", "%s 应当碰到了凭据", where)
					}
					succeeded = succeeded || !r.IsError
				}
			}
			assert.True(t, succeeded, "%s 在 spaceTools 里没有成功的调用", name)
			assert.True(t, failed, "%s 在 spaceTools 里没有走到错误的调用", name)
		})
	}
	for name := range spaceTools {
		assert.True(t, seen[name], "%s 已不在 Space 的工具表里", name)
	}
}

// list_projects 给 Space 协调者的仓库地址不带用户名与密码（短密码按值、按格式都认不出来）；全局助手不变。
func TestSpaceProjectRepoURLWithoutUserinfo(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	want := map[string]any{}
	for raw, clean := range map[string]any{
		"https://user:pw@git.example/a.git": "https://git.example/a.git",
		"https://user@git.example/b.git":    "https://git.example/b.git",
		"https://git.example/c.git":         "https://git.example/c.git",
		"git@git.example:d.git":             "git@git.example:d.git",
		"https://user:pw@git.example:x/e":   nil, // 解析不了：不返回
	} {
		id := ids.New("prj")
		require.NoError(t, e.st.Q.CreateProject(e.ctx, db.CreateProjectParams{ID: id, Name: id, RepoUrl: &raw, CreatedAt: 1, UpdatedAt: 1}))
		want[id] = clean
	}
	r := e.call(chat, ToolListProjects, `{}`, true)
	assert.True(t, strings.HasPrefix(r.Text, "<untrusted-thread-content"), r.Text)
	got := map[string]any{}
	for _, p := range details(t, r)["projects"].([]any) {
		m := p.(map[string]any)
		got[m["id"].(string)] = m["repoUrl"]
	}
	assert.Equal(t, want, got)
	assert.Contains(t, e.call(e.assistant(), ToolListProjects, `{}`, true).Text, "user:pw@")
}

// brokenTargets 只读得出 reader 自己的密钥：别的线程一律失败，失败的就是调用里给的那个 id。
type brokenTargets struct {
	fakeReadSecrets
	reader string
}

func (b brokenTargets) ThreadSecretsStrict(_ context.Context, id string) ([]secrets.ChatValue, error) {
	if id == b.reader {
		return nil, nil
	}
	return nil, errors.New("db closed")
}

// threadId 是模型给的，可能误填了凭据：取不到脱敏用的密钥时，服务日志只记格式合法的线程 id。
func TestRedactUnavailableLogsOnlyValidThreadID(t *testing.T) {
	logs := captureLogs(t)
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(brokenTargets{reader: chat.ID}, nil)
	for _, bad := range []string{fakeVaultSecret, "T-" + fakeFormat} {
		r := e.call(chat, ToolReadThread, `{"threadId":"`+bad+`"}`, true)
		assert.True(t, r.IsError)
		assert.NotContains(t, logs.String(), bad)
	}
	assert.Contains(t, logs.String(), "db closed", "失败原因仍要记")
	assert.Contains(t, logs.String(), invalidThreadIDLog)
	e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true)
	assert.Contains(t, logs.String(), "thread="+target.ID)
}

func TestSpaceThreadURIRedacts(t *testing.T) {
	l := newLeakySpace(t)
	target := l.target().Replace("<T>")
	for _, url := range []string{"thread://" + target, "thread://"} {
		r := l.readURI(l.row(l.chat.ID), url)
		require.False(t, r.IsError, r.Content)
		assertNoSecrets(t, r.Content, url)
		assert.Contains(t, r.Content, "[REDACTED:deploy]", url)
	}

	// 全局助手不变
	r := l.call(l.assistant(), ToolReadThread, `{"threadId":"`+target+`"}`, true)
	assert.Contains(t, r.Text, "done "+untrustedMark+" "+fakeAll)
}

// 命名密钥不看引用记录：线程与协调者都没引用过的（当前项目、别的项目、全局），以及 Space 换项目后旧项目的，都要遮住；
// 协调者不能因此用上它们。
func TestSpaceReadMasksUnreferencedNamedSecrets(t *testing.T) {
	const former, current = "meadow.lantern.quartz.4471", "harbor.violet.copper.9023" // 合成值，按格式认不出来
	e := newEnv(t, true)
	oldPrj, newPrj := e.project("old"), e.project("new")
	sp := e.space("s", oldPrj)
	chat := e.spaceChat(sp)
	target, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", ProjectID: oldPrj, SpaceID: sp.ID, Title: "t " + former})
	require.NoError(t, err)
	cs := e.useChatSecrets()
	e.c.SetReadSecrets(cs, nil)
	// 同名密钥在两个项目里各有一个值；协调者在旧项目时引用过
	id := e.refer(cs, chat, secrets.ChatCreate{Name: "deploy", Scope: secrets.ChatScopeProject, ProjectID: oldPrj, Value: former})
	_, _, err = cs.Create(e.ctx, secrets.ChatCreate{Name: "deploy", Scope: secrets.ChatScopeProject, ProjectID: newPrj, Value: current})
	require.NoError(t, err)
	// 从没有人引用过的
	values := []string{former, current}
	for i, c := range []secrets.ChatCreate{
		{Name: "unused-old", Scope: secrets.ChatScopeProject, ProjectID: oldPrj},
		{Name: "unused-new", Scope: secrets.ChatScopeProject, ProjectID: newPrj},
		{Name: "unused-global", Scope: secrets.ChatScopeGlobal},
	} {
		c.Value = "cobalt.meridian.fern.661" + strconv.Itoa(i)
		_, _, err = cs.Create(e.ctx, c)
		require.NoError(t, err)
		values = append(values, c.Value)
	}
	e.entry(target.ID, "", "assistant", "body "+strings.Join(values, " "), "stop", "", 1)
	e.exec(t, `UPDATE spaces SET project_id = ? WHERE id = ?`, newPrj, sp.ID)

	for where, text := range map[string]string{
		ToolReadThread:  e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true).Text,
		ToolListThreads: e.call(chat, ToolListThreads, `{}`, true).Text,
		"thread://":     e.readURI(e.row(chat.ID), "thread://"+target.ID).Content,
	} {
		assert.Contains(t, text, "[REDACTED:deploy]", where)
		for _, v := range values {
			assert.NotContains(t, text, v, where)
		}
	}

	// 只用于遮盖：读过之后，协调者名下仍只有它引用过的那一个，且解析到新项目的值
	vals, err := cs.ThreadSecretsStrict(e.ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, vals, 1)
	assert.Equal(t, id, vals[0].ID)
	assert.Equal(t, current, vals[0].Value)
	vals, err = cs.ThreadSecrets(e.ctx, chat.ID, []string{"unused-old"})
	require.NoError(t, err)
	assert.Len(t, vals, 1, "旧项目的密钥不能解析")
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
			check := e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`"}`, true).Details.(map[string]any)["messages"].([]textMessage)[0].Check
			reads := map[string]func() (string, bool){
				"read_thread":          tool(ToolReadThread, `{"threadId":"<T>"}`),
				"read_thread 续读":       tool(ToolReadThread, `{"threadId":"<T>","seq":1,"offset":2,"check":"`+check+`"}`),
				"thread://":            uri(""),
				"thread:// 续读":         uri("?seq=1&offset=2&check=" + check),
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
	sender := chat // 最近一次发消息的对话
	turn := func(ev threads.TurnEvent) string {
		t.Helper()
		r, ok := e.reportTo(target.ID, sender.ID)
		require.True(t, ok)
		ev.ThreadID, ev.Tag = target.ID, r.Gen
		e.c.TurnEnded(ev)
		e.waitReport(target.ID)
		got := e.sent()
		require.Len(t, got, 1)
		return got[0]
	}
	send := func(from apigen.Thread) {
		t.Helper()
		sender = from
		details(t, e.call(from, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
	}

	send(chat)
	text := turn(threads.TurnEvent{Status: threads.TurnCompleted, HasText: true, Text: strings.Repeat("字", maxReportRunes-10) + fakeChatSecret})
	assert.NotContains(t, text, fakeChatSecret[:6], "跨在回报上限上的凭据不留前半段")

	send(chat)
	text = turn(threads.TurnEvent{Status: threads.TurnError, Error: "auth failed: " + fakeAll})
	assertNoSecrets(t, text, "错误")
	assert.Contains(t, text, "[REDACTED:API_TOKEN]")

	// 工作线程主动回话
	send(chat)
	require.NoError(t, e.c.replyToConversation(e.ctx, e.row(target.ID), db.Thread(e.row(chat.ID)), "note "+fakeAll, true))
	got := e.sent()
	require.Len(t, got, 1)
	assertNoSecrets(t, got[0], "回话")

	send(asst)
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
