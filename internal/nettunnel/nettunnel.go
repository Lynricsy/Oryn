// Package nettunnel 是双向转发隧道的额度与回收：共享额度（Budget）、按集合预留与关闭（Set）、空闲回收（Tunnel）。
//
// 隧道接管连接之后就脱离了 http.Server 或流的生命周期：Server.Close 不再关它，读写也不受任何期限约束，
// 两端都不结束就一直占着上游 socket 与两个复制 goroutine。所以隧道单独计数（每个集合一份、共享额度一份），
// 无数据往来超过空闲期限就回收，集合关闭时一并关掉。
// 只按「空闲」而不按总时长回收：正常的长连接（TLS 上的 SSE、WebSocket、大文件下载）只要还在传数据就不受影响。
//
// egress（每个出站代理一个集合、进程一份共享额度）与 browserproxy（每台 orb 一个集合）共用。
package nettunnel

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// bufSize 是每个方向的复制缓冲。
const bufSize = 32 << 10

// ErrLimit 是隧道额度已满（集合或共享额度），或集合已关闭：调用方不拨号，按各自协议回应「稍后再试」。
var ErrLimit = errors.New("nettunnel: 隧道数已达上限")

// Budget 是多个集合共用的隧道额度（如进程全局上限）。
type Budget struct {
	n   atomic.Int64
	max atomic.Int64
}

// NewBudget 返回上限为 max 的额度。
func NewBudget(max int64) *Budget {
	b := &Budget{}
	b.max.Store(max)
	return b
}

// InUse 返回在用（含预留中）的隧道数。
func (b *Budget) InUse() int64 { return b.n.Load() }

// Max 返回上限。
func (b *Budget) Max() int64 { return b.max.Load() }

// SetMax 改上限；已在用的隧道不受影响，之后的预留按新上限判断。
func (b *Budget) SetMax(max int64) { b.max.Store(max) }

func (b *Budget) take() bool {
	if b.n.Add(1) > b.max.Load() {
		b.n.Add(-1)
		return false
	}
	return true
}

func (b *Budget) give() { b.n.Add(-1) }

// Set 是一组隧道（一个代理或一台 orb 的）。字段在第一次 Reserve 之前赋值，之后只读。
type Set struct {
	// Max 是本组同时在用（含预留中）的隧道上限；0 = 本组不设上限。
	Max int
	// Idle 是空闲回收期限：两个方向都超过它没有数据就关掉隧道；0 = 不按空闲回收。
	Idle time.Duration
	// Budget 是与其它集合共用的额度；nil = 不设。
	Budget *Budget

	mu     sync.Mutex
	live   map[*Tunnel]struct{}
	closed bool
}

// Tunnel 是一条已预留额度的隧道：拨号之前预留（拨号本身也占额度），Release 归还额度并关闭两端，只生效一次。
type Tunnel struct {
	set  *Set
	idle time.Duration

	mu       sync.Mutex
	down, up net.Conn
	closed   bool
	once     sync.Once
	last     atomic.Int64 // 最近一次有数据往来的时刻（UnixNano）
	timer    *time.Timer
}

// Reserve 预留一条隧道的额度；集合已关闭或额度已满时返回 ErrLimit。
func (s *Set) Reserve() (*Tunnel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || (s.Max > 0 && len(s.live) >= s.Max) {
		return nil, ErrLimit
	}
	if s.Budget != nil && !s.Budget.take() {
		return nil, ErrLimit
	}
	t := &Tunnel{set: s, idle: s.Idle}
	if s.live == nil {
		s.live = map[*Tunnel]struct{}{}
	}
	s.live[t] = struct{}{}
	return t, nil
}

// Count 返回在用（含预留中）的隧道数。
func (s *Set) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.live)
}

// Close 关闭全部隧道，此后不再接受新隧道。
func (s *Set) Close() {
	s.mu.Lock()
	s.closed = true
	live := make([]*Tunnel, 0, len(s.live))
	for t := range s.live {
		live = append(live, t)
	}
	s.mu.Unlock()
	for _, t := range live {
		t.Release()
	}
}

// Release 归还额度并关闭两端（已接上的话）。
func (t *Tunnel) Release() {
	t.once.Do(func() {
		t.mu.Lock()
		t.closed = true
		down, up, timer := t.down, t.up, t.timer
		t.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
		if up != nil {
			_ = up.Close()
		}
		if down != nil {
			_ = down.Close()
		}
		t.set.mu.Lock()
		delete(t.set.live, t)
		t.set.mu.Unlock()
		if t.set.Budget != nil {
			t.set.Budget.give()
		}
	})
}

// Run 在 down（客户端，先读 downR 里已预读的字节）与 up 之间双向转发，任一方向结束、空闲超时或集合关闭都关掉两端
// 并归还额度；阻塞到两个方向都结束。调用前已 Reserve；隧道在 Run 之前已被回收（集合关闭）时立即关掉两端。
func (t *Tunnel) Run(down net.Conn, downR io.Reader, up net.Conn) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = up.Close()
		_ = down.Close()
		return
	}
	t.down, t.up = down, up
	t.touch()
	if t.idle > 0 {
		t.timer = time.AfterFunc(t.idle, t.checkIdle)
	}
	t.mu.Unlock()

	done := make(chan struct{}, 2)
	go func() { t.pipe(up, downR); done <- struct{}{} }()
	go func() { t.pipe(down, up); done <- struct{}{} }()
	<-done
	t.Release()
	<-done
}

func (t *Tunnel) touch() { t.last.Store(time.Now().UnixNano()) }

// checkIdle 由空闲计时器调用：两个方向都超过 idle 没有数据就回收，否则把计时器推到最近一次活动之后 idle。
func (t *Tunnel) checkIdle() {
	since := time.Duration(time.Now().UnixNano() - t.last.Load())
	if since >= t.idle {
		t.Release()
		return
	}
	t.mu.Lock()
	if !t.closed {
		t.timer.Reset(t.idle - since)
	}
	t.mu.Unlock()
}

// pipe 把 src 复制到 dst，每读到数据记一次活动。不用 io.Copy：要在两个方向共享同一个空闲时钟。
func (t *Tunnel) pipe(dst io.Writer, src io.Reader) {
	buf := make([]byte, bufSize)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			t.touch()
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
