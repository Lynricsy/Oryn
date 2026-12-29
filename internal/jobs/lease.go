package jobs

import (
	"container/list"
	"sync"
	"time"
)

// 长轮询上限 60 秒，供应端给请求另留 15 秒；反代示例的读写超时是 1 小时。
// 这不是持久化下线记录：重启、超时或超量淘汰后，反代才送来的旧请求仍可能续租、
// 领走任务直到认领租约到期。旧协议没有代次，不能把没发 bye 的正常重连也拒掉。
const (
	exitRetention = 3 * time.Hour
	maxExits      = 4096
)

type instanceKey struct {
	provider, instance string
}

type exitRecord struct {
	key instanceKey
	at  time.Time
}

// leaseBook 的锁只保护索引，不跨数据库操作。需要同时持锁时先拿 providerGate.mu。
type leaseBook struct {
	mu    sync.Mutex
	gates map[string]*providerGate
	exits map[instanceKey]*list.Element
	order list.List // 最近退出的在末尾
}

type providerGate struct {
	mu      sync.Mutex
	removed bool
	polls   map[chan struct{}]string // 正在认领的请求 → 实例
}

func (b *leaseBook) gate(id string) *providerGate {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gates == nil {
		b.gates = make(map[string]*providerGate)
	}
	if b.gates[id] == nil {
		b.gates[id] = &providerGate{polls: make(map[chan struct{}]string)}
	}
	return b.gates[id]
}

func (b *leaseBook) pruneLocked(now time.Time) {
	for e := b.order.Front(); e != nil; e = b.order.Front() {
		r := e.Value.(exitRecord)
		if len(b.exits) <= maxExits && now.Sub(r.at) < exitRetention {
			break
		}
		delete(b.exits, r.key)
		b.order.Remove(e)
	}
}

// lockLive 成功时持锁返回，直到续租和登记轮询都已完成。
func (q *Queue) lockLive(provider, instance string) *providerGate {
	g := q.leases.gate(provider)
	g.mu.Lock()
	if g.removed || q.leases.exited(instanceKey{provider, instance}, q.Now()) {
		g.mu.Unlock()
		return nil
	}
	return g
}

func (b *leaseBook) exited(key instanceKey, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	return b.exits[key] != nil
}

// retireLocked 先终止已经续过租的轮询，再挡住迟到的请求。调用方持有 g.mu。
func (b *leaseBook) retireLocked(g *providerGate, key instanceKey, now time.Time) {
	for stop, instance := range g.polls {
		if instance == key.instance {
			close(stop)
			delete(g.polls, stop)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exits == nil {
		b.exits = make(map[instanceKey]*list.Element)
	}
	if old := b.exits[key]; old != nil {
		b.order.Remove(old)
	}
	b.exits[key] = b.order.PushBack(exitRecord{key, now})
	b.pruneLocked(now)
}

// ForgetProvider 在供应端删除或停用后结束在途认领，丢弃对应的退出记录。
func (q *Queue) ForgetProvider(id string) {
	b := &q.leases
	g := b.gate(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.removed = true
	for stop := range g.polls {
		close(stop)
	}
	clear(g.polls)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.gates, id)
	for key, e := range b.exits {
		if key.provider == id {
			b.order.Remove(e)
			delete(b.exits, key)
		}
	}
}

// claimPoll 在续租和登记轮询的同一临界区取得。退出时永久关闭 stop，即使退出记录已被淘汰，
// 先前的请求也不能再领活。零值供不走 HTTP 供应端协议的进程内调用方使用。
type claimPoll struct {
	gate *providerGate
	stop chan struct{}
}

func (p claimPoll) finish() {
	p.gate.mu.Lock()
	delete(p.gate.polls, p.stop)
	p.gate.mu.Unlock()
}

// enter 和 leave 只包住实际领取，绝不包住长轮询的等待或领取后的业务回调。
func (p claimPoll) enter() bool {
	if p.gate == nil {
		return true
	}
	p.gate.mu.Lock()
	select {
	case <-p.stop:
		p.gate.mu.Unlock()
		return false
	default:
		return true
	}
}

func (p claimPoll) leave() {
	if p.gate != nil {
		p.gate.mu.Unlock()
	}
}
