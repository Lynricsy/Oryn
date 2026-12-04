package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestAccessTokensMigration 覆盖 0094：Down 删四张表与 threads.untrusted、Up 重建；token_hash 唯一、action 的 CHECK；
// 删项目级联删白名单行、删线程级联删归属行、审计行无外键；吊销只改一次、denied 节流、计数与审计分页。
func TestAccessTokensMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	tables := `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN
		('access_tokens', 'access_token_projects', 'access_token_threads', 'access_token_audit')`
	untrustedCol := `SELECT COUNT(*) FROM pragma_table_info('threads') WHERE name = 'untrusted'`

	downTo(ctx, t, p, 93)
	assert.Zero(t, queryInt(ctx, t, s, tables), "Down 删掉表")
	assert.Zero(t, queryInt(ctx, t, s, untrustedCol), "Down 删掉 threads.untrusted")
	_, err := p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 4, queryInt(ctx, t, s, tables))
	assert.Equal(t, 1, queryInt(ctx, t, s, untrustedCol))

	for _, q := range []string{
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_a', 'a', 0, 1, 1)`,
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_b', 'b', 0, 1, 1)`,
		`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES ('T-old', 'auto', 'idle', 0, 'd', 1, 1, 'work')`,
	} {
		require.NoError(t, exec(q))
	}
	assert.Equal(t, 0, queryInt(ctx, t, s, `SELECT untrusted FROM threads WHERE id = 'T-old'`), "缺省可信")
	require.NoError(t, s.Q.CreateThread(ctx, db.CreateThreadParams{ID: "T-ext", TitleSource: "auto", State: "idle",
		SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "work", Untrusted: true}))
	th, err := s.Q.GetThread(ctx, "T-ext")
	require.NoError(t, err)
	assert.True(t, th.Untrusted, "CreateThread 写入 untrusted")

	exp := int64(1000)
	mk := func(id, hash string, scoped bool) error {
		return s.Q.CreateAccessToken(ctx, db.CreateAccessTokenParams{ID: id, Name: id, TokenHash: hash, Hint: "abcd",
			Scopes: "threads:write", ProjectScoped: scoped, CreatedAt: 1, ExpiresAt: exp})
	}
	require.NoError(t, mk("tok_1", "h1", true))
	require.NoError(t, mk("tok_2", "h2", false))
	require.Error(t, mk("tok_3", "h1", false), "token_hash 唯一")
	require.NoError(t, s.Q.AddAccessTokenProject(ctx, db.AddAccessTokenProjectParams{TokenID: "tok_1", ProjectID: "prj_a"}))
	require.NoError(t, s.Q.AddAccessTokenProject(ctx, db.AddAccessTokenProjectParams{TokenID: "tok_1", ProjectID: "prj_b"}))
	require.Error(t, s.Q.AddAccessTokenProject(ctx, db.AddAccessTokenProjectParams{TokenID: "tok_1", ProjectID: "prj_x"}), "项目外键")

	got, err := s.Q.GetAccessTokenByHash(ctx, "h1")
	require.NoError(t, err)
	assert.Equal(t, "tok_1", got.ID)
	assert.True(t, got.ProjectScoped)

	n, err := s.Q.CountActiveAccessTokens(ctx, 999)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	n, err = s.Q.CountActiveAccessTokens(ctx, 1000)
	require.NoError(t, err)
	assert.Zero(t, n, "到期即不计")

	rows, err := s.Q.RevokeAccessToken(ctx, db.RevokeAccessTokenParams{RevokedAt: exp, ID: "tok_2"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	rows, err = s.Q.RevokeAccessToken(ctx, db.RevokeAccessTokenParams{RevokedAt: exp, ID: "tok_2"})
	require.NoError(t, err)
	assert.Zero(t, rows, "已吊销不再改")
	n, err = s.Q.CountActiveAccessTokens(ctx, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	rows, err = s.Q.MarkAccessTokenDenied(ctx, db.MarkAccessTokenDeniedParams{Now: 100_000, ID: "tok_1", Since: 40_000})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows, "首次拒绝")
	rows, err = s.Q.MarkAccessTokenDenied(ctx, db.MarkAccessTokenDeniedParams{Now: 130_000, ID: "tok_1", Since: 70_000})
	require.NoError(t, err)
	assert.Zero(t, rows, "一分钟内不再记")
	rows, err = s.Q.MarkAccessTokenDenied(ctx, db.MarkAccessTokenDeniedParams{Now: 161_000, ID: "tok_1", Since: 101_000})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows, "过了一分钟再记")

	require.NoError(t, s.Q.InsertAccessTokenThread(ctx, db.InsertAccessTokenThreadParams{ThreadID: "T-ext", TokenID: "tok_1", CreatedAt: 50}))
	require.Error(t, s.Q.InsertAccessTokenThread(ctx, db.InsertAccessTokenThreadParams{ThreadID: "T-nope", TokenID: "tok_1", CreatedAt: 50}), "线程外键")
	c, err := s.Q.CountAccessTokenThreadsSince(ctx, db.CountAccessTokenThreadsSinceParams{TokenID: "tok_1", Since: 50})
	require.NoError(t, err)
	assert.EqualValues(t, 1, c)
	c, err = s.Q.CountAccessTokenThreadsSince(ctx, db.CountAccessTokenThreadsSinceParams{TokenID: "tok_1", Since: 51})
	require.NoError(t, err)
	assert.Zero(t, c)

	audit := func(at int64, tok, action string) error {
		return s.Q.InsertAccessTokenAudit(ctx, db.InsertAccessTokenAuditParams{At: at, TokenID: tok, TokenName: tok,
			Action: action, Status: 200, Ok: true})
	}
	require.Error(t, audit(1, "tok_1", "bash"), "action 取非法值")
	for i, a := range []string{"token_created", "create_thread", "send_message", "denied", "token_revoked"} {
		require.NoError(t, audit(int64(10+i), "tok_1", a))
	}
	require.NoError(t, audit(20, "tok_2", "token_created"))
	page, err := s.Q.ListAccessTokenAudit(ctx, db.ListAccessTokenAuditParams{TokenID: new("tok_1"), Before: 1 << 62, Limit: 2})
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, []string{"token_revoked", "denied"}, []string{page[0].Action, page[1].Action}, "倒序")
	page, err = s.Q.ListAccessTokenAudit(ctx, db.ListAccessTokenAuditParams{TokenID: new("tok_1"), Before: page[1].ID, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, page, 3)
	page, err = s.Q.ListAccessTokenAudit(ctx, db.ListAccessTokenAuditParams{Before: 1 << 62, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, page, 6, "不限令牌")

	require.NoError(t, exec(`DELETE FROM projects WHERE id = 'prj_a'`))
	require.NoError(t, exec(`DELETE FROM projects WHERE id = 'prj_b'`))
	ps, err := s.Q.ListAccessTokenProjects(ctx, "tok_1")
	require.NoError(t, err)
	assert.Empty(t, ps, "删项目级联删白名单行")
	got, err = s.Q.GetAccessToken(ctx, "tok_1")
	require.NoError(t, err)
	assert.True(t, got.ProjectScoped, "白名单删光后仍是限定项目的令牌")

	require.NoError(t, exec(`DELETE FROM threads WHERE id = 'T-ext'`))
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM access_token_threads`), "删线程级联删归属行")
	require.NoError(t, exec(`DELETE FROM access_tokens WHERE id = 'tok_2'`))
	assert.Equal(t, 6, queryInt(ctx, t, s, `SELECT COUNT(*) FROM access_token_audit`), "审计无外键")

	require.NoError(t, s.Q.DeleteAccessTokenAuditBefore(ctx, 13))
	assert.Equal(t, 3, queryInt(ctx, t, s, `SELECT COUNT(*) FROM access_token_audit`), "按时间裁剪")
}
