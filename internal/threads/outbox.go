package threads

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 已受理的消息在送达之前连同正文落库（thread_sends），控制面重启、agent 进程退出都不会无声丢掉它。
//
// 每条消息从受理到 Core 用同一个键（网页给的幂等键，自动投递由 Deliver 生成），正文与输入框草稿的认领同一事务写入：
//
//	queued    还没写给 agent：重启后照原来的顺序续投
//	written   写给了某个 agent 进程，还没有应答
//	accepted  agent 收下了，但可能还排在它内存里的队列中：会话里出现这条消息，或会话静止，才算送达
//	held      搬迁期间暂持，正文在 threads.startup_frames（swaphold.go），放出时回到 queued
//	done      已送达，或由撤回接管（recalled_messages 之后负责它）
//	returned  没有送达或无法确认，正文与附件已还给主人；自动投递的按失败结算给发起方
//
// written / accepted 而收下它的进程已经不在时，只凭会话记录判断：anchor 之后有正文相同的主人消息就是送达了，两条正文相同的按顺序
// 各占一条；找不到就是无法确认，不自动再发。进程还在、只是应答丢了的，用同一个键再写一次，Core 按键去重
// （oryn-command-dedupe.ts），不会执行两次；它只留最近 512 个键，所以只在写出不久、其后写出的也不多时这样做。
//
// 续投照常经过 dispatchLocked：打码记录在写出那一刻重新核对，去掉不能发的图。

const (
	// CodeDraftSendUnconfirmed 表示这一版草稿以前发过，但没有留下记录、无法确认有没有送达（409）；没有再次下发，内容应留在输入框里。
	CodeDraftSendUnconfirmed = "draft_send_unconfirmed"
	// CodeSendReturned 表示这条消息没有送达或无法确认，正文与附件已放在输入框上方（409）；客户端不要再放回一份。
	CodeSendReturned = "send_returned"
	// sendKeep 是送达之后键的保留时长，远大于网页重发的时限。
	sendKeep = 24 * time.Hour
	// resendWithin / resendNewer：写出多久之内、其后又写出不超过多少条时，相信 Core 还记得这个键。
	resendWithin = 10 * time.Minute
	resendNewer  = 256
	// defaultSendCheck 是核对「收下它的进程已经不在」的消息的间隔：退出前写下的会话记录可能还在路上，隔这么久再下结论。
	defaultSendCheck = 5 * time.Second
)

// thread_sends.state。
const (
	sendQueued   = "queued"
	sendWritten  = "written"
	sendAccepted = "accepted"
	sendHeld     = "held"
	sendDone     = "done"
	sendReturned = "returned"
)

func errSendUnconfirmed() error {
	return errf(CodeDraftSendUnconfirmed, "this message was sent before, but whether it reached the agent is unknown")
}

// newSend 是一条要落库的消息。
type newSend struct {
	key         string
	frame       []byte
	attachments []string
	origin      cmdOrigin
	source      inputSource
	tag         string
}

// outSend 是一条正文还留在库里的消息；字段由 t.mu 保护。正文与附件只在库里。
type outSend struct {
	threadID, key string
	cmdType       string
	state, proc   string
	writtenAt     int64
	anchor        int64
	sha           string
	origin        cmdOrigin
	tag           string
	// queueID 是它在 Core 排队区里的 id（见 bindSendsLocked）。
	queueID string
	// p 是在途的命令；重启后还没重新下发、或收下它的进程已经退出时，是最后一次的命令或 nil。
	p        *pendingCmd
	inFlight bool
}

// ---- 受理 ----

// recordSendTx 记下一条新消息；没有键时什么也不做。
func (s *Service) recordSendTx(ctx context.Context, q *db.Queries, threadID string, m newSend, rev int64) error {
	if m.key == "" {
		return nil
	}
	now := s.now()
	if err := q.PruneThreadSends(ctx, db.PruneThreadSendsParams{ThreadID: threadID, Before: now - sendKeep.Milliseconds()}); err != nil {
		return err
	}
	return q.InsertThreadSend(ctx, db.InsertThreadSendParams{ThreadID: threadID, Key: m.key, Rev: rev, State: sendQueued, Frame: m.frame,
		Attachments: jsonList(m.attachments), Origin: int64(m.origin), Source: int64(m.source), Tag: m.tag, CreatedAt: now})
}

// sentBefore 报告草稿的第 rev 版有没有随别的命令发出过。
func sentBefore(ctx context.Context, q *db.Queries, threadID, key string, rev int64) (bool, error) {
	rows, err := q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: rev})
	return slices.ContainsFunc(rows, func(r db.ThreadSend) bool { return r.Key != key }), err
}

// settledSend 查一个内存里已经没有的键（控制面重启过）。known 为真时这条消息已有结果，不能再受理一次：送达了的 resp 是成功的应答，
// 还给主人了的返回错误。正文还在库里的由 get 放回内存，走不到这里。
func (s *Service) settledSend(ctx context.Context, threadID, key, cmdType string) (resp json.RawMessage, known bool, err error) {
	if key == "" {
		return nil, false, nil
	}
	rows, err := s.st.Q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: -1})
	if err != nil || len(rows) == 0 {
		return nil, false, err
	}
	if rows[0].State == sendReturned {
		return nil, true, errf(CodeSendReturned, "this message was not confirmed as delivered; its text is above the message box")
	}
	return sendOK(cmdType), true, nil
}

func sendOK(cmdType string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "response", "id": "", "command": cmdType, "success": true})
	return b
}

// trackSendLocked 把刚受理的命令对应的记录放进内存。调用方持有 t.mu。
func trackSendLocked(t *thread, p *pendingCmd, m newSend) {
	if m.key == "" {
		return
	}
	p.send = &outSend{threadID: t.id, key: m.key, cmdType: p.cmdType, state: sendQueued, origin: p.origin, tag: p.tag, p: p, inFlight: true}
	t.sends = append(t.sends, p.send)
}

// untrackSendLocked 从内存里去掉一条已有结果的记录。调用方持有 t.mu。
func untrackSendLocked(t *thread, r *outSend) {
	t.sends = slices.DeleteFunc(t.sends, func(o *outSend) bool { return o == r })
}

// dropSend 撤销一条没能受理的消息的记录：同一个键之后可以重新受理。
func (s *Service) dropSend(t *thread, r *outSend, key string) {
	if r != nil {
		t.mu.Lock()
		untrackSendLocked(t, r)
		t.mu.Unlock()
	}
	if key == "" {
		return
	}
	if err := s.st.Q.DeleteThreadSend(context.Background(), db.DeleteThreadSendParams{ThreadID: t.id, Key: key}); err != nil {
		slog.Warn("threads: 撤销消息记录失败", "thread", t.id, "err", err)
	}
}

// ---- 送达 ----

// markSendLocked 在消息写给 agent 之前记下写给了哪个进程；记不下来就不写出，否则重启后会当成从没写出过。调用方持有 t.mu。
func (s *Service) markSendLocked(t *thread, frame []byte, p *pendingCmd) error {
	if p == nil || p.send == nil || p.send.state != sendQueued {
		return nil // 同一个键再写一次的（resumeSendLocked）保留第一次的记录
	}
	r := p.send
	at, anchor, sha := s.now(), t.lastSeq, textSha(strings.TrimSpace(frameText(frame)))
	if err := s.st.Q.MarkThreadSendWritten(context.Background(), db.MarkThreadSendWrittenParams{Proc: t.rxProc, WrittenAt: at, Anchor: anchor, Sha: sha,
		ThreadID: t.id, Key: r.key}); err != nil {
		return err
	}
	r.state, r.proc, r.writtenAt, r.anchor, r.sha = sendWritten, t.rxProc, at, anchor, sha
	return nil
}

// unwriteSendLocked 把确定没有到达 agent 的消息改回 queued。调用方持有 t.mu。
func (s *Service) unwriteSendLocked(t *thread, r *outSend) {
	if r.state != sendWritten {
		return
	}
	if err := s.st.Q.SetThreadSendState(context.Background(), db.SetThreadSendStateParams{State: sendQueued, ThreadID: t.id, Key: r.key}); err != nil {
		slog.Warn("threads: 记录消息没有写出失败", "thread", t.id, "err", err)
		return
	}
	r.state = sendQueued
}

// closeSendLocked 结清一条消息：正文从库里删掉，内存里不再跟踪。调用方持有 t.mu。
func (s *Service) closeSendLocked(t *thread, r *outSend, state string) {
	untrackSendLocked(t, r)
	if _, err := s.st.Q.SettleThreadSend(context.Background(), db.SettleThreadSendParams{State: state, ThreadID: t.id, Key: r.key}); err != nil {
		slog.Warn("threads: 结清消息记录失败", "thread", t.id, "state", state, "err", err)
	}
}

// openIn 报告这条消息的正文还留着。
func (r *outSend) openIn(t *thread) bool { return slices.Contains(t.sends, r) }

// answerSendLocked 按 agent 的应答推进一条消息。调用方持有 t.mu。
func (s *Service) answerSendLocked(t *thread, p *pendingCmd, ok, local bool) {
	r := p.send
	if r == nil || !r.openIn(t) {
		return
	}
	r.inFlight = false
	switch {
	case !ok:
		s.refuseSendLocked(t, r, false)
	case local || r.cmdType == "steer_subagent":
		// 本地处理完的斜杠命令、交给子 agent 的插话都不会出现在主会话里：受理就是送达
		s.closeSendLocked(t, r, sendDone)
	case r.state == sendWritten:
		if err := s.st.Q.SetThreadSendState(context.Background(), db.SetThreadSendStateParams{State: sendAccepted, ThreadID: t.id, Key: r.key}); err != nil {
			slog.Warn("threads: 记录 agent 已收下消息失败", "thread", t.id, "err", err)
			return
		}
		r.state = sendAccepted
	}
}

// refuseSendLocked 结清一条确定没有执行的消息：还有人等着应答（网页会把内容放回输入框），或服务端已还原了草稿时只记下结果，
// 否则把正文还给主人。调用方持有 t.mu。
func (s *Service) refuseSendLocked(t *thread, r *outSend, restored bool) {
	r.inFlight = false
	switch {
	case !r.openIn(t):
	case restored || t.keys.listening(r.key) || r.origin == originAuto && r.tag != "":
		s.closeSendLocked(t, r, sendReturned)
	default:
		s.giveBackLocked(t, r, returnFailed)
	}
}

// noteSendTakenLocked 处理会话里出现的主人消息：对应的那条送达了。line 是带 message 的帧。调用方持有 t.mu。
func (s *Service) noteSendTakenLocked(t *thread, line []byte) {
	if len(t.sends) == 0 {
		return
	}
	shas := userTextShas(line)
	for _, r := range t.sends {
		if (r.state == sendWritten || r.state == sendAccepted) && r.proc == t.rxProc && slices.Contains(shas, r.sha) {
			s.closeSendLocked(t, r, sendDone)
			return
		}
	}
}

// settleSendsLocked 在会话静止时结清 agent 收下的消息：它的队列里没有东西了。调用方持有 t.mu，且没有还没应答的消息。
func (s *Service) settleSendsLocked(t *thread) {
	for _, r := range slices.Clone(t.sends) {
		if r.state == sendAccepted && r.proc == t.rxProc {
			s.closeSendLocked(t, r, sendDone)
		}
	}
}

// bindSendsLocked 从 Core 推送的排队区记下每条消息的队列 id。调用方持有 t.mu。
func bindSendsLocked(t *thread, frame []byte) {
	if len(t.sends) == 0 {
		return
	}
	var q struct {
		Steering []coreQueued `json:"steering"`
		FollowUp []coreQueued `json:"followUp"`
	}
	if json.Unmarshal(frame, &q) != nil {
		return
	}
	for _, e := range slices.Concat(q.Steering, q.FollowUp) {
		if slices.ContainsFunc(t.sends, func(r *outSend) bool { return r.queueID == e.ID && r.proc == t.rxProc }) {
			continue
		}
		sha := textSha(strings.TrimSpace(e.Text))
		for _, r := range t.sends {
			if r.queueID == "" && r.proc == t.rxProc && r.state != sendQueued && r.sha == sha {
				r.queueID = e.ID
				break
			}
		}
	}
}

// queueChange 是主人对 Core 排队区的一次改动（queue_remove / queue_edit / queue_clear / abort_and_restore_queue）。
type queueChange struct {
	Type    string `json:"type"`
	QueueID string `json:"queueId"`
	Text    string `json:"text"`
}

// changesQueue 是会让排着的消息不再执行、或换掉正文的命令。
var changesQueue = map[string]bool{"queue_remove": true, "queue_edit": true, "queue_clear": true, "abort_and_restore_queue": true}

// applyQueueChangeLocked 在 agent 应答成功后把主人的改动落到记录上：移走的不再续投、不再提示，改过的按新正文。调用方持有 t.mu。
func (s *Service) applyQueueChangeLocked(t *thread, c queueChange) {
	for _, r := range slices.Clone(t.sends) {
		if r.state != sendAccepted || r.proc != t.rxProc {
			continue
		}
		switch c.Type {
		case "queue_clear", "abort_and_restore_queue":
			s.closeSendLocked(t, r, sendDone)
		case "queue_remove":
			if r.queueID == c.QueueID {
				s.closeSendLocked(t, r, sendDone)
			}
		case "queue_edit":
			if r.queueID == c.QueueID {
				s.editSendLocked(t, r, c.Text)
			}
		}
	}
}

func (s *Service) editSendLocked(t *thread, r *outSend, text string) {
	ctx, sha := context.Background(), textSha(strings.TrimSpace(text))
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key})
	if err == nil {
		err = s.st.Q.EditThreadSend(ctx, db.EditThreadSendParams{Frame: mustSetKeys(row.Frame, map[string]any{"message": text}), Sha: sha, ThreadID: t.id, Key: r.key})
	}
	if err != nil {
		slog.Warn("threads: 记录改过的排队消息失败", "thread", t.id, "err", err)
		return
	}
	r.sha = sha
}

// takeOverSend 记下要撤回的消息，同一事务里结清它原来的记录：之后补发、提示都由撤回负责，主人不会看到两份。
func (s *Service) takeOverSend(ctx context.Context, t *thread, e coreQueued, m db.InsertRecalledMessageParams) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var from *outSend
	sha := textSha(strings.TrimSpace(e.Text))
	for _, r := range t.sends {
		if r.proc != m.Proc || r.state == sendQueued {
			continue
		}
		if r.queueID == e.ID {
			from = r
			break
		}
		if from == nil && r.queueID == "" && r.sha == sha {
			from = r
		}
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.InsertRecalledMessage(ctx, m); err != nil || from == nil {
			return err
		}
		_, err := q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: sendDone, ThreadID: t.id, Key: from.key})
		return err
	})
	if err == nil && from != nil {
		untrackSendLocked(t, from)
	}
	return err
}

// ---- 续投 ----

// loadSendsLocked 在线程加载时放回没有结果的消息：没写出过的排队，写出过的等 agent 流接上再判断。调用方持有 t.mu。
func (s *Service) loadSendsLocked(ctx context.Context, t *thread, row db.Thread) {
	rows, err := s.st.Q.ListOpenThreadSends(ctx, t.id)
	if err != nil {
		slog.Error("threads: 读取没送达的消息失败", "thread", t.id, "err", err)
		return
	}
	for _, m := range rows {
		typ, _, _ := frameHeader(m.Frame)
		r := &outSend{threadID: t.id, key: m.Key, cmdType: typ, state: m.State, proc: m.Proc, writtenAt: m.WrittenAt, anchor: m.Anchor,
			sha: m.Sha, origin: cmdOrigin(m.Origin), tag: m.Tag}
		t.sends = append(t.sends, r)
		if m.State == sendAccepted {
			t.keys.restore(m.Key, sendOK(typ))
		} else {
			t.keys.restore(m.Key, nil)
		}
		switch {
		case row.ArchivedAt != nil && m.State == sendQueued:
			s.giveBackLocked(t, r, returnArchived)
		case m.State == sendQueued && !s.mayResume(ctx, r):
			s.giveBackLocked(t, r, returnForbidden)
		case m.State == sendQueued:
			s.resumeSendLocked(ctx, t, r, false)
		}
	}
	s.watchSendsLocked(t)
}

// ResumeSends 在控制面启动、协调服务就位之后加载有未送达消息的线程，需要时唤醒它们的 orb。
func (s *Service) ResumeSends() {
	s.go_(func(ctx context.Context) {
		threads, err := s.st.Q.ListThreadsWithOpenSends(ctx)
		if err != nil {
			slog.Error("threads: 读取有未送达消息的线程失败", "err", err)
			return
		}
		for _, id := range threads {
			t, err := s.get(ctx, id)
			if err != nil {
				slog.Warn("threads: 加载有未送达消息的线程失败", "thread", id, "err", err)
				continue
			}
			t.mu.Lock()
			orbID := t.orbID
			wake := orbID != "" && (t.queueNeedsWake() || len(t.msgOrder) > 0) && (!t.agentReady() || s.orbState(orbID) != orbStateReady)
			s.recompute(ctx, t)
			t.mu.Unlock()
			if wake {
				s.wake(id, orbID)
			}
		}
	})
}

// sendGate 是 Coordinator 的可选扩展：协调者派发的消息在控制面重启后续投之前，再问一次它是否仍可以联系这个线程。
type sendGate interface {
	MayResume(ctx context.Context, threadID, tag string) bool
}

func (s *Service) mayResume(ctx context.Context, r *outSend) bool {
	gate, ok := s.coord.(sendGate)
	return !ok || r.origin != originAuto || r.tag == "" || gate.MayResume(ctx, r.threadID, r.tag)
}

// resumeSendLocked 重新下发一条消息：没写出过的照原来的顺序；写给了眼下这个进程、应答丢了的用同一个键再写一次。
// Core 可能已经忘了这个键的不再写，按无法确认处理。hold 为真时只排到队首、等下一个进程：agent 状态可能还没变成 exited，
// 直接写会再次落到已退出的进程上。调用方持有 t.mu。
func (s *Service) resumeSendLocked(ctx context.Context, t *thread, r *outSend, hold bool) {
	if r.state == sendWritten {
		newer, err := s.st.Q.CountThreadSendsWrittenAfter(ctx, db.CountThreadSendsWrittenAfterParams{ThreadID: t.id, Proc: r.proc, WrittenAt: r.writtenAt})
		if err != nil || newer > resendNewer || s.now()-r.writtenAt > resendWithin.Milliseconds() {
			s.giveBackLocked(t, r, returnUnknown)
			return
		}
	}
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key})
	if err != nil {
		slog.Error("threads: 读取要续投的消息失败", "thread", t.id, "err", err)
		return
	}
	frame := json.RawMessage(row.Frame)
	// 当时要打断或插进的那个回合可能已经结束：回合还在跑就插进去，否则开始新的一轮，不去中止现在这一轮
	typ, behavior := r.cmdType, map[string]string{"steer": "steer", "abort_and_prompt": "steer", "follow_up": "followUp"}[r.cmdType]
	if behavior != "" {
		typ = "prompt"
		frame = mustSetKeys(frame, map[string]any{"type": typ, "streamingBehavior": behavior})
	}
	p := &pendingCmd{cmdType: typ, origin: r.origin, source: inputSource(row.Source), tag: r.tag, unattended: true, send: r}
	p.reply = func(resp json.RawMessage) { t.keys.finish(r.key, resp) }
	if old := r.p; old != nil {
		p.drafts, p.composer, p.extraTags = old.drafts, old.composer, old.extraTags
		if old.reply != nil {
			p.reply = old.reply
		}
	}
	r.p, r.inFlight = p, true
	var ids []string
	_ = json.Unmarshal([]byte(row.Attachments), &ids)
	if len(ids) > 0 {
		err = s.startDeliveryLocked(t, frame, ids, p, true, hold, s.cfg.ProvisionTimeout)
	} else {
		err = s.enqueueMsgLocked(t, frame, p, hold)
	}
	if err != nil {
		slog.Warn("threads: 没送达的消息没能重新排队", "thread", t.id, "err", err)
		s.giveBackLocked(t, r, returnFailed)
	}
}

// enqueueMsgLocked 按受理顺序排入一条消息：前面有仍在投递附件的消息时排在它后面；hold 见 resumeSendLocked。调用方持有 t.mu。
func (s *Service) enqueueMsgLocked(t *thread, frame []byte, p *pendingCmd, hold bool) error {
	p.id = s.newCmdID()
	line, err := omprpc.SetID(slices.Clone(frame), p.id)
	if err != nil {
		return err
	}
	if hold {
		t.pending[p.id] = p
		t.queue = append([][]byte{line}, t.queue...)
		return nil
	}
	if messageCommands[p.cmdType] && len(t.msgOrder) > 0 {
		sl, err := s.reserveMsgLocked(t, false)
		if err != nil {
			return err
		}
		s.readyMsgLocked(t, sl, line, p)
		return nil
	}
	return s.enqueueLocked(t, line, p)
}

// requeueSendLocked 把确定没有到达 agent 的消息排回队首，等下一个进程。调用方持有 t.mu。
func (s *Service) requeueSendLocked(t *thread, p *pendingCmd) bool {
	r := p.send
	if r == nil || !r.openIn(t) {
		return false
	}
	s.unwriteSendLocked(t, r)
	if r.state != sendQueued {
		return false
	}
	s.resumeSendLocked(context.Background(), t, r, true)
	return true
}

// rewriteSendsLocked 在 agent 就绪时，把写给了眼下这个进程、应答丢了的消息用同一个键再写一次。调用方持有 t.mu 且 agent 就绪。
func (s *Service) rewriteSendsLocked(ctx context.Context, t *thread) {
	for _, r := range slices.Clone(t.sends) {
		if r.state == sendWritten && r.proc == t.rxProc && !r.inFlight {
			s.resumeSendLocked(ctx, t, r, false)
		}
	}
}

// ---- 收下它的进程已经不在 ----

// orphanSend 报告 r 写给了一个不是眼下这个的进程。调用方持有 t.mu。
func (t *thread) orphanSend(r *outSend) bool {
	return (r.state == sendWritten || r.state == sendAccepted) && (t.rxProc == "" || r.proc != t.rxProc)
}

// watchSendsLocked 在有消息写给了别的进程时，隔一会儿核对一次会话记录，直到都有结论。调用方持有 t.mu。
func (s *Service) watchSendsLocked(t *thread) {
	if t.watchingSends || !slices.ContainsFunc(t.sends, t.orphanSend) {
		return
	}
	t.watchingSends = s.go_(func(ctx context.Context) {
		tick := time.NewTicker(s.sendCheck)
		defer tick.Stop()
		for gone := false; ; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			t.mu.Lock()
			was := gone
			// 连着两次都看到没有进程才算：控制面刚起来时，活着的 agent 要等 orbd 报上来
			if gone = t.rxProc != "" || s.procGoneLocked(t); gone && (was || t.rxProc != "") {
				s.judgeSendsLocked(ctx, t)
			}
			t.watchingSends = slices.ContainsFunc(t.sends, t.orphanSend)
			again := t.watchingSends
			t.mu.Unlock()
			if !again {
				return
			}
		}
	})
}

// procGoneLocked 报告线程确定没有在跑的 agent 进程。orb 冻结、link 断开时进程可能还在，不下结论。调用方持有 t.mu。
func (s *Service) procGoneLocked(t *thread) bool {
	if t.orbID == "" || t.agentStatus == apigen.AgentStatusExited {
		return true
	}
	switch s.orbState(t.orbID) {
	case orbStateDeleted, orbStateFailed, "deleting", "stopped":
		return true
	case orbStateReady:
		_, up := s.orbs.Ctl(t.orbID)
		return up && !t.starting && t.agent == nil && t.agentStatus == apigen.AgentStatusNone
	}
	return false
}

// judgeSendsLocked 给收下它的进程已经不在的消息下结论：会话里有它就是送达了，否则无法确认。调用方持有 t.mu。
func (s *Service) judgeSendsLocked(ctx context.Context, t *thread) {
	var rows []*outSend
	for _, r := range t.sends {
		if t.orphanSend(r) {
			rows = append(rows, r)
		}
	}
	taken, err := s.matchSends(ctx, t.id, rows)
	if err != nil {
		slog.Warn("threads: 读取会话记录以核对消息失败，稍后再试", "thread", t.id, "err", err)
		return
	}
	for _, r := range rows {
		if !taken[r] {
			s.giveBackLocked(t, r, returnUnknown)
			continue
		}
		s.closeSendLocked(t, r, sendDone)
		if err := s.st.Q.MarkSentImagesTaken(ctx, sentImagesKey(r)); err != nil {
			slog.Warn("threads: 记录消息已被读到失败", "thread", t.id, "err", err)
		}
		t.keys.finish(r.key, sendOK(r.cmdType))
	}
	s.judgeSentLocked(ctx, t, false)
}

// matchSends 把消息与主会话里的 user 消息一一对应：按受理顺序，每条取 anchor 之后第一条还没被占用、正文相同的。
func (s *Service) matchSends(ctx context.Context, threadID string, rows []*outSend) (map[*outSend]bool, error) {
	out := map[*outSend]bool{}
	if len(rows) == 0 {
		return out, nil
	}
	after := rows[0].anchor
	for _, r := range rows {
		after = min(after, r.anchor)
	}
	const page = 500
	for {
		entries, err := s.st.Q.ListEntriesAfter(ctx, db.ListEntriesAfterParams{ThreadID: threadID, AfterSeq: after, Limit: page})
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			after = e.Seq
			if e.Type != "message" || e.Stale || strings.Contains(e.File, "/") {
				continue
			}
			shas := userTextShas(e.Payload)
			for _, r := range rows {
				if !out[r] && e.Seq > r.anchor && slices.Contains(shas, r.sha) {
					out[r] = true
					break
				}
			}
		}
		if len(entries) < page {
			return out, nil
		}
	}
}

// ---- 还给主人 ----

// returnReason 是正文还给主人的原因，也写在冲突副本的设备 id 里供前端说明。
type returnReason string

const (
	returnUnknown   returnReason = "unknown"   // 无法确认有没有送达
	returnFailed    returnReason = "failed"    // 没有送达
	returnArchived  returnReason = "archived"  // 线程已归档，没有发送
	returnForbidden returnReason = "forbidden" // 发起方已不能联系这个线程，没有发送
)

var returnError = map[returnReason]string{
	returnUnknown:   "the agent stopped before confirming this message; it may or may not have been read and was not sent again",
	returnFailed:    "this message was not delivered",
	returnArchived:  "this message was not delivered: the thread is archived",
	returnForbidden: "this message was not delivered: its sender can no longer reach this thread",
}

const unsentTail, unsentTailEn = "文字和可以发送的附件在输入框上方，可以取回、复制或丢弃。", " Its text and the attachments that may be sent are above the message box."

var unsentNotes = map[returnReason][2]string{
	returnUnknown: {"有一条消息无法确认有没有送达：收下它的 agent 进程退出了，会话里没有它。没有自动重发，免得执行两次。" + unsentTail,
		"One message may or may not have been read: the agent process that took it exited and it is not in the conversation. It was not sent again, so it cannot run twice." + unsentTailEn},
	returnFailed: {"有一条消息没有送达。" + unsentTail, "One message was not delivered." + unsentTailEn},
	returnArchived: {"这个线程已归档，有一条排队的消息没有发送。" + unsentTail,
		"This thread is archived, so one queued message was not sent." + unsentTailEn},
	returnForbidden: {"有一条排队的消息没有发送：发起方已不能联系这个线程。" + unsentTail,
		"One queued message was not sent: its sender can no longer reach this thread." + unsentTailEn},
}

// giveBackLocked 结束一条不会再发的消息：带标签的自动投递按失败结算给发起方，其余把正文与附件放到输入框上方。放好之前记录留着，
// 中途退出的话重启后再来。调用方持有 t.mu。
func (s *Service) giveBackLocked(t *thread, r *outSend, why returnReason) {
	if !r.openIn(t) {
		return
	}
	resp, _ := json.Marshal(map[string]any{"type": "response", "id": "", "command": r.cmdType, "success": false, "code": CodeSendReturned, "error": returnError[why]})
	if r.tag != "" && r.origin == originAuto {
		s.closeSendLocked(t, r, sendReturned)
		if r.p == nil || r.p.tag != "" {
			s.endTurn(t.id, TurnEvent{Tag: r.tag, Status: TurnError, Error: returnError[why]})
		}
		return
	}
	untrackSendLocked(t, r)
	s.go_(func(ctx context.Context) {
		if err := s.returnSend(ctx, r, why); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("threads: 没送达的消息没能还给主人，重启后再试", "thread", r.threadID, "err", err)
			return
		}
		t.keys.finish(r.key, resp)
	})
}

func (s *Service) returnSend(ctx context.Context, r *outSend, why returnReason) error {
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: r.threadID, Key: r.key})
	if err != nil {
		return err
	}
	var ids []string
	_ = json.Unmarshal([]byte(row.Attachments), &ids)
	to := string(why)
	if r.origin == originAuto {
		to += "-auto"
	}
	return s.putBack(ctx, r.threadID, returned{
		message: frameText(row.Frame), refs: slices.Concat(ids, frameImageRefs(row.Frame)), device: unsentDevice, to: to, note: unsentNotes[why],
		settle: func(q *db.Queries) error {
			_, err := q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: sendReturned, ThreadID: r.threadID, Key: r.key})
			return err
		},
	})
}

// sentImagesKey 是这条消息在 sent_images 里的键：同一条消息无论写出几次都只登记一次。
func sentImagesKey(r *outSend) string { return r.threadID + "/" + r.key }

// newSendKey 是自动投递的键。
func newSendKey() string { return ids.New("snd") }
