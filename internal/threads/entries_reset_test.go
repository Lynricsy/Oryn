package threads

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/sessiondigest"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 端到端的复制与故障恢复见 internal/orbdrt/replication_test.go；这里只测那里触发不了的两件事。

// entries.reset 到达时线程还没载入内存、读线程又失败：这次重置连记都没处记，从 0 开始的重发仍要补做它。
func TestResetSurvivesThreadLoadFailure(t *testing.T) {
	e := newFactsEnv(t)
	const tid, file = "T-1", "s.jsonl"
	e.thread(tid, threadOpt{})
	e.appendLines(tid, file, factUserLine("old1", "", 1000), factUserLine("old2", "old1", 2000))

	th := e.s.threads[tid]
	e.s.forget(tid)
	restore := storetest.Break(t, e.st, "threads")
	e.reset(tid, file)
	restore()
	e.s.threads[tid] = th // 夹具只在内存里记着线程属于哪个 orb

	want := []string{factUserLine("new1", "", 3000), factUserLine("new2", "new1", 4000), factUserLine("new3", "new2", 5000)}
	e.appendLines(tid, file, want...)
	e.resetDone(tid, file)
	assert.Equal(t, want, e.rows(`SELECT payload FROM entries WHERE thread_id = ? AND file = ? ORDER BY seq`, tid, file))
}

// 重写插入条目时，其后的旧条目换用新 seq：用量、工具调用与回合各仍只计一次，且挂在条目现在的 seq 上；
// 已有的用户消息不会再当作新消息上报。
func TestRewriteInsertMovesFacts(t *testing.T) {
	e := newFactsEnv(t)
	const tid, file = "T-1", "s.jsonl"
	e.thread(tid, threadOpt{})
	obs := &msgObserver{}
	e.s.AddObserver(obs)
	head := factUserLine("u1", "", 1000)
	rest := []string{asstLine("a1", "u1", 2000, 10, 0.5, "stop"), toolLine("t1", "a1", 3000, false), factUserLine("u2", "t1", 4000)}
	e.appendLines(tid, file, append([]string{head}, rest...)...)
	facts := func(table string) []string {
		return e.rows(`SELECT e.entry_id, count(*) FROM ` + table + ` f LEFT JOIN entries e ON e.thread_id = f.thread_id AND e.seq = f.entry_seq GROUP BY f.entry_seq ORDER BY f.entry_seq`)
	}
	before := [][]string{facts("usage_records"), facts("tool_calls"), facts("turns")}
	require.Equal(t, [][]string{{"a1|1"}, {"t1|1"}, {"u1|1", "u2|1"}}, before)
	obs.msgs = nil

	want := append([]string{head, asstLine("a0", "u1", 1500, 0, 0, "")}, rest...)
	e.rewrite(tid, file, want...)
	assert.Equal(t, want, e.rows(`SELECT payload FROM entries ORDER BY seq`))
	assert.Subset(t, facts("usage_records"), before[0])
	assert.Equal(t, before[1], facts("tool_calls"))
	assert.Equal(t, before[2], facts("turns"))
	assert.Empty(t, obs.msgs)
}

// 重复的 reset_done（没有进行中的重发）不改动条目。
func TestStrayResetDoneIsIgnored(t *testing.T) {
	e := newFactsEnv(t)
	const tid, file = "T-1", "s.jsonl"
	e.thread(tid, threadOpt{})
	want := []string{factUserLine("u1", "", 1000)}
	e.appendLines(tid, file, want...)
	e.resetDone(tid, file)
	assert.Equal(t, want, e.rows(`SELECT payload FROM entries ORDER BY seq`))
	raw, _ := json.Marshal(apigen.LinkCtlEntriesCursorsParams{ThreadID: tid})
	res, err := e.s.onCursors(e.ctx, factsOrb, raw)
	require.NoError(t, err)
	digest := sessiondigest.New()
	digest.Add([]byte(want[0]))
	assert.Equal(t, []apigen.LinkCtlEntryCursor{{File: file, Offset: e.offsets[tid+"\x00"+file], Digest: new(digest.Sum())}}, res.(apigen.LinkCtlEntriesCursorsResult).Cursors)
}

// 同一文件的首批重复到达（新旧连接交接、应答丢失）不是重写：照旧要求从游标续传，不重置。
func TestDuplicateFirstBatchIsNotARewrite(t *testing.T) {
	e := newFactsEnv(t)
	const tid, file = "T-1", "s.jsonl"
	e.thread(tid, threadOpt{})
	first, second := factUserLine("u1", "", 1000), factUserLine("u2", "u1", 2000)
	e.appendLines(tid, file, first)
	e.appendLines(tid, file, second)
	raw, _ := json.Marshal(apigen.LinkCtlEntriesAppendParams{ThreadID: tid, File: file, EndOffset: int64(len(first) + 1), Lines: []string{first}})
	res, err := e.s.onAppend(e.ctx, factsOrb, raw)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlEntriesAppendResult{Offset: e.offsets[tid+"\x00"+file]}, res)
	assert.Equal(t, []string{first + "|0", second + "|0"}, e.rows(`SELECT payload, stale FROM entries ORDER BY seq`))
}

// 重写后的文件还没有完整的行：reset 失败后直接来的 reset_done 补做重置并删掉旧条目，之后照常从 0 追加。
func TestResetDoneRedoesFailedReset(t *testing.T) {
	e := newFactsEnv(t)
	const tid, file = "T-1", "s.jsonl"
	e.thread(tid, threadOpt{})
	e.appendLines(tid, file, factUserLine("old1", "", 1000))
	restore := storetest.Break(t, e.st, "entries")
	e.reset(tid, file)
	restore()
	e.resetDone(tid, file)
	assert.Empty(t, e.rows(`SELECT payload FROM entries`))
	want := factUserLine("new1", "", 2000)
	e.appendLines(tid, file, want)
	assert.Equal(t, []string{want}, e.rows(`SELECT payload FROM entries`))
}

// finishEnv 停在「内容已全部重发、只有 reset_done 的收尾写不进库」：旧条目 old1 仍在。restore 让库恢复可写。
func finishEnv(t *testing.T) (e *factsEnv, restore func()) {
	t.Helper()
	e = newFactsEnv(t)
	e.thread("T-1", threadOpt{})
	e.appendLines("T-1", "s.jsonl", factUserLine("old1", "", 1000))
	e.reset("T-1", "s.jsonl")
	e.appendLines("T-1", "s.jsonl", factUserLine("new1", "", 2000))
	exec := func(q string) {
		_, err := e.st.DB.Exec(q)
		require.NoError(t, err)
	}
	exec(`CREATE TRIGGER fail_done BEFORE UPDATE OF transcript_rev ON threads BEGIN SELECT RAISE(ABORT, '写库失败'); END`)
	return e, func() { exec(`DROP TRIGGER fail_done`) }
}

func finishRetries(t *testing.T, minWait, maxWait time.Duration) {
	a, b := finishRetryMin, finishRetryMax
	finishRetryMin, finishRetryMax = minWait, maxWait
	t.Cleanup(func() { finishRetryMin, finishRetryMax = a, b })
}

func (e *factsEnv) entryIDs() []string { return e.rows(`SELECT entry_id FROM entries ORDER BY seq`) }

// reset_done 长时间写不进库：欠着的收尾不会放弃，间隔拉长到上限后仍继续，库恢复后不靠任何新事件自行补上；
// 期间不逐次记日志，重复的 reset_done 不会叠出第二条重试链。
func TestFinishIsRetriedUntilStoreRecovers(t *testing.T) {
	finishRetries(t, 2*time.Millisecond, 16*time.Millisecond)
	logs := captureLogs(t)
	e, restore := finishEnv(t)
	for range 5 {
		e.resetDone("T-1", "s.jsonl")
	}
	time.Sleep(400 * time.Millisecond)
	assert.Equal(t, []string{"old1", "new1"}, e.entryIDs())
	assert.Equal(t, 1, strings.Count(logs(), "一直写不进库"), "到达最长间隔时只记一次")
	assert.LessOrEqual(t, strings.Count(logs(), "level=WARN"), 5, "只有 reset_done 本身各记一次")
	th, err := e.s.get(e.ctx, "T-1")
	require.NoError(t, err)
	th.mu.Lock()
	assert.Equal(t, finishRetryMax, th.resetting["s.jsonl"].retry)
	th.mu.Unlock()

	restore()
	require.Eventually(t, func() bool { return len(e.entryIDs()) == 1 }, 5*time.Second, 2*time.Millisecond)
	assert.Equal(t, []string{"new1"}, e.entryIDs())
	assert.Equal(t, []string{"0"}, e.rows(`SELECT state FROM entry_cursors`))
}

// 间隔很长时，本线程下一次有内容入库、或重连，都立即把欠着的收尾做掉。
func TestFinishIsRetriedOnNextEvent(t *testing.T) {
	finishRetries(t, time.Hour, time.Hour)
	for name, event := range map[string]func(*factsEnv){
		"同一文件追加": func(e *factsEnv) { e.appendLines("T-1", "s.jsonl", factUserLine("new2", "new1", 3000)) },
		"别的文件追加": func(e *factsEnv) { e.appendLines("T-1", "s/task.jsonl", factUserLine("sub", "", 3000)) },
		"重连": func(e *factsEnv) {
			raw, _ := json.Marshal(apigen.LinkCtlEntriesCursorsParams{ThreadID: "T-1"})
			res, err := e.s.onCursors(e.ctx, factsOrb, raw)
			require.NoError(t, err)
			assert.Equal(t, e.offsets["T-1\x00s.jsonl"], res.(apigen.LinkCtlEntriesCursorsResult).Cursors[0].Offset, "只差收尾，不要求重发")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, restore := finishEnv(t)
			e.resetDone("T-1", "s.jsonl")
			restore()
			require.Equal(t, []string{"old1", "new1"}, e.entryIDs())
			event(e)
			assert.NotContains(t, e.entryIDs(), "old1")
			assert.Equal(t, []string{"0"}, e.rows(`SELECT DISTINCT state FROM entry_cursors`))
		})
	}
}

// 收尾还欠着时文件又被重写，或线程被删除：旧的重试链到此为止，不影响后来的内容。
func TestFinishRetryStops(t *testing.T) {
	finishRetries(t, 20*time.Millisecond, 20*time.Millisecond)
	t.Run("又被重写", func(t *testing.T) {
		e, restore := finishEnv(t)
		e.resetDone("T-1", "s.jsonl")
		e.reset("T-1", "s.jsonl")
		restore()
		time.Sleep(100 * time.Millisecond)
		assert.Equal(t, []string{"old1", "new1"}, e.entryIDs(), "新的重发还没完成，不能替它收尾")
		e.appendLines("T-1", "s.jsonl", factUserLine("newer", "", 4000))
		e.resetDone("T-1", "s.jsonl")
		assert.Equal(t, []string{"newer"}, e.entryIDs())
	})
	t.Run("线程已删除", func(t *testing.T) {
		e, restore := finishEnv(t)
		e.resetDone("T-1", "s.jsonl")
		th := e.s.threads["T-1"]
		e.s.forget("T-1")
		restore()
		time.Sleep(100 * time.Millisecond)
		assert.Equal(t, []string{"old1", "new1"}, e.entryIDs())
		th.mu.Lock()
		defer th.mu.Unlock()
		assert.NotNil(t, th.resetting["s.jsonl"])
	})
}

// captureLogs 收下测试期间的日志，返回取全文的函数。
func captureLogs(t *testing.T) func() string {
	var mu sync.Mutex
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return buf.String()
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
