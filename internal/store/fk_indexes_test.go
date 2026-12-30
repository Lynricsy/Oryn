package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func scannedTables(plan *sql.Rows, direct map[string]struct{}) ([]string, error) {
	var scans []string
	for plan.Next() {
		var id, parent, notUsed int
		var detail string
		if err := plan.Scan(&id, &parent, &notUsed, &detail); err != nil {
			return nil, err
		}
		fields := strings.Fields(detail)
		if len(fields) >= 2 && fields[0] == "SCAN" {
			if _, ok := direct[fields[1]]; ok {
				scans = append(scans, fmt.Sprintf("%s: %s", fields[1], detail))
			}
		}
	}
	return scans, plan.Err()
}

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
	scans, err := scannedTables(plan, direct)
	require.NoError(t, err)
	require.NoError(t, plan.Close())
	require.Empty(t, scans, "threads 外键检查不得整表扫描；缺索引的子表应在迁移中补齐")
}

// TestScannedTableParserRejectsIndexedScan 防止 `SCAN table USING COVERING INDEX ...` 被漏报。
func TestScannedTableParserRejectsIndexedScan(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())

	_, err := s.DB.ExecContext(ctx, `CREATE TEMP TABLE fk_scan_probe (value TEXT); CREATE INDEX fk_scan_probe_value ON fk_scan_probe(value)`)
	require.NoError(t, err)
	plan, err := s.DB.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT value FROM fk_scan_probe ORDER BY value`)
	require.NoError(t, err)
	scans, err := scannedTables(plan, map[string]struct{}{"fk_scan_probe": {}})
	require.NoError(t, err)
	require.NoError(t, plan.Close())
	require.NotEmpty(t, scans, "带索引的 SCAN 也必须报告，避免把整表扫描误判为已优化")
	require.Contains(t, scans[0], "USING", "测试必须覆盖 SQLite 的 indexed SCAN 形态")
}
