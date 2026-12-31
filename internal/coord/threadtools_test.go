package coord

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// fakeMachines 是测试用的 Machines：只有 ListRunners 返回预置值，其余记下调用。
type fakeMachines struct {
	runners []apigen.Runner
}

func (f *fakeMachines) ListRunners(context.Context) ([]apigen.Runner, error) { return f.runners, nil }
func (f *fakeMachines) Pause(context.Context, string, string) error          { return nil }
func (f *fakeMachines) Wake(context.Context, string) error                   { return nil }
func (f *fakeMachines) Delete(context.Context, string) error                 { return nil }
func (f *fakeMachines) EnsureUsable(context.Context, string, string, bool, time.Duration) error {
	return nil
}
func (*fakeMachines) BeginThreadWrite(_ context.Context, orbID, id string) (db.Thread, func(), error) {
	return db.Thread{ID: id, OrbID: &orbID}, func() {}, nil
}

func (f *fakeMachines) EnsureUsableForAgent(context.Context, string, string, time.Duration, func() error) error {
	return nil
}
func (f *fakeMachines) Do(context.Context, string, *http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}
func (f *fakeMachines) CreateComputer(context.Context, string, string, string) (apigen.Orb, error) {
	return apigen.Orb{}, http.ErrNotSupported
}
func (f *fakeMachines) Computer(context.Context, string) (apigen.Orb, bool, error) {
	return apigen.Orb{}, false, nil
}
func (f *fakeMachines) TouchAgent(context.Context, string) {}
func (f *fakeMachines) ComputerCall(context.Context, string, string, any, any) error {
	return http.ErrNotSupported
}
func (f *fakeMachines) OnComputerUpdate(func(string, string, json.RawMessage)) {}

func errCodeOf(t *testing.T, r threads.HostToolResult) string {
	t.Helper()
	require.True(t, r.IsError, r.Text)
	code, _, _ := strings.Cut(r.Text, ":")
	return code
}

// M19 A4：助手以 space 名向 Space 的协调对话发话（真实 fakeomp），带标签投递的回合结束后回报到达发话的助手对话；
// read_thread 可读 Space 对话。
func TestAssistantMessagesSpace(t *testing.T) {
	e := newEnv(t, false)
	sp := e.space("Alpha", "")
	asst := e.assistant()
	require.Eventually(t, func() bool { return e.row(sp.ThreadID).State == threads.StateIdle }, 20*time.Second, 20*time.Millisecond)

	r := e.call(asst, ToolSendMessage, `{"space":"Alpha","message":"status?"}`, true)
	assert.Equal(t, []any{sp.ThreadID}, details(t, r)["threadIds"])
	select {
	case text := <-e.texts:
		assert.True(t, strings.HasPrefix(text, "[Oryn thread report · automatic] "+sp.ThreadID+" is now idle (rep_"), text)
	case <-time.After(30 * time.Second):
		t.Fatal("Space 那一轮结束后没有回报")
	}
	require.Eventually(t, func() bool { return !e.hasReport(sp.ThreadID) }, 5*time.Second, 20*time.Millisecond, "回报后消费登记")
	acts := e.actions()
	require.NotEmpty(t, acts)
	assert.Equal(t, "send_message", acts[0].Action)
	assert.Equal(t, sp.ThreadID, deref(acts[0].TargetThreadID))

	r = e.call(asst, ToolReadThread, `{"threadId":"`+sp.ThreadID+`"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Equal(t, CodeInvalid, errCodeOf(t, e.call(asst, ToolSendMessage, `{"space":"Alpha","threadId":"`+sp.ThreadID+`","message":"x"}`, true)))
	assert.Equal(t, CodeSpaceNotFound, errCodeOf(t, e.call(asst, ToolSendMessage, `{"space":"Nope","message":"x"}`, true)))
}

// D10：Space 协调者的目标规则不变（不能按线程 id 操作协调对话，只能用 space / replyTo 发消息）；助手对话之间仍不能互相操作；
// 助手的新工具不能以 Space 对话为目标（只有 send_message 与定时可以）。
func TestActTargetRules(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	other := e.spaceChat(e.space("Beta", ""))
	asst := e.assistant()
	asst2 := e.assistant()

	for _, args := range []string{
		`{"threadId":"` + asst.ID + `","message":"hi"}`,
		`{"threadId":"` + other.ID + `","message":"hi"}`,
	} {
		assert.Equal(t, CodeForbidden, errCodeOf(t, e.call(chat, ToolSendMessage, args, true)), args)
	}
	assert.Equal(t, "unknown_tool", errCodeOf(t, e.call(chat, ToolOryn, `{"op":"updateThread","args":{"id":"x","body":{"title":"y"}}}`, true)))
	assert.Equal(t, CodeForbidden, errCodeOf(t, e.call(chat, ToolReadThread, `{"threadId":"`+other.ID+`"}`, true)))

	for _, tc := range []struct{ tool, args string }{
		{ToolSendMessage, `{"threadId":"` + asst2.ID + `","message":"hi"}`},
		{ToolArchiveThread, `{"threadId":"` + asst2.ID + `"}`},
		{ToolAbortThread, `{"threadId":"` + asst2.ID + `"}`},
		{ToolSetThreadModel, `{"threadId":"` + asst2.ID + `","model":"a/b"}`},
		{ToolSetSchedule, `{"action":"set","mode":"thread","threadId":"` + asst2.ID + `","kind":"every","every":"1h","prompt":"x"}`},
		{ToolArchiveThread, `{"threadId":"` + chat.ID + `"}`},
		{ToolAbortThread, `{"threadId":"` + chat.ID + `"}`},
	} {
		assert.Equal(t, CodeInvalidTarget, errCodeOf(t, e.call(asst, tc.tool, tc.args, true)), tc.tool+" "+tc.args)
	}
	// 线程内定时可以挂在 Space 对话上
	details(t, e.call(asst, ToolSetSchedule, `{"action":"set","mode":"thread","threadId":"`+chat.ID+`","kind":"every","every":"1h","prompt":"x"}`, true))
}

// create_thread 的 Space 与 Runner 参数（只给助手）：Space 名 → space_id 并取其项目；Runner 名 → 在 runner 上建线程。
func TestCreateThreadAssistantParams(t *testing.T) {
	e := newEnv(t, true)
	alpha := e.project("alpha")
	e.space("Alpha", alpha)
	asst := e.assistant()

	r := details(t, e.call(asst, ToolCreateThread, `{"prompt":"go","space":"Alpha","labels":["x"],"title":"T"}`, true))
	assert.Equal(t, "alpha", r["project"])
	row := e.row(r["threadId"].(string))
	sp, err := e.st.Q.GetSpaceByName(e.ctx, "Alpha")
	require.NoError(t, err)
	assert.Equal(t, sp.ID, deref(row.SpaceID))
	assert.Equal(t, alpha, deref(row.ProjectID))
	assert.Equal(t, asst.ID, e.report(row.ID).ReportTo)

	// Runner：未注入 Machines → coordinator_unavailable
	assert.Equal(t, CodeCoordinatorUnavailable, errCodeOf(t, e.call(asst, ToolCreateThread, `{"prompt":"go","runner":"laptop","dir":"/w/app"}`, true)))
	prov, runnerOrb, err := e.orbs.AddRunner("laptop", []apigen.RunnerDir{{Path: "/w/app", Name: "app"}}, nil)
	require.NoError(t, err)
	e.orbs.ConnectRunner(runnerOrb)
	e.c.SetMachines(&fakeMachines{runners: []apigen.Runner{{ID: prov, Name: "laptop", Online: true, Hostname: new("box"),
		Dirs: []apigen.RunnerDir{{Path: "/w/app", Name: "app"}}}}})

	r = details(t, e.call(asst, ToolCreateThread, `{"prompt":"go","runner":"laptop","dir":"/w/app"}`, true))
	row = e.row(r["threadId"].(string))
	assert.Equal(t, "/w/app", deref(row.Cwd))
	assert.Equal(t, runnerOrb, deref(row.OrbID))

	assert.Equal(t, CodeInvalid, errCodeOf(t, e.call(asst, ToolCreateThread, `{"prompt":"go","runner":"laptop"}`, true)), "runner 要 dir")
	assert.Equal(t, CodeInvalid, errCodeOf(t, e.call(asst, ToolCreateThread, `{"prompt":"go","dir":"/w/app"}`, true)), "dir 要 runner")
	assert.Equal(t, CodeNotFound, errCodeOf(t, e.call(asst, ToolCreateThread, `{"prompt":"go","runner":"nope","dir":"/w/app"}`, true)))
	assert.Equal(t, CodeSpaceNotFound, errCodeOf(t, e.call(asst, ToolCreateThread, `{"prompt":"go","space":"Nope"}`, true)))

	// Space 协调者传了助手专属参数也被忽略
	chat := e.spaceChat(e.space("Beta", ""))
	r = details(t, e.call(chat, ToolCreateThread, `{"prompt":"go","runner":"laptop","dir":"/w/app","space":"Alpha"}`, true))
	row = e.row(r["threadId"].(string))
	assert.Nil(t, row.Cwd)
	sb, err := e.st.Q.GetSpaceByName(e.ctx, "Beta")
	require.NoError(t, err)
	assert.Equal(t, sb.ID, deref(row.SpaceID))
}

// 全局助手停止线程分两步：不带回合时只告诉它在跑哪一条，什么也不停；带上那一条的标识才停，标识不是当前回合时不停。
func TestAssistantAbortThreadBindsTurn(t *testing.T) {
	e := newEnv(t, false)
	asst := e.assistant()
	w := e.work("please ask A")
	abort := func(turn string) threads.HostToolResult {
		return e.call(asst, ToolOryn, `{"op":"abort_thread","args":{"threadId":"`+w.ID+`","turn":"`+turn+`"}}`, true)
	}
	require.Eventually(t, func() bool { return e.row(w.ID).State == threads.StateAwaitingInput }, 20*time.Second, 20*time.Millisecond)

	d := details(t, abort(""))
	assert.Equal(t, false, d["stopped"])
	running, _ := d["running"].(map[string]any)
	require.NotNil(t, running, "%v", d)
	assert.Equal(t, "please ask A", running["text"])
	assert.Equal(t, threads.CodeTurnChanged, errCodeOf(t, abort("other")))
	assert.Equal(t, threads.StateAwaitingInput, e.row(w.ID).State, "都没有停")

	details(t, abort(running["id"].(string)))
	require.Eventually(t, func() bool { return e.row(w.ID).State == threads.StateIdle }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, threads.CodeTurnEnded, errCodeOf(t, abort(running["id"].(string))))
	assert.Nil(t, details(t, abort(""))["running"])
}

// 线程操作：abort / set_thread_model 经 oryn 转到原实现，直接执行并写审计（动作名 = 操作名）。
// 用真实拉起的 fakeomp：中止与改模型需要线程的 agent。
func TestThreadTools(t *testing.T) {
	e := newEnv(t, false)
	asst := e.assistant()
	w := e.work("hi")
	require.Eventually(t, func() bool { r := e.row(w.ID); return r.State == threads.StateIdle && r.LeafEntryID != nil },
		20*time.Second, 20*time.Millisecond)

	details(t, e.call(asst, ToolOryn, `{"op":"set_thread_model","args":{"threadId":"`+w.ID+`","model":"anthropic/claude","thinkingLevel":"high"}}`, true))
	assert.Equal(t, CodeInvalid, errCodeOf(t, e.call(asst, ToolOryn, `{"op":"set_thread_model","args":{"threadId":"`+w.ID+`","model":"claude"}}`, true)))
	details(t, e.call(asst, ToolOryn, `{"op":"abort_thread","args":{"threadId":"`+w.ID+`"}}`, true))
	// 线程文件操作同样落到原实现（没有 Machines 时回 coordinator_unavailable）
	assert.Equal(t, CodeCoordinatorUnavailable, errCodeOf(t, e.call(asst, ToolOryn, `{"op":"list_thread_files","args":{"threadId":"`+w.ID+`"}}`, true)))

	acts := e.actions() // 新的在前
	byAction := map[string][]db.CoordAction{}
	for _, a := range acts {
		byAction[a.Action] = append(byAction[a.Action], a)
	}
	for _, name := range []string{ToolSetThreadModel, ToolAbortThread} {
		require.NotEmpty(t, byAction[name], name)
		a := byAction[name][len(byAction[name])-1] // 最早的一条是成功的
		assert.True(t, a.Ok, name)
		assert.Equal(t, "owner", a.Origin, name)
		assert.Equal(t, threads.KindAssistant, a.ActorKind, name)
		assert.Equal(t, w.ID, deref(a.TargetThreadID), name)
	}
	assert.Equal(t, "anthropic/claude · high", byAction[ToolSetThreadModel][1].Summary)
	assert.False(t, byAction[ToolSetThreadModel][0].Ok, "失败也记审计")
}

// mutateRules：同一对话的新写类工具与确认请求合计 10 分钟至多 30 次；别的对话不受影响。
func TestMutateRateLimit(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetAPI(&fakeAPI{})
	asst := e.assistant()
	w := e.work("hi")
	update := `{"op":"updateThread","args":{"id":"` + w.ID + `","body":{"pinned":true}}}`
	for range 30 {
		require.False(t, e.call(asst, ToolOryn, update, true).IsError)
	}
	assert.Equal(t, CodeRateLimited, errCodeOf(t, e.call(asst, ToolOryn, `{"op":"wakeThread","args":{"id":"`+w.ID+`"}}`, true)))
	assert.Equal(t, CodeRateLimited, errCodeOf(t, e.call(asst, ToolOryn, `{"op":"deleteThread","args":{"id":"`+w.ID+`"}}`, true)))
	assert.Equal(t, CodeRateLimited, errCodeOf(t, e.call(asst, ToolSetThreadModel, `{"threadId":"`+w.ID+`","model":"a/b"}`, true)))
	assert.Equal(t, CodeRateLimited, deref(e.actions()[0].Error))
	require.False(t, e.call(e.assistant(), ToolOryn, update, true).IsError, "别的对话不受影响")
	e.clk.Add(10 * time.Minute)
	require.False(t, e.call(asst, ToolOryn, update, true).IsError)
	l := newLimiter()
	now := time.Unix(0, 0)
	for i := range 200 {
		require.True(t, l.allow("k", now, mutateRules), i)
		now = now.Add(21 * time.Second)
	}
	assert.False(t, l.allow("k", now, mutateRules), "24 小时内第 201 次")
}

// 顶层工具表：Space 协调者为基础 9 个 + list_models、list_spaces、abort_thread、两个看线程活动的工具、三个看线程产出的工具、笔记两个、读附件两个与提问卡；全局助手恰为 39 个（其余能力都是 oryn 技能的操作），oryn 与房间发言、
// 读房间以顶层工具出现；
// 生成式 UI 开启时助手另有 render_ui / render_html（M33，Space 协调者不受 Views 影响）。
func TestAssistantToolDefs(t *testing.T) {
	names := func(defs []apigen.OmpFrame) map[string]apigen.OmpFrame {
		out := map[string]apigen.OmpFrame{}
		for _, d := range defs {
			out[d["name"].(string)] = d
		}
		return out
	}
	space, asst := names(ToolDefs(ToolSet{InSpace: true})), names(ToolDefs(ToolSet{}))
	base := []string{ToolListThreads, ToolReadThread, ToolCreateThread, ToolSendMessage, ToolArchiveThread, ToolSetSchedule,
		ToolListSchedules, ToolListProjects, ToolGetStats}
	assert.ElementsMatch(t, append(slices.Clone(base), ToolListModels, ToolListSpaces, ToolAbortThread, ToolReadThreadActivity, ToolGetThreadStatus, ToolListThreadFiles, ToolReadThreadFile, ToolGetThreadChanges,
		ToolListFiles, ToolReadFile, ToolShareThreadFile, ToolAskOwner, ToolWithdrawQuestion, ToolNotifyOwner, ToolReadSpaceNotes, ToolUpdateSpaceNotes, ToolSearchHistory), slices.Collect(maps.Keys(space)))
	bound := names(ToolDefs(ToolSet{InSpace: true, SpaceProject: true}))
	assert.ElementsMatch(t, append(slices.Collect(maps.Keys(space)), ToolListArtifacts, ToolReadArtifact, ToolReadArtifactComments,
		ToolListTodos, ToolAddTodo, ToolUpdateTodo, ToolCompleteTodo), slices.Collect(maps.Keys(bound)), "绑定了项目的 Space 只多 artifact 的三个只读工具与待办工具")
	want := append(slices.Clone(base), ToolSaveFile, ToolListFiles, ToolShareFile,
		ToolCreateArtifact, ToolReadArtifact, ToolUpdateArtifact, ToolListArtifacts, ToolReadArtifactGuide, ToolScreenshotArtifact,
		ToolOryn, ToolComputerStatus, ToolComputerUpload, ToolComputerDownload, ToolComputerRecord, ToolWalletCard,
		ToolUpdateProfile, ToolSetEffort, ToolWriteSkill, ToolCreateBot, ToolArchiveBot,
		ToolSayInRoom, ToolReadRoom, ToolUpdateRoomBoard, ToolCreateRoom, ToolSetRoomMembers, ToolItemList, ToolItemAdd, ToolItemUpdate, ToolAskOwner, ToolWithdrawQuestion,
		ToolDraftCharacter, ToolMakeCharacter, ToolChangeCharacter, ToolCharacterJob, ToolListMadeCharacters, ToolImportCharacter)
	assert.ElementsMatch(t, want, slices.Collect(maps.Keys(asst)))
	assert.Equal(t, "essential", asst[ToolOryn]["loadMode"])
	assert.Equal(t, "essential", asst[ToolSayInRoom]["loadMode"])
	assert.Equal(t, "essential", asst[ToolReadRoom]["loadMode"])
	assert.Equal(t, "essential", asst[ToolUpdateRoomBoard]["loadMode"])
	views := names(ToolDefs(ToolSet{Views: true}))
	assert.ElementsMatch(t, append(slices.Clone(want), ToolRenderUI, ToolRenderHTML), slices.Collect(maps.Keys(views)))
	for _, n := range []string{ToolRenderUI, ToolRenderHTML} {
		assert.Equal(t, "essential", views[n]["loadMode"], n)
	}
	assert.ElementsMatch(t, slices.Collect(maps.Keys(space)), slices.Collect(maps.Keys(names(ToolDefs(ToolSet{InSpace: true, Views: true})))))
	assert.NotContains(t, names(ToolDefs(ToolSet{NoComputer: true})), ToolWalletCard, "没有电脑就没有钱包")
	props := func(d apigen.OmpFrame) obj { return d["parameters"].(obj)["properties"].(obj) }
	for _, k := range []string{"needsReply", "replyTo"} {
		assert.Contains(t, props(space[ToolSendMessage]), k)
		assert.NotContains(t, props(asst[ToolSendMessage]), k, "只用于 Space 协调者之间")
	}
	assert.Equal(t, []string{"message"}, space[ToolSendMessage]["parameters"].(obj)["required"])
	assert.Contains(t, props(asst[ToolSendMessage]), "space")
	assert.Equal(t, []string{"message"}, asst[ToolSendMessage]["parameters"].(obj)["required"])
	assert.Contains(t, props(space[ToolCreateThread]), "role")
	assert.Contains(t, props(asst[ToolCreateThread]), "role")
	for _, k := range []string{"space", "runner", "dir", "orbId", "provider", "labels"} {
		assert.Contains(t, props(asst[ToolCreateThread]), k)
		assert.NotContains(t, props(space[ToolCreateThread]), k)
	}
}

// 实际下发给 Space 协调者的工具表：没绑定项目与绑定了项目的各核对一遍，每个工具恰好一份；全局助手拿到的 search_history 是
// 自己的那个，不带只给 Space 协调者的工具。
func TestSpaceAgentProfileTools(t *testing.T) {
	e := newEnv(t, true)
	names := func(id string) (out []string) {
		p, err := e.c.AgentProfile(e.ctx, id)
		require.NoError(t, err)
		for _, d := range p.Tools {
			out = append(out, d["name"].(string))
		}
		return out
	}
	spaceOnly := []string{
		ToolReadThreadActivity, ToolGetThreadStatus, // #243
		ToolListModels, ToolListSpaces, ToolNotifyOwner, ToolReadSpaceNotes, ToolUpdateSpaceNotes,
		ToolAbortThread, // #280
	}
	unbound := append([]string{
		ToolListThreads, ToolReadThread, ToolCreateThread, ToolSendMessage, ToolArchiveThread, ToolSetSchedule,
		ToolListSchedules, ToolListProjects, ToolGetStats, ToolListFiles, ToolReadFile, ToolShareThreadFile,
		ToolListThreadFiles, ToolReadThreadFile, ToolGetThreadChanges, // #258
		ToolSearchHistory, ToolAskOwner, ToolWithdrawQuestion,
	}, spaceOnly...)
	assert.ElementsMatch(t, unbound, names(e.spaceChat(e.space("Alone", "")).ID))
	todoTools := []string{ToolListTodos, ToolAddTodo, ToolUpdateTodo, ToolCompleteTodo}                                                         // #269
	assert.ElementsMatch(t, append(append(slices.Clone(unbound), ToolListArtifacts, ToolReadArtifact, ToolReadArtifactComments), todoTools...), // #275
		names(e.spaceChat(e.space("Bound", e.project("demo"))).ID))
	asst := names(e.assistant().ID)
	for _, n := range append(spaceOnly, todoTools...) {
		assert.NotContains(t, asst, n)
	}
}

// 系统提示词：助手的能力边界换成确认卡一句，第三层用法指向 oryn 技能、不再提已删除的工具；Space 协调者保持原句。
func TestAssistantPromptThirdLayer(t *testing.T) {
	a := SystemPrompt(nil, "", "T-1", true)
	assert.Contains(t, a, "\n"+assistantLimits+"\n")
	assert.NotContains(t, a, spaceLimits)
	assert.Contains(t, a, "- Use get_stats for questions about usage and cost.\n- Runner threads run on the owner's own machines")
	assert.Contains(t, a, "send_message with space")
	assert.Contains(t, a, "read skill://oryn")
	removed := regexp.MustCompile(`\b(update_thread|fork_thread|wake_thread|list_runners|delete_thread|create_project|update_project|delete_project|list_spaces|create_space|update_space|delete_space|list_triggers|set_trigger|delete_trigger|list_orbs|pause_orb|wake_orb|delete_orb|list_boxes|get_box|create_box|start_box|stop_box|set_box_schedule|set_box_app_visibility|delete_box|share_thread|list_shares|revoke_share|share_portal|unshare_portal|publish_artifact|unpublish_artifact|\w+_project_config|list_deleted_artifacts|restore_artifact)\b`)
	assert.Empty(t, removed.FindAllString(a, -1), "提示词不提已删除的工具")
	sp := SystemPrompt(&apigen.Space{Name: "S"}, "", "T-2", true)
	assert.Contains(t, sp, "\n"+spaceLimits+"\n")
	assert.Contains(t, sp, "- Use get_stats for questions about usage and cost."+spaceHowTo+spaceAbortHowTo+"\n\nRules:")
	assert.NotContains(t, sp, "skill://oryn")
	assert.NotContains(t, sp, "oryn{op")
	assert.NotContains(t, sp, "confirmation")
}

// 用旧版的归档记录启动：最近的只送一次明确的未执行回报，旧的只结账，不向协调者投递。
func TestArchivedFirstReportAge(t *testing.T) {
	for name, age := range map[string]time.Duration{"刚归档": time.Minute, "旧归档": 2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			s := newTwoSpaces(t)
			id := s.threadOn(*s.w.OrbID, s.chatA.ID, "", s.a.ID).ID
			at := time.Now().Add(-age).UnixMilli()
			s.exec(t, `UPDATE threads SET archived_at=?, startup_frames=? WHERE id=?`, at,
				[]byte(`[{"type":"prompt","message":"旧任务","orynTag":"rep_saved"}]`), id)
			require.NoError(t, s.st.Q.UpsertThreadReport(s.ctx, db.UpsertThreadReportParams{
				ThreadID: id, ReportTo: s.chatA.ID, RequestedAt: at, Gen: "rep_saved",
			}))
			s.th.ResumeSends()
			s.waitReport(id)
			require.Eventually(t, func() bool { return !s.hasReport(id) }, 5*time.Second, 5*time.Millisecond)
			s.c.retryReports(s.ctx)
			got := s.in.texts(s.chatA.ID)
			if age > time.Hour {
				assert.Empty(t, got)
			} else {
				require.Len(t, got, 1)
				assert.Contains(t, got[0], "归档时还没送出，没有执行")
			}
		})
	}
}

// 归档与撤销都发生在环境就绪之前：直到轮到启动工作线程，才决定退回还是执行。
func TestArchiveWhilePreparingReportsOnce(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(map[bool]string{false: "保持归档", true: "就绪前取消归档"}[restore], func(t *testing.T) {
			e := newEnv(t, false)
			e.c.SetReadSecrets(fakeReadSecrets{}, fakeReadSecrets{})
			chat := e.spaceChat(e.space("Alpha", ""))
			e.orbs.Hold(true)
			id := details(t, e.call(chat, ToolCreateThread, `{"prompt":"run-once"}`, true))["threadId"].(string)
			require.NoError(t, e.th.Archive(e.ctx, id))
			n, err := e.th.WaitingCount(e.ctx, id)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.True(t, e.hasReport(id))
			if restore {
				_, err = e.th.Patch(e.ctx, id, apigen.ThreadPatch{Archived: new(false)})
				require.NoError(t, err)
			}
			e.orbs.Hold(false)
			e.orbs.Release(*e.row(id).OrbID)
			select {
			case text := <-e.texts:
				if restore {
					assert.Contains(t, text, `"outcome":"completed"`)
					assert.Contains(t, text, "run-once")
				} else {
					assert.Contains(t, text, `"outcome":"error"`)
					assert.Contains(t, text, "归档时还没送出，没有执行")
				}
			case <-time.After(15 * time.Second):
				t.Fatal("没有等到回报")
			}
			require.Eventually(t, func() bool {
				return !e.hasReport(id) && e.row(id).State == threads.StateIdle
			}, 10*time.Second, 10*time.Millisecond)
			assert.Empty(t, e.sent())
			n, err = e.th.WaitingCount(e.ctx, id)
			require.NoError(t, err)
			assert.Zero(t, n)
			d, err := e.th.GetComposerDraft(e.ctx, id)
			require.NoError(t, err)
			if restore {
				assert.Empty(t, d.Conflicts)
				n := 0
				for _, cmd := range e.orbs.Commands(id) {
					if strings.Contains(cmd, `"type":"prompt"`) && strings.Contains(cmd, "run-once") {
						n++
					}
				}
				assert.Equal(t, 1, n)
			} else {
				assert.Empty(t, e.orbs.Starts(id))
				require.Len(t, d.Conflicts, 1)
				assert.True(t, d.Conflicts[0].Auto())
				assert.Contains(t, d.Conflicts[0].Text, "run-once")
			}
		})
	}
}

// 线程还没启动、只有消息排着时，助手与协调者的停止什么也不停，如实说明有几条在等、只有主人能取回；消息照常送达。
func TestAbortThreadReportsWaiting(t *testing.T) {
	e := newEnv(t, false)
	e.c.SetReadSecrets(fakeReadSecrets{}, fakeReadSecrets{})
	asst := e.assistant()
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	e.orbs.Hold(true)
	id := details(t, e.call(chat, ToolCreateThread, `{"prompt":"hi"}`, true))["threadId"].(string)
	for who, res := range map[string]map[string]any{
		"助手":  details(t, e.call(asst, ToolOryn, `{"op":"abort_thread","args":{"threadId":"`+id+`"}}`, true)),
		"协调者": details(t, e.call(chat, ToolAbortThread, abortArgs(id, "不要了"), true)),
	} {
		assert.Equal(t, false, res["stopped"], who)
		assert.EqualValues(t, 1, res["waiting"], who)
		assert.Contains(t, res["note"], "Only the owner can take them back", who)
	}
	// 这时再发一条：受理了，但还没交给 agent
	res := details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+id+`","message":"补充一句"}`, true))
	assert.Equal(t, true, res["ok"])
	assert.EqualValues(t, 2, res["waiting"])
	assert.Contains(t, res["note"], "do not send this message again")
	e.orbs.Hold(false)
	e.orbs.Release(*e.row(id).OrbID)
	require.Eventually(t, func() bool { r := e.row(id); return r.State == threads.StateIdle && r.LeafEntryID != nil }, 30*time.Second, 20*time.Millisecond)
	res = details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+id+`","message":"再来一条"}`, true))
	assert.NotContains(t, res, "waiting", "已经交给 agent")
}
