package realtime_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M19：带 tail 的订阅只补发最后 tail 条并在快照里给出 windowStart；不带 tail 的订阅照旧从头补发。
func TestSubscribeTail(t *testing.T) {
	e := newEnv(t)
	const id = "T-tail"
	e.seedThread(id, 999) // 999 条主会话消息 + 1 条子 agent 条目 = 1000 条

	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0, "tail": 100})
	snap := a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	require.EqualValues(t, 1000, snap.LastSeq)
	assert.EqualValues(t, 900, snap.WindowStart)
	next := int64(901)
	a.next(func(m msg) bool {
		if m.Type != "entries" {
			return false
		}
		for _, en := range m.Entries {
			require.Equal(t, next, en.Seq)
			next++
		}
		return m.LastSeq == 1000
	})
	assert.EqualValues(t, 1001, next, "只收到最后 100 条")

	// 缺口不超过 tail 条的续传（afterSeq > 0）不受 tail 影响
	c := e.dial("dev_c")
	c.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 900, "tail": 100})
	cSnap := c.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.Zero(t, cSnap.WindowStart)
	assert.False(t, cSnap.FullReplay)
	assert.EqualValues(t, 901, c.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)

	// 缺口超过 tail 条的续传改为尾窗补发：置 fullReplay（客户端丢弃缓存条目），只补最后 tail 条
	d := e.dial("dev_d")
	d.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 500, "tail": 100})
	dSnap := d.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.True(t, dSnap.FullReplay)
	assert.EqualValues(t, 900, dSnap.WindowStart)
	assert.EqualValues(t, 901, d.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)

	// 不带 tail：没有窗口，从 seq 1 补发
	b := e.dial("dev_b")
	b.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0})
	bSnap := b.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.Zero(t, bSnap.WindowStart)
	assert.NotContains(t, string(bSnap.raw), "windowStart")
	assert.EqualValues(t, 1, b.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)
}

// 续传缺口按条数而不是 seq 跨度判定：seq 有删除留下的空洞时，跨度超过 tail 但条数不超过的续传照常增量补发。
func TestSubscribeTailSparseResume(t *testing.T) {
	e := newEnv(t)
	const id = "T-tail-sparse"
	e.seedThread(id, 999) // seq 1–1000
	_, err := e.st.DB.Exec(`DELETE FROM entries WHERE thread_id = ? AND seq = 900`, id)
	require.NoError(t, err)

	// 899 之后是 901–1000，恰好 100 条：增量续传
	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 899, "tail": 100})
	aSnap := a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.False(t, aSnap.FullReplay)
	assert.Zero(t, aSnap.WindowStart)
	assert.EqualValues(t, 901, a.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)

	// 898 之后是 899、901–1000，共 101 条：改为尾窗补发
	b := e.dial("dev_b")
	b.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 898, "tail": 100})
	bSnap := b.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.True(t, bSnap.FullReplay)
	assert.EqualValues(t, 900, bSnap.WindowStart)
	assert.EqualValues(t, 901, b.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)
}

// 补发区间里的条目都已删除（threads.last_seq 不回退）：仍以一条零条、lastSeq = 快照 lastSeq 的 entries 收尾。
func TestSubscribeReplayEmptyTerminator(t *testing.T) {
	e := newEnv(t)
	const id = "T-tail-empty"
	e.seedThread(id, 9) // seq 1–10
	_, err := e.st.DB.Exec(`DELETE FROM entries WHERE thread_id = ?`, id)
	require.NoError(t, err)

	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0, "tail": 100})
	snap := a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	require.EqualValues(t, 10, snap.LastSeq)
	end := a.next(func(m msg) bool { return m.Type == "entries" })
	assert.Empty(t, end.Entries)
	assert.EqualValues(t, 10, end.LastSeq)
}

// 补发途中查库失败：撤销订阅并回 sub_failed（客户端据此退避重订阅）；故障消失后重订阅照常补发。
func TestSubscribeReplayFailure(t *testing.T) {
	e := newEnv(t)
	const id = "T-sub-failed"
	e.seedThread(id, 9) // seq 1–10
	_, err := e.st.DB.Exec(`ALTER TABLE entries RENAME TO entries_gone`)
	require.NoError(t, err)

	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0})
	a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	fail := a.next(func(m msg) bool { return m.Type == "error" })
	assert.Equal(t, "sub_failed", fail.Code)
	assert.Equal(t, id, fail.ThreadID)

	_, err = e.st.DB.Exec(`ALTER TABLE entries_gone RENAME TO entries`)
	require.NoError(t, err)
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0})
	a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.EqualValues(t, 1, a.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)
}

// 开窗时快照带上窗口之前活动分支上的来源轨迹条目：废弃分支上的记录、非来源的 custom 条目与窗口内的条目都不在其中。
func TestSubscribeTailWindowTrail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const id = "T-tail-trail"
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, Title: "seeded", TitleSource: "auto", State: "idle", SessionDir: "/x", CreatedAt: 1, UpdatedAt: 1}))
	parent := ""
	put := func(eid, typ, payload string, onBranch bool) int64 {
		var pp *string
		if parent != "" {
			pp = new(parent)
		}
		seq, err := e.st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: id, File: "s.jsonl", EntryID: eid, ParentID: pp, Type: typ, Payload: []byte(payload)})
		require.NoError(t, err)
		if onBranch {
			parent = eid
		}
		return seq
	}
	src := put("src", "custom", `{"type":"custom","customType":"oryn-model-source","data":{"v":1,"source":"role","model":"p/m","role":"Mare"}}`, true)
	put("other", "custom", `{"type":"custom","customType":"oryn-model-source","data":{"v":1,"source":"role","model":"p/m","role":"Gone"}}`, false)
	put("note", "custom", `{"type":"custom","customType":"other","data":{}}`, true)
	fb := put("fb", "model_change", `{"type":"model_change","provider":"p","modelId":"x","role":"fallback"}`, true)
	for i := range 150 {
		put(fmt.Sprintf("m%03d", i), "message", `{"type":"message","message":{"role":"user","content":"hi"}}`, true)
	}
	late := put("late", "model_change", `{"type":"model_change","provider":"p","modelId":"m"}`, true)
	require.NoError(t, e.st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: &parent, ID: id}))

	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0, "tail": 100})
	snap := a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	require.Positive(t, snap.WindowStart)
	require.Less(t, snap.WindowStart, late)
	seqs := make([]int64, 0, len(snap.WindowTrail))
	for _, en := range snap.WindowTrail {
		seqs = append(seqs, en.Seq)
		assert.NotEmpty(t, en.Payload)
	}
	assert.Equal(t, []int64{src, fb}, seqs)

	// 不开窗时省略
	b := e.dial("dev_b")
	b.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0})
	bSnap := b.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.NotContains(t, string(bSnap.raw), "windowTrail")
}

// 跨文件：旧主会话文件的末条是迟到的 model_usage（parentId 指向废弃分支，activeLeafId 指向活动分支），新文件的窗口里只有普通消息。
// 窗口前的轨迹按 activeLeafId 定旧文件的叶子（同 Web 的 branchPath），取活动分支上的记录而不是废弃分支上的。
func TestSubscribeTailWindowTrailOffBranchTail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const id = "T-tail-trail-files"
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, Title: "seeded", TitleSource: "auto", State: "idle", SessionDir: "/x", CreatedAt: 1, UpdatedAt: 1}))
	put := func(file, eid, parent, typ, payload string) int64 {
		var pp *string
		if parent != "" {
			pp = new(parent)
		}
		seq, err := e.st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: id, File: file, EntryID: eid, ParentID: pp, Type: typ, Payload: []byte(payload)})
		require.NoError(t, err)
		return seq
	}
	const msgPayload = `{"type":"message","message":{"role":"user","content":"hi"}}`
	const sourceRec = `{"type":"custom","customType":"oryn-model-source","data":{"v":1,"source":"role","model":"p/m","role":"%s"}}`
	put("a.jsonl", "u0", "", "message", msgPayload)
	put("a.jsonl", "srcB", "u0", "custom", fmt.Sprintf(sourceRec, "Gone"))
	put("a.jsonl", "aB", "srcB", "message", msgPayload)
	srcA := put("a.jsonl", "srcA", "u0", "custom", fmt.Sprintf(sourceRec, "Mare"))
	put("a.jsonl", "aA", "srcA", "message", msgPayload)
	put("a.jsonl", "usage", "aB", "model_usage", `{"type":"model_usage","parentId":"aB","activeLeafId":"aA"}`)
	parent := ""
	for i := range 150 {
		eid := fmt.Sprintf("n%03d", i)
		put("b.jsonl", eid, parent, "message", msgPayload)
		parent = eid
	}
	require.NoError(t, e.st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: &parent, ID: id}))

	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0, "tail": 100})
	snap := a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	require.Positive(t, snap.WindowStart)
	seqs := make([]int64, 0, len(snap.WindowTrail))
	for _, en := range snap.WindowTrail {
		seqs = append(seqs, en.Seq)
	}
	assert.Equal(t, []int64{srcA}, seqs)
}
