package patrol

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const day = 24 * time.Hour

// env 是一个带模拟时钟的巡视服务与空库。
type env struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	svc     *Service
	now     time.Time
	changed int
	started []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e := &env{t: t, ctx: context.Background(), st: st, now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	e.svc = New(Config{
		Now: func() time.Time { return e.now },
		Redact: func(_ context.Context, s string) (string, int) {
			return strings.ReplaceAll(s, "SECRET", "[redacted]"), 0
		},
		Changed: func() { e.changed++ },
		Started: func(botID string) { e.started = append(e.started, botID) },
	}, st)
	e.exec(`INSERT OR IGNORE INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding)
		VALUES ('bot_primary', '', 1, 1, 1, 1, 'owner', 'shared')`)
	return e
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(e.ctx, q, args...)
	require.NoError(e.t, err)
}

func (e *env) ms(ago time.Duration) int64 { return e.now.Add(-ago).UnixMilli() }

func (e *env) bot(id string) {
	e.exec(`INSERT INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding, short_id)
		VALUES (?, '', 0, 1, 1, 1, 'owner', 'shared', ?)`, id, id)
}

// worker 建一条 bot 派出的工作线程。
func (e *env) worker(id, bot, state string, changedAgo time.Duration, lastMsgAgo *time.Duration) {
	var last any
	if lastMsgAgo != nil {
		last = e.ms(*lastMsgAgo)
	}
	e.exec(`INSERT INTO threads (id, title, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind,
			origin_bot_id, last_message_at)
		VALUES (?, ?, 'auto', ?, ?, 'd', 1, 1, 'work', ?, ?)`, id, "线程 "+id, state, e.ms(changedAgo), bot, last)
}

// pull 建一个 PR 并关联到线程。
func (e *env) pull(thread string, number int64, title, checks string, draft bool, updatedAgo time.Duration) {
	e.exec(`INSERT INTO github_pulls (repo_id, number, repo_full_name, title, state, draft, same_repo, head_ref, head_sha, base_ref,
			author_login, html_url, checks, checks_sha, updated_at)
		VALUES (7, ?, 'acme/app', ?, 'open', ?, 1, 'h', ?, 'main', 'mallory', ?, ?, ?, ?)`,
		number, title, draft, fmt.Sprintf("sha%04d00000", number), fmt.Sprintf("https://github.com/acme/app/pull/%d", number),
		checks, fmt.Sprintf("sha%04d00000", number), e.ms(updatedAgo))
	e.exec(`INSERT INTO thread_pulls (thread_id, repo_id, number, linked_at) VALUES (?, 7, ?, 1)`, thread, number)
}

// run 是定时的一次运行：状态与距今多久。
type run struct {
	status string
	ago    time.Duration
}

// schedule 建一个交给 bot 的定时与它的运行（依次从旧到新）。
func (e *env) schedule(id, bot string, runs ...run) {
	e.exec(`INSERT INTO schedules (id, mode, name, kind, timezone, prompt, created_by, created_at, updated_at, hand_to_assistant, bot_id)
		VALUES (?, 'new_thread', ?, 'manual', 'UTC', 'p', 'user', 1, 1, 1, ?)`, id, "定时 "+id, bot)
	for i, r := range runs {
		e.exec(`INSERT INTO schedule_runs (id, schedule_id, trigger, scheduled_for, started_at, finished_at, status, error)
			VALUES (?, ?, 'schedule', 1, ?, ?, ?, ?)`, fmt.Sprintf("%s_r%d", id, i), id, e.ms(r.ago), e.ms(r.ago), r.status, "boom")
	}
}

func (e *env) open(bot string) []db.BotSuggestion {
	e.t.Helper()
	rows, err := e.st.Q.ListOpenBotSuggestions(e.ctx, bot)
	require.NoError(e.t, err)
	return rows
}

func (e *env) status(id string) string {
	e.t.Helper()
	r, err := e.st.Q.GetBotSuggestion(e.ctx, id)
	require.NoError(e.t, err)
	return r.Status
}

func keyOf(rows []db.BotSuggestion, kind string) *db.BotSuggestion {
	for i := range rows {
		if rows[i].Kind == kind {
			return &rows[i]
		}
	}
	return nil
}

func code(err error) string {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// TestPatrolCandidates 覆盖各候选类别（表驱动）：CI 失败、已绿超过 1 天没合并、线程出错、working 超过 24 小时没有动静、
// 定时最近一次运行失败；以及不该出的（刚绿、草稿、working 有新消息、定时之后又成功、窗口外的失败、别的 Bot、归档线程）。
// 标题与 ask 不含外部文本（PR 标题），why 里的外部文本脱敏。
func TestPatrolCandidates(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.bot("bot_c")
	recent, old := 2*time.Hour, 30*time.Hour
	e.worker("W1", "bot_b", "working", time.Hour, &recent)
	e.pull("W1", 1, "Fix SECRET login", "failure", false, time.Hour)
	e.pull("W1", 2, "Ready one", "success", false, 2*day)
	e.pull("W1", 3, "Just green", "success", false, time.Hour)
	e.pull("W1", 4, "Draft green", "success", true, 3*day)
	e.worker("W2", "bot_b", "error", 5*time.Hour, nil)
	e.worker("W3", "bot_b", "working", 40*time.Hour, &old)
	e.worker("W4", "bot_c", "error", time.Hour, nil)
	e.worker("W5", "bot_b", "error", time.Hour, nil)
	e.exec(`UPDATE threads SET archived_at = 1 WHERE id = 'W5'`)
	e.schedule("sch_f", "bot_b", run{"completed", 3 * day}, run{"failed", 2 * day})
	e.schedule("sch_ok", "bot_b", run{"failed", 3 * day}, run{"completed", 2 * day}, run{"skipped", day})
	e.schedule("sch_old", "bot_b", run{"failed", 8 * day})

	e.svc.Tick(e.ctx)
	got := e.open("bot_b")
	kinds := map[string]int{}
	for _, r := range got {
		kinds[r.Kind]++
	}
	assert.Equal(t, map[string]int{"ci_failed": 1, "pr_ready": 1, "thread_error": 1, "thread_stuck": 1, "schedule_failed": 1}, kinds)
	assert.Positive(t, e.changed)

	cases := []struct {
		kind, key, title, thread, link string
	}{
		{"ci_failed", "pr:7#1:ci:sha000100000", "acme/app#1 的 CI 没过", "W1", "https://github.com/acme/app/pull/1"},
		{"pr_ready", "pr:7#2:ready:sha000200000", "acme/app#2 已绿，超过 1 天没合并", "W1", "https://github.com/acme/app/pull/2"},
		{"thread_error", fmt.Sprintf("thread:W2:error:%d", e.ms(5*time.Hour)), "派出的线程出错了", "W2", ""},
		{"thread_stuck", fmt.Sprintf("thread:W3:stuck:%d", e.ms(40*time.Hour)), "派出的线程超过 24 小时没有动静", "W3", ""},
		{"schedule_failed", "schedule:sch_f:run:sch_f_r1", "定时最近一次运行失败", "", ""},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			r := keyOf(got, c.kind)
			require.NotNil(t, r)
			assert.Equal(t, c.key, r.Key)
			assert.Equal(t, c.title, r.Title)
			assert.Equal(t, c.thread, deref(r.RefThreadID))
			assert.Equal(t, c.link, deref(r.Link))
			assert.NotContains(t, r.Ask, "SECRET")
			assert.NotContains(t, r.Ask, "Fix")
			assert.NotContains(t, r.Title, "Fix")
		})
	}
	ci := keyOf(got, "ci_failed")
	assert.Contains(t, ci.Why, "Fix [redacted] login")
	assert.Contains(t, ci.Why, "mallory")
	assert.Contains(t, keyOf(got, "schedule_failed").Why, "boom")
	other := e.open("bot_c")
	require.Len(t, other, 1, "按 Bot 分开：W4 只算 bot_c 的")
	assert.Equal(t, "W4", deref(other[0].RefThreadID))
}

// TestPatrolCapAndPriority：每个 Bot 最多 5 条 open，按种类优先级占名额；不要了一条后下一轮补上别的，不补被拒的。
func TestPatrolCapAndPriority(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.worker("W1", "bot_b", "idle", time.Hour, nil)
	e.pull("W1", 1, "ready", "success", false, 2*day)
	for n := int64(2); n <= 7; n++ {
		e.pull("W1", n, "red", "failure", false, time.Hour)
	}
	e.svc.Tick(e.ctx)
	got := e.open("bot_b")
	require.Len(t, got, MaxOpen)
	for _, r := range got {
		assert.Equal(t, "ci_failed", r.Kind, "CI 失败优先于已绿待合并")
	}
	_, err := e.svc.Dismiss(e.ctx, "bot_b", got[0].ID)
	require.NoError(t, err)
	e.now = e.now.Add(Every)
	e.svc.Tick(e.ctx)
	again := e.open("bot_b")
	require.Len(t, again, MaxOpen)
	for _, r := range again {
		assert.NotEqual(t, got[0].Key, r.Key)
	}
}

// TestPatrolLifecycle：同键不重复（id 不变）；未满 Every 不跑；被拒的 30 天内不再提、之后可再提；open 满 3 天过期且
// 保留期内不再提；条件消失即过期。
func TestPatrolLifecycle(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.worker("W1", "bot_b", "idle", time.Hour, nil)
	e.pull("W1", 1, "red", "failure", false, time.Hour)

	e.svc.Tick(e.ctx)
	first := e.open("bot_b")
	require.Len(t, first, 1)
	e.now = e.now.Add(Every)
	e.svc.Tick(e.ctx)
	second := e.open("bot_b")
	require.Len(t, second, 1)
	assert.Equal(t, first[0].ID, second[0].ID, "同键不重复")

	t.Run("dismiss", func(t *testing.T) {
		_, err := e.svc.Dismiss(e.ctx, "bot_b", first[0].ID)
		require.NoError(t, err)
		e.now = e.now.Add(Every)
		e.svc.Tick(e.ctx)
		assert.Empty(t, e.open("bot_b"))
		e.now = e.now.Add(29 * day)
		e.svc.Tick(e.ctx)
		assert.Empty(t, e.open("bot_b"), "30 天内不再提")
		e.now = e.now.Add(day + time.Minute)
		e.svc.Tick(e.ctx)
		again := e.open("bot_b")
		require.Len(t, again, 1, "30 天后可再提")
		assert.NotEqual(t, first[0].ID, again[0].ID)
	})

	t.Run("expire after 3 days", func(t *testing.T) {
		cur := e.open("bot_b")
		require.Len(t, cur, 1)
		e.now = e.now.Add(OpenTTL)
		e.changed = 0
		e.svc.Tick(e.ctx)
		assert.Equal(t, "expired", e.status(cur[0].ID))
		assert.Empty(t, e.open("bot_b"), "过期的同键保留期内不再提")
		assert.Positive(t, e.changed)
		e.now = e.now.Add(KeepTTL + time.Minute)
		e.svc.Tick(e.ctx)
		require.Len(t, e.open("bot_b"), 1, "保留期后可再提")
	})

	t.Run("condition gone", func(t *testing.T) {
		cur := e.open("bot_b")
		require.Len(t, cur, 1)
		e.exec(`UPDATE github_pulls SET checks = 'success', updated_at = ? WHERE number = 1`, e.ms(0))
		e.now = e.now.Add(Every)
		e.svc.Tick(e.ctx)
		assert.Equal(t, "expired", e.status(cur[0].ID))
		assert.Empty(t, e.open("bot_b"))
	})
}

// TestPatrolDefaults：专职 Bot 默认开、主 Bot 默认关、没有范围不跑；开关可改、关掉时 open 的建议过期、null 回到默认。
func TestPatrolDefaults(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.bot("bot_empty")
	e.worker("Wb", "bot_b", "error", time.Hour, nil)
	e.worker("Wp", "bot_primary", "error", time.Hour, nil)
	e.svc.Tick(e.ctx)
	assert.Len(t, e.open("bot_b"), 1)
	assert.Empty(t, e.open("bot_primary"), "主 Bot 默认关")

	pb, err := e.svc.Get(e.ctx, "bot_primary")
	require.NoError(t, err)
	assert.False(t, pb.On)
	assert.False(t, pb.Default)
	assert.Nil(t, pb.Custom)
	assert.Nil(t, pb.NextAt)
	assert.Equal(t, 1, pb.Scope.Threads)

	eb, err := e.svc.Get(e.ctx, "bot_empty")
	require.NoError(t, err)
	assert.True(t, eb.On)
	assert.True(t, eb.Default)
	assert.Nil(t, eb.LastRunAt, "没有范围不跑")
	assert.Nil(t, eb.NextAt)

	bb, err := e.svc.Get(e.ctx, "bot_b")
	require.NoError(t, err)
	require.NotNil(t, bb.LastRunAt)
	require.NotNil(t, bb.NextAt)
	assert.Equal(t, e.now.Add(Every).UnixMilli(), *bb.NextAt)
	require.Len(t, bb.Recent, 1)
	assert.NotNil(t, bb.Recent[0].ExpiresAt)

	on, off := true, false
	pb, err = e.svc.Set(e.ctx, "bot_primary", &on)
	require.NoError(t, err)
	assert.True(t, pb.On)
	require.NotNil(t, pb.Custom)
	e.svc.Tick(e.ctx)
	assert.Len(t, e.open("bot_primary"), 1, "主 Bot 打开后跑")

	_, err = e.svc.Set(e.ctx, "bot_b", &off)
	require.NoError(t, err)
	assert.Empty(t, e.open("bot_b"), "关掉时 open 的建议过期")
	_, err = e.svc.RunNow(e.ctx, "bot_b")
	assert.Equal(t, CodeOff, code(err))

	bb, err = e.svc.Set(e.ctx, "bot_b", nil)
	require.NoError(t, err)
	assert.True(t, bb.On)
	assert.Nil(t, bb.Custom)
	_, err = e.svc.RunNow(e.ctx, "bot_b")
	require.NoError(t, err)
	assert.Len(t, e.open("bot_b"), 1, "现在看一眼不等 30 分钟；因巡视关掉而过期的同键照常再提")

	_, err = e.svc.Get(e.ctx, "bot_nope")
	assert.Equal(t, CodeNotFound, code(err))
	e.exec(`UPDATE bots SET archived_at = 1 WHERE id = 'bot_b'`)
	_, err = e.svc.Set(e.ctx, "bot_b", &on)
	assert.Equal(t, CodeArchived, code(err))
}

// TestPatrolStartDismiss：开始只能一次，同一事务写 kind = suggestion 的主线收件（body = ask，专职 Bot 写 bot_id、主 Bot 写
// NULL）并通知 Started；重复开始、开始后不要了 → suggestion_resolved；别的 Bot 的 → not_found；满 3 天未清扫的也不能开始。
func TestPatrolStartDismiss(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.worker("Wb", "bot_b", "error", time.Hour, nil)
	e.worker("Wb2", "bot_b", "error", 2*time.Hour, nil)
	e.worker("Wp", "bot_primary", "error", time.Hour, nil)
	on := true
	_, err := e.svc.Set(e.ctx, "bot_primary", &on)
	require.NoError(t, err)
	e.svc.Tick(e.ctx)
	open := e.open("bot_b")
	require.Len(t, open, 2)
	sg := open[0]

	_, err = e.svc.Start(e.ctx, "bot_primary", sg.ID)
	assert.Equal(t, CodeNotFound, code(err))
	_, err = e.svc.Start(e.ctx, "bot_b", "bsg_nope")
	assert.Equal(t, CodeNotFound, code(err))

	e.changed = 0
	out, err := e.svc.Start(e.ctx, "bot_b", sg.ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.SuggestionAccepted, out.Status)
	assert.NotNil(t, out.ResolvedAt)
	assert.Nil(t, out.ExpiresAt)
	assert.Equal(t, []string{"bot_b"}, e.started)
	assert.Positive(t, e.changed)
	rows, err := e.st.Q.ListPendingAssistantInboxForBot(e.ctx, db.ListPendingAssistantInboxForBotParams{BotID: "bot_b", Until: math.MaxInt64, Lim: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, InboxKind, rows[0].Kind)
	assert.Equal(t, sg.Ask, rows[0].Body)
	assert.Equal(t, sg.Title, rows[0].SourceName)
	assert.Equal(t, sg.ID, rows[0].SourceID)
	assert.Equal(t, deref(sg.RefThreadID), rows[0].ThreadID)
	assert.Equal(t, "bot_b", deref(rows[0].BotID))

	_, err = e.svc.Start(e.ctx, "bot_b", sg.ID)
	assert.Equal(t, CodeResolved, code(err), "只能开始一次")
	_, err = e.svc.Dismiss(e.ctx, "bot_b", sg.ID)
	assert.Equal(t, CodeResolved, code(err))
	assert.Len(t, e.started, 1)

	d, err := e.svc.Dismiss(e.ctx, "bot_b", open[1].ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.SuggestionDismissed, d.Status)
	_, err = e.svc.Dismiss(e.ctx, "bot_b", open[1].ID)
	assert.Equal(t, CodeResolved, code(err))

	p := e.open("bot_primary")
	require.Len(t, p, 1)
	e.now = e.now.Add(OpenTTL)
	_, err = e.svc.Start(e.ctx, "bot_primary", p[0].ID)
	assert.Equal(t, CodeResolved, code(err), "满 3 天即过期，未清扫也不能开始")
	e.now = e.now.Add(-time.Minute)
	_, err = e.svc.Start(e.ctx, "bot_primary", p[0].ID)
	require.NoError(t, err)
	var botID sql.NullString
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT bot_id FROM assistant_inbox WHERE source_id = ?`, p[0].ID).Scan(&botID))
	assert.False(t, botID.Valid, "主 Bot 的收件 bot_id 为 NULL")
}

// TestPatrolItemStale：在做（working / waiting）的事项超过 3 天没动静、且链接里没有活着的线程才出建议；只有事项的 Bot
// 也算有范围（planned 计入范围）。标题只带编号，事项标题只进 why。
func TestPatrolItemStale(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.worker("Wlive", "bot_b", "working", time.Hour, nil)
	e.worker("Wdone", "bot_b", "idle", 5*day, nil)
	e.exec(`UPDATE threads SET archived_at = 1 WHERE id IN ('Wlive', 'Wdone')`)
	item := func(id string, number int, status string, ago time.Duration, link string) {
		e.exec(`INSERT INTO work_items (id, number, bot_id, title, status, created_by, created_at, updated_at, last_activity_at)
			VALUES (?, ?, 'bot_b', ?, ?, 'bot', 1, 1, ?)`, id, number, "Ship SECRET "+id, status, e.ms(ago))
		if link != "" {
			e.exec(`INSERT INTO work_item_links (item_id, kind, ref, added_event) VALUES (?, 'thread', ?, 1)`, id, link)
		}
	}
	item("wit_1", 1, "working", 4*day, "")
	item("wit_2", 2, "working", 4*day, "Wlive")
	item("wit_3", 3, "waiting", 4*day, "Wdone")
	item("wit_4", 4, "working", day, "")
	item("wit_5", 5, "done", 10*day, "")
	item("wit_6", 6, "planned", 10*day, "")

	p, err := e.svc.Get(e.ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, apigen.BotPatrolScope{Items: 5}, p.Scope, "派出的线程都已归档：只剩事项")
	e.svc.Tick(e.ctx)
	got := e.open("bot_b")
	require.Len(t, got, 2)
	assert.Equal(t, fmt.Sprintf("item:wit_1:stale:%d", e.ms(4*day)), got[0].Key)
	assert.Equal(t, "事项 #1 超过 3 天没动静", got[0].Title)
	assert.Equal(t, "/items/1", deref(got[0].Link))
	assert.Contains(t, got[0].Why, "Ship [redacted] wit_1")
	assert.NotContains(t, got[0].Ask, "Ship")
	assert.Equal(t, "事项 #3 超过 3 天没动静", got[1].Title)

	e.exec(`UPDATE work_items SET last_activity_at = ? WHERE id = 'wit_1'`, e.ms(0))
	e.now = e.now.Add(Every)
	e.svc.Tick(e.ctx)
	assert.Equal(t, "expired", e.status(got[0].ID), "有了新动静：条件消失")
}

// TestPatrolPropose：Bot 自己提的建议（kind = bot）——每 24 小时上限（默认 3、可按 Bot 设、0 = 不许提）、同时 open 上限、
// 处理过或已 open 的同标题被挡；不受巡视开关、「不在候选里」与 MaxOpen 影响，只按寿命与归档过期；链接只认站内事项与 https；
// 三段文字截断脱敏；「开始」后主线收件的 body 是它的 ask。
func TestPatrolPropose(t *testing.T) {
	e := newEnv(t)
	propose := func(bot, title string) (apigen.BotSuggestion, error) {
		return e.svc.Propose(e.ctx, bot, Proposal{Title: title, Why: "值得做", Ask: "去做 " + title})
	}

	e.bot("bot_b")
	for _, title := range []string{"甲", "乙", "丙"} {
		out, err := propose("bot_b", title)
		require.NoError(t, err)
		assert.Equal(t, apigen.SuggestionBot, out.Kind)
		assert.NotNil(t, out.ExpiresAt)
	}
	_, err := propose("bot_b", "丁")
	assert.Equal(t, CodeLimit, code(err), "默认每 24 小时 3 条")

	e.bot("bot_c")
	one, zero := 1, 0
	pc, err := e.svc.SetSuggestDaily(e.ctx, "bot_c", &one)
	require.NoError(t, err)
	assert.Equal(t, 1, pc.SuggestDaily)
	assert.Equal(t, DefaultSuggestDaily, pc.SuggestDailyDefault)
	_, err = propose("bot_c", "甲")
	require.NoError(t, err)
	_, err = propose("bot_c", "乙")
	assert.Equal(t, CodeLimit, code(err), "上限设为 1")
	e.bot("bot_d")
	_, err = e.svc.SetSuggestDaily(e.ctx, "bot_d", &zero)
	require.NoError(t, err)
	_, err = propose("bot_d", "甲")
	assert.Equal(t, CodeLimit, code(err), "0 = 不许提")
	bad := 21
	_, err = e.svc.SetSuggestDaily(e.ctx, "bot_d", &bad)
	assert.Equal(t, CodeInvalid, code(err))
	pd, err := e.svc.SetSuggestDaily(e.ctx, "bot_d", nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultSuggestDaily, pd.SuggestDaily, "null 回到默认")

	e.bot("bot_e")
	x, err := propose("bot_e", "Clean Up")
	require.NoError(t, err)
	_, err = e.svc.Dismiss(e.ctx, "bot_e", x.ID)
	require.NoError(t, err)
	_, err = propose("bot_e", "clean up")
	assert.Equal(t, CodeBlocked, code(err), "不要了的同标题不再提（不分大小写）")
	_, err = propose("bot_e", "另一件")
	require.NoError(t, err)
	_, err = propose("bot_e", "另一件")
	assert.Equal(t, CodeBlocked, code(err), "已 open 的同标题")

	// 关掉巡视、没有范围的 Tick 都只过期规则建议。
	e.bot("bot_f")
	e.worker("Wf", "bot_f", "error", time.Hour, nil)
	e.svc.Tick(e.ctx)
	rule := e.open("bot_f")
	require.Len(t, rule, 1)
	own, err := propose("bot_f", "自己提的")
	require.NoError(t, err)
	off := false
	_, err = e.svc.Set(e.ctx, "bot_f", &off)
	require.NoError(t, err)
	assert.Equal(t, "expired", e.status(rule[0].ID))
	assert.Equal(t, "open", e.status(own.ID), "关掉巡视不影响 Bot 自己提的")
	e.now = e.now.Add(Every)
	e.svc.Tick(e.ctx)
	assert.Len(t, e.open("bot_b"), 3, "没有范围的 Tick 不过期 Bot 自己提的")
	assert.Equal(t, "open", e.status(own.ID))

	// RunNow 不让 Bot 自己提的过期，也不让它们占 MaxOpen。
	e.bot("bot_g")
	for _, title := range []string{"甲", "乙", "丙"} {
		_, err := propose("bot_g", title)
		require.NoError(t, err)
	}
	e.worker("Wg", "bot_g", "idle", time.Hour, nil)
	for n := int64(1); n <= 6; n++ {
		e.pull("Wg", n, "red", "failure", false, time.Hour)
	}
	_, err = e.svc.RunNow(e.ctx, "bot_g")
	require.NoError(t, err)
	kinds := map[string]int{}
	for _, r := range e.open("bot_g") {
		kinds[r.Kind]++
	}
	assert.Equal(t, map[string]int{"bot": 3, "ci_failed": MaxOpen}, kinds)

	// 链接与文本。
	e.bot("bot_h")
	for _, link := range []string{"http://example.com/x", "javascript:alert(1)", "/items/x"} {
		_, err := e.svc.Propose(e.ctx, "bot_h", Proposal{Title: "t", Ask: "a", Link: link})
		assert.Equal(t, CodeInvalid, code(err), link)
	}
	_, err = e.svc.Propose(e.ctx, "bot_h", Proposal{Title: "  ", Ask: "a"})
	assert.Equal(t, CodeInvalid, code(err))
	got, err := e.svc.Propose(e.ctx, "bot_h", Proposal{
		Title: "看看\nSECRET 的事", Why: "因为 SECRET", Ask: "第一步 SECRET\n第二步", Link: "/items/12",
	})
	require.NoError(t, err)
	assert.Equal(t, "看看 [redacted] 的事", got.Title)
	assert.Equal(t, "因为 [redacted]", got.Why)
	assert.Equal(t, "第一步 [redacted]\n第二步", got.Ask, "ask 保留换行")
	assert.Equal(t, "/items/12", deref(got.Link))
	_, err = e.svc.Propose(e.ctx, "bot_h", Proposal{Title: "t2", Ask: "a", Link: "https://example.com/x"})
	require.NoError(t, err)

	_, err = e.svc.Start(e.ctx, "bot_h", got.ID)
	require.NoError(t, err)
	rows, err := e.st.Q.ListPendingAssistantInboxForBot(e.ctx, db.ListPendingAssistantInboxForBotParams{BotID: "bot_h", Until: math.MaxInt64, Lim: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, got.Ask, rows[0].Body)

	// 归档的 Bot：Tick 连它自己提的一并过期；再提 → bot_archived。
	e.bot("bot_i")
	arch, err := propose("bot_i", "甲")
	require.NoError(t, err)
	e.exec(`UPDATE bots SET archived_at = 1 WHERE id = 'bot_i'`)
	e.svc.Tick(e.ctx)
	assert.Equal(t, "expired", e.status(arch.ID))
	_, err = propose("bot_i", "乙")
	assert.Equal(t, CodeArchived, code(err))

	// 满 OpenTTL 后 Tick 使其过期。
	e.now = e.now.Add(OpenTTL)
	e.svc.Tick(e.ctx)
	assert.Empty(t, e.open("bot_b"))
	assert.Equal(t, "expired", e.status(own.ID))
}

// TestJobs：主 Bot 默认关、专职 Bot 默认开且有范围时有下次；没有范围或已归档的不算启用 / 不列出。
func TestJobs(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_b")
	e.bot("bot_empty")
	e.bot("bot_gone")
	e.worker("Wb", "bot_b", "error", time.Hour, nil)
	e.worker("Wp", "bot_primary", "error", time.Hour, nil)
	e.exec(`UPDATE bots SET archived_at = 1 WHERE id = 'bot_gone'`)
	e.svc.Tick(e.ctx)

	jobs, err := e.svc.Jobs(e.ctx)
	require.NoError(t, err)
	byID := map[string]apigen.SystemJob{}
	for _, j := range jobs {
		assert.Equal(t, apigen.SystemJobPatrol, j.Kind)
		assert.Equal(t, 1800, *j.EverySeconds)
		assert.Nil(t, j.LastStatus, "巡视不落库每轮的结果")
		byID[j.ID] = j
	}
	assert.Len(t, byID, 3)
	assert.NotContains(t, byID, "patrol:bot_gone")

	p := byID["patrol:bot_primary"]
	assert.False(t, p.Enabled, "主 Bot 默认关")
	assert.Nil(t, p.NextRunAt)
	assert.Equal(t, "bot_primary", *p.BotID)

	assert.False(t, byID["patrol:bot_empty"].Enabled, "没有范围不跑")
	assert.Nil(t, byID["patrol:bot_empty"].NextRunAt)

	b := byID["patrol:bot_b"]
	assert.True(t, b.Enabled)
	require.NotNil(t, b.LastRunAt)
	assert.Equal(t, e.now.UnixMilli(), *b.LastRunAt)
	require.NotNil(t, b.NextRunAt)
	assert.Equal(t, e.now.Add(Every).UnixMilli(), *b.NextRunAt)
}
