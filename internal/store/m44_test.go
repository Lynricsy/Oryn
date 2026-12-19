package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// m44Bot 建一个专职 Bot（短 id 用 id 本身）。
func m44Bot(ctx context.Context, t *testing.T, q *db.Queries, id string) {
	t.Helper()
	require.NoError(t, q.InsertBot(ctx, db.InsertBotParams{
		ID: id, Persona: "", SpeechSince: 1, CreatedAt: 10, UpdatedAt: 10, CreatedBy: "owner", ComputerBinding: "shared", ShortID: id,
	}))
}

// m44Thread 建一条线程；main = true 时为主线，bot 为空时由 CreateThread 按种类取缺省。
func m44Thread(ctx context.Context, q *db.Queries, id, kind string, main bool, bot string) error {
	p := db.CreateThreadParams{ID: id, TitleSource: "auto", State: "idle", SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: kind}
	if main {
		p.Main = new(int64(1))
	}
	if bot != "" {
		p.BotID = &bot
	}
	return q.CreateThread(ctx, p)
}

// TestM44MigrationBackfillAndReplay 覆盖 0106：主线与助手对话回填主 Bot、备忘搬到主 Bot、short_id = primary；定时重建保留
// 运行记录与 Webhook；Down 对称还原（备忘写回、bot_archived 记为 user、旧的全库单主线索引）；再 Up 可重放；
// 已有专职 Bot 的主线时 Down 失败。
func TestM44MigrationBackfillAndReplay(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	exec := func(q string) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	count := func(q string) int { return queryInt(ctx, t, s, q) }
	cols := func(table, col string) int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, col)
	}

	downTo(ctx, t, p, 105)
	for _, q := range []string{
		`INSERT INTO assistant_settings (id, main_notes, main_notes_updated_at, updated_at) VALUES (1, '周五发版', 7, 7)`,
		`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, main)
			VALUES ('T-main', 'auto', 'idle', 0, 'd', 1, 1, 'assistant', 1),
			       ('T-chat', 'auto', 'idle', 0, 'd', 1, 1, 'assistant', 0),
			       ('T-work', 'auto', 'idle', 0, 'd', 1, 1, 'work', 0)`,
		`INSERT INTO schedules (id, mode, thread_id, kind, timezone, prompt, created_by, created_at, updated_at)
			VALUES ('sch_r', 'thread', 'T-main', 'every', 'UTC', 'p', 'agent', 1, 1)`,
		`INSERT INTO schedules (id, mode, kind, timezone, prompt, created_by, created_at, updated_at, enabled, paused_reason,
			hand_to_assistant) VALUES ('sch_n', 'new_thread', 'manual', 'UTC', 'p', 'user', 2, 2, 0, 'archived', 1)`,
		`INSERT INTO schedule_runs (id, schedule_id, trigger, scheduled_for, started_at, status, payload)
			VALUES ('run_1', 'sch_n', 'webhook', 1, 1, 'completed', '{}')`,
		`INSERT INTO schedule_webhooks (schedule_id, key_hash, created_at, rotated_at) VALUES ('sch_n', 'kh', 1, 1)`,
	} {
		exec(q)
	}

	_, err = p.UpTo(ctx, 106)
	require.NoError(t, err)
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM threads WHERE bot_id = 'bot_primary' AND id IN ('T-main', 'T-chat')`),
		"主线与助手对话回填为主 Bot")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM threads WHERE id = 'T-work' AND bot_id IS NULL`), "其它种类不回填")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM bots WHERE is_primary = 1 AND main_notes = '周五发版' AND main_notes_updated_at = 7
		AND short_id = 'primary' AND created_by = 'owner' AND computer_binding = 'shared'`))
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM schedules WHERE bot_id IS NULL`), "定时不回填：NULL = 主 Bot")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedules WHERE id = 'sch_n' AND paused_reason = 'archived' AND hand_to_assistant = 1`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_runs WHERE id = 'run_1' AND payload = '{}'`), "运行记录随重建保留")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_webhooks WHERE schedule_id = 'sch_n'`), "Webhook 随重建保留")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'threads_main' AND sql LIKE '%(bot_id)%'`))
	// 停在 0106 时不能用 sqlc 的 SELECT * 查询（它展开成最新结构的列，0110 起含 origin_bot_id）
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM threads WHERE id = 'T-main' AND main = 1 AND bot_id = 'bot_primary'`))

	// Down：主 Bot 的备忘写回 assistant_settings，bot_archived 记为 user，结构全部退回
	exec(`UPDATE bots SET main_notes = '改过', main_notes_updated_at = 9 WHERE is_primary = 1`)
	exec(`UPDATE schedules SET enabled = 0, paused_reason = 'bot_archived' WHERE id = 'sch_r'`)
	downTo(ctx, t, p, 105)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM assistant_settings WHERE main_notes = '改过' AND main_notes_updated_at = 9`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedules WHERE id = 'sch_r' AND paused_reason = 'user'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_runs WHERE id = 'run_1'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_webhooks WHERE schedule_id = 'sch_n'`))
	for _, c := range [][2]string{
		{"threads", "bot_id"}, {"schedules", "bot_id"}, {"assistant_inbox", "bot_id"}, {"github_triggers", "bot_id"},
		{"orbs", "computer_bot_id"}, {"bots", "short_id"}, {"bots", "main_notes"}, {"bots", "created_by"},
		{"bots", "computer_binding"}, {"gate_settings", "quota_total_hourly"}, {"gate_settings", "quota_total_new_recipients_daily"},
	} {
		assert.Zero(t, cols(c[0], c[1]), "%s.%s 随 Down 退掉", c[0], c[1])
	}
	assert.Zero(t, count(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('bots_short_id', 'schedules_bot', 'orbs_computer_shared', 'orbs_computer_bot')`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'threads_main' AND sql LIKE '%(main)%'`))
	_, err = s.DB.ExecContext(ctx, `INSERT INTO schedules (id, mode, kind, timezone, prompt, created_by, created_at, updated_at,
		paused_reason) VALUES ('sch_x', 'new_thread', 'manual', 'UTC', 'p', 'user', 1, 1, 'bot_archived')`)
	assert.Error(t, err, "旧 CHECK 不认 bot_archived")

	// 再 Up 可重放；有专职 Bot 的主线时 Down 失败（旧索引只许一条主线）
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM bots WHERE is_primary = 1 AND main_notes = '改过'`))
	m44Bot(ctx, t, s.Q, "bot_b")
	require.NoError(t, m44Thread(ctx, s.Q, "T-main-b", "assistant", true, "bot_b"))
	_, err = p.DownTo(ctx, 105)
	assert.Error(t, err, "已有专职 Bot 的主线时 Down 失败")
	assert.Equal(t, 1, cols("threads", "bot_id"), "失败的 Down 整体回滚")
}

// TestM44BotQueries 覆盖专职 Bot 的增查、归档（主 Bot 不能归档）、备忘、电脑绑定与取值约束。
func TestM44BotQueries(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q

	m44Bot(ctx, t, q, "bot_b")
	require.NoError(t, q.InsertBot(ctx, db.InsertBotParams{ID: "bot_c", Name: new("研究员"), SpeechSince: 1, CreatedAt: 20,
		UpdatedAt: 20, CreatedBy: "bot:bot_b", ComputerBinding: "none", ShortID: "c"}))
	err := q.InsertBot(ctx, db.InsertBotParams{ID: "bot_d", SpeechSince: 1, CreatedAt: 1, UpdatedAt: 1, CreatedBy: "someone",
		ComputerBinding: "shared", ShortID: "d"})
	assert.Error(t, err, "created_by 只能是 owner 或 bot:<id>")
	err = q.InsertBot(ctx, db.InsertBotParams{ID: "bot_e", SpeechSince: 1, CreatedAt: 1, UpdatedAt: 1, CreatedBy: "owner",
		ComputerBinding: "shared", ShortID: "c"})
	assert.Error(t, err, "short_id 唯一")

	b, err := q.GetBot(ctx, "bot_c")
	require.NoError(t, err)
	assert.Equal(t, "bot:bot_b", b.CreatedBy)
	assert.Equal(t, "none", b.ComputerBinding)
	assert.Equal(t, int64(0), b.IsPrimary)
	b, err = q.GetBotByShortID(ctx, "primary")
	require.NoError(t, err)
	assert.Equal(t, "bot_primary", b.ID)

	ids := func(include bool) []string {
		t.Helper()
		rows, err := q.ListBots(ctx, include)
		require.NoError(t, err)
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	assert.Equal(t, []string{"bot_primary", "bot_b", "bot_c"}, ids(false), "主 Bot 在前，其余按创建时间")
	n, err := q.CountActiveSpecialBots(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)

	rows, err := q.ArchiveBot(ctx, db.ArchiveBotParams{ID: "bot_primary", ArchivedAt: 30})
	require.NoError(t, err)
	assert.Zero(t, rows, "主 Bot 不能归档")
	rows, err = q.ArchiveBot(ctx, db.ArchiveBotParams{ID: "bot_b", ArchivedAt: 30})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	rows, err = q.ArchiveBot(ctx, db.ArchiveBotParams{ID: "bot_b", ArchivedAt: 31})
	require.NoError(t, err)
	assert.Zero(t, rows, "已归档")
	assert.Equal(t, []string{"bot_primary", "bot_c"}, ids(false))
	assert.Equal(t, []string{"bot_primary", "bot_b", "bot_c"}, ids(true))
	n, err = q.CountActiveSpecialBots(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	rows, err = q.UnarchiveBot(ctx, db.UnarchiveBotParams{ID: "bot_b", UpdatedAt: 40})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	rows, err = q.UnarchiveBot(ctx, db.UnarchiveBotParams{ID: "bot_primary", UpdatedAt: 40})
	require.NoError(t, err)
	assert.Zero(t, rows)
	b, err = q.GetBot(ctx, "bot_b")
	require.NoError(t, err)
	assert.Nil(t, b.ArchivedAt)

	notes, err := q.GetBotNotes(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, db.GetBotNotesRow{}, notes)
	rows, err = q.SetBotNotes(ctx, db.SetBotNotesParams{ID: "bot_b", MainNotes: "盯 CI", MainNotesUpdatedAt: 50})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	notes, err = q.GetBotNotes(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, "盯 CI", notes.MainNotes)
	assert.Equal(t, new(int64(50)), notes.MainNotesUpdatedAt)
	primary, err := q.GetBotNotes(ctx, "bot_primary")
	require.NoError(t, err)
	assert.Empty(t, primary.MainNotes, "各 Bot 一份")

	rows, err = q.SetBotComputerBinding(ctx, db.SetBotComputerBindingParams{ID: "bot_b", ComputerBinding: "orb_x", UpdatedAt: 60})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	b, err = q.GetBot(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, "orb_x", b.ComputerBinding)
}

// TestM44MainThreadPerBot 覆盖每个 Bot 至多一条主线：两个 Bot 各一条可以共存，同一 Bot 第二条被拒；助手对话缺省归主 Bot，
// 其它种类为 NULL；按 Bot 取主线、列全部主线、取线程所属 Bot；收件与触发规则带 bot_id。
func TestM44MainThreadPerBot(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")

	require.NoError(t, m44Thread(ctx, q, "T-main", "assistant", true, ""))
	require.Error(t, m44Thread(ctx, q, "T-main2", "assistant", true, ""), "主 Bot 只能有一条主线")
	require.NoError(t, m44Thread(ctx, q, "T-main-b", "assistant", true, "bot_b"), "专职 Bot 的主线与主 Bot 的共存")
	require.Error(t, m44Thread(ctx, q, "T-main-b2", "assistant", true, "bot_b"), "同一 Bot 两条主线被拒")
	require.NoError(t, m44Thread(ctx, q, "T-chat", "assistant", false, ""))
	require.NoError(t, m44Thread(ctx, q, "T-work", "work", false, ""))

	bot, err := q.GetThreadBotID(ctx, "T-chat")
	require.NoError(t, err)
	assert.Equal(t, new("bot_primary"), bot, "助手对话缺省归主 Bot")
	bot, err = q.GetThreadBotID(ctx, "T-work")
	require.NoError(t, err)
	assert.Nil(t, bot, "其它种类为 NULL")

	m, err := q.GetMainThreadByBot(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, "T-main-b", m.ID)
	_, err = q.GetMainThreadByBot(ctx, "bot_none")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	mains, err := q.ListMainThreads(ctx)
	require.NoError(t, err)
	require.Len(t, mains, 2)
	got := map[string]string{}
	for _, r := range mains {
		got[r.ID] = *r.BotID
	}
	assert.Equal(t, map[string]string{"T-main": "bot_primary", "T-main-b": "bot_b"}, got)

	require.NoError(t, q.InsertAssistantInbox(ctx, db.InsertAssistantInboxParams{ID: "aib_1", Kind: "schedule", SourceID: "s",
		SourceName: "n", ThreadID: "T-work", Outcome: "completed", CreatedAt: 1, BotID: new("bot_b")}))
	require.NoError(t, q.InsertAssistantInbox(ctx, db.InsertAssistantInboxParams{ID: "aib_2", Kind: "schedule", SourceID: "s",
		SourceName: "n", ThreadID: "T-work", Outcome: "completed", CreatedAt: 2}))
	pending, err := q.ListPendingAssistantInbox(ctx, 10)
	require.NoError(t, err)
	require.Len(t, pending, 2)
	assert.Equal(t, new("bot_b"), pending[0].BotID)
	assert.Nil(t, pending[1].BotID, "NULL = 主 Bot")

	_, err = s.DB.ExecContext(ctx, `INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_1', 'p1', 1, 1, 1)`)
	require.NoError(t, err)
	require.NoError(t, q.InsertGithubTrigger(ctx, db.InsertGithubTriggerParams{ID: "ght_1", ProjectID: "prj_1", Name: "r",
		Event: "issue_opened", Prompt: "x", Enabled: true, HandToAssistant: 1, CreatedAt: 1, UpdatedAt: 1, BotID: new("bot_b")}))
	tr, err := q.GetGithubTrigger(ctx, "ght_1")
	require.NoError(t, err)
	assert.Equal(t, new("bot_b"), tr.BotID)
	require.NoError(t, q.UpdateGithubTrigger(ctx, db.UpdateGithubTriggerParams{ID: "ght_1", Name: "r", Event: "issue_opened",
		Prompt: "x", Enabled: true, HandToAssistant: 1, UpdatedAt: 2}))
	tr, err = q.GetGithubTrigger(ctx, "ght_1")
	require.NoError(t, err)
	assert.Nil(t, tr.BotID, "整体替换：不带 bot_id 即改回主 Bot")
}

// TestM44ComputerOrbs 覆盖电脑唯一性：共享电脑至多一台活着的（删除中 / 已删除的不算），每个 Bot 至多一台独立电脑；
// GetComputerOrb 只取共享那台，GetComputerOrbForBot 取 Bot 自己的。
func TestM44ComputerOrbs(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	m44Bot(ctx, t, q, "bot_c")
	require.NoError(t, q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_d", Name: "docker", TokenHash: "hd", CreatedAt: 1}))
	mk := func(id string, at int64, bot *string) error {
		return q.CreateOrb(ctx, db.CreateOrbParams{ID: id, ProviderID: "prov_d", Type: "small", State: "ready", TokenHash: "t" + id,
			CreatedAt: at, Computer: new(int64(1)), ComputerBotID: bot})
	}

	require.NoError(t, mk("orb-s1", 1, nil))
	require.Error(t, mk("orb-s2", 2, nil), "共享电脑至多一台")
	_, err := s.DB.ExecContext(ctx, `UPDATE orbs SET state = 'deleting' WHERE id = 'orb-s1'`)
	require.NoError(t, err)
	require.NoError(t, mk("orb-s2", 2, nil), "旧的删除中时可以建新的")

	require.NoError(t, mk("orb-b1", 3, new("bot_b")))
	require.Error(t, mk("orb-b2", 4, new("bot_b")), "每个 Bot 至多一台独立电脑")
	require.NoError(t, mk("orb-c1", 5, new("bot_c")), "不同 Bot 各一台")

	o, err := q.GetComputerOrb(ctx)
	require.NoError(t, err)
	assert.Equal(t, "orb-s2", o.ID, "只取共享那台（独立电脑更新也不算）")
	o, err = q.GetComputerOrbForBot(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, "orb-b1", o.ID)
	_, err = q.GetComputerOrbForBot(ctx, "bot_primary")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// TestM44SchedulesPauseResume 覆盖 Bot 归档暂停与取消归档恢复：只暂停该 Bot 的与它主线上的、开着的定时；只恢复
// bot_archived 暂停的（主人自己暂停的不动）；恢复是从 bot_archived 起的比较交换。
func TestM44SchedulesPauseResume(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	require.NoError(t, m44Thread(ctx, q, "T-main-b", "assistant", true, "bot_b"))
	require.NoError(t, m44Thread(ctx, q, "T-main", "assistant", true, ""))
	mk := func(id, mode string, thread, bot *string, enabled bool, reason *string) {
		t.Helper()
		require.NoError(t, q.InsertSchedule(ctx, db.InsertScheduleParams{ID: id, Mode: mode, ThreadID: thread, Kind: "every",
			Spec: "1m0s", Timezone: "UTC", Prompt: "p", Enabled: enabled, PausedReason: reason, NextRunAt: new(int64(100)),
			CreatedBy: "user", CreatedAt: 1, UpdatedAt: 1, Overlap: "skip", KeepLast: 5, BotID: bot}))
	}
	mk("sch_b", "new_thread", nil, new("bot_b"), true, nil)
	mk("sch_bm", "thread", new("T-main-b"), nil, true, nil)
	mk("sch_bu", "new_thread", nil, new("bot_b"), false, new("user"))
	mk("sch_p", "new_thread", nil, nil, true, nil)
	mk("sch_pm", "thread", new("T-main"), nil, true, nil)

	paused, err := q.PauseSchedulesForBot(ctx, db.PauseSchedulesForBotParams{BotID: "bot_b", MainThreadID: "T-main-b", Now: 5})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"sch_b", "sch_bm"}, paused)
	for _, id := range []string{"sch_b", "sch_bm"} {
		r, err := q.GetSchedule(ctx, id)
		require.NoError(t, err)
		assert.False(t, r.Enabled)
		assert.Equal(t, new("bot_archived"), r.PausedReason)
		assert.Nil(t, r.NextRunAt)
		assert.EqualValues(t, 2, r.Rev)
	}
	r, err := q.GetSchedule(ctx, "sch_bu")
	require.NoError(t, err)
	assert.Equal(t, new("user"), r.PausedReason, "已暂停的保留原因")
	for _, id := range []string{"sch_p", "sch_pm"} {
		r, err := q.GetSchedule(ctx, id)
		require.NoError(t, err)
		assert.True(t, r.Enabled, "别的 Bot 的定时不动")
	}

	list, err := q.ListSchedulesPausedForBot(ctx, db.ListSchedulesPausedForBotParams{BotID: "bot_b", MainThreadID: "T-main-b"})
	require.NoError(t, err)
	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	assert.ElementsMatch(t, []string{"sch_b", "sch_bm"}, ids, "主人自己暂停的不在恢复之列")

	n, err := q.ResumeBotArchivedSchedule(ctx, db.ResumeBotArchivedScheduleParams{ID: "sch_b", NextRunAt: new(int64(200)), UpdatedAt: 6})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	r, err = q.GetSchedule(ctx, "sch_b")
	require.NoError(t, err)
	assert.True(t, r.Enabled)
	assert.Nil(t, r.PausedReason)
	assert.Equal(t, new(int64(200)), r.NextRunAt)
	n, err = q.ResumeBotArchivedSchedule(ctx, db.ResumeBotArchivedScheduleParams{ID: "sch_b", NextRunAt: new(int64(300)), UpdatedAt: 7})
	require.NoError(t, err)
	assert.Zero(t, n, "已恢复")
	n, err = q.ResumeBotArchivedSchedule(ctx, db.ResumeBotArchivedScheduleParams{ID: "sch_bu", NextRunAt: new(int64(300)), UpdatedAt: 7})
	require.NoError(t, err)
	assert.Zero(t, n, "主人自己暂停的不恢复")
}

// TestM44GateTotals 覆盖账号总上限：默认值、整体替换时带值写入、不带值保留原值；全部 Bot 合计的对外消息与新收件人计数。
func TestM44GateTotals(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")

	put := db.PutGateSettingsParams{Mode: "auto", ToolRules: "[]", UntrustedServers: "[]", QuotaHourly: 100,
		QuotaNewRecipientsDaily: 50, QuotaPerMessage: 50, BulkDeleteThreshold: 10, Identities: "[]", AllowInstructions: "[]",
		BlockInstructions: "[]", UpdatedAt: 2, QuotaTotalHourly: new(int64(40)), QuotaTotalNewRecipientsDaily: new(int64(9))}
	require.NoError(t, q.PutGateSettings(ctx, put))
	g, err := q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 40, g.QuotaTotalHourly)
	assert.EqualValues(t, 9, g.QuotaTotalNewRecipientsDaily)
	put.QuotaTotalHourly, put.QuotaTotalNewRecipientsDaily, put.QuotaHourly = nil, nil, 20
	require.NoError(t, q.PutGateSettings(ctx, put))
	g, err = q.GetGateSettings(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 20, g.QuotaHourly)
	assert.EqualValues(t, 40, g.QuotaTotalHourly, "不带值保留原值")
	assert.EqualValues(t, 9, g.QuotaTotalNewRecipientsDaily)
	put.QuotaTotalHourly = new(int64(0))
	assert.Error(t, q.PutGateSettings(ctx, put), "总上限必须为正")

	for i, b := range []string{"bot_primary", "bot_b", "bot_b"} {
		require.NoError(t, q.InsertGateReview(ctx, db.InsertGateReviewParams{ID: "grv_" + string(rune('a'+i)), BotID: b, ThreadID: "T",
			Surface: "mcp", Target: "mail/send", Fingerprint: "f", Request: "{}", Path: "stage1", Recipients: 1, AuthorizedBy: "[]",
			Outcome: "allowed", Card: "{}", CreatedAt: 100}))
		require.NoError(t, q.InsertGateRecipient(ctx, db.InsertGateRecipientParams{BotID: b, Address: string(rune('a'+i)) + "@x.com", FirstSentAt: 100}))
	}
	out, err := q.CountOutboundSinceAll(ctx, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 3, out)
	one, err := q.CountOutboundSince(ctx, db.CountOutboundSinceParams{BotID: "bot_b", Since: 100})
	require.NoError(t, err)
	assert.EqualValues(t, 2, one)
	nr, err := q.CountNewRecipientsSinceAll(ctx, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 3, nr)
	nr, err = q.CountNewRecipientsSinceAll(ctx, 101)
	require.NoError(t, err)
	assert.Zero(t, nr)
}

// TestM44SearchUsesThreadBot 覆盖搜索口径：主线按它所属 Bot 的 speech_since 判断说话口径。专职 Bot 的主线在它自己的
// speech_since 之后只索引落库的 tell_owner；主 Bot 的主线在主 Bot 的 speech_since 之前仍按正文。
func TestM44SearchUsesThreadBot(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	_, err := s.DB.ExecContext(ctx, `UPDATE bots SET speech_since = CASE id WHEN 'bot_b' THEN 5000 ELSE 9000 END`)
	require.NoError(t, err)
	require.NoError(t, m44Thread(ctx, q, "T-main", "assistant", true, ""))
	require.NoError(t, m44Thread(ctx, q, "T-main-b", "assistant", true, "bot_b"))

	msg := func(thread, id string, ts int64, content any) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": "assistant", "content": content}})
		require.NoError(t, err)
		_, err = q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: thread, File: "s.jsonl", EntryID: id, Type: "message", Ts: &ts, Payload: payload})
		require.NoError(t, err)
	}
	indexed := func(thread, id string) string {
		t.Helper()
		var body string
		err := s.DB.QueryRowContext(ctx, `SELECT f.body FROM search_docs d JOIN search_fts f ON f.rowid = d.id
			WHERE d.thread_id = ? AND d.entry_id = ?`, thread, id).Scan(&body)
		if err == sql.ErrNoRows {
			return ""
		}
		require.NoError(t, err)
		return body
	}
	tell := []map[string]any{
		{"type": "text", "text": "draft musing"},
		{"type": "toolCall", "id": "c1", "name": "tell_owner", "arguments": map[string]any{"text": "told owner"}},
	}

	msg("T-main", "a1", 6000, "primary reply")
	msg("T-main-b", "b1", 6000, tell)
	assert.Equal(t, "primary reply", indexed("T-main", "a1"), "主 Bot 的 speech_since 之前按正文")
	assert.Empty(t, indexed("T-main-b", "b1"), "专职 Bot 的 speech_since 之后：草稿不进索引")

	_, err = q.InsertMainMessage(ctx, db.InsertMainMessageParams{ID: "mmsg_1", ThreadID: "T-main-b", BotID: "bot_b", Text: "told owner",
		Source: "tool", ToolCallID: new("c1"), CreatedAt: 6100, Class: "agreed"})
	require.NoError(t, err)
	assert.Equal(t, "told owner", indexed("T-main-b", "b1"), "落库后按专职 Bot 的口径补进索引")
	require.Equal(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM search_docs`), queryInt(ctx, t, s, `SELECT COUNT(*) FROM search_fts`))
}
