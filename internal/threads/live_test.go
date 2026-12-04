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
	l.ApplyFrame(raw(`{"type":"message_start","message":{"role":"assistant","timestamp":100}}`))
	l.ApplyFrame(raw(`{"type":"message_update","message":{"role":"assistant"}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c1"}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c1","n":2}`))
	l.ApplyFrame(raw(`{"type":"subagent_progress","payload":{"index":0,"parentToolCallId":"c1","progress":{"index":0,"id":"A"}}}`))
	frames := l.LiveFrames()
	assert.Len(t, frames, 4, "2 条消息帧 + 工具 start + 最新 update")
	assert.JSONEq(t, `{"type":"tool_execution_update","toolCallId":"c1","n":2}`, string(frames[3]))
	assert.Len(t, l.Subagents(), 1)

	// 时间戳不匹配的条目不清除
	l.ApplyEntry("message", raw(`{"message":{"role":"assistant","timestamp":99}}`))
	assert.Len(t, l.LiveFrames(), 4)
	l.ApplyEntry("message", raw(`{"message":{"role":"assistant","timestamp":100}}`))
	assert.Len(t, l.LiveFrames(), 2, "消息被条目覆盖")
	l.ApplyEntry("message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":101}}`))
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
	l.ApplyEntry("message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":1}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_update","toolCallId":"c1","partialResult":{"details":{"trace":"x"}}}`))
	l.ApplyFrame(raw(`{"type":"tool_execution_end","toolCallId":"c1","result":{"details":{"trace":"x"}}}`))
	assert.Empty(t, l.LiveFrames(), "迟到帧不重建已清除的槽位")

	// 只记最近 doneToolsCap 个：更早的 id 被淘汰，内存有界
	for i := range doneToolsCap {
		l.ApplyEntry("message", raw(fmt.Sprintf(`{"message":{"role":"toolResult","toolCallId":"d%d","timestamp":1}}`, i)))
	}
	l.ApplyFrame(raw(`{"type":"tool_execution_end","toolCallId":"c1"}`))
	assert.Len(t, l.LiveFrames(), 1)
	assert.Len(t, l.doneTools, doneToolsCap)

	// Reset（agent 重启）后忘掉旧进程的 id
	l.Reset()
	assert.Empty(t, l.doneTools)
}

// 注入消息（后台任务交付等）落盘为 custom_message 条目：按 customType + 条目时间戳清掉在途帧，迟到订阅者不再重放出重影。
func TestLiveCustomMessageCoveredByCustomEntry(t *testing.T) {
	l := NewLive()
	l.ApplyFrame(raw(`{"type":"message_start","message":{"role":"custom","customType":"async-result","timestamp":1763881804123}}`))
	l.ApplyFrame(raw(`{"type":"message_end","message":{"role":"custom","customType":"async-result","timestamp":1763881804123}}`))
	require.Len(t, l.LiveFrames(), 2)

	l.ApplyEntry("custom_message", raw(`{"type":"custom_message","customType":"async-notify","timestamp":"2025-11-23T07:10:04.123Z"}`))
	assert.Len(t, l.LiveFrames(), 2, "customType 不同不清除")
	l.ApplyEntry("custom_message", raw(`{"type":"custom_message","customType":"async-result","timestamp":"2025-11-23T07:10:04.124Z"}`))
	assert.Len(t, l.LiveFrames(), 2, "时间戳不同不清除")
	l.ApplyEntry("custom_message", raw(`{"type":"custom_message","customType":"async-result","timestamp":"2025-11-23T07:10:04.123Z"}`))
	assert.Empty(t, l.LiveFrames(), "同一条交付落盘后在途帧清除")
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
	l.ApplyEntry("message", raw(`{"message":{"role":"toolResult","toolCallId":"c1","timestamp":1}}`))
	assert.Empty(t, l.Subagents())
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
