package coord

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// M44：每个 Bot 一条主线（状态分片、收件按 Bot、备忘与发言按 Bot）、按 Bot 的提示词与技能白名单、建与归档 Bot。

// specialBot 建一个专职 Bot（经 CreateBot：同时确保主线），返回 Bot 与它的主线。
func (e *env) specialBot(name, createdBy string) (db.Bot, apigen.Thread) {
	e.t.Helper()
	c, mainID, err := e.c.CreateBot(e.ctx, bots.CreateParams{Name: &name, Persona: "You handle " + name + ".", CreatedBy: createdBy})
	require.NoError(e.t, err)
	require.NotEmpty(e.t, mainID)
	main, err := e.th.Get(e.ctx, mainID)
	require.NoError(e.t, err)
	return c.Bot, main
}

func TestBotMainsAreSeparate(t *testing.T) {
	e := newEnv(t, true)
	a, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	require.NotEqual(t, a.ID, mainB.ID)
	assert.Equal(t, bots.PrimaryID, deref(e.row(a.ID).BotID))
	assert.Equal(t, b.ID, deref(e.row(mainB.ID).BotID))
	require.NotNil(t, mainB.BotID)
	assert.Equal(t, b.ID, *mainB.BotID, "API 的线程带 botId")
	again, err := e.c.EnsureMain(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, mainB.ID, again.ID, "按 Bot 幂等")

	// 两条主线的分段计数互不影响
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	turn := func(id string) {
		e.c.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking})
		e.c.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle})
	}
	turn(a.ID)
	turn(a.ID)
	turn(mainB.ID)
	e.c.mu.Lock()
	ta, tb := e.c.botMainLocked("").ep.turns, e.c.botMainLocked(b.ID).ep.turns
	e.c.mu.Unlock()
	assert.Equal(t, 2, ta)
	assert.Equal(t, 1, tb)
}

// 收件按 bot_id 分组：交给 B 的结果只进 B 的主线，主 Bot 的只进主 Bot 的。
func TestInboxRoutesPerBot(t *testing.T) {
	e, _, _ := inboxEnv(t)
	type sentMsg struct{ main, text string }
	sent := make(chan sentMsg, 8)
	e.c.sentInbox = func(mainID, text string) { sent <- sentMsg{mainID, text} }
	a, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	w := e.work("x")
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_b", SourceName: "for-b", ThreadID: w.ID, Outcome: "completed", Text: "B-RESULT", BotID: b.ID})
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_a", SourceName: "for-a", ThreadID: w.ID, Outcome: "completed", Text: "A-RESULT"})
	rows, err := e.st.Q.ListPendingAssistantInbox(e.ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		if r.SourceID == "sch_b" {
			assert.Equal(t, b.ID, deref(r.BotID))
		} else {
			assert.Nil(t, r.BotID, "主 Bot 写 NULL")
		}
	}
	got := map[string]string{}
	deadline := time.Now().Add(15 * time.Second)
	for len(got) < 2 && time.Now().Before(deadline) {
		e.c.flushInbox(e.ctx)
		select {
		case m := <-sent:
			got[m.main] += m.text
		case <-time.After(200 * time.Millisecond):
		}
	}
	require.Len(t, got, 2)
	assert.Contains(t, got[mainB.ID], "B-RESULT")
	assert.NotContains(t, got[mainB.ID], "A-RESULT")
	assert.Contains(t, got[a.ID], "A-RESULT")
	assert.NotContains(t, got[a.ID], "B-RESULT")
}

// 交给已归档 Bot 的结果改交主 Bot（不丢）。
func TestHandOffToArchivedBotGoesToPrimary(t *testing.T) {
	e := newEnv(t, true)
	b, _ := e.specialBot("Ops", bots.CreatedByOwner)
	_, err := e.c.bots.Archive(e.ctx, b.ID)
	require.NoError(t, err)
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "trigger", SourceID: "ght_1", SourceName: "t", ThreadID: "T-x", Outcome: "completed", BotID: b.ID})
	rows, err := e.st.Q.ListPendingAssistantInbox(e.ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].BotID)
}

// A（主 Bot）的受限投递在途、甚至它的投递锁被占着时，B 的收件照常投出。
func TestRestrictedOfOneBotDoesNotBlockAnother(t *testing.T) {
	e, _, _ := inboxEnv(t)
	type sentMsg struct{ main, text string }
	sent := make(chan sentMsg, 8)
	e.c.sentInbox = func(mainID, text string) { sent <- sentMsg{mainID, text} }
	a, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	e.c.mu.Lock()
	pa := e.c.botMainLocked("")
	pa.restrict.want = true
	pa.restrict.inflight = map[string]*restrictedSend{"k1": {since: e.clk.Now()}}
	e.c.mu.Unlock()
	pa.sendMu.Lock()
	defer pa.sendMu.Unlock()

	w := e.work("x")
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_b", SourceName: "for-b", ThreadID: w.ID, Outcome: "completed", Text: "B-RESULT", BotID: b.ID})
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_a", SourceName: "for-a", ThreadID: w.ID, Outcome: "completed", Text: "A-RESULT"})
	bb := e.c.botMain(b.ID)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		e.c.flushBotInbox(e.ctx, bb)
		select {
		case m := <-sent:
			assert.Equal(t, mainB.ID, m.main)
			assert.Contains(t, m.text, "B-RESULT")
			assert.NotEqual(t, a.ID, m.main)
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Fatal("B 的收件被 A 挡住了")
}

// 备忘按 Bot：专职 Bot 主线的 update_main_notes 只改它自己的，近况只带自己的。M49：覆盖时旧文本存为旧版，记下 by = bot
// 与它的主线。
func TestNotesPerBot(t *testing.T) {
	e := newEnv(t, true)
	a, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	r := e.call(mainB, ToolUpdateNotes, `{"text":"B-NOTE"}`, true)
	require.False(t, r.IsError, r.Text)
	n, err := e.c.Notes(e.ctx)
	require.NoError(t, err)
	assert.Empty(t, n.Text, "主 Bot 的备忘不变")
	nb, err := e.c.bots.Notes(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, "B-NOTE", nb.Text)
	briefB, err := e.c.mainBrief(e.ctx, mainB.ID)
	require.NoError(t, err)
	assert.Contains(t, briefB, "B-NOTE")
	briefA, err := e.c.mainBrief(e.ctx, a.ID)
	require.NoError(t, err)
	assert.NotContains(t, briefA, "B-NOTE")

	r = e.call(mainB, ToolUpdateNotes, `{"text":"B-NOTE-2"}`, true)
	require.False(t, r.IsError, r.Text)
	vs, err := e.c.bots.NotesVersions(e.ctx, b.ID)
	require.NoError(t, err)
	require.Len(t, vs, 1)
	assert.Equal(t, "B-NOTE", vs[0].Text)
	assert.Equal(t, string(bots.NotesByBot), vs[0].Actor)
	require.NotNil(t, vs[0].ThreadID)
	assert.Equal(t, mainB.ID, *vs[0].ThreadID)
}

// tell_owner 在专职 Bot 的主线写它自己的 bot_id。
func TestTellOwnerRecordsOwnBot(t *testing.T) {
	e := newEnv(t, true)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	r := e.call(mainB, ToolTellOwner, `{"text":"hello from ops"}`, true)
	require.False(t, r.IsError, r.Text)
	msgs, err := e.st.Q.ListMainMessages(e.ctx, db.ListMainMessagesParams{ThreadID: mainB.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, b.ID, msgs[0].BotID)
}

// 启动参数的技能白名单只含对话所属 Bot 的前缀；提示词带它的身份与同事段。
func TestProfilePerBot(t *testing.T) {
	e := newEnv(t, true)
	a, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)

	prof, err := e.c.AgentProfile(e.ctx, mainB.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{SkillName, DocsSkillName, DemoSkillName, "b" + bots.ShortID(b) + "-*"}, prof.Skills)
	assert.True(t, strings.HasPrefix(prof.SystemPrompt, "Your name is Ops."), prof.SystemPrompt[:80])
	assert.Contains(t, prof.SystemPrompt, "You handle Ops.")
	assert.Contains(t, prof.SystemPrompt, "## Your colleagues")
	assert.Contains(t, prof.SystemPrompt, "ask them to hand it over")
	assert.Contains(t, prof.SystemPrompt, "You can talk with other bots in the group chat rooms you share with them", "M46：房间里可以交流")
	assert.NotContains(t, prof.SystemPrompt, "You cannot contact other bots directly")

	conv, err := e.c.CreateConversation(e.ctx, threads.CoordinatorParams{BotID: b.ID})
	require.NoError(t, err)
	require.NotNil(t, conv.BotID)
	assert.Equal(t, b.ID, *conv.BotID)
	prof, err = e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{SkillName, DocsSkillName, DemoSkillName, "b" + bots.ShortID(b) + "-*"}, prof.Skills, "手动对话同样按所属 Bot")

	prof, err = e.c.AgentProfile(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{SkillName, DocsSkillName, DemoSkillName, "bot-*"}, prof.Skills)
	assert.Contains(t, prof.SystemPrompt, "- Ops", "主 Bot 也列出专职 Bot")
	assert.NotContains(t, prof.SystemPrompt, "You handle Ops.")

	// 写技能：结果给的是这个 Bot 的技能全名
	r := e.call(mainB, ToolWriteSkill, `{"name":"deploy","description":"When deploying","content":"Run it."}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, "skill://b"+bots.ShortID(b)+"-deploy")
}

// 自动回合里 create_bot 出确认卡；主人批准后建成（created_by = 发起的 Bot）并有主线。
func TestCreateBotCardThenApprove(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	r := e.call(conv, ToolCreateBot, `{"name":"Researcher","title":"papers","persona":"You read papers."}`, false)
	require.True(t, r.IsError, "没有工作内容不建")
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), r.Text)
	r = e.call(conv, ToolCreateBot, `{"name":"Researcher","title":"papers","duties":"Summarize new papers.","persona":"Terse."}`, false)
	require.False(t, r.IsError, r.Text)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.Text), &v))
	require.Equal(t, "awaiting_owner", v["status"])
	list, err := e.c.bots.List(e.ctx, false)
	require.NoError(t, err)
	require.Len(t, list, 1, "卡片批准之前不建")

	e.c.UIAnswered(e.ctx, conv.ID, v["confirmationId"].(string), json.RawMessage(`{"confirmed":true}`))
	list, err = e.c.bots.List(e.ctx, false)
	require.NoError(t, err)
	require.Len(t, list, 2)
	nb := list[1]
	assert.Equal(t, "Researcher", deref(nb.Name))
	assert.Equal(t, "Summarize new papers.", nb.Duties)
	assert.Equal(t, "Terse.", nb.Persona)
	assert.Equal(t, bots.CreatedByBot(bots.PrimaryID), nb.CreatedBy)
	main, err := e.st.Q.GetMainThreadByBot(e.ctx, nb.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), main.Main)
}

// 工作内容与 persona 各自放得下、合起来超过通知正文的上限：标明没写全，通知据此写「没显示全」；卡面上两项都是全文。
func TestCreateBotSummaryCut(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	r := e.call(conv, ToolCreateBot, `{"name":"R","duties":"`+strings.Repeat("字", 1200)+`","persona":"`+strings.Repeat("文", 1200)+`"}`, false)
	require.False(t, r.IsError, r.Text)
	var frames []json.RawMessage
	require.Eventually(t, func() bool { frames = pending(t, e.th, conv.ID); return len(frames) == 1 }, 10*time.Second, 20*time.Millisecond)
	c, ok := uiprompt.SingleChoice(frames[0], uiprompt.Labels{})
	require.True(t, ok)
	assert.True(t, c.Partial)
	assert.NotContains(t, string(frames[0]), `"paramsTruncated"`)
}

// archive_bot 只能归档自己建的 Bot；归档使主线归档，取消归档恢复。
func TestArchiveBotOwnOnlyAndMainFollows(t *testing.T) {
	e := newEnv(t, true)
	svc := bots.New(bots.Config{Now: e.clk.Now, OnArchived: func(id string, archived bool) {
		e.c.OnBotArchived(context.Background(), id, archived)
	}}, e.st)
	e.c.SetBots(svc)
	conv := e.assistant()
	owned, _ := e.specialBot("Owned", bots.CreatedByOwner)
	r := e.call(conv, ToolArchiveBot, `{"botId":"`+owned.ID+`"}`, true)
	errText(t, r, CodeForbidden)

	mine, mainMine := e.specialBot("Mine", bots.CreatedByBot(bots.PrimaryID))
	r = e.call(conv, ToolArchiveBot, `{"botId":"`+mine.ID+`"}`, true)
	require.False(t, r.IsError, r.Text)
	got, err := svc.Get(e.ctx, mine.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.ArchivedAt)
	assert.NotNil(t, e.row(mainMine.ID).ArchivedAt, "主线随 Bot 归档")
	_, err = e.th.Patch(e.ctx, mainMine.ID, apigen.ThreadPatch{Archived: new(false)})
	require.NoError(t, err)
	_, err = e.th.Patch(e.ctx, mainMine.ID, apigen.ThreadPatch{Archived: new(true)})
	require.Error(t, err, "PATCH 仍不能归档主线")

	_, err = svc.Unarchive(e.ctx, mine.ID)
	require.NoError(t, err)
	assert.Nil(t, e.row(mainMine.ID).ArchivedAt, "取消归档恢复主线")

	_, err = svc.Archive(e.ctx, mine.ID)
	require.NoError(t, err)
	assert.NotNil(t, e.row(mainMine.ID).ArchivedAt)
	_, err = svc.Unarchive(e.ctx, mine.ID)
	require.NoError(t, err)
	assert.Nil(t, e.row(mainMine.ID).ArchivedAt)
}

// 自动回合里 archive_bot 出卡；归档时 Bot 对话里待答的卡按过期处理。
func TestArchiveBotCardAndExpiresCards(t *testing.T) {
	e := newEnv(t, true)
	var mu sync.Mutex
	e.c.SetBots(bots.New(bots.Config{Now: e.clk.Now, OnArchived: func(id string, archived bool) {
		mu.Lock()
		defer mu.Unlock()
		e.c.OnBotArchived(context.Background(), id, archived)
	}}, e.st))
	conv := e.assistant()
	mine, mainMine := e.specialBot("Mine", bots.CreatedByBot(bots.PrimaryID))
	// 它的主线里有一张待答的卡（自动回合改身份）
	r := e.call(mainMine, ToolUpdateProfile, `{"title":"new"}`, false)
	require.False(t, r.IsError, r.Text)
	var card map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.Text), &card))

	r = e.call(conv, ToolArchiveBot, `{"botId":"`+mine.ID+`"}`, false)
	require.False(t, r.IsError, r.Text)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.Text), &v))
	require.Equal(t, "awaiting_owner", v["status"])
	e.c.UIAnswered(e.ctx, conv.ID, v["confirmationId"].(string), json.RawMessage(`{"confirmed":true}`))
	got, err := e.c.bots.Get(e.ctx, mine.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.ArchivedAt)
	row, err := e.st.Q.GetAssistantConfirmation(e.ctx, card["confirmationId"].(string))
	require.NoError(t, err)
	assert.Equal(t, confirmExpired, row.State)
}

// TestBotSkillsOrynIsolated：经 oryn 读技能时只能读自己的（D4 硬隔离）。专职 Bot 读别的 Bot、或走主 Bot 的
// 单例别名 → forbidden 且不发请求；主 Bot 读别名与自己照常；主人的 REST 不经这里，不受影响。
func TestBotSkillsOrynIsolated(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{}
	e.c.SetAPI(fake)
	ops, opsMain := e.specialBot("Ops", bots.CreatedByOwner)
	primary := e.assistant()

	denied := func(conv apigen.Thread, op string, args any) {
		t.Helper()
		n := fake.count()
		res := e.call(conv, ToolOryn, orynArgs(op, args), true)
		require.True(t, res.IsError, op)
		assert.True(t, strings.HasPrefix(res.Text, CodeForbidden+":"), res.Text)
		assert.Equal(t, n, fake.count(), "%s 被拒时不发请求", op)
	}
	allowed := func(conv apigen.Thread, op string, args any, target string) {
		t.Helper()
		res := e.call(conv, ToolOryn, orynArgs(op, args), true)
		require.False(t, res.IsError, res.Text)
		assert.Equal(t, target, fake.last(t).target)
	}

	// 专职 Bot：别的 Bot 与主 Bot 别名都拒绝，自己的放行
	denied(opsMain, "listSkillsOfBot", map[string]any{"id": bots.PrimaryID})
	denied(opsMain, "getSkillOfBot", map[string]any{"id": bots.PrimaryID, "name": "deploy"})
	denied(opsMain, "listBotSkills", map[string]any{})
	denied(opsMain, "getBotSkill", map[string]any{"name": "deploy"})
	allowed(opsMain, "listSkillsOfBot", map[string]any{"id": ops.ID}, "/api/v1/bots/"+ops.ID+"/skills")

	// 主 Bot：读专职 Bot 的技能同样拒绝；别名与自己的 id 放行
	denied(primary, "listSkillsOfBot", map[string]any{"id": ops.ID})
	allowed(primary, "listBotSkills", map[string]any{}, "/api/v1/assistant/skills")
	allowed(primary, "getSkillOfBot", map[string]any{"id": bots.PrimaryID, "name": "deploy"}, "/api/v1/bots/"+bots.PrimaryID+"/skills/deploy")
}
