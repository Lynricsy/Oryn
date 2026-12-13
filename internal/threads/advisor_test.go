package threads

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// advObserver 在 recObserver 之上记录 AdvisorsSettled。
type advObserver struct {
	recObserver
	amu     sync.Mutex
	settled int
}

func (r *advObserver) AdvisorsSettled(string) {
	r.amu.Lock()
	defer r.amu.Unlock()
	r.settled++
}

func (r *advObserver) settledCount() int {
	r.amu.Lock()
	defer r.amu.Unlock()
	return r.settled
}

// advisorQueries 取出 agent 流上已发的 get_advisor_status 帧（其余帧丢弃）。
func advisorQueries(t *testing.T, a *agentConn) []string {
	t.Helper()
	var out []string
	for _, f := range sent(a) {
		if typ, _, ok := frameHeader(json.RawMessage(f)); ok && typ == "get_advisor_status" {
			out = append(out, f)
		}
	}
	return out
}

const (
	advisorsBusy    = `{"configured":true,"advisors":[{"name":"a","status":"running","yielded":true},{"name":"b","status":"running","yielded":false}]}`
	advisorsYielded = `{"configured":true,"advisors":[{"name":"a","status":"running","yielded":true},{"name":"b","status":"running","yielded":true}]}`
	advisorsNone    = `{"configured":false,"advisors":[]}`
)

func advisorThread(t *testing.T) (*fixture, *thread, *agentConn, *advObserver) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.advisorReadyLocked() // 与真实就绪一致：还不知道是否配置了 advisor
	th.mu.Unlock()
	o := &advObserver{}
	f.s.AddObserver(o)
	return f, th, a, o
}

// endTurn 跑完一轮（agent_start → 终结的 agent_end），返回这一轮结束时的状态事件。
func endTurn(f *fixture, th *thread, o *advObserver) StateEvent {
	f.t.Helper()
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	states := o.snapshot().states
	require.NotEmpty(f.t, states)
	ev := states[len(states)-1]
	require.True(f.t, ev.Settled(), "%+v", ev)
	return ev
}

func TestAdvisorWaitUntilEveryAdvisorYielded(t *testing.T) {
	f, th, a, o := advisorThread(t)
	assert.True(t, endTurn(f, th, o).AdvisorWait, "还不知道是否配置了 advisor：先等一次查询")
	q1 := advisorQueries(t, a)
	require.Len(t, q1, 1, "回合结束时查询")

	// 某一个 advisor 空闲：同名无参事件，只触发重查
	f.frame(th, `{"type":"advisor_yielded"}`)
	q2 := advisorQueries(t, a)
	require.Len(t, q2, 1)
	f.respond(th, q1[0], true, advisorsBusy)
	assert.Zero(t, o.settledCount(), "还有 running 且未表态的成员")

	f.respond(th, q2[0], true, advisorsYielded)
	assert.Equal(t, 1, o.settledCount())

	// 已结算后再到的事件不重复查询、不重复结算
	f.frame(th, `{"type":"advisor_yielded"}`)
	assert.Empty(t, advisorQueries(t, a))
	assert.Equal(t, 1, o.settledCount())
}

func TestAdvisorStaleReplyIgnoredAfterWake(t *testing.T) {
	f, th, a, o := advisorThread(t)
	endTurn(f, th, o)
	q := advisorQueries(t, a)
	require.Len(t, q, 1)

	// advisor 的意见唤醒了 agent：新一轮开始后，上一轮查询的「全部表态」不得结束新一轮的等待
	f.frame(th, `{"type":"agent_start"}`)
	f.respond(th, q[0], true, advisorsYielded)
	assert.Zero(t, o.settledCount())

	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	states := o.snapshot().states
	assert.True(t, states[len(states)-1].AdvisorWait)
}

func TestAdvisorNotConfiguredSkipsLaterQueries(t *testing.T) {
	f, th, a, o := advisorThread(t)
	endTurn(f, th, o)
	q := advisorQueries(t, a)
	require.Len(t, q, 1)
	f.respond(th, q[0], true, advisorsNone)
	assert.Equal(t, 1, o.settledCount())

	assert.False(t, endTurn(f, th, o).AdvisorWait, "已知没有 advisor：不等待")
	assert.Empty(t, advisorQueries(t, a), "也不再给每轮加查询")

	// advisor 的事件说明中途开了 advisor：下一轮结束时又要等
	f.frame(th, `{"type":"advisor_cost_changed"}`)
	assert.True(t, endTurn(f, th, o).AdvisorWait)
	require.Len(t, advisorQueries(t, a), 1)
}

func TestAdvisorEdgeCases(t *testing.T) {
	t.Run("非终结的 agent_end 不进入等待", func(t *testing.T) {
		f, th, a, _ := advisorThread(t)
		f.frame(th, `{"type":"agent_start"}`)
		f.frame(th, `{"type":"agent_end","isTerminal":false}`)
		assert.Empty(t, advisorQueries(t, a))
		th.mu.Lock()
		defer th.mu.Unlock()
		assert.False(t, th.advisor.waiting)
	})

	t.Run("查询失败（旧版 omp）即结束等待，之后按未配置处理", func(t *testing.T) {
		f, th, a, o := advisorThread(t)
		endTurn(f, th, o)
		q := advisorQueries(t, a)
		require.Len(t, q, 1)
		f.respond(th, q[0], false, "")
		assert.Equal(t, 1, o.settledCount())
		assert.False(t, endTurn(f, th, o).AdvisorWait)
		assert.Empty(t, advisorQueries(t, a))
	})
}
