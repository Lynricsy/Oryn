package coord

import (
	"context"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 共享电脑的跨 Bot 互斥（M44 D1）：每台共享电脑一把租约，持有者是 Bot。computer_<name> 与录屏开始前取租约：同一 Bot
// 直接续期；别的 Bot 持有时最多等 computerLeaseWait（跟随 ctx 取消），等不到回 computer_busy。租约在持有者取租约的
// 对话回合全部结束时释放（StateChanged），或 computerLeaseIdle 没有调用（且没有在途调用）时到期。独立电脑不加锁。
// 同一时间至多一台共享电脑，租约按绑定键（compShared）记，删了重建也是同一把。

// CodeComputerBusy 是共享电脑正被别的 Bot 使用、排队超时（HTTP 409）。
const CodeComputerBusy = "computer_busy"

const (
	// computerLeaseWait 是排队等租约的上限。
	computerLeaseWait = 60 * time.Second
	// computerLeaseIdle 是租约在没有调用时的有效期。
	computerLeaseIdle = 2 * time.Minute
)

// leaseBook 是共享电脑的租约表；零值可用。
type leaseBook struct {
	mu     sync.Mutex
	leases map[string]*computerLease
	// now / wait / idle（仅测试）覆盖时钟、computerLeaseWait 与 computerLeaseIdle。
	now        func() time.Time
	wait, idle time.Duration
}

// computerLease 是一把有持有者的租约。
type computerLease struct {
	// holder / name 是持有的 Bot 与它的称呼（computer_busy 里给出）。
	holder, name string
	// threads 是持有者取过租约、回合还没结束的对话。
	threads map[string]bool
	// active 是在途调用数：有在途调用时不到期。
	active int
	// last 是最近一次取得或放回的时刻。
	last time.Time
	// changed 在租约释放或在途调用结束时关闭（排队者据此重查）。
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

// acquire 为 Bot botID（称呼 name，来自对话 threadID）取 key 的租约，返回调用结束时的放回函数。别的 Bot 持有时排队，
// 至多 wait；等不到回 computer_busy，ctx 结束回 ctx.Err()。
func (b *leaseBook) acquire(ctx context.Context, key, botID, name, threadID string) (func(), error) {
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
		if l != nil && l.holder != botID && l.active == 0 && now.Sub(l.last) >= b.idleFor() {
			// 空闲到期：让出
			delete(b.leases, key)
			l.notify()
			l = nil
		}
		if l == nil {
			l = &computerLease{holder: botID, threads: map[string]bool{}, changed: make(chan struct{})}
			b.leases[key] = l
		}
		if l.holder == botID {
			l.name = name
			l.threads[threadID] = true
			l.active++
			l.last = now
			b.mu.Unlock()
			return sync.OnceFunc(func() { b.put(key, l) }), nil
		}
		holder, changed := l.name, l.changed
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
			err = errf(CodeComputerBusy, "%s is using the shared computer", holder)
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

// put 放回一次调用：在途数减一并续期。租约已释放或易主时什么也不做。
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

// turnEnded 在对话 threadID 的回合结束时调用：它持有的租约里去掉这个对话，持有者没有别的对话在用时释放。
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
// 或 working → error）时释放这个对话持有的共享电脑租约。
func (s *Service) computerTurnEnded(ev threads.StateEvent) {
	if !ev.Settled() && (ev.Prev != threads.StateWorking || ev.State != threads.StateError) {
		return
	}
	s.comp.leases.turnEnded(ev.ThreadID)
}
