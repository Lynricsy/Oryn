package store

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestThreadResultsMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 206)
	now := time.Now().UnixMilli()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO threads (id,title_source,state,state_changed_at,session_dir,unread,created_at,updated_at) VALUES ('recent','auto','idle',?,'d',1,1,1), ('old','auto','idle',1,'d',1,1,1), ('seen','auto','idle',?,'d',0,1,1)`, now, now)
	require.NoError(t, err)
	for range 2 {
		_, err = p.UpTo(ctx, 207)
		require.NoError(t, err)
		var id string
		require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT group_concat(thread_id) FROM thread_results WHERE collect_at IS NOT NULL`).Scan(&id))
		require.Equal(t, "recent", id)
		_, err = s.DB.ExecContext(ctx, `INSERT INTO thread_results(thread_id,outcome,finished_at,from_seq,end_seq,excerpt,changes_state) SELECT id,'completed',1,0,4,'结论','none' FROM threads WHERE id!='recent'`)
		require.NoError(t, err)
		require.NoError(t, s.Q.PruneThreadResults(ctx, now))
		list, err := s.ListThreadResults(ctx)
		require.NoError(t, err)
		require.Len(t, list, 1)
		require.Equal(t, "old", list[0].ThreadID)
		var n int
		require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM thread_results WHERE thread_id='seen'`).Scan(&n))
		require.Zero(t, n)
		downTo(ctx, t, p, 206)
		require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM threads`).Scan(&n))
		require.Equal(t, 3, n)
	}
}
