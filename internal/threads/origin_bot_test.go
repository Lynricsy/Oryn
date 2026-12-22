package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// m48Bot 建一个专职 Bot（主 Bot bot_primary 由迁移建好）。
func (f *fixture) m48Bot(id string) {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.InsertBot(f.ctx, db.InsertBotParams{
		ID: id, SpeechSince: 1, CreatedAt: 1, UpdatedAt: 1, CreatedBy: "owner", ComputerBinding: "shared", ShortID: id,
	}))
}

// m48SetOrigin 直接改写线程的 origin_bot_id（"" = NULL）。
func (f *fixture) m48SetOrigin(id, bot string) {
	f.t.Helper()
	var v any
	if bot != "" {
		v = bot
	}
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET origin_bot_id = ? WHERE id = ?`, v, id)
	require.NoError(f.t, err)
}

func (f *fixture) m48Origin(id string) *string {
	f.t.Helper()
	row, err := f.st.Q.GetThread(f.ctx, id)
	require.NoError(f.t, err)
	return row.OriginBotID
}

// M48：Create 把 CreateParams.OriginBotID 写进 origin_bot_id 并在 Thread.originBotId 返回；空串不写（NULL = 没有 Bot 来源）。
func TestCreateOriginBot(t *testing.T) {
	f := newFixture(t, Config{})
	f.m48Bot("bot_b")
	for _, tc := range []struct{ origin string }{{"bot_primary"}, {"bot_b"}, {""}} {
		th, err := f.s.Create(f.ctx, CreateParams{Prompt: "go", OriginBotID: tc.origin})
		require.NoError(t, err)
		if tc.origin == "" {
			assert.Nil(t, th.OriginBotID)
			assert.Nil(t, f.m48Origin(th.ID))
			continue
		}
		require.NotNil(t, th.OriginBotID, tc.origin)
		assert.Equal(t, tc.origin, *th.OriginBotID)
		require.NotNil(t, f.m48Origin(th.ID))
		assert.Equal(t, tc.origin, *f.m48Origin(th.ID))
	}
	_, err := f.s.Create(f.ctx, CreateParams{Prompt: "go", OriginBotID: "bot_none"})
	assert.Error(t, err, "origin_bot_id 引用 bots")
}

// Bot 线程只能是有 Bot 来源、无项目、无 Space 的线程；满足时写 bot_only 并在 Thread.botOnly 返回。
func TestCreateBotOnly(t *testing.T) {
	f := newFixture(t, Config{})
	prj := f.project("p")
	for name, p := range map[string]CreateParams{
		"没有 Bot 来源": {Prompt: "go", BotOnly: true},
		"在项目里":      {Prompt: "go", BotOnly: true, OriginBotID: "bot_primary", ProjectID: prj},
	} {
		_, err := f.s.Create(f.ctx, p)
		assert.Error(t, err, name)
	}
	th, err := f.s.Create(f.ctx, CreateParams{Prompt: "go", BotOnly: true, OriginBotID: "bot_primary"})
	require.NoError(t, err)
	require.NotNil(t, th.BotOnly)
	assert.True(t, *th.BotOnly)
	row, err := f.st.Q.GetThread(f.ctx, th.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, row.BotOnly)
}

// M48：fork 继承源线程的 Bot 来源；源线程没有时子线程也没有。
func TestForkInheritsOriginBot(t *testing.T) {
	f := newFixture(t, Config{})
	f.m48Bot("bot_b")
	orb := f.orb("ready")
	for _, origin := range []string{"bot_b", ""} {
		src := f.thread(orb, StateIdle)
		f.m48SetOrigin(src.id, origin)
		leaf := "e1"
		src.mu.Lock()
		src.leaf = &leaf
		src.mu.Unlock()
		attach(src, fakeAgent(8), apigen.AgentStatusReady)
		if origin != "" {
			_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET bot_only = 1, muted = 1 WHERE id = ?`, src.id)
			require.NoError(t, err)
		}
		child, err := f.s.Fork(f.ctx, src.id, nil, "copy")
		require.NoError(t, err)
		if origin == "" {
			assert.Nil(t, f.m48Origin(child.ID))
			assert.Nil(t, child.OriginBotID)
			assert.Nil(t, child.BotOnly)
			continue
		}
		assert.Nil(t, child.Muted, "静音不随 fork 继承")
		require.NotNil(t, child.BotOnly, "Bot 线程的 fork 仍是 Bot 线程")
		assert.True(t, *child.BotOnly)
		require.NotNil(t, f.m48Origin(child.ID))
		assert.Equal(t, origin, *f.m48Origin(child.ID))
		require.NotNil(t, child.OriginBotID)
		assert.Equal(t, origin, *child.OriginBotID)
	}
}

// M48：ListFilter.OriginBot 只留 origin_bot_id 等于它的线程，与其它过滤叠加；Thread.originBotId 随列表返回。
func TestListOriginBotFilter(t *testing.T) {
	f := newFixture(t, Config{})
	f.m48Bot("bot_b")
	orb := f.orb("ready")
	a := f.thread(orb, StateIdle)
	b := f.thread(orb, StateIdle)
	p := f.thread(orb, StateIdle)
	none := f.thread(orb, StateIdle)
	f.m48SetOrigin(a.id, "bot_b")
	f.m48SetOrigin(b.id, "bot_b")
	f.m48SetOrigin(p.id, "bot_primary")
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET state = 'error' WHERE id = ?`, b.id)
	require.NoError(t, err)

	idsOf := func(list []apigen.Thread) []string {
		var out []string
		for _, t := range list {
			out = append(out, t.ID)
		}
		return out
	}
	list, err := f.s.List(f.ctx, ListFilter{OriginBot: "bot_b"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{a.id, b.id}, idsOf(list))
	for _, th := range list {
		require.NotNil(t, th.OriginBotID)
		assert.Equal(t, "bot_b", *th.OriginBotID)
	}
	list, err = f.s.List(f.ctx, ListFilter{OriginBot: "bot_b", State: "error"})
	require.NoError(t, err)
	assert.Equal(t, []string{b.id}, idsOf(list))
	list, err = f.s.List(f.ctx, ListFilter{OriginBot: "bot_primary"})
	require.NoError(t, err)
	assert.Equal(t, []string{p.id}, idsOf(list))
	list, err = f.s.List(f.ctx, ListFilter{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{a.id, b.id, p.id, none.id}, idsOf(list), "不过滤时全部返回")
	for _, th := range list {
		if th.ID == none.id {
			assert.Nil(t, th.OriginBotID, "没有 Bot 来源时省略")
		}
	}
}
