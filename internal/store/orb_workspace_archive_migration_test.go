package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestOrbWorkspaceArchiveMigration 覆盖 0102：Down 删列、Up 加回（带数据往返），已有 orb 默认 0（仍是回收候选）；
// SetOrbHello 按 hello 重写标记，为 1 时不进回收候选、没有回收时刻，再次写 0 即恢复。
func TestOrbWorkspaceArchiveMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	col := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info('orbs') WHERE name = 'workspace_archive_unsupported'`)
	}

	downTo(ctx, t, p, 101)
	assert.Zero(t, col(), "Down 删列")
	exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('prov_1', 'p', 'h', 1)`)
	exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
		VALUES ('orb-old', 'prov_1', 'small', 1, 1, '', 'stopped', 1, 't-old', 1)`)
	exec(`INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES ('orb-old', 1, 'starting', 'ready', '')`)
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, orb_id, last_message_at)
		VALUES ('T-1', 'auto', 'idle', 0, 'd', 1, 1, 'work', 'orb-old', 10)`)

	_, err := p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, col())
	o, err := s.Q.GetOrb(ctx, "orb-old")
	require.NoError(t, err)
	assert.False(t, o.WorkspaceArchiveUnsupported, "已有 orb 默认 0：不知道，照常是候选")
	candidates := func() []db.ListReclaimCandidatesRow {
		t.Helper()
		rows, err := s.Q.ListReclaimCandidates(ctx, 100)
		require.NoError(t, err)
		return rows
	}
	assert.Equal(t, []db.ListReclaimCandidatesRow{{ID: "orb-old", LastActivity: 10}}, candidates())

	// 旧 orbd 的 hello：记下不支持 → 不是候选、没有回收时刻；版本照写
	v := "0.9"
	require.NoError(t, s.Q.SetOrbHello(ctx, db.SetOrbHelloParams{OrbdVersion: &v, AgentVersion: &v, WorkspaceArchiveUnsupported: true, ID: "orb-old"}))
	o, err = s.Q.GetOrb(ctx, "orb-old")
	require.NoError(t, err)
	assert.True(t, o.WorkspaceArchiveUnsupported)
	assert.Equal(t, "0.9", *o.OrbdVersion)
	assert.Empty(t, candidates())
	_, err = s.Q.OrbReclaimAt(ctx, "orb-old")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// 新 orbd 的 hello：标记清除
	require.NoError(t, s.Q.SetOrbHello(ctx, db.SetOrbHelloParams{OrbdVersion: &v, AgentVersion: &v, ID: "orb-old"}))
	assert.Len(t, candidates(), 1)
	last, err := s.Q.OrbReclaimAt(ctx, "orb-old")
	require.NoError(t, err)
	assert.EqualValues(t, 10, last)

	// 带数据再往返一次。
	exec(`UPDATE orbs SET workspace_archive_unsupported = 1 WHERE id = 'orb-old'`)
	downTo(ctx, t, p, 101)
	assert.Zero(t, col())
	_, err = p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, col())
	assert.Len(t, candidates(), 1, "往返后回到默认 0")
}
