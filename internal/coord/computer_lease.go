package coord

import (
	"context"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 助手电脑的互斥，两种形态（经执行器的 computer_<name> 与录屏开始前取；computer_status / upload / download 不取）：
//
//   - M45 D3 屏幕锁（orbd 声明了 desktop-screens）：每块屏一把，键为 <绑定键>/<屏幕>，持有者是对话。同一对话直接续期；
//     别的对话（同一 Bot 的另一个对话；共享电脑上别的 Bot 各用自己的屏，不会撞上）最多等 computerLeaseWait，等不到回
//     screen_busy（写明持有对话的标题）。独立电脑同样按屏加锁：它只有 main、只属于一个 Bot，锁只管这个 Bot 的多个对话
//     ——它们共用一块屏，与共享电脑上同一 Bot 的两个对话是同一种踩踏。
//   - M44 D1 整机租约（旧 orbd 降级）：每台共享电脑一把，键为 compShared，持有者是 Bot；同一 Bot 直接续期，别的 Bot
//     等不到回 computer_busy。独立电脑不加锁（M44 行为不变）。
//
// 两种都在持有者取锁的对话回合全部结束时释放（StateChanged），或 computerLeaseIdle 没有调用（且没有在途调用）时到期。

// CodeComputerBusy 是共享电脑正被别的 Bot 使用、排队超时（M44 整机租约，HTTP 409）。
const CodeComputerBusy = "computer_busy"

// CodeScreenBusy 是这块屏正被同一 Bot 的另一个对话使用、排队超时（M45 屏幕锁，HTTP 409）。
const CodeScreenBusy = "screen_busy"

const (
	// computerLeaseWait 是排队等锁的上限。
	computerLeaseWait = 60 * time.Second
	// computerLeaseIdle 是锁在没有调用时的有效期。
	computerLeaseIdle = 2 * time.Minute
)

// leaseBook 是助手电脑的锁表（屏幕锁与整机租约共用）；零值可用。
type leaseBook struct {
	mu     sync.Mutex
	leases map[string]*computerLease
	// now / wait / idle（仅测试）覆盖时钟、computerLeaseWait 与 computerLeaseIdle。
	now        func() time.Time
	wait, idle time.Duration
}

// computerLease 是一把有持有者的锁。
type computerLease struct {
	// holder / name 是持有者（屏幕锁为对话 id，整机租约为 Bot id）与它的称呼（排队超时的错误里给出）。
	holder, name string
	// threads 是持有者取过锁、回合还没结束的对话（屏幕锁只有持有对话自己）。
	threads map[string]bool
	// active 是在途调用数：有在途调用时不到期。
	active int
	// last 是最近一次取得或放回的时刻。
	last time.Time
	// changed 在锁释放或在途调用结束时关闭（排队者据此重查）。
	changed chan struct{}
}

func (b *leaseBook) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

func (b *leaseBook) idleFor() time.Duration {
	if b.idle > 0 {
		return b.idle
	}
	return computerLeaseIdle
}

// notify 叫醒排队者并换一个新的通知通道；调用方持 b.mu。
func (l *computerLease) notify() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// leaseBusy 生成排队超时的错误（参数为持有者与它的称呼）；在 b.mu 之外调用，可以读库。
type leaseBusy func(holder, name string) error

// acquire 为持有者 holder（称呼 name，来自对话 threadID）取 key 的锁，返回调用结束时的放回函数。别的持有者在用时排队，
// 至多 wait；等不到回 busy 给出的错误，ctx 结束回 ctx.Err()。
func (b *leaseBook) acquire(ctx context.Context, key, holder, name, threadID string, busy leaseBusy) (func(), error) {
	wait := computerLeaseWait
	if b.wait > 0 {
		wait = b.wait
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		b.mu.Lock()
		if b.leases == nil {
			b.leases = map[string]*computerLease{}
		}
		now := b.clock()
		l := b.leases[key]
		if l != nil && l.holder != holder && l.active == 0 && now.Sub(l.last) >= b.idleFor() {
			// 空闲到期：让出
			delete(b.leases, key)
			l.notify()
			l = nil
		}
		if l == nil {
			l = &computerLease{holder: holder, threads: map[string]bool{}, changed: make(chan struct{})}
			b.leases[key] = l
		}
		if l.holder == holder {
			l.name = name
			l.threads[threadID] = true
			l.active++
			l.last = now
			b.mu.Unlock()
			return sync.OnceFunc(func() { b.put(key, l) }), nil
		}
		cur, curName, changed := l.holder, l.name, l.changed
		// 没有在途调用时，到期那一刻也要重查
		var (
			expiry *time.Timer
			expC   <-chan time.Time
		)
		if l.active == 0 {
			expiry = time.NewTimer(max(b.idleFor()-now.Sub(l.last), time.Millisecond))
			expC = expiry.C
		}
		b.mu.Unlock()
		var err error
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-deadline.C:
			err = busy(cur, curName)
		case <-changed:
		case <-expC:
		}
		if expiry != nil {
			expiry.Stop()
		}
		if err != nil {
			return nil, err
		}
	}
}

// put 放回一次调用：在途数减一并续期。锁已释放或易主时什么也不做。
func (b *leaseBook) put(key string, l *computerLease) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.leases[key] != l {
		return
	}
	l.active--
	l.last = b.clock()
	l.notify()
}

// turnEnded 在对话 threadID 的回合结束时调用：它持有的锁里去掉这个对话，持有者没有别的对话在用时释放。
func (b *leaseBook) turnEnded(threadID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, l := range b.leases {
		if !l.threads[threadID] {
			continue
		}
		delete(l.threads, threadID)
		if len(l.threads) == 0 {
			delete(b.leases, key)
			l.notify()
		}
	}
}

// holder 返回 key 的当前持有者（没有时为空；仅测试与状态用）。
func (b *leaseBook) holder(key string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l := b.leases[key]; l != nil {
		return l.holder
	}
	return ""
}

// computerTurnEnded 接 StateChanged（持线程锁：只动内存）：回合结束（working → idle / 只剩确认卡的 awaiting_input，
// 或 working → error）时释放这个对话持有的屏幕锁与共享电脑租约。
func (s *Service) computerTurnEnded(ev threads.StateEvent) {
	if !ev.Settled() && (ev.Prev != threads.StateWorking || ev.State != threads.StateError) {
		return
	}
	s.comp.leases.turnEnded(ev.ThreadID)
}
