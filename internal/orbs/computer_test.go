package orbs

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M19 4.3：全库至多一台未删除的助手的电脑（插入事务内复核）；它不属于项目、不来自快照或预热池；View 带 computer；
// 旧的进入删除之后可以再建。
func TestCreateComputerOnlyOne(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, func(c *Config) { c.Defaults.Type = "small" })

	orb, err := b.svc.Create(ctx, CreateParams{Computer: true})
	require.NoError(t, err)
	assert.EqualValues(t, 1, orb.Computer)
	assert.Nil(t, orb.ProjectID)
	assert.Nil(t, orb.PoolState)
	v, err := View(ctx, b.st.Q, orb)
	require.NoError(t, err)
	require.NotNil(t, v.Computer)
	assert.True(t, *v.Computer)

	_, err = b.svc.Create(ctx, CreateParams{Computer: true})
	require.ErrorIs(t, err, ErrInvalidState, "第二台被拒")
	for _, p := range []CreateParams{
		{Computer: true, ProjectID: "prj_x"},
		{Computer: true, SnapshotID: "snap_x"},
	} {
		_, err = b.svc.Create(ctx, p)
		require.ErrorIs(t, err, ErrInvalidState, "%+v", p)
	}
	plain, err := b.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	assert.EqualValues(t, 0, plain.Computer, "普通 orb 不是电脑")
	_, ok := b.svc.ClaimPool(ctx, CreateParams{Computer: true})
	assert.False(t, ok, "电脑不走预热池")

	require.NoError(t, b.st.Q.SetOrbState(ctx, db.SetOrbStateParams{State: StateDeleting, StateChangedAt: 2, ID: orb.ID}))
	again, err := b.svc.Create(ctx, CreateParams{Computer: true})
	require.NoError(t, err, "旧的进入删除之后可以再建")
	assert.EqualValues(t, 1, again.Computer)
}

// M44 方案 7：共享电脑至多一台，每个 Bot 至多一台独立电脑，不同 Bot 各一台互不占名额；ComputerOf 各取各的；
// 删除中的旧电脑不占名额；独立电脑同样不属于项目。
func TestCreateComputerPerBot(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, func(c *Config) { c.Defaults.Type = "small" })
	for _, id := range []string{"bot_b", "bot_c"} {
		require.NoError(t, b.st.Q.InsertBot(ctx, db.InsertBotParams{
			ID: id, SpeechSince: 1, CreatedAt: 10, UpdatedAt: 10, CreatedBy: "owner", ComputerBinding: "shared", ShortID: id,
		}))
	}

	_, err := b.svc.ComputerOf(ctx, "")
	require.ErrorIs(t, err, sql.ErrNoRows, "还没有共享电脑")
	_, err = b.svc.ComputerOf(ctx, "bot_b")
	require.ErrorIs(t, err, sql.ErrNoRows, "还没有独立电脑")

	shared, err := b.svc.Create(ctx, CreateParams{Computer: true})
	require.NoError(t, err)
	assert.Nil(t, shared.ComputerBotID, "共享电脑不属于 Bot")
	_, err = b.svc.Create(ctx, CreateParams{Computer: true})
	require.ErrorIs(t, err, ErrInvalidState, "共享电脑第二台被拒")

	ob, err := b.svc.CreateComputerForBot(ctx, "bot_b", CreateParams{})
	require.NoError(t, err, "有共享电脑时 Bot 仍可有独立电脑")
	assert.EqualValues(t, 1, ob.Computer)
	require.NotNil(t, ob.ComputerBotID)
	assert.Equal(t, "bot_b", *ob.ComputerBotID)
	_, err = b.svc.CreateComputerForBot(ctx, "bot_b", CreateParams{})
	require.ErrorIs(t, err, ErrInvalidState, "同一 Bot 第二台被拒")
	oc, err := b.svc.CreateComputerForBot(ctx, "bot_c", CreateParams{})
	require.NoError(t, err, "不同 Bot 各一台")
	_, err = b.svc.CreateComputerForBot(ctx, "bot_primary", CreateParams{ProjectID: "prj_x"})
	require.ErrorIs(t, err, ErrInvalidState, "独立电脑不属于项目")

	for bot, want := range map[string]string{"": shared.ID, "bot_b": ob.ID, "bot_c": oc.ID} {
		got, err := b.svc.ComputerOf(ctx, bot)
		require.NoError(t, err, bot)
		assert.Equal(t, want, got.ID, "ComputerOf(%q)", bot)
	}
	_, err = b.svc.ComputerOf(ctx, "bot_primary")
	require.ErrorIs(t, err, sql.ErrNoRows, "主 Bot 没有独立电脑")

	// 删除中的旧电脑不占名额：只放开它自己那一格（created_at 调早，免得与新建的同一毫秒）
	require.NoError(t, b.st.Q.SetOrbState(ctx, db.SetOrbStateParams{State: StateDeleting, StateChangedAt: 2, ID: ob.ID}))
	_, err = b.st.DB.ExecContext(ctx, `UPDATE orbs SET created_at = 1 WHERE id = ?`, ob.ID)
	require.NoError(t, err)
	_, err = b.svc.Create(ctx, CreateParams{Computer: true})
	require.ErrorIs(t, err, ErrInvalidState, "共享电脑仍占着")
	again, err := b.svc.CreateComputerForBot(ctx, "bot_b", CreateParams{})
	require.NoError(t, err, "旧的进入删除之后可以再建")
	got, err := b.svc.ComputerOf(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, again.ID, got.ID, "取到新的那台")
}
