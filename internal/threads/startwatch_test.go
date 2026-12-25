package threads

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prompts 从写给 agent 的帧里取出各条消息的正文。
func prompts(frames []string) []string {
	var out []string
	for _, f := range frames {
		var m struct{ Type, Message string }
		if json.Unmarshal([]byte(f), &m) == nil && m.Type == "prompt" {
			out = append(out, m.Message)
		}
	}
	return out
}

func (f *fixture) statusFrom(th *thread, gen uint64, orbID, status string) {
	f.t.Helper()
	p, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: apigen.LinkCtlAgentStatusParamsStatus(status)})
	f.s.onAgentStatus(orbs.WithLink(f.ctx, gen), orbID, p)
}

func (f *fixture) deliver(th *thread, texts ...string) {
	f.t.Helper()
	for _, m := range texts {
		_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: m, Tag: "srn_" + m}, nil)
		require.NoError(f.t, err)
	}
}

// 唤醒时旧 link 断开、orbd 立即重连：旧 link 的断开事件晚于新 link 上的 ready 才送达，消息照常写给 agent。
func TestLateLinkDownKeepsAgentReady(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	f.orbs.linkGen.Store(2)
	f.statusFrom(th, 2, th.orbID, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkDown, Link: 1})
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp, Link: 2})
	f.deliver(th, "m1", "m2", "m3")
	assert.Equal(t, []string{"m1", "m2", "m3"}, prompts(sent(a)))

	// 真断开：退回 starting，消息留着，重连就绪后按顺序各写一次
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkDown, Link: 2})
	th.mu.Lock()
	th.agent = nil
	assert.Equal(t, apigen.AgentStatusStarting, th.agentStatus)
	th.mu.Unlock()
	f.deliver(th, "m4", "m5")
	assert.Empty(t, prompts(sent(a)))
	f.orbs.linkGen.Store(3)
	a2 := fakeAgent(64)
	th.mu.Lock()
	th.agent = a2
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	assert.Empty(t, prompts(sent(a2)), "新流上还没报 ready")
	f.statusFrom(th, 3, th.orbID, "ready")
	assert.Equal(t, []string{"m4", "m5"}, prompts(sent(a2)))
}

// 旧 link 上排着的 agent.status 晚于新 link 的 ready 才处理：不结束正在跑的回合，也不把 agent 当作重启。换了 orb 时代号不可比。
func TestLateStatusFromOldLink(t *testing.T) {
	for _, late := range []string{"starting", "exited"} {
		t.Run(late, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, a, o := readyThread(f)
			f.statusFrom(th, 7, th.orbID, "ready")
			f.deliver(th, "m1")
			frames := sent(a)
			f.respond(th, frames[len(frames)-1], true, `{"agentInvoked":true}`)
			f.frame(th, `{"type":"agent_start"}`)
			f.statusFrom(th, 6, th.orbID, late)
			assert.Empty(t, o.turnEvents(), "回合还在跑")
			f.deliver(th, "m2")
			assert.Equal(t, []string{"m2"}, prompts(sent(a)))

			orb2 := f.orb("ready")
			th.mu.Lock()
			th.orbID = orb2
			th.mu.Unlock()
			f.statusFrom(th, 5, orb2, "starting")
			th.mu.Lock()
			assert.Equal(t, apigen.AgentStatusStarting, th.agentStatus, "新 orb 的 link 代号可以更小")
			th.mu.Unlock()
		})
	}
}

// 查库之后线程换了 orb：旧 orb 的事件不动它。
func TestOrbEventAfterRebind(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	old := th.orbID
	th.mu.Lock()
	th.orbID = f.orb("ready") // 库里仍指向旧 orb：等于事件处理已经查过库
	th.mu.Unlock()
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: old, Kind: OrbEventLinkDown, Link: 1})
	f.deliver(th, "m1")
	assert.Equal(t, []string{"m1"}, prompts(sent(a)))
}

// ready 没有收到、状态停在 starting：自己核对，agent 答得出查询就放出积压的消息；没答之前（慢启动）什么也不放。
func TestStuckStartingRecovers(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.startCheck = 5 * time.Millisecond
	th, a, _ := readyThread(f)
	th.mu.Lock()
	f.s.setAgentStatusLocked(th, apigen.AgentStatusStarting)
	th.mu.Unlock()
	f.deliver(th, "m1", "m2", "m3")

	var probe string
	require.Eventually(t, func() bool {
		if out := sent(a); len(out) > 0 {
			probe = out[0]
			return true
		}
		return false
	}, 5*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond) // 又核对了好几次
	assert.Empty(t, sent(a), "每条流只问一次，没答之前不放消息")
	f.respond(th, probe, true, `{"isStreaming":false,"isSettled":true}`)
	assert.Equal(t, []string{"m1", "m2", "m3"}, prompts(sent(a)))
	f.statusFrom(th, 1, th.orbID, "ready") // 真正的 ready 随后才到
	assert.Empty(t, prompts(sent(a)), "不再写一遍")
	require.Eventually(t, func() bool { th.mu.Lock(); defer th.mu.Unlock(); return !th.watchingStart }, 5*time.Second, time.Millisecond, "就绪后不再核对")
}

// 进程在核对途中退出：查询按失败答回，不算就绪。
func TestStuckStartingProbeFails(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	th.mu.Lock()
	f.s.setAgentStatusLocked(th, apigen.AgentStatusStarting)
	f.s.checkStartLocked(th)
	th.mu.Unlock()
	f.deliver(th, "m1")
	probe := sent(a)
	require.Len(t, probe, 1)
	f.respondErr(th, probe[0], "agent process exited before the command was delivered")
	assert.Empty(t, sent(a))
	th.mu.Lock()
	assert.Equal(t, apigen.AgentStatusStarting, th.agentStatus)
	th.mu.Unlock()
}

// agent.start 发到已断开的 link 上没有回音，新 link 就绪时的启动因它没收尾而让开：收尾后补发。
func TestStartAgainOnNewLink(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	f.orbs.linkGen.Store(1)
	th := f.thread(f.orb("ready"), StateIdle)
	entered, release := make(chan struct{}, 4), make(chan struct{})
	o.startHook = func() { entered <- struct{}{}; <-release }
	done := make(chan struct{})
	go func() { f.s.startAgent(f.ctx, th.id); close(done) }()
	<-entered
	f.s.startAgent(f.ctx, th.id) // 同一条 link 上重复的启动
	f.orbs.linkGen.Store(2)
	f.s.startAgent(f.ctx, th.id) // 新 link 就绪
	assert.Empty(t, entered)
	close(release)
	<-done
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("没有在新 link 上补发 agent.start")
	}
}

// 没有 agent 流、却有消息等着：再发 agent.start；没有消息等着时不发。
func TestStuckStartingWithoutStream(t *testing.T) {
	for _, waiting := range []bool{true, false} {
		t.Run(fmt.Sprint(waiting), func(t *testing.T) {
			f := newFixture(t, Config{})
			f.s.orbs = newCtlOrbs(t, f.orbs)
			th := f.thread(f.orb("ready"), StateIdle)
			th.mu.Lock()
			th.agentStatus = apigen.AgentStatusStarting
			if waiting {
				th.queue = append(th.queue, []byte(`{"type":"prompt","id":"c1","message":"m1"}`))
			}
			defer th.mu.Unlock()
			assert.Equal(t, waiting, f.s.checkStartLocked(th))
		})
	}
}
