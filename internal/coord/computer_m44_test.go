package coord

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M44 方案 7：电脑按 Bot 绑定（shared / none / 独立电脑）与共享电脑的跨 Bot 租约。

// compConv 开一个属于 Bot botID 的助手对话。
func (e *env) compConv(botID string) apigen.Thread {
	e.t.Helper()
	conv, err := e.c.CreateConversation(e.ctx, threads.CoordinatorParams{BotID: botID})
	require.NoError(e.t, err)
	return conv
}

// bashCall 以对话 conv 调一次 computer_bash（ctx 可取消）。
func (e *env) bashCall(ctx context.Context, conv apigen.Thread) threads.HostToolResult {
	return e.c.HostToolCall(ctx, threads.HostToolCall{ThreadID: conv.ID, Kind: threads.KindAssistant, CallID: "h-b",
		Name: "computer_bash", Args: json.RawMessage(`{"command":"id"}`)})
}

// 三种绑定的解析：shared 用共享电脑；own 建一台独立电脑并改绑，之后用它；none 工具表里没有 computer_*（computer 组不出现），
// 直接调用回 computer_unavailable。
func TestComputerBindingResolve(t *testing.T) {
	e := newEnv(t, true)
	m := newCompMachines()
	e.c.SetMachines(m)
	b, _ := e.specialBot("Scout", bots.CreatedByOwner)
	conv := e.compConv(b.ID)

	id, err := e.c.useComputer(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, "orb_comp", id, "缺省用共享电脑")

	st, err := e.c.SetComputerBinding(e.ctx, b.ID, computerBindingOwn)
	require.NoError(t, err)
	own := deref(st.OrbID)
	require.NotEmpty(t, own)
	assert.Equal(t, own, deref(st.Binding))
	assert.Equal(t, []string{"/", b.ID + ":/"}, m.creates)
	got, err := e.c.useComputer(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, own, got, "独立电脑")
	got, err = e.c.useComputer(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	assert.Equal(t, "orb_comp", got, "主 Bot 仍用共享电脑")
	assert.Equal(t, 2, m.count(string(apigen.MethodComputerStart)), "工具定义按电脑各取一次")
	require.False(t, e.call(conv, "computer_bash", `{"command":"id"}`, true).IsError, "独立电脑的工具定义已缓存")
	var label any
	for _, d := range e.c.computerDefs(e.ctx, own) {
		if d["name"] == "computer_bash" {
			label = d["label"]
		}
	}
	assert.Equal(t, "computer_bash · "+own, label)

	_, err = e.c.SetComputerBinding(e.ctx, b.ID, bots.ComputerNone)
	require.NoError(t, err)
	r := e.call(conv, ToolComputerStatus, `{}`, true)
	assert.Equal(t, CodeComputerUnavailable, errCodeOf(t, r))
	assert.Equal(t, CodeComputerUnavailable, errCodeOf(t, e.call(conv, "computer_bash", `{"command":"id"}`, true)))
	_, err = e.c.useComputer(e.ctx, b.ID)
	assert.Equal(t, CodeComputerUnavailable, errCode(err))
	for _, n := range compToolNames(ToolDefs(e.c.assistantToolSet(e.ctx, e.row(conv.ID), false))) {
		assert.False(t, strings.HasPrefix(n, computerToolPrefix), "none 的工具表里不该有 %s", n)
	}
	prof, err := e.c.AgentProfile(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.NotContains(t, prof.SystemPrompt, "- computer (", "computer 组不出现在目录里")
	assert.Equal(t, CodeInvalid, errCode(func() error { _, err := e.c.SetComputerBinding(e.ctx, b.ID, "orb-x"); return err }()))
	_, err = e.c.ComputerStatus(e.ctx, "bot_nope")
	assert.Equal(t, CodeNotFound, errCode(err))
}

// 绑定的独立电脑被删、删除中或失败：computer_unavailable，不重建也不退回共享电脑；冻结仍自动唤醒。
func TestComputerOwnUnavailable(t *testing.T) {
	e := newEnv(t, true)
	m := newCompMachines()
	e.c.SetMachines(m)
	b, _ := e.specialBot("Scout", bots.CreatedByOwner)
	conv := e.compConv(b.ID)
	st, err := e.c.SetComputerBinding(e.ctx, b.ID, computerBindingOwn)
	require.NoError(t, err)
	own := deref(st.OrbID)

	m.cmu.Lock()
	m.own[b.ID].State, m.own[b.ID].Features = apigen.OrbState(orbs.StateFrozen), nil
	m.cmu.Unlock()
	got, err := e.c.useComputer(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, own, got)
	assert.Equal(t, 1, m.count("wake"), "冻结的独立电脑自动唤醒")

	for _, state := range []string{orbs.StateFailed, orbs.StateDeleting} {
		m.cmu.Lock()
		m.own[b.ID].State, m.own[b.ID].Features = apigen.OrbState(state), nil
		m.cmu.Unlock()
		_, err = e.c.useComputer(e.ctx, b.ID)
		assert.Equal(t, CodeComputerUnavailable, errCode(err), state)
	}
	m.cmu.Lock()
	delete(m.own, b.ID)
	m.cmu.Unlock()
	r := e.call(conv, ToolComputerStatus, `{}`, true)
	assert.Equal(t, CodeComputerUnavailable, errCodeOf(t, r))
	assert.Contains(t, r.Text, "Settings → Bots")
	_, err = e.c.WakeComputer(e.ctx, b.ID)
	assert.Equal(t, CodeComputerUnavailable, errCode(err))
	st, err = e.c.ComputerStatus(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Nil(t, st.OrbID)
	assert.Equal(t, own, deref(st.Binding), "绑定不变")

	assert.Len(t, m.creates, 1, "不重建")
	m.cmu.Lock()
	assert.Nil(t, m.orb, "不退回共享电脑")
	m.cmu.Unlock()

	// 换一台：own 发现没有可用的独立电脑，新建并改绑
	st, err = e.c.SetComputerBinding(e.ctx, b.ID, computerBindingOwn)
	require.NoError(t, err)
	assert.NotEqual(t, own, deref(st.OrbID))
	assert.Len(t, m.creates, 2)
	_, err = e.c.useComputer(e.ctx, b.ID)
	require.NoError(t, err)
}

// 两个 Bot 抢共享电脑：同一 Bot 连续调用不等待；别的 Bot 排队，持有者回合结束后拿到；等不到回 computer_busy（写明持有者）；
// 空闲 2 分钟到期；排队可随 ctx 取消；独立电脑不加锁。
func TestComputerSharedLease(t *testing.T) {
	e := newEnv(t, true)
	m := newCompMachines()
	e.c.SetMachines(m)
	b, _ := e.specialBot("Scout", bots.CreatedByOwner)
	a := e.assistant()
	conv := e.compConv(b.ID)
	_, err := e.c.useComputer(e.ctx, bots.PrimaryID)
	require.NoError(t, err)

	var (
		mu  sync.Mutex
		now = time.Unix(1_000_000, 0)
	)
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	e.c.comp.leases.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	e.c.comp.leases.wait = 400 * time.Millisecond

	require.False(t, e.bashCall(e.ctx, a).IsError)
	assert.Equal(t, bots.PrimaryID, e.c.comp.leases.holder(compShared))
	start := time.Now()
	require.False(t, e.bashCall(e.ctx, a).IsError)
	assert.Less(t, time.Since(start), 200*time.Millisecond, "同一 Bot 直接续期")

	// B 排队；A 的回合结束（working → idle）后拿到
	done := make(chan threads.HostToolResult, 1)
	go func() { done <- e.bashCall(e.ctx, conv) }()
	select {
	case r := <-done:
		t.Fatalf("别的 Bot 持有时应排队：%s", r.Text)
	case <-time.After(100 * time.Millisecond):
	}
	e.c.StateChanged(threads.StateEvent{ThreadID: a.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	select {
	case r := <-done:
		require.False(t, r.IsError, r.Text)
	case <-time.After(5 * time.Second):
		t.Fatal("持有者回合结束后排队者没有拿到租约")
	}
	assert.Equal(t, b.ID, e.c.comp.leases.holder(compShared))

	// A 等不到：computer_busy
	r := e.bashCall(e.ctx, a)
	assert.Equal(t, CodeComputerBusy, errCodeOf(t, r))
	assert.Contains(t, r.Text, "Scout is using the shared computer")

	// 排队可随 ctx 取消
	ctx, cancel := context.WithCancel(e.ctx)
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	r = e.bashCall(ctx, a)
	assert.True(t, r.IsError)
	assert.Less(t, time.Since(start), 300*time.Millisecond, "取消后不再等")

	// B 空闲 2 分钟：到期，A 直接拿到
	advance(2*time.Minute + time.Second)
	start = time.Now()
	require.False(t, e.bashCall(e.ctx, a).IsError)
	assert.Less(t, time.Since(start), 200*time.Millisecond)
	assert.Equal(t, bots.PrimaryID, e.c.comp.leases.holder(compShared))

	// 回合在 error 中结束同样释放
	e.c.StateChanged(threads.StateEvent{ThreadID: a.ID, Prev: threads.StateWorking, State: threads.StateError})
	assert.Empty(t, e.c.comp.leases.holder(compShared))

	// 独立电脑不加锁：A 持有共享电脑时，B 用自己的电脑不等待
	require.False(t, e.bashCall(e.ctx, a).IsError)
	_, err = e.c.SetComputerBinding(e.ctx, b.ID, computerBindingOwn)
	require.NoError(t, err)
	_, err = e.c.useComputer(e.ctx, b.ID)
	require.NoError(t, err)
	start = time.Now()
	r = e.bashCall(e.ctx, conv)
	require.False(t, r.IsError, r.Text)
	assert.Less(t, time.Since(start), 200*time.Millisecond)
	assert.Equal(t, bots.PrimaryID, e.c.comp.leases.holder(compShared))
}

// 在途调用期间租约不到期：持有者的长调用跑着时，别的 Bot 即使过了 2 分钟也只能排队。
func TestComputerLeaseHeldWhileCalling(t *testing.T) {
	var book leaseBook
	now := time.Unix(1_000_000, 0)
	book.now = func() time.Time { return now }
	book.wait = 100 * time.Millisecond
	release, err := book.acquire(context.Background(), compShared, "bot_a", "A", "T-a", computerBusy)
	require.NoError(t, err)
	now = now.Add(10 * time.Minute)
	_, err = book.acquire(context.Background(), compShared, "bot_b", "B", "T-b", computerBusy)
	assert.Equal(t, CodeComputerBusy, errCode(err))
	release()
	release() // 重复放回无害
	_, err = book.acquire(context.Background(), compShared, "bot_b", "B", "T-b", computerBusy)
	assert.Equal(t, CodeComputerBusy, errCode(err), "放回即续期")
	now = now.Add(computerLeaseIdle)
	rb, err := book.acquire(context.Background(), compShared, "bot_b", "B", "T-b", computerBusy)
	require.NoError(t, err)
	rb()
	assert.Equal(t, "bot_b", book.holder(compShared))
}
