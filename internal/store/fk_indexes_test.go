package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 带 USING COVERING INDEX 的 SCAN 仍然会遍历整个索引。
func scannedTables(t *testing.T, conn *sql.DB, statement string) []string {
	t.Helper()
	plan, err := conn.QueryContext(t.Context(), `EXPLAIN QUERY PLAN `+statement)
	require.NoError(t, err)
	defer plan.Close()
	var scans []string
	for plan.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, plan.Scan(&id, &parent, &notUsed, &detail))
		if strings.HasPrefix(detail, "SCAN ") {
			scans = append(scans, detail)
		}
	}
	require.NoError(t, plan.Err())
	return scans
}

// 只检查产品中会真正删除的父行。新外键默认不能让删除遍历整张子表。
func TestDeleteForeignKeysUseIndexes(t *testing.T) {
	s := openTemp(t, t.TempDir())
	require.Equal(t, 1, queryInt(t.Context(), t, s, `PRAGMA foreign_keys`))
	for _, parent := range []string{"threads", "projects"} {
		t.Run(parent, func(t *testing.T) {
			// 每个例外只允许一次扫描，不能掩盖同表新增的第二条未索引外键。
			allowed := map[string]bool{}
			if parent == "projects" {
				// 同时启用上限 200；连已结束的提醒一起按 3000 条压测，274 次读（模拟慢盘约 55 ms）。
				allowed["schedules"] = true
				allowed["spaces"] = true                // 手动创建的协作空间，不随线程或消息增长；删除前还需列出空间清理密钥引用。
				allowed["access_token_projects"] = true // 手动签发的访问令牌与授权项目的关系，不是逐次访问日志。
				allowed["project_snapshots"] = true     // 按项目、供应端和规格复用；退役且无引用后会回收行。
			}
			for _, scan := range scannedTables(t, s.DB, `DELETE FROM `+parent+` WHERE id = 'fk-index-probe'`) {
				table := strings.Fields(scan)[1]
				if !allowed[table] {
					t.Errorf("删除 %s 时不应整表扫描，请检查子表外键索引：%s", parent, scan)
				}
				delete(allowed, table)
			}
		})
	}

	// Bot 只归档，orb 只标记 deleted。引入物理删除前，须先纳入上面的计划检查并补齐子表索引。
	for _, table := range []string{"bots", "orbs"} {
		require.Empty(t, dumpRows(t, s.DB, `SELECT "table", "from" FROM pragma_foreign_key_list('`+table+`') WHERE on_delete = 'CASCADE'`),
			"不能通过父表级联真删 %s，先检查删除计划和外键索引", table)
	}
}

// 产品的持久化查询由 sqlc 生成。只检查查询输入，不限制迁移回退或测试清理。
func TestNoHardDeleteOfBotsOrOrbs(t *testing.T) {
	files, err := filepath.Glob("queries/*.sql")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	hardDelete := regexp.MustCompile("(?i)\\bDELETE\\s+FROM\\s+(?:main\\.)?[\"`\\[]?(bots|orbs)\\b")
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		if match := hardDelete.Find(data); match != nil {
			t.Errorf("%s：%s 会真删，先把父表纳入删除计划检查并补齐子表索引", file, match)
		}
	}
}

func TestScannedTableParserRejectsIndexedScan(t *testing.T) {
	s := openTemp(t, t.TempDir())
	_, err := s.DB.ExecContext(t.Context(), `CREATE TEMP TABLE fk_scan_probe (value TEXT); CREATE INDEX fk_scan_probe_value ON fk_scan_probe(value)`)
	require.NoError(t, err)
	scans := scannedTables(t, s.DB, `SELECT value FROM fk_scan_probe ORDER BY value`)
	require.Len(t, scans, 1)
	require.Contains(t, scans[0], "USING", "测试必须覆盖 SQLite 的 indexed SCAN 形态")
}
