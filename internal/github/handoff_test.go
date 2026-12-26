package github

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M19 步骤 3.3：触发规则的“交给助手”。

// 开关随规则增改存取。
func TestTriggerHandToAssistantCRUD(t *testing.T) {
	e := newTriggerEnv(t)
	tr := e.trigger(apigen.GitHubTriggerInput{Name: "triage", Event: "issue_opened", Prompt: "p", HandToAssistant: new(true)})
	assert.True(t, tr.HandToAssistant)
	up, err := e.s.UpdateTrigger(e.ctx, tr.ID, apigen.GitHubTriggerPatch{Prompt: new("q")})
	require.NoError(t, err)
	assert.True(t, up.HandToAssistant, "省略 = 不变")
	up, err = e.s.UpdateTrigger(e.ctx, tr.ID, apigen.GitHubTriggerPatch{HandToAssistant: new(false)})
	require.NoError(t, err)
	assert.False(t, up.HandToAssistant)
}

// 开着开关的规则线程，每个 GitHub 回合结束（任何终态）都交接；别人的标签、本地处理、没开开关的规则不交接。
func TestTriggerHandOffOnTurn(t *testing.T) {
	e := newTaskEnv(t, apigen.GitHubTriggerInput{HandToAssistant: new(true)})
	var got []schedule.HandOff
	e.s.cfg.HandOff = func(_ context.Context, h schedule.HandOff) { got = append(got, h) }
	thr := e.thread()
	obs := e.s.TurnObserver()
	turn := func(ev threads.TurnEvent) {
		ev.ThreadID = thr
		obs.TurnEnded(ev)
		e.drain()
	}
	turn(threads.TurnEvent{Tag: "srn_x", Status: threads.TurnCompleted})
	turn(threads.TurnEvent{Tag: newTurnTag(), Status: threads.TurnCompleted, Local: true})
	assert.Empty(t, got)

	turn(threads.TurnEvent{Tag: newTurnTag(), Status: threads.TurnCompleted, Text: "fixed it", HasText: true})
	turn(threads.TurnEvent{Tag: newTurnTag(), Status: threads.TurnError, Error: "rate limited"})
	require.Len(t, got, 2)
	assert.Equal(t, schedule.HandOff{Kind: "trigger", SourceID: e.rule.ID, SourceName: e.rule.Name, ThreadID: thr, Outcome: "completed", Text: "fixed it"}, got[0])
	assert.Equal(t, "failed", got[1].Outcome)
	assert.Equal(t, "rate limited", got[1].Error)

	obs.(threads.SupplementObserver).TurnSupplemented(threads.TurnEvent{ThreadID: thr, Tag: newTurnTag(), Status: threads.TurnCompleted, Text: "missed one", HasText: true})
	e.drain()
	require.Len(t, got, 3)
	assert.Equal(t, schedule.OutcomeSupplement, got[2].Outcome)
	assert.Equal(t, "missed one", got[2].Text)

	off := newTaskEnv(t, apigen.GitHubTriggerInput{})
	var none []schedule.HandOff
	off.s.cfg.HandOff = func(_ context.Context, h schedule.HandOff) { none = append(none, h) }
	offThr := off.thread()
	off.s.TurnObserver().TurnEnded(threads.TurnEvent{ThreadID: offThr, Tag: newTurnTag(), Status: threads.TurnCompleted})
	off.drain()
	assert.Empty(t, none)
}

// M44：触发规则的归属 Bot——存取（更新时省略沿用、主 Bot 规范为 NULL）、不存在或已归档的 Bot 被拒、交接带 BotID。
func TestTriggerHandOffBot(t *testing.T) {
	e := newTaskEnv(t, apigen.GitHubTriggerInput{HandToAssistant: new(true)})
	bot := func(id string) {
		require.NoError(t, e.st.Q.InsertBot(e.ctx, db.InsertBotParams{ID: id, Persona: "p", CreatedAt: 1, UpdatedAt: 1,
			CreatedBy: "owner", ComputerBinding: "shared", ShortID: "s" + id}))
	}
	bot("bot_a")
	bot("bot_old")
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE bots SET archived_at = 1 WHERE id = 'bot_old'`)
	require.NoError(t, err)
	botOf := func() *string {
		tr, err := e.st.Q.GetGithubTrigger(e.ctx, e.rule.ID)
		require.NoError(t, err)
		return tr.BotID
	}

	_, err = e.s.UpdateTrigger(e.ctx, e.rule.ID, apigen.GitHubTriggerPatch{BotID: new("bot_nope")})
	assert.Equal(t, "invalid_request", codeOf(err))
	_, err = e.s.UpdateTrigger(e.ctx, e.rule.ID, apigen.GitHubTriggerPatch{BotID: new("bot_old")})
	assert.Equal(t, "invalid_request", codeOf(err))
	_, err = e.s.CreateTrigger(e.ctx, e.prj, apigen.GitHubTriggerInput{Name: "x", Event: "issue_opened", Prompt: "p", BotID: new("bot_old")})
	assert.Equal(t, "invalid_request", codeOf(err), "已归档的 Bot 不能新建")
	got0, err := e.s.UpdateTrigger(e.ctx, e.rule.ID, apigen.GitHubTriggerPatch{BotID: new("bot_primary")})
	require.NoError(t, err)
	assert.Nil(t, botOf(), "主 Bot 存 NULL")
	assert.Equal(t, "bot_primary", got0.BotID, "读出时主 Bot 显式为 bot_primary")

	_, err = e.s.UpdateTrigger(e.ctx, e.rule.ID, apigen.GitHubTriggerPatch{BotID: new("bot_a")})
	require.NoError(t, err)
	_, err = e.s.UpdateTrigger(e.ctx, e.rule.ID, apigen.GitHubTriggerPatch{Prompt: new("q")})
	require.NoError(t, err)
	assert.Equal(t, new("bot_a"), botOf(), "更新时省略 = 沿用")
	nt, err := e.s.CreateTrigger(e.ctx, e.prj, apigen.GitHubTriggerInput{Name: "y", Event: "issue_opened", Prompt: "p", BotID: new("bot_a")})
	require.NoError(t, err)
	assert.Equal(t, "bot_a", nt.BotID)
	row, err := e.st.Q.GetGithubTrigger(e.ctx, nt.ID)
	require.NoError(t, err)
	assert.Equal(t, new("bot_a"), row.BotID)

	var got []schedule.HandOff
	e.s.cfg.HandOff = func(_ context.Context, h schedule.HandOff) { got = append(got, h) }
	thr := e.thread()
	e.s.TurnObserver().TurnEnded(threads.TurnEvent{ThreadID: thr, Tag: newTurnTag(), Status: threads.TurnCompleted})
	e.drain()
	require.Len(t, got, 1)
	assert.Equal(t, "bot_a", got[0].BotID)
}
