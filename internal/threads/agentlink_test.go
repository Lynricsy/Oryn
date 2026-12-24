package threads

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// agentLink 是控制面与假 orbd 之间的一条内存 link。
type agentLink struct {
	f       *fixture
	orb     string
	gen     uint64 // 连接的代次；0 = 不标明
	cp, odd *link.Session
}

func newAgentLink(f *fixture, orb string) *agentLink {
	f.t.Helper()
	a, b := net.Pipe()
	cp, err := link.NewConnSession(a, false)
	require.NoError(f.t, err)
	od, err := link.NewConnSession(b, true)
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = cp.Close(); _ = od.Close() })
	return &agentLink{f: f, orb: orb, cp: cp, odd: od}
}

// open 在 orbd 一侧开一条 agent 流（控制面一侧交给 onAgentStream），返回 orbd 一侧读到的行（不含换行）、
// 流本身与 onAgentStream 返回时关闭的 channel。
func (l *agentLink) open(th *thread, proc string, cmdRx uint64) (*link.Stream, <-chan string, chan struct{}) {
	l.f.t.Helper()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		st, err := l.cp.AcceptStream(context.Background())
		if err != nil {
			return
		}
		defer st.Close()
		l.f.s.onAgentStream(orbs.WithLink(l.f.ctx, l.gen), l.orb, st.Header, st)
	}()
	st, err := l.odd.Open(l.f.ctx, link.StreamHeader{T: link.StreamAgent, ThreadID: th.id, Proc: proc, CmdRx: cmdRx})
	require.NoError(l.f.t, err)
	in := make(chan string, 64)
	go func() {
		defer close(in)
		for {
			line, err := st.ReadLine(1 << 20)
			if err != nil {
				return
			}
			in <- strings.TrimSuffix(string(line), "\n")
		}
	}()
	return st, in, ended
}

func nextLine(t *testing.T, in <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-in:
		require.True(t, ok, "agent 流已结束")
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("等不到 agent 流上的下一行")
		return ""
	}
}

func writeLine(t *testing.T, st *link.Stream, line string) {
	t.Helper()
	_, err := st.Write([]byte(line + "\n"))
	require.NoError(t, err)
}

func waitEnded(t *testing.T, ended chan struct{}) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("agent 流没有结束")
	}
}

// 进程代换了（流头 proc 不同）而旧进程没报 exited、也没有任何 agent.status：旧进程已下发的命令以 agent exited 结束，
// 实时缓冲重置一次，线程等 get_state 重新同步。
func TestAgentStreamProcChangeEndsOldProcess(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)

	st1, in1, _ := l.open(th, "b.1", 0)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in1))))
	writeLine(t, st1, string(agentlink.EncodeStart(1, false)))
	f.agentStatus(th, "ready")

	var mu sync.Mutex
	var replies []json.RawMessage
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"set_auto_compaction","enabled":true}`), func(resp json.RawMessage) {
		mu.Lock()
		replies = append(replies, resp)
		mu.Unlock()
	}))
	var cmdID string
	for cmdID == "" {
		line := nextLine(t, in1)
		if typ, id, _ := frameHeader(json.RawMessage(line)); typ == "set_auto_compaction" {
			cmdID = id
		}
	}
	th.mu.Lock()
	require.NotNil(t, th.pending[cmdID])
	require.True(t, th.pending[cmdID].sent, "前置条件：命令已下发")
	th.mu.Unlock()

	_, in2, _ := l.open(th, "b.2", 0)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in2))))

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(replies) == 1
	}, 5*time.Second, 10*time.Millisecond)
	var resp struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	mu.Lock()
	require.NoError(t, json.Unmarshal(replies[0], &resp))
	mu.Unlock()
	assert.False(t, resp.Success)
	assert.Equal(t, "agent exited", resp.Error)
	f.sink.mu.Lock()
	assert.Equal(t, 1, f.sink.liveResets, "旧进程的实时缓冲重置一次")
	assert.Equal(t, []bool{true}, f.sink.resetEnded, "进程换代：processEnded")
	f.sink.mu.Unlock()
	th.mu.Lock()
	assert.True(t, th.unsynced, "等新进程的 get_state 重新同步")
	th.mu.Unlock()
}

// 有意停止后拉起新进程：旧进程的 exited 已结算，新进程的 ready（ctl 通道）先于它的 agent 流到达。新流的进程代不同，
// 但旧进程已结算过，不能再按「没报 exited 就换了代」结算一次：那会让新进程已下发的命令以 agent exited 结束、
// 置 unsynced，而重新同步的 get_state 早于新回合开始，会把新回合的 working 覆盖成 false。
func TestAgentStreamAfterExitedIsNotProcChange(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)

	st1, in1, _ := l.open(th, "b.1", 0)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in1))))
	writeLine(t, st1, string(agentlink.EncodeStart(1, false)))
	f.agentStatus(th, "ready")
	f.agentStatus(th, "exited")
	f.agentStatus(th, "ready") // 新进程的 ready 先于它的 agent 流
	f.sink.mu.Lock()
	resets := f.sink.liveResets
	f.sink.mu.Unlock()

	_, in2, _ := l.open(th, "b.2", 0)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in2))))
	require.Eventually(t, func() bool {
		th.mu.Lock()
		defer th.mu.Unlock()
		return th.rxProc == "b.2"
	}, 5*time.Second, 10*time.Millisecond)
	f.sink.mu.Lock()
	assert.Equal(t, resets, f.sink.liveResets, "旧进程已结算过，不再重置")
	f.sink.mu.Unlock()
	th.mu.Lock()
	assert.False(t, th.unsynced, "不需要重新同步")
	assert.True(t, th.procReady, "新进程的就绪保留")
	th.mu.Unlock()
}

// 同一进程代换流：orbd 没确认的命令行在新流的 hello 之后按流头 cmdRx 重发，已读入的不再重发。
func TestAgentStreamResendsUnackedCommands(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)

	st1, in1, ended1 := l.open(th, "b.1", 0)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in1))))
	// 挂流时 agent 尚未就绪（不下发自动命令）；之后就绪，两条命令直接写上流
	th.mu.Lock()
	th.agentStatus = apigen.AgentStatusReady
	th.mu.Unlock()
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"set_auto_retry","enabled":true}`), func(json.RawMessage) {}))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"set_auto_compaction","enabled":true}`), func(json.RawMessage) {}))
	first, second := nextLine(t, in1), nextLine(t, in1)
	typ, _, _ := frameHeader(json.RawMessage(first))
	require.Equal(t, "set_auto_retry", typ)
	typ, _, _ = frameHeader(json.RawMessage(second))
	require.Equal(t, "set_auto_compaction", typ)

	// orbd 读走两行但不确认就关流；它只交给了进程第一行
	_ = st1.Close()
	waitEnded(t, ended1)

	_, in2, _ := l.open(th, "b.1", 1)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(t, in2))))
	assert.Equal(t, second, nextLine(t, in2), "hello 之后先重发没读入的那一行")
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case line, ok := <-in2:
			if !ok {
				return
			}
			assert.NotEqual(t, first, line, "已读入的命令不再重发")
			continue
		case <-deadline:
		}
		break
	}
}

// 控制面把已处理到的帧序号写进下一条流的 hello。
func TestAgentStreamHelloReportsProcessed(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	l := newAgentLink(f, orb)

	st1, in1, ended1 := l.open(th, "b.1", 0)
	hello, err := agentlink.Decode[agentlink.Hello]([]byte(nextLine(t, in1)))
	require.NoError(t, err)
	require.Equal(t, uint64(0), hello.Rx)
	writeLine(t, st1, string(agentlink.EncodeStart(1, false)))
	for range 5 {
		writeLine(t, st1, `{"type":"queue_update","steering":[],"followUp":[]}`)
	}
	_ = st1.Close()
	waitEnded(t, ended1)

	_, in2, _ := l.open(th, "b.1", 0)
	line := nextLine(t, in2)
	require.Equal(t, agentlink.TypeHello, agentlink.ControlType([]byte(line)))
	hello, err = agentlink.Decode[agentlink.Hello]([]byte(line))
	require.NoError(t, err)
	assert.Equal(t, uint64(5), hello.Rx)
}

func TestRouteCommandRejectsLinkControl(t *testing.T) {
	route, _ := RouteCommand(json.RawMessage(`{"type":"oryn_link_ack","rx":9}`))
	assert.Equal(t, RouteInvalidFrame, route)
}
