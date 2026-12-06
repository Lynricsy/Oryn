package threads

import (
	"encoding/json"
	"strings"
	"testing"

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

// 只读查询不去重：带 key 也每次下发，且不带 orynKey。
func TestCommandKeyedPassiveBypasses(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	for range 2 {
		require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "k-0123456789", json.RawMessage(`{"type":"get_state"}`), func(json.RawMessage) {}))
	}
	states := framesOfType(t, sent(a), "get_state")
	require.Len(t, states, 2)
	for _, s := range states {
		assert.NotContains(t, s, orynKeyField)
	}
}

// 客户端自带的 orynKey 一律删除（只有控制面能写它）。
func TestCommandKeyedStripsClientField(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "", json.RawMessage(`{"type":"prompt","message":"hi","orynKey":"forged00"}`), func(json.RawMessage) {}))
	prompts := framesOfType(t, sent(a), "prompt")
	require.Len(t, prompts, 1)
	assert.NotContains(t, prompts[0], orynKeyField)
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
