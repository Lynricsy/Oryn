package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0211 只加三张新表：降级只删它们，别的表一条结构都不变，再升上来照常可用。
func TestProjectRulesMigrationDownUp(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	const mine = `SELECT COUNT(*) FROM sqlite_master WHERE tbl_name LIKE 'project_rule%'`
	schema := func(where string) map[string]string {
		rows, err := s.DB.QueryContext(ctx, `SELECT type || ' ' || name, COALESCE(sql, '') FROM sqlite_master WHERE `+where)
		require.NoError(t, err)
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var k, v string
			require.NoError(t, rows.Scan(&k, &v))
			out[k] = v
		}
		require.NoError(t, rows.Err())
		return out
	}
	others := schema(`tbl_name NOT LIKE 'project_rule%'`)
	ours := schema(`tbl_name LIKE 'project_rule%'`)

	p := githubProvider(t, s)
	_, err = p.DownTo(ctx, 210)
	require.NoError(t, err)
	assert.Zero(t, queryInt(ctx, t, s, mine))
	assert.Equal(t, others, schema(`tbl_name NOT LIKE 'project_rule%'`))
	_, err = p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, ours, schema(`tbl_name LIKE 'project_rule%'`))
}
