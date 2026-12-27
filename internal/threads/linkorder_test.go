package threads

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// linkOrder 按指定的先后送达各条连接的事件：真实环境里它们由不同的 goroutine 处理，次序不定。
type linkOrder struct {
	f     *fixture
	th    *thread
	orb   string
	links map[uint64]*agentLink
	in    map[uint64]<-chan string
	wrote []string // 写给 agent 的用户消息，按先后
	n     int
}

func newLinkOrder(t *testing.T) *linkOrder {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	return &linkOrder{f: f, orb: orb, th: f.thread(orb, StateIdle), links: map[uint64]*agentLink{}, in: map[uint64]<-chan string{}}
}

func (o *linkOrder) up(gen uint64) {
	o.f.orbs.linkGen.Store(gen)
	o.f.s.handleOrbEvent(o.f.ctx, OrbEvent{OrbID: o.orb, Kind: OrbEventLinkUp, Link: gen})
}

func (o *linkOrder) down(gen uint64) {
	o.f.s.handleOrbEvent(o.f.ctx, OrbEvent{OrbID: o.orb, Kind: OrbEventLinkDown, Link: gen})
}

// stream 在第 gen 条连接上打开 agent 流；stale 为真时断言它没有被采用。
func (o *linkOrder) stream(gen uint64, stale bool) { o.f.t.Helper(); o.streamProc(gen, "b.1", stale) }

func (o *linkOrder) streamProc(gen uint64, proc string, stale bool) {
	o.f.t.Helper()
	if !stale {
		o.f.orbs.linkGen.Store(gen)
	}
	l := newAgentLink(o.f, o.orb)
	l.gen = gen
	st, in, ended := l.open(o.th, proc, 0)
	if stale {
		waitEnded(o.f.t, ended)
		return
	}
	require.Equal(o.f.t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(o.f.t, in))))
	writeLine(o.f.t, st, string(agentlink.EncodeStart(1, false)))
	o.links[gen], o.in[gen] = l, in
}

func (o *linkOrder) status(gen uint64, status string) {
	p, err := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: o.th.id, Status: apigen.LinkCtlAgentStatusParamsStatus(status)})
	require.NoError(o.f.t, err)
	o.f.s.onAgentStatus(orbs.WithLink(o.f.ctx, gen), o.orb, p)
}

func (o *linkOrder) send(n int) {
	o.f.t.Helper()
	for range n {
		o.n++
		require.NoError(o.f.t, o.f.s.Command(o.f.ctx, o.th.id, json.RawMessage(fmt.Sprintf(`{"type":"prompt","message":"m%d"}`, o.n)), func(json.RawMessage) {}))
	}
}

// read 从第 gen 条连接的流上读到 n 条用户消息为止。
func (o *linkOrder) read(gen uint64, n int) {
	o.f.t.Helper()
	for n > 0 {
		var f struct{ Type, Message string }
		_ = json.Unmarshal([]byte(nextLine(o.f.t, o.in[gen])), &f)
		if f.Type == "prompt" {
			o.wrote = append(o.wrote, f.Message)
			n--
		}
	}
}

func (o *linkOrder) agentStatus() apigen.AgentStatus {
	o.th.mu.Lock()
	defer o.th.mu.Unlock()
	return o.th.agentStatus
}

func (o *linkOrder) queued() int {
	o.th.mu.Lock()
	defer o.th.mu.Unlock()
	return len(o.th.queue)
}

// queuedMessages 是排着没写给 agent 的用户消息；控制面自己的查询（第一次就绪后在后台发的 get_state）也会排进来，不算。
func (o *linkOrder) queuedMessages() (out []string) {
	o.th.mu.Lock()
	defer o.th.mu.Unlock()
	for _, b := range o.th.queue {
		var f struct{ Type, Message string }
		_ = json.Unmarshal(b, &f)
		if f.Type == "prompt" {
			out = append(out, f.Message)
		}
	}
	return out
}

// first 接上第 1 条连接并就绪。
func (o *linkOrder) first() {
	o.up(1)
	o.stream(1, false)
	o.status(1, "ready")
	require.Equal(o.f.t, apigen.AgentStatusReady, o.agentStatus())
}

func TestLinkOrder(t *testing.T) {
	t.Run("先断后连：断开期间排队，接上后按序送出", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.down(1)
		assert.Equal(t, apigen.AgentStatusStarting, o.agentStatus(), "真的断开了")
		o.send(4)
		assert.GreaterOrEqual(t, o.queued(), 4, "断开期间不写给旧流")
		o.up(2)
		o.stream(2, false)
		o.status(2, "ready")
		o.read(2, 4)
		assert.Equal(t, []string{"m1", "m2", "m3", "m4"}, o.wrote)
	})
	t.Run("先连后断：旧连接的断开迟到，不影响新连接", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.up(2)
		o.stream(2, false)
		o.status(2, "ready")
		o.down(1)
		require.Equal(t, apigen.AgentStatusReady, o.agentStatus())
		o.send(4)
		o.read(2, 4)
		assert.Equal(t, []string{"m1", "m2", "m3", "m4"}, o.wrote)
	})
	t.Run("断开落在新流接上与就绪之间", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.stream(2, false)
		o.down(1)
		o.send(2)
		o.status(2, "ready")
		o.read(2, 2)
		assert.Equal(t, []string{"m1", "m2"}, o.wrote)
	})
	t.Run("连续重连：旧连接的断开、状态与流全都迟到", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.up(4)
		o.stream(4, false)
		o.status(4, "ready")
		o.send(1)
		for _, gen := range []uint64{3, 1, 2} {
			o.down(gen)
			o.status(gen, "starting")
			o.status(gen, "exited")
			o.stream(gen, true)
			require.Equal(t, apigen.AgentStatusReady, o.agentStatus(), "第 %d 条连接的迟到事件", gen)
		}
		o.send(3)
		o.read(4, 4)
		assert.Equal(t, []string{"m1", "m2", "m3", "m4"}, o.wrote)
	})
	t.Run("回合在跑时旧连接的断开迟到", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.stream(2, false)
		o.status(2, "ready")
		o.f.s.onFrame(o.f.ctx, o.th, o.orb, []byte(`{"type":"agent_start"}`))
		o.down(1)
		o.th.mu.Lock()
		state := o.th.state
		o.th.mu.Unlock()
		assert.Equal(t, StateWorking, state)
		o.send(2)
		o.read(2, 2)
		assert.Equal(t, []string{"m1", "m2"}, o.wrote)
	})
	t.Run("真的断开后，那条连接迟到的 ready 不算数", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.down(1)
		o.status(1, "ready")
		o.send(2)
		o.up(2)
		o.stream(2, false)
		o.status(2, "ready")
		o.send(2)
		o.read(2, 4)
		assert.Equal(t, []string{"m1", "m2", "m3", "m4"}, o.wrote)
	})
	t.Run("真的断开后，那条连接迟到的 exited 照常结算", func(t *testing.T) {
		o := newLinkOrder(t)
		o.first()
		o.down(1)
		o.status(1, "exited")
		assert.Equal(t, apigen.AgentStatusExited, o.agentStatus())
	})
	t.Run("更换环境：新旧两台 orb 的连接互不比较", func(t *testing.T) {
		o := newLinkOrder(t)
		o.up(9)
		o.stream(9, false)
		o.status(9, "ready")
		next := o.f.orb("ready")
		o.th.mu.Lock()
		o.th.orbID, o.orb = next, next
		o.th.mu.Unlock()
		require.NoError(t, o.f.st.Q.SetThreadOrb(o.f.ctx, db.SetThreadOrbParams{OrbID: &next, UpdatedAt: 2, ID: o.th.id}))
		// 新环境早就连上了，代次比旧环境最近一次重连的小
		o.stream(5, false)
		o.status(5, "ready")
		o.send(2)
		o.read(5, 2)
		assert.Equal(t, []string{"m1", "m2"}, o.wrote)
	})
}

// 旧环境的流过了归属检查、还在排队接手时线程换到了新环境：它不能顶掉新环境的流，也不能把那边的回合结算掉。
func TestStreamFromPreviousOrb(t *testing.T) {
	o := newLinkOrder(t)
	o.up(9)
	o.f.orbs.linkGen.Store(9)
	held, release := make(chan struct{}), make(chan struct{})
	o.f.s.HookAgentStream(func(uint64) { close(held); <-release })
	old := newAgentLink(o.f, o.orb)
	old.gen = 9
	_, _, ended := old.open(o.th, "b.1", 0)
	<-held
	o.f.s.HookAgentStream(nil)

	next := o.f.orb("ready")
	o.th.mu.Lock()
	o.th.orbID, o.orb = next, next
	o.th.mu.Unlock()
	require.NoError(t, o.f.st.Q.SetThreadOrb(o.f.ctx, db.SetThreadOrbParams{OrbID: &next, UpdatedAt: 2, ID: o.th.id}))
	o.streamProc(9, "n.1", false)
	o.status(9, "ready")
	o.send(1)
	o.read(9, 1)

	close(release)
	waitEnded(t, ended)
	assert.Equal(t, apigen.AgentStatusReady, o.agentStatus())
	o.th.mu.Lock()
	assert.Equal(t, "n.1", o.th.rxProc, "新环境的进程没有被当成退出")
	o.th.mu.Unlock()
	o.send(1)
	o.read(9, 1)
	assert.Equal(t, []string{"m1", "m2"}, o.wrote)
}

// 旧环境重连的流过了归属检查、正等上一条流停下时，线程换到了新环境：它不能接手，新环境的流照常接上。
func TestStreamFromPreviousOrbWhileOldStops(t *testing.T) {
	o := newLinkOrder(t)
	o.up(1)
	l := newAgentLink(o.f, o.orb)
	l.gen = 1
	st, in, _ := l.open(o.th, "b.1", 0)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in))))
	writeLine(t, st, string(agentlink.EncodeStart(1, false)))

	// 占着命令日志的锁：读循环处理下面这条确认时停住，第二条流就一直等它。同一条 link 上先写的确认先到
	o.th.tx.mu.Lock()
	release := sync.OnceFunc(o.th.tx.mu.Unlock)
	t.Cleanup(release)
	writeLine(t, st, string(agentlink.EncodeAck(0)))
	_, _, ended := l.open(o.th, "b.1", 0)
	for range in { // 读到流尾：第二条流已过归属检查，关掉了上一条
	}

	next := o.f.orb("ready")
	o.th.mu.Lock()
	o.th.orbID, o.orb = next, next
	o.th.mu.Unlock()
	require.NoError(t, o.f.st.Q.SetThreadOrb(o.f.ctx, db.SetThreadOrbParams{OrbID: &next, UpdatedAt: 2, ID: o.th.id}))
	release()
	waitEnded(t, ended)

	o.streamProc(9, "n.1", false)
	o.status(9, "ready")
	o.send(1)
	o.read(9, 1)
	assert.Equal(t, []string{"m1"}, o.wrote)
}

// 流换了进程、旧进程没报退出：旧进程的就绪不算数，等新进程报了就绪才写给它。
func TestStreamOfNewProcWaitsForReady(t *testing.T) {
	o := newLinkOrder(t)
	o.first()
	o.up(2)
	o.streamProc(2, "b.2", false)
	assert.Equal(t, apigen.AgentStatusStarting, o.agentStatus())
	o.send(2)
	assert.Equal(t, []string{"m1", "m2"}, o.queuedMessages(), "新进程就绪之前先排着")
	o.status(2, "ready")
	o.read(2, 2)
	assert.Equal(t, []string{"m1", "m2"}, o.wrote)
}

func TestLinkOrderKinds(t *testing.T) {
	for _, kind := range []string{KindWork, KindAssistant, KindSpace} {
		t.Run(kind, func(t *testing.T) {
			o := newLinkOrder(t)
			o.th.mu.Lock()
			o.th.kind = kind
			o.th.mu.Unlock()
			o.first()
			o.up(2)
			o.stream(2, false)
			o.status(2, "ready")
			o.down(1)
			require.Equal(t, apigen.AgentStatusReady, o.agentStatus())
			o.send(4)
			o.read(2, 4)
			assert.Equal(t, []string{"m1", "m2", "m3", "m4"}, o.wrote)
		})
	}
}
