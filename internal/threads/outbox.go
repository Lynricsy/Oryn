package threads

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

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
	// telegramKeep 要长于 Telegram 重送没确认的更新的时限（24 小时）。
	telegramKeep = 48 * time.Hour
	// resendWithin / resendNewer：写出多久之内、其后又写出不超过多少条时，相信 Core 还记得这个键。
	resendWithin = 10 * time.Minute
	resendNewer  = 256
	// defaultSendCheck 是核对「收下它的进程已经不在」的消息的间隔：退出前写下的会话记录可能还在路上，隔这么久再下结论。
	defaultSendCheck = 5 * time.Second
	// resentWait 是核对撤回到一半的消息之前，等会话记录整文件重发完的上限：它挡着这个线程的投递，不能一直等。
	resentWait = 30 * time.Second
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
	text          string // 正文的一行摘要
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
	// resumed 为真表示它是控制面重启前排着的，写出之前还要再核对一次（resumeVerdict）。
	resumed bool
	// p 是在途的命令；重启后还没重新下发、或收下它的进程已经退出时，是最后一次的命令或 nil。
	p        *pendingCmd
	inFlight bool
	// cmdID 是最近一次写出时的命令 id。stopped 为真表示写出之后又写过停止；admitted 为真表示它自己的应答或 prompt_result 证明 Core
	// 已收进排队区或回合（见 voidedSend）；adrift 为真表示写过停止、它的应答或结局又丢了，要对照会话记录下结论。
	cmdID                     string
	stopped, admitted, adrift bool
	// replayed 为真表示它是控制面重启前写出过的首条消息，等着随首批命令重放（trackFirstLocked）：这里先不管它。
	replayed bool
	// restored 为真表示它是控制面重启前受理的，发送方还没有得到过答复（见 deliveredLocked）。
	restored bool
	// subagent 是 steer_subagent 的收件人，别的命令为空。
	subagent string
	// ask 是在途的查询，askWait 为真表示已经排了稍后再问（askSendLocked）：一条消息同时至多问一次。
	ask     *pendingCmd
	askWait bool
	// auto 是自动投递对应的发起方记录（AutoRefs），别的消息为空。
	auto AutoRefs
	// woken 为真表示已经为核对它叫醒过 agent，seen 是新进程说它在会话里、而会话记录还没同步到的次数（checkUnreadLocked）。
	woken bool
	seen  int
}

// AutoRefs 是一次自动投递对应的、发起方自己记着的几条记录。写给 agent 之前由发起方负责（控制面重启后它自己再投），写出之后由
// 这里跟到有结论，期间发起方不能再投（UnansweredAuto）：agent 收下、确认读到或还给了主人，都在同一个事务里替它销账；agent
// 拒收时作废，交还给它。
type AutoRefs struct {
	Source string   `json:"source"`
	IDs    []string `json:"ids"`
}

// orynAutoKey 是帧上存 AutoRefs 的字段：随正文落库，写给 agent 之前去掉（dispatchLocked）。
const orynAutoKey = "orynAuto"

// AutoSource 是一类发起方（AutoRefs.Source）记录的读写，都在 q 的事务里、持有线程锁时调用：只碰库。
type AutoSource struct {
	// Settle 把记录标为已交出，可能重复调用。
	Settle func(ctx context.Context, q *db.Queries, ids []string) error
	// Owed 报告这些记录是不是都还在、还等着投：交还给发起方之前核对，少了一条就没有人会再投它。
	Owed func(ctx context.Context, q *db.Queries, ids []string) (bool, error)
	// Unconfirmed 不为 nil 时，没有确认读到的不在输入框上方留副本，由它在发起方自己的记录上标明；返回真表示还要通知主人。
	Unconfirmed func(ctx context.Context, q *db.Queries, ids []string) (notify bool, err error)
}

// SetAutoSource 登记一类发起方；启动时调用。
func (s *Service) SetAutoSource(source string, a AutoSource) {
	if s.autoSources == nil {
		s.autoSources = map[string]AutoSource{}
	}
	s.autoSources[source] = a
}

// takeAutoRefs 从帧上取下 AutoRefs，返回去掉该字段的帧。
func takeAutoRefs(frame json.RawMessage) (AutoRefs, json.RawMessage) {
	if !bytes.Contains(frame, []byte(`"`+orynAutoKey+`"`)) {
		return AutoRefs{}, frame
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil || m[orynAutoKey] == nil {
		return AutoRefs{}, frame
	}
	var refs AutoRefs
	_ = json.Unmarshal(m[orynAutoKey], &refs)
	delete(m, orynAutoKey)
	out, _ := json.Marshal(m)
	return refs, out
}

// UnansweredAuto 返回 source（前缀）的记录里已写给这个线程的 agent、还没有结论的，以及主人停止前没写出的：发起方不能再投它们。
func (s *Service) UnansweredAuto(ctx context.Context, threadID, source string) (map[string]bool, error) {
	rows, err := s.st.Q.ListOpenThreadSends(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, m := range rows {
		if refs, _ := takeAutoRefs(m.Frame); refs.Source != "" && strings.HasPrefix(refs.Source, source) && !unsentAuto(m, refs) {
			for _, id := range refs.IDs {
				out[id] = true
			}
		}
	}
	return out, nil
}

// unsentAuto 报告这条自动投递还没写给 agent、主人也没有停止：重启后由发起方再投。
func unsentAuto(m db.ThreadSend, refs AutoRefs) bool {
	return refs.Source != "" && m.State == sendQueued && m.Resumes >= 0
}

// settleAutoTx 替发起方销账；agent 应答时已经销过的不再做。
func (s *Service) settleAutoTx(ctx context.Context, q *db.Queries, r *outSend) error {
	src, ok := s.autoSources[r.auto.Source]
	if !ok || r.state == sendAccepted {
		return nil
	}
	return src.Settle(ctx, q, r.auto.IDs)
}

// handBackLocked 把确定没有执行的自动投递交还给发起方：删掉这一行，它就会再投（UnansweredAuto）。发起方的记录已经不全的（回报
// 登记被下一次派发换掉、行被清理）没有人会再投，还给主人。调用方持有 t.mu。
func (s *Service) handBackLocked(t *thread, r *outSend, why returnReason) {
	ctx, owed := context.Background(), false
	if err := s.st.Tx(ctx, func(q *db.Queries) (err error) {
		if src, ok := s.autoSources[r.auto.Source]; ok {
			if owed, err = src.Owed(ctx, q, r.auto.IDs); err != nil || !owed {
				return err
			}
		}
		return q.DeleteThreadSend(ctx, db.DeleteThreadSendParams{ThreadID: t.id, Key: r.key})
	}); err != nil {
		slog.Warn("threads: 交还自动消息失败，稍后再试", "thread", t.id, "err", err)
		return
	}
	if !owed {
		s.giveBackLocked(t, r, why)
		return
	}
	untrackSendLocked(t, r)
	if r.p != nil && r.p.reply != nil {
		s.deliver(r.p, returnedResponse(r.cmdType, why))
	}
}

// ackAuto 告诉还在等应答的发起方这条已有结论，不用再投。调用方持有 t.mu 或 r 已不再跟踪。
func (s *Service) ackAuto(r *outSend) {
	if r.auto.Source != "" && r.p != nil && r.p.reply != nil {
		s.deliver(r.p, sendOK(r.cmdType))
	}
}

// ---- 受理 ----

// recordSendTx 记下一条新消息；没有键时什么也不做。
func (s *Service) recordSendTx(ctx context.Context, q *db.Queries, threadID string, m newSend, rev int64) error {
	if m.key == "" {
		return nil
	}
	now := s.now()
	if err := q.PruneThreadSends(ctx, db.PruneThreadSendsParams{ThreadID: threadID, Before: now - sendKeep.Milliseconds(), TelegramBefore: now - telegramKeep.Milliseconds()}); err != nil {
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
	p.send = &outSend{threadID: t.id, key: m.key, text: excerpt(frameText(m.frame)), cmdType: p.cmdType, state: sendQueued, origin: p.origin, tag: p.tag, p: p, inFlight: true, subagent: frameSubagent(m.frame)}
	p.send.auto, _ = takeAutoRefs(m.frame)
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

// markSendLocked 在消息写给 agent 之前记下写给了哪个进程；记不下来就不写出，否则重启后会当成从没写出过。id 是命令 id。
// 调用方持有 t.mu。
func (s *Service) markSendLocked(t *thread, id string, frame []byte, p *pendingCmd) error {
	if p != nil && p.send != nil {
		p.send.cmdID = id
	}
	if p == nil || p.send == nil || p.send.state != sendQueued {
		return nil // 同一个键再写一次的（resumeSendLocked）保留第一次的记录
	}
	r, ctx := p.send, context.Background()
	at, anchor, sha := s.now(), t.lastSeq, textSha(strings.TrimSpace(frameText(frame)))
	var gate resumeGate
	if r.resumed {
		gate = s.gateFor(ctx, t, r)
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if r.resumed { // 核对与记下写出在同一事务里：之后才归档、停机的，都发生在它写出之后
			why, err := s.resumeVerdict(ctx, q, t.id, r.key, gate, beforeWrite)
			if err != nil {
				return err
			}
			if why != "" {
				return errNotResumed{why}
			}
		}
		return q.MarkThreadSendWritten(ctx, db.MarkThreadSendWrittenParams{Proc: t.rxProc, WrittenAt: at, Anchor: anchor, Sha: sha, ThreadID: t.id, Key: r.key})
	})
	if err != nil {
		return err
	}
	r.state, r.proc, r.writtenAt, r.anchor, r.sha = sendWritten, t.rxProc, at, anchor, sha
	r.stopped, r.admitted, r.adrift = false, false, false
	return nil
}

// markStoppedLocked 在停止命令写给 agent 之前，记下写出了、还没在排队区或会话里认出来的消息：它们可能随停止作废，控制面这时重启
// 也要认得。记不下来不拦停止。调用方持有 t.mu。
func (s *Service) markStoppedLocked(t *thread) {
	for _, r := range t.sends {
		if r.stopped || r.queueID != "" || r.proc != t.rxProc || r.state != sendWritten && r.state != sendAccepted {
			continue
		}
		r.stopped = true
		if err := s.st.Q.MarkThreadSendStopped(context.Background(), db.MarkThreadSendStoppedParams{ThreadID: t.id, Key: r.key}); err != nil {
			slog.Warn("threads: 记录消息写出后又停止失败", "thread", t.id, "err", err)
		}
	}
}

// errNotResumed 表示重启前排着的消息在写出那一刻不该再送。
type errNotResumed struct{ why returnReason }

func (e errNotResumed) Error() string { return "not resumed: " + string(e.why) }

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
	ctx := context.Background()
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: state, ThreadID: t.id, Key: r.key}); err != nil || state != sendDone {
			return err
		}
		return s.settleAutoTx(ctx, q, r)
	}); err != nil {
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
	case local:
		// 本地处理完的斜杠命令不会出现在会话里：受理就是送达
		s.deliveredLocked(t, r)
	case r.cmdType == "steer_subagent" && r.state == sendWritten:
		// 进的是子 agent 自己的队列：另外记着，直到它结束或进程没了（judgeSteeredLocked）
		if err := s.st.Q.SetThreadSendState(context.Background(), db.SetThreadSendStateParams{State: sendAccepted, ThreadID: t.id, Key: r.key}); err != nil {
			slog.Warn("threads: 记录 agent 已收下插话失败", "thread", t.id, "err", err)
		}
		r.state = sendAccepted
		untrackSendLocked(t, r)
		t.steered = append(t.steered, r)
	case r.state == sendWritten:
		ctx := context.Background()
		if err := s.st.Tx(ctx, func(q *db.Queries) error {
			if err := q.SetThreadSendState(ctx, db.SetThreadSendStateParams{State: sendAccepted, ThreadID: t.id, Key: r.key}); err != nil {
				return err
			}
			return s.settleAutoTx(ctx, q, r)
		}); err != nil {
			slog.Warn("threads: 记录 agent 已收下消息失败", "thread", t.id, "err", err)
			return
		}
		r.state = sendAccepted
		r.admitted = !r.stopped
		if why := t.voidedSend(r); why != "" && (p.cmdType == "steer" || p.cmdType == "follow_up") {
			s.giveBackLocked(t, r, why)
		}
	}
}

// voidedSend 在 r 被中止作废时返回还给主人的原因，否则为空。Core 还在准备一条消息（例如转码图片）时遇到中止，就不再执行它，却照样答成功：steer 与 follow_up
// 没有别的信号，prompt 随后有一条 aborted 的 prompt_result。进了排队区的先有 queue_update，进了会话的先有 message_start，
// 所以写出它之后又写过中止、到这时两样都没见过的就是作废了。斜杠命令与模板展开后正文不同，对不上，别的消息与自动续跑也会开始回合、
// 留下对不上的输入，所以只看它自己的信号（outSend.admitted）：Core 收好才应答，应答之前没写过中止就没有作废；没有这类信号的按无法
// 确认处理。应答之后才丢掉的，Core 另用 set_editor_text 报原文（takeBackDroppedLocked）。调用方持有 t.mu。
func (t *thread) voidedSend(r *outSend) returnReason {
	switch {
	case !r.stopped || r.queueID != "" || r.proc != t.rxProc || !r.openIn(t):
		return ""
	case !strings.HasPrefix(r.text, "/"):
		return returnStopped
	case !r.admitted:
		return returnUnknown
	}
	return ""
}

// voidPromptLocked 处理 prompt_result：aborted 的可能是被中止作废了，作废的还给主人；别的结局说明它执行过。调用方持有 t.mu。
func (s *Service) voidPromptLocked(t *thread, line []byte) {
	if len(t.sends) == 0 {
		return
	}
	var f promptResultFrame
	if json.Unmarshal(line, &f) != nil || f.ID == "" {
		return
	}
	for _, r := range t.sends {
		if r.cmdID == f.ID {
			if f.Status != "aborted" {
				r.admitted = true
			} else if why := t.voidedSend(r); why != "" {
				s.giveBackLocked(t, r, why)
			}
			return
		}
	}
}

// leaveSendLocked 报告是否该把一条还没写出的消息原样留在库里、不下结论也不应答：控制面正在退出，写出前的步骤（读密钥、附件）是
// 因此才失败的，等着应答的页面也正在断开。新进程启动后照常续投。调用方持有 t.mu。
func (s *Service) leaveSendLocked(t *thread, r *outSend) bool {
	return r != nil && r.state == sendQueued && s.ctx.Err() != nil && r.openIn(t)
}

// refuseSendLocked 结清一条确定没有执行的消息：还有人等着应答（网页会把内容放回输入框），或服务端已还原了草稿时只记下结果，
// 否则把正文还给主人。调用方持有 t.mu。
func (s *Service) refuseSendLocked(t *thread, r *outSend, restored bool) {
	r.inFlight = false
	switch {
	case !r.openIn(t):
	case restored || t.keys.listening(r.key) || r.origin == originAuto && r.tag != "" && r.auto.Source == "":
		s.closeSendLocked(t, r, sendReturned)
	case r.auto.Source != "":
		s.handBackLocked(t, r, returnFailed)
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
			s.deliveredLocked(t, r)
			if !r.inFlight { // 应答丢了、还没再写一次：不会再有应答，由它答复等着的重发
				t.keys.finish(r.key, sendOK(r.cmdType), true)
			}
			return
		}
	}
}

// takeBackDroppedLocked 处理作废的另一种信号：Core 用 set_editor_text 把文字交还给开着的编辑器，图片与关着的页面都收不到。
// line 是这样一帧且对得上一条消息时还给主人并返回真，帧不再转发。
// 调用方持有 t.mu。
func (s *Service) takeBackDroppedLocked(t *thread, line []byte) bool {
	var f struct {
		Method, Text string
		Prepend      bool
	}
	if len(t.sends) == 0 || json.Unmarshal(line, &f) != nil || f.Method != "set_editor_text" || !f.Prepend {
		return false
	}
	sha := textSha(strings.TrimSpace(f.Text))
	for _, r := range t.sends {
		if (r.state == sendWritten || r.state == sendAccepted) && r.proc == t.rxProc && r.queueID == "" && r.sha == sha {
			s.giveBackLocked(t, r, returnStopped)
			return true
		}
	}
	return false
}

// settleSendsLocked 在会话静止时结清 agent 收下的消息：它的队列里没有东西了。调用方持有 t.mu，且没有还没应答的消息。
func (s *Service) settleSendsLocked(t *thread) {
	for _, r := range slices.Clone(t.sends) {
		if r.state != sendAccepted || r.proc != t.rxProc {
			continue
		}
		if t.voidedSend(r) != "" { // 停止之后一直没有它的结局：对照会话记录
			r.adrift = true
			continue
		}
		s.deliveredLocked(t, r)
	}
	t.steered = slices.DeleteFunc(t.steered, func(r *outSend) bool {
		over := r.proc == t.rxProc && !s.subagentRunning(t.id, r.subagent)
		if over { // 子 agent 结束了；没读到的列在它的页面上
			s.closeSendLocked(t, r, sendDone)
		}
		return over
	})
}

// judgeSteeredLocked 处理收下插话的进程已经不在时，子 agent 还没读到的那些：不重发（同名的可能是另一个），告诉主人到它的页面取回，
// 正文在 subagent_steers 里。调用方持有 t.mu。
func (s *Service) judgeSteeredLocked(ctx context.Context, t *thread) {
	var gone []*outSend
	for _, r := range t.steered {
		if t.steerGone(r) {
			gone = append(gone, r)
		}
	}
	if len(gone) == 0 || s.resendingLocked(t) {
		return
	}
	taken, err := s.matchSends(ctx, t.id, gone)
	if err != nil {
		slog.Warn("threads: 读取子 agent 会话以核对插话失败，稍后再试", "thread", t.id, "err", err)
		return
	}
	unread := map[string]int{}
	for _, r := range gone {
		if !taken[r] {
			// 主人已经撤回、放回输入框的不在列
			rows, err := s.st.Q.ListSubagentSteers(ctx, db.ListSubagentSteersParams{ThreadID: t.id, SubagentID: r.subagent})
			if err != nil || slices.ContainsFunc(rows, func(row db.SubagentSteer) bool { return textSha(strings.TrimSpace(row.Message)) == r.sha }) {
				unread[r.subagent]++
				s.noteOutcome(SendOutcome{ThreadID: t.id, Subagent: r.subagent})
			}
		}
		s.closeSendLocked(t, r, sendDone)
	}
	t.steered = slices.DeleteFunc(t.steered, func(r *outSend) bool { return slices.Contains(gone, r) })
	format := "发给子 agent %s 的 %d 条消息没有确认读到：收下它们的 agent 进程退出了。没有重发，可以在这个子 agent 的页面取回或丢弃。"
	if s.ownerLanguage(ctx) == apigen.En {
		format = "Subagent %s was not confirmed to have read %d message(s): the agent process that took them exited. They were not sent again; take them back or discard them on that subagent's page."
	}
	for id, n := range unread {
		s.warnOwner(t.id, fmt.Sprintf(format, id, n))
	}
}

func (t *thread) steerGone(r *outSend) bool { return t.rxProc == "" || r.proc != t.rxProc }

// frameSubagent 是 steer_subagent 帧的收件人，别的命令为空。
func frameSubagent(frame []byte) string {
	var h struct {
		Type       string `json:"type"`
		SubagentID string `json:"subagentId"`
	}
	if json.Unmarshal(frame, &h) != nil || h.Type != "steer_subagent" {
		return ""
	}
	return h.SubagentID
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
	var removed []string
	if c.Type == "queue_remove" {
		removed = append(removed, c.QueueID)
	}
	defer func() {
		// 排队区里少了一条，看不出是被 agent 读走还是被移走：正标注着它的页面要分清（web/src/state/queued-image.ts）
		if len(removed) > 0 {
			frame, _ := json.Marshal(map[string]any{"type": "queue_removed", "queueIds": removed})
			s.out().Frame(t.id, frame)
			s.settleRemovedLocked(t, removed)
		}
	}()
	for _, r := range slices.Clone(t.sends) {
		if r.state != sendAccepted || r.proc != t.rxProc {
			continue
		}
		switch c.Type {
		case "queue_clear", "abort_and_restore_queue":
			if r.queueID != "" {
				removed = append(removed, r.queueID)
			}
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

// settleRemovedLocked 结清移走的消息带过的图：它没有送给模型，之后打码不必再说它的下落；登记留着，正标注着它的图才认得出来源。
// 调用方持有 t.mu。
func (s *Service) settleRemovedLocked(t *thread, queueIDs []string) {
	ctx := context.Background()
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取写给 agent 的消息失败", "thread", t.id, "err", err)
		return
	}
	for _, m := range sent {
		if m.Agent == "" && m.Proc == t.rxProc && m.Taken == 0 && m.QueueID != "" && slices.Contains(queueIDs, m.QueueID) {
			if err := s.st.Q.SetSentImagesOutcome(ctx, db.SetSentImagesOutcomeParams{Key: m.Key, Outcome: recallSeen, Message: m.Message}); err != nil {
				slog.Warn("threads: 结清移走的消息失败", "thread", t.id, "err", err)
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

// takeOverSend 记下要撤回的消息，同一事务里结清它原来的记录：确认移走之前由撤回负责，主人不会看到两份。返回原来那条的键。
func (s *Service) takeOverSend(ctx context.Context, t *thread, e coreQueued, m db.InsertRecalledMessageParams) (string, error) {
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
	if from != nil {
		m.SendKey = from.key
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
	return m.SendKey, err
}

// reviveSendLocked 把确认已从 agent 排队区移走的消息（去掉了不可发送的图）转回原来那条记录，此后与别的消息一样送达、续投或还给主人。
// rec 是撤回记录的键；key 为空（没有原来的记录）时用它。调用方持有 t.mu。
func (s *Service) reviveSendLocked(ctx context.Context, t *thread, rec, key string, frame []byte, p *pendingCmd) (*outSend, error) {
	if key == "" {
		key = rec
	}
	r := &outSend{threadID: t.id, key: key, text: excerpt(frameText(frame)), cmdType: "prompt", state: sendQueued, origin: p.origin}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.ReviveThreadSend(ctx, db.ReviveThreadSendParams{ThreadID: t.id, Key: key, Frame: frame, Origin: int64(p.origin), Source: int64(p.source), CreatedAt: s.now()}); err != nil {
			return err
		}
		row, err := q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: key})
		if err != nil {
			return err
		}
		r.origin, r.tag = cmdOrigin(row.Origin), row.Tag
		if err := q.DeleteSentImages(ctx, sentImagesKey(r)); err != nil { // 移走的那份带着原图；去图的写出时重新登记
			return err
		}
		return q.DeleteRecalledMessage(ctx, rec)
	})
	if err != nil {
		return nil, err
	}
	t.sends = append(t.sends, r)
	return r, nil
}

// readBeforeRecall 报告撤回途中 agent 进程没了的那条是不是其实已经读到了（会话里有它）。
func (s *Service) readBeforeRecall(ctx context.Context, m db.RecalledMessage) (bool, error) {
	rows, err := s.st.Q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: m.ThreadID, Key: m.SendKey, Rev: -1})
	if err != nil || len(rows) == 0 {
		return false, err
	}
	r := &outSend{anchor: rows[0].Anchor, sha: rows[0].Sha}
	taken, err := s.matchSends(ctx, m.ThreadID, []*outSend{r})
	return taken[r], err
}

// ---- 续投 ----

// loadSendsLocked 在线程加载时放回没有结果的消息：没写出过的排队，写出过的等 agent 流接上再判断。调用方持有 t.mu。
//
// 没写出过的只有主人还在等的才续投（resumeVerdict，叫醒前与写出前各核对一次）；orb 没在跑的先不排队，等 ResumeSends 轮到这个线程、主人又发了消息或 agent
// 自己就绪（startWaitingSendsLocked）：附件投递一开始就计时，不能让它空等前面的线程。
func (s *Service) loadSendsLocked(ctx context.Context, t *thread) {
	rows, err := s.st.Q.ListOpenThreadSends(ctx, t.id)
	if err != nil {
		slog.Error("threads: 读取没送达的消息失败", "thread", t.id, "err", err)
		return
	}
	for _, m := range rows {
		refs, _ := takeAutoRefs(m.Frame)
		if unsentAuto(m, refs) {
			if err := s.st.Q.DeleteThreadSend(ctx, db.DeleteThreadSendParams{ThreadID: t.id, Key: m.Key}); err != nil {
				slog.Warn("threads: 作废没写出的自动消息失败", "thread", t.id, "err", err)
			}
			continue
		}
		typ, _, _ := frameHeader(m.Frame)
		r := &outSend{threadID: t.id, key: m.Key, text: excerpt(frameText(m.Frame)), cmdType: typ, state: m.State, proc: m.Proc, writtenAt: m.WrittenAt, anchor: m.Anchor,
			sha: m.Sha, origin: cmdOrigin(m.Origin), tag: m.Tag, stopped: m.Stopped != 0, adrift: m.Stopped != 0,
			replayed: m.Key == firstSendKey && t.first != nil && t.first.written, restored: m.State != sendAccepted, subagent: frameSubagent(m.Frame), auto: refs}
		if r.subagent != "" && m.State == sendAccepted {
			t.steered = append(t.steered, r)
			t.keys.restore(m.Key, sendOK(typ))
			continue
		}
		t.sends = append(t.sends, r)
		if m.State == sendAccepted {
			t.keys.restore(m.Key, sendOK(typ))
		} else {
			t.keys.restore(m.Key, nil)
		}
		switch {
		case m.State != sendQueued:
		case s.recheckResumeLocked(ctx, t, r, beforeWake):
		case t.waitingSends || t.orbID != "" && s.orbState(t.orbID) != orbStateReady:
			t.waitingSends = true
		default:
			s.resumeSendLocked(ctx, t, r, false)
		}
	}
	s.watchSendsLocked(t)
}

const (
	// resumeAge 之前受理、控制面重启后还没写给 agent 的消息不自动执行：主人可能早已不需要它。与定时任务错过后补投的时限相同。
	resumeAge = time.Hour
	// maxResumes 是为同一条消息叫醒 orb 的次数上限（每次控制面重启至多一次）。
	maxResumes = 3
	// resumeParallel 是启动时同时叫醒的线程数：一个线程的 agent 就绪（或没能启动）后才轮到下一个。
	resumeParallel = 3
)

// resumeStage 是核对续投条件的时机：轮到这个线程、要叫醒 orb 之前，或 orb 已就绪、正要写给 agent。
type resumeStage int

const (
	beforeWake  resumeStage = iota
	whileWaking             // 在唤醒 orb 的事务里：条件同 beforeWake，这次唤醒的事件已经在库里
	beforeWrite
)

// resumeGate 是核对时要问别的服务的两件事；它们自己查库，在写事务之外先问好。
type resumeGate struct{ allowed, box bool }

func (s *Service) gateFor(ctx context.Context, t *thread, r *outSend) resumeGate {
	return resumeGate{allowed: s.mayResume(ctx, r), box: t.orbID != "" && s.orbState(t.orbID) != orbStateReady && s.orbs.BoxStopped(ctx, t.orbID)}
}

// resumeVerdict 按库里此刻的状态返回一条重启前没写出过的消息不续投的原因：空串 = 照常续投，returnNone = 已经有了结果（撤回、线程已删除）。
func (s *Service) resumeVerdict(ctx context.Context, q *db.Queries, threadID, key string, g resumeGate, stage resumeStage) (returnReason, error) {
	m, err := q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: threadID, Key: key})
	if errors.Is(err, sql.ErrNoRows) || err == nil && m.State != sendQueued {
		return returnNone, nil
	}
	if err != nil {
		return "", err
	}
	row, err := q.GetThread(ctx, threadID)
	if err != nil {
		return "", err
	}
	var orb db.Orb
	// 机器不见了、还没有结论：消息一直等着，不因为等得久而退回（见 orbs.Missing）
	missing := false
	if row.Kind == KindWork && row.OrbID != nil {
		if orb, err = q.GetOrb(ctx, *row.OrbID); err != nil {
			return "", err
		}
		missing = orb.LostAt != nil || orb.State == "waking"
	}
	switch {
	case row.ArchivedAt != nil:
		return returnArchived, nil
	case !g.allowed:
		return returnForbidden, nil
	case m.Resumes < 0:
		return returnStopped, nil
	case strings.HasPrefix(key, keylessPrefix):
		return returnUnsure, nil
	}
	if why := lostTarget(m.Frame); why != "" {
		return why, nil
	}
	switch {
	case !missing && stage == beforeWake && s.now()-m.CreatedAt > resumeAge.Milliseconds():
		return returnExpired, nil
	case !missing && stage == beforeWake && m.Resumes >= maxResumes:
		return returnFailed, nil
	case row.Kind != KindWork:
		return "", nil // 协调宿主不归主人停，没有时重建
	case row.OrbID == nil:
		return returnNoOrb, nil
	case orb.State == orbStateDeleted || orb.State == "deleting":
		return returnNoOrb, nil
	case orb.State == orbStateFailed && !missing && stage == beforeWake:
		return returnFailed, nil
	case g.box:
		return returnStopped, nil
	}
	paused, err := q.OrbPausedByOwnerSince(ctx, db.OrbPausedByOwnerSinceParams{OrbID: orb.ID, Since: m.CreatedAt})
	if err != nil {
		return "", err
	}
	if paused {
		return returnStopped, nil
	}
	return "", nil
}

// recheckResumeLocked 重新核对一条还没写出的消息，不该再续投的撤出队列、还给主人（已有结果的只撤出），返回真。查不出来时当作不能续投：
// 留在库里，下次重启再判断。调用方持有 t.mu。
func (s *Service) recheckResumeLocked(ctx context.Context, t *thread, r *outSend, stage resumeStage) bool {
	why, err := s.resumeVerdict(ctx, s.st.Q, t.id, r.key, s.gateFor(ctx, t, r), stage)
	if err != nil {
		slog.Error("threads: 核对要续投的消息失败，这次不送", "thread", t.id, "err", err)
		s.withdrawLocked(t, r)
		untrackSendLocked(t, r)
		return true
	}
	if why == "" {
		return false
	}
	s.withdrawLocked(t, r)
	s.endResumeLocked(t, r, why)
	return true
}

// endResumeLocked 结束一条不再续投的消息。调用方持有 t.mu。
func (s *Service) endResumeLocked(t *thread, r *outSend, why returnReason) {
	if why == returnNone {
		untrackSendLocked(t, r)
		return
	}
	s.giveBackLocked(t, r, why)
}

// recheckResumedLocked 对全部还没写出的续投消息重新核对一遍（orb 被停下等）。调用方持有 t.mu。
func (s *Service) recheckResumedLocked(ctx context.Context, t *thread) {
	for _, r := range slices.Clone(t.sends) {
		if r.resumed && r.state == sendQueued {
			s.recheckResumeLocked(ctx, t, r, beforeWrite)
		}
	}
}

// withdrawLocked 把一条消息的命令撤出控制面的队列；附件还在投递的，投递完时丢弃（runDelivery）。调用方持有 t.mu。
func (s *Service) withdrawLocked(t *thread, r *outSend) {
	if r.p != nil {
		t.withdrawCmdLocked(r.p)
	}
}

func (t *thread) withdrawCmdLocked(p *pendingCmd) {
	for id, q := range t.pending {
		if q == p {
			delete(t.pending, id)
			p.id = id
		}
	}
	t.queue = slices.DeleteFunc(t.queue, func(f []byte) bool {
		_, id, ok := frameHeader(f)
		return ok && id == p.id
	})
	for _, sl := range t.msgOrder {
		if sl.p == p {
			sl.frame = nil
		}
	}
}

// startWaitingSendsLocked 开始续投加载时先等着的消息，逐条按此刻的状态重新核对。调用方持有 t.mu。
func (s *Service) startWaitingSendsLocked(ctx context.Context, t *thread) {
	if !t.waitingSends {
		return
	}
	t.waitingSends = false
	for _, r := range slices.Clone(t.sends) {
		if r.state == sendQueued && r.p == nil && !s.recheckResumeLocked(ctx, t, r, beforeWake) {
			s.resumeSendLocked(ctx, t, r, false)
		}
	}
}

// returnResumedLocked 在主人停止线程时把重启前排着、还没写出的消息直接还给主人。调用方持有 t.mu。
func (s *Service) returnResumedLocked(t *thread) {
	for _, r := range slices.Clone(t.sends) {
		if r.state == sendQueued && (r.resumed || r.p == nil) {
			s.withdrawLocked(t, r)
			s.giveBackLocked(t, r, returnStopped)
		}
	}
	t.waitingSends = false
}

// stopQueuedLocked 在主人停止线程时标记还没写给 agent 的消息：这个进程里它们与停止命令按顺序送出（先送到、随即被停下），停止命令不
// 落库，所以控制面若在那之前重启，它们不再送。调用方持有 t.mu。
func (s *Service) stopQueuedLocked(ctx context.Context, t *thread) {
	if !slices.ContainsFunc(t.sends, func(r *outSend) bool { return r.state == sendQueued }) {
		return
	}
	if err := s.st.Q.StopQueuedThreadSends(ctx, t.id); err != nil {
		slog.Warn("threads: 记录停止前排着的消息失败", "thread", t.id, "err", err)
	}
}

// stopCommands 是主人停止线程、不要排着的消息再执行的命令。
var stopCommands = map[string]bool{"abort": true, "queue_clear": true, "abort_and_restore_queue": true}

// ResumeSends 在控制面启动、协调服务就位之后加载有未送达消息的线程，需要时唤醒它们的 orb；同时进行的不超过 resumeParallel 个。
func (s *Service) ResumeSends() {
	s.go_(func(ctx context.Context) {
		s.noteOwed(ctx)
		threads, err := s.st.Q.ListThreadsWithOpenSends(ctx)
		if err != nil {
			slog.Error("threads: 读取有未送达消息的线程失败", "err", err)
			return
		}
		slots := make(chan struct{}, resumeParallel)
		for _, id := range threads {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			s.go_(func(ctx context.Context) {
				defer func() { <-slots }()
				s.resumeThread(ctx, id)
			})
		}
	})
}

func (s *Service) resumeThread(ctx context.Context, id string) {
	t, err := s.get(ctx, id)
	if err == nil && t.kind != KindWork {
		err = s.ensureCoordOrb(ctx, t)
	}
	if err != nil {
		slog.Warn("threads: 加载有未送达消息的线程失败", "thread", id, "err", err)
		return
	}
	// 正在因空闲冻结 / 停机：停稳了再叫醒
	for {
		t.mu.Lock()
		orbID := t.orbID
		t.mu.Unlock()
		if st := s.orbState(orbID); st != "freezing" && st != "stopping" {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.mu.Lock()
	s.startWaitingSendsLocked(ctx, t)
	orbID, st := t.orbID, s.orbState(t.orbID)
	// 主人打开过线程的，orb 已经在启动或 agent 已经就绪：不重复叫醒
	wake := orbID != "" && (t.queueNeedsWake() || len(t.msgOrder) > 0) && !t.starting && (orbGoingDown(st) || st == orbStateReady && !t.agentReady())
	keys := map[string]resumeGate{}
	for _, r := range t.sends {
		if r.resumed && r.state == sendQueued {
			keys[r.key] = s.gateFor(ctx, t, r)
		}
	}
	s.recompute(ctx, t)
	t.mu.Unlock()
	if !wake {
		return
	}
	if st == orbStateReady {
		s.startAgent(ctx, id)
	} else {
		s.abortReclaim(ctx, orbID)
		err := s.orbs.WakeIf(ctx, orbID, func(q *db.Queries) error {
			for key, g := range keys {
				if why, err := s.resumeVerdict(ctx, q, id, key, g, beforeWake); err != nil || why == "" {
					if err == nil {
						err = q.CountThreadSendResume(ctx, id)
					}
					return err
				}
			}
			return errNotResumed{returnStopped}
		})
		if none := (errNotResumed{}); errors.As(err, &none) { // 刚刚才被停下、归档或撤回
			t.mu.Lock()
			s.recheckResumedLocked(ctx, t)
			s.recompute(ctx, t)
			t.mu.Unlock()
			return
		}
		if err != nil {
			slog.Warn("threads: 为没送达的消息唤醒 orb 失败", "thread", id, "orb", orbID, "err", err)
			return
		}
	}
	if err := s.waitAgentReady(ctx, t, s.cfg.ProvisionTimeout); err != nil && ctx.Err() == nil {
		slog.Warn("threads: 为没送达的消息叫醒 agent 没有成功", "thread", id, "err", err)
	}
}

func (s *Service) mayResume(ctx context.Context, r *outSend) bool {
	return s.coord == nil || r.origin != originAuto || r.tag == "" || s.coord.MayResume(ctx, r.threadID, r.tag)
}

// resumeSendLocked 重新下发一条消息：没写出过的照原来的顺序；写给了眼下这个进程、应答丢了的用同一个键再写一次。
// Core 可能已经忘了这个键的不再写，按无法确认处理。hold 为真时只排到队首、等下一个进程：agent 状态可能还没变成 exited，
// 直接写会再次落到已退出的进程上。调用方持有 t.mu。
func (s *Service) resumeSendLocked(ctx context.Context, t *thread, r *outSend, hold bool) {
	if r.state == sendWritten && r.stopped {
		// 停止可能已把它作废：Core 按键去重只会再答一次成功，没收到过的又会在停止之后执行。不再写
		r.adrift = true
		return
	}
	if r.state == sendWritten {
		if lostTargets[r.cmdType] != "" || r.restored && strings.HasPrefix(r.key, keylessPrefix) {
			s.askSendLocked(t, r)
			return
		}
		if s.keyForgotten(ctx, t, r) {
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
	// 本来就是 prompt、没写忙时怎么办的，在前面几条开始的回合里排队：Core 忙时会拒收这样的 prompt
	typ, behavior := r.cmdType, map[string]string{"steer": "steer", "abort_and_prompt": "followUp", "follow_up": "followUp", "prompt": "followUp"}[r.cmdType]
	var set struct{ StreamingBehavior string }
	if typ == "prompt" {
		_ = json.Unmarshal(frame, &set)
	}
	if behavior != "" && set.StreamingBehavior == "" {
		typ = "prompt"
		frame = mustSetKeys(frame, map[string]any{"type": typ, "streamingBehavior": behavior})
	}
	p := &pendingCmd{cmdType: typ, origin: r.origin, source: inputSource(row.Source), tag: r.tag, unattended: true, send: r}
	p.reply = func(resp json.RawMessage) {
		if t.keys.listening(r.key) {
			r.restored = false
		}
		t.keys.finish(r.key, resp, true)
	}
	if r.p == nil && r.state == sendQueued {
		r.resumed = true
	}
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

// keyForgotten 报告 Core 可能已经不记得 r 的键了：它不认得这个键，不说明没收到过。
func (s *Service) keyForgotten(ctx context.Context, t *thread, r *outSend) bool {
	newer, err := s.st.Q.CountThreadSendsWrittenAfter(ctx, db.CountThreadSendsWrittenAfterParams{ThreadID: t.id, Proc: r.proc, WrittenAt: r.writtenAt})
	return err != nil || newer > resendNewer || s.now()-r.writtenAt > resendWithin.Milliseconds()
}

// askSendLocked 问眼下这个进程收没收到过 r，不再写它：用它的键发一条只读查询。Core 按键去重，收到过就重放当时的应答；没收到过才执行
// 查询，键从此被占住，迟到的原命令也不会再执行，可以放心还给主人。没问成时稍后再问。调用方持有 t.mu。
func (s *Service) askSendLocked(t *thread, r *outSend) {
	if r.stopped { // 停止之后不再问，对照会话记录
		r.adrift = true
		s.watchSendsLocked(t)
		return
	}
	for _, p := range t.pending {
		if p == r.ask {
			return // 应答还会来
		}
	}
	const query = "get_queue"
	frame, _ := json.Marshal(map[string]string{"type": query, orynKeyField: r.key})
	proc := r.proc
	p := &pendingCmd{cmdType: query}
	later := func(t *thread) {
		if r.ask == p {
			r.ask = nil
			s.askLaterLocked(t, r)
		}
	}
	p.onSendFailure = func(t *thread, _ string) { later(t) }
	p.onDrop = later
	p.after = func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if env.Command == query && !env.OK() {
			later(t)
			return
		}
		r.ask = nil
		if !r.openIn(t) || r.state != sendWritten || r.proc != proc || t.rxProc != proc {
			return // 等的时候在会话里出现了，或进程没了（judgeSendsLocked）
		}
		if env.Command != query {
			var d struct{ AgentInvoked *bool }
			_ = json.Unmarshal(data, &d)
			s.answerSendLocked(t, &pendingCmd{cmdType: r.cmdType, send: r}, env.OK(), d.AgentInvoked != nil && !*d.AgentInvoked)
			t.keys.finish(r.key, env.Raw, true)
			return
		}
		why := returnUnsure
		if lost := lostTargets[r.cmdType]; lost != "" {
			why = lost
		}
		if s.keyForgotten(context.Background(), t, r) {
			if bindSendsLocked(t, data); r.queueID != "" { // 还排着
				s.answerSendLocked(t, &pendingCmd{cmdType: r.cmdType, send: r}, true, false)
				t.keys.finish(r.key, sendOK(r.cmdType), true)
				return
			}
			why = returnUnknown
		}
		if r.stopped {
			why = returnStopped
		}
		s.giveBackLocked(t, r, why)
	}
	r.ask = p
	if err := s.enqueueLocked(t, frame, p); err != nil {
		later(t)
	}
}

// askLaterLocked 过一会儿再问；其间接上新流的已经重新问过，进程没了的改为对照会话。调用方持有 t.mu。
func (s *Service) askLaterLocked(t *thread, r *outSend) {
	if r.askWait {
		return
	}
	r.askWait = s.go_(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.sendCheck):
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		r.askWait = false
		if r.openIn(t) && r.state == sendWritten && r.proc == t.rxProc && t.agentReady() {
			s.askSendLocked(t, r)
		}
	})
}

// reaskSends 在流没断而声明丢了帧时，把写出去的查询重问一遍：应答可能就在丢掉的帧里。
func (s *Service) reaskSends(t *thread) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, p := range t.pending {
		if i := slices.IndexFunc(t.sends, func(r *outSend) bool { return r.ask == p }); i >= 0 && p.sent {
			delete(t.pending, id)
			defer s.askSendLocked(t, t.sends[i])
		}
	}
}

// enqueueMsgLocked 按受理顺序排入一条消息：前面有仍在投递附件的消息时排在它后面；hold 见 resumeSendLocked。调用方持有 t.mu。
func (s *Service) enqueueMsgLocked(t *thread, frame []byte, p *pendingCmd, hold bool) error {
	p.id = s.newCmdID()
	line, err := omprpc.SetID(slices.Clone(frame), p.id)
	if err != nil {
		return err
	}
	if hold && (len(t.msgOrder) == 0 || !t.msgOrder[0].front) {
		t.requeueFrontLocked(p.id, line, p)
		return nil
	}
	if messageCommands[p.cmdType] && len(t.msgOrder) > 0 {
		sl, err := s.reserveMsgLocked(t, p, hold)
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
	if row, err := s.st.Q.GetOpenThreadSend(context.Background(), db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key}); err == nil {
		if why := lostTarget(row.Frame); why != "" {
			s.giveBackLocked(t, r, why)
			return true
		}
	}
	s.resumeSendLocked(context.Background(), t, r, true)
	return true
}

// rewriteSendsLocked 在 agent 就绪时，把写给了眼下这个进程、应答丢了的消息用同一个键再写一次。调用方持有 t.mu 且 agent 就绪。
func (s *Service) rewriteSendsLocked(ctx context.Context, t *thread) {
	for _, r := range slices.Clone(t.sends) {
		if r.state == sendWritten && r.proc == t.rxProc && !r.inFlight && !r.replayed {
			s.resumeSendLocked(ctx, t, r, false)
			if s.rewrote != nil {
				s.rewrote(r.key)
			}
		}
	}
}

// ---- 收下它的进程已经不在 ----

// orphanSend 报告 r 写给了一个不是眼下这个的进程，或写出后又停止、等不到结局了。调用方持有 t.mu。
func (t *thread) orphanSend(r *outSend) bool {
	return !r.replayed && (r.state == sendWritten || r.state == sendAccepted) && (t.rxProc == "" || r.proc != t.rxProc || r.adrift && r.queueID == "")
}

// watchSendsLocked 在有这样的消息时，隔一会儿核对一次会话记录，直到都有结论。调用方持有 t.mu。
func (s *Service) watchSendsLocked(t *thread) {
	if t.watchingSends || !slices.ContainsFunc(t.sends, t.orphanSend) && !slices.ContainsFunc(t.steered, t.steerGone) {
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
				s.judgeSteeredLocked(ctx, t)
			}
			t.watchingSends = slices.ContainsFunc(t.sends, t.orphanSend) || slices.ContainsFunc(t.steered, t.steerGone)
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

// resendingLocked 报告主会话正在整文件重发（entries.go）：库里的条目还不全，找不到一条消息不说明它没送达。orb 不在了就不会再发完，
// 不等。调用方持有 t.mu。
func (s *Service) resendingLocked(t *thread) bool {
	for file := range t.resetting {
		if isMainFile(file) {
			return s.orbState(t.orbID) == orbStateReady
		}
	}
	return false
}

// awaitResent 等主会话的整文件重发完成，最多 resentWait。
func (s *Service) awaitResent(ctx context.Context, t *thread) {
	deadline := time.Now().Add(resentWait)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		t.mu.Lock()
		busy := s.resendingLocked(t)
		t.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// judgeSendsLocked 给等不到应答与结局的消息（orphanSend）下结论：会话里有它就是送达了，否则无法确认。调用方持有 t.mu。
func (s *Service) judgeSendsLocked(ctx context.Context, t *thread) {
	var rows []*outSend
	for _, r := range t.sends {
		if t.orphanSend(r) {
			rows = append(rows, r)
		}
	}
	if s.resendingLocked(t) {
		return // 下一次核对再说
	}
	taken, err := s.matchSends(ctx, t.id, rows)
	for _, r := range rows {
		if err == nil && taken[r] && r.auto.Source != "" {
			taken[r], err = s.surelyRead(ctx, r)
		}
	}
	if err != nil {
		slog.Warn("threads: 读取会话记录以核对消息失败，稍后再试", "thread", t.id, "err", err)
		return
	}
	for _, r := range rows {
		if !taken[r] {
			if r.auto.Source == "" || r.state != sendWritten || r.stopped || !s.checkUnreadLocked(ctx, t, r) {
				s.giveBackLocked(t, r, returnUnknown)
			}
			continue
		}
		s.deliveredLocked(t, r)
		if err := s.st.Q.MarkSentImagesTaken(ctx, sentImagesKey(r)); err != nil {
			slog.Warn("threads: 记录消息已被读到失败", "thread", t.id, "err", err)
		}
		t.keys.finish(r.key, sendOK(r.cmdType), true)
	}
	s.judgeSentLocked(ctx, t, false)
}

// maxSeen 是等会话记录同步的核对次数上限：会话里更早就有同文的消息时，等不到新的一条。
const maxSeen = 6

// checkUnreadLocked 核对一条没有应答过、会话记录里也没有的自动投递：会话文件还是写出时那个，新进程列出的主人消息里也没有它，就是
// 没有读到，交还给发起方再投（它看不到这一行就会投，见 UnansweredAuto）；有相近的、对不上会话文件的按没有确认处理。返回 false 表示没法核对。
// 调用方持有 t.mu。
func (s *Service) checkUnreadLocked(ctx context.Context, t *thread, r *outSend) bool {
	for _, p := range t.pending {
		if p == r.ask {
			return true
		}
	}
	if !t.agentReady() || t.rxProc == "" {
		if t.failed || t.live.restartExhausted || t.orbID == "" || orbGoingDown(s.orbState(t.orbID)) && !orbSuspended(s.orbState(t.orbID)) {
			return false
		}
		if !r.woken {
			r.woken = true
			s.wake(t.id, t.orbID)
		}
		return true
	}
	file, err := s.st.Q.MainFileAt(ctx, db.MainFileAtParams{ThreadID: t.id, Seq: r.anchor})
	if err != nil {
		return false
	}
	ask := func(cmd string, then func(t *thread, data json.RawMessage)) {
		p := &pendingCmd{cmdType: cmd}
		p.after = func(t *thread, env omprpc.Envelope, data json.RawMessage) {
			if r.ask = nil; env.OK() && r.openIn(t) {
				then(t, data) // 没问成的下一次核对再问
			}
		}
		r.ask = p
		frame, _ := json.Marshal(map[string]string{"type": cmd})
		if err := s.enqueueLocked(t, frame, p); err != nil {
			r.ask = nil
		}
	}
	ask("get_state", func(t *thread, data json.RawMessage) {
		var st struct{ SessionFile string }
		if _ = json.Unmarshal(data, &st); path.Base(st.SessionFile) != file {
			s.giveBackLocked(t, r, returnUnknown)
			return
		}
		ask("get_branch_messages", func(t *thread, data json.RawMessage) {
			var list struct {
				Messages []struct{ Text string }
			}
			row, err := s.st.Q.GetOpenThreadSend(context.Background(), db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key})
			if err != nil {
				return
			}
			text, read, close := strings.Join(strings.Fields(frameText(row.Frame)), " "), false, json.Unmarshal(data, &list) != nil || list.Messages == nil
			for _, m := range list.Messages {
				read = read || textSha(strings.TrimSpace(m.Text)) == r.sha
				close = close || strings.Join(strings.Fields(m.Text), " ") == text || slices.ContainsFunc(r.auto.IDs, func(id string) bool { return mentions(m.Text, id) })
			}
			if r.seen++; read && r.seen < maxSeen {
				return // 读到了：等会话记录同步过来，由 judgeSendsLocked 结清
			}
			if read || close {
				s.giveBackLocked(t, r, returnUnknown)
				return
			}
			s.handBackLocked(t, r, returnUnknown)
		})
	})
	return true
}

// mentions 报告 text 里有没有完整的编号 id。
func mentions(text, id string) bool {
	for {
		_, rest, ok := strings.Cut(text, id)
		if !ok || rest == "" || !unicode.IsLetter(rune(rest[0])) && !unicode.IsDigit(rune(rest[0])) {
			return ok
		}
		text = rest
	}
}

// surelyRead 报告会话里有没有足够多与 r 同文的主人消息，够所有写出过的同文消息（不论谁发的）各占一条。少了就分不清是哪几条，
// 自动投递按没有确认处理。
func (s *Service) surelyRead(ctx context.Context, r *outSend) (bool, error) {
	n, err := s.st.Q.CountSameTextSends(ctx, db.CountSameTextSendsParams{ThreadID: r.threadID, Sha: r.sha})
	if err != nil || n.Total <= 1 {
		return err == nil, err
	}
	same := make([]*outSend, n.Total)
	for i := range same {
		same[i] = &outSend{sha: r.sha, anchor: n.Anchor}
	}
	taken, err := s.matchSends(ctx, r.threadID, same)
	return len(taken) == len(same), err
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
			if e.Type != "message" || e.Stale {
				continue
			}
			sub := strings.Contains(e.File, "/")
			shas := userTextShas(e.Payload)
			for _, r := range rows {
				if sub != (r.subagent != "") || sub && path.Base(e.File) != r.subagent+".jsonl" {
					continue
				}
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
	returnNone      returnReason = "none"      // 已经有了结果，没有什么要还
	returnUnknown   returnReason = "unknown"   // 无法确认有没有送达
	returnFailed    returnReason = "failed"    // 没有送达
	returnArchived  returnReason = "archived"  // 线程已归档，没有发送
	returnForbidden returnReason = "forbidden" // 发起方已不能联系这个线程，没有发送
	returnStopped   returnReason = "stopped"   // 送出之前主人停止了线程或它的机器
	returnExpired   returnReason = "expired"   // 放了太久，或是升级前留下的
	returnNoOrb     returnReason = "noorb"     // 线程的机器已经删除
	returnUnsure    returnReason = "unsure"    // 重启前没有向发送方确认过：它多半已经报错，可能会重发
	returnAborting  returnReason = "aborting"  // 要先停下的那个回合可能已经换了
	returnSubagent  returnReason = "subagent"  // 收件的子 agent 可能已经结束或换了一个
)

// lostTargets 是只对当时那个对象有意义的命令，与没送到时不再送的原因：abort_and_prompt 要停的回合、steer_subagent 要给的子 agent
// 都可能已经换了。
var lostTargets = map[string]returnReason{"abort_and_prompt": returnAborting, "steer_subagent": returnSubagent}

func lostTarget(frame []byte) returnReason {
	typ, _, _ := frameHeader(frame)
	return lostTargets[typ]
}

var returnError = map[returnReason]string{
	returnUnknown:   "the agent stopped before confirming this message; it may or may not have been read and was not sent again",
	returnFailed:    "this message was not delivered",
	returnArchived:  "this message was not delivered: the thread is archived",
	returnForbidden: "this message was not delivered: its sender can no longer reach this thread",
	returnStopped:   "this message was not delivered: the thread or its machine was stopped first",
	returnExpired:   "this message was not delivered: Oryn was down and it had waited too long to run on its own",
	returnNoOrb:     "this message was not delivered: the thread's machine was deleted",
	returnUnsure:    "this message was not delivered: Oryn restarted before confirming it",
	returnAborting:  "this message was not delivered and nothing was stopped: Oryn or the agent restarted first",
	returnSubagent:  "this message was not delivered to the subagent: Oryn or the agent restarted first",
}

const unsentTail, unsentTailEn = "文字和可以发送的附件在输入框上方，可以取回、复制或丢弃。", " Its text and the attachments that may be sent are above the message box."

var unsentNotes = map[returnReason][2]string{
	returnUnknown: {"有一条消息无法确认有没有送达：agent 可能已经收到，但会话里没有它。没有自动重发，免得执行两次。" + unsentTail,
		"One message may or may not have been read: the agent may have received it, but it is not in the conversation. It was not sent again, so it cannot run twice." + unsentTailEn},
	returnFailed: {"有一条消息没有送达。" + unsentTail, "One message was not delivered." + unsentTailEn},
	returnArchived: {"这个线程已归档，有一条排队的消息没有发送。" + unsentTail,
		"This thread is archived, so one queued message was not sent." + unsentTailEn},
	returnForbidden: {"有一条排队的消息没有发送：发起方已不能联系这个线程。" + unsentTail,
		"One queued message was not sent: its sender can no longer reach this thread." + unsentTailEn},
	returnStopped: {"有一条排队的消息没有发送：它送出之前，这个线程或它的机器被停下了。" + unsentTail,
		"One queued message was not sent: this thread or its machine was stopped first." + unsentTailEn},
	returnExpired: {"有一条排队的消息没有发送：Oryn 重启前它已经等了太久，没有自动执行。" + unsentTail,
		"One queued message was not sent: it had waited too long by the time Oryn restarted, so it did not run on its own." + unsentTailEn},
	returnNoOrb: {"有一条排队的消息没有发送：这个线程的机器已经删除。" + unsentTail,
		"One queued message was not sent: this thread's machine was deleted." + unsentTailEn},
	returnUnsure: {"有一条消息在 Oryn 重启前没有确认送达，没有自动发送。" + unsentTail,
		"One message was not confirmed as delivered before Oryn restarted, so it was not sent." + unsentTailEn},
	returnAborting: {"有一条消息原来要停止当时的回合并接着发，重启后没有执行：没有停止任何回合，也没有发送。" + unsentTail,
		"One message was meant to stop the turn running at the time and then be sent. After the restart neither happened: nothing was stopped and it was not sent." + unsentTailEn},
	returnSubagent: {"有一条给子 agent 的消息没有送达，没有自动发送。" + unsentTail,
		"One message to a subagent was not delivered and was not sent again." + unsentTailEn},
}

// giveBackLocked 结束一条不会再发的消息：带标签的自动投递按失败结算给发起方，其余把正文与附件放到输入框上方。放好之前记录留着，
// 中途退出的话重启后再来。调用方持有 t.mu。
func (s *Service) giveBackLocked(t *thread, r *outSend, why returnReason) {
	if !r.openIn(t) {
		return
	}
	resp := returnedResponse(r.cmdType, why)
	if r.tag != "" && r.origin == originAuto {
		if r.p == nil || r.p.tag != "" {
			s.endTurn(t.id, TurnEvent{Tag: r.tag, Status: TurnError, Error: returnError[why]})
		}
		if r.auto.Source == "" { // 发起方自己记着的另给主人留一份
			s.closeSendLocked(t, r, sendReturned)
			return
		}
	}
	untrackSendLocked(t, r)
	s.go_(func(ctx context.Context) {
		// 还在等应答的由下面的应答告诉它；确定因停止作废的不提，只有 Telegram 那边要一个答复
		notify := !t.keys.listening(r.key) && (why != returnStopped || strings.HasPrefix(r.key, TelegramKeyPrefix))
		noCopy, err := false, error(nil)
		if src := s.autoSources[r.auto.Source]; src.Unconfirmed != nil {
			noCopy = true
			notify, err = s.returnUncopied(ctx, r, src, notify)
		} else {
			err = s.returnSend(ctx, r, why, notify)
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("threads: 没送达的消息没能还给主人，重启后再试", "thread", r.threadID, "err", err)
			return
		}
		if notify {
			s.noteOutcome(SendOutcome{ThreadID: r.threadID, Key: r.key, Auto: r.origin == originAuto, NoCopy: noCopy})
		}
		t.keys.finish(r.key, resp, true)
		s.ackAuto(r)
	})
}

// returnedResponse 是还给了主人的消息对发送方的应答。
func returnedResponse(cmdType string, why returnReason) json.RawMessage {
	resp, _ := json.Marshal(map[string]any{"type": "response", "id": "", "command": cmdType, "success": false, "code": CodeSendReturned, "error": returnError[why]})
	return resp
}

func (s *Service) returnSend(ctx context.Context, r *outSend, why returnReason, notify bool) error {
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: r.threadID, Key: r.key})
	if err != nil {
		return err
	}
	m := unsentMessage(row, why)
	m.settle = func(q *db.Queries, copyID string) error {
		if _, err := q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: sendReturned, ThreadID: r.threadID, Key: r.key}); err != nil {
			return err
		}
		if notify {
			if err := oweNotice(ctx, q, r.threadID, r.key, copyID); err != nil {
				return err
			}
		}
		return s.settleAutoTx(ctx, q, r)
	}
	return s.putBack(ctx, r.threadID, m)
}

// returnUncopied 同 returnSend，但不留副本，由发起方标在自己的记录上（AutoSource.Unconfirmed）。
func (s *Service) returnUncopied(ctx context.Context, r *outSend, src AutoSource, notify bool) (bool, error) {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: sendReturned, ThreadID: r.threadID, Key: r.key}); err != nil {
			return err
		}
		if err := s.settleAutoTx(ctx, q, r); err != nil {
			return err
		}
		tell, err := src.Unconfirmed(ctx, q, r.auto.IDs)
		if notify = notify && tell; err != nil || !notify {
			return err
		}
		return oweNotice(ctx, q, r.threadID, r.key, "")
	})
	return notify, err
}

// oweNotice 记下这条退回的消息还没通知主人：通知落库时在同一个事务里清掉（notify.SendOutcomes），其间重启由 noteOwed 补上。
// Telegram 的回执走另一条路，不记。
func oweNotice(ctx context.Context, q *db.Queries, threadID, key, copyID string) error {
	if strings.HasPrefix(key, TelegramKeyPrefix) {
		return nil
	}
	return q.OweThreadSendNotice(ctx, db.OweThreadSendNoticeParams{ThreadID: threadID, Key: key, CopyID: copyID})
}

// noteOwed 补上重启前没来得及发的通知。
func (s *Service) noteOwed(ctx context.Context) {
	rows, err := s.st.Q.ListOwedThreadSendNotices(ctx)
	if err != nil {
		slog.Error("threads: 读取没发出的通知失败", "err", err)
		return
	}
	for _, r := range rows {
		s.noteOutcome(SendOutcome{ThreadID: r.ThreadID, Key: r.Key, Auto: cmdOrigin(r.Origin) == originAuto, NoCopy: r.Proc == ""})
	}
}

// KeepAuto 把一条不会再投的自动消息留在线程的输入框上方并通知主人（quiet 时只留不通知）；settle 在同一个事务里替发起方销账。
// 线程已经不在时返回 ErrNotFound。
func (s *Service) KeepAuto(ctx context.Context, threadID, text string, quiet bool, settle func(q *db.Queries) error) error {
	if _, err := s.st.Q.GetThread(ctx, threadID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	key, why := newSendKey(), returnFailed
	if quiet {
		why = returnArchived
	}
	frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": text})
	m := unsentMessage(db.ThreadSend{Key: key, Frame: frame, Attachments: "[]", Origin: int64(originAuto)}, why)
	m.settle = func(q *db.Queries, copyID string) error {
		if err := q.InsertThreadSend(ctx, db.InsertThreadSendParams{ThreadID: threadID, Key: key, State: sendReturned, Attachments: "[]", Origin: int64(originAuto), CreatedAt: s.now()}); err != nil {
			return err
		}
		if !quiet {
			if err := oweNotice(ctx, q, threadID, key, copyID); err != nil {
				return err
			}
		}
		return settle(q)
	}
	if err := s.putBack(ctx, threadID, m); err != nil {
		return err
	}
	if !quiet {
		s.noteOutcome(SendOutcome{ThreadID: threadID, Key: key, Auto: true})
	}
	return nil
}

// unsentMessage 是要还给主人的一条落库消息。
func unsentMessage(row db.ThreadSend, why returnReason) returned {
	var ids []string
	_ = json.Unmarshal([]byte(row.Attachments), &ids)
	to := string(why)
	if cmdOrigin(row.Origin) == originAuto {
		to += autoCopy
	}
	m := returned{message: frameText(row.Frame), refs: slices.Concat(ids, frameImageRefs(row.Frame)), device: unsentDevice, to: to, note: unsentNotes[why]}
	if row.Key == firstSendKey {
		m.code = startReturnedNotice
	}
	if cmdOrigin(row.Origin) == originAuto { // 不能取回；还没刷新的旧网页看不到它
		m.note[0] = strings.Replace(m.note[0], unsentTail, "它是自动发来的，文字在输入框上方，只能复制或丢弃；没看到就刷新页面。", 1)
		m.note[1] = strings.Replace(m.note[1], unsentTailEn, " It was sent automatically; its text is above the message box, to copy or discard. Refresh the page if you don't see it.", 1)
	}
	if sub := frameSubagent(row.Frame); sub != "" {
		// 说明原来给哪个子 agent，不论没送达的原因：从输入框再发会交给主会话
		m.device, m.to = returnedDevice, sub
		m.note = [2]string{
			"给子 agent " + sub + " 的一条消息没有确认送达，没有自动重发，也没有交给别的 agent。" + unsentTail,
			"One message to subagent " + sub + " was not confirmed as delivered. It was not sent again, nor given to any other agent." + unsentTailEn,
		}
	}
	return m
}

// ---- 告诉不在页面上的发送方 ----

const (
	// keylessPrefix 是控制面给没带键的消息补的键的前缀（命令行，见 commandKeyed）。发送方没得到应答就已经报错，多半会重发，
	// 所以重启前没写给 agent 的不续投，还给主人。
	keylessPrefix = "nokey_"
	// TelegramKeyPrefix 是从 Telegram 发来的消息的键的前缀，其余部分由 notify 决定。
	TelegramKeyPrefix = "tg_"
	// outcomeWait 内的结局合成一次回告：重启后几条消息往往同时有结论。
	outcomeWait = 2 * time.Second
)

// SendOutcome 是一条消息的结局，它的发送方不看网页，也已经等不到应答了。
type SendOutcome struct {
	ThreadID, Key string
	// Delivered 为假表示没有送达或无法确认，正文在线程的输入框上方。
	Delivered bool
	// Auto 报告它是自动发来的，不是主人写的；Subagent 非空时是给这个子 agent 的插话，在它的页面取回。
	Auto     bool
	Subagent string
	// NoCopy 为真时输入框上方没有正文（AutoSource.Unconfirmed）。
	NoCopy bool
}

// Keyless 报告这条消息来自没有带键的命令行。
func (o SendOutcome) Keyless() bool { return strings.HasPrefix(o.Key, keylessPrefix) }

// SetSendOutcomes 设置消息结局的去处；在服务对外可用之前调用一次，nil = 不回告。en 为真表示主人的界面语言是英文。命令行与自动发来的，
// 回告落库时要清掉欠着的标记（ClearThreadSendNotice），否则重启后再告一次；Telegram 与子 agent 的不补。
func (s *Service) SetSendOutcomes(fn func(ctx context.Context, en bool, batch []SendOutcome)) {
	s.sendOutcomes = fn
}

// deliveredLocked 结清一条送达的消息；重启前受理、发送方还没得到过答复的，补告诉它。调用方持有 t.mu。
func (s *Service) deliveredLocked(t *thread, r *outSend) {
	s.closeSendLocked(t, r, sendDone)
	s.ackAuto(r)
	if r.restored && !t.keys.listening(r.key) {
		s.noteOutcome(SendOutcome{ThreadID: r.threadID, Key: r.key, Delivered: true})
	}
}

func (s *Service) noteOutcome(o SendOutcome) {
	if s.sendOutcomes == nil || !strings.HasPrefix(o.Key, TelegramKeyPrefix) && (o.Delivered || !o.Auto && !o.Keyless() && o.Subagent == "") {
		return
	}
	s.outcomeMu.Lock()
	s.outcomes = append(s.outcomes, o)
	first := len(s.outcomes) == 1
	s.outcomeMu.Unlock()
	if !first {
		return
	}
	s.go_(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(outcomeWait):
		}
		s.outcomeMu.Lock()
		batch := s.outcomes
		s.outcomes = nil
		s.outcomeMu.Unlock()
		s.sendOutcomes(ctx, s.ownerLanguage(ctx) == apigen.En, batch)
	})
}

// sentImagesKey 是这条消息在 sent_images 里的键：同一条消息无论写出几次都只登记一次。
func sentImagesKey(r *outSend) string { return r.threadID + "/" + r.key }

// newSendKey 是自动投递的键。
func newSendKey() string { return ids.New("snd") }
