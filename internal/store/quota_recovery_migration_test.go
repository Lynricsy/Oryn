package store

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQuotaRecoveryMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 209)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO owner (id, display_name, user_handle, created_at, agent_auto_resume)
		VALUES (1, '原主人', x'1234', 42, 0)`)
	require.NoError(t, err)

	const originalOwner = `SELECT count(*) FROM owner WHERE id=1 AND display_name='原主人'
		AND user_handle=x'1234' AND created_at=42 AND agent_auto_resume=0`
	const setting = `SELECT quota_recovery FROM owner WHERE id=1`
	upgrade := func() {
		t.Helper()
		_, err := p.UpTo(ctx, 210)
		require.NoError(t, err)
		require.Equal(t, 1, queryInt(ctx, t, s, originalOwner))
		require.Zero(t, queryInt(ctx, t, s, setting), "升级后默认关闭")
	}
	upgrade()
	_, err = s.DB.ExecContext(ctx, `UPDATE owner SET quota_recovery=1 WHERE id=1`)
	require.NoError(t, err)
	require.Equal(t, 1, queryInt(ctx, t, s, setting))
	_, err = s.DB.ExecContext(ctx, `UPDATE owner SET quota_recovery=2 WHERE id=1`)
	require.ErrorContains(t, err, "CHECK constraint failed")
	_, err = s.DB.ExecContext(ctx, `UPDATE owner SET quota_recovery=NULL WHERE id=1`)
	require.ErrorContains(t, err, "NOT NULL constraint failed")

	downTo(ctx, t, p, 209)
	require.Zero(t, queryInt(ctx, t, s, `SELECT count(*) FROM pragma_table_info('owner') WHERE name='quota_recovery'`))
	require.Equal(t, 1, queryInt(ctx, t, s, originalOwner))
	upgrade()
}
