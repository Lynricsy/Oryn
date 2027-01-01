// Package realtime 实现客户端 WebSocket hub（计划 C3 `GET /api/v1/ws?ticket=`）：
// 连接建立后推 `index`，之后 `index.patch`；`sub` 时先发 `thread.snapshot`，再分批补发条目，
// 然后转实时；`cmd` 的应答只回发起连接；`ui.response` 先到先得；积压超过 8MiB 的慢连接被断开。
// 快照与补发批次不计入这份预算：它们由 subscribe 自己按发送进度流控（一条再大也不算「消费慢」）。
// 终端输出（M3）只发给 `term.watch` 开启的订阅，单连接待发超过 TermLag 时丢弃并改发 `term.lagged`，不断开。
// 公开分享（M5）的匿名连接在独立的 pubs 表里（public.go），只收到显式写给它的消息。
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/fault"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// TicketRedeemer 兑换一次性 WS 票据（auth.Tickets 实现）。
type TicketRedeemer interface {
	Redeem(ticket string) (auth.Principal, bool)
}

// PrincipalChecker 复核主体当前是否仍有效（设备未吊销、网页会话存在且未过期）；auth.Service 实现。
type PrincipalChecker interface {
	PrincipalValid(ctx context.Context, p auth.Principal) (bool, error)
}

// Revocations 在设备吊销 / 登出时回调（kind、id 与 auth.Principal 对应）；hub 据此关闭相关连接。
type Revocations interface {
	Subscribe(fn func(kind, id string))
}

// 默认参数。
const (
	// MaxPendingBytes 是单连接积压字节上限：新消息到达时已排队 / 暂存而未写出的字节超过它即断开，让其重连补拉。
	// 积压里最大的那一条不算：单条再大的消息（几十 MB 的应答）正在送的时候，后面跟来的小消息不会把连接断开。
	MaxPendingBytes = 8 << 20
	// TermLagBytes 是终端输出的软上限：单连接待发超过它时丢弃 terminal_output 并发 term.lagged。
	TermLagBytes = 1 << 20
	// MaxMessageBytes 是客户端单条消息上限（带内联图片的 prompt）。
	MaxMessageBytes = 16 << 20
	// 写出一条消息的时限：writeTimeout 加上按 writeRate（字节/秒）送完它要的时间，慢网也收得完大应答。
	writeTimeout = 30 * time.Second
	writeRate    = 128 << 10
	entriesBatch = 200
	// minTail / maxTail 是 sub.tail 的夹取范围（M19）。
	minTail = 50
	maxTail = 2000
)

// Hub 是客户端 WS hub，同时实现 threads.Sink。
type Hub struct {
	svc     *threads.Service
	tickets TicketRedeemer
	valid   PrincipalChecker
	// MaxPending / TermLag 可在测试中调小。
	MaxPending int
	TermLag    int
	// MaxPublicPerShare / MaxPublicTotal 是匿名连接名额（默认 64 / 512），可在测试中调小。
	MaxPublicPerShare int
	MaxPublicTotal    int
	// AttentionEvery 是 attention.changed 的节流间隔（M48，默认 1 秒），可在测试中调小。
	AttentionEvery time.Duration

	nextConn atomic.Uint64

	mu    sync.Mutex
	rev   int64
	conns map[*conn]struct{}
	subs  map[string]map[*conn]*sub
	// pubs 是公开分享的匿名连接（线程 id → 连接），与 conns / subs 互不相交：
	// 只有显式写给它的消息（public.go）才到得了匿名连接。
	pubs        map[string]map[*conn]*pubSub
	pubTotal    int
	pubPerShare map[string]int
	// revokedShares 是已撤销的分享 id：撤销不可逆，晚到的连接据此在登记前被拒（条目数 = 撤销次数）。
	revokedShares map[string]bool
	// watches 是 artifact 的观看者（artifact id → 连接 → 所在画布页），由 artifact.watch / unwatch 维护（artifacts.go）；
	// watchFns 是观看者变化的回调。
	watches  map[string]map[*conn]string
	watchFns []func(id string)
	// roomWatches 是房间的观看者（房间 id → 连接），由 room.watch / unwatch 维护（rooms.go，M46）。
	roomWatches map[string]map[*conn]struct{}
	// attn 是 attention.changed 的节流状态（attention.go）。
	attn attentionThrottle
}

// New 创建 hub 并设为 svc 的 Sink；rev 可为 nil。valid 在连接登记后复核票据主体（H3：票据签发后、
// 兑换前主体被吊销时，吊销事件发生在连接登记之前、关不掉它）。
func New(svc *threads.Service, tickets TicketRedeemer, rev Revocations, valid PrincipalChecker) *Hub {
	h := &Hub{
		svc: svc, tickets: tickets, valid: valid, MaxPending: MaxPendingBytes, TermLag: TermLagBytes,
		MaxPublicPerShare: MaxPublicPerShare, MaxPublicTotal: MaxPublicTotal, AttentionEvery: AttentionEvery,
		conns: map[*conn]struct{}{}, subs: map[string]map[*conn]*sub{},
		pubs: map[string]map[*conn]*pubSub{}, pubPerShare: map[string]int{}, revokedShares: map[string]bool{},
	}
	svc.SetSink(h)
	if rev != nil {
		rev.Subscribe(h.revoke)
	}
	return h
}

type conn struct {
	h         *Hub
	id        string
	ws        *websocket.Conn
	principal auth.Principal
	ctx       context.Context
	cancel    context.CancelFunc

	// public 为真表示公开分享的匿名连接（不在 conns / subs 里，无主体）。
	public bool

	mu    sync.Mutex
	queue []outMsg
	// pending 是已排队与暂存（补发期间的 sub.buf、index 发出前的 indexBuf）消息的总字节数，统一受 MaxPending 约束；
	// 快照与补发批次（replay）不计入。
	pending int
	// bulk 是 pending 里最大一条的字节数（它写出或退回后归零，由之后的消息重新记）。
	bulk int
	// replay 是已排队、尚未写出的快照与补发批次的字节数，供补发流控（waitReplay）。
	replay int
	// 仅在有补发等待者时创建；写出或关闭时广播给同一连接上的所有订阅。
	drain  chan struct{}
	closed bool
	// closing 为真时不再接受新消息，队列写完后以 closeCode 关闭（finish）。
	closing     bool
	closeCode   websocket.StatusCode
	closeReason string
	wake        chan struct{}

	// 以下由 Hub.mu 保护
	indexReady bool
	indexBuf   [][]byte
	// artifactWatches 是本连接正在观看的 artifact 数。
	artifactWatches int
	// roomWatches 是本连接正在观看的房间数。
	roomWatches int
}

// sub 是连接对一个线程的订阅；补发条目期间实时事件先进 buf。由 Hub.mu 保护。
// termPrefix 非空时接收 terminal_output（term.watch）；cancel 用于在 unsub / 重订 / 删线程时立即中止在途补发（F02-04）。
type sub struct {
	buffering  bool
	buf        [][]byte
	termPrefix string
	cancel     context.CancelFunc
}

// outMsg 是发送队列里的一条消息；replay 为真表示快照或补发批次（计入 conn.replay 而非 pending）。
type outMsg struct {
	b      []byte
	replay bool
}

// ServeHTTP 处理 `GET /api/v1/ws?ticket=…`。
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, ok := h.tickets.Redeem(r.URL.Query().Get("ticket"))
	if !ok {
		http.Error(w, `{"code":"unauthorized","message":"invalid or expired ticket"}`, http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// 来源由一次性票据保证（票据只能经已鉴权的 REST 取得）；原生客户端的 Origin 各不相同
		InsecureSkipVerify:   true,
		CompressionMode:      websocket.CompressionContextTakeover,
		CompressionThreshold: 512,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(MaxMessageBytes)
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{h: h, id: fmt.Sprintf("ws-%d", h.nextConn.Add(1)), ws: ws, principal: p, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	h.mu.Lock()
	h.conns[c] = struct{}{}
	rev := h.rev
	h.mu.Unlock()
	go c.writeLoop()
	defer h.drop(c)
	// 登记之后再复核主体：此后的吊销会经 revoke 关闭本连接，此前的吊销在这里被发现
	if h.valid != nil {
		if ok, err := h.valid.PrincipalValid(ctx, p); err != nil || !ok {
			c.close(websocket.StatusPolicyViolation, "revoked")
			return
		}
	}

	index, err := h.svc.Index(ctx)
	if err != nil {
		c.close(websocket.StatusInternalError, "index failed")
		return
	}
	c.send(map[string]any{"type": "index", "rev": rev, "threads": index})
	h.mu.Lock()
	c.release(c.indexBuf)
	c.indexBuf, c.indexReady = nil, true
	h.mu.Unlock()
	c.readLoop()
}

func (h *Hub) drop(c *conn) {
	c.close(websocket.StatusNormalClosure, "")
	h.mu.Lock()
	delete(h.conns, c)
	for id, m := range h.subs {
		if s := m[c]; s != nil {
			if s.cancel != nil {
				s.cancel()
			}
			c.discard(s.buf)
			delete(m, c)
		}
		if len(m) == 0 {
			delete(h.subs, id)
		}
	}
	h.mu.Unlock()
	h.unwatchAll(c)
	h.unwatchRooms(c)
	if !c.public {
		h.svc.Presence.Drop(c.id)
	}
}

func (h *Hub) revoke(kind, id string) {
	h.mu.Lock()
	var victims []*conn
	for c := range h.conns {
		if c.principal.Kind == kind && c.principal.ID == id {
			victims = append(victims, c)
		}
	}
	h.mu.Unlock()
	for _, c := range victims {
		c.close(websocket.StatusPolicyViolation, "revoked")
	}
}

// ---- 写方向 ----

func (c *conn) send(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("realtime: 编码消息失败", "err", err)
		return false
	}
	return c.enqueue(b)
}

// sendReplay 排入快照或补发批次：不计入 MaxPending 预算（不会因它断开），由调用方经 waitReplay 按发送进度流控。
func (c *conn) sendReplay(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("realtime: 编码消息失败", "err", err)
		return
	}
	c.mu.Lock()
	if c.closed || c.closing {
		c.mu.Unlock()
		return
	}
	c.replay += len(b)
	c.queue = append(c.queue, outMsg{b: b, replay: true})
	c.mu.Unlock()
	c.wakeWriter()
}

// waitReplay 等已排队未写出的快照与补发批次回落到 limit 字节以下；连接关闭或 ctx 结束时返回错误。
func (c *conn) waitReplay(ctx context.Context, limit int) error {
	return c.waitWindow(ctx, limit, nil)
}

// waitWindow 在检查预算的同一把锁内登记等待，避免写循环已排空却错过唤醒。
// 匿名补发页计入 pending；补发结束前不会写出的实时消息不占窗口。
func (c *conn) waitWindow(ctx context.Context, limit int, public *pubSub) error {
	for {
		if public != nil {
			c.h.mu.Lock()
		}
		c.mu.Lock()
		queued := c.replay
		if public != nil {
			queued += c.pending - public.bufBytes
			c.h.mu.Unlock()
		}
		if c.closed {
			c.mu.Unlock()
			return context.Canceled
		}
		if queued <= limit {
			c.mu.Unlock()
			return nil
		}
		if c.drain == nil {
			c.drain = make(chan struct{})
		}
		drain := c.drain
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-drain:
		}
	}
}

func (c *conn) wakeReplayLocked() {
	if c.drain != nil {
		close(c.drain)
		c.drain = nil
	}
}

// admit 把 n 字节计入待发预算；此前的积压已超过上限即断开并返回 false。
// 不看 n，也不算积压里最大的那一条：一条超过上限的消息本身不说明客户端消费慢（如带大图的 prompt 帧、很长的子 agent 对话）。
func (c *conn) admit(n int) bool {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	over := c.pending-c.bulk > c.h.MaxPending
	c.pending += n
	c.bulk = max(c.bulk, n)
	c.mu.Unlock()
	if over {
		slog.Info("realtime: 慢消费者，断开", "conn", c.id)
		c.close(websocket.StatusPolicyViolation, "slow consumer")
		return false
	}
	return true
}

// enqueue 报告消息是否成功入队；超过待发上限即断开。
func (c *conn) enqueue(b []byte) bool {
	return c.admit(len(b)) && c.release([][]byte{b})
}

// admitSoft 在待发不超过 limit（及 MaxPending）时计入预算并返回 true；否则不计入、不断开，返回 false。
func (c *conn) admitSoft(n, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.pending+n > limit || c.pending+n > c.h.MaxPending {
		return false
	}
	c.pending += n
	return true
}

// stash 把消息暂存到 dst（已计入预算，之后由 release 放进发送队列或由 discard 退回）；超限即断开。
func (c *conn) stash(dst *[][]byte, b []byte) {
	if c.admit(len(b)) {
		*dst = append(*dst, b)
	}
}

// release 把已计入预算的消息放进发送队列，返回是否实际入队。
func (c *conn) release(bs [][]byte) bool {
	if len(bs) == 0 {
		return false
	}
	c.mu.Lock()
	if c.closed || c.closing {
		c.mu.Unlock()
		return false
	}
	for _, b := range bs {
		c.queue = append(c.queue, outMsg{b: b})
	}
	c.mu.Unlock()
	c.wakeWriter()
	return true
}

func (c *conn) wakeWriter() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// discard 退回已暂存但不再发送的消息的预算。
func (c *conn) discard(bs [][]byte) {
	c.mu.Lock()
	for _, b := range bs {
		c.settleLocked(len(b))
	}
	c.mu.Unlock()
}

// settleLocked 从待发预算里减去写出或退回的一条 n 字节的消息。调用方持有 c.mu。
func (c *conn) settleLocked(n int) {
	c.pending -= n
	if n == c.bulk {
		c.bulk = 0
	}
}

func (c *conn) writeLoop() {
	for {
		c.mu.Lock()
		q := c.queue
		c.queue = nil
		done := c.closing && len(q) == 0
		c.mu.Unlock()
		if done {
			c.close(c.closeCode, c.closeReason)
			return
		}
		for _, m := range q {
			wctx, cancel := context.WithTimeout(c.ctx, writeTimeout+time.Duration(len(m.b)/writeRate)*time.Second)
			err := c.ws.Write(wctx, websocket.MessageText, m.b)
			cancel()
			if err != nil {
				c.close(websocket.StatusGoingAway, "write failed")
				return
			}
			c.mu.Lock()
			if m.replay {
				c.replay -= len(m.b)
			} else {
				c.settleLocked(len(m.b))
			}
			if m.replay || c.public {
				c.wakeReplayLocked()
			}
			c.mu.Unlock()
		}
		if len(q) > 0 {
			continue
		}
		select {
		case <-c.ctx.Done():
			return
		case <-c.wake:
		}
	}
}

// finish 排入最后一条消息，写完后以 code 关闭连接；此后的消息一律丢弃。
func (c *conn) finish(b []byte, code websocket.StatusCode, reason string) {
	c.mu.Lock()
	if c.closed || c.closing {
		c.mu.Unlock()
		return
	}
	c.closing, c.closeCode, c.closeReason = true, code, reason
	c.pending += len(b)
	c.queue = append(c.queue, outMsg{b: b})
	c.mu.Unlock()
	c.wakeWriter()
}

// waitClosed 等到连接关闭（writeLoop 写完 finish 的消息并完成关闭握手）。
func (c *conn) waitClosed() { <-c.ctx.Done() }

func (c *conn) close(code websocket.StatusCode, reason string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.queue = nil
	c.wakeReplayLocked()
	c.mu.Unlock()
	// 先完成关闭握手再取消 ctx：读写 ctx 被取消时 websocket 会不带状态码直接断开
	go func() {
		_ = c.ws.Close(code, reason)
		c.cancel()
	}()
}

// ---- 读方向 ----

type clientMsg struct {
	Type     string  `json:"type"`
	ThreadID *string `json:"threadId"`
	ID       string  `json:"id"`
	// Key 是 cmd 的幂等键（重连后重发在途命令时不变，见 threads.CommandKeyed）。
	Key string `json:"key"`
	// Check 为真的 ui.response 与消息命令只核对这个键的结果，不下发。
	Check bool `json:"check"`
	// Turn 是 stop.confirm 确认的回合。
	Turn string `json:"turn"`
	// Keys 是 waiting.return 要取回的消息。
	Keys          []string `json:"keys"`
	AfterSeq      *int64   `json:"afterSeq"`
	TranscriptRev *int64   `json:"transcriptRev"`
	// Tail 是 sub 的补发窗口（M19）：从 seq 0 补发时只补最近 Tail 条，夹到 50–2000。
	Tail    *int                           `json:"tail"`
	Frame   json.RawMessage                `json:"frame"`
	On      *bool                          `json:"on"`
	Active  *bool                          `json:"active"`
	Surface apigen.WsClientPresenceSurface `json:"surface"`
	// Page 是 artifact.watch 的画布页 id。
	Page *string `json:"page"`
	// RoomID 是 room.watch / room.unwatch 的房间 id（M46）。
	RoomID string `json:"roomId"`
}

func (c *conn) readLoop() {
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		var m clientMsg
		if err := json.Unmarshal(data, &m); err != nil {
			c.sendError("bad_message", err.Error(), nil, "")
			continue
		}
		c.handle(m)
	}
}

func (c *conn) sendError(code, msg string, threadID *string, id string) {
	c.send(errorFrame(code, msg, threadID, id, nil))
}

// errorFrame 是 WsServerError；attachments 非空时点名不可发送的附件。
func errorFrame(code, msg string, threadID *string, id string, attachments []string) map[string]any {
	e := map[string]any{"type": "error", "code": code, "message": msg}
	if len(attachments) > 0 {
		e["attachmentIds"] = attachments
	}
	if threadID != nil && *threadID != "" {
		e["threadId"] = *threadID
	}
	if id != "" {
		e["id"] = id
	}
	return e
}

func (c *conn) fail(err error, threadID *string, id string) {
	var te *threads.Error
	if errors.As(err, &te) {
		if b, ok := te.Body.(apigen.AttachmentRefsError); ok {
			c.send(errorFrame(te.Code, te.Message, threadID, id, b.AttachmentIds))
			return
		}
		c.sendError(te.Code, te.Message, threadID, id)
		return
	}
	slog.Warn("realtime: 处理消息失败", "conn", c.id, "err", err)
	_, code, msg := fault.Public(err)
	c.sendError(code, msg, threadID, id)
}

func (c *conn) command(ctx context.Context, m clientMsg, tid string) {
	clientID := m.ID
	run := c.h.svc.CommandKeyed
	if m.Check {
		run = c.h.svc.CheckCommand
	}
	err := run(threads.WithConn(ctx, c.id), tid, m.Key, m.Frame, func(resp json.RawMessage) {
		if clientID != "" {
			if r, err := omprpc.SetID(resp, clientID); err == nil {
				resp = r
			}
		}
		c.send(map[string]any{"type": "res", "threadId": tid, "id": clientID, "response": resp})
	})
	if err != nil {
		c.fail(err, m.ThreadID, clientID)
		var te *threads.Error
		if errors.As(err, &te) && te.Code == threads.CodeTurnRequired {
			// 旧网页不显示带 id 的停止错误。
			c.sendError(te.Code, te.Message, nil, "")
		}
	}
}

func (c *conn) handle(m clientMsg) {
	tid := ""
	if m.ThreadID != nil {
		tid = *m.ThreadID
	}
	needThread := func() bool {
		if tid == "" {
			c.sendError("bad_message", m.Type+" requires threadId", nil, m.ID)
			return false
		}
		return true
	}
	switch m.Type {
	case "ping":
		c.send(map[string]string{"type": "pong"})
	case "focus":
		c.h.svc.Focus(c.ctx, c.id, tid)
	case "presence":
		if m.Active == nil || !m.Surface.Valid() {
			c.sendError("bad_message", "presence requires active and a valid surface", nil, m.ID)
			return
		}
		c.h.svc.Presence.Report(c.id, *m.Active, string(m.Surface), time.Now())
	case "sub":
		if !needThread() {
			return
		}
		after := int64(0)
		if m.AfterSeq != nil {
			after = *m.AfterSeq
		}
		tail := 0
		if m.Tail != nil {
			tail = min(max(*m.Tail, minTail), maxTail)
		}
		if err := c.h.subscribe(c, tid, after, m.TranscriptRev, tail); err != nil {
			var te *threads.Error
			if errors.As(err, &te) {
				c.fail(err, m.ThreadID, "")
				return
			}
			// 临时故障（查库失败等）：订阅没有登记或已在补发途中撤销，客户端收到 sub_failed 后按退避重新 sub
			slog.Warn("realtime: 订阅失败", "conn", c.id, "thread", tid, "err", err)
			c.sendError("sub_failed", err.Error(), m.ThreadID, "")
		}
	case "unsub":
		if !needThread() {
			return
		}
		c.h.unsubscribe(c, tid, nil)
	case "cmd":
		if !needThread() {
			return
		}
		if m.Check {
			c.command(c.ctx, m, tid)
		} else {
			c.h.svc.DispatchOwnerCommand(c.ctx, tid, m.Frame, func(ctx context.Context) {
				c.command(ctx, m, tid)
			})
		}
	case "stop.confirm":
		if !needThread() {
			return
		}
		ticket, ttl, err := c.h.svc.StopTicket(c.ctx, tid, c.id, m.Turn)
		if err != nil {
			c.fail(err, m.ThreadID, m.ID)
			return
		}
		c.send(apigen.WsServerStopTicket{Type: apigen.StopTicket, ThreadID: tid, ID: m.ID, Ticket: ticket, ExpiresInMs: int(ttl.Milliseconds())})
	case "waiting.return":
		if !needThread() {
			return
		}
		results, err := c.h.svc.ReturnWaiting(c.ctx, tid, m.Keys)
		if err != nil {
			c.fail(err, m.ThreadID, m.ID)
			return
		}
		c.send(map[string]any{"type": "res", "threadId": tid, "id": m.ID,
			"response": map[string]any{"type": "response", "command": "waiting.return", "success": true, "data": map[string]any{"results": results}}})
	case "ui.response":
		if !needThread() {
			return
		}
		submit := c.h.svc.UIResponseKeyed
		if m.Check {
			submit = c.h.svc.CheckUIResponse
		}
		wait, err := submit(c.ctx, tid, m.Key, m.Frame)
		if err != nil {
			c.fail(err, m.ThreadID, m.ID)
			return
		}
		threadID, id := m.ThreadID, m.ID
		go func() { // 送达可能要等环境恢复，不挡住这条连接后面的消息
			if err := wait(c.ctx); err != nil {
				if c.ctx.Err() == nil {
					c.fail(err, threadID, id)
				}
			} else if id != "" {
				c.send(map[string]any{"type": "res", "threadId": tid, "id": id,
					"response": map[string]any{"type": "response", "command": "extension_ui_response", "success": true}})
			}
		}()
	case "term.watch":
		if !needThread() {
			return
		}
		if m.On == nil {
			c.sendError("bad_message", "term.watch requires on", m.ThreadID, "")
			return
		}
		if !c.h.setTermWatch(c, tid, *m.On) {
			c.sendError("not_subscribed", "term.watch requires sub first", m.ThreadID, "")
		}
	case "artifact.watch":
		c.h.watchArtifact(c, m.ID, m.Page)
	case "artifact.unwatch":
		c.h.unwatchArtifact(c, m.ID)
	case "room.watch":
		c.h.watchRoom(c, m.RoomID)
	case "room.unwatch":
		c.h.unwatchRoom(c, m.RoomID)
	default:
		c.sendError("bad_message", "unknown message type "+m.Type, m.ThreadID, m.ID)
	}
}

// subscribe：快照（与订阅登记在线程锁内原子完成）→ 补发 (afterSeq, lastSeq] 的条目 → 放出缓冲的实时事件。
// 客户端的转录版本与当前不同（或缺省但 afterSeq > 0 且线程已被重写过）时从头补发并置 fullReplay（CP11）。
// tail > 0 且实际从 seq 0 补发时只补最近 tail 条，快照的 windowStart 给出窗口起点（M19）。
// tail > 0 的续传缺口超过 tail 条时同样改为尾窗补发并置 fullReplay：客户端缓存停在很久之前时，逐批补齐整段缺口
// 要很久才追到当前状态，期间页面一直停在旧状态；尾窗之前的条目照常经 REST 向前翻页。
// 每批补发的 lastSeq 只到该批实际覆盖的 seq（CP2）：在两批之间断线的客户端以它续传，不会跳过后续条目。
// 补发区间非空时总以一条 lastSeq = 快照 lastSeq 的 entries 收尾，区间里的条目都已删除（lastSeq 不回退）时也发一条空的：
// 客户端据此结束「等补发」（Web 的 awaitingReplay），不会一直转圈或停在旧条目上。
// 快照与补发批次不计入积压预算，改由这里流控：每次订阅（含无需补发的）先等此前的快照与批次大体写出，
// 慢连接上反复 sub 也只积压约一个窗口加一份快照。等待在线程锁外，且 subscribe 跑在读循环里，只拖慢本连接。
func (h *Hub) subscribe(c *conn, threadID string, afterSeq int64, clientRev *int64, tail int) error {
	if err := c.waitReplay(c.ctx, h.MaxPending); err != nil {
		// 连接已断开，没有可报告的对象
		return nil
	}
	var snap threads.Snapshot
	var mine *sub
	var subCtx context.Context
	var after int64
	err := h.svc.SubscribeWindow(c.ctx, threadID, afterSeq, clientRev, tail, func(s threads.Snapshot, cursor int64) {
		snap, after = s, cursor
		var subCancel context.CancelFunc
		if after < s.LastSeq {
			subCtx, subCancel = context.WithCancel(c.ctx)
		}
		mine = &sub{buffering: after < s.LastSeq, cancel: subCancel}
		h.mu.Lock()
		m := h.subs[threadID]
		if m == nil {
			m = map[*conn]*sub{}
			h.subs[threadID] = m
		}
		if old := m[c]; old != nil {
			if old.cancel != nil {
				old.cancel()
			}
			c.discard(old.buf)
			// 同一连接重新订阅（如 transcript.reset 后）不关掉已开启的终端观看
			mine.termPrefix = old.termPrefix
		}
		m[c] = mine
		h.mu.Unlock()
		c.sendReplay(s)
	})
	if err != nil {
		if mine != nil && mine.cancel != nil {
			mine.cancel()
		}
		return err
	}
	if after >= snap.LastSeq {
		return nil
	}
	// F02-04：快照与订阅登记已同步完成（后续 term.watch / cmd 立即有效），将多批 entries 补发放到可取消协程，
	// 避免读循环被长补发阻塞 ping/pong、unsub 或快速切线程。
	go h.backfillSub(subCtx, c, threadID, mine, after, snap)
	return nil
}

func (h *Hub) backfillSub(subCtx context.Context, c *conn, threadID string, mine *sub, after int64, snap threads.Snapshot) {
	defer func() {
		if mine.cancel != nil {
			mine.cancel()
		}
	}()
	for after < snap.LastSeq {
		if subCtx.Err() != nil {
			h.unsubscribe(c, threadID, mine)
			return
		}
		// 上一批（或快照）大体写出后再取下一批：补发再长也只在内存里留约一个窗口
		if err := c.waitReplay(subCtx, c.h.MaxPending); err != nil {
			h.unsubscribe(c, threadID, mine)
			return
		}
		es, err := h.svc.EntriesRange(subCtx, threadID, after, snap.LastSeq, entriesBatch)
		if err != nil {
			canceled := subCtx.Err() != nil
			h.unsubscribe(c, threadID, mine)
			if canceled {
				return
			}
			slog.Warn("realtime: 补发条目失败", "conn", c.id, "thread", threadID, "err", err)
			tid := threadID
			c.sendError("sub_failed", err.Error(), &tid, "")
			return
		}
		if subCtx.Err() != nil {
			h.unsubscribe(c, threadID, mine)
			return
		}
		// 不满一批：(after, snap.LastSeq] 已全部取完（其余 seq 已被删除或超出快照），零条时同样发出作收尾
		covered := snap.LastSeq
		if len(es) == entriesBatch {
			covered = es[len(es)-1].Seq
		}
		c.sendReplay(entriesMsg{Type: "entries", ThreadID: threadID, Entries: es, LeafEntryID: snap.LeafEntryID, LastSeq: covered})
		after = covered
	}
	h.mu.Lock()
	if h.subs[threadID][c] == mine {
		c.release(mine.buf)
		mine.buf, mine.buffering = nil, false
	}
	h.mu.Unlock()
}

// unsubscribe 移除连接对线程的订阅（仅当仍是 s），并退回其暂存消息的预算。
func (h *Hub) unsubscribe(c *conn, threadID string, s *sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.subs[threadID]
	cur := m[c]
	if cur == nil || (s != nil && cur != s) {
		return
	}
	if cur.cancel != nil {
		cur.cancel()
	}
	c.discard(cur.buf)
	delete(m, c)
	if len(m) == 0 {
		delete(h.subs, threadID)
	}
}

// setTermWatch 开关连接对线程终端输出的接收；未订阅该线程时返回 false。
func (h *Hub) setTermWatch(c *conn, threadID string, on bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.subs[threadID][c]
	if s == nil {
		return false
	}
	if !on {
		s.termPrefix = ""
	} else if s.termPrefix == "" {
		// 同一订阅的外层帧头固定，开启观看时只编码一次。
		tid, _ := json.Marshal(threadID)
		s.termPrefix = `{"type":"frame","threadId":` + string(tid) + `,"frame":`
	}
	return true
}

type entriesMsg struct {
	Type        string          `json:"type"`
	ThreadID    string          `json:"threadId"`
	Entries     []threads.Entry `json:"entries"`
	LeafEntryID *string         `json:"leafEntryId,omitempty"`
	LastSeq     int64           `json:"lastSeq"`
}

// ---- threads.Sink ----

// 只在有接收者时编码，编码期间不持有全局锁；投递时仍以锁内的当前订阅表为准。
func (h *Hub) hasSubscribers(threadID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs[threadID]) != 0
}

// ComposerDraft 实现 threads.ComposerDraftSink：首页通知全部私有连接，线程只通知私有订阅者。
func (h *Hub) ComposerDraft(threadID string, rev int64, device, cause string) {
	msg := apigen.WsServerComposerDraft{
		Type: apigen.WsServerComposerDraftTypeComposerDraft, ThreadID: threadID, Rev: rev, Cause: apigen.WsServerComposerDraftCause(cause),
	}
	if device != "" {
		msg.Device = &device
	}
	if threadID == threads.HomeComposerID {
		h.toAll(msg)
		return
	}
	h.toThread(threadID, msg)
}

// OpenInApp 只向最近两分钟内活跃的最新一条私有连接发送界面操作，不广播、不补发。
// 返回值仅表示成功入队，不代表客户端已执行。
func (h *Hub) OpenInApp(ref, id string) bool {
	target := h.svc.Presence.MostRecentActive(time.Now(), 2*time.Minute)
	if target == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns {
		if c.id != target {
			continue
		}
		// 单用户实例中，网页会话和配对设备都属于主人；匿名分享不在 conns 中。
		p := c.principal
		if p.Recovery || (p.Kind != auth.KindWeb && p.Kind != auth.KindDevice) {
			return false
		}
		return c.send(apigen.WsServerUIOpen{Type: apigen.UIOpen, Ref: ref, ID: id})
	}
	return false
}

// toThread 把消息投递给线程的全部订阅者（补发中的订阅先缓冲）。
func (h *Hub) toThread(threadID string, v any) {
	if !h.hasSubscribers(threadID) {
		return
	}
	if b, err := json.Marshal(v); err == nil {
		h.sendThread(threadID, b)
	}
}

func (h *Hub) sendThread(threadID string, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, s := range h.subs[threadID] {
		h.deliverLocked(c, s, b)
	}
}

// toAll 广播给全部连接（index 尚未发出的连接先缓冲）。
func (h *Hub) toAll(v any) {
	h.mu.Lock()
	empty := len(h.conns) == 0
	h.mu.Unlock()
	if empty {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(b)
}

func (h *Hub) broadcastLocked(b []byte) {
	for c := range h.conns {
		if !c.indexReady {
			c.stash(&c.indexBuf, b)
			continue
		}
		c.enqueue(b)
	}
}

func (h *Hub) patch(upsert []apigen.Thread, remove []string) {
	if upsert == nil {
		upsert = []apigen.Thread{}
	}
	if remove == nil {
		remove = []string{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rev++
	if len(h.conns) == 0 {
		return
	}
	b, err := json.Marshal(map[string]any{"type": "index.patch", "rev": h.rev, "upsert": upsert, "remove": remove})
	if err != nil {
		return
	}
	h.broadcastLocked(b)
}

// IndexUpsert 实现 threads.Sink；状态或标题变化时匿名连接另收 share.state。
func (h *Hub) IndexUpsert(t apigen.Thread) {
	h.patch([]apigen.Thread{t}, nil)
	h.publicState(t)
}

// IndexRemove 实现 threads.Sink；线程删除时它的匿名连接收到 share.revoked 后关闭。
// RT1-05：删除订阅表前取消在途补发并归还各连接暂存缓冲占用的 pending 预算。
func (h *Hub) IndexRemove(id string) {
	h.patch(nil, []string{id})
	h.mu.Lock()
	for c, s := range h.subs[id] {
		if s.cancel != nil {
			s.cancel()
		}
		c.discard(s.buf)
	}
	delete(h.subs, id)
	h.closeThreadPublicLocked(id)
	h.mu.Unlock()
}

// Entries 实现 threads.Sink。
func (h *Hub) Entries(threadID string, es []threads.Entry, leaf *string, lastSeq int64) {
	private, public := h.audience(threadID)
	if private {
		if b, err := json.Marshal(entriesMsg{Type: "entries", ThreadID: threadID, Entries: es, LeafEntryID: leaf, LastSeq: lastSeq}); err == nil {
			h.sendThread(threadID, b)
		}
	}
	if !public {
		return
	}
	h.publicEntries(threadID, es, leaf, lastSeq)
}

func (h *Hub) audience(threadID string) (private, public bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs[threadID]) != 0, len(h.pubs[threadID]) != 0
}

// Frame 实现 threads.Sink；白名单内、通过内容过滤（publicFrame）的帧按各分享遮挡密钥后另发给匿名连接（不带 threadId）。
func (h *Hub) Frame(threadID string, frame json.RawMessage) {
	// 线程服务在锁内同步广播。只对有接收方的一侧组帧，尤其不要在全局锁内解析大段工具输出。
	private, public := h.audience(threadID)
	if private {
		h.sendThread(threadID, threadFrame(threadID, frame))
	}
	if !public {
		return
	}
	pf, ok := publicFrame(frame)
	if !ok {
		return
	}
	for _, share := range h.sharesOf(threadID) {
		out, ok, err := share.frame(pf)
		if err != nil {
			h.pausePublic(threadID, share)
			continue
		}
		if !ok {
			continue
		}
		b := make([]byte, 0, len(out)+28)
		b = append(b, `{"type":"frame","frame":`...)
		b = append(b, out...)
		h.toShare(threadID, share, append(b, '}'))
	}
}

// threadFrame 的输入已经由线程服务解析或编码，和终端输出一样直接嵌入；入队后不引用调用方的帧。
func threadFrame(threadID string, frame json.RawMessage) []byte {
	tid, _ := json.Marshal(threadID)
	b := make([]byte, 0, len(frame)+len(tid)+40)
	b = append(b, `{"type":"frame","threadId":`...)
	b = append(b, tid...)
	b = append(b, `,"frame":`...)
	b = append(b, frame...)
	return append(b, '}')
}

// UIResolved 实现 threads.Sink。
func (h *Hub) UIResolved(threadID, requestID string) {
	h.toThread(threadID, map[string]string{"type": "ui.resolved", "threadId": threadID, "requestId": requestID})
}

// LiveReset 实现 threads.Sink。
func (h *Hub) LiveReset(threadID string, processEnded bool) {
	h.toThread(threadID, map[string]any{"type": "live.reset", "threadId": threadID, "processEnded": processEnded})
	h.mu.Lock()
	if len(h.pubs[threadID]) > 0 {
		h.toPublicLocked(threadID, liveResetMsg)
	}
	h.mu.Unlock()
}

// TranscriptReset 实现 threads.Sink。
func (h *Hub) TranscriptReset(threadID string, rev int64) {
	h.toThread(threadID, map[string]any{"type": "transcript.reset", "threadId": threadID, "transcriptRev": rev})
	h.mu.Lock()
	if m := h.pubs[threadID]; len(m) > 0 {
		h.toPublicLocked(threadID, marshal(apigen.WsPublicTranscriptReset{Type: apigen.WsPublicTranscriptResetTypeTranscriptReset, TranscriptRev: rev}))
		// 客户端会以新版本整段重拉：分支跟踪随之作废
		for _, ps := range m {
			ps.rev, ps.resetSent = rev, true
		}
	}
	h.mu.Unlock()
}

// Waiting 实现 threads.Sink。只发给登录的订阅者：公开分享的观看者不在 subs 里。
func (h *Hub) Waiting(threadID string, waiting []apigen.WaitingMessage) {
	if waiting == nil {
		waiting = []apigen.WaitingMessage{}
	}
	h.toThread(threadID, apigen.WsServerAgentWaiting{Type: apigen.WsServerAgentWaitingTypeAgentWaiting, ThreadID: threadID, Waiting: waiting})
}

// PlanResolved 实现 threads.Sink。
func (h *Hub) PlanResolved(threadID string) {
	h.toThread(threadID, map[string]string{"type": "plan.resolved", "threadId": threadID})
}

// Turn 实现 threads.Sink。
func (h *Hub) Turn(threadID string, turn *apigen.RunningTurn) {
	h.toThread(threadID, apigen.WsServerAgentTurn{Type: apigen.WsServerAgentTurnTypeAgentTurn, ThreadID: threadID, Turn: turn})
}

// AgentStatus 实现 threads.Sink。
func (h *Hub) AgentStatus(threadID string, status apigen.AgentStatus) {
	h.toThread(threadID, apigen.WsServerAgentStatus{
		Type: apigen.WsServerAgentStatusTypeAgentStatus, ThreadID: threadID, Status: status,
	})
}

// Orb 实现 threads.Sink。
func (h *Hub) Orb(o apigen.Orb) { h.toAll(map[string]any{"type": "orb", "orb": o}) }

// BrowserRelayState 推送线程的本机浏览器绑定与审批状态变更（M27）。
func (h *Hub) BrowserRelayState(state apigen.ThreadBrowserRelay) {
	h.toThread(state.ThreadID, apigen.WsServerBrowserRelayState{
		Type:  apigen.WsServerBrowserRelayStateType("browser_relay.state"),
		State: state,
	})
}

// BrowserRelayClients 广播当前在线的本机浏览器扩展客户端列表（M27）。
func (h *Hub) BrowserRelayClients(clients []apigen.BrowserRelayClient) {
	if clients == nil {
		clients = []apigen.BrowserRelayClient{}
	}
	h.toAll(apigen.WsServerBrowserRelayClients{
		Type:    apigen.WsServerBrowserRelayClientsType("browser_relay.clients"),
		Clients: clients,
	})
}

func (h *Hub) terminalPrefix(threadID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.subs[threadID] {
		if s.termPrefix != "" {
			return s.termPrefix
		}
	}
	return ""
}

// TermOutput 实现 threads.Sink：线上仍是普通的 `frame` 消息，但只发给开启了 term.watch 的订阅。
// 连接待发超过 TermLag 时丢弃本帧、关闭其观看并发一条 term.lagged（客户端经 terminal_snapshot 重同步后重新开启）。
func (h *Hub) TermOutput(threadID string, frame json.RawMessage) {
	prefix := h.terminalPrefix(threadID)
	if prefix == "" {
		return
	}
	// frame 已由线程服务解析过。大帧仍在锁外拼接，投递时重新核对观看开关。
	b := make([]byte, 0, len(prefix)+len(frame)+1)
	b = append(b, prefix...)
	b = append(b, frame...)
	b = append(b, '}')
	var lagged []byte
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, s := range h.subs[threadID] {
		if s.termPrefix == "" {
			continue
		}
		if c.admitSoft(len(b), h.TermLag) {
			if s.buffering {
				s.buf = append(s.buf, b)
			} else {
				c.release([][]byte{b})
			}
			continue
		}
		s.termPrefix = ""
		if lagged == nil {
			lagged = termLaggedMsg(threadID)
		}
		h.deliverLocked(c, s, lagged)
	}
}

// TermLagged 实现 threads.Sink：orbd 丢弃过终端输出，通知该线程全部观看终端的连接（不改其观看开关）。
func (h *Hub) TermLagged(threadID string) {
	var b []byte
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, s := range h.subs[threadID] {
		if s.termPrefix != "" {
			if b == nil {
				b = termLaggedMsg(threadID)
			}
			h.deliverLocked(c, s, b)
		}
	}
}

// TermResized 实现 threads.Sink。
func (h *Hub) TermResized(threadID, terminalID string, cols, rows int) {
	h.toThread(threadID, apigen.WsServerTermResized{Type: apigen.TermResized, ThreadID: threadID, TerminalID: terminalID, Cols: cols, Rows: rows})
}

func termLaggedMsg(threadID string) []byte {
	b, _ := json.Marshal(apigen.WsServerTermLagged{Type: apigen.TermLagged, ThreadID: threadID})
	return b
}

// deliverLocked 按订阅是否在补发中把消息暂存或排入发送队列（受 MaxPending 约束）。调用方持有 h.mu。
func (h *Hub) deliverLocked(c *conn, s *sub, b []byte) {
	if s.buffering {
		c.stash(&s.buf, b)
		return
	}
	c.enqueue(b)
}
