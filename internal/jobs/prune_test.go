package jobs

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// C6：过了保留期的终态任务分批回收；恢复与快照回收仍会读的不删。
func TestPruneFinishedJobs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Now()
	f.q.Now = func() time.Time { return now }
	old := now.Add(-DefaultRetention - time.Hour).UnixMilli()
	fresh := now.Add(-time.Hour).UnixMilli()

	orb := func(id, state string) {
		require.NoError(t, f.st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: id, ProviderID: f.prov.ID, Type: "s", State: state, StateChangedAt: 1, TokenHash: id, CreatedAt: 1}))
	}
	orb("orb-idle", "stopped")
	orb("orb-stopping", "stopping")
	job := func(id, orbID, op, params, state string, finished int64) {
		var o any
		if orbID != "" {
			o = orbID
		}
		var fin any
		if finished != 0 {
			fin = finished
		}
		_, err := f.st.DB.ExecContext(ctx, `INSERT INTO jobs (id, provider_id, orb_id, op, params, state, finished_at, output, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1)`, id, f.prov.ID, o, op, params, state, fin, strings.Repeat("x", 1024))
		require.NoError(t, err)
	}
	// 可回收：过了保留期的终态任务（含 orb-less 的 delete_snapshot），超过一批的量
	for i := range pruneBatch + 50 {
		job(fmt.Sprintf("old-%03d", i), "orb-idle", OpSpawn, "{}", StateSucceeded, old)
	}
	job("old-orbless", "", OpDeleteSnapshot, `{"snapshotId":"s0"}`, StateFailed, old)
	// 保留：未过保留期、未终态、项目快照回收引用、过渡状态 orb 的任务、fork 续作等待的快照任务
	job("fresh", "orb-idle", OpSpawn, "{}", StateSucceeded, fresh)
	job("queued", "orb-idle", OpPause, "{}", StateQueued, 0)
	job("gc-ref", "", OpDeleteSnapshot, `{"snapshotId":"s1"}`, StateSucceeded, old)
	job("stopping", "orb-stopping", OpPause, `{"mode":"stop"}`, StateFailed, old)
	job("fork-snap", "orb-idle", OpSnapshot, `{"snapshotId":"oryn-snap-fork"}`, StateSucceeded, old)
	job("done-snap", "orb-idle", OpSnapshot, `{"snapshotId":"oryn-snap-done"}`, StateSucceeded, old)
	_, err := f.st.DB.ExecContext(ctx, `INSERT INTO project_snapshots (id, provider_id, type, state, config_hash, lineage_at, created_at, gc_job_id)
		VALUES ('s1', ?, 's', 'retired', 'h', 1, 1, 'gc-ref')`, f.prov.ID)
	require.NoError(t, err)
	require.NoError(t, f.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: "T1", TitleSource: "auto", State: "provisioning", SessionDir: "d"}))
	_, err = f.st.DB.ExecContext(ctx, `UPDATE threads SET fork_op = ? WHERE id = 'T1'`, []byte(`{"stage":"snapshot","src":"T0","snapshotId":"oryn-snap-fork"}`))
	require.NoError(t, err)

	n, err := f.q.Prune(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, pruneBatch+50+2, n, "分批删完全部可回收的任务")
	var left []string
	rows, err := f.st.DB.QueryContext(ctx, `SELECT id FROM jobs ORDER BY id`)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		left = append(left, id)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"fork-snap", "fresh", "gc-ref", "queued", "stopping"}, left)
}

// planDB 包装连接：记下 QueryRowContext 收到的 SQL 与参数，供测试对真实语句做 EXPLAIN QUERY PLAN。
type planDB struct {
	*sql.DB
	query string
	args  []any
}

func (p *planDB) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	p.query, p.args = q, args
	return p.DB.QueryRowContext(ctx, q, args...)
}

// C6：认领语句的两个同 orb 子查询走 (orb_id, state, created_at, id) 索引，不再随 orb 的终态历史线性扫描。
func TestClaimUsesOrbStateIndex(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pd := &planDB{DB: f.st.DB}
	now := time.Now().UnixMilli()
	_, err := db.New(pd).ClaimNextJobSerial(ctx, db.ClaimNextJobSerialParams{ClaimedAt: &now, LeaseUntil: &now, ProviderID: f.prov.ID})
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.NotEmpty(t, pd.query)
	rows, err := f.st.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+pd.query, pd.args...)
	require.NoError(t, err)
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	joined := strings.Join(plan, "\n")
	assert.Equal(t, 2, strings.Count(joined, "INDEX jobs_orb_state_created (orb_id=? AND state=?"), joined)
	assert.NotContains(t, joined, "jobs_orb_id", joined)
}
