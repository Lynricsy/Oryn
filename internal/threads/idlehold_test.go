package threads

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runTurn 跑完一轮：agent_end 后控制面刷新 get_state，Core 在计划判定之前作答（尚无计划），随后以 settled 收尾。
func runTurn(f *fixture, th *thread, a *agentConn, settled string) {
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"agent_end","messages":[],"isTerminal":true,"yielded":true}`)
	for _, fr := range sent(a) {
		if strings.Contains(fr, `"get_state"`) {
			f.respond(th, fr, true, `{"isStreaming":false,"isSettled":false,"hasPendingAsyncWork":false,"idleMaintenance":{"compacting":false}}`)
		}
	}
	f.frame(th, settled)
}

// settleWithPlan 跑完一轮，以带空闲压缩计划的 session_settled 收尾（rpc-ui 的 Core 同帧报计划）。
func settleWithPlan(f *fixture, th *thread, a *agentConn, compactionAt time.Time) {
	runTurn(f, th, a, fmt.Sprintf(`{"type":"session_settled","idleMaintenance":{"compactionAt":%d,"compacting":false}}`, compactionAt.UnixMilli()))
}

func commitOK() bool { return true }

// rpc-ui 的 Core 在 session_settled 里报了空闲压缩计划：到点之前空闲冻结闸门不放行，压缩执行中同样不放行，
// 压缩结束（计划撤回）后放行；热换用的 TryQuiesce 不受计划影响。
func TestIdleCompactionPlanHoldsIdleFreeze(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)

	settleWithPlan(f, th, a, time.Now().Add(30*time.Minute))
	assert.False(t, f.s.TryQuiesceIdle(th.orbID, commitOK), "压缩到点之前不冻结")
	reached := false
	f.s.TryQuiesce(th.orbID, func() bool { reached = true; return false })
	assert.True(t, reached, "热换闸门不看空闲压缩计划")

	f.frame(th, `{"type":"oryn_idle_maintenance","compacting":true}`)
	assert.False(t, f.s.TryQuiesceIdle(th.orbID, commitOK), "压缩执行中不冻结")

	f.frame(th, `{"type":"oryn_idle_maintenance","compacting":false}`)
	assert.True(t, f.s.TryQuiesceIdle(th.orbID, commitOK), "压缩结束后冻结")
}

// 计划已过期（到点后又过了宽限期，Core 没再报）不再挡冻结；没有计划的 session_settled（plain rpc / 旧 Core）照常冻结。
func TestIdleCompactionPlanExpiresAfterGrace(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)

	settleWithPlan(f, th, a, time.Now().Add(-idleHoldGrace-time.Second))
	assert.True(t, f.s.TryQuiesceIdle(th.orbID, commitOK))

	runTurn(f, th, a, `{"type":"session_settled"}`)
	assert.True(t, f.s.TryQuiesceIdle(th.orbID, commitOK))
}

// 已归档线程的计划不挡冻结：全部归档的 orb 照常立即冻结。
func TestArchivedThreadPlanDoesNotHoldFreeze(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)

	settleWithPlan(f, th, a, time.Now().Add(30*time.Minute))
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET archived_at = ? WHERE id = ?`, time.Now().UnixMilli(), th.id)
	require.NoError(t, err)

	assert.True(t, f.s.TryQuiesceIdle(th.orbID, commitOK))
}

func TestLiveIdlePlan(t *testing.T) {
	now := time.Now()
	plan := func(at time.Time) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"oryn_idle_maintenance","compactionAt":%d,"compacting":false}`, at.UnixMilli()))
	}

	t.Run("计划帧不算 agent 活动", func(t *testing.T) {
		l := NewLive()
		eff := l.ApplyFrame(plan(now.Add(time.Minute)))
		assert.False(t, eff.AgentActivity)
		assert.True(t, l.MaintenanceHeld(now))
	})

	t.Run("超出最远计划的异常值不挡", func(t *testing.T) {
		l := NewLive()
		l.ApplyFrame(plan(now.Add(idleHoldMaxAhead + time.Minute)))
		assert.False(t, l.MaintenanceHeld(now))
	})

	t.Run("到点后宽限期内仍挡（等 compacting 帧）", func(t *testing.T) {
		l := NewLive()
		l.ApplyFrame(plan(now.Add(-time.Minute)))
		assert.True(t, l.MaintenanceHeld(now))
	})

	t.Run("压缩执行中最多挡 idleCompactingMax", func(t *testing.T) {
		l := NewLive()
		l.ApplyFrame(json.RawMessage(`{"type":"oryn_idle_maintenance","compacting":true}`))
		assert.True(t, l.MaintenanceHeld(time.Now()))
		assert.False(t, l.MaintenanceHeld(time.Now().Add(idleCompactingMax)))
	})

	t.Run("get_state 恢复计划，新回合与进程结束清除", func(t *testing.T) {
		l := NewLive()
		l.SetState(json.RawMessage(fmt.Sprintf(`{"isSettled":true,"idleMaintenance":{"compactionAt":%d,"compacting":false}}`, now.Add(time.Minute).UnixMilli())))
		assert.True(t, l.MaintenanceHeld(now))
		l.ApplyFrame(json.RawMessage(`{"type":"agent_start"}`))
		assert.False(t, l.MaintenanceHeld(now))

		l.ApplyFrame(plan(now.Add(time.Minute)))
		l.ProcessEnded()
		assert.False(t, l.MaintenanceHeld(now))
	})
}
