package rooms

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// lastRow 返回房间的最新一行。
func (f *svcFixture) lastRow(roomID string) db.RoomMessage {
	f.t.Helper()
	rows := f.rows(roomID)
	require.NotEmpty(f.t, rows)
	return rows[len(rows)-1]
}

// M46 方案 6：Bot 归档 → 它在各房间的活跃成员身份停用、每个房间一条系统行；取消归档只恢复因归档离开的，
// 被主人移出的（removed）不回来。
func TestBotArchivedCascade(t *testing.T) {
	f := newSvcFixture(t)
	a, b, c := f.bot("Ada"), f.bot("Bob"), f.bot("Cy")
	r1 := f.room(a.ID, b.ID, c.ID)
	r2 := f.room(a.ID, b.ID)
	r3 := f.room(b.ID, c.ID)
	f.changed, f.msgs, f.members = nil, nil, nil

	require.NoError(t, f.svc.BotArchived(f.ctx, a.ID))
	for _, r := range []Room{r1, r2} {
		got, err := f.svc.Get(f.ctx, r.ID)
		require.NoError(t, err)
		assert.Equal(t, InactiveBotArchived, memberStates(got)[a.ID], r.ID)
		assert.NotContains(t, got.ActiveMembers(), a.ID)
		line := f.lastRow(r.ID)
		assert.Equal(t, AuthorSystem, line.AuthorKind)
		assert.Equal(t, KindSystem, line.Kind)
		assert.Equal(t, "Ada 已离席（Bot 已归档）", line.Text)
		require.NotNil(t, line.BotID)
		assert.Equal(t, a.ID, *line.BotID)
	}
	assert.Len(t, f.rows(r3.ID), 1, "不相关的房间不写行")
	assert.ElementsMatch(t, []string{r1.ID, r2.ID}, f.changed)
	assert.Len(t, f.msgs, 2)
	require.Len(t, f.members, 2)
	for _, m := range f.members {
		assert.NotContains(t, m, a.ID, "归档的 Bot 不刷新提示词")
	}
	n, err := f.st.Q.WakeRoomMember(f.ctx, db.WakeRoomMemberParams{RoomID: r1.ID, BotID: a.ID, Seq: 99, Depth: 0})
	require.NoError(t, err)
	assert.Zero(t, n, "停用的成员不再被唤醒")

	// 重复归档不再写行
	f.changed, f.msgs, f.members = nil, nil, nil
	require.NoError(t, f.svc.BotArchived(f.ctx, a.ID))
	assert.Empty(t, f.changed)
	assert.Empty(t, f.msgs)

	// 归档期间主人把它移出 r1：取消归档后只回到 r2
	_, err = f.svc.SetMembers(f.ctx, r1.ID, []string{b.ID, c.ID})
	require.NoError(t, err)
	r1Rows := len(f.rows(r1.ID))
	f.changed, f.msgs, f.members = nil, nil, nil
	require.NoError(t, f.svc.BotUnarchived(f.ctx, a.ID))
	got1, err := f.svc.Get(f.ctx, r1.ID)
	require.NoError(t, err)
	assert.Equal(t, InactiveRemoved, memberStates(got1)[a.ID], "被移出的不因取消归档回来")
	assert.Len(t, f.rows(r1.ID), r1Rows)
	got2, err := f.svc.Get(f.ctx, r2.ID)
	require.NoError(t, err)
	assert.Equal(t, "active", memberStates(got2)[a.ID])
	assert.Equal(t, "Ada 回来了", f.lastRow(r2.ID).Text)
	assert.Equal(t, []string{r2.ID}, f.changed)
	require.Len(t, f.members, 1)
	assert.Contains(t, f.members[0], a.ID, "回来的 Bot 刷新提示词")
}
