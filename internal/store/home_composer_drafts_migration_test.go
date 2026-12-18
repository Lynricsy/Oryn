package store

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 首页草稿独立于线程，升级保留已有草稿，删除线程只级联清理该线程的草稿和冲突副本。
func TestHomeComposerDraftsMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 138)
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'
		AND name IN ('home_composer_drafts', 'home_composer_conflicts')`))

	_, err := s.DB.ExecContext(ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES ('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	require.NoError(t, err)
	require.NoError(t, s.Q.UpsertThreadComposerDraft(ctx, db.UpsertThreadComposerDraftParams{ThreadID: "T-a", Rev: 3, Text: "旧草稿"}))
	require.NoError(t, s.Q.UpsertThreadComposerConflict(ctx, db.UpsertThreadComposerConflictParams{ThreadID: "T-a", ID: "c1", Device: "phone", Text: "旧副本"}))
	_, err = p.Up(ctx)
	require.NoError(t, err)

	draft := db.UpsertHomeComposerDraftParams{ThreadID: "home", Rev: 1, Text: "首页", State: `{ "tokens": [] }`}
	require.NoError(t, s.Q.UpsertHomeComposerDraft(ctx, draft))
	conflict := db.UpsertHomeComposerConflictParams{ThreadID: "home", ID: "c1", Device: "phone", Text: "第一份"}
	require.NoError(t, s.Q.UpsertHomeComposerConflict(ctx, conflict))
	conflict.ID, conflict.Text = "c2", "最新副本"
	require.NoError(t, s.Q.UpsertHomeComposerConflict(ctx, conflict))

	thread, err := s.Q.GetThreadComposerDraft(ctx, "T-a")
	require.NoError(t, err)
	assert.Equal(t, "旧草稿", thread.Text)
	copies, err := s.Q.ListThreadComposerConflicts(ctx, "T-a")
	require.NoError(t, err)
	require.Len(t, copies, 1)
	assert.Equal(t, "旧副本", copies[0].Text)
	_, err = s.DB.ExecContext(ctx, `DELETE FROM threads WHERE id = 'T-a'`)
	require.NoError(t, err)
	_, err = s.Q.GetThreadComposerDraft(ctx, "T-a")
	require.ErrorIs(t, err, sql.ErrNoRows)
	copies, err = s.Q.ListThreadComposerConflicts(ctx, "T-a")
	require.NoError(t, err)
	assert.Empty(t, copies)

	home, err := s.Q.GetHomeComposerDraft(ctx, "home")
	require.NoError(t, err)
	assert.Equal(t, db.HomeComposerDraft(draft), home)
	homeCopies, err := s.Q.ListHomeComposerConflicts(ctx, "home")
	require.NoError(t, err)
	assert.Equal(t, []db.HomeComposerConflict{db.HomeComposerConflict(conflict)}, homeCopies)
}
