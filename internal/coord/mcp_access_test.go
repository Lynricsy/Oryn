package coord

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// mcpAccessHome 是有一台 mail 服务器的全局 mcp.json。
var mcpAccessHome = fakeHome{"mcp.json": []byte(`{"mcpServers":{"mail":{"url":"https://mail.example/mcp"},"docs":{"url":"https://docs.example/mcp","botsOnly":true}}}`)}

// 按 Bot 的 MCP 访问：服务器级名单只给 Bot A，工具 send_email 单独只给 Bot B。A 能用除 send_email 以外的工具；B 服务器级
// 没给（资源等方法不转发），只能用 send_email；主 Bot 什么都用不了；旧格式凭据（不归属对话）同样只能用没有规则的。
func TestMCPAccessRules(t *testing.T) {
	ge := newGateEnv(t)
	ge.c.SetAgentConfig(mcpAccessHome, nil)
	a, mainA := ge.specialBot("Alpha", bots.CreatedByOwner)
	b, mainB := ge.specialBot("Beta", bots.CreatedByOwner)
	primary := ge.assistant()

	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{
		Bots:  []apigen.BotID{a.ID, a.ID},
		Tools: []apigen.McpToolAccess{{Tool: "send_email", Bots: []apigen.BotID{b.ID}}},
	}))

	cases := []struct {
		name     string
		thread   string
		noServer bool
		keep     map[string]bool
	}{
		{"Alpha", mainA.ID, false, map[string]bool{"list_mail": true, "send_email": false}},
		{"Beta", mainB.ID, true, map[string]bool{"list_mail": false, "send_email": true}},
		{"主 Bot", primary.ID, true, map[string]bool{"list_mail": false, "send_email": false}},
		{"旧格式凭据", "", true, map[string]bool{"list_mail": false, "send_email": false}},
	}
	for _, c := range cases {
		f, err := ge.c.MCPAccess(ge.ctx, c.thread, "mail")
		require.NoError(t, err, c.name)
		require.NotNil(t, f.Keep, c.name)
		assert.Equal(t, c.noServer, f.NoServer, c.name)
		for tool, want := range c.keep {
			assert.Equal(t, want, f.Keep(tool), "%s / %s", c.name, tool)
		}
	}
	f, err := ge.c.MCPAccess(ge.ctx, primary.ID, "docs")
	require.NoError(t, err)
	assert.Nil(t, f.Keep, "没有规则的服务器不受限")
	_, err = ge.c.MCPAccess(ge.ctx, "thr_missing", "mail")
	assert.Error(t, err, "对话不存在时失败关闭")

	got, err := ge.c.MCPServerAccess(ge.ctx, "mail")
	require.NoError(t, err)
	assert.Equal(t, apigen.McpServerAccess{Name: "mail", Workers: true, Bots: []apigen.BotID{a.ID},
		Tools: []apigen.McpToolAccess{{Tool: "send_email", Bots: []apigen.BotID{b.ID}}}}, got)
	docs, err := ge.c.MCPServerAccess(ge.ctx, "docs")
	require.NoError(t, err)
	assert.False(t, docs.Workers, "botsOnly 的服务器不给普通线程")
	assert.Nil(t, docs.Bots, "没有规则 = 所有 Bot")

	for _, c := range []struct {
		bot     string
		access  apigen.BotReachMcpServerAccess
		only    []string
		without []string
	}{
		{a.ID, apigen.BotReachMcpAccessSome, nil, []string{"send_email"}},
		{b.ID, apigen.BotReachMcpAccessSome, []string{"send_email"}, nil},
		{bots.PrimaryID, apigen.BotReachMcpAccessNone, nil, nil},
	} {
		reach, err := ge.c.reachMCP(ge.ctx, c.bot, nil)
		require.NoError(t, err)
		i := slices.IndexFunc(reach, func(m apigen.BotReachMcpServer) bool { return m.Name == "mail" })
		require.GreaterOrEqual(t, i, 0)
		assert.Equal(t, c.access, reach[i].Access, c.bot)
		assert.Equal(t, c.only, reach[i].OnlyTools, c.bot)
		assert.Equal(t, c.without, reach[i].WithoutTools, c.bot)
	}

	// 空名单 = 没有 Bot 能用；null = 回到所有 Bot
	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{Bots: []apigen.BotID{}, Tools: []apigen.McpToolAccess{}}))
	f, err = ge.c.MCPAccess(ge.ctx, mainA.ID, "mail")
	require.NoError(t, err)
	assert.True(t, f.NoServer)
	got, err = ge.c.MCPServerAccess(ge.ctx, "mail")
	require.NoError(t, err)
	assert.Equal(t, []apigen.BotID{}, got.Bots)
	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{Tools: []apigen.McpToolAccess{}}))
	f, err = ge.c.MCPAccess(ge.ctx, mainA.ID, "mail")
	require.NoError(t, err)
	assert.Nil(t, f.Keep)
}

// 写入校验：服务器不在全局 mcp.json → not_found；Bot 不存在或已归档、工具重复 → invalid_request，原规则不变。
func TestPutMCPServerAccessValidation(t *testing.T) {
	ge := newGateEnv(t)
	ge.c.SetAgentConfig(mcpAccessHome, nil)
	a, _ := ge.specialBot("Alpha", bots.CreatedByOwner)
	gone, _ := ge.specialBot("Gone", bots.CreatedByOwner)
	_, err := ge.st.Q.ArchiveBot(ge.ctx, db.ArchiveBotParams{ID: gone.ID, ArchivedAt: 1})
	require.NoError(t, err)
	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{Bots: []apigen.BotID{a.ID}, Tools: []apigen.McpToolAccess{}}))

	cases := []struct {
		name, server, code string
		in                 apigen.McpServerAccessInput
	}{
		{"没有这个服务器", "nope", CodeNotFound, apigen.McpServerAccessInput{Tools: []apigen.McpToolAccess{}}},
		{"Bot 不存在", "mail", CodeInvalid, apigen.McpServerAccessInput{Bots: []apigen.BotID{"bot_missing"}, Tools: []apigen.McpToolAccess{}}},
		{"Bot 已归档", "mail", CodeInvalid, apigen.McpServerAccessInput{Tools: []apigen.McpToolAccess{{Tool: "x", Bots: []apigen.BotID{gone.ID}}}}},
		{"工具重复", "mail", CodeInvalid, apigen.McpServerAccessInput{Tools: []apigen.McpToolAccess{{Tool: "x", Bots: []apigen.BotID{}}, {Tool: "x", Bots: []apigen.BotID{}}}}},
	}
	for _, c := range cases {
		err := ge.c.PutMCPServerAccess(ge.ctx, c.server, c.in)
		assert.Equal(t, c.code, errCode(err), c.name)
	}
	got, err := ge.c.MCPServerAccess(ge.ctx, "mail")
	require.NoError(t, err)
	assert.Equal(t, []apigen.BotID{a.ID}, got.Bots, "校验失败不改原规则")
}

// 不给这个 Bot 的工具：MCPReview 直接回给 Bot，不进守门人（不出卡、没有审查记录）；卡排队期间主人收回了权限时，
// 批准后不重放、结果说明不可用。
func TestMCPAccessReviewAndReplay(t *testing.T) {
	ge := newGateEnv(t)
	ge.c.SetAgentConfig(mcpAccessHome, nil)
	a, _ := ge.specialBot("Alpha", bots.CreatedByOwner)
	conv := ge.assistant()
	req, _ := json.Marshal(orbs.MCPReplay{Route: "m0", Server: "mail", Body: json.RawMessage(`{}`)})

	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{Bots: []apigen.BotID{a.ID}, Tools: []apigen.McpToolAccess{}}))
	v := ge.c.MCPReview(ge.ctx, orbs.MCPGateCall{ThreadID: conv.ID, Server: "mail", Tool: "send_email", Args: json.RawMessage(`{}`), Request: req})
	assert.False(t, v.Run)
	assert.Contains(t, v.Text, "not available to this Bot")
	rvs, err := ge.st.Q.ListGateReviews(ge.ctx, db.ListGateReviewsParams{Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, rvs, "没进守门人")

	// 放开后出卡，排队期间收回，批准后不执行
	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{Tools: []apigen.McpToolAccess{}}))
	ge.settings(gateAskRule, "")
	res := ge.send(conv, false, "hi")
	require.Equal(t, GateHeld, res.Verdict)
	rvs, err = ge.st.Q.ListGateReviews(ge.ctx, db.ListGateReviewsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rvs, 1)
	require.NoError(t, ge.c.PutMCPServerAccess(ge.ctx, "mail", apigen.McpServerAccessInput{Bots: []apigen.BotID{a.ID}, Tools: []apigen.McpToolAccess{}}))
	ge.choose(conv, rvs[0].ID, gateOptApprove)
	assert.Contains(t, ge.result(), "no longer available to this Bot")
	assert.Empty(t, ge.executed(), "收回权限后不重放")
}

// 规则变更后只重连范围真的变了的 Bot 的对话：两个专职 Bot 只改其中一个的名单时，另一个 Bot 与主 Bot 的对话不在重连
// 名单里；范围没变（规则原样再存一次，或只改普通线程开关）时谁都不重连；主 Bot 受影响时没有 bot_id 的旧对话也算它的。
func TestMCPChangedThreads(t *testing.T) {
	ge := newGateEnv(t)
	ge.c.SetAgentConfig(mcpAccessHome, nil)
	a, mainA := ge.specialBot("Alpha", bots.CreatedByOwner)
	b, mainB := ge.specialBot("Beta", bots.CreatedByOwner)
	primary := ge.assistant()
	only := func(ids ...string) mcpRules {
		r := mcpRules{server: map[string]bool{}}
		for _, id := range ids {
			r.server[id] = true
		}
		return r
	}
	open := mcpRules{}

	got, err := ge.c.mcpChangedThreads(ge.ctx, only(a.ID, b.ID), only(a.ID))
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{mainB.ID: true}, got, "只收回了 Beta")

	got, err = ge.c.mcpChangedThreads(ge.ctx, only(a.ID), only(a.ID))
	require.NoError(t, err)
	assert.Empty(t, got, "范围没变不重连")

	got, err = ge.c.mcpChangedThreads(ge.ctx, open, only(a.ID))
	require.NoError(t, err)
	assert.True(t, got[mainB.ID] && got[primary.ID], "从所有 Bot 收窄到 Alpha：Beta 与主 Bot 的对话都重连")
	assert.False(t, got[mainA.ID], "Alpha 的范围没变")

	tool := mcpRules{tools: map[string]map[string]bool{"send": {b.ID: true}}}
	got, err = ge.c.mcpChangedThreads(ge.ctx, open, tool)
	require.NoError(t, err)
	assert.True(t, got[mainA.ID] && got[primary.ID] && !got[mainB.ID], "工具单独只给 Beta：其余 Bot 丢了这个工具")
}
