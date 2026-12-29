package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestThreadForeignKeysUseIndexes 让 SQLite 实际规划删除 threads，防止新增子表外键又引入整表扫描。
func TestThreadForeignKeysUseIndexes(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())

	direct := map[string]struct{}{}
	tables, err := s.DB.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	require.NoError(t, err)
	var tableNames []string
	for tables.Next() {
		var table string
		require.NoError(t, tables.Scan(&table))
		tableNames = append(tableNames, table)
	}
	require.NoError(t, tables.Close())
	for _, table := range tableNames {
		fks, err := s.DB.QueryContext(ctx, `PRAGMA foreign_key_list("`+strings.ReplaceAll(table, `"`, `""`)+`")`)
		require.NoError(t, err)
		for fks.Next() {
			var id, seq int
			var parent, from, to, onUpdate, onDelete, match sql.NullString
			require.NoError(t, fks.Scan(&id, &seq, &parent, &from, &to, &onUpdate, &onDelete, &match))
			if parent.Valid && parent.String == "threads" {
				direct[table] = struct{}{}
			}
		}
		require.NoError(t, fks.Close())
	}

	plan, err := s.DB.QueryContext(ctx, `EXPLAIN QUERY PLAN DELETE FROM threads WHERE id = 'fk-index-probe'`)
	require.NoError(t, err)
	var scans []string
	for plan.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, plan.Scan(&id, &parent, &notUsed, &detail))
		if strings.HasPrefix(detail, "SCAN ") {
			table := strings.TrimPrefix(detail, "SCAN ")
			if _, ok := direct[table]; ok {
				scans = append(scans, fmt.Sprintf("%s: %s", table, detail))
			}
		}
	}
	require.NoError(t, plan.Close())
	require.Empty(t, scans, "threads 外键检查不得整表扫描；缺索引的子表应在迁移中补齐")
}
