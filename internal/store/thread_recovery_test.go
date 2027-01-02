package store

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestThreadRecoveryDueAndMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 208)
	_, err := s.DB.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<4000)
		INSERT INTO threads(id,session_dir,state,state_changed_at,created_at,updated_at)
		SELECT 'T-'||i,'d'||i,'error',i,i,i FROM n`)
	require.NoError(t, err)
	for range 2 {
		_, err = p.UpTo(ctx, 209)
		require.NoError(t, err)
		var n int
		require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM thread_recoveries`).Scan(&n))
		require.Zero(t, n, "不能复活升级前的旧失败")
		_, err = s.DB.ExecContext(ctx, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,phase,reason,provider,model,since,due_at)
			SELECT id,'r'||id,'m.jsonl','a',CASE WHEN created_at=3 THEN 'stopped' ELSE 'waiting' END,'quota','p','m',created_at,
			CASE WHEN created_at=3 THEN NULL WHEN created_at IN (1,2) THEN 100 ELSE 1000 END FROM threads`)
		require.NoError(t, err)
		plan := &planner{DB: s.ReadDB, t: t}
		q := db.New(plan)
		rows, err := q.ListDueThreadRecoveries(ctx, db.ListDueThreadRecoveriesParams{Now: 100, Limit: 1})
		require.NoError(t, err)
		require.Contains(t, plan.plan, "SEARCH thread_recoveries USING COVERING INDEX thread_recoveries_due")
		// 只对到期部分排序，各供应商轮流取一条。排队时核对名额也必须走索引。
		require.Contains(t, plan.plan, "SEARCH running USING")
		require.Contains(t, plan.plan, "thread_recoveries_group")
		t.Log(plan.plan)
		require.Equal(t, []db.ListDueThreadRecoveriesRow{{ThreadID: "T-1", Provider: "p"}}, rows)
		_, err = s.DB.ExecContext(ctx, `DELETE FROM threads WHERE id='T-1'`)
		require.NoError(t, err)
		rows, err = q.ListDueThreadRecoveries(ctx, db.ListDueThreadRecoveriesParams{Now: 999, Limit: 20})
		require.NoError(t, err)
		require.Equal(t, []db.ListDueThreadRecoveriesRow{{ThreadID: "T-2", Provider: "p"}}, rows)
		downTo(ctx, t, p, 208)
		require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM threads`).Scan(&n))
		require.Equal(t, 3999, n)
		_, err = s.DB.ExecContext(ctx, `INSERT INTO threads(id,session_dir,state,state_changed_at,created_at,updated_at) VALUES('T-1','d1','error',1,1,1)`)
		require.NoError(t, err)
	}
}
