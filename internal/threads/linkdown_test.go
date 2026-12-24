package threads_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// agentPushes 另记下推送过的 agent 状态。
type agentPushes struct {
	orbPushes
	amu  sync.Mutex
	seen []apigen.AgentStatus
}

func (p *agentPushes) AgentStatus(_ string, status apigen.AgentStatus) {
	p.amu.Lock()
	defer p.amu.Unlock()
	p.seen = append(p.seen, status)
}

func (p *agentPushes) starting() bool {
	p.amu.Lock()
	defer p.amu.Unlock()
	return slices.Contains(p.seen, apigen.AgentStatusStarting)
}

// agent 早已就绪，线程却被记成启动中：下一次 agent.start 的应答之后自己改正，排队的消息按序各送一次。
func TestReadyRecoversWithoutReport(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.followUp(a, "msg-one")
	e.deliveredInOrder(a, "msg-one")
	sink := &agentPushes{}
	e.s.SetSink(sink)
	e.o.LinkDown(x) // 不带代次：分不清是不是迟到的，按断开处理
	require.Eventually(t, sink.starting, 10*time.Second, time.Millisecond, "没有记成启动中")
	for _, m := range []string{"msg-two", "msg-three", "msg-four"} {
		e.followUp(a, m)
	}
	e.deliveredInOrder(a, "msg-one", "msg-two", "msg-three", "msg-four")
	for _, m := range []string{"msg-one", "msg-two", "msg-three", "msg-four"} {
		require.Equal(t, 1, e.userMessages(a, m), m)
	}
}
