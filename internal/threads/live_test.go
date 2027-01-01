package threads

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func TestLiveMessageAndToolLifecycle(t *testing.T) {
	l := NewLive()
	assert.Equal(t, StateProvisioning, l.Status(false, false, nil))
	l.AgentReady()
	assert.Equal(t, StateIdle, l.Status(true, false, nil))

	l.ApplyFrame(raw(`{"type":"agent_start"}`))
	assert.Equal(t, StateWorking, l.Status(true, false, nil))
	l.ApplyFrame(raw(`{"type":"message_start","messageId":"m1","message":{"role":"assistant","timestamp":100}}`))
	l.ApplyFrame(raw(`{"type":"message_update","message":{"role":"assistant"}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c1"}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c1","n":2}`))
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"index":0,"parentToolCallId":"c1","progress":{"index":0,"id":"A"}}}`))
	frames := l.LiveFrames()
	assert.Len(t, frames, 4, "2 条消息帧 + 工具 start + 最新 update")
	assert.JSONEq(t, `{"type":"tool_execution_update","toolCallId":"c1","n":2}`, string(frames[3]))
	assert.Len(t, l.Subagents(), 1)

	// 只认提交帧报的条目 id：时间戳相同、id 不同的条目不清除
	l.ApplyFrame(raw(`{"type":"oryn_entry_committed","messageId":"m1","entryId":"e1"}`))
	assert.Len(t, l.LiveFrames(), 5, "提交帧随在途消息保留")
	l.ApplyEntry("e0", "message", raw(`{"message":{"role":"assistant","timestamp":100}}`))
	assert.Len(t, l.LiveFrames(), 5)
	l.ApplyEntry("e1", "message", raw(`{"message":{"role":"assistant","timestamp":100}}`))
	assert.Len(t, l.LiveFrames(), 2, "消息被条目覆盖")
	l.ApplyEntry("", "message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":101}}`))
	assert.Empty(t, l.LiveFrames())
	assert.Empty(t, l.Subagents(), "父工具清除时子 agent 一并清除")

	l.ApplyFrame(raw(`{"type":"agent_end","isTerminal":false}`))
	assert.Equal(t, StateWorking, l.Status(true, false, nil), "非终结 agent_end 不结束工作")
	l.ApplyFrame(raw(`{"type":"agent_end","isTerminal":true}`))
	assert.Equal(t, StateIdle, l.Status(true, false, nil))
	l.SetState(raw(`{"hasPendingAsyncWork":true}`))
	assert.Equal(t, StateWorking, l.Status(true, false, nil))
	l.SetState(raw(`{"hasPendingAsyncWork":false}`))

	l.ApplyFrame(raw(`{"type":"prompt_result","status":"error"}`))
	assert.Equal(t, StateError, l.Status(true, false, nil))
	l.ApplyFrame(raw(`{"type":"agent_start"}`))
	l.ApplyFrame(raw(`{"type":"agent_end"}`))
	assert.Equal(t, StateIdle, l.Status(true, false, nil), "新一轮开始清除错误")
}

// Issue #6：tool_execution_* 帧与 toolResult 条目经不同通道到达，晚于条目的帧不得重建槽位，
// 否则它（连同累积的 details.trace）一直留在快照里，直到 agent 进程结束。
func TestLiveLateToolFramesAfterToolResult(t *testing.T) {
	l := NewLive()
	l.ApplyFrame(raw(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`))
	l.ApplyEntry("", "message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":1}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c1","partialResult":{"details":{"trace":"x"}}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_end","toolCallId":"c1","result":{"details":{"trace":"x"}}}`))
	assert.Empty(t, l.LiveFrames(), "迟到帧不重建已清除的槽位")

	// 只记最近 doneToolsCap 个：更早的 id 被淘汰，内存有界
	for i := range doneToolsCap {
		l.ApplyEntry("", "message", raw(fmt.Sprintf(`{"message":{"role":"toolResult","toolCallId":"d%d","timestamp":1}}`, i)))
	}
	assert.Len(t, l.doneTools, doneToolsCap)

	// Reset（agent 重启）后忘掉旧进程的 id
	l.Reset()
	assert.Empty(t, l.doneTools)
}

// 后台任务（async bash / task）的调用立即返回 toolResult，任务却继续按原 toolCallId 推 update，可持续几十分钟；
// 期间主会话的 toolResult 足够多时它会被挤出 doneTools（Reset 也会清空 doneTools）。没有 start 的帧不得开槽位，
// 否则这张卡在快照里永远「运行中」。
func TestLiveAsyncToolUpdatesAfterDoneEviction(t *testing.T) {
	l := NewLive()
	l.ApplyFrame(raw(`{"type":"tool_execution_start","toolCallId":"job","toolName":"bash"}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_end","toolCallId":"job","result":{"details":{"async":{"state":"running"}}}}`))
	l.ApplyEntry("", "message", raw(`{"message":{"role":"toolResult","toolCallId":"job","timestamp":1}}`))
	for i := range doneToolsCap + 1 {
		l.ApplyEntry("", "message", raw(fmt.Sprintf(`{"message":{"role":"toolResult","toolCallId":"sub%d","timestamp":1}}`, i)))
	}
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"job","partialResult":{"content":[{"type":"text","text":"tail"}]}}`))
	l.ApplyFrame(raw(`{"type":"tool_stream_update","toolCallId":"job","update":{}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_end","toolCallId":"job"}`))
	assert.Empty(t, l.LiveFrames())

	// Reset（gap）丢掉了仍在跑的调用的 start：之后的进度帧同样不开槽位，等它的 toolResult 条目
	l.ApplyFrame(raw(`{"type":"tool_execution_start","toolCallId":"c2","toolName":"bash"}`))
	l.Reset()
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c2"}`))
	assert.Empty(t, l.LiveFrames())
}

// 在途消息只由提交帧（oryn_entry_committed）报的条目 id 接替：提交帧与条目先后不定，两种顺序都清除；
// 条目里的 role / timestamp 与帧不同也照样接替（不再按时间戳认）；已被顶替的消息的提交帧不动新的在途消息。
func TestLiveCommitEitherOrder(t *testing.T) {
	l := NewLive()
	// 先提交帧后条目（custom_message 条目走同一条路）
	l.ApplyFrame(raw(`{"type":"message_start","messageId":"m1","message":{"role":"custom","customType":"async-result","timestamp":100}}`))
	l.ApplyFrame(raw(`{"type":"message_end","messageId":"m1","message":{"role":"custom","customType":"async-result","timestamp":100}}`))
	l.ApplyFrame(raw(`{"type":"oryn_entry_committed","messageId":"m1","entryId":"e1"}`))
	frames := l.LiveFrames()
	require.Len(t, frames, 3)
	assert.JSONEq(t, `{"type":"oryn_entry_committed","messageId":"m1","entryId":"e1"}`, string(frames[2]))
	l.ApplyEntry("e1", "custom_message", raw(`{"type":"custom_message","customType":"other","timestamp":"2020-01-01T00:00:00Z"}`))
	assert.Empty(t, l.LiveFrames())

	// 先条目后提交帧
	l.ApplyEntry("e2", "message", raw(`{"message":{"role":"user","timestamp":5}}`))
	l.ApplyFrame(raw(`{"type":"message_start","messageId":"m2","message":{"role":"assistant","timestamp":200}}`))
	l.ApplyFrame(raw(`{"type":"message_end","messageId":"m2","message":{"role":"assistant","timestamp":200}}`))
	assert.Len(t, l.LiveFrames(), 2, "提交帧未到，仍在途")
	l.ApplyFrame(raw(`{"type":"oryn_entry_committed","messageId":"m2","entryId":"e2"}`))
	assert.Empty(t, l.LiveFrames())

	// 已被顶替：m3 的提交帧不动 m4
	l.ApplyFrame(raw(`{"type":"message_start","messageId":"m3","message":{"role":"assistant","timestamp":300}}`))
	l.ApplyFrame(raw(`{"type":"message_start","messageId":"m4","message":{"role":"assistant","timestamp":301}}`))
	l.ApplyFrame(raw(`{"type":"oryn_entry_committed","messageId":"m3","entryId":"e3"}`))
	frames = l.LiveFrames()
	require.Len(t, frames, 1)
	assert.Contains(t, string(frames[0]), `"messageId":"m4"`)
	l.ApplyEntry("e3", "message", raw(`{"message":{"role":"assistant","timestamp":300}}`))
	assert.Len(t, l.LiveFrames(), 1, "m3 的条目不接替 m4")
}

func TestLivePendingUI(t *testing.T) {
	l := NewLive()
	l.AgentReady()
	l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"u1","method":"select"}`))
	l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"n1","method":"notify"}`))
	l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"u2","method":"ask"}`))
	l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"u3","method":"askDialog"}`))
	l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"u4","method":"form"}`))
	assert.Len(t, l.PendingUI(), 4)
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, nil))
	eff := l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"u2"}`))
	assert.Equal(t, "u2", eff.UIResolved)
	assert.True(t, l.ResolveUI("u1"))
	assert.False(t, l.ResolveUI("u1"), "先到先得：第二次应答无效")
	assert.True(t, l.ResolveUI("u3"))
	assert.True(t, l.ResolveUI("u4"))
	assert.Equal(t, StateIdle, l.Status(true, false, nil))

	l.ApplyFrame(raw(`{"type":"plan_proposal"}`))
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, nil))
	assert.False(t, l.Quiescent())
	l.PlanProposal = nil
	assert.True(t, l.Quiescent())
}

// M42：控制面确认卡（host 里 cfm_ 开头）不阻塞 agent：agent 在跑或有在途投递时是 working，回合结束后才是 awaiting_input；
// agent 自己的请求、视图阻塞作答（vwa_）与计划提案仍压过 working；卡优先于出错，与以前一致。
func TestLiveStatusHostCards(t *testing.T) {
	l := NewLive()
	l.AgentReady()
	card := raw(`{"type":"extension_ui_request","id":"cfm_1","method":"select"}`)
	host := map[string]json.RawMessage{"cfm_1": card}
	l.ApplyFrame(card)
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, host), "没有回合在跑：等主人答卡")
	assert.True(t, l.cardsOnly(host))
	assert.Equal(t, StateWorking, l.Status(true, true, host), "在途投递：回合即将开始")
	assert.Equal(t, StateAwaitingInput, l.Status(true, true, nil), "不是 RequestUI 挂上的 cfm_ 请求照旧阻塞")
	assert.False(t, l.cardsOnly(nil))

	l.ApplyFrame(raw(`{"type":"agent_start"}`))
	assert.Equal(t, StateWorking, l.Status(true, false, host), "卡亮着时 agent 在跑")

	// 视图阻塞作答与 agent 自己的请求压过 working
	view := raw(`{"type":"extension_ui_request","id":"vwa_1","method":"input"}`)
	host["vwa_1"] = view
	l.ApplyFrame(view)
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, host))
	assert.False(t, l.cardsOnly(host))
	delete(host, "vwa_1")
	l.ResolveUI("vwa_1")
	l.ApplyFrame(raw(`{"type":"extension_ui_request","id":"u1","method":"confirm"}`))
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, host))
	l.ResolveUI("u1")
	l.ApplyFrame(raw(`{"type":"plan_proposal"}`))
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, host))
	l.PlanProposal = nil
	assert.Equal(t, StateWorking, l.Status(true, false, host))

	l.ApplyFrame(raw(`{"type":"agent_end"}`))
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, host), "回合结束：只剩卡")
	assert.True(t, l.cardsOnly(host))

	l.ApplyFrame(raw(`{"type":"agent_start"}`))
	l.ApplyFrame(raw(`{"type":"prompt_result","status":"error"}`))
	l.ApplyFrame(raw(`{"type":"agent_end"}`))
	assert.Equal(t, StateAwaitingInput, l.Status(true, false, host), "卡优先于出错")
	l.ResolveUI("cfm_1")
	delete(host, "cfm_1")
	assert.Equal(t, StateError, l.Status(true, false, host))
	assert.Equal(t, StateError, l.Status(true, true, host), "出错时的在途投递与以前一样不改状态")
}

func TestRouteCommand(t *testing.T) {
	for frame, want := range map[string]string{
		`{"type":"prompt","message":"hi"}`: RoutePass,
		`{"type":"open_session"}`:          RouteManaged,
		`{"type":"login"}`:                 RouteManaged,
		`{"type":"fork_from"}`:             RouteUseOrynFork,
		`{"message":"x"}`:                  RouteInvalidFrame,
		`nope`:                             RouteInvalidFrame,
	} {
		got, _ := RouteCommand(raw(frame))
		assert.Equal(t, want, got, frame)
	}
}

// Core 的子 agent 帧把字段放在 payload 里；嵌套派发的子 agent 的 index 也从 0 编号，按 id 存才不会互相覆盖。
func TestLiveSubagentsKeyedByID(t *testing.T) {
	l := NewLive()
	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"A","index":0,"status":"started","parentToolCallId":"c1"}}`))
	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"B","index":1,"status":"started","parentToolCallId":"c1"}}`))
	// A 再派发的子 agent：index 同为 0，task 调用 c9 在 A 的会话里
	l.ApplyFrame(raw(`{"type":"subagent_lifecycle","payload":{"id":"A.X","index":0,"status":"started","parentToolCallId":"c9","parentSubagentId":"A"}}`))
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"index":0,"parentToolCallId":"c1","progress":{"index":0,"id":"A","status":"running"}}}`))
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"index":0,"parentToolCallId":"c9","parentSubagentId":"A","progress":{"index":0,"id":"A.X","status":"running"}}}`))
	// 不在 payload 里、也没有 id 的帧不入缓冲
	l.ApplyFrame(raw(`{"type":"subagent_progress","index":0}`))

	subs := l.Subagents()
	require.Len(t, subs, 3, "嵌套的 A.X 与根上同号的 A 各占一项")
	ids := make([]string, len(subs))
	for i, f := range subs {
		var v struct {
			Payload struct {
				ID       string `json:"id"`
				Progress struct {
					ID string `json:"id"`
				} `json:"progress"`
			} `json:"payload"`
		}
		require.NoError(t, json.Unmarshal(f, &v))
		ids[i] = v.Payload.ID + v.Payload.Progress.ID
	}
	assert.Equal(t, []string{"A", "B", "A.X"}, ids, "按首次出现顺序，取各自最新帧")

	// 主会话里 c1 的结果到达：清掉 c1 派发的 A、B，以及 A 再派发的 A.X
	l.ApplyEntry("", "message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":1}}`))
	assert.Empty(t, l.Subagents())
}

func TestLiveInvalidSubagentPayload(t *testing.T) {
	l := NewLive()
	first := raw(`{"type":"subagent_progress","payload":{"progress":{"id":"A"}}}`)
	l.ApplyFrame(first)
	for _, frame := range []string{
		`{"type":"subagent_progress","payload":{"id":"A","progress":false}}`,
		`{"type":"subagent_progress","payload":{"id":"A"},"payload":null}`,
		`{"type":"subagent_progress","payload":{"id":"A"},"payload":{"index":0}}`,
	} {
		eff := l.ApplyFrame(raw(frame))
		assert.True(t, eff.AgentActivity, "%s 仍算 agent 活动", frame)
		assert.Equal(t, []json.RawMessage{first}, l.Subagents(), "%s 不覆盖快照", frame)
	}
}

// 下一条消息预测只保留最新一帧的 choices；撤回帧、新回合与 live.reset 都清掉，快照里便不会出现过期预测。
func TestLiveComposerPrediction(t *testing.T) {
	l := NewLive()
	l.AgentReady()
	l.ApplyFrame(raw(`{"type":"oryn_composer_prediction","choices":["run the tests","ship it"]}`))
	assert.Equal(t, []string{"run the tests", "ship it"}, l.ComposerPrediction)
	assert.Equal(t, StateIdle, l.Status(true, false, nil), "预测不改变线程状态")

	l.ApplyFrame(raw(`{"type":"oryn_composer_prediction","choices":[]}`))
	assert.Empty(t, l.ComposerPrediction, "空 choices 是撤回")

	l.ApplyFrame(raw(`{"type":"oryn_composer_prediction","choices":["ship it"]}`))
	l.ApplyFrame(raw(`{"type":"agent_start"}`))
	assert.Empty(t, l.ComposerPrediction, "新回合开始即失效，不等 Core 的撤回帧")

	l.ApplyFrame(raw(`{"type":"oryn_composer_prediction","choices":["ship it"]}`))
	l.Reset()
	assert.Empty(t, l.ComposerPrediction)
}

// 只有和正在执行的 ask 调用逐字一致的表单才算 agent 的提问：扩展与审批弹的表单、提问已结束、参数对不上都不算。
func TestLiveFromAsk(t *testing.T) {
	l := NewLive()
	const html = `<form><p>放哪里？</p></form>`
	form := func(body string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "id": "u", "method": "form", "html": body})
		return b
	}
	start := func(id, tool string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"type": "tool_execution_start", "toolCallId": id, "toolName": tool, "args": map[string]any{"html": html}})
		return b
	}
	l.ApplyFrame(form(html))
	assert.False(t, l.fromAsk(form(html)))
	l.ApplyFrame(start("c0", "ratchet"))
	assert.False(t, l.fromAsk(form(html)))
	l.ApplyFrame(start("c1", "ask"))
	assert.True(t, l.fromAsk(form(html)))
	assert.False(t, l.fromAsk(form(`<form><p>批准？</p></form>`)))
	assert.False(t, l.fromAsk(json.RawMessage(`{"type":"extension_ui_request","id":"u","method":"ask","questions":[]}`)))
	l.ApplyFrame(json.RawMessage(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"ask","result":{}}`))
	assert.False(t, l.fromAsk(form(html)))
}
