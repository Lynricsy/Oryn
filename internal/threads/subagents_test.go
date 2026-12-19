package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 侧栏的子代理名册：后台派发的子 agent 在父 task 调用的结果入库后仍在册，进度帧给出排队 / 运行与最新一步的意图，
// 终态移出，复活（再次 started）重新出现，进程结束清空。
func TestLiveRosterFollowsSubagentLifecycle(t *testing.T) {
	l := NewLive()
	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"A","agent":"scout","description":"查日志","status":"started","parentToolCallId":"c1","index":0}}`))
	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"B","agent":"task","status":"started","parentToolCallId":"c1","index":1}}`))
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"agent":"task","index":1,"parentToolCallId":"c1","progress":{"id":"B","agent":"task","status":"pending"}}}`))
	// 后台派发：task 调用立即返回，结果入库清掉实时快照里的子 agent，名册照旧
	l.ApplyEntry("", "message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":1}}`))
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"agent":"scout","index":0,"parentToolCallId":"c1","progress":{"id":"A","agent":"scout","status":"running","lastIntent":"读 hub.go","currentToolIntent":"搜索订阅表加锁"}}}`))
	assert.Equal(t, []rosterEntry{
		{id: "A", agent: "scout", description: "查日志", status: "running", intent: "搜索订阅表加锁"},
		{id: "B", agent: "task", status: "pending"},
	}, l.Roster())

	// 当前工具调用结束：意图回落到最近一次
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"agent":"scout","index":0,"progress":{"id":"A","agent":"scout","status":"running","lastIntent":"读 hub.go"}}}`))
	assert.Equal(t, "读 hub.go", l.Roster()[0].intent)

	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"A","agent":"scout","status":"completed","index":0}}`))
	assert.Equal(t, []rosterEntry{{id: "B", agent: "task", status: "pending"}}, l.Roster(), "结束即移出")

	// 复活：重新出现，排在仍在册的 B 之后，上一次运行的意图不带过来
	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"A","agent":"scout","status":"started","index":0}}`))
	assert.Equal(t, []rosterEntry{
		{id: "B", agent: "task", status: "pending"},
		{id: "A", agent: "scout", status: "running"},
	}, l.Roster())

	l.ProcessEnded()
	assert.Nil(t, l.Roster(), "agent 进程结束：名册清空")
}

// 侧栏靠 index.patch 拿到子代理：开始、意图变化、结束都推送线程摘要；进度帧意图不变时不重复推送。
func TestSubagentFramesPublishThreadSummary(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &indexSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	last := func() []apigen.ThreadSubagent {
		up, ok := lastUpsertOf(sink, th.id)
		require.True(t, ok)
		return up.Subagents
	}

	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"subagent_lifecycle","payload":{"id":"A","agent":"scout","description":"查日志","status":"started","index":0}}`))
	assert.Equal(t, []apigen.ThreadSubagent{{ID: "A", Agent: "scout", Status: apigen.ThreadSubagentStatusRunning, Description: new("查日志")}}, last())

	progress := []byte(`{"type":"subagent_progress","payload":{"agent":"scout","index":0,"progress":{"id":"A","agent":"scout","status":"running","currentToolIntent":"读 hub.go"}}}`)
	f.s.onFrame(f.ctx, th, orb, progress)
	assert.Equal(t, new("读 hub.go"), last()[0].Intent)
	n := len(sink.snapshot())
	f.s.onFrame(f.ctx, th, orb, progress)
	assert.Len(t, sink.snapshot(), n, "名册没变不推送")

	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"subagent_lifecycle","payload":{"id":"A","agent":"scout","status":"completed","index":0}}`))
	assert.Empty(t, last(), "结束后摘要里不再有它")
}
