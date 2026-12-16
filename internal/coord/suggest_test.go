package coord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// limitSuggester 总是拒绝（每日上限已满）。
type limitSuggester struct{}

func (limitSuggester) Propose(context.Context, string, patrol.Proposal) (apigen.BotSuggestion, error) {
	return apigen.BotSuggestion{}, &patrol.Error{Code: patrol.CodeLimit, Message: "daily limit of 3 suggestions reached"}
}

func (limitSuggester) ProposeRecap(context.Context, string, []patrol.RecapProposal) ([]string, error) {
	return nil, &patrol.Error{Code: patrol.CodeLimit, Message: "limit"}
}

// TestSuggestActionTool：主线上的 suggest_action 经巡视服务写一条 kind = bot 的建议；非主线的助手对话与 Space 没有它；
// 受限主线不放行；巡视拒绝时原样带回错误码；「开始」后主线收到 `[Oryn suggestion · started by owner] <title>\n<ask>`。
func TestSuggestActionTool(t *testing.T) {
	e, fa, sent := inboxEnv(t)
	p := patrol.New(patrol.Config{Now: e.clk.Now, Started: e.c.WakeInbox}, e.st)
	e.c.SetPatrol(p)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	call := func(threadID, kind, variant, args string) threads.HostToolResult {
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: threadID, Kind: kind, ToolCallID: ids.New("tc"),
			Name: ToolSuggestAction, Args: json.RawMessage(args), Variant: variant})
	}
	const title, ask = "拆出迁移测试", "把迁移测试拆成独立 job，先开 PR 给我看。"
	args := `{"title":"` + title + `","why":"这周失败了 3 次","ask":"` + ask + `","link":"https://github.com/acme/app/pull/141"}`

	m := resultMap(t, call(main.ID, threads.KindAssistant, "", args))
	sid, _ := m["suggestionId"].(string)
	require.NotEmpty(t, sid)
	assert.NotNil(t, m["expiresAt"])
	var kind, botID string
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT kind, bot_id FROM bot_suggestions WHERE id = ?`, sid).Scan(&kind, &botID))
	assert.Equal(t, "bot", kind)
	assert.Equal(t, bots.PrimaryID, botID)

	asst := e.assistant()
	r := call(asst.ID, threads.KindAssistant, "", args)
	assert.Equal(t, "unknown_tool", errCodeOf(t, r), "非主线的助手对话没有它")
	sp := e.space("s", "")
	r = call(e.spaceChat(sp).ID, threads.KindSpace, "", args)
	assert.True(t, r.IsError, "Space 没有它：%s", r.Text)
	var n int
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM bot_suggestions`).Scan(&n))
	assert.Equal(t, 1, n, "被拒的调用不写建议")

	assert.Contains(t, frameNames(mainToolDefs()), ToolSuggestAction)
	assert.NotContains(t, frameNames(restrictProfile(threads.AgentProfile{Tools: mainToolDefs()}, false).Tools), ToolSuggestAction,
		"受限主线的工具表里没有它")
	r = call(main.ID, threads.KindAssistant, research.VariantMainRestricted, args)
	assert.Equal(t, CodeNotAvailable, errCodeOf(t, r), "受限主线拒绝")

	e.c.SetPatrol(limitSuggester{})
	r = call(main.ID, threads.KindAssistant, "", `{"title":"再来一条","why":"w","ask":"a"}`)
	require.True(t, r.IsError)
	assert.True(t, strings.HasPrefix(r.Text, patrol.CodeLimit+":"), r.Text)
	e.c.SetPatrol(p)

	_, err = p.Start(e.ctx, bots.PrimaryID, sid)
	require.NoError(t, err)
	require.True(t, fa.fireInbox())
	assert.Equal(t, "[Oryn suggestion · started by owner] "+title+"\n"+ask, <-sent)
}

func frameNames(defs []apigen.OmpFrame) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, frameName(d))
	}
	return out
}
