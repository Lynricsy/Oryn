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
