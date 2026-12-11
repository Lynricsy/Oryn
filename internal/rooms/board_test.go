package rooms

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主人与 Bot 改写白板：版本递增、写系统行、通知；相同正文是空操作；看到的版本过时即冲突、不写入；超长与归档被拒。
func TestBoardSetAndConflict(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Alice"), f.bot("Bob")
	r := f.room(a.ID, b.ID)

	cur, err := f.svc.Board(f.ctx, r.ShortID)
	require.NoError(t, err)
	assert.Zero(t, cur.Version)
	assert.Empty(t, cur.Text)

	f.changed, f.msgs = nil, nil
	v1, changed, err := f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: "  ## 结论\n- 周五发版  ", BaseVersion: 0})
	require.NoError(t, err)
	assert.True(t, changed)
	assert.EqualValues(t, 1, v1.Version)
	assert.Equal(t, "## 结论\n- 周五发版", v1.Text, "去首尾空白")
	assert.Equal(t, BoardByOwner, v1.AuthorKind)
	rows := f.rows(r.ID)
	last := rows[len(rows)-1]
	assert.Equal(t, AuthorSystem, last.AuthorKind)
	assert.Equal(t, "主人更新了白板（v1）", last.Text)
	assert.Equal(t, []string{r.ID}, f.changed)
	assert.Equal(t, []int64{last.Seq}, f.msgs)
	got, err := f.svc.Get(f.ctx, r.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, got.BoardVersion)

	// 相同正文：不产生新版本，看到的版本过时也不冲突（同一次调用的重放）
	f.changed, f.msgs = nil, nil
	same, changed, err := f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: "## 结论\n- 周五发版", BaseVersion: 0})
	require.NoError(t, err)
	assert.False(t, changed)
	assert.EqualValues(t, 1, same.Version)
	assert.Empty(t, f.changed)
	assert.Len(t, f.rows(r.ID), len(rows))

	// 看到的版本过时：冲突，带当前版本
	_, _, err = f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: "别的", BaseVersion: 0})
	require.ErrorIs(t, err, ErrBoardConflict)
	ce, ok := errors.AsType[*BoardConflictError](err)
	require.True(t, ok)
	assert.EqualValues(t, 1, ce.Current)

	// Bot 写：系统行带 Bot 与名字，它看过的版本随之推进；清空也是一版
	v2, _, err := f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: "", BaseVersion: 1, BotID: &b.ID, TurnKey: new("rm_t")})
	require.NoError(t, err)
	assert.EqualValues(t, 2, v2.Version)
	assert.Equal(t, BoardByBot, v2.AuthorKind)
	rows = f.rows(r.ID)
	last = rows[len(rows)-1]
	assert.Equal(t, "Bob清空了白板（v2）", last.Text)
	assert.Equal(t, b.ID, *last.BotID)
	m, err := f.st.Q.GetRoomMember(f.ctx, db.GetRoomMemberParams{RoomID: r.ID, BotID: b.ID})
	require.NoError(t, err)
	assert.EqualValues(t, 2, m.BoardShown)

	_, _, err = f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: strings.Repeat("字", MaxBoardChars+1), BaseVersion: 2})
	require.ErrorIs(t, err, ErrInvalid)
	_, _, err = f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: strings.Repeat("字", MaxBoardChars), BaseVersion: 2})
	require.NoError(t, err, "恰好 4000 字可以")

	_, err = f.svc.Archive(f.ctx, r.ID)
	require.NoError(t, err)
	_, _, err = f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: "x", BaseVersion: 3})
	require.ErrorIs(t, err, ErrArchived)
	cur, err = f.svc.Board(f.ctx, r.ID)
	require.NoError(t, err, "归档的房间也能读")
	assert.EqualValues(t, 3, cur.Version)
}

// 只留最近 20 版（当前版本总在其中）；恢复旧版本成为新的一版并记下来源；已不保留的版本不能恢复。
func TestBoardVersionsAndRestore(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Alice"), f.bot("Bob")
	r := f.room(a.ID, b.ID)
	for i := range BoardKeep + 3 {
		_, _, err := f.svc.SetBoard(f.ctx, SetBoardParams{RoomID: r.ID, Text: "v" + string(rune('A'+i)), BaseVersion: int64(i)})
		require.NoError(t, err)
	}
	list, err := f.svc.BoardVersions(f.ctx, r.ID)
	require.NoError(t, err)
	require.Len(t, list, BoardKeep)
	assert.EqualValues(t, BoardKeep+3, list[0].Version, "从新到旧")
	assert.EqualValues(t, 4, list[len(list)-1].Version)

	_, _, err = f.svc.RestoreBoard(f.ctx, r.ID, 3, BoardKeep+3)
	require.ErrorIs(t, err, ErrBoardVersionNotFound)

	got, changed, err := f.svc.RestoreBoard(f.ctx, r.ID, 4, BoardKeep+3)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.EqualValues(t, BoardKeep+4, got.Version)
	assert.Equal(t, "vD", got.Text)
	require.NotNil(t, got.RestoredFrom)
	assert.EqualValues(t, 4, *got.RestoredFrom)
	rows := f.rows(r.ID)
	assert.Equal(t, "主人把白板恢复为 v4 的内容（v24）", rows[len(rows)-1].Text)

	_, _, err = f.svc.RestoreBoard(f.ctx, r.ID, 5, BoardKeep+3)
	require.ErrorIs(t, err, ErrBoardConflict, "恢复同样带看到的版本")
}
