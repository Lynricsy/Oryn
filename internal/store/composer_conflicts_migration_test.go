package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 0165：重建冲突副本表时已有的副本（含撤回后放回的 recalled-*）一份不少，删线程仍级联；之后同一设备可以有多份。
func TestComposerConflictCopiesMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 164)
	exec := func(q string, args ...any) {
		_, err := s.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES ('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	for _, device := range []string{"phone", "recalled-tcc_1-main"} {
		exec(`INSERT INTO thread_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at) VALUES ('T-a', ?, ?, '旧', '', 2, 3)`, "c-"+device, device)
	}
	exec(`INSERT INTO home_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at) VALUES ('home', 'h1', 'phone', '首页旧', '', 2, 3)`)

	_, err := p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Q.InsertThreadComposerConflict(ctx, db.InsertThreadComposerConflictParams{ThreadID: "T-a", ID: "c2", Device: "phone", Text: "新", CreatedAt: 4}))
	require.NoError(t, s.Q.InsertHomeComposerConflict(ctx, db.InsertHomeComposerConflictParams{ThreadID: "home", ID: "h2", Device: "phone", Text: "首页新", CreatedAt: 4}))
	copies, err := s.Q.ListThreadComposerConflicts(ctx, "T-a")
	require.NoError(t, err)
	assert.Equal(t, []db.ThreadComposerConflict{
		{ThreadID: "T-a", ID: "c-phone", Device: "phone", Text: "旧", BaseRev: 2, CreatedAt: 3},
		{ThreadID: "T-a", ID: "c-recalled-tcc_1-main", Device: "recalled-tcc_1-main", Text: "旧", BaseRev: 2, CreatedAt: 3},
		{ThreadID: "T-a", ID: "c2", Device: "phone", Text: "新", CreatedAt: 4},
	}, copies)
	home, err := s.Q.ListHomeComposerConflicts(ctx, "home")
	require.NoError(t, err)
	require.Len(t, home, 2)
	assert.Equal(t, "首页旧", home[0].Text)

	exec(`DELETE FROM threads WHERE id = 'T-a'`)
	copies, err = s.Q.ListThreadComposerConflicts(ctx, "T-a")
	require.NoError(t, err)
	assert.Empty(t, copies)
}
