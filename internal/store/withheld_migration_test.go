package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0156：草稿与冲突副本里现存的不可发送标记迁进独立记录——条目自己的标记、打码副本指向的原图（原图只在另一份副本里），
// 首页同样；没标记的附件、坏数据不进记录。
func TestWithheldAttachmentsMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 154)
	exec := func(q string, args ...any) {
		_, err := s.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	for _, id := range []string{"T-1", "T-2"} {
		exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, 'work')`, id)
	}
	draft := `INSERT INTO thread_composer_drafts (thread_id, rev, text, state, updated_at) VALUES (?, 1, '', ?, 1)`
	exec(draft, "T-1", `{"attachments":[{"key":"k1","attachment":{"id":"att_A"},"withheld":["m1","m2"]},{"key":"copy","attachment":{"id":"att_COPY"},"supersedes":["k2"]},{"key":"plain","attachment":{"id":"att_PLAIN"}},7,{"name":"no key"}],"tokens":[]}`)
	exec(draft, "T-2", `{"tokens":[]}`)
	conflict := `INSERT INTO thread_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at) VALUES (?, ?, ?, '', ?, 0, 1)`
	exec(conflict, "T-1", "tcc_1", "d1", `{"attachments":[{"key":"k2","attachment":{"id":"att_B"}}]}`)
	exec(`INSERT INTO home_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at) VALUES ('home', 'tcc_2', 'd', '', ?, 0, 1)`,
		`{"attachments":[{"key":"k3","libraryFile":{"id":"afl_C"},"withheld":["m3"]}]}`)

	_, err := p.Up(ctx)
	require.NoError(t, err)
	rows, err := s.DB.QueryContext(ctx, `SELECT scope || ' ' || COALESCE(thread_id, '-') || ' ' || ref || ' ' || mark FROM withheld_attachments WHERE released = 0 ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var r string
		require.NoError(t, rows.Scan(&r))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{
		"T-1 T-1 att_A m1", "T-1 T-1 att_A m2", "T-1 T-1 att_B copy:copy", "T-1 T-1 k1 m1", "T-1 T-1 k1 m2", "T-1 T-1 k2 copy:copy",
		"home - afl_C m3", "home - k3 m3",
	}, got)
	exec(`DELETE FROM threads WHERE id = 'T-1'`)
	assert.Equal(t, 2, queryInt(ctx, t, s, `SELECT COUNT(*) FROM withheld_attachments`), "随线程删除")
}

// 0158：升级前的草稿没有来源关系。能可靠补上的只有条目与附件 id 的对应、旧版页面记过的打码副本；别的线程的附件、已不存在的不算。
func TestAttachmentLineageMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 157)
	exec := func(q string, args ...any) {
		_, err := s.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	for _, id := range []string{"T-1", "T-2"} {
		exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, 'work')`, id)
	}
	for id, owner := range map[string]any{"att_A": "T-1", "att_B": nil, "att_FOREIGN": "T-2"} {
		exec(`INSERT INTO attachments (id, thread_id, name, mime, size, sha256, created_at) VALUES (?, ?, 'n', 'image/png', 1, 'x', 1)`, id, owner)
	}
	exec(`INSERT INTO assistant_files (id, name, mime, size, sha256, scope, thread_id, source, created_at) VALUES ('afl_C', 'c', 'image/png', 1, 'x', 'shared', 'T-1', 'upload', 1)`)
	exec(`INSERT INTO thread_composer_drafts (thread_id, rev, text, state, updated_at) VALUES ('T-1', 1, '', ?, 1)`,
		`{"attachments":[{"key":"k1","name":"shot.png","attachment":{"id":"att_A"}},{"key":"k2","name":"x","attachment":{"id":"att_FOREIGN"}},{"key":"k3","attachment":{"id":"att_GONE"}},{"key":"k4","name":7},{"key":"k6","attachment":{"id":"att_B"}},7]}`)
	exec(`INSERT INTO thread_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at) VALUES ('T-1', 'tcc_1', 'd', '', ?, 0, 1)`,
		`{"attachments":[{"key":"k1","name":"shot.png","attachment":{"id":"att_A"}},{"key":"k5","name":"b.png","attachment":{"id":"att_B"}}]}`)
	exec(`INSERT INTO home_composer_drafts (thread_id, rev, text, state, updated_at) VALUES ('home', 1, '', '{"attachments":[{"key":"k1","name":"c.png","libraryFile":{"id":"afl_C"}}]}', 1)`)
	mark := `INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, 1, 1)`
	exec(mark, "T-1", "T-1", "k1", "copy:k9", 0)
	exec(mark, "T-1", "T-1", "att_A", "m1", 1)
	exec(mark, "T-1", "T-1", "afl_C", "m2", 0)

	_, err := p.Up(ctx)
	require.NoError(t, err)
	rows, err := s.DB.QueryContext(ctx, `SELECT scope || ' ' || child || ' ' || kind || ' ' || parent || ' ' || name FROM attachment_lineage ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var r string
		require.NoError(t, rows.Scan(&r))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"T-1 k1 same att_A shot.png", "T-1 k5 same att_B b.png", "T-1 k6 same att_B ", "T-1 k9 redacted k1 ", "home k1 same afl_C c.png"}, got)
	assert.Equal(t, 2, queryInt(ctx, t, s, `SELECT COUNT(*) FROM withheld_attachments WHERE released = 0`))
	// 0159：每个附件最早的条目就是上传它的，并列的不猜；升级前的标记都标出来
	assert.Equal(t, 2, queryInt(ctx, t, s, `SELECT COUNT(*) FROM attachment_lineage WHERE uploaded = 1 AND child = 'k1'`))
	assert.Equal(t, 3, queryInt(ctx, t, s, `SELECT COUNT(*) FROM attachment_lineage WHERE uploaded IS NULL AND child IN ('k5', 'k6', 'k9')`))
	assert.Equal(t, 3, queryInt(ctx, t, s, `SELECT COUNT(*) FROM withheld_attachments WHERE legacy = 1`))
	// 文件库文件不随对话删除，它的记录也不能丢
	exec(`DELETE FROM threads WHERE id = 'T-1'`)
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM withheld_attachments WHERE scope = 'home' AND thread_id IS NULL AND ref = 'afl_C' AND released = 0`))
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM withheld_attachments`))
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM attachment_lineage`))
	downTo(ctx, t, p, 157)
}
