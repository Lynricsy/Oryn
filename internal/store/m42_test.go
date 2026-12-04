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

// TestM42MigrationReplays 覆盖 0103：Up 建出三张表与默认设置行，Down 全部退掉（含索引），再 Up 可重放。
func TestM42MigrationReplays(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	count := func(q string) int { return queryInt(ctx, t, s, q) }
	tables := `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('gate_settings', 'gate_recipients', 'gate_reviews')`

	assert.Equal(t, 3, count(tables))
	downTo(ctx, t, p, 102)
	assert.Zero(t, count(tables))
	assert.Zero(t, count(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'gate_%'`), "索引随 Down 退掉")
	_, err = p.UpTo(ctx, 103)
	require.NoError(t, err)
	assert.Equal(t, 3, count(tables))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM gate_settings`))
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
}

// TestGateSettingsDefaults 覆盖默认设置行（auto、默认限额、空列表）、单行约束、取值约束、整体替换与单改允许说明。
func TestGateSettingsDefaults(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q

	got, err := q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.Positive(t, got.UpdatedAt)
	got.UpdatedAt = 0
	assert.Equal(t, db.GateSetting{
		ID: 1, Mode: "auto", ToolRules: "[]", UntrustedServers: "[]", QuotaHourly: 100, QuotaNewRecipientsDaily: 50,
		QuotaPerMessage: 50, BulkDeleteThreshold: 10, Identities: "[]", AllowInstructions: "[]", BlockInstructions: "[]",
		QuotaTotalHourly: 300, QuotaTotalNewRecipientsDaily: 100,
	}, got)

	_, err = s.DB.ExecContext(ctx, `INSERT INTO gate_settings (id, updated_at) VALUES (2, 1)`)
	assert.Error(t, err, "只允许 id = 1")
	put := db.PutGateSettingsParams{
		Mode: "allow", ToolRules: `[{"surface":"mcp","target":"mail/delete","decision":"deny"}]`, UntrustedServers: `["shop"]`,
		QuotaHourly: 10, QuotaNewRecipientsDaily: 5, QuotaPerMessage: 3, BulkDeleteThreshold: 4, Identities: `["me@x.com"]`, Environment: "同事在 x.com",
		AllowInstructions: `[{"text":"发给同事可以","createdAt":1}]`, BlockInstructions: `["不许群发"]`, UpdatedAt: 3,
	}
	bad := put
	bad.Mode = "never"
	assert.Error(t, q.PutGateSettings(ctx, bad), "mode 不在三档内被拒绝")
	bad = put
	bad.QuotaHourly = 0
	assert.Error(t, q.PutGateSettings(ctx, bad), "限额必须为正")

	require.NoError(t, q.PutGateSettings(ctx, put))
	got, err = q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, db.GateSetting{
		ID: 1, Mode: put.Mode, ToolRules: put.ToolRules, UntrustedServers: put.UntrustedServers, QuotaHourly: 10,
		QuotaNewRecipientsDaily: 5, QuotaPerMessage: 3, BulkDeleteThreshold: 4, Identities: put.Identities, Environment: put.Environment,
		AllowInstructions: put.AllowInstructions, BlockInstructions: put.BlockInstructions, UpdatedAt: 3,
		QuotaTotalHourly: 300, QuotaTotalNewRecipientsDaily: 100,
	}, got)

	require.NoError(t, q.SetGateAllowInstructions(ctx, db.SetGateAllowInstructionsParams{AllowInstructions: `[]`, UpdatedAt: 4}))
	got, err = q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, "[]", got.AllowInstructions)
	assert.Equal(t, `["不许群发"]`, got.BlockInstructions, "只改允许说明")
	assert.Equal(t, int64(4), got.UpdatedAt)
}

// TestGateRecipientsFirstSent 覆盖收件人记录：重复写入保留首次时间，按地址集合查已发过的，按首次时间计新收件人。
func TestGateRecipientsFirstSent(t *testing.T) {
	ctx := context.Background()
	q := openTemp(t, t.TempDir()).Q
	add := func(addr string, at int64) {
		t.Helper()
		require.NoError(t, q.InsertGateRecipient(ctx, db.InsertGateRecipientParams{BotID: "bot_primary", Address: addr, FirstSentAt: at}))
	}
	add("a@x.com", 10)
	add("b@y.com", 20)
	add("a@x.com", 30)
	assert.Error(t, q.InsertGateRecipient(ctx, db.InsertGateRecipientParams{BotID: "bot_missing", Address: "c@z.com", FirstSentAt: 1}),
		"bot_id 必须引用 bots")

	known, err := q.ListGateRecipients(ctx, db.ListGateRecipientsParams{BotID: "bot_primary", Addresses: []string{"b@y.com", "c@z.com", "a@x.com"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"a@x.com", "b@y.com"}, known)

	n, err := q.CountNewRecipientsSince(ctx, db.CountNewRecipientsSinceParams{BotID: "bot_primary", Since: 15})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "重复写入不刷新首次时间，a@x.com 不算新")
}

// review 是测试用的审查记录参数，按需改字段。
func review(id, outcome string, at int64) db.InsertGateReviewParams {
	return db.InsertGateReviewParams{
		ID: id, BotID: "bot_primary", ThreadID: "thr_1", Surface: "mcp", Target: "mail/send", Fingerprint: "fp",
		Request: `{"route":"m0"}`, Path: "stage2", Stage: 2, AuthorizedBy: "[]", Outcome: outcome, Card: "{}", CreatedAt: at,
	}
}

// TestGateReviewOutcomeCAS 覆盖审查记录的队列与 CAS：亮卡与决定都只成功一次，队头按 created_at 排序，按确认卡 id 能找回记录。
func TestGateReviewOutcomeCAS(t *testing.T) {
	ctx := context.Background()
	q := openTemp(t, t.TempDir()).Q
	insert := func(id, outcome string, at int64) {
		t.Helper()
		require.NoError(t, q.InsertGateReview(ctx, review(id, outcome, at)))
	}
	insert("grv_2", "queued", 20)
	insert("grv_1", "queued", 10)
	insert("grv_0", "allowed", 5)
	assert.Error(t, q.InsertGateReview(ctx, review("grv_x", "pending", 1)), "outcome 不在取值内被拒绝")
	badPath := review("grv_y", "allowed", 1)
	badPath.Path = "grant"
	assert.Error(t, q.InsertGateReview(ctx, badPath), "path 不在取值内被拒绝")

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

// TestGateReviewLookups 覆盖判定前的查询：按指纹与结论集合取最近一条、按定时取待批卡、对外限额计数与统计。
func TestGateReviewLookups(t *testing.T) {
	ctx := context.Background()
	q := openTemp(t, t.TempDir()).Q
	insert := func(p db.InsertGateReviewParams) {
		t.Helper()
		require.NoError(t, q.InsertGateReview(ctx, p))
	}
	blocked := review("grv_b", "blocked", 10)
	blocked.Recipients = 2
	insert(blocked)
	allowed := review("grv_a", "allowed", 20)
	allowed.Recipients, allowed.LatencyMs = 1, 300
	insert(allowed)
	other := review("grv_o", "denied", 30)
	other.Fingerprint = "fp2"
	insert(other)
	skipped := review("grv_s", "skipped", 40)
	skipped.Path, skipped.Stage = "skipped", 0
	insert(skipped)
	sched := review("grv_q", "queued", 50)
	sched.ScheduleID, sched.Recipients = ptr("sch_1"), 3
	insert(sched)
	elsewhere := review("grv_e", "allowed", 60)
	elsewhere.ThreadID, elsewhere.Recipients = "thr_2", 1
	insert(elsewhere)

	last, err := q.LastGateReviewByFingerprint(ctx, db.LastGateReviewByFingerprintParams{
		ThreadID: "thr_1", Fingerprint: "fp", Since: 0, Outcomes: []string{"blocked", "allowed"},
	})
	require.NoError(t, err)
	assert.Equal(t, "grv_a", last.ID, "取同指纹、结论在集合内的最新一条")
	last, err = q.LastGateReviewByFingerprint(ctx, db.LastGateReviewByFingerprintParams{
		ThreadID: "thr_1", Fingerprint: "fp", Since: 0, Outcomes: []string{"blocked"},
	})
	require.NoError(t, err)
	assert.Equal(t, "grv_b", last.ID)
	_, err = q.LastGateReviewByFingerprint(ctx, db.LastGateReviewByFingerprintParams{
		ThreadID: "thr_1", Fingerprint: "fp", Since: 15, Outcomes: []string{"blocked"},
	})
	assert.Error(t, err, "since 之前的不算")
	_, err = q.LastGateReviewByFingerprint(ctx, db.LastGateReviewByFingerprintParams{
		ThreadID: "thr_1", Fingerprint: "fp2", Since: 0, Outcomes: []string{"blocked"},
	})
	assert.Error(t, err, "指纹不同不算")

	pending, err := q.PendingGateReviewForSchedule(ctx, "sch_1")
	require.NoError(t, err)
	assert.Equal(t, "grv_q", pending.ID)
	_, err = q.SetGateReviewOutcome(ctx, db.SetGateReviewOutcomeParams{ID: "grv_q", ExpectedOutcome: "queued", Outcome: "denied", DecidedAt: 55})
	require.NoError(t, err)
	_, err = q.PendingGateReviewForSchedule(ctx, "sch_1")
	assert.Error(t, err, "作答后不再算待批")

	n, err := q.CountOutboundSince(ctx, db.CountOutboundSinceParams{BotID: "bot_primary", Since: 0})
	require.NoError(t, err)
	assert.Equal(t, int64(2), n, "只计有对外目标且已放行或待批的：grv_a、grv_e")
	n, err = q.CountOutboundSince(ctx, db.CountOutboundSinceParams{BotID: "bot_primary", Since: 25})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	stats, err := q.GateReviewStats(ctx, 0)
	require.NoError(t, err)
	assert.Contains(t, stats, db.GateReviewStatsRow{Path: "stage2", Outcome: "allowed", Stage: 2, N: 2, LatencyMs: 300})
	assert.Contains(t, stats, db.GateReviewStatsRow{Path: "skipped", Outcome: "skipped", Stage: 0, N: 1, LatencyMs: 0})
}
