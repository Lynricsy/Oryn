package store

import (
	"context"
	"database/sql"
	"io/fs"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// m47Phrase 追加一条常用语（key 取小写原文），返回插入的行。
func m47Phrase(ctx context.Context, t *testing.T, q *db.Queries, id, text string, now int64) db.ComposerPhrase {
	t.Helper()
	p, err := q.InsertComposerPhrase(ctx, db.InsertComposerPhraseParams{ID: id, Text: text, Key: strings.ToLower(text), Now: now})
	require.NoError(t, err)
	return p
}

// m47PhraseIDs 按列表顺序返回常用语 id。
func m47PhraseIDs(ctx context.Context, t *testing.T, q *db.Queries) []string {
	t.Helper()
	ps, err := q.ListComposerPhrases(ctx)
	require.NoError(t, err)
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	return ids
}

// m47Habits 按 key 返回一个 scope 的全部习惯。
func m47Habits(ctx context.Context, t *testing.T, q *db.Queries, scope string) map[string]db.ComposerHabit {
	t.Helper()
	hs, err := q.ListComposerHabits(ctx, scope)
	require.NoError(t, err)
	out := make(map[string]db.ComposerHabit, len(hs))
	for _, h := range hs {
		out[h.Key] = h
	}
	return out
}

// TestM47MigrationReplay 覆盖 0109：Up 建四张表与索引、给 owner 加两个开关（缺省开）；Down 全部删掉、结构退回 0108；
// 再 Up 可重放。
func TestM47MigrationReplay(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	objects := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('composer_phrases', 'composer_habits',
			'composer_pending', 'bot_imports', 'composer_phrases_position', 'composer_habits_seen', 'bot_imports_bot')`)
	}
	ownerCols := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info('owner')
			WHERE name IN ('composer_learning', 'composer_phrases_enabled')`)
	}
	assert.Equal(t, 7, objects())
	assert.Equal(t, 2, ownerCols())

	require.NoError(t, s.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	m44Bot(ctx, t, s.Q, "bot_b")
	m47Phrase(ctx, t, s.Q, "phr_1", "收到", 1)
	require.NoError(t, s.Q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: "researcher", BotID: "bot_b", Generation: 1, Digests: `{}`, Now: 1}))

	downTo(ctx, t, p, 108)
	assert.Zero(t, objects(), "Down 删掉表与索引")
	assert.Zero(t, ownerCols(), "Down 删掉 owner 的两个开关")
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM owner`), "owner 行保留")
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM bots WHERE id = 'bot_b'`), "bots 不受影响")

	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 7, objects())
	assert.Equal(t, 2, ownerCols(), "再 Up 可重放")
	set, err := s.Q.GetOwnerComposerSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, db.GetOwnerComposerSettingsRow{ComposerLearning: 1, ComposerPhrasesEnabled: 1}, set, "已有 owner 行取缺省值")
	m47Phrase(ctx, t, s.Q, "phr_1", "收到", 1)
}

// TestM47Checks 覆盖列上的 CHECK 与约束：常用语长度（按字符计）与 key 唯一、position 非负；习惯与 pending 的 scope 形状、
// 计数非负、长度；pending 只收 JSON 数组；bot_imports 引用 bots、generation 从 1 起、digests 是 JSON；owner 开关只取 0 / 1。
func TestM47Checks(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	exec := func(stmt string) error {
		_, err := s.DB.ExecContext(ctx, stmt)
		return err
	}

	ins := func(id, text, key string) error {
		_, err := q.InsertComposerPhrase(ctx, db.InsertComposerPhraseParams{ID: id, Text: text, Key: key, Now: 1})
		return err
	}
	require.NoError(t, ins("phr_1", strings.Repeat("好", 120), "a"), "120 字以内")
	assert.Error(t, ins("phr_2", strings.Repeat("好", 121), "b"), "至多 120 字")
	assert.Error(t, ins("phr_2", "", "b"), "不能为空")
	assert.Error(t, ins("phr_2", "x", ""), "key 不能为空")
	assert.Error(t, ins("phr_2", "A", "a"), "key 唯一")
	assert.Error(t, ins("phr_1", "y", "y"), "id 唯一")
	assert.Error(t, exec(`UPDATE composer_phrases SET position = -1`), "position 非负")

	habit := func(scope, key, text string) error {
		return q.UpsertComposerHabit(ctx, db.UpsertComposerHabitParams{Scope: scope, Key: key, Text: text, SeenAt: 1})
	}
	require.NoError(t, habit("owner", "k", "k"))
	require.NoError(t, habit("bot:bot_b", "k", "k"))
	require.NoError(t, habit("project:prj_1", "k", "k"))
	for _, bad := range []string{"", "bot:", "project:", "BOT:x", "thread:x", "owner:x"} {
		assert.Error(t, habit(bad, "k", "k"), "scope %q", bad)
	}
	assert.Error(t, habit("owner", "", "k"), "key 不能为空")
	assert.Error(t, habit("owner", "x", ""), "text 不能为空")
	assert.Error(t, habit("owner", "x", strings.Repeat("好", 121)), "text 至多 120 字")
	assert.Error(t, exec(`UPDATE composer_habits SET count = 0`), "count 从 1 起")
	for _, col := range []string{"shown", "taps", "ignores"} {
		assert.Error(t, exec(`UPDATE composer_habits SET `+col+` = -1`), col)
	}

	pend := func(scope, shown string) error {
		return q.UpsertComposerPending(ctx, db.UpsertComposerPendingParams{Scope: scope, Shown: shown, CreatedAt: 1})
	}
	require.NoError(t, pend("owner", `["a","b"]`))
	assert.Error(t, pend("owner", `{"a":1}`), "shown 是 JSON 数组")
	assert.Error(t, pend("owner", `[`), "shown 是合法 JSON")
	assert.Error(t, pend("room:x", `[]`), "scope 形状")

	m44Bot(ctx, t, q, "bot_b")
	imp := func(key, bot string, gen int64, digests string) error {
		return q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: key, BotID: bot, Generation: gen, Digests: digests, Now: 1})
	}
	require.NoError(t, imp("writer", "bot_b", 1, `{"skills":[]}`))
	assert.Error(t, imp("other", "bot_none", 1, `{}`), "bot_id 引用 bots")
	assert.Error(t, imp("other", "bot_b", 0, `{}`), "generation 从 1 起")
	assert.Error(t, imp("other", "bot_b", 1, `nope`), "digests 是合法 JSON")
	assert.Error(t, imp("", "bot_b", 1, `{}`), "source_key 不能为空")
	assert.Error(t, exec(`DELETE FROM bots WHERE id = 'bot_b'`), "被台账引用的 Bot 不能删（不级联）")

	require.NoError(t, q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	assert.Error(t, exec(`UPDATE owner SET composer_learning = 2`))
	assert.Error(t, exec(`UPDATE owner SET composer_phrases_enabled = -1`))
}

// TestM47Settings 覆盖主人开关的读写：没有 owner 时读不到、写 0 行；有 owner 时缺省开、可整体改写。
func TestM47Settings(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	_, err := q.GetOwnerComposerSettings(ctx)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	n, err := q.SetOwnerComposerSettings(ctx, db.SetOwnerComposerSettingsParams{ComposerLearning: 0, ComposerPhrasesEnabled: 0})
	require.NoError(t, err)
	assert.Zero(t, n)

	require.NoError(t, q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	set, err := q.GetOwnerComposerSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, db.GetOwnerComposerSettingsRow{ComposerLearning: 1, ComposerPhrasesEnabled: 1}, set)
	n, err = q.SetOwnerComposerSettings(ctx, db.SetOwnerComposerSettingsParams{ComposerLearning: 0, ComposerPhrasesEnabled: 1})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	set, err = q.GetOwnerComposerSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, db.GetOwnerComposerSettingsRow{ComposerLearning: 0, ComposerPhrasesEnabled: 1}, set)
}

// TestM47Phrases 覆盖常用语：追加到末尾、按 key 查重、计数、改文本、删除后再追加仍在末尾、在事务里整体重排。
func TestM47Phrases(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	first := m47Phrase(ctx, t, q, "phr_a", "收到", 10)
	assert.Equal(t, db.ComposerPhrase{ID: "phr_a", Text: "收到", Key: "收到", Position: 0, CreatedAt: 10, UpdatedAt: 10}, first, "空表从 0 起")
	assert.EqualValues(t, 1, m47Phrase(ctx, t, q, "phr_b", "Thanks", 11).Position)
	assert.EqualValues(t, 2, m47Phrase(ctx, t, q, "phr_c", "继续", 12).Position)
	assert.Equal(t, []string{"phr_a", "phr_b", "phr_c"}, m47PhraseIDs(ctx, t, q))

	n, err := q.CountComposerPhrases(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)
	dup, err := q.GetComposerPhraseByKey(ctx, "thanks")
	require.NoError(t, err)
	assert.Equal(t, "phr_b", dup.ID)
	_, err = q.GetComposerPhraseByKey(ctx, "nope")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	rows, err := q.UpdateComposerPhraseText(ctx, db.UpdateComposerPhraseTextParams{ID: "phr_b", Text: "Thank you", Key: "thank you", UpdatedAt: 20})
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	b, err := q.GetComposerPhrase(ctx, "phr_b")
	require.NoError(t, err)
	assert.Equal(t, db.ComposerPhrase{ID: "phr_b", Text: "Thank you", Key: "thank you", Position: 1, CreatedAt: 11, UpdatedAt: 20}, b)
	_, err = q.UpdateComposerPhraseText(ctx, db.UpdateComposerPhraseTextParams{ID: "phr_a", Text: "继续", Key: "继续", UpdatedAt: 20})
	assert.Error(t, err, "改成已有的 key 被唯一约束挡下")
	rows, err = q.UpdateComposerPhraseText(ctx, db.UpdateComposerPhraseTextParams{ID: "phr_none", Text: "x", Key: "x", UpdatedAt: 20})
	require.NoError(t, err)
	assert.Zero(t, rows)

	rows, err = q.DeleteComposerPhrase(ctx, "phr_c")
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	rows, err = q.DeleteComposerPhrase(ctx, "phr_c")
	require.NoError(t, err)
	assert.Zero(t, rows)
	assert.EqualValues(t, 2, m47Phrase(ctx, t, q, "phr_d", "好的", 13).Position, "接在当前最大 position 之后")

	// 整体重排：在一个事务里逐条写 position，中途的重复 position 不冲突。
	order := []string{"phr_d", "phr_a", "phr_b"}
	require.NoError(t, s.Tx(ctx, func(q *db.Queries) error {
		for i, id := range order {
			n, err := q.SetComposerPhrasePosition(ctx, db.SetComposerPhrasePositionParams{ID: id, Position: int64(i), UpdatedAt: 30})
			if err != nil {
				return err
			}
			require.EqualValues(t, 1, n)
		}
		return nil
	}))
	assert.Equal(t, order, m47PhraseIDs(ctx, t, q))
	assert.EqualValues(t, 3, m47Phrase(ctx, t, q, "phr_e", "再见", 31).Position)
	rows, err = q.SetComposerPhrasePosition(ctx, db.SetComposerPhrasePositionParams{ID: "phr_none", Position: 0, UpdatedAt: 30})
	require.NoError(t, err)
	assert.Zero(t, rows)
}

// TestM47Habits 覆盖习惯：upsert 计数（count + 1、取最新原文、last_seen_at 不回退）、按 key 批量加展示 / 接受 / 忽略、
// 按 key 批删、按时刻过期、按 scope 前缀删（按字面比较，不当通配）、清空。
func TestM47Habits(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	up := func(scope, key, text string, at int64) {
		t.Helper()
		require.NoError(t, q.UpsertComposerHabit(ctx, db.UpsertComposerHabitParams{Scope: scope, Key: key, Text: text, SeenAt: at}))
	}
	up("owner", "继续", "继续", 100)
	up("owner", "继续", "继续。", 200)
	up("owner", "继续", "继续！", 150)
	up("owner", "ok", "OK", 50)
	up("bot:bot_b", "继续", "继续", 300)

	hs := m47Habits(ctx, t, q, "owner")
	require.Len(t, hs, 2)
	assert.Equal(t, db.ComposerHabit{Scope: "owner", Key: "继续", Text: "继续！", Count: 3, LastSeenAt: 200}, hs["继续"],
		"计数累加、原文取最近一次写入、last_seen_at 不回退")
	assert.Equal(t, db.ComposerHabit{Scope: "owner", Key: "ok", Text: "OK", Count: 1, LastSeenAt: 50}, hs["ok"])
	assert.Len(t, m47Habits(ctx, t, q, "bot:bot_b"), 1, "scope 之间互不影响")

	stats := func(scope string, shown, taps, ignores int64, keys ...string) int64 {
		t.Helper()
		n, err := q.AddComposerHabitStats(ctx, db.AddComposerHabitStatsParams{Scope: scope, Shown: shown, Taps: taps, Ignores: ignores, Keys: keys})
		require.NoError(t, err)
		return n
	}
	assert.EqualValues(t, 2, stats("owner", 1, 0, 0, "继续", "ok", "missing"))
	assert.EqualValues(t, 1, stats("owner", 0, 1, 0, "继续"))
	assert.EqualValues(t, 1, stats("owner", 0, 0, 2, "ok"))
	assert.Zero(t, stats("owner", 1, 1, 1, "missing"))
	hs = m47Habits(ctx, t, q, "owner")
	assert.Equal(t, [3]int64{1, 1, 0}, [3]int64{hs["继续"].Shown, hs["继续"].Taps, hs["继续"].Ignores})
	assert.Equal(t, [3]int64{1, 0, 2}, [3]int64{hs["ok"].Shown, hs["ok"].Taps, hs["ok"].Ignores})
	assert.Zero(t, m47Habits(ctx, t, q, "bot:bot_b")["继续"].Shown, "只加给定 scope 的")
	up("owner", "继续", "继续", 210)
	assert.EqualValues(t, 1, m47Habits(ctx, t, q, "owner")["继续"].Taps, "upsert 不动展示 / 接受 / 忽略计数")

	n, err := q.DeleteComposerHabits(ctx, db.DeleteComposerHabitsParams{Scope: "owner", Keys: []string{"ok", "继续"}})
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.Empty(t, m47Habits(ctx, t, q, "owner"))
	assert.Len(t, m47Habits(ctx, t, q, "bot:bot_b"), 1, "批删只动给定 scope")

	// 过期：严格早于截止时刻的删掉。
	up("owner", "old", "old", 10)
	up("owner", "edge", "edge", 20)
	n, err = q.DeleteComposerHabitsSeenBefore(ctx, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.Contains(t, m47Habits(ctx, t, q, "owner"), "edge")
	assert.NotContains(t, m47Habits(ctx, t, q, "owner"), "old")

	// 前缀：'project:prj_1' 不误删 'project:prjX1'（_ 不当通配），'bot:' 删掉所有 Bot 组。
	up("project:prj_1", "a", "a", 400)
	up("project:prjX1", "a", "a", 400)
	up("bot:bot_c", "a", "a", 400)
	n, err = q.DeleteComposerHabitsByScopePrefix(ctx, "project:prj_1")
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.Len(t, m47Habits(ctx, t, q, "project:prjX1"), 1)
	n, err = q.DeleteComposerHabitsByScopePrefix(ctx, "bot:")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.Equal(t, 2, queryInt(ctx, t, s, `SELECT COUNT(*) FROM composer_habits`))

	n, err = q.ClearComposerHabits(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM composer_habits`))
}

// TestM47Pending 覆盖最近一次展示：upsert 覆盖旧值、取出即删（再取为空）、按 scope 隔离、清空。
func TestM47Pending(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	put := func(scope, shown string, at int64) {
		t.Helper()
		require.NoError(t, q.UpsertComposerPending(ctx, db.UpsertComposerPendingParams{Scope: scope, Shown: shown, CreatedAt: at}))
	}
	put("owner", `["a"]`, 1)
	put("owner", `["b","c"]`, 2)
	put("bot:bot_b", `["x"]`, 3)

	got, err := q.TakeComposerPending(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, db.TakeComposerPendingRow{Shown: `["b","c"]`, CreatedAt: 2}, got, "后写的覆盖先写的")
	_, err = q.TakeComposerPending(ctx, "owner")
	assert.ErrorIs(t, err, sql.ErrNoRows, "取出即删")
	_, err = q.TakeComposerPending(ctx, "project:prj_1")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	put("owner", `[]`, 4)
	n, err := q.ClearComposerPending(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	_, err = q.TakeComposerPending(ctx, "bot:bot_b")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// TestM47BotImports 覆盖导入台账：取不到、首次写入、再导入改写 Bot / generation / digests 且保留 created_at、按 Bot 列出。
func TestM47BotImports(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	m44Bot(ctx, t, q, "bot_c")

	_, err := q.GetBotImport(ctx, "researcher")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: "researcher", BotID: "bot_b", Generation: 1,
		Digests: `{"skills":["d1"]}`, Now: 10}))
	require.NoError(t, q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: "writer", BotID: "bot_b", Generation: 1,
		Digests: `{}`, Now: 11}))
	got, err := q.GetBotImport(ctx, "researcher")
	require.NoError(t, err)
	assert.Equal(t, db.BotImport{SourceKey: "researcher", BotID: "bot_b", Generation: 1, Digests: `{"skills":["d1"]}`, CreatedAt: 10, UpdatedAt: 10}, got)

	require.NoError(t, q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: "researcher", BotID: "bot_c", Generation: 2,
		Digests: `{"skills":["d1","d2"]}`, Now: 20}))
	got, err = q.GetBotImport(ctx, "researcher")
	require.NoError(t, err)
	assert.Equal(t, db.BotImport{SourceKey: "researcher", BotID: "bot_c", Generation: 2, Digests: `{"skills":["d1","d2"]}`, CreatedAt: 10, UpdatedAt: 20},
		got, "再导入改写指向与摘要，保留 created_at")

	byB, err := q.ListBotImportsByBot(ctx, "bot_b")
	require.NoError(t, err)
	require.Len(t, byB, 1)
	assert.Equal(t, "writer", byB[0].SourceKey)
	byC, err := q.ListBotImportsByBot(ctx, "bot_c")
	require.NoError(t, err)
	require.Len(t, byC, 1)
	assert.Equal(t, "researcher", byC[0].SourceKey)
	none, err := q.ListBotImportsByBot(ctx, "bot_none")
	require.NoError(t, err)
	assert.Empty(t, none)
}
