package portal

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
)

var errFrozen = fmt.Errorf("%w: frozen", orbs.ErrOrbNotReady)

type wakeEvent struct {
	ev  string
	err error
}

// wakeEvents 把 wakers 的测试钩子接到通道上（"join" / "leave" / "done"）。
func wakeEvents(e *env) chan wakeEvent {
	ch := make(chan wakeEvent, 64)
	e.svc.wake.hook = func(ev string, err error) { ch <- wakeEvent{ev, err} }
	return ch
}

// expectEvent 等下一个钩子事件并断言其种类，返回其错误（"done" 时为共享等待的结果）。
func expectEvent(t *testing.T, ch chan wakeEvent, want string) error {
	t.Helper()
	select {
	case got := <-ch:
		require.Equal(t, want, got.ev)
		return got.err
	case <-time.After(5 * time.Second):
		t.Fatalf("没有等到 %s", want)
		return nil
	}
}

func countCalls(calls []ensureCall) (wake, check int) {
	for _, c := range calls {
		if c.wake {
			wake++
		} else {
			check++
		}
	}
	return
}

// 同一 orb 的 N 个并发等待者共享一次唤醒：只记一次唤醒、事件到达后只复查一次，全部放行。
func TestWakeCoalescesWaiters(t *testing.T) {
	const n = 8
	e := newEnv(t)
	evs := wakeEvents(e)
	woke := make(chan struct{}, n)
	e.orbs.set(func(f *fakeOrbs) { f.usable, f.woke = errFrozen, woke })

	got := make(chan *http.Response, n)
	for range n {
		go func() { got <- e.get(portA, "/echo", e.bearer()...) }()
	}
	for range n {
		expectEvent(t, evs, "join")
	}
	<-woke
	e.orbs.set(func(f *fakeOrbs) { f.usable = nil })
	e.orbs.emit(orbs.Event{OrbID: e.orbID, Kind: orbs.EventState, From: orbs.StateWaking, To: orbs.StateResuming})
	for range n {
		resp := <-got
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	}
	expectEvent(t, evs, "done")

	calls, _, _ := e.orbs.snapshot()
	wake, check := countCalls(calls)
	assert.Equal(t, 1, wake, "只发起一次唤醒")
	assert.Equal(t, n+1, check, "每个请求一次快速判定 + 共享等待在事件后复查一次")
	assert.Empty(t, woke, "没有第二次唤醒")
	e.svc.wake.mu.Lock()
	defer e.svc.wake.mu.Unlock()
	assert.Empty(t, e.svc.wake.flights)
	assert.Zero(t, e.svc.wake.total)
	assert.Empty(t, e.svc.wake.perOrb)
}

// 等待名额满：立即 503 + Retry-After，不读服务镜像、不唤醒；名额释放后恢复。
func TestWakeBudget(t *testing.T) {
	e := newEnv(t)
	e.svc.wake.max, e.svc.wake.maxOrb = 4, 1
	evs := wakeEvents(e)
	woke := make(chan struct{}, 4)
	e.orbs.set(func(f *fakeOrbs) { f.usable, f.woke = errFrozen, woke })

	got := make(chan *http.Response, 1)
	go func() { got <- e.get(portA, "/echo", e.bearer()...) }()
	expectEvent(t, evs, "join")
	<-woke

	resp := e.get(portA, "/echo", e.bearer()...)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "3", resp.Header.Get("Retry-After"))
	assert.Equal(t, "portal_busy", errCode(t, resp))
	calls, _, _ := e.orbs.snapshot()
	wake, check := countCalls(calls)
	assert.Equal(t, 1, wake, "被拒的请求不唤醒")
	assert.Equal(t, 2, check, "被拒的请求只做了准入前的快速判定")

	// 导航请求不等待、不占名额：照常回过渡页
	resp = e.get(portA, "/", append(e.bearer(), "Accept", "text/html")...)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "2", resp.Header.Get("Retry-After"))
	<-woke

	e.orbs.set(func(f *fakeOrbs) { f.usable = nil })
	e.orbs.emit(orbs.Event{OrbID: e.orbID, Kind: orbs.EventLinkUp})
	assert.Equal(t, http.StatusOK, (<-got).StatusCode)
	expectEvent(t, evs, "done")
	assert.Equal(t, http.StatusOK, e.get(portA, "/echo", e.bearer()...).StatusCode, "名额已释放")
}

// 两级上限：每 orb 与全局各自生效，释放后可再占。
func TestWakersAdmit(t *testing.T) {
	w := newWakers(2, 1)
	relA, ok := w.admit("a")
	require.True(t, ok)
	_, ok = w.admit("a")
	assert.False(t, ok, "每 orb 上限")
	relB, ok := w.admit("b")
	require.True(t, ok)
	_, ok = w.admit("c")
	assert.False(t, ok, "全局上限")
	relA()
	relC, ok := w.admit("c")
	require.True(t, ok)
	relB()
	relC()
	assert.Zero(t, w.total)
	assert.Empty(t, w.perOrb)
}

// 等待者取消只撤销自己；最后一个等待者离开时撤销共享等待。
func TestWakeWaiterCancel(t *testing.T) {
	e := newEnv(t)
	evs := wakeEvents(e)
	woke := make(chan struct{}, 2)
	e.orbs.set(func(f *fakeOrbs) { f.usable, f.woke = errFrozen, woke })

	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	err1, err2 := make(chan error, 1), make(chan error, 1)
	go func() { err1 <- e.svc.awaitWake(ctx1, e.orbID) }()
	expectEvent(t, evs, "join")
	go func() { err2 <- e.svc.awaitWake(ctx2, e.orbID) }()
	expectEvent(t, evs, "join")
	<-woke

	cancel1()
	assert.ErrorIs(t, <-err1, context.Canceled)
	expectEvent(t, evs, "leave")
	select {
	case err := <-err2:
		t.Fatalf("另一个等待者不应受影响：%v", err)
	default:
	}

	e.orbs.set(func(f *fakeOrbs) { f.usable = nil })
	e.orbs.emit(orbs.Event{OrbID: e.orbID, Kind: orbs.EventLinkUp})
	assert.NoError(t, <-err2)
	assert.NoError(t, expectEvent(t, evs, "done"))

	// 全部等待者离开：共享等待被撤销（以 context.Canceled 结束），不再复查
	e.orbs.set(func(f *fakeOrbs) { f.usable = errFrozen })
	ctx3, cancel3 := context.WithCancel(context.Background())
	err3 := make(chan error, 1)
	go func() { err3 <- e.svc.awaitWake(ctx3, e.orbID) }()
	expectEvent(t, evs, "join")
	<-woke
	cancel3()
	assert.ErrorIs(t, <-err3, context.Canceled)
	expectEvent(t, evs, "leave")
	e.svc.wake.mu.Lock()
	assert.Empty(t, e.svc.wake.flights, "最后一个等待者离开即撤销")
	e.svc.wake.mu.Unlock()
	assert.ErrorIs(t, expectEvent(t, evs, "done"), context.Canceled)
	calls, _, _ := e.orbs.snapshot()
	wake, check := countCalls(calls)
	assert.Equal(t, 2, wake, "两次共享等待各唤醒一次")
	assert.Equal(t, 1, check, "被撤销的共享等待没有复查")
}
