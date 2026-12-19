package orbs

import (
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/link"
)

// linkDrainTimeout 是退役 link 等在途出站请求跑完的上限，到时不论是否跑完都关闭会话。模型的流式应答可能持续数分钟
// （长思考），上限只防止旧 link 无限期留着（CONNECT 隧道、不结束的 SSE）。
var linkDrainTimeout = 10 * time.Minute

// egressConnState 是 egress 连接在 link 退役判断里的状态。
type egressConnState uint8

const (
	// egressPending：连接刚建立，或 keep-alive 连接上正在读下一个请求，请求尚未进入 Handler（未准入）。
	egressPending egressConnState = iota
	// egressAdmitted：请求已在 Handler 里准入（含接管为 CONNECT 隧道的），直到应答完回到空闲。
	egressAdmitted
	// egressIdle：keep-alive 两次请求之间。
	egressIdle
)

// linkDrain 记录一条 link 上由 orbd 发起的流，让 link 退役时在途的出站请求能跑完而不是随会话一起断掉：
//   - egress：已交给出站代理的连接及其状态（egressConnState）；
//   - others：其余交给注册处理器的流（agent、blob 等）。
//
// 准入以 HTTP 请求为单位，与退役同锁判断（admit）：退役之前已进入 Handler 的请求跑完；退役之后才到的请求（包括退役时
// 已建立、请求还没读完的连接上的，与 keep-alive 连接上的下一个）一律回 503 + Connection: close，不转发上游。
// 退役之后不再接受任何新流；空闲的 egress 连接与其余流立即结束（与会话关闭时一样）；准入的请求应答完、连接回到空闲时
// 随即关闭。egress 连接全部结束后关闭 empty，由 retireLink 关会话。
type linkDrain struct {
	mu          sync.Mutex
	retired     bool
	egress      map[*admittedConn]egressConnState
	others      map[*link.Stream]struct{}
	empty       chan struct{}
	emptyClosed bool
}

func newLinkDrain() *linkDrain {
	return &linkDrain{egress: map[*admittedConn]egressConnState{}, others: map[*link.Stream]struct{}{}, empty: make(chan struct{})}
}

// addEgress 登记一条 egress 连接；link 已退役时返回 false（调用方关闭它）。
func (d *linkDrain) addEgress(c *admittedConn) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.retired {
		return false
	}
	d.egress[c] = egressPending
	return true
}

// admit 在请求进入 Handler 时准入它：link 已退役（或连接已注销）时返回 false，请求不得转发。
func (d *linkDrain) admit(c *admittedConn) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.egress[c]; !ok || d.retired {
		return false
	}
	d.egress[c] = egressAdmitted
	return true
}

// doneEgress 在 egress 连接关闭时注销它。
func (d *linkDrain) doneEgress(c *admittedConn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.egress, c)
	d.checkEmptyLocked()
}

// connState 跟踪 egress 连接的状态（http.Server.ConnState）：开始读下一个请求时回到未准入，应答完回到空闲；退役之后
// 连接一回到空闲就关闭它：准入的请求已经应答完，同一连接上的下一个请求应当走新 link。
func (d *linkDrain) connState(c *admittedConn, st http.ConnState) {
	d.mu.Lock()
	if _, ok := d.egress[c]; !ok {
		d.mu.Unlock()
		return
	}
	closeNow := false
	switch st {
	case http.StateActive:
		d.egress[c] = egressPending
	case http.StateIdle:
		d.egress[c] = egressIdle
		closeNow = d.retired
	}
	d.mu.Unlock()
	if closeNow {
		_ = c.Close()
	}
}

// addOther 登记一条交给注册处理器的流；link 已退役时返回 false（调用方关闭它）。
func (d *linkDrain) addOther(st *link.Stream) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.retired {
		return false
	}
	d.others[st] = struct{}{}
	return true
}

// doneOther 在处理器结束后注销流；返回 link 是否已退役。
func (d *linkDrain) doneOther(st *link.Stream) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.others, st)
	return d.retired
}

// retire 标记退役，返回需要立即结束的空闲 egress 连接与其余流。只有首次调用 ok 为真。
func (d *linkDrain) retire() (idle []*admittedConn, others []*link.Stream, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.retired {
		return nil, nil, false
	}
	d.retired = true
	for c, st := range d.egress {
		if st == egressIdle {
			idle = append(idle, c)
		}
	}
	for st := range d.others {
		others = append(others, st)
	}
	d.checkEmptyLocked()
	return idle, others, true
}

// inflight 返回尚未结束的 egress 连接数。
func (d *linkDrain) inflight() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.egress)
}

func (d *linkDrain) checkEmptyLocked() {
	if d.retired && len(d.egress) == 0 && !d.emptyClosed {
		d.emptyClosed = true
		close(d.empty)
	}
}

// discardAfterRetire 在处理器结束、link 已退役后读空流直到对端关闭或会话结束：对端（orbd）在看到 link 退役之前
// 可能还在写，没人读时 yamux 的接收窗口写满，它会卡在写上。
func discardAfterRetire(st *link.Stream) {
	_ = st.SetReadDeadline(time.Time{})
	_, _ = io.Copy(io.Discard, st)
}

// retireLink 让 link 退役：ctl 立即关闭、不再接受新流、其余流与空闲的出站连接立即结束，此后才到的出站请求回 503
// 不转发（linkDrain.admit），控制面随即把它当作已断开（onLinkDown）；会话本身保留到已准入的出站请求全部结束、连接
// 全部关闭或 linkDrainTimeout，再关闭。没有出站连接时立即关闭，与直接关会话相同。
//
// 用于 link 被同一台 orb 的新连接替换、orbd 关闭 ctl（重拨）以及快照后轮换令牌：这些场合 link 的另一端仍是那台 orb，
// 只是要换一条连接，不应打断它正在进行的模型请求。越权与删除走 Kick，立即关闭（含正在退役的 link）。
func (s *Service) retireLink(l *orbLink, reason string) {
	idle, others, ok := l.drain.retire()
	if !ok {
		return
	}
	_ = l.ctl.Close()
	l.cancelStreams()
	for _, st := range others {
		// 处理器若正阻塞在读上，过期的读期限让它立即返回；之后由 discardAfterRetire 接着读空
		_ = st.SetReadDeadline(time.Now())
		_ = st.Close()
	}
	for _, c := range idle {
		_ = c.Close()
	}
	s.onLinkDown(l)
	select {
	case <-l.drain.empty:
		_ = l.sess.Close()
		return
	default:
	}
	s.mu.Lock()
	if s.draining == nil {
		s.draining = map[*orbLink]struct{}{}
	}
	s.draining[l] = struct{}{}
	s.mu.Unlock()
	slog.Info("orb link 退役：等在途出站请求结束后关闭", "orb", l.orbID, "reason", reason, "inflight", l.drain.inflight())
	go func() {
		t := time.NewTimer(linkDrainTimeout)
		defer t.Stop()
		select {
		case <-l.drain.empty:
		case <-l.sess.CloseChan():
		case <-t.C:
			slog.Warn("退役 link 的出站请求超时未结束，关闭", "orb", l.orbID, "inflight", l.drain.inflight(), "timeout", linkDrainTimeout)
		}
		_ = l.sess.Close()
		s.mu.Lock()
		delete(s.draining, l)
		s.mu.Unlock()
	}()
}
