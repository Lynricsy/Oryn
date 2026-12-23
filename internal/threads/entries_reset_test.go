package threads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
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
	assert.Equal(t, []apigen.LinkCtlEntryCursor{{File: file, Offset: e.offsets[tid+"\x00"+file]}}, res.(apigen.LinkCtlEntriesCursorsResult).Cursors)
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
