package egress

import (
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// CONNECT 隧道的额度与期限。隧道接管连接之后就脱离了 http.Server：Server.Close 不再关它，读写也不受任何期限约束，
// 两端都不结束就一直占着上游 socket 与两个复制 goroutine。所以隧道单独计数（每个代理一份、进程一份），
// 无数据往来超过 tunnelIdle 就回收，代理关闭时一并关掉。
// 只按「空闲」而不按总时长回收：正常的长连接（TLS 上的 SSE、WebSocket、大文件下载）只要还在传数据就不受影响。
const (
	tunnelsPerProxy  = 32
	tunnelsGlobalMax = 512
	tunnelIdle       = 10 * time.Minute
	tunnelBufSize    = 32 << 10
)

// errTunnelLimit 是隧道额度已满：代理回 503 并带 Retry-After，不拨号。
var errTunnelLimit = errors.New("oryn egress: 隧道数已达上限，请稍后再试")

// tunnelsGlobal 是进程内所有代理共用的隧道计数；max 只有测试改。
var tunnelsGlobal = &tunnelBudget{max: tunnelsGlobalMax}

type tunnelBudget struct {
	n   atomic.Int64
	max int64
}

func (b *tunnelBudget) take() bool {
	if b.n.Add(1) > b.max {
		b.n.Add(-1)
		return false
	}
	return true
}

func (b *tunnelBudget) give() { b.n.Add(-1) }

// tunnelSet 是一个代理的隧道：零值可用（额度 tunnelsPerProxy、空闲期限 tunnelIdle）。
type tunnelSet struct {
	// max / idle 为零时取默认值（只有测试赋值）。
	max  int
	idle time.Duration

	mu     sync.Mutex
	live   map[*tunnel]struct{}
	closed bool
}

// tunnel 是一条已预留额度的隧道：拨号之前预留（拨号本身也占额度），release 归还额度并关闭两端，只生效一次。
type tunnel struct {
	set  *tunnelSet
	idle time.Duration

	mu       sync.Mutex
	down, up net.Conn
	closed   bool
	once     sync.Once
	last     atomic.Int64 // 最近一次有数据往来的时刻（UnixNano）
	timer    *time.Timer
}

// reserve 预留一条隧道的额度；代理已关闭或额度已满时返回 errTunnelLimit。
func (s *tunnelSet) reserve() (*tunnel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	max := s.max
	if max == 0 {
		max = tunnelsPerProxy
	}
	if s.closed || len(s.live) >= max || !tunnelsGlobal.take() {
		return nil, errTunnelLimit
	}
	idle := s.idle
	if idle == 0 {
		idle = tunnelIdle
	}
	t := &tunnel{set: s, idle: idle}
	if s.live == nil {
		s.live = map[*tunnel]struct{}{}
	}
	s.live[t] = struct{}{}
	return t, nil
}

// count 返回在用（含预留中）的隧道数。
func (s *tunnelSet) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.live)
}

// close 关闭全部隧道，此后不再接受新隧道（代理关闭时）。
func (s *tunnelSet) close() {
	s.mu.Lock()
	s.closed = true
	live := make([]*tunnel, 0, len(s.live))
	for t := range s.live {
		live = append(live, t)
	}
	s.mu.Unlock()
	for _, t := range live {
		t.release()
	}
}

// release 归还额度并关闭两端（已接上的话）。
func (t *tunnel) release() {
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
		tunnelsGlobal.give()
	})
}

// run 在 down（客户端，先读 downR 里已预读的字节）与 up 之间双向转发，任一方向结束、空闲超时或代理关闭都关掉两端
// 并归还额度。调用前已 reserve；隧道在 run 之前已被回收（代理关闭）时立即关掉两端。
func (t *tunnel) run(down net.Conn, downR io.Reader, up net.Conn) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = up.Close()
		_ = down.Close()
		return
	}
	t.down, t.up = down, up
	t.touch()
	t.timer = time.AfterFunc(t.idle, t.checkIdle)
	t.mu.Unlock()

	done := make(chan struct{}, 2)
	go func() { t.pipe(up, downR); done <- struct{}{} }()
	go func() { t.pipe(down, up); done <- struct{}{} }()
	<-done
	t.release()
	<-done
}

func (t *tunnel) touch() { t.last.Store(time.Now().UnixNano()) }

// checkIdle 由空闲计时器调用：两个方向都超过 idle 没有数据就回收，否则把计时器推到最近一次活动之后 idle。
func (t *tunnel) checkIdle() {
	since := time.Duration(time.Now().UnixNano() - t.last.Load())
	if since >= t.idle {
		t.release()
		return
	}
	t.mu.Lock()
	if !t.closed {
		t.timer.Reset(t.idle - since)
	}
	t.mu.Unlock()
}

// pipe 把 src 复制到 dst，每读到数据记一次活动。不用 io.Copy：要在两个方向共享同一个空闲时钟。
func (t *tunnel) pipe(dst io.Writer, src io.Reader) {
	buf := make([]byte, tunnelBufSize)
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

// denyTunnelLimit 回应隧道额度已满。
func denyTunnelLimit(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	http.Error(w, errTunnelLimit.Error(), http.StatusServiceUnavailable)
}
