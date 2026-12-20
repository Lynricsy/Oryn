package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
)

// M48：new_thread 定时建的线程按谓词 hand_to_assistant || (created_by = agent && space_id IS NULL) 记 Bot 来源
// （bot_id NULL = 主 Bot）；主人建的普通定时、Space 协调者建的（带 space_id）不记。
func TestNewThreadOriginBot(t *testing.T) {
	f := newFixture(t)
	b := f.bot("bot_a")
	spc := ids.New("spc")
	f.exec(`INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES (?, 'm48', ?, 1, 1)`, spc, f.thread())
	agent := func(in Input) apigen.Schedule {
		t.Helper()
		in.Mode = ModeNewThread
		s, err := f.s.Put(f.ctx, "", in, "agent")
		require.NoError(t, err)
		return s
	}
	handed := f.putNew(Input{Name: "handed", Kind: KindEvery, Every: "1h", Prompt: "p", HandToAssistant: new(true)})
	handedB := f.putNew(Input{Name: "handed-b", Kind: KindEvery, Every: "1h", Prompt: "p", HandToAssistant: new(true), BotID: &b})
	byBot := agent(Input{Name: "agent-b", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &b})
	byPrimary := agent(Input{Name: "agent-primary", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: new(primaryBot)})
	require.Nil(t, f.sched(byPrimary.ID).BotID, "主 Bot 的定时 bot_id 存 NULL")
	bySpace := agent(Input{Name: "agent-space", Kind: KindEvery, Every: "1h", Prompt: "p", SpaceID: spc})
	plain := f.putNew(Input{Name: "plain", Kind: KindEvery, Every: "1h", Prompt: "p", BotID: &b})

	f.advanceTick(time.Hour)
	got := map[string]string{}
	for _, c := range f.th.Creates() {
		got[c.ScheduleID] = c.OriginBotID
	}
	assert.Equal(t, map[string]string{
		handed.ID:    primaryBot, // 交给助手，归主 Bot
		handedB.ID:   b,          // 交给助手，归专职 Bot
		byBot.ID:     b,          // 专职 Bot 用 set_schedule 建的
		byPrimary.ID: primaryBot, // 主 Bot 自建、未交给助手（bot_id NULL）
		bySpace.ID:   "",         // Space 协调者建的（带 space_id）
		plain.ID:     "",         // 主人建的普通定时
	}, got)
}

// Bot 线程：Bot 建的无项目、无 Space 的 new_thread 定时开出 Bot 线程；showInThreadList、项目、Space、主人建的都照常显示。
// Schedule.botOnly 与运行时的判定一致；agent 改写不带 showInThreadList 时沿用现值。
func TestNewThreadBotOnly(t *testing.T) {
	f := newFixture(t)
	b := f.bot("bot_a")
	prj := f.project("p")
	spc := ids.New("spc")
	f.exec(`INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES (?, 'bo', ?, 1, 1)`, spc, f.thread())
	agent := func(in Input) apigen.Schedule {
		t.Helper()
		in.Mode, in.Kind, in.Every, in.Prompt, in.BotID = ModeNewThread, KindEvery, "1h", "p", &b
		s, err := f.s.Put(f.ctx, "", in, "agent")
		require.NoError(t, err)
		return s
	}
	hidden := agent(Input{Name: "hidden"})
	listed := agent(Input{Name: "listed", ShowInThreadList: new(true)})
	inProject := agent(Input{Name: "project", ProjectID: prj})
	inSpace := agent(Input{Name: "space", SpaceID: spc})
	handed := f.putNew(Input{Name: "handed", Kind: KindEvery, Every: "1h", Prompt: "p", HandToAssistant: new(true)})
	want := map[string]bool{hidden.ID: true, listed.ID: false, inProject.ID: false, inSpace.ID: false, handed.ID: false}
	for _, s := range []apigen.Schedule{hidden, listed, inProject, inSpace, handed} {
		assert.Equal(t, want[s.ID], s.BotOnly != nil && *s.BotOnly, "Schedule.botOnly: %s", s.Name)
	}
	// agent 改写不带 showInThreadList：沿用
	again, err := f.s.Put(f.ctx, listed.ID, Input{Name: "listed", Mode: ModeNewThread, Kind: KindEvery, Every: "2h", Prompt: "p"}, "agent")
	require.NoError(t, err)
	assert.Nil(t, again.BotOnly, "沿用 showInThreadList")

	f.advanceTick(2 * time.Hour)
	got := map[string]bool{}
	for _, c := range f.th.Creates() {
		got[c.ScheduleID] = c.BotOnly
	}
	assert.Equal(t, want, got)

	_, err = f.s.Put(f.ctx, "", Input{Name: "r", Kind: KindEvery, Every: "1h", Prompt: "p", ThreadID: f.thread(), ShowInThreadList: new(true)}, "agent")
	assert.Error(t, err, "thread 模式不接受 showInThreadList")
}

// 删除 Space 后，原协调者建的无项目定时（created_by = agent，space_id 被清空）开出的线程仍进线程侧栏，不变成 Bot 线程。
func TestNewThreadBotOnlyAfterSpaceDeleted(t *testing.T) {
	f := newFixture(t)
	spc := ids.New("spc")
	f.exec(`INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES (?, 'gone', ?, 1, 1)`, spc, f.thread())
	sc, err := f.s.Put(f.ctx, "", Input{Name: "coord", Mode: ModeNewThread, Kind: KindEvery, Every: "1h", Prompt: "p", SpaceID: spc}, "agent")
	require.NoError(t, err)
	require.NoError(t, f.st.Q.ClearSpaceSchedules(f.ctx, &spc))
	require.Nil(t, f.sched(sc.ID).SpaceID)
	assert.False(t, botOnlyRuns(f.sched(sc.ID)), "Schedule.botOnly")

	f.advanceTick(time.Hour)
	creates := f.th.Creates()
	require.Len(t, creates, 1)
	assert.False(t, creates[0].BotOnly, "运行开出的线程照常显示")
}
