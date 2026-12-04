package store

import (
	"context"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestM42MigrationReplays 覆盖 0096：Up 建出三张表与默认设置行，Down 全部退掉，再 Up 可重放。
func TestM42MigrationReplays(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	count := func(q string) int { return queryInt(ctx, t, s, q) }
	tables := `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('gate_settings', 'gate_grants', 'gate_reviews')`

	assert.Equal(t, 3, count(tables))
	downTo(ctx, t, p, 95)
	assert.Zero(t, count(tables))
	assert.Zero(t, count(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'gate_reviews_%'`), "索引随 Down 退掉")
	_, err = p.UpTo(ctx, 96)
	require.NoError(t, err)
	assert.Equal(t, 3, count(tables))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM gate_settings`))
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
}

// TestGateSettingsDefaults 覆盖默认设置行（auto / 空说明）、单行约束与整体替换。
func TestGateSettingsDefaults(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q

	got, err := q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), got.ID)
	assert.Equal(t, "auto", got.Mode)
	assert.Equal(t, "[]", got.AllowInstructions)
	assert.Equal(t, "[]", got.BlockInstructions)
	assert.Positive(t, got.UpdatedAt)

	_, err = s.DB.ExecContext(ctx, `INSERT INTO gate_settings (id, updated_at) VALUES (2, 1)`)
	assert.Error(t, err, "只允许 id = 1")
	assert.Error(t, q.PutGateSettings(ctx, db.PutGateSettingsParams{Mode: "never", AllowInstructions: "[]", BlockInstructions: "[]", UpdatedAt: 2}),
		"mode 不在三档内被拒绝")

	require.NoError(t, q.PutGateSettings(ctx, db.PutGateSettingsParams{
		Mode: "allow", AllowInstructions: `["发给同事可以"]`, BlockInstructions: `["不许群发"]`, UpdatedAt: 3,
	}))
	got, err = q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, db.GateSetting{ID: 1, Mode: "allow", AllowInstructions: `["发给同事可以"]`, BlockInstructions: `["不许群发"]`, UpdatedAt: 3}, got)
}

// TestGateGrantUpsertRefreshesExpiry 覆盖 (bot, surface, fingerprint) 唯一键：重复「始终允许」保留原行、刷新过期时间与摘要；过期的查不到、可清掉。
func TestGateGrantUpsertRefreshesExpiry(t *testing.T) {
	ctx := context.Background()
	q := openTemp(t, t.TempDir()).Q
	grant := func(id string, expires int64, summary string) db.GateGrant {
		t.Helper()
		g, err := q.UpsertGateGrant(ctx, db.UpsertGateGrantParams{
			ID: id, BotID: "bot_primary", Surface: "mcp", Fingerprint: "fp1", Target: "mail/send", Summary: summary,
			CreatedAt: 10, ExpiresAt: expires,
		})
		require.NoError(t, err)
		return g
	}

	first := grant("ggr_1", 100, "发邮件给 A")
	again := grant("ggr_2", 200, "发邮件给 A（再次）")
	assert.Equal(t, "ggr_1", again.ID, "冲突时保留原行")
	assert.Equal(t, first.CreatedAt, again.CreatedAt)
	assert.Equal(t, int64(200), again.ExpiresAt)
	assert.Equal(t, "发邮件给 A（再次）", again.Summary)
	n, err := q.CountGateGrants(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	_, err = q.UpsertGateGrant(ctx, db.UpsertGateGrantParams{
		ID: "ggr_3", BotID: "bot_primary", Surface: "oryn", Fingerprint: "fp1", Target: "publishArtifact", CreatedAt: 10, ExpiresAt: 50,
	})
	require.NoError(t, err, "同指纹不同面是另一行")
	_, err = q.UpsertGateGrant(ctx, db.UpsertGateGrantParams{
		ID: "ggr_4", BotID: "bot_primary", Surface: "browser", Fingerprint: "fp2", Target: "x", CreatedAt: 10, ExpiresAt: 50,
	})
	assert.Error(t, err, "surface 只有 mcp / oryn")
	_, err = q.UpsertGateGrant(ctx, db.UpsertGateGrantParams{
		ID: "ggr_5", BotID: "bot_missing", Surface: "mcp", Fingerprint: "fp3", Target: "x", CreatedAt: 10, ExpiresAt: 50,
	})
	assert.Error(t, err, "bot_id 必须引用 bots")

	hit, err := q.FindGateGrant(ctx, db.FindGateGrantParams{BotID: "bot_primary", Surface: "mcp", Fingerprint: "fp1", Now: 150})
	require.NoError(t, err)
	assert.Equal(t, "ggr_1", hit.ID, "刷新后的过期时间生效")
	_, err = q.FindGateGrant(ctx, db.FindGateGrantParams{BotID: "bot_primary", Surface: "mcp", Fingerprint: "fp1", Now: 200})
	assert.Error(t, err, "到期即失效")

	live, err := q.ListGateGrants(ctx, 60)
	require.NoError(t, err)
	require.Len(t, live, 1)
	assert.Equal(t, "ggr_1", live[0].ID)
	gone, err := q.DeleteExpiredGateGrants(ctx, 60)
	require.NoError(t, err)
	assert.Equal(t, int64(1), gone)
	deleted, err := q.DeleteGateGrant(ctx, "ggr_1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	n, err = q.CountGateGrants(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// TestGateReviewOutcomeCAS 覆盖审查记录的队列与 CAS：亮卡与决定都只成功一次，队头按 created_at 排序，按确认卡 id 能找回记录。
func TestGateReviewOutcomeCAS(t *testing.T) {
	ctx := context.Background()
	q := openTemp(t, t.TempDir()).Q
	insert := func(id, outcome string, at int64) {
		t.Helper()
		require.NoError(t, q.InsertGateReview(ctx, db.InsertGateReviewParams{
			ID: id, BotID: "bot_primary", ThreadID: "thr_1", Surface: "mcp", Target: "mail/send", Fingerprint: "fp",
			Request: `{"route":"m0"}`, Outcome: outcome, OwnerTurn: false, CreatedAt: at,
		}))
	}
	insert("grv_2", "queued", 20)
	insert("grv_1", "queued", 10)
	insert("grv_0", "allowed", 5)
	assert.Error(t, q.InsertGateReview(ctx, db.InsertGateReviewParams{
		ID: "grv_x", BotID: "bot_primary", ThreadID: "thr_1", Surface: "mcp", Target: "t", Fingerprint: "fp", Request: "{}", Outcome: "pending", CreatedAt: 1,
	}), "outcome 不在九值内被拒绝")

	head, err := q.NextQueuedGateReview(ctx, "bot_primary")
	require.NoError(t, err)
	assert.Equal(t, "grv_1", head.ID, "队头是最早排队的")
	carded, err := q.HasCardedGateReview(ctx, "bot_primary")
	require.NoError(t, err)
	assert.False(t, carded)

	n, err := q.SetGateReviewCard(ctx, db.SetGateReviewCardParams{ID: "grv_1", ExpectedOutcome: "queued", ConfirmationID: "cfm_1"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	n, err = q.SetGateReviewCard(ctx, db.SetGateReviewCardParams{ID: "grv_1", ExpectedOutcome: "queued", ConfirmationID: "cfm_9"})
	require.NoError(t, err)
	assert.Zero(t, n, "已亮卡的不再亮第二次")
	carded, err = q.HasCardedGateReview(ctx, "bot_primary")
	require.NoError(t, err)
	assert.True(t, carded)
	byCard, err := q.GetGateReviewByConfirmation(ctx, "cfm_1")
	require.NoError(t, err)
	assert.Equal(t, "grv_1", byCard.ID)
	assert.Equal(t, "carded", byCard.Outcome)

	n, err = q.SetGateReviewOutcome(ctx, db.SetGateReviewOutcomeParams{ID: "grv_1", ExpectedOutcome: "carded", Outcome: "approved", DecidedAt: 30})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	n, err = q.SetGateReviewOutcome(ctx, db.SetGateReviewOutcomeParams{ID: "grv_1", ExpectedOutcome: "carded", Outcome: "expired", Reason: ptr("过期"), DecidedAt: 31})
	require.NoError(t, err)
	assert.Zero(t, n, "已决定的不能再决定")
	got, err := q.GetGateReview(ctx, "grv_1")
	require.NoError(t, err)
	assert.Equal(t, "approved", got.Outcome)
	assert.Empty(t, got.Reason, "reason 为 NULL 时保留原值")
	require.NotNil(t, got.DecidedAt)
	assert.Equal(t, int64(30), *got.DecidedAt)

	head, err = q.NextQueuedGateReview(ctx, "bot_primary")
	require.NoError(t, err)
	assert.Equal(t, "grv_2", head.ID)

	all, err := q.ListGateReviews(ctx, db.ListGateReviewsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{"grv_2", "grv_1", "grv_0"}, []string{all[0].ID, all[1].ID, all[2].ID}, "created_at 倒序")
	page, err := q.ListGateReviews(ctx, db.ListGateReviewsParams{BeforeAt: ptr(int64(20)), BeforeID: ptr("grv_2"), Limit: 10})
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, "grv_1", page[0].ID)
	filtered, err := q.ListGateReviews(ctx, db.ListGateReviewsParams{Outcome: ptr("allowed"), Surface: ptr("mcp"), ThreadID: ptr("thr_1"), Limit: 10})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "grv_0", filtered[0].ID)
	none, err := q.ListGateReviews(ctx, db.ListGateReviewsParams{Surface: ptr("oryn"), Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, none)
}
