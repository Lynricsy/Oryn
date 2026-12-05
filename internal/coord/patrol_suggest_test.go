package coord

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// M49 巡视建议：「接下来」里的建议、「开始」经主线收件投递。

// suggestion 直接插入一条建议。
func (a *attnEnv) suggestion(id, botID, status string, createdAt int64) {
	a.exec(`INSERT INTO bot_suggestions (id, bot_id, key, kind, title, why, ask, link, ref_thread_id, status, created_at)
		VALUES (?, ?, ?, 'ci_failed', ?, 'why '||?, 'ask '||?, 'https://github.com/acme/app/pull/1', 'thr_ref', ?, ?)`,
		id, botID, "k-"+id, "title "+id, id, id, status, createdAt)
}

// TestAttentionSuggestions：upcoming 带 open 且未满 3 天的建议（kind suggestion，排在最后，按创建时间），字段齐全；
// 满 3 天、已处理、已归档 Bot 的不出现；botId 过滤。
func TestAttentionSuggestions(t *testing.T) {
	a := &attnEnv{env: newEnv(t, true)}
	a.now = a.clk.Now().UnixMilli()
	b, _ := a.specialBot("Writer", bots.CreatedByOwner)
	c, _ := a.specialBot("Gone", bots.CreatedByOwner)
	ttl := patrol.OpenTTL.Milliseconds()
	a.suggestion("bsg_b1", b.ID, "open", a.now-3_600_000)
	a.suggestion("bsg_b0", b.ID, "open", a.now-ttl)
	a.suggestion("bsg_b2", b.ID, "dismissed", a.now)
	a.suggestion("bsg_p1", bots.PrimaryID, "open", a.now-60_000)
	a.suggestion("bsg_c1", c.ID, "open", a.now)
	a.exec(`UPDATE bots SET archived_at = 1 WHERE id = ?`, c.ID)

	sugs := func(botID string) []apigen.AttentionUpcoming {
		t.Helper()
		got, err := a.c.Attention(a.ctx, botID)
		require.NoError(t, err)
		var out []apigen.AttentionUpcoming
		for _, u := range got.Upcoming {
			if u.Kind == apigen.AttentionSuggestion {
				out = append(out, u)
			}
		}
		return out
	}
	all := sugs("")
	require.Len(t, all, 2)
	assert.Equal(t, "bsg_b1", all[0].ID)
	assert.Equal(t, "bsg_p1", all[1].ID)
	u := all[0]
	created := a.now - 3_600_000
	exp := created + ttl
	kind := apigen.SuggestionCIFailed
	title, why, ask, link, thr := "title bsg_b1", "why bsg_b1", "ask bsg_b1", "https://github.com/acme/app/pull/1", "thr_ref"
	assert.Equal(t, apigen.AttentionUpcoming{
		Kind: apigen.AttentionSuggestion, BotID: b.ID, ID: "bsg_b1", Name: title, Title: &title, Why: &why, Ask: &ask, Link: &link,
		ThreadID: &thr, CreatedAt: &created, ExpiresAt: &exp, KindDetail: &kind,
	}, u)

	mine := sugs(b.ID)
	require.Len(t, mine, 1)
	assert.Equal(t, "bsg_b1", mine[0].ID)
	assert.Len(t, sugs(bots.PrimaryID), 1)
}

// TestInboxGroupSuggestion：建议每条单独一组，不与运行结果、研究发现或别的建议合并；相邻的运行结果仍合并。
func TestInboxGroupSuggestion(t *testing.T) {
	rows := []db.AssistantInbox{
		{ID: "1", Kind: "schedule"}, {ID: "2", Kind: "trigger"}, {ID: "3", Kind: patrol.InboxKind}, {ID: "4", Kind: patrol.InboxKind},
		{ID: "5", Kind: "research"}, {ID: "6", Kind: "schedule"},
	}
	var got [][]string
	var kinds []string
	for _, g := range groupInbox(rows) {
		var idsOf []string
		for _, r := range g.rows {
			idsOf = append(idsOf, r.ID)
		}
		got = append(got, idsOf)
		kinds = append(kinds, g.kind)
	}
	assert.Equal(t, [][]string{{"1", "2"}, {"3"}, {"4"}, {"5"}, {"6"}}, got)
	assert.Equal(t, []string{"", patrol.InboxKind, patrol.InboxKind, "research", ""}, kinds)
}

// TestSuggestionStartDelivers：patrol 的「开始」写进主线收件并经 WakeInbox 排投递；投进主线的是单独一条自动消息，首行
// `[Oryn suggestion · started by owner] <标题>`，其后是 ask 全文；它以 "[Oryn " 开头，不算主人亲手输入（不能当主人原话）。
// 同一窗口里的运行结果另成一条。
func TestSuggestionStartDelivers(t *testing.T) {
	e, fa, sent := inboxEnv(t)
	now := e.clk.Now().UnixMilli()
	ask := "巡视发现 acme/app#1 的 CI 在提交 abc1234 上失败了。请查一下失败原因。\n先告诉我打算怎么处理。"
	_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO bot_suggestions (id, bot_id, key, kind, title, why, ask, status, created_at)
		VALUES ('bsg_1', 'bot_primary', 'k', 'ci_failed', 'acme/app#1 的 CI 没过', 'PR「x」', ?, 'open', ?)`, ask, now)
	require.NoError(t, err)
	p := patrol.New(patrol.Config{Now: e.clk.Now, Started: e.c.WakeInbox}, e.st)

	id := e.workRow()
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "nightly", ThreadID: id, Outcome: "completed", Text: "ok"})
	out, err := p.Start(e.ctx, bots.PrimaryID, "bsg_1")
	require.NoError(t, err)
	assert.Equal(t, apigen.SuggestionAccepted, out.Status)
	require.True(t, fa.fireInbox())
	first := <-sent
	assert.True(t, strings.HasPrefix(first, inboxStatusHeader), first)
	require.True(t, fa.fireInbox(), "建议另成一条，再排一次")
	text := <-sent
	assert.Equal(t, "[Oryn suggestion · started by owner] acme/app#1 的 CI 没过\n"+ask, text)
	assert.True(t, transcript.IsAutomatedUserText(text), "首行以 [Oryn 开头：不算主人原话")
	assert.Zero(t, e.pendingInbox())

	_, err = p.Start(e.ctx, bots.PrimaryID, "bsg_1")
	var pe *patrol.Error
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, patrol.CodeResolved, pe.Code)
	assert.Zero(t, e.pendingInbox())
}
