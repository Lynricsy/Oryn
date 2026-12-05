package coord

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M46 方案 6：Bot 归档 → 在房间里离席（成员停用、系统行），已在跑的房间回合照常结束、之后不再派发，点名它也不唤醒；
// 取消归档后回来、能再被点名；归档期间被主人移出的不回来。
func TestRoomBotArchiveCascade(t *testing.T) {
	f := newRoomFixture(t, "Alice", "Bob", "Carol")
	archiver := bots.New(bots.Config{Now: f.e.clk.Now, OnArchived: func(id string, archived bool) {
		f.e.c.OnBotArchived(context.Background(), id, archived)
	}}, f.e.st)
	r := f.room("Alice", "Bob", "Carol")
	other := f.room("Alice", "Bob")

	// Alice 在跑一个房间回合时被归档
	f.post(r, "@Alice draft the notes")
	running := f.only("Alice")
	_, err := archiver.Archive(f.e.ctx, f.id("Alice"))
	require.NoError(t, err)
	f.wait()
	for _, room := range []rooms.Room{r, other} {
		m := f.member(room, "Alice")
		require.NotNil(t, m.InactiveReason)
		assert.Equal(t, rooms.InactiveBotArchived, *m.InactiveReason)
		rows := f.rows(room)
		last := rows[len(rows)-1]
		assert.Equal(t, rooms.AuthorSystem, last.AuthorKind)
		assert.Equal(t, "Alice 已离席（Bot 已归档）", last.Text)
	}
	assert.NotNil(t, f.member(r, "Alice").RunningTag, "在跑的回合不被打断")

	// 回合结束：清掉 running_tag，不再派发给它
	f.end(running, threads.TurnCompleted)
	assert.Nil(t, f.member(r, "Alice").RunningTag)
	assert.Empty(t, f.take())

	// 点名它也不唤醒；点名的其他成员照常
	f.post(r, "@Alice @Bob status?")
	f.only("Bob")
	assert.Equal(t, f.member(r, "Alice").DispatchedThrough, f.member(r, "Alice").WokenThrough, "停用的成员不被唤醒")

	// 归档期间主人把它移出 other（other 只剩 Bob，补上 Carol 凑够两人）
	_, err = f.svc.SetMembers(f.e.ctx, other.ID, []string{f.id("Bob"), f.id("Carol")})
	require.NoError(t, err)

	_, err = archiver.Unarchive(f.e.ctx, f.id("Alice"))
	require.NoError(t, err)
	f.wait()
	assert.Nil(t, f.member(r, "Alice").InactiveReason, "取消归档回到房间")
	rows := f.rows(r)
	assert.Equal(t, "Alice 回来了", rows[len(rows)-1].Text)
	m := f.member(other, "Alice")
	require.NotNil(t, m.InactiveReason)
	assert.Equal(t, rooms.InactiveRemoved, *m.InactiveReason, "被移出的不因取消归档回来")

	f.take()
	f.post(r, "@Alice welcome back")
	f.only("Alice")
}
