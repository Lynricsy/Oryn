package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0177 重建 jobs 来放宽 op 的 CHECK：升级与回滚都要保留全部列（含之前的迁移后来加的）、每一列的值和索引。
// 重建时漏掉一列，git 不会提示冲突，任务队列会在运行时才出错。
func TestOrbResizesMigrationKeepsJobs(t *testing.T) {
	ctx := context.Background()
	// 从空库只升到 0176：先升到最新再回滚的话，基准已经经过 0177 的 Down，漏掉的列看不出来
	conn, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "oryn.db")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetMaxOpenConns(1)
	s := &Store{DB: conn}
	p := githubProvider(t, s)
	_, err = p.UpTo(ctx, 176)
	require.NoError(t, err)

	list := func(q string) []string {
		t.Helper()
		rows, err := s.DB.QueryContext(ctx, q)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var v string
			require.NoError(t, rows.Scan(&v))
			out = append(out, v)
		}
		require.NoError(t, rows.Err())
		return out
	}
	columns := func() []string {
		return list(`SELECT name || ' ' || type || ' ' || "notnull" || ' ' || COALESCE(dflt_value, 'NULL') FROM pragma_table_info('jobs') ORDER BY name`)
	}
	indexes := func() []string {
		return list(`SELECT sql FROM sqlite_master WHERE type = 'index' AND tbl_name = 'jobs' AND sql IS NOT NULL ORDER BY name`)
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO providers (id, name, token_hash, created_at) VALUES ('prv-1', 'p', x'01', 1)`)
	require.NoError(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO jobs (id, provider_id, op, created_at) VALUES ('j', 'prv-1', 'spawn', 1)`)
	require.NoError(t, err)
	// 其余每一列填一个各不相同的值：抄错列也看得出来
	for i, c := range list(`SELECT name FROM pragma_table_info('jobs') WHERE name NOT IN ('id', 'provider_id', 'orb_id', 'op', 'state', 'created_at')`) {
		_, err := s.DB.ExecContext(ctx, fmt.Sprintf(`UPDATE jobs SET %s = ?`, c), 100+i)
		require.NoError(t, err)
	}
	row := func() []string {
		var out []string
		for _, c := range list(`SELECT name FROM pragma_table_info('jobs') ORDER BY name`) {
			out = append(out, c+"="+list(fmt.Sprintf(`SELECT COALESCE(CAST(%s AS TEXT), 'NULL') FROM jobs WHERE id = 'j'`, c))[0])
		}
		return out
	}
	cols, idx, vals := columns(), indexes(), row()
	insert := func(id string) error {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO jobs (id, provider_id, op, created_at) VALUES (?, 'prv-1', 'resize', 1)`, id)
		return err
	}
	assert.Error(t, insert("r0"))

	_, err = p.UpTo(ctx, 177)
	require.NoError(t, err)
	assert.Equal(t, cols, columns())
	assert.Equal(t, idx, indexes())
	assert.Equal(t, vals, row())
	require.NoError(t, insert("r1"))

	downTo(ctx, t, p, 176)
	assert.Equal(t, cols, columns())
	assert.Equal(t, idx, indexes())
	assert.Equal(t, vals, row())
	assert.Error(t, insert("r2"))
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM jobs`), "回滚只删掉 resize 任务")
}
