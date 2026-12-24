package store

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0176：记下插话的撤回结果，并重建两张记录表，行、外键与索引原样；中途失败整体回滚。之后删对话时记录都先留下。
func TestLibraryMarksMigration(t *testing.T) {
	for _, from := range []int64{147, 171, 174, 175} { // 线上 v0.3.3、#401、#405 与写这个迁移时的 main
		t.Run(fmt.Sprint(from), func(t *testing.T) {
			ctx := t.Context()
			s := openTemp(t, t.TempDir())
			p := githubProvider(t, s)
			downTo(ctx, t, p, from)
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := s.DB.ExecContext(ctx, q, args...)
				require.NoError(t, err)
			}
			dump := func(table, order string) (out []string) {
				t.Helper()
				rows, err := s.DB.QueryContext(ctx, "SELECT * FROM "+table+" ORDER BY "+order)
				require.NoError(t, err)
				defer rows.Close()
				cols, err := rows.Columns()
				require.NoError(t, err)
				for rows.Next() {
					vals := make([]any, len(cols))
					for i := range vals {
						vals[i] = new(any)
					}
					require.NoError(t, rows.Scan(vals...))
					var row []string
					for i, v := range vals {
						row = append(row, fmt.Sprintf("%s=%v", cols[i], *v.(*any)))
					}
					out = append(out, strings.Join(row, " "))
				}
				require.NoError(t, rows.Err())
				return out
			}
			schema := func() []string {
				t.Helper()
				return dump("(SELECT type, name FROM sqlite_master WHERE (tbl_name IN ('withheld_attachments', 'attachment_lineage') OR type = 'trigger') AND tbl_name NOT LIKE 'config_cop%')", "1, 2")
			}
			for _, id := range []string{"T-lib", "T-work"} {
				exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind) VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, 'work')`, id)
			}
			exec(`INSERT INTO assistant_files (id, name, mime, size, sha256, scope, thread_id, source, bound, created_at) VALUES ('afl_1', 'c', 'image/png', 1, 'x', 'conversation', 'T-lib', 'upload', 1, 1)`)
			exec(`INSERT INTO attachments (id, thread_id, name, mime, size, sha256, created_at) VALUES ('att_1', 'T-work', 'n', 'image/png', 1, 'x', 1)`)
			exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('p', 'p', 'h', 1)`)
			exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at) VALUES ('orb-1', 'p', 'small', 1, 1, 'i', 'frozen', 1, 'h', 1)`)
			exec(`UPDATE threads SET orb_id = 'orb-1' WHERE id = 'T-work'`)
			mark := func(scope string, thread any, ref string) {
				exec(`INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at, withdrawn, legacy) VALUES (?, ?, ?, 'm', 0, 5, 6, 7, 0, 1)`, scope, thread, ref)
				exec(`INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at, withdrawn, legacy) VALUES (?, ?, ?, 'old', 1, 4, 5, 6, 1, 0)`, scope, thread, ref)
				exec(`INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at, uploaded) VALUES (?, ?, 'k', ?, 'same', 'a.png', 3, 1)`, scope, thread, ref)
				exec(`INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at, uploaded) VALUES (?, ?, 'k2', 'k', 'plain', 'b.png', 4, NULL)`, scope, thread)
			}
			fill := func() {
				mark("T-lib", "T-lib", "afl_1")
				mark("T-work", "T-work", "att_1")
				mark("home", nil, "afl_home")
			}
			if from >= 160 {
				fill()
				marks, lineage, files := dump("withheld_attachments", "scope, ref, mark"), dump("attachment_lineage", "scope, child"), schema()
				// 第一张表重建完、第二张建不出来：整个迁移不生效
				exec(`CREATE TABLE attachment_lineage_new (x)`)
				_, err := p.Up(ctx)
				require.Error(t, err)
				_, err = s.DB.ExecContext(ctx, `SELECT outcome FROM subagent_steers`)
				require.Error(t, err, "加的列也一起回滚")
				assert.Equal(t, marks, dump("withheld_attachments", "scope, ref, mark"))
				assert.Equal(t, files, schema())
				v, err := p.GetDBVersion(ctx)
				require.NoError(t, err)
				assert.EqualValues(t, 175, v)
				exec(`DROP TABLE attachment_lineage_new`)

				_, err = p.Up(ctx)
				require.NoError(t, err)
				assert.Equal(t, marks, dump("withheld_attachments", "scope, ref, mark"))
				assert.Equal(t, lineage, dump("attachment_lineage", "scope, child"))
				assert.Len(t, schema(), len(files), "索引与触发器都在，换掉其中一个触发器")
			} else {
				_, err := p.Up(ctx)
				require.NoError(t, err)
				assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM assistant_files WHERE id = 'afl_1' AND thread_id = 'T-lib'`))
				assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM attachments WHERE id = 'att_1' AND thread_id = 'T-work'`))
				fill()
			}
			assert.Empty(t, dump("pragma_foreign_key_check", "1"))
			assert.Equal(t, []string{"thread_id=T-work orb_id=orb-1 dir=T-work ref=att_1 state=0 delivered_at=1"}, dump("orb_attachment_copies", "1"), "升级前投递到环境里的也要登记")

			exec(`DELETE FROM threads`)
			left := `SELECT COUNT(*) FROM withheld_attachments WHERE thread_id IS NULL AND scope = '%s'`
			assert.Equal(t, 2, queryInt(ctx, t, s, fmt.Sprintf(left, "T-lib")))
			assert.Equal(t, 2, queryInt(ctx, t, s, fmt.Sprintf(left, "T-work")), "用不用得上由定期清理按来源判断（threads.DropOrphanMarks）")
			assert.Equal(t, 2, queryInt(ctx, t, s, fmt.Sprintf(left, "home")))
			assert.Equal(t, 4, queryInt(ctx, t, s, `SELECT COUNT(*) FROM attachment_lineage WHERE thread_id IS NULL AND scope IN ('T-lib', 'home')`))
			assert.Equal(t, 6, queryInt(ctx, t, s, `SELECT COUNT(*) FROM attachment_lineage`))
			assert.Empty(t, dump("pragma_foreign_key_check", "1"))
			downTo(ctx, t, p, 175)
			assert.Equal(t, 2, queryInt(ctx, t, s, `SELECT COUNT(*) FROM withheld_attachments`), "退回去只留首页的")
		})
	}
}
