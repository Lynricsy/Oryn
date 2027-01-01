package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/coder/websocket"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 匿名（公开分享）连接的限额。
const (
	// MaxPublicPerShare / MaxPublicTotal 是每个分享与全局的匿名连接上限。
	MaxPublicPerShare = 64
	MaxPublicTotal    = 512
	// publicReadLimit 是匿名客户端单条消息上限（只接受 ping）。
	publicReadLimit = 4 << 10
	// closeRevoked 是分享撤销 / 线程删除时的关闭码。
	closeRevoked websocket.StatusCode = 4001

	// 补发按页流式发送，不再整段物化：每页至多 entriesBatch 条、payload 合计约 publicReplayPageBytes；
	// 发送队列（不含补发期间暂存的实时消息）降到 publicReplayWindow 以下才读下一页，慢客户端只会让补发变慢，
	// 不会让服务端替它攒下整段历史。
	publicReplayPageBytes = 512 << 10
	publicReplayWindow    = 1 << 20
	// maxPublicReplays 是全局同时在补发的匿名连接数：补发要扫 SQLite 并逐页编码，名额满时排队（随连接断开退出）。
	maxPublicReplays = 16
	// maxPublicPendingBranch 是补发期间暂存的分支事件上限：超过就不再逐个暂存，补发完成后直接让客户端重建（transcript.reset）。
	maxPublicPendingBranch = 1024
)

// publicReplays 是全局的补发名额（maxPublicReplays）。
var publicReplays = make(chan struct{}, maxPublicReplays)

// publicFrameTypes 是匿名连接能收到的 omp 帧类型（其余帧——待答请求、终端、队列、状态、子 agent 进度等——一律不发）；
// 白名单内的帧还要过 publicFrame 的内容过滤。
var publicFrameTypes = map[string]bool{
	"message_start": true, "message_update": true, "message_end": true,
	"tool_execution_start": true, "tool_execution_update": true, "tool_stream_update": true, "tool_execution_end": true,
	"agent_start": true, "agent_end": true,
	// 提交帧只带消息 id 与条目 id（条目匿名连接本来就能在 entries 里看到）：分享页据此清除在途消息
	"oryn_entry_committed": true,
}

// PublicSub 描述一条匿名连接要看的分享。Backfill 打开公开范围内 after < seq ≤ upTo 的补发游标（范围在打开时固定），
// Filter 是对实时到达条目的同一过滤（返回 false 即不发）。Mask 返回当前的密钥遮挡规则，全部匿名内容都经过它；返回错误表示
// 暂时没法确认，内容先不公开。
type PublicSub struct {
	ShareID, ThreadID string
	Backfill          func(ctx context.Context, after, upTo int64) (BackfillCursor, error)
	Mask              func() (PublicMask, error)
	Filter            func(PublicMask, threads.Entry) (threads.Entry, bool)
}

// BackfillCursor 按 seq 升序返回下一页（至多 maxEntries 条、payload 合计约 maxBytes，至少一条）；返回空页表示读完。
// release 归还这页占用的读取预算，调用方在这页发出（放进发送队列）后调用；出错时为 nil。
type BackfillCursor func(ctx context.Context, maxEntries, maxBytes int) (es []threads.Entry, release func(), err error)

// pubSub 是匿名连接对线程的订阅；由 Hub.mu 保护。补发期间实时事件先进 buf，分支事件先进 pending。
type pubSub struct {
	shareID   string
	share     *pubShare
	buffering bool
	buf       [][]byte
	lastState string
	lastTitle string
	// branch 跟踪客户端手里的活动分支；叶子跳到它之外时发 transcript.reset 让客户端整段重拉（B7）。
	branch branchView
	// pending 是补发期间到达的分支事件：补发完成、branch 以补发内容初始化之后按序重放。
	pending []branchEvent
	// rev 是客户端当前的转录版本（transcript.reset 要带上它）。
	rev int64
	// resetSent 为真表示已让客户端重连（之后的分支事件不再处理）。
	resetSent bool
	// bufBytes 是 buf 的总字节数：等发送队列回落时要把它刨掉（它在补发完成前不会被发送）。
	bufBytes int
	// pendingOverflow 为真表示补发期间的分支事件超过 maxPublicPendingBranch，已丢弃，补发完成后直接重建。
	pendingOverflow bool
}

// stash 暂存补发期间到达的实时消息（计入连接的待发预算，超限即断开）。调用方持有 h.mu。
func (ps *pubSub) stash(c *conn, b []byte) {
	n := len(ps.buf)
	c.stash(&ps.buf, b)
	if len(ps.buf) > n {
		ps.bufBytes += len(b)
	}
}

type publicSnapshot struct {
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	State         string            `json:"state"`
	LeafEntryID   *string           `json:"leafEntryId,omitempty"`
	LastSeq       int64             `json:"lastSeq"`
	TranscriptRev int64             `json:"transcriptRev"`
	FullReplay    bool              `json:"fullReplay"`
	Live          []json.RawMessage `json:"live"`
	Subagents     []json.RawMessage `json:"subagents"`
}

type publicEntries struct {
	Type        string          `json:"type"`
	Entries     []threads.Entry `json:"entries"`
	LeafEntryID *string         `json:"leafEntryId,omitempty"`
	LastSeq     int64           `json:"lastSeq"`
}

func publicTitle(t string) string {
	if t == "" {
		return "Untitled"
	}
	return t
}

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("realtime: 编码消息失败", "err", err)
		return nil
	}
	return b
}

var revokedMsg = marshal(apigen.WsPublicRevoked{Type: apigen.ShareRevoked})

// reservePublic 在升级前占一个匿名名额；分享已撤销返回 404，名额已满返回 503。
func (h *Hub) reservePublic(shareID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.revokedShares[shareID]:
		return http.StatusNotFound
	case h.pubTotal >= h.MaxPublicTotal || h.pubPerShare[shareID] >= h.MaxPublicPerShare:
		return http.StatusServiceUnavailable
	}
	h.pubTotal++
	h.pubPerShare[shareID]++
	return 0
}

func (h *Hub) releasePublicLocked(shareID string) {
	h.pubTotal--
	if h.pubPerShare[shareID]--; h.pubPerShare[shareID] <= 0 {
		delete(h.pubPerShare, shareID)
	}
}

// ServePublic 处理公开分享的匿名 WebSocket：share.snapshot → 分批补发公开条目 → 放出缓冲的实时事件 → 只认 ping。
// 匿名连接不进 conns / subs，只收到显式写给它的消息；不算 focus、不记用户交互、不唤醒 orb。
func (h *Hub) ServePublic(w http.ResponseWriter, r *http.Request, sub PublicSub, after int64, rev *int64) {
	switch h.reservePublic(sub.ShareID) {
	case http.StatusNotFound:
		writeJSONError(w, http.StatusNotFound, `{"code":"not_found","message":"not found"}`)
		return
	case http.StatusServiceUnavailable:
		writeJSONError(w, http.StatusServiceUnavailable, `{"code":"share_busy","message":"too many viewers"}`)
		return
	}
	// 默认的同源 Origin 校验保留：匿名连接没有票据，只允许本站页面发起
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode:      websocket.CompressionContextTakeover,
		CompressionThreshold: 512,
	})
	if err != nil {
		h.mu.Lock()
		h.releasePublicLocked(sub.ShareID)
		h.mu.Unlock()
		return
	}
	ws.SetReadLimit(publicReadLimit)
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{h: h, id: fmt.Sprintf("pub-%d", h.nextConn.Add(1)), ws: ws, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), public: true}
	go c.writeLoop()
	var mine *pubSub
	defer h.dropPublic(c, sub, &mine)

	var snap threads.Snapshot
	err = h.svc.Subscribe(ctx, sub.ThreadID, func(s threads.Snapshot) {
		full := (rev != nil && *rev != s.TranscriptRev) || (rev == nil && after > 0 && s.TranscriptRev > 0)
		if full {
			after = 0
		}
		snap = s
		view := &pubShare{id: sub.ShareID, mask: sub.Mask, filter: sub.Filter}
		m, err := sub.Mask()
		var live []json.RawMessage
		if err == nil {
			live, view, err = view.live(s.Agent.Live)
		}
		if err != nil {
			c.finish(liveResetMsg, websocket.StatusTryAgainLater, "paused")
			return
		}
		title := publicTitle(m.Text(h.svc.PublicTitle(ctx, sub.ThreadID)))
		state := string(s.Thread.State)
		mine = &pubSub{shareID: sub.ShareID, share: view, buffering: true, lastState: state, lastTitle: title, rev: s.TranscriptRev}
		h.mu.Lock()
		if h.revokedShares[sub.ShareID] {
			// 撤销发生在占名额之后、登记之前：不登记，直接以撤销收尾
			h.mu.Unlock()
			mine = nil
			c.finish(revokedMsg, closeRevoked, "revoked")
			return
		}
		if shared := h.shareOfLocked(sub.ThreadID, sub.ShareID); shared != nil {
			mine.share = shared
		}
		subs := h.pubs[sub.ThreadID]
		if subs == nil {
			subs = map[*conn]*pubSub{}
			h.pubs[sub.ThreadID] = subs
		}
		subs[c] = mine
		h.mu.Unlock()
		// 子 agent 的进度不公开（F3）：subagents 恒为空；快照不计入积压预算，由 replayPublic 的窗口等它写出
		c.sendReplay(publicSnapshot{
			Type: string(apigen.ShareSnapshot), Title: title, State: state, LeafEntryID: s.LeafEntryID, LastSeq: s.LastSeq,
			TranscriptRev: s.TranscriptRev, FullReplay: full, Live: live, Subagents: []json.RawMessage{},
		})
	})
	if errors.Is(err, threads.ErrNotFound) {
		// 线程已删除：分享随之失效
		c.finish(revokedMsg, closeRevoked, "revoked")
		c.waitClosed()
		return
	}
	if err != nil {
		slog.Warn("realtime: 公开分享订阅失败", "share", sub.ShareID, "err", err)
		c.close(websocket.StatusInternalError, "subscribe failed")
		return
	}
	if mine == nil {
		c.waitClosed()
		return
	}
	// 补发期间就开始读：客户端断开（或发了 ping 以外的消息）立即关闭连接、取消 ctx，进行中的查询随之中止
	go func() {
		c.publicReadLoop(func(b []byte) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.pubs[sub.ThreadID][c] == mine && mine.buffering {
				mine.stash(c, b)
				return
			}
			c.enqueue(b)
		})
		c.close(websocket.StatusNormalClosure, "")
	}()
	tip, err := h.replayPublic(ctx, c, sub, mine, after, snap)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("realtime: 公开分享补发失败", "share", sub.ShareID, "err", err)
			c.close(websocket.StatusInternalError, "backfill failed")
		}
		return
	}
	// 客户端手里的分支 = 补发内容（全量补发）或此前已持有的、以快照叶子为末端的分支（续传）
	fallback := ""
	if after > 0 {
		fallback = deref(snap.LeafEntryID)
	}
	h.mu.Lock()
	if h.pubs[sub.ThreadID][c] == mine {
		mine.branch.init(tip, fallback, deref(snap.LeafEntryID))
		reset := mine.pendingOverflow
		for _, ev := range mine.pending {
			if reset {
				break
			}
			reset = mine.branch.apply(ev)
		}
		mine.pending, mine.pendingOverflow = nil, false
		c.release(mine.buf)
		mine.buf, mine.bufBytes, mine.buffering = nil, 0, false
		if reset && !mine.resetSent {
			h.resetPublicLocked(c, mine)
		}
	}
	h.mu.Unlock()
	c.waitClosed()
}

// replayPublic 分页补发 (after, snap.LastSeq] 的公开条目：先占全局补发名额，再按固定游标逐页读、逐页发，
// 每页之前等发送队列回落到 publicReplayWindow 以下。返回补发内容里最后一条在分支上的条目（初始化分支末端用）。
func (h *Hub) replayPublic(ctx context.Context, c *conn, sub PublicSub, mine *pubSub, after int64, snap threads.Snapshot) ([]branchLink, error) {
	if after >= snap.LastSeq {
		return nil, nil
	}
	select {
	case publicReplays <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-publicReplays }()
	next, err := sub.Backfill(ctx, after, snap.LastSeq)
	if err != nil {
		return nil, err
	}
	// 在归还读取预算前一次编码整页；下一页到达时只追加游标，不再用 RawMessage 重新扫描、复制正文。
	type replayPage struct {
		Type        string          `json:"type"`
		Entries     []threads.Entry `json:"entries"`
		LeafEntryID *string         `json:"leafEntryId,omitempty"`
	}
	var tip []branchLink
	var prevJSON []byte
	var prevLastSeq int64
	flush := func(last int64) {
		b := append(prevJSON[:len(prevJSON)-1], `,"lastSeq":`...)
		b = strconv.AppendInt(b, last, 10)
		c.enqueue(append(b, '}'))
		prevJSON = nil
	}
	for {
		if err := c.waitWindow(ctx, publicReplayWindow, mine); err != nil {
			return nil, err
		}
		es, release, err := next(ctx, entriesBatch, publicReplayPageBytes)
		if err != nil {
			return nil, err
		}
		// RT1-06：立刻序列化当页条目并归还 readBudget，绝不在持有一页预算的同时阻塞等下一页预算，
		// 彻底消除多观众并发补发时的读取预算死锁/饥饿风险。
		var curJSON []byte
		var curLastSeq int64
		if len(es) > 0 {
			// 初始化分支只需最后一条有效链接，不必为整页解析 activeLeafId。
			for i := len(es) - 1; i >= 0; i-- {
				if link, ok := branchLinkOf(es[i]); ok {
					tip = []branchLink{link}
					break
				}
			}
			curLastSeq = es[len(es)-1].Seq
			curJSON, err = json.Marshal(replayPage{Type: string(apigen.WsPublicEntriesTypeEntries), Entries: es, LeafEntryID: snap.LeafEntryID})
		}
		release()
		if err != nil {
			return nil, err
		}
		// 每页晚一步发出：最后一页的 lastSeq 要带快照的 last_seq（客户端据此知道补发到哪了）
		if prevJSON != nil {
			if len(es) == 0 {
				flush(snap.LastSeq)
			} else {
				flush(prevLastSeq)
			}
		}
		if len(es) == 0 {
			return tip, nil
		}
		prevJSON, prevLastSeq = curJSON, curLastSeq
	}
}

func writeJSONError(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body + "\n"))
}

// pongMsg 是对 ping 的应答。
var pongMsg = marshal(map[string]string{"type": "pong"})

// publicReadLoop 只接受 ping；任何其它消息即以 1008 关闭。pong 经 reply 发出（补发期间与实时消息一样先暂存，保持先后）。
func (c *conn) publicReadLoop(reply func([]byte)) {
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) != nil || m.Type != "ping" {
			c.close(websocket.StatusPolicyViolation, "only ping is accepted")
			return
		}
		reply(pongMsg)
	}
}

// dropPublic 移除匿名连接并归还名额（不调用 Focus：匿名连接从不 focus）。
func (h *Hub) dropPublic(c *conn, sub PublicSub, mine **pubSub) {
	c.close(websocket.StatusNormalClosure, "")
	h.mu.Lock()
	if m := h.pubs[sub.ThreadID]; m != nil && *mine != nil && m[c] == *mine {
		c.discard((*mine).buf)
		delete(m, c)
		if len(m) == 0 {
			delete(h.pubs, sub.ThreadID)
		}
	}
	h.releasePublicLocked(sub.ShareID)
	h.mu.Unlock()
}

// ClosePublic 给该分享的全部匿名连接发 share.revoked 并以 4001 关闭；此后该分享不再接受新连接。
func (h *Hub) ClosePublic(shareID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedShares[shareID] = true
	for tid, m := range h.pubs {
		for c, ps := range m {
			if ps.shareID != shareID {
				continue
			}
			c.discard(ps.buf)
			delete(m, c)
			c.finish(revokedMsg, closeRevoked, "revoked")
		}
		if len(m) == 0 {
			delete(h.pubs, tid)
		}
	}
}

// closeThreadPublicLocked 关闭线程的全部匿名连接（线程删除）。调用方持有 h.mu。
func (h *Hub) closeThreadPublicLocked(threadID string) {
	for c, ps := range h.pubs[threadID] {
		c.discard(ps.buf)
		c.finish(revokedMsg, closeRevoked, "revoked")
	}
	delete(h.pubs, threadID)
}

// toPublicLocked 把 b 投递给线程的全部匿名连接（补发中的先缓冲）。调用方持有 h.mu。
func (h *Hub) toPublicLocked(threadID string, b []byte) {
	if b == nil {
		return
	}
	for c, ps := range h.pubs[threadID] {
		if ps.buffering {
			ps.stash(c, b)
			continue
		}
		c.enqueue(b)
	}
}

// publicEntries 把新条目按各分享过滤、遮挡后发 entries（不带 threadId），再把这批条目交给分支跟踪。同一分享的多个观众
// 共用一次过滤与编码（RT1-07）；这些都在 h.mu 之外做（见 sharesOf）。
func (h *Hub) publicEntries(threadID string, es []threads.Entry, leaf *string, lastSeq int64) {
	encoded := map[*pubShare][]byte{}
	for _, share := range h.sharesOf(threadID) {
		m, err := share.mask()
		if err != nil {
			h.pausePublic(threadID, share)
			continue
		}
		out := make([]threads.Entry, 0, len(es))
		for _, e := range es {
			if pe, ok := share.filter(m, e); ok {
				out = append(out, pe)
			}
		}
		encoded[share] = nil
		if len(out) > 0 {
			encoded[share] = marshal(publicEntries{Type: string(apigen.WsPublicEntriesTypeEntries), Entries: out, LeafEntryID: leaf, LastSeq: lastSeq})
		}
	}
	ev := branchEvent{entries: true, links: linksOf(es), leaf: deref(leaf)}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, ps := range h.pubs[threadID] {
		b, ok := encoded[ps.share]
		switch {
		case !ok:
			// 处理期间才加入的分享没有这批内容：让它从头拉取
			h.resetViewLocked(c, ps)
			continue
		case b == nil:
		case ps.buffering:
			ps.stash(c, b)
		default:
			c.enqueue(b)
		}
		h.branchLocked(c, ps, ev)
	}
}

// publicState 在线程状态或标题变化时发 share.state；叶子变化交给分支跟踪（切分支不产生新条目，
// 只经 index.patch 体现，B7）。
func (h *Hub) publicState(t apigen.Thread) {
	titles := map[*pubShare]string{}
	var title string // t 是给主人看的：顶替标题与正式标题分不出来，公开标题按库里的行算
	for i, share := range h.sharesOf(t.ID) {
		if i == 0 {
			title = h.svc.PublicTitle(context.Background(), t.ID)
		}
		m, err := share.mask()
		if err != nil {
			h.pausePublic(t.ID, share)
			continue
		}
		titles[share] = publicTitle(m.Text(title))
	}
	state := string(t.State)
	ev := branchEvent{leaf: deref(t.LeafEntryID)}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, ps := range h.pubs[t.ID] {
		title, ok := titles[ps.share]
		if !ok {
			// 上面没见过的分享：索引更新不在线程锁内广播，期间可能有新连接；它的快照已带着标题与状态
			title = ps.lastTitle
		}
		if ps.lastState != state || ps.lastTitle != title {
			ps.lastState, ps.lastTitle = state, title
			b := marshal(apigen.WsPublicState{Type: apigen.ShareState, State: t.State, Title: title})
			if ps.buffering {
				ps.stash(c, b)
			} else {
				c.enqueue(b)
			}
		}
		h.branchLocked(c, ps, ev)
	}
}

// Notification 实现 notify.Broadcaster：新通知广播给全部私有连接（匿名连接收不到）。
func (h *Hub) Notification(n apigen.Notification) {
	h.toAll(apigen.WsServerNotification{Type: apigen.WsServerNotificationTypeNotification, Notification: n})
}

// NotificationsRead 实现 notify.Broadcaster：id 非空 = 只这一条已读；threadID 非空 = 该线程；都为空 = 全部已读。
func (h *Hub) NotificationsRead(threadID, id string) {
	m := apigen.WsServerNotificationsRead{Type: apigen.NotificationsRead}
	if threadID != "" {
		m.ThreadID = &threadID
	}
	if id != "" {
		m.ID = &id
	}
	h.toAll(m)
}

// NotificationsResolved 实现 notify.Broadcaster：这些 input 通知对应的请求已解决，客户端据此去掉站内作答按钮。
func (h *Hub) NotificationsResolved(ids []string, at int64, reason apigen.WsServerNotificationsResolvedReason) {
	msg := apigen.WsServerNotificationsResolved{Type: apigen.WsServerNotificationsResolvedTypeNotificationsResolved, Ids: ids, At: at}
	if reason != "" {
		msg.Reason = &reason
	}
	h.toAll(msg)
}

// SchedulesChanged 实现 schedule.Config.Changed：某个定时的定义或运行记录变了，广播给全部私有连接（契约 C7.2）。
func (h *Hub) SchedulesChanged(scheduleID string) {
	h.toAll(apigen.WsServerSchedulesChanged{Type: apigen.WsServerSchedulesChangedTypeSchedulesChanged, ScheduleID: scheduleID})
}

// GitHubChanged 实现 github.Config.Changed：GitHub 集成状态变了，广播给全部私有连接（M14）。
func (h *Hub) GitHubChanged() {
	h.toAll(apigen.WsServerGitHubChanged{Type: apigen.WsServerGitHubChangedTypeGitHubChanged})
}

// SshChanged 实现 sshgw.Config.Changed：SSH 主机、钥匙、指纹或测试结果变了，广播给全部私有连接（M18）。
func (h *Hub) SshChanged() {
	h.toAll(apigen.WsServerSSHChanged{Type: apigen.WsServerSSHChangedTypeSSHChanged})
}

// ComposerChanged 实现 composer.Config.Changed：常用语、输入设置变了或习惯被清空，广播给全部私有连接（M47）。
func (h *Hub) ComposerChanged() {
	h.toAll(apigen.WsServerComposerChanged{Type: apigen.WsServerComposerChangedTypeComposerChanged})
}

// AssistantIdentityChanged 实现 bots.Config.IdentityChanged：Bot 的身份变了，带 botId 广播给全部私有连接（M41；M44 加 botId）。
func (h *Hub) AssistantIdentityChanged(botID string) {
	msg := apigen.WsServerAssistantIdentityChanged{Type: apigen.WsServerAssistantIdentityChangedTypeAssistantIdentityChanged}
	if botID != "" {
		msg.BotID = &botID
	}
	h.toAll(msg)
}

// BotsChanged 实现 bots.Config.Changed：Bot 列表或归档状态变了，广播给全部私有连接（M44）。
func (h *Hub) BotsChanged() {
	h.toAll(apigen.WsServerBotsChanged{Type: apigen.WsServerBotsChangedTypeBotsChanged})
}

// CharactersChanged 广播制作角色的进展（jobID）或角色库的变化（空）。
func (h *Hub) CharactersChanged(jobID string) {
	msg := apigen.WsServerCharactersChanged{Type: apigen.WsServerCharactersChangedTypeCharactersChanged}
	if jobID != "" {
		msg.JobID = &jobID
	}
	h.toAll(msg)
}

// AssistantGateChanged 实现 coord.Service.OnGateChanged：守门人设置变了，广播给全部私有连接（M42）。
func (h *Hub) AssistantGateChanged() {
	h.toAll(apigen.WsServerAssistantGateChanged{Type: apigen.WsServerAssistantGateChangedTypeAssistantGateChanged})
}

// ProjectRepoChanged 实现 repos.Config.Changed：项目仓库镜像状态变了，广播给全部私有连接（M24）。
func (h *Hub) ProjectRepoChanged(projectID string) {
	h.toAll(apigen.WsServerProjectRepoChanged{Type: apigen.WsServerProjectRepoChangedTypeProjectRepoChanged, ProjectID: projectID})
}

// ProjectTodosChanged 实现 todos.Config.Changed：某个项目的待办变了，广播给全部私有连接。
func (h *Hub) ProjectTodosChanged(projectID string) {
	h.toAll(apigen.WsServerProjectTodosChanged{Type: apigen.WsServerProjectTodosChangedTypeProjectTodosChanged, ProjectID: projectID})
}

// SpaceNotesChanged 实现 coord.Config.SpaceNotesChanged：某个 Space 的笔记变了，广播给全部私有连接。
func (h *Hub) SpaceNotesChanged(spaceID string) {
	h.toAll(apigen.WsServerSpaceNotesChanged{Type: apigen.WsServerSpaceNotesChangedTypeSpaceNotesChanged, SpaceID: spaceID})
}

// OwnerQuestionsChanged 供 coord.SetQuestionsChanged：某个 Space 协调对话的提问卡变了，广播给全部私有连接。
func (h *Hub) OwnerQuestionsChanged(threadID string) {
	h.toAll(apigen.WsServerOwnerQuestionsChanged{Type: apigen.WsServerOwnerQuestionsChangedTypeOwnerQuestionsChanged, ThreadID: threadID})
}

// HeldAnswerChanged 不带答案内容，不发给分享观众。
func (h *Hub) HeldAnswerChanged(answer apigen.HeldAnswer) {
	h.toAll(apigen.WsServerHeldAnswerChanged{Type: "held_answer.changed", Answer: answer})
}

// ThreadResultChanged 只通知私有连接，分享观众不订阅收件箱。
func (h *Hub) ThreadResultChanged(threadID string) {
	h.toAll(apigen.WsServerThreadResultChanged{Type: apigen.WsServerThreadResultChangedTypeThreadResultChanged, ThreadID: threadID})
}

// ProjectLinksChanged 实现 links.Config.Changed：某个项目的关联变了（M53），广播给全部私有连接。
func (h *Hub) ProjectLinksChanged(projectID string) {
	h.toAll(apigen.WsServerProjectLinksChanged{Type: apigen.WsServerProjectLinksChangedTypeProjectLinksChanged, ProjectID: projectID})
}

// WorkItemsChanged 实现 workitems.Config.Changed：某个 Bot 的事项变了，广播给全部私有连接（M49）。
func (h *Hub) WorkItemsChanged(botID string) {
	h.toAll(apigen.WsServerWorkItemsChanged{Type: apigen.WsServerWorkItemsChangedTypeWorkItemsChanged, BotID: botID})
}

// MainTurnTitle 实现 coord.SetTurnTitles 的通知：主线一个回合的标题刚生成，广播给全部私有连接。
func (h *Hub) MainTurnTitle(threadID string, t apigen.MainTurnTitle) {
	h.toAll(apigen.WsServerMainTurnTitle{Type: apigen.WsServerMainTurnTitleTypeMainTurnTitle, ThreadID: threadID, Title: t})
}

// BoxesChanged 实现 boxes.Config.Changed：box、app、部署、活动或 box 上的线程变了，广播给全部私有连接（M23）。
func (h *Hub) BoxesChanged() {
	h.toAll(apigen.WsServerBoxesChanged{Type: apigen.WsServerBoxesChangedTypeBoxesChanged})
}

// SandboxesChanged 实现 sandboxes.Config.Changed：某线程名下的沙箱变了，广播给全部私有连接（M30）。
func (h *Hub) SandboxesChanged(threadID string) {
	h.toAll(apigen.WsServerSandboxesChanged{Type: apigen.WsServerSandboxesChangedTypeSandboxesChanged, ThreadID: threadID})
}
