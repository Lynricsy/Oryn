package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

func TestReadActivity(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	const id = "T-results"
	require.NoError(t, s.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, Kind: "work", TitleSource: "auto", State: "idle", SessionDir: id}))
	add := func(file, key, parent, typ, payload string) int64 {
		t.Helper()
		p := db.UpsertEntryParams{ThreadID: id, File: file, EntryID: key, Type: typ, Payload: []byte(payload)}
		if parent != "" {
			p.ParentID = &parent
		}
		seq, err := s.Q.UpsertEntry(ctx, p)
		require.NoError(t, err)
		return seq
	}
	message := func(key, parent, role, stop, text string) int64 {
		return add("s.jsonl", key, parent, "message", fmt.Sprintf(`{"message":{"role":%q,"stopReason":%q,"content":%q}}`, role, stop, text))
	}
	read := func(from, end int64, leaf string) Activity {
		t.Helper()
		a, err := ReadActivity(ctx, s.Reader(), id, from, end, &leaf)
		require.NoError(t, err)
		return a
	}
	before := message("old", "", "assistant", "stop", "上次")
	message("u1", "old", "user", "", "先做这个")
	message("u2", "u1", "user", "", "还有这个")
	message("work", "u2", "assistant", "toolUse", "只说了进度")
	message("tool", "work", "toolResult", "", "内部数据")
	first := message("a1", "tool", "assistant", "stop", "第一段")
	add("s/sub.jsonl", "sub", "", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"子会话"}}`)
	lastUser := message("steer", "a1", "user", "", "插一句")
	message("more", "steer", "user", "", "还有")
	message("a2", "more", "assistant", "stop", "第二段")
	add("s.jsonl", "note", "a2", "custom_message", `{"customType":"advisor"}`)
	message("extra", "note", "assistant", "stop", "补充")
	message("aborted", "extra", "assistant", "aborted", "")
	end := message("fork", "old", "assistant", "stop", "被回退的分支")
	message("later", "aborted", "assistant", "stop", "范围外")

	// 叶子晚于 end；只用 end 以前的链路会把 fork 错当成活动分支。
	got := read(before, end, "later")
	assert.Equal(t, "u1", got.FromTurn)
	assert.Equal(t, "steer", got.ToTurn)
	assert.Equal(t, lastUser, got.LastUserSeq)
	assert.Equal(t, "more", got.LastUserID)
	assert.Equal(t, "aborted", got.LastAssistantID)
	assert.Empty(t, got.LastAssistantText)
	assert.True(t, got.Aborted)
	assert.False(t, got.LastFinished)
	assert.True(t, read(before, first, "later").LastFinished)
	assert.False(t, read(before, lastUser, "later").LastFinished, "末条 user 不是已经说完的助手回复")
	assert.Equal(t, []string{"第一段", "第二段", "补充"}, transcript.AnswerTexts(got.Replies))
	require.Len(t, got.Replies, 3)
	assert.False(t, got.Replies[1].Supplement)
	assert.True(t, got.Replies[2].Supplement)
	assert.Empty(t, read(before, first-1, "later").Replies, "没有说完时不能拿工具调用前的进度顶替")
	assert.Empty(t, read(before, end, "").Replies, "已回到根节点")

	for _, tc := range []struct {
		id, role, stop, text string
		finished             bool
	}{
		{"tool-use", "assistant", "toolUse", "先查一下", false},
		{"tool-result", "toolResult", "", "已返回", false},
		{"error", "assistant", "error", "中途出错", false},
		{"blank", "assistant", "stop", "  ", false},
		{"length", "assistant", "length", "截断时的正文", true},
		{"partial", "assistant", "aborted", "中止时的正文", true},
	} {
		seq := message(tc.id, "a1", tc.role, tc.stop, tc.text)
		assert.Equal(t, tc.finished, read(before, seq, tc.id).LastFinished, tc.id)
	}
	failed := add("s.jsonl", "failed", "a1", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"失败","isError":true}}`)
	assert.False(t, read(before, failed, "failed").LastFinished)
	calling := add("s.jsonl", "calling", "a1", "message", `{"message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"查询"},{"type":"toolCall","name":"read"}]}}`)
	assert.False(t, read(before, calling, "calling").LastFinished)
	status := add("s.jsonl", "status", "a1", "custom_message", `{"customType":"advisor-status"}`)
	assert.True(t, read(before, status, "status").LastFinished)
	advisor := add("s.jsonl", "advisor", "status", "custom_message", `{"customType":"advisor"}`)
	assert.False(t, read(before, advisor, "advisor").LastFinished)
	for _, typ := range []string{"reset_boundary", "custom_message"} {
		t.Run(typ, func(t *testing.T) {
			boundary := add("s.jsonl", typ, "a1", typ, `{"customType":"skill-prompt","attribution":"user"}`)
			assert.False(t, read(before, boundary, typ).LastFinished)
			key := "quiet-" + typ
			seq := message(key, typ, "assistant", "stop", "[SILENT]")
			a := read(before, seq, key)
			assert.Empty(t, a.FromTurn)
			assert.Empty(t, a.ToTurn)
			assert.Zero(t, a.LastUserSeq)
			assert.Equal(t, "[SILENT]", a.LastAssistantText)
			assert.True(t, a.LastFinished)
			assert.Equal(t, []string{"第一段", "[SILENT]"}, transcript.AnswerTexts(a.Replies))
		})
	}

	// 换会话文件后旧文件才补齐：按分支拼接顺序交出，不能按入库顺序重排。
	next := add("b.jsonl", "b1", "", "message", `{"message":{"role":"user","content":"新问题"}}`)
	add("b.jsonl", "b2", "b1", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"新文件"}}`)
	last := message("late", "later", "assistant", "stop", "旧文件晚到的答复")
	a := read(next-1, last, "late")
	assert.Equal(t, []string{"旧文件晚到的答复", "新文件"}, transcript.AnswerTexts(a.Replies))
	assert.Equal(t, "b2", a.LastAssistantID)
	assert.Empty(t, a.FromTurn, "起点认不出，不能只算新文件的改动")
	assert.Empty(t, a.ToTurn)
}

func TestReadActivityBranchBoundary(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	seedThreadResults(t, s, 1, 1)
	// 重写时旧条目可能指向后补的父节点。只读窗口内的链会遗漏跨界后又折回的父节点。
	_, err := s.DB.ExecContext(ctx, `INSERT INTO entries (thread_id, seq, file, entry_id, parent_id, type, payload) VALUES
		('T-1',1,'s.jsonl','old','backfill','custom','{}'),
		('T-1',2,'s.jsonl','backfill',NULL,'message','{"message":{"role":"assistant","stopReason":"stop","content":"补录"}}'),
		('T-1',3,'s.jsonl','leaf','old','message','{"message":{"role":"assistant","stopReason":"stop","content":"答复"}}'),
		('T-1',4,'s.jsonl','other',NULL,'message','{"message":{"role":"assistant","stopReason":"stop","content":"旁支"}}'),
		('T-1',5,'s.jsonl','usage','other','model_usage','{"activeLeafId":"leaf"}')`)
	require.NoError(t, err)
	for _, tc := range []struct {
		leaf *string
		want []string
	}{
		{new("leaf"), []string{"补录", "答复"}},
		{new("old"), []string{"补录"}},
		{new("other"), []string{"旁支"}},
		{nil, []string{"补录", "答复"}},
	} {
		a, err := ReadActivity(ctx, s.Reader(), "T-1", 1, 4, tc.leaf)
		require.NoError(t, err)
		assert.Equal(t, tc.want, transcript.AnswerTexts(a.Replies))
	}
}

// 窗口前的历史不应随每批新消息重读；同时核对正文，不能靠漏掉跨界后的链路来省查询。
type activityPlanner struct {
	*planner
	plans []string
}

func (p *activityPlanner) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := p.planner.QueryContext(ctx, query, args...)
	p.plans = append(p.plans, p.plan)
	return rows, err
}

func TestReadActivityRangePlan(t *testing.T) {
	s := openTemp(t, t.TempDir())
	leaf := seedActivityHistory(t, s, 24)
	p := &activityPlanner{planner: &planner{DB: s.ReadDB, t: t}}
	a, err := ReadActivity(t.Context(), db.New(p), "T-1", 20, 22, &leaf)
	require.NoError(t, err)
	require.Equal(t, []string{"答复22"}, transcript.AnswerTexts(a.Replies))
	for _, plan := range p.plans {
		require.Regexp(t, `thread_id=\? AND seq[>=]\?`, plan, "只应按范围查链路或按主键取正文")
		t.Log(plan)
	}
}

// 每轮一问一答，只取最后四轮。使用独立临时库，保留实际入库触发器和索引。
func seedActivityHistory(t testing.TB, s *Store, total int) string {
	t.Helper()
	ctx := t.Context()
	seedThreadResults(t, s, 1, 1)
	_, err := s.DB.ExecContext(ctx, `WITH RECURSIVE nums(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM nums WHERE n < ?
	) INSERT INTO entries(thread_id, seq, file, entry_id, parent_id, type, payload)
	SELECT 'T-1', n, 's.jsonl', 'm'||n, CASE WHEN n>1 THEN 'm'||(n-1) END, 'message',
		CAST(CASE WHEN n%2=1 THEN '{"message":{"role":"user","content":"问题"}}'
		ELSE '{"message":{"role":"assistant","stopReason":"stop","content":"答复'||n||'"}}' END AS BLOB)
	FROM nums`, total)
	require.NoError(t, err)
	leaf := "m" + strconv.Itoa(total)
	_, err = s.DB.ExecContext(ctx, `UPDATE threads SET leaf_entry_id=? WHERE id='T-1'`, leaf)
	require.NoError(t, err)
	_, err = s.DB.ExecContext(ctx, `UPDATE thread_results SET from_seq=?,end_seq=? WHERE thread_id='T-1'`, total-8, total)
	require.NoError(t, err)
	return leaf
}

func BenchmarkThreadResultHistory(b *testing.B) {
	for _, n := range []int{30000, 100000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			ctx := b.Context()
			s, err := Open(ctx, b.TempDir())
			require.NoError(b, err)
			b.Cleanup(func() { _ = s.Close() })
			leaf := seedActivityHistory(b, s, n)
			b.Run("GetThreadResult", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					r, err := s.GetThreadResult(ctx, "T-1")
					if err != nil || len(r.Replies) != 4 || r.Replies[3].EntryID != leaf {
						b.Fatalf("读取详情：%v，错误 %v", r.Replies, err)
					}
				}
			})
			b.Run("ReadActivity", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					a, err := ReadActivity(ctx, s.Reader(), "T-1", int64(n-8), int64(n), &leaf)
					if err != nil || len(a.Replies) != 4 || a.LastAssistantID != leaf {
						b.Fatalf("读取活动：%v，错误 %v", a.Replies, err)
					}
				}
			})
		})
	}
}

func seedThreadResults(t testing.TB, s *Store, total, unread int) {
	t.Helper()
	_, err := s.DB.ExecContext(t.Context(), `WITH RECURSIVE nums(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM nums WHERE n < ?
	) INSERT INTO threads (id, state, state_changed_at, session_dir, unread, created_at, updated_at)
	SELECT 'T-'||n, 'idle', n, '/s/'||n, n <= ?, n, n FROM nums`, total, unread)
	require.NoError(t, err)
	_, err = s.DB.ExecContext(t.Context(), `INSERT INTO thread_results
		(thread_id, outcome, finished_at, from_seq, end_seq, excerpt, changes_state, changes, files)
		SELECT id, 'completed', updated_at, 0, 1, '结论', 'ready',
		'{"files":1,"additions":5,"deletions":1}', '[{"path":"f","binary":false,"status":"modified"}]' FROM threads`)
	require.NoError(t, err)
}

func TestListThreadResultsPlan(t *testing.T) {
	s := openTemp(t, t.TempDir())
	seedThreadResults(t, s, 4000, 40)
	p := &planner{DB: s.ReadDB, t: t}
	rows, err := p.QueryContext(t.Context(), listThreadResultsSQL)
	require.NoError(t, err)
	require.NoError(t, rows.Close())
	require.Contains(t, p.plan, "threads_result_inbox")
	require.Contains(t, p.plan, "SEARCH r USING INDEX")
	require.NotContains(t, p.plan, "SCAN r")
	t.Log(p.plan)
	got, err := s.ListThreadResults(t.Context())
	require.NoError(t, err)
	require.Len(t, got, 40)
}

func TestListThreadResultsLimit(t *testing.T) {
	s := openTemp(t, t.TempDir())
	seedThreadResults(t, s, 502, 501)
	got, err := s.ListThreadResults(t.Context())
	require.NoError(t, err)
	require.Len(t, got, 500)
	for i, result := range got {
		require.Equal(t, fmt.Sprintf("T-%d", 501-i), result.ThreadID)
	}
}

func BenchmarkListThreadResults(b *testing.B) {
	ctx := b.Context()
	s, err := Open(ctx, b.TempDir())
	require.NoError(b, err)
	b.Cleanup(func() { _ = s.Close() })
	seedThreadResults(b, s, 4000, 40)
	rows, err := s.ReadDB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+listThreadResultsSQL)
	require.NoError(b, err)
	defer rows.Close()
	for rows.Next() {
		var id, parent, aux int
		var detail string
		require.NoError(b, rows.Scan(&id, &parent, &aux, &detail))
		b.Log(detail)
	}
	require.NoError(b, rows.Err())
	b.ReportAllocs()
	for b.Loop() {
		got, err := s.ListThreadResults(ctx)
		if err != nil || len(got) != 40 {
			b.Fatalf("读取结果：%d 条，错误 %v", len(got), err)
		}
	}
}
