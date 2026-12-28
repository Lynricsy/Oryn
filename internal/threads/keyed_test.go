package threads

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 同一个 key：在途时重发只把应答改投新连接，结束后重发立即重放原应答，命令只下发一次且带 orynKey。
func TestCommandKeyedDispatchesOnce(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	const key = "k-0123456789"
	frame := json.RawMessage(`{"type":"prompt","message":"hi"}`)

	var first, second, third []json.RawMessage
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, key, frame, func(b json.RawMessage) { first = append(first, b) }))
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, key, frame, func(b json.RawMessage) { second = append(second, b) }))
	prompts := framesOfType(t, sent(a), "prompt")
	require.Len(t, prompts, 1, "在途重发不再下发")
	assert.Contains(t, prompts[0], `"orynKey":"`+key+`"`)

	f.respond(th, prompts[0], true, "")
	assert.Empty(t, first, "应答改投重发的连接")
	require.Len(t, second, 1)
	assert.Contains(t, string(second[0]), `"success":true`)

	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, key, frame, func(b json.RawMessage) { third = append(third, b) }))
	assert.Equal(t, second, third, "已结束：重放原应答")
	assert.Empty(t, framesOfType(t, sent(a), "prompt"), "已结束的重发不再下发")
}

// 只读查询在途时，重连后的重发不再下发、应答改投最后一次重发的连接；应答不保留，之后同一个 key 重新下发。
// 帧不带 orynKey。
func TestCommandKeyedPassiveJoinsInFlight(t *testing.T) {
	const key = "k-0123456789"
	frame := json.RawMessage(`{"type":"get_subagent_messages","subagentId":"A"}`)
	for name, status := range map[string]apigen.AgentStatus{
		"agent 就绪":  apigen.AgentStatusReady,
		"agent 启动中": apigen.AgentStatusStarting,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			a := fakeAgent(16)
			attach(th, a, status)

			var got []int
			for i := range 5 {
				ctx, cancel := context.WithCancel(f.ctx)
				require.NoError(t, f.s.CommandKeyed(ctx, th.id, key, frame, func(json.RawMessage) { got = append(got, i) }))
				cancel() // 连接断开
			}
			if status != apigen.AgentStatusReady {
				require.Empty(t, framesOfType(t, sent(a), "get_subagent_messages"), "就绪前只排队")
				th.mu.Lock()
				th.agentStatus = apigen.AgentStatusReady
				f.s.dispatchReadyLocked(f.ctx, th)
				th.mu.Unlock()
			}
			queries := framesOfType(t, sent(a), "get_subagent_messages")
			require.Len(t, queries, 1, "在途重发不再下发")
			assert.NotContains(t, queries[0], orynKeyField)

			f.respond(th, queries[0], true, `{"messages":[]}`)
			assert.Equal(t, []int{4}, got, "应答只交给最后一次重发的连接")

			require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, key, frame, func(json.RawMessage) {}))
			assert.Len(t, framesOfType(t, sent(a), "get_subagent_messages"), 1, "已结束的查询重新下发，不重放旧应答")
		})
	}
}

// 客户端自带的 orynKey 一律删除，换成控制面自己补的（只有控制面能写它）；带保留前缀的也一样。放在嵌套字段里的不起作用，
// 照常补键。
func TestCommandKeyedStripsClientField(t *testing.T) {
	for name, field := range map[string]string{
		"普通键":    `"orynKey":"forged00"`,
		"补键的前缀":  `"orynKey":"` + keylessPrefix + `forged00"`,
		"电报的前缀":  `"orynKey":"` + TelegramKeyPrefix + `forged00"`,
		"放在嵌套字段": `"meta":{"orynKey":"forged00"}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			a := fakeAgent(16)
			attach(th, a, apigen.AgentStatusReady)
			require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "", json.RawMessage(`{"type":"prompt","message":"hi",`+field+`}`), func(json.RawMessage) {}))
			prompts := framesOfType(t, sent(a), "prompt")
			require.Len(t, prompts, 1)
			var got struct{ OrynKey string }
			require.NoError(t, json.Unmarshal([]byte(prompts[0]), &got))
			assert.True(t, strings.HasPrefix(got.OrynKey, keylessPrefix), prompts[0])
			assert.NotContains(t, got.OrynKey, "forged00")
		})
	}
}

// 同步拒绝的命令不记住 key：同一个 key 的下一条命令照常下发。
func TestCommandKeyedRejectedIsNotRemembered(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	const key = "k-0123456789"
	err := f.s.CommandKeyed(f.ctx, th.id, key, json.RawMessage(`{"type":"login"}`), func(json.RawMessage) {})
	require.Error(t, err)
	assert.Equal(t, err, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"login"}`), func(json.RawMessage) {}), "与 Command 的拒绝相同")

	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, key, json.RawMessage(`{"type":"prompt","message":"hi"}`), func(json.RawMessage) {}))
	prompts := framesOfType(t, sent(a), "prompt")
	require.Len(t, prompts, 1)
	assert.True(t, strings.Contains(prompts[0], key))
}

// gatedDispatch 是停在受理中的 dispatch：每次调用先报到 entered，再等 release 给出这次的同步结果。
type gatedDispatch struct {
	calls   atomic.Int32
	entered chan struct{}
	release chan error
}

func newGatedDispatch() *gatedDispatch {
	return &gatedDispatch{entered: make(chan struct{}, 4), release: make(chan error, 4)}
}

func (g *gatedDispatch) dispatch(_ context.Context, _ string, _ json.RawMessage, _ func(json.RawMessage)) error {
	g.calls.Add(1)
	g.entered <- struct{}{}
	return <-g.release
}

// keyedCall 在后台跑一次 commandKeyed，返回它的结果通道。
func keyedCall(f *fixture, ctx context.Context, threadID, key string, d dispatchFunc, reply func(json.RawMessage)) <-chan error {
	out := make(chan error, 1)
	go func() {
		out <- f.s.commandKeyed(ctx, threadID, key, json.RawMessage(`{"type":"prompt","message":"hi"}`), reply, d)
	}()
	return out
}

func waitEntered(t *testing.T, g *gatedDispatch) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch 没有被调用")
	}
}

// 首次下发还在受理中时同 key 重发：不能先回成功。首个被拒（队列满）后重发按新命令下发，结果如实返回。
func TestCommandKeyedDuplicateWaitsForRejection(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	const key = "k-0123456789"
	g := newGatedDispatch()
	nop := func(json.RawMessage) {}

	first := keyedCall(f, f.ctx, th.id, key, g.dispatch, nop)
	waitEntered(t, g)
	second := keyedCall(f, f.ctx, th.id, key, g.dispatch, nop)
	select {
	case err := <-second:
		t.Fatalf("首个请求受理前重发就返回了：%v", err)
	case <-time.After(100 * time.Millisecond):
	}

	full := errf("queue_full", "thread command queue is full")
	g.release <- full
	assert.ErrorIs(t, <-first, full)
	// 重发接手成为新命令：再下发一次，仍然队列满 → 报错，不是成功
	waitEntered(t, g)
	g.release <- full
	assert.ErrorIs(t, <-second, full)
	assert.Equal(t, int32(2), g.calls.Load())
}

// 首个被拒、重发下发成功：重发返回成功，整个过程只受理一次。
func TestCommandKeyedDuplicateRetriesAfterRejection(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	const key = "k-0123456789"
	g := newGatedDispatch()
	nop := func(json.RawMessage) {}

	first := keyedCall(f, f.ctx, th.id, key, g.dispatch, nop)
	waitEntered(t, g)
	second := keyedCall(f, f.ctx, th.id, key, g.dispatch, nop)
	g.release <- errf("queue_full", "thread command queue is full")
	require.Error(t, <-first)
	waitEntered(t, g)
	g.release <- nil
	require.NoError(t, <-second)

	// 已受理：之后同 key 再发不再下发
	require.NoError(t, f.s.commandKeyed(f.ctx, th.id, key, json.RawMessage(`{"type":"prompt","message":"hi"}`), nop, g.dispatch))
	assert.Equal(t, int32(2), g.calls.Load())
}

// 首个受理成功：等着的重发不再下发，应答改投给它。
func TestCommandKeyedDuplicateJoinsAccepted(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	const key = "k-0123456789"
	var finish func(json.RawMessage)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	d := func(_ context.Context, _ string, _ json.RawMessage, reply func(json.RawMessage)) error {
		finish = reply
		entered <- struct{}{}
		<-release
		return nil
	}
	var got []json.RawMessage
	first := keyedCall(f, f.ctx, th.id, key, d, func(json.RawMessage) { t.Error("应答应改投重发的调用方") })
	<-entered
	second := keyedCall(f, f.ctx, th.id, key, d, func(b json.RawMessage) { got = append(got, b) })
	close(release)
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	finish(json.RawMessage(`{"success":true}`))
	require.Len(t, got, 1)
	assert.JSONEq(t, `{"success":true}`, string(got[0]))
}

// 等首个请求受理时调用方的 ctx 取消：立即返回 ctx 的错误，不影响首个请求。
func TestCommandKeyedDuplicateWaitHonorsContext(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	const key = "k-0123456789"
	g := newGatedDispatch()
	nop := func(json.RawMessage) {}

	first := keyedCall(f, f.ctx, th.id, key, g.dispatch, nop)
	waitEntered(t, g)
	ctx, cancel := context.WithCancel(f.ctx)
	second := keyedCall(f, ctx, th.id, key, g.dispatch, nop)
	cancel()
	assert.ErrorIs(t, <-second, context.Canceled)
	g.release <- nil
	require.NoError(t, <-first)
	assert.Equal(t, int32(1), g.calls.Load())
}
