package storetest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
)

// schema 返回库的全部表、索引、视图、触发器定义与已应用的迁移版本。
func schema(t *testing.T, st *store.Store) (out []string) {
	t.Helper()
	rows, err := st.DB.QueryContext(t.Context(), `SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master
		UNION ALL SELECT 'version ' || version_id || ' ' || is_applied FROM goose_db_version ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

// 复制出来的库与真正跑完迁移的库结构一致，写其中一个不影响之后建的。
func TestOpenGivesIndependentMigratedStores(t *testing.T) {
	ctx := context.Background()
	fresh, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	defer fresh.Close()
	a := Open(t, ctx, t.TempDir())
	defer a.Close()
	require.Equal(t, schema(t, fresh), schema(t, a))

	_, err = a.DB.ExecContext(ctx, `CREATE TABLE only_in_a (x)`)
	require.NoError(t, err)
	b := Open(t, ctx, t.TempDir())
	defer b.Close()
	require.Equal(t, schema(t, fresh), schema(t, b))
}
