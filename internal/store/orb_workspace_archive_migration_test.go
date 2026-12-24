package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestOrbWorkspaceArchiveMigration 覆盖 0102：Down 删列、Up 加回（带数据往返）。标记已不再使用：旧版控制面给旧 orbd 的 orb
// 记下的「不支持」不能让它们永远不被回收（现在由控制面送入的 orbd 代为保存）。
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
	candidates := func() []db.ListReclaimCandidatesRow {
		t.Helper()
		rows, err := s.Q.ListReclaimCandidates(ctx, db.ListReclaimCandidatesParams{Before: 100})
		require.NoError(t, err)
		return rows
	}
	assert.Equal(t, []db.ListReclaimCandidatesRow{{ID: "orb-old", LastActivity: 10}}, candidates())

	exec(`UPDATE orbs SET workspace_archive_unsupported = 1 WHERE id = 'orb-old'`)
	assert.Len(t, candidates(), 1, "旧版控制面记下的标记不再把它挡在外面")
	last, err := s.Q.OrbReclaimAt(ctx, "orb-old")
	require.NoError(t, err)
	assert.EqualValues(t, 10, last)

	// 带数据再往返一次。
	downTo(ctx, t, p, 101)
	assert.Zero(t, col())
	_, err = p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, col())
	assert.Len(t, candidates(), 1)
}
