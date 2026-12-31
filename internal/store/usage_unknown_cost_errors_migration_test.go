package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// v0.4.0 的失败没有 tokensMissing，升级不应把它们推断为可能收费。
func TestUsageUnknownCostErrorsUpgrade(t *testing.T) {
	ctx := t.Context()
	conn, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), FileName)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	p := githubProvider(t, &Store{DB: conn})
	_, err = p.UpTo(ctx, 180)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `INSERT INTO usage_records (entry_seq, ts, purpose, stop_reason, input_tokens, cost_usd) VALUES
		(1, 1, 'image-gen', 'error', 0, 0), (2, 2, 'image-gen', 'stop', 42, 0.25)`)
	require.NoError(t, err)
	const totals = `SELECT requests, request_errors, input_tokens, cost_usd FROM usage_q`
	require.Equal(t, []string{"2|1|42|0.25"}, dumpRows(t, conn, totals))

	_, err = p.UpTo(ctx, 201)
	require.NoError(t, err)
	q := db.New(conn)
	check := func(requests, errors, unknown int64) {
		t.Helper()
		raw, err := q.StatsUsageAgg(ctx, db.StatsUsageAggParams{ToTs: 900000})
		require.NoError(t, err)
		agg, err := q.StatsUsageAggQ(ctx, db.StatsUsageAggQParams{ToQ: 1})
		require.NoError(t, err)
		require.Len(t, raw, 1)
		require.Len(t, agg, 1)
		assert.Equal(t, db.StatsUsageAggRow{Requests: requests, RequestErrors: errors, UnknownCostErrors: unknown, InputTokens: 42, CostUsd: 0.25}, raw[0])
		assert.Equal(t, raw[0], db.StatsUsageAggRow(agg[0]))
	}
	check(2, 1, 0)
	_, err = q.InsertUsageRecord(ctx, db.InsertUsageRecordParams{EntrySeq: 3, Ts: 3, Purpose: "image-gen", StopReason: "error", UnknownCostError: true})
	require.NoError(t, err)
	check(3, 2, 1)
	downTo(ctx, t, p, 200)
	assert.Equal(t, []string{"3|2|42|0.25"}, dumpRows(t, conn, totals))
	assert.Empty(t, dumpRows(t, conn, `PRAGMA foreign_key_check`))
	assert.Equal(t, "ok", scalarString(t, conn, `PRAGMA integrity_check`))
}
