package sshgw

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// 网关入口的额度。orb 内的每条 ssh 连接经 link 到达这里都占一个 goroutine，握手里还会拨上游；建立之后每个 session、
// direct-tcpip 通道又各占若干 goroutine 和一条上游通道。网页终端的 8 个名额不覆盖这条路径，所以在这里单独设：
//   - 连接：全局与每 orb 两份额度，握手之前就占，占不到直接关连接（不握手、不查主机、不拨号）；
//   - 握手期限：拨上游也算在内，到期关掉连接（拨号随 ctx 取消），不让半开的握手一直占着名额；
//   - 通道：会话与端口转发分别计数，每连接与每 orb 各一份；拨上游通道之前就占，通道彻底拆完才还，占不到按
//     ResourceShortage 拒绝。
type gwLimits struct {
	connsGlobal, connsPerOrb        int
	sessionsPerConn, sessionsPerOrb int
	forwardsPerConn, forwardsPerOrb int
	handshake                       time.Duration
}

// defaultGwLimits：会话额度留出 ControlMaster 复用一条连接并发多条命令的余量（目标机自己的 MaxSessions 另行约束）；
// 握手期限要比拨号的 dialBudget 宽。
var defaultGwLimits = gwLimits{
	connsGlobal: 256, connsPerOrb: 32,
	sessionsPerConn: 32, sessionsPerOrb: 128,
	forwardsPerConn: 64, forwardsPerOrb: 256,
	handshake: dialBudget + 10*time.Second,
}

const gwRejectLogEvery = 10 * time.Second

type chanKind int

const (
	chanSession chanKind = iota
	chanForward
)

// gwQuota 记录网关在用的连接与通道（mu 保护）。
type gwQuota struct {
	lim gwLimits

	mu    sync.Mutex
	total int
	orbs  map[string]*orbUse

	rejectLogAt atomic.Int64
}

type orbUse struct{ conns, sessions, forwards int }

// connUse 是一条连接在用的通道数（由 gwQuota.mu 保护）。
type connUse struct{ sessions, forwards int }

func newGwQuota(lim gwLimits) *gwQuota { return &gwQuota{lim: lim, orbs: map[string]*orbUse{}} }

// admitConn 非阻塞地占一条连接的额度；成功时返回归还函数（只生效一次）。
func (q *gwQuota) admitConn(orbID string) (release func(), ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	u := q.orbs[orbID]
	if q.total >= q.lim.connsGlobal || (u != nil && u.conns >= q.lim.connsPerOrb) {
		q.logReject("连接", orbID)
		return nil, false
	}
	if u == nil {
		u = &orbUse{}
		q.orbs[orbID] = u
	}
	q.total++
	u.conns++
	return q.once(func() {
		q.total--
		u.conns--
		q.gcLocked(orbID, u)
	}), true
}

// admitChannel 非阻塞地占一条通道的额度（每连接与每 orb）。
func (q *gwQuota) admitChannel(orbID string, kind chanKind, c *connUse) (release func(), ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	u := q.orbs[orbID]
	if u == nil { // 连接还占着额度时不会发生；保守起见按拒绝处理
		return nil, false
	}
	perConn, perOrb := &c.sessions, &u.sessions
	maxConn, maxOrb := q.lim.sessionsPerConn, q.lim.sessionsPerOrb
	if kind == chanForward {
		perConn, perOrb = &c.forwards, &u.forwards
		maxConn, maxOrb = q.lim.forwardsPerConn, q.lim.forwardsPerOrb
	}
	if *perConn >= maxConn || *perOrb >= maxOrb {
		q.logReject("通道", orbID)
		return nil, false
	}
	*perConn++
	*perOrb++
	return q.once(func() {
		*perConn--
		*perOrb--
		q.gcLocked(orbID, u)
	}), true
}

// once 把 fn 包成只执行一次、持锁执行的归还函数。
func (q *gwQuota) once(fn func()) func() {
	var o sync.Once
	return func() {
		o.Do(func() {
			q.mu.Lock()
			fn()
			q.mu.Unlock()
		})
	}
}

func (q *gwQuota) gcLocked(orbID string, u *orbUse) {
	if u.conns == 0 && u.sessions == 0 && u.forwards == 0 && q.orbs[orbID] == u {
		delete(q.orbs, orbID)
	}
}

// logReject 把拒绝日志合并成每 gwRejectLogEvery 一条（调用方持 mu）。
func (q *gwQuota) logReject(what, orbID string) {
	now := time.Now().UnixNano()
	if last := q.rejectLogAt.Load(); now-last >= int64(gwRejectLogEvery) {
		q.rejectLogAt.Store(now)
		slog.Warn("SSH 网关额度已满，拒绝", "what", what, "orb", orbID, "conns", q.total)
	}
}
