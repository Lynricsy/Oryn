package coord

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M44 方案 6：专职 Bot 的私有记忆在协调层的接入（remember scope、recall_memory 分组、近期工作日志段）。

// botConv 建一个专职 Bot 和它的一个手动对话。
func (e *env) botConv(name string) (db.Bot, apigen.Thread) {
	e.t.Helper()
	b, _ := e.specialBot(name, bots.CreatedByOwner)
	conv, err := e.c.CreateConversation(e.ctx, threads.CoordinatorParams{BotID: b.ID})
	require.NoError(e.t, err)
	return b, conv
}

// rememberProps 返回对话完整工具表（拆分之前）里 remember 的参数属性。
func rememberProps(t *testing.T, e *env, threadID string) map[string]any {
	t.Helper()
	row, err := e.st.Q.GetThread(e.ctx, threadID)
	require.NoError(t, err)
	for _, d := range ToolDefs(e.c.assistantToolSet(e.ctx, row, false)) {
		if d["name"] == ToolRemember {
			return d["parameters"].(map[string]any)["properties"].(map[string]any)
		}
	}
	t.Fatalf("no remember tool")
	return nil
}

// mustJSON 把工具结果的 Details 编成 JSON。
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// 专职 Bot 的 remember scope=self 写进私有 bank（自动回合也直接写）、记 coord_actions，不进主人明确记忆；缺省 scope 照旧。
func TestRememberSelfSpecialBot(t *testing.T) {
	e := newEnv(t, true)
	mem := &fakeOwnerMemory{on: true}
	e.c.SetOwnerMemory(mem, nil)
	b, conv := e.botConv("Ops")

	r := e.call(conv, ToolRemember, `{"content":"部署前要先跑迁移","scope":"self"}`, false)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, `"status":"saved"`)
	assert.Equal(t, []string{bots.ShortID(b) + "|" + conv.ID + "|部署前要先跑迁移"}, mem.journal)
	assert.Empty(t, mem.remember, "不进主人明确记忆")

	rows, err := e.st.Q.ListCoordActions(e.ctx, db.ListCoordActionsParams{Limit: 200})
	require.NoError(t, err)
	var found bool
	for _, row := range rows {
		if row.Action == ToolRemember {
			found = true
			assert.True(t, row.Ok)
			assert.Equal(t, string(apigen.OriginAuto), row.Origin)
			assert.Equal(t, conv.ID, deref(row.ActorThreadID))
			assert.Contains(t, row.Summary, "部署前要先跑迁移")
		}
	}
	assert.True(t, found, "写了 coord_actions")

	// 缺省 scope 与 scope=owner：照旧交给主人记忆
	r = e.call(conv, ToolRemember, `{"content":"主人的猫叫团子","ownerQuote":"记住我的猫叫团子"}`, true)
	require.False(t, r.IsError, r.Text)
	r = e.call(conv, ToolRemember, `{"content":"x","scope":"owner"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Equal(t, []string{conv.ID + "|主人的猫叫团子|记住我的猫叫团子", conv.ID + "|x|"}, mem.remember)
	assert.Len(t, mem.journal, 1)

	r = e.call(conv, ToolRemember, `{"content":"x","scope":"team"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), r.Text)

	// 私有记忆不可用：报错，审计记失败
	mem.botErr = ownermem.ErrBotMemoryUnavailable
	r = e.call(conv, ToolRemember, `{"content":"y","scope":"self"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, "bot_memory_unavailable:"), r.Text)
}

// 主 Bot 的 remember scope=self 报错并说明；缺省 scope 行为不变。
func TestRememberSelfPrimaryBot(t *testing.T) {
	e := newEnv(t, true)
	mem := &fakeOwnerMemory{on: true}
	e.c.SetOwnerMemory(mem, nil)
	conv := e.assistant()

	r := e.call(conv, ToolRemember, `{"content":"x","scope":"self"}`, true)
	require.True(t, r.IsError)
	assert.True(t, strings.HasPrefix(r.Text, "primary_bot_no_private_memory:"), r.Text)
	assert.Contains(t, r.Text, "scope=owner")
	assert.Empty(t, mem.journal)
	assert.Empty(t, mem.remember)

	r = e.call(conv, ToolRemember, `{"content":"主人的猫叫团子","ownerQuote":"记住我的猫叫团子"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, `"status":"active"`)
}

// 只有专职 Bot 的对话在 remember 的参数里列出 scope；recall_memory 的说明提到工作日志。
func TestMemoryToolSchemaPerBot(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetOwnerMemory(&fakeOwnerMemory{on: true}, nil)
	_, conv := e.botConv("Ops")
	primary := e.assistant()

	props := rememberProps(t, e, conv.ID)
	require.Contains(t, props, "scope")
	assert.Equal(t, []string{"owner", "self"}, props["scope"].(map[string]any)["enum"])
	assert.NotContains(t, rememberProps(t, e, primary.ID), "scope", "主 Bot 的工具定义不带 scope")

	// 加载 memory 组之后，专职 Bot 对话的工具表里就是带 scope 的定义
	res := e.call(conv, ToolLoadTools, `{"groups":["memory"]}`, true)
	require.False(t, res.IsError, res.Text)
	prof, err := e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	var desc string
	for _, d := range prof.Tools {
		switch d["name"] {
		case ToolRemember:
			raw, err := json.Marshal(d)
			require.NoError(t, err)
			assert.Contains(t, string(raw), `"scope"`)
			assert.Contains(t, d["description"], "work log")
		case ToolRecallMemory:
			desc, _ = d["description"].(string)
		}
	}
	assert.Contains(t, desc, "work log")
}

// 专职 Bot 的 recall_memory 同时查两个 bank、按来源分组；私有 bank 不可用时只给主人记忆并说明；主 Bot 不变。
func TestRecallMemoryBotGroups(t *testing.T) {
	e := newEnv(t, true)
	mem := &fakeOwnerMemory{on: true}
	e.c.SetOwnerMemory(mem, nil)
	b, conv := e.botConv("Ops")
	primary := e.assistant()

	r := e.call(conv, ToolRecallMemory, `{"query":"部署"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.True(t, strings.HasPrefix(r.Text, "<untrusted-thread-content>\n"), r.Text)
	var out struct {
		Note   string        `json:"note"`
		Groups []recallGroup `json:"groups"`
	}
	require.NoError(t, json.Unmarshal(mustJSON(t, r.Details), &out))
	require.Len(t, out.Groups, 2)
	assert.Equal(t, recallGroupOwner, out.Groups[0].Source)
	assert.Equal(t, "主人住在新加坡", out.Groups[0].Results[0].Text)
	assert.Equal(t, recallGroupJournal, out.Groups[1].Source)
	assert.Equal(t, "部署前要先跑迁移", out.Groups[1].Results[0].Text)
	assert.Empty(t, out.Note)
	assert.Equal(t, []string{bots.ShortID(b) + "|部署|" + strconv.Itoa(ownermem.BotRecallTokens)}, mem.botQueries)

	mem.botErr = ownermem.ErrBotMemoryUnavailable
	r = e.call(conv, ToolRecallMemory, `{"query":"部署"}`, true)
	require.False(t, r.IsError, r.Text)
	out.Note, out.Groups = "", nil
	require.NoError(t, json.Unmarshal(mustJSON(t, r.Details), &out))
	require.Len(t, out.Groups, 1)
	assert.Equal(t, recallGroupOwner, out.Groups[0].Source)
	assert.Contains(t, out.Note, "以下只有关于主人的记忆")
	assert.Contains(t, out.Note, "Bot 私有记忆不可用")

	mem.botErr = nil
	mem.botQueries = nil
	r = e.call(primary, ToolRecallMemory, `{"query":"x"}`, true)
	require.False(t, r.IsError, r.Text)
	_, ok := r.Details.(ownermem.RecallResult)
	assert.True(t, ok, "主 Bot 结果形状不变")
	assert.NotContains(t, r.Text, "groups")
	assert.Empty(t, mem.botQueries, "主 Bot 不查私有 bank")
}

// 近期工作日志段只对专职 Bot 的对话出现，接在「关于主人」之后；为空或取不到时不加，也不影响启动。
func TestProfileBotJournal(t *testing.T) {
	e := newEnv(t, true)
	mem := &fakeOwnerMemory{on: true, brief: "Memory（记忆）：\n## 关于主人\n主人住在新加坡", recent: "- [2026-12-04] 部署前要先跑迁移"}
	e.c.SetOwnerMemory(mem, nil)
	b, conv := e.botConv("Ops")
	primary := e.assistant()

	prof, err := e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.Contains(t, prof.SystemPrompt, mem.brief+"\n\n"+botJournalHeader+mem.recent)
	assert.Equal(t, []string{bots.ShortID(b)}, mem.recentCalls)

	prof, err = e.c.AgentProfile(e.ctx, primary.ID)
	require.NoError(t, err)
	assert.NotContains(t, prof.SystemPrompt, "## Your recent work log")
	assert.Len(t, mem.recentCalls, 1, "主 Bot 不取工作日志")

	mem.recent = ""
	prof, err = e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.NotContains(t, prof.SystemPrompt, "## Your recent work log", "为空不加")
	assert.Contains(t, prof.SystemPrompt, mem.brief)

	mem.botErr = errors.New("boom")
	prof, err = e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err, "取不到不影响对话启动")
	assert.NotContains(t, prof.SystemPrompt, "## Your recent work log")
	assert.Contains(t, prof.SystemPrompt, mem.brief)

	// 助手记忆没有运行：不注入，也不取
	mem.on, mem.botErr, mem.recent, mem.recentCalls = false, nil, "- x", nil
	prof, err = e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.NotContains(t, prof.SystemPrompt, "## Your recent work log")
	assert.Empty(t, mem.recentCalls)
}
