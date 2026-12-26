package coord

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// fakeResearch 是测试用的研究服务：按角色给出当前管线。
type fakeResearch struct {
	mu       sync.Mutex
	pipeline map[string]string
	topics   []research.TopicInput
	err      error
}

func (f *fakeResearch) CurrentPipeline(role string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pipeline[role]
}

// CurrentUsesMCP 恒为真：保持原有 MCP 用例的行为。
func (f *fakeResearch) CurrentUsesMCP(string) bool { return true }

func (f *fakeResearch) set(role, pipeline string) {
	f.mu.Lock()
	f.pipeline[role] = pipeline
	f.mu.Unlock()
}

func (f *fakeResearch) CreateTopic(_ context.Context, in research.TopicInput) (apigen.ResearchTopic, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return apigen.ResearchTopic{}, f.err
	}
	f.topics = append(f.topics, in)
	return apigen.ResearchTopic{ID: "rtp_test", Title: in.Title}, nil
}

func researchEnv(t *testing.T, hold bool) (*env, *fakeResearch) {
	t.Helper()
	e := newEnv(t, hold, func(c *Config) { c.MCPToken, c.ResearchMCPToken = "mcp-assistant", "mcp-research" })
	fr := &fakeResearch{pipeline: map[string]string{}}
	e.c.SetResearch(fr, fr)
	return e, fr
}

func TestResearcherProfile(t *testing.T) {
	e, fr := researchEnv(t, true)
	webID, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
	require.NoError(t, err)
	privID, err := e.c.EnsureResearcher(e.ctx, research.RolePrivate)
	require.NoError(t, err)
	row := e.row(privID)
	assert.EqualValues(t, 1, row.Hidden)
	assert.Equal(t, "private", deref(row.Research))

	prof, err := e.c.AgentProfile(e.ctx, webID)
	require.NoError(t, err)
	assert.Equal(t, research.VariantResearchWeb, prof.Variant)
	assert.Empty(t, prof.Tools)
	assert.False(t, prof.Web)
	assert.Empty(t, prof.MCPToken)
	assert.Equal(t, researchWebPrompt, prof.SystemPrompt)

	for _, pipeline := range []string{"", research.PipelineMine} {
		fr.set(research.RolePrivate, pipeline)
		prof, err = e.c.AgentProfile(e.ctx, privID)
		require.NoError(t, err)
		assert.Equal(t, research.VariantResearchPrivate, prof.Variant)
		assert.Empty(t, prof.Tools, "挖掘运行没有工具")
		assert.Empty(t, prof.MCPToken)
	}

	fr.set(research.RolePrivate, research.PipelineInternal)
	prof, err = e.c.AgentProfile(e.ctx, privID)
	require.NoError(t, err)
	// 助手记忆关着：没有三个记忆工具
	names := toolNames(prof.Tools)
	sort.Strings(names)
	assert.Equal(t, []string{ToolGetStats, ToolListProjects, ToolListSchedules, ToolListThreads, ToolReadThread}, names)
	for _, d := range prof.Tools {
		assert.Equal(t, "essential", d["loadMode"])
	}
	assert.Empty(t, prof.MCPToken)

	fr.set(research.RolePrivate, research.PipelineMCP)
	prof, err = e.c.AgentProfile(e.ctx, privID)
	require.NoError(t, err)
	assert.Len(t, prof.Tools, 5)
	assert.Equal(t, "mcp-research", prof.MCPToken, "只有研究凭据")
}

// 研究员不带顾问：全局 config.yml 与主 Bot 都开着也一样，四条管线都如此；其它协调对话的顾问设置不变。
func TestResearcherAdvisorOff(t *testing.T) {
	e, fr := researchEnv(t, true)
	e.c.SetAgentConfig(fakeHome{"config.yml": []byte("advisor:\n  enabled: true\n")}, nil)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, err = e.c.SetBotAdvisor(e.ctx, bots.PrimaryID, new(true))
	require.NoError(t, err)
	for _, p := range []struct{ role, pipeline string }{
		{research.RoleWeb, research.PipelineWeb},
		{research.RolePrivate, research.PipelineMine},
		{research.RolePrivate, research.PipelineInternal},
		{research.RolePrivate, research.PipelineMCP},
	} {
		id, err := e.c.EnsureResearcher(e.ctx, p.role)
		require.NoError(t, err)
		fr.set(p.role, p.pipeline)
		prof, err := e.c.AgentProfile(e.ctx, id)
		require.NoError(t, err)
		assert.Equal(t, new(false), prof.Advisor, p.pipeline)
	}

	advisor := func(id string) *bool {
		t.Helper()
		prof, err := e.c.AgentProfile(e.ctx, id)
		require.NoError(t, err)
		return prof.Advisor
	}
	assert.Equal(t, new(true), advisor(main.ID), "主 Bot 按自己的设置")
	_, err = e.c.SetBotAdvisor(e.ctx, bots.PrimaryID, nil)
	require.NoError(t, err)
	assert.Nil(t, advisor(main.ID), "主线跟随全局")
	assert.Nil(t, advisor(e.assistant().ID), "手动对话跟随全局")
	assert.Nil(t, advisor(e.space("s", "").ThreadID), "Space 协调者由协调宿主的覆盖层决定")
}

// 复用已有研究员对话的运行同样不带顾问：每条运行都启动新的 agent，每一次的初始化帧都关掉它；工作线程的启动帧不碰顾问。
func TestResearcherAdvisorOffOnReuse(t *testing.T) {
	e, _ := researchEnv(t, false)
	id, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
	require.NoError(t, err)
	advisorValues := func(p apigen.LinkCtlAgentStartParams) []any {
		var out []any
		for _, fr := range p.InitFrames {
			if fr["type"] == "set_setting" && fr["path"] == "advisor.enabled" {
				out = append(out, fr["value"])
			}
		}
		return out
	}
	for run := 1; run <= 2; run++ {
		require.NoError(t, e.c.DeliverResearch(e.ctx, research.RoleWeb, "rsr_"+strconv.Itoa(run), "hello"))
		require.Eventually(t, func() bool { return len(e.orbs.Starts(id)) == run }, 10*time.Second, 20*time.Millisecond)
		assert.Equal(t, []any{false}, advisorValues(e.orbs.Starts(id)[run-1]), "第 %d 次启动", run)
		require.Eventually(t, func() bool {
			e.c.StopResearcher(e.ctx, research.RoleWeb)
			return e.c.ResearcherCold(e.ctx, research.RoleWeb)
		}, 10*time.Second, 50*time.Millisecond)
	}
	again, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
	require.NoError(t, err)
	assert.Equal(t, id, again, "两次运行是同一条对话")

	w := e.work("hello")
	require.Eventually(t, func() bool { return len(e.orbs.Starts(w.ID)) > 0 }, 10*time.Second, 20*time.Millisecond)
	assert.Empty(t, advisorValues(e.orbs.Starts(w.ID)[0]))
}

func TestResearcherToolGate(t *testing.T) {
	e, fr := researchEnv(t, true)
	privID, err := e.c.EnsureResearcher(e.ctx, research.RolePrivate)
	require.NoError(t, err)
	webID, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
	require.NoError(t, err)
	call := func(id, role, name string) threads.HostToolResult {
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: id, Kind: threads.KindAssistant, Research: role,
			CallID: "h", ToolCallID: "tc", Name: name, Args: json.RawMessage(`{}`)})
	}
	fr.set(research.RolePrivate, research.PipelineInternal)
	errText(t, call(privID, research.RolePrivate, ToolCreateThread), "unknown_tool")
	errText(t, call(privID, research.RolePrivate, ToolTellOwner), "unknown_tool")
	assert.False(t, call(privID, research.RolePrivate, ToolListThreads).IsError)

	fr.set(research.RolePrivate, research.PipelineMine)
	errText(t, call(privID, research.RolePrivate, ToolListThreads), "unknown_tool")
	errText(t, call(webID, research.RoleWeb, ToolListThreads), "unknown_tool")
}

func TestEnsureResearcherOnce(t *testing.T) {
	e, _ := researchEnv(t, true)
	var wg sync.WaitGroup
	got := make([]string, 4)
	for i := range got {
		wg.Go(func() {
			id, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
			assert.NoError(t, err)
			got[i] = id
		})
	}
	wg.Wait()
	for _, id := range got {
		assert.Equal(t, got[0], id)
	}
	ids, err := e.c.ResearcherThreads(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{got[0]}, ids)
	_, err = e.c.EnsureResearcher(e.ctx, "other")
	require.Error(t, err)
}

func TestStopResearcher(t *testing.T) {
	e, _ := researchEnv(t, false)
	assert.True(t, e.c.ResearcherCold(e.ctx, research.RoleWeb), "对话不存在也算冷")
	require.NoError(t, e.c.DeliverResearch(e.ctx, research.RoleWeb, "rsr_1", "[Oryn research task] hello"))
	assert.False(t, e.c.ResearcherCold(e.ctx, research.RoleWeb))
	id, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
	require.NoError(t, err)
	// 等研究员停在回合中途：fakeomp 见到提示词里的 "ask"（task）会发 extension_ui_request 并一直等应答，状态为
	// awaiting_input——agent 已就绪、回合在跑，这个回合只有 StopResearcher 的 abort 能结束。只等 AgentVariant 不够：
	// agent 流可能先于 ready 状态接上，那时 Abort 按「agent 未就绪」跳过，排队的提示词随后下发，回合永远等不到应答
	// （生产里研究服务不冷时每轮都会再调 StopResearcher，见 research.Service 的调度，不会卡住）。
	require.Eventually(t, func() bool {
		th, err := e.th.Get(e.ctx, id)
		_, known := e.th.AgentVariant(e.ctx, id)
		return err == nil && th.State == apigen.ThreadStateAwaitingInput && known
	}, 10*time.Second, 20*time.Millisecond, "研究员 agent 起来并停在回合中途")
	v, _ := e.th.AgentVariant(e.ctx, id)
	assert.Equal(t, research.VariantResearchWeb, v)
	e.c.StopResearcher(e.ctx, research.RoleWeb)
	require.Eventually(t, func() bool { return e.c.ResearcherCold(e.ctx, research.RoleWeb) }, 10*time.Second, 20*time.Millisecond)
}

// CO2-07：默认安装（AssistantSettings.model 与 coordinator.model 都没设）。先以研究专用模型 A 建研究员，再把研究设置的
// model 去掉（research.Service.PutSettings 先存空、再调 Host.SetResearcherModel("")）。研究员线程不再记着 A，并持久化
// 切回 default role 的显式帧：之后（含重启后）的启动不会经 open_session 恢复会话里的旧模型 A。
func TestClearResearchModelResetsToDefaultRole(t *testing.T) {
	e, _ := researchEnv(t, true)
	def, _ := e.c.assistantDefaults(e.ctx)
	require.Empty(t, def, "前提：助手没有显式默认模型")

	a, low := "prov-a/model-a", "low"
	require.NoError(t, e.st.Q.UpsertResearchSettings(e.ctx, db.UpsertResearchSettingsParams{Model: &a, ThinkingLevel: &low, McpTools: "{}", UpdatedAt: 1}))
	id, err := e.c.EnsureResearcher(e.ctx, research.RoleWeb)
	require.NoError(t, err)
	require.Equal(t, a, deref(e.row(id).Model), "研究员以研究专用模型 A 创建")
	require.Equal(t, low, deref(e.row(id).ThinkingLevel), "研究员以研究专用思考档位创建")

	require.NoError(t, e.st.Q.UpsertResearchSettings(e.ctx, db.UpsertResearchSettingsParams{Model: nil, McpTools: "{}", UpdatedAt: 2}))
	require.NoError(t, e.c.SetResearcherModel(e.ctx, "", ""))

	row := e.row(id)
	assert.Nil(t, row.Model, "清空研究模型后研究员线程仍记着旧模型 A")
	got, err := e.th.Get(e.ctx, id)
	require.NoError(t, err)
	assert.Nil(t, got.Model)
	assert.Contains(t, string(row.StartupFrames), `"type":"oryn_select_model"`, "下次启动须显式切回 default role")
	assert.Contains(t, string(row.StartupFrames), `"role":"default"`)
}

// 摘录：主人消息与每个回合最后的助手文本；自动化消息及其回复不取；afterSeq 之前的不取。
func TestResearchExcerpt(t *testing.T) {
	e, _ := researchEnv(t, true)
	conv := e.assistant()
	p := e.entry(conv.ID, "", "user", "old question", "", "", 1)
	p = e.entry(conv.ID, p, "assistant", "old answer", "stop", "", 2)
	first, err := e.c.Excerpt(e.ctx, conv.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, "主人：old question\n\n助手：old answer", first.Text)
	assert.Equal(t, 1, first.OwnerMessages)

	p = e.entry(conv.ID, p, "user", "When does Node 24 become LTS?", "", "", 3)
	p = e.entry(conv.ID, p, "assistant", "thinking…", "toolUse", "", 4)
	p = e.entry(conv.ID, p, "assistant", "October 2025, I believe.", "stop", "", 5)
	p = e.entry(conv.ID, p, "assistant", "Checked: October 28.", "stop", "", 5)
	p = e.entry(conv.ID, p, "user", "[Oryn automation results · automatic] 1 result(s).", "", "", 6)
	e.entry(conv.ID, p, "assistant", "AUTOMATION REPLY", "stop", "", 7)
	ex, err := e.c.Excerpt(e.ctx, conv.ID, first.LastSeq)
	require.NoError(t, err)
	assert.Equal(t, "主人：When does Node 24 become LTS?\n\n助手：October 2025, I believe.\n\nChecked: October 28.", ex.Text)
	assert.Equal(t, 1, ex.OwnerMessages)
	assert.Greater(t, ex.LastSeq, first.LastSeq)
	none, err := e.c.Excerpt(e.ctx, conv.ID, ex.LastSeq)
	require.NoError(t, err)
	assert.Empty(t, none.Text)
	assert.Zero(t, none.OwnerMessages)
}

// 只有已连上且有工具的服务器算就绪；没列出的、在连的、连上但零工具的都不算。
func TestMCPNotReady(t *testing.T) {
	list := []threads.MCPServerStatus{
		{Name: "mail", Status: "connected", ToolCount: 3},
		{Name: "cal", Status: "connecting"},
		{Name: "empty", Status: "connected", ToolCount: 0},
	}
	assert.Equal(t, []string{"cal", "empty", "gone"}, mcpNotReady(list, []string{"cal", "empty", "gone", "mail"}))
	assert.Empty(t, mcpNotReady(list, []string{"mail"}))
}

// M55：RecentTalk 只取 since 之后的主线对话，带 [MM-DD HH:mm] 与说话人，按发言口径取助手说出口的话。
func TestRecentTalk(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE bots SET speech_since = 0`)
	require.NoError(t, err)
	now := e.clk.Now()
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	addMainMsg(t, e, main.ID, 1, ms(49*time.Hour), "user", "上周的旧事")
	addMainMsg(t, e, main.ID, 2, ms(time.Hour), "user", "明天下午去看牙医")
	addMainMsg(t, e, main.ID, 3, ms(time.Hour-time.Minute), "assistant", tellCall("t1", "好的，记下了"))
	require.NoError(t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: new("m003"), ID: main.ID}))
	_, _, err = e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "好的，记下了", Source: mainMsgTool, ToolCallID: new("t1")}, speech{})
	require.NoError(t, err)

	ex, err := e.c.RecentTalk(e.ctx, now.Add(-48*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, ex.OwnerMessages)
	stamp := func(d time.Duration) string { return now.Add(-d).In(now.Location()).Format("01-02 15:04") }
	assert.Equal(t, "["+stamp(time.Hour)+"] 主人：明天下午去看牙医\n\n["+stamp(time.Hour-time.Minute)+"] 助手：好的，记下了", ex.Text)
}
