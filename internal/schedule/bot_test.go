package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M44：定时的归属 Bot。

const primaryBot = "bot_primary"

// bot 新建一个专职 Bot。
func (f *fixture) bot(id string) string {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.InsertBot(f.ctx, db.InsertBotParams{ID: id, Persona: "p", CreatedAt: 1, UpdatedAt: 1,
		CreatedBy: "owner", ComputerBinding: "shared", ShortID: "s" + id}))
	return id
}

func (f *fixture) archiveBot(id string) { f.exec(`UPDATE bots SET archived_at = 1 WHERE id = ?`, id) }

// mainThread 建一条属于 botID 的主线。
func (f *fixture) mainThread(botID string) string {
	f.t.Helper()
	id := ids.Thread()
	require.NoError(f.t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "assistant", ID: id, Title: "Main", Main: new(int64(1)),
		TitleSource: "user", State: string(apigen.ThreadStateIdle), SessionDir: "~/.oryn/threads/" + id, CreatedAt: 1, UpdatedAt: 1,
		BotID: &botID}))
	return id
}

// 存取：新建写 bot_id、主 Bot 存 NULL、更新时省略沿用、"" 改回主 Bot；BotOf 读出。
func TestScheduleBotStored(t *testing.T) {
	f := newFixture(t)
	b := f.bot("bot_a")
	s := f.putNew(Input{Name: "digest", Kind: KindEvery, Every: "1h", Prompt: "p", HandToAssistant: new(true), BotID: &b})
	assert.Equal(t, &b, f.sched(s.ID).BotID)
	got, err := f.s.BotOf(f.ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, b, got)

	_, err = f.s.Put(f.ctx, s.ID, Input{Name: "digest", Kind: KindEvery, Every: "2h", Prompt: "q"}, "user")
	require.NoError(t, err)
	assert.Equal(t, &b, f.sched(s.ID).BotID, "更新定义不丢 bot_id")
	_, err = f.s.Put(f.ctx, s.ID, Input{Name: "digest", Kind: KindEvery, Every: "2h", Prompt: "q"}, "agent")
	require.NoError(t, err)
	assert.Equal(t, &b, f.sched(s.ID).BotID, "agent 改写同样沿用")
	_, err = f.s.Put(f.ctx, s.ID, Input{Name: "digest", Kind: KindEvery, Every: "2h", Prompt: "q", BotID: new("")}, "user")
	require.NoError(t, err)
	assert.Nil(t, f.sched(s.ID).BotID, `"" = 主 Bot`)

	p := f.putNew(Input{Name: "p", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: new(primaryBot)})
	assert.Nil(t, f.sched(p.ID).BotID, "主 Bot 规范成 NULL")
	got, err = f.s.BotOf(f.ctx, p.ID)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// 不存在或已归档的 Bot：新建、修改与恢复都被拒；改指别的 Bot 可以。
func TestScheduleBotRejected(t *testing.T) {
	f := newFixture(t)
	a, old := f.bot("bot_a"), f.bot("bot_old")
	f.archiveBot(old)
	_, err := f.s.Put(f.ctx, "", Input{Mode: ModeNewThread, Name: "x", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: new("bot_nope")}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.Put(f.ctx, "", Input{Mode: ModeNewThread, Name: "x", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &old}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.PutForThread(f.ctx, f.thread(), Input{Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &old}, "agent")
	requireCode(t, err, CodeInvalidSchedule)

	s := f.putNew(Input{Name: "x", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &a})
	_, err = f.s.Put(f.ctx, s.ID, Input{Name: "x", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &old}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.SetEnabled(f.ctx, s.ID, false)
	require.NoError(t, err)
	f.archiveBot(a)
	_, err = f.s.Put(f.ctx, s.ID, Input{Name: "x", Kind: KindEvery, Every: "2h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.SetEnabled(f.ctx, s.ID, true)
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.Put(f.ctx, s.ID, Input{Name: "x", Kind: KindEvery, Every: "2h", Prompt: "p", BotID: new("")}, "user")
	require.NoError(t, err, "改回主 Bot 可以")
}

// 主线上的提醒归该主线的 Bot：没给时自动取，给了别的 Bot 被拒；主 Bot 的主线存 NULL。
func TestMainReminderBot(t *testing.T) {
	f := newFixture(t)
	a, b := f.bot("bot_a"), f.bot("bot_b")
	main := f.mainThread(a)
	put := func(name string, bot *string) (apigen.Schedule, error) {
		return f.s.Put(f.ctx, "", Input{Mode: ModeThread, ThreadID: main, Name: name, Kind: KindEvery, Every: "1h", Prompt: "p", BotID: bot}, "agent")
	}
	r, err := put("r1", nil)
	require.NoError(t, err)
	assert.Equal(t, &a, f.sched(r.ID).BotID, "没给时取主线的 Bot")
	_, err = put("r2", &b)
	requireCode(t, err, CodeInvalidSchedule)
	_, err = put("r2", new(""))
	requireCode(t, err, CodeInvalidSchedule)
	r2, err := put("r2", &a)
	require.NoError(t, err)
	_, err = f.s.Put(f.ctx, r2.ID, Input{Name: "r2", Kind: KindEvery, Every: "2h", Prompt: "p", BotID: &b}, "user")
	requireCode(t, err, CodeInvalidSchedule)

	pm := f.mainThread(primaryBot)
	pr, err := f.s.Put(f.ctx, "", Input{Mode: ModeThread, ThreadID: pm, Name: "r", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: new(primaryBot)}, "agent")
	require.NoError(t, err)
	assert.Nil(t, f.sched(pr.ID).BotID)
}

// 交接带定时的 bot_id（入站 Webhook 的运行跟随所属定时）；主 Bot 为空串。
func TestHandOffBot(t *testing.T) {
	f := newFixture(t)
	got := f.handOffs()
	b := f.bot("bot_a")
	s := f.putNew(Input{Name: "digest", Kind: KindEvery, Every: "1h", Prompt: "p", HandToAssistant: new(true), BotID: &b})
	p := f.putNew(Input{Name: "plain", Kind: KindEvery, Every: "1h", Prompt: "p", HandToAssistant: new(true)})

	f.advanceTick(time.Hour)
	for _, c := range f.th.Creates() {
		tid := *f.runs(c.ScheduleID)[0].ThreadID
		f.state(tid, apigen.ThreadStateWorking)
		f.s.TurnEnded(threads.TurnEvent{ThreadID: tid, Tag: c.Tag, Status: threads.TurnCompleted, Text: "x", HasText: true})
		f.process()
	}
	bots := map[string]string{}
	for _, h := range got() {
		bots[h.SourceID] = h.BotID
	}
	assert.Equal(t, map[string]string{s.ID: b, p.ID: ""}, bots)
}

// 归档只暂停该 Bot 的启用中定时与它主线上的提醒（已暂停的保留原因）；取消归档只恢复 bot_archived 的，从当前时刻重算
// next_run_at；两者都推送失效通知。
func TestBotArchiveSchedules(t *testing.T) {
	f := newFixture(t)
	a := f.bot("bot_a")
	main := f.mainThread(a)
	own := f.putNew(Input{Name: "own", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &a})
	userPaused := f.putNew(Input{Name: "paused", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &a, Enabled: new(false)})
	rem, err := f.s.Put(f.ctx, "", Input{Mode: ModeThread, ThreadID: main, Name: "r", Kind: KindCron, Cron: "30 * * * *", Prompt: "p"}, "agent")
	require.NoError(t, err)
	other := f.putNew(Input{Name: "other", Kind: KindEvery, Every: "1h", Prompt: "p"})
	f.takeChanges()

	f.archiveBot(a)
	require.NoError(t, f.s.BotArchived(f.ctx, a, main))
	for _, id := range []string{own.ID, rem.ID} {
		r := f.sched(id)
		assert.False(t, r.Enabled, id)
		assert.Equal(t, new("bot_archived"), r.PausedReason, id)
		assert.Nil(t, r.NextRunAt, id)
	}
	assert.Equal(t, new(pausedUser), f.sched(userPaused.ID).PausedReason, "主人的暂停保留原因")
	assert.True(t, f.sched(other.ID).Enabled, "别的 Bot 的定时不动")
	assert.ElementsMatch(t, []string{own.ID, rem.ID}, f.takeChanges())
	assert.Contains(t, f.th.published, main, "刷新主线摘要")

	f.clock.Advance(90 * time.Minute)
	f.exec(`UPDATE bots SET archived_at = NULL WHERE id = ?`, a)
	require.NoError(t, f.s.BotUnarchived(f.ctx, a, main))
	now := f.clock.Now()
	nextEvery, _ := NextAfter(KindEvery, "1h", time.UTC, now)
	nextCron, _ := NextAfter(KindCron, "30 * * * *", time.UTC, now)
	for id, want := range map[string]time.Time{own.ID: nextEvery, rem.ID: nextCron} {
		r := f.sched(id)
		assert.True(t, r.Enabled, id)
		assert.Nil(t, r.PausedReason, id)
		require.NotNil(t, r.NextRunAt, id)
		assert.Equal(t, want.UnixMilli(), *r.NextRunAt, id)
	}
	assert.False(t, f.sched(userPaused.ID).Enabled, "只恢复 bot_archived 的")
	assert.ElementsMatch(t, []string{own.ID, rem.ID}, f.takeChanges())

	// 再次取消归档无事可做
	require.NoError(t, f.s.BotUnarchived(f.ctx, a, main))
	assert.Empty(t, f.takeChanges())
}
