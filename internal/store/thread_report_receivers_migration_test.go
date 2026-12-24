package store

import (
	"context"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 升级前写下的回报登记连同投递状态原样保留；之后每个接收方各一份，线程或接收方删除时只带走自己的。回滚时留最近的一份。
func TestThreadReportReceiversMigration(t *testing.T) {
	const version = 178
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	_, err = p.DownTo(ctx, version-1)
	require.NoError(t, err)
	exec := func(q string) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind) VALUES
		('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'space'), ('T-b', 'auto', 'idle', 0, 'd', 1, 1, 'space'),
		('T-1', 'auto', 'idle', 0, 'd', 1, 1, 'work'), ('T-2', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	exec(`INSERT INTO thread_reports (thread_id, report_to, requested_at, gen, attempts, next_at, sent_at) VALUES
		('T-1', 'T-a', 10, 'rep_1', 3, 99, NULL), ('T-2', 'T-b', 20, 'rep_2', 0, NULL, 88)`)

	_, err = p.UpTo(ctx, version)
	require.NoError(t, err)
	rows, err := s.Q.ListThreadReports(ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, []db.ThreadReport{{ThreadID: "T-1", ReportTo: "T-a", RequestedAt: 10, Gen: "rep_1", Attempts: 3, NextAt: new(int64(99)), Phase: "report"}}, rows)
	rows, err = s.Q.ListThreadReports(ctx, "T-2")
	require.NoError(t, err)
	assert.Equal(t, []db.ThreadReport{{ThreadID: "T-2", ReportTo: "T-b", RequestedAt: 20, Gen: "rep_2", SentAt: new(int64(88)), Phase: "report", ReportedAt: new(int64(88))}}, rows)

	sends, err := s.Q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: "T-b", Key: "rep_2", Rev: -1})
	require.NoError(t, err)
	require.Len(t, sends, 1, "投出过、没有结果的：记成不确定，不会重投")
	assert.Equal(t, int64(1), sends[0].Unsure)
	assert.Equal(t, "returned", sends[0].State)

	require.NoError(t, s.Q.UpsertThreadReport(ctx, db.UpsertThreadReportParams{ThreadID: "T-1", ReportTo: "T-b", RequestedAt: 30, Gen: "rep_3"}))
	require.NoError(t, s.Q.UpsertThreadReport(ctx, db.UpsertThreadReportParams{ThreadID: "T-2", ReportTo: "T-a", RequestedAt: 5, Gen: "rep_4"}))
	rows, err = s.Q.ListThreadReports(ctx, "T-1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "rep_1", rows[0].Gen, "别的接收方登记不动它")

	_, err = p.DownTo(ctx, version-1)
	require.NoError(t, err)
	var gens string
	require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT group_concat(gen, ',') FROM (SELECT gen FROM thread_reports ORDER BY thread_id)`).Scan(&gens))
	assert.Equal(t, "rep_3,rep_2", gens, "每条线程留最近的一份")

	_, err = p.UpTo(ctx, version)
	require.NoError(t, err)
	exec(`DELETE FROM threads WHERE id = 'T-a'`)
	exec(`DELETE FROM threads WHERE id = 'T-1'`)
	var n int
	require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_reports`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&n))
	assert.Zero(t, n)
}
