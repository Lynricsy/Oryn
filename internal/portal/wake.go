package portal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/orbs"
)

// 冻结 orb 的唤醒等待（非导航请求）。
//
// 以前每个请求各自调 EnsureUsable(wake=true, 25s)：各记一次交互、各发一次唤醒，再各自每 100ms 读一次 orb 行，
// 且这一切发生在代理连接名额（每 orb 256 / 匿名 64）登记之前——一个冻结的公开 orb 能让任意多个匿名请求
// 同时挂在控制面唯一的 SQLite 连接上轮询。现在：
//   - 准入：读服务镜像、记交互、发唤醒之前先占等待名额（全局 + 每 orb 两级），满了立即 503 + Retry-After，不排队；
//   - 单飞：同一 orb 的等待者共享一次「唤醒 + 等待可用」，由一个与请求解耦的 goroutine 执行；
//     等待者取消只撤销自己，最后一个等待者离开时撤销这次共享等待；
//   - 通知：可用性只在 orb 事件（状态变化、link_up 等，经 orbs.Service.Subscribe）到达时复查；
//     另有退避的兜底复查，防止某条路径漏发事件时一直等到期限。
const (
	maxWakeWaiters    = 512 // 全部 orb 合计同时等待唤醒的请求数
	maxOrbWakeWaiters = 64  // 单个 orb 同时等待唤醒的请求数
	wakePollMin       = time.Second
	wakePollMax       = 5 * time.Second
)

// wakeFlight 是一个 orb 当前的共享唤醒等待。refs/failed 由 wakers.mu 保护；err 在 done 关闭前写定。
type wakeFlight struct {
	refs   int
	failed bool          // 等待期间收到了进入 failed 的状态事件
	kick   chan struct{} // 容量 1：有该 orb 的事件到达，需要复查可用性
	done   chan struct{}
	err    error
	cancel context.CancelFunc
}

// wakers 是唤醒等待的准入计数与各 orb 的共享等待。
type wakers struct {
	mu          sync.Mutex
	max, maxOrb int
	total       int
	perOrb      map[string]int
	flights     map[string]*wakeFlight

	// 仅供测试：等待者加入 / 离开共享等待、共享等待结束（"join" / "leave" / "done"）之后调用（不持锁）。
	hook func(ev string, err error)
}

func newWakers(maxTotal, maxOrb int) *wakers {
	return &wakers{max: maxTotal, maxOrb: maxOrb, perOrb: map[string]int{}, flights: map[string]*wakeFlight{}}
}

func (w *wakers) fire(ev string, err error) {
	if w.hook != nil {
		w.hook(ev, err)
	}
}

// admit 占一个等待名额；全局或该 orb 已满时返回 ok=false（调用方立即拒绝，不排队）。release 恰好调用一次。
func (w *wakers) admit(orbID string) (release func(), ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.total >= w.max || w.perOrb[orbID] >= w.maxOrb {
		return nil, false
	}
	w.total++
	w.perOrb[orbID]++
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.total--
		if n := w.perOrb[orbID] - 1; n > 0 {
			w.perOrb[orbID] = n
		} else {
			delete(w.perOrb, orbID)
		}
	}, true
}

// notify 是 orb 事件回调：在 orbs 发事件的 goroutine 上同步执行，只做标记与非阻塞投递。
func (w *wakers) notify(ev orbs.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.flights[ev.OrbID]
	if f == nil {
		return
	}
	if ev.Kind == orbs.EventState && ev.To == orbs.StateFailed {
		f.failed = true
	}
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

// leave 撤销一个等待者；最后一个离开时撤销共享等待（之后的请求会新起一次）。
func (w *wakers) leave(orbID string, f *wakeFlight) {
	w.mu.Lock()
	f.refs--
	last := f.refs == 0 && w.flights[orbID] == f
	if last {
		delete(w.flights, orbID)
	}
	w.mu.Unlock()
	w.fire("leave", nil) // 先于撤销：测试据此看到 leave 必在被撤销等待的 done 之前
	if last {
		f.cancel()
	}
}

// finish 发布共享等待的结果；之后到来的请求重新判定、按需新起一次。
func (w *wakers) finish(orbID string, f *wakeFlight, err error) {
	w.mu.Lock()
	if w.flights[orbID] == f {
		delete(w.flights, orbID)
	}
	f.err = err
	close(f.done)
	w.mu.Unlock()
	f.cancel()
	w.fire("done", err)
}

func (w *wakers) isFailed(f *wakeFlight) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return f.failed
}

// awaitWake 加入（或新起）orb 的共享唤醒等待，直到 orb 可用、等待失败或 ctx 结束。
// 调用方须已经通过 admit 占到名额。
func (s *Service) awaitWake(ctx context.Context, orbID string) error {
	w := s.wake
	w.mu.Lock()
	f := w.flights[orbID]
	if f == nil {
		// 共享等待不随发起它的请求结束：它的生命周期由等待者引用计数决定
		fctx, cancel := context.WithCancel(context.Background())
		f = &wakeFlight{kick: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel}
		w.flights[orbID] = f
		go func() { w.finish(orbID, f, s.runWake(fctx, orbID, f)) }()
	}
	f.refs++
	w.mu.Unlock()
	w.fire("join", nil)

	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		w.leave(orbID, f)
		return ctx.Err()
	}
}

// runWake 记一次交互并按需唤醒（EnsureUsable wait=0 只发起、不轮询），然后在 orb 事件或兜底复查时
// 判定可用性，至多 s.wakeWait。
func (s *Service) runWake(ctx context.Context, orbID string, f *wakeFlight) error {
	err := s.orbs.EnsureUsable(ctx, orbID, featurePortal, true, 0)
	if !errors.Is(err, orbs.ErrOrbNotReady) || errors.Is(err, orbs.ErrOrbLost) {
		return err
	}
	deadline := time.NewTimer(s.wakeWait)
	defer deadline.Stop()
	poll := s.wakePoll
	fallback := time.NewTimer(poll)
	defer fallback.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("%w: orb %s did not become ready within %s", orbs.ErrOrbNotReady, orbID, s.wakeWait)
		case <-f.kick:
		case <-fallback.C:
			poll = min(poll*2, wakePollMax)
		}
		if s.wake.isFailed(f) {
			return fmt.Errorf("%w: orb %s failed", orbs.ErrOrbNotReady, orbID)
		}
		err := s.orbs.EnsureUsable(ctx, orbID, featurePortal, false, 0)
		if !errors.Is(err, orbs.ErrOrbNotReady) || errors.Is(err, orbs.ErrOrbLost) {
			return err
		}
		fallback.Reset(poll)
	}
}
