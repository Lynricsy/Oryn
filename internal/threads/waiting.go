package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 还没写给 agent 的消息：告诉页面有哪些，并让主人把它们取回。
//
// orb 冷启动、唤醒、搬迁途中没有回合在跑，停止命令没有目标；主人这时点停止，意思是「我看到的这些排队消息不要执行」。页面把看到
// 的键交给 ReturnWaiting：还没写出的在一个写事务里全部还给主人，已经写给 agent 的如实答复、不动。写出与取回都持 t.mu，一条消息
// 只会是其中之一。取回按键生效，断线补发、重复请求得到同样的结果，期间新发的消息不受影响。
//
// 系统送给协调对话的（收件、终态回报）不是主人能取消的消息，不列出也不取回。

const (
	// firstSendKey 是新线程首条消息的键：它存在 startup_frames 里，没有自己的幂等键；一个线程只有一条。写出过、取回过都以
	// 这个键在 thread_sends 里留一行。
	firstSendKey = "first-message"

	waitingTextMax = 120
	// startReturnedNotice 是首条消息被取回时广播的 notice 的 code：客户端据此去掉「发送中」的气泡。
	startReturnedNotice = "start_returned"
)

// 取回请求对每个键的结果。
const (
	waitingReturned   = "returned"
	waitingHandedOver = "handed_over"
)

// firstInput 是还没有结果的首条消息。
type firstInput struct {
	typ   string // 命令类型：prompt，或直接带着任务的开场命令
	frame json.RawMessage
	// gate 是它前面的开场命令（计划模式等），p 是它自己在途的命令；还没排入时为 nil。
	gate, p     *pendingCmd
	setup       []*pendingCmd // 随首条排队的角色、标题，未启动就退回时不能留着阻止静止
	startFailed bool          // 上一轮启动已失败；控制面重启后到收到新进程状态前也保留
	written     bool
	retiring    bool // 归档后已决定退回，落库失败时在下次就绪前重试，不能再写给 agent
	// slot 是开场命令有结果之前，它在消息顺序队列里占的位置。
	slot *msgSlot
}

// releaseFirstLocked 让出首条消息占的位置：它已经写出，或不再写出。调用方持有 t.mu。
func (s *Service) releaseFirstLocked(t *thread) {
	if t.first == nil || t.first.slot == nil {
		return
	}
	sl := t.first.slot
	t.first.slot = nil
	s.readyMsgLocked(t, sl, nil, nil)
}

// opensWithTask 报告开场命令本身是不是就带着首条任务（目标、访谈、循环）。
func opensWithTask(typ string) bool {
	switch startModeOf[typ] {
	case StartModeGoal, StartModeGuidedGoal, StartModeLoop:
		return true
	}
	return false
}

// trackFirstLocked 记下首批命令里的首条消息，返回还要排入的命令。控制面重启前写出过、还没有结局的照样用同一个键重放；写出之后又停止过
// 的可能已随停止作废，不能重放，由它在 thread_sends 里的记录下结论（见 outbox.go）。调用方持有 t.mu。
func (s *Service) trackFirstLocked(t *thread, frames []json.RawMessage) ([]json.RawMessage, error) {
	for i, f := range frames {
		typ, _, ok := frameHeader(f)
		if !ok || typ != "prompt" && !opensWithTask(typ) {
			continue
		}
		t.first = &firstInput{typ: typ, frame: f, startFailed: t.state == StateError}
		rows, err := s.st.Q.ListThreadSends(context.Background(), db.ListThreadSendsParams{ThreadID: t.id, Key: firstSendKey, Rev: -1})
		if err != nil {
			if t.archivedAt != nil && t.kind == KindWork {
				return nil, err
			}
			slog.Warn("threads: 读取首条消息的记录失败", "thread", t.id, "err", err)
		}
		t.first.written = err != nil || len(rows) > 0
		if err != nil || len(rows) == 0 || typ != "prompt" || rows[0].State == sendDone && rows[0].Sha == "" { // 旧版只记下写出过，没有正文
			return frames, nil
		}
		if rows[0].State == sendQueued { // 记下之后、写出之前控制面就退出了
			s.unwriteFirstLocked(t)
			if t.first.written && t.archivedAt != nil && t.kind == KindWork {
				return nil, fmt.Errorf("could not clear queued first message of archived thread %s", t.id)
			}
			return frames, nil
		}
		if rows[0].Stopped == 0 && rows[0].Frame != nil {
			return frames, nil
		}
		t.first = nil
		return slices.DeleteFunc(slices.Delete(slices.Clone(frames), i, i+1), func(f json.RawMessage) bool {
			typ, _, _ := frameHeader(f)
			return startModeOf[typ] != "" // 提示词写出过，开场模式已经确认开启
		}), nil
	}
	return frames, nil
}

// markFirstLocked 在首条消息写给 agent 之前记下来：控制面重启后不能再当它没送出过。调用方持有 t.mu。
func (s *Service) markFirstLocked(t *thread, p *pendingCmd) error {
	if t.first == nil || t.first.p != p || p == nil {
		return nil
	}
	if t.first.written {
		if i := slices.IndexFunc(t.sends, func(r *outSend) bool { return r.replayed }); i >= 0 {
			r := t.sends[i]
			r.replayed, r.p, r.inFlight, p.send = false, p, true, r
		}
		return nil
	}
	if t.first.typ != "prompt" { // 目标、访谈与循环的开场命令不是一条消息：任务留在各自的模式里
		if err := s.st.Q.InsertThreadSend(context.Background(), db.InsertThreadSendParams{ThreadID: t.id, Key: firstSendKey, State: sendDone, Attachments: "[]", CreatedAt: s.now()}); err != nil {
			return err
		}
		t.first.written = true
		return nil
	}
	tag, frame := takeTag(t.first.frame)
	ids, frame, err := takeAttachments("prompt", frame)
	if err != nil {
		return err
	}
	m := newSend{key: firstSendKey, frame: frame, attachments: ids, origin: p.origin, source: p.source, tag: tag}
	if err := s.recordSendTx(context.Background(), s.st.Q, t.id, m, 0); err != nil {
		return err
	}
	trackSendLocked(t, p, m)
	t.first.written = true
	return nil
}

// firstElsewhereLocked 处理重放的首条消息：它写给过的进程已经不在时，不知道执行过没有，Core 按键去重又只在同一个进程里有效，所以不写给
// 现在这个进程，由它在 thread_sends 里的记录按会话记录下结论。返回真表示命令 id 就是它，已经拿掉。调用方持有 t.mu。
func (s *Service) firstElsewhereLocked(t *thread, id string) bool {
	p := t.pending[id]
	if t.first == nil || t.first.p != p || p == nil || !t.first.written {
		return false
	}
	i := slices.IndexFunc(t.sends, func(r *outSend) bool { return r.replayed })
	if i < 0 || t.sends[i].proc == t.rxProc {
		return false
	}
	delete(t.pending, id)
	t.sends[i].replayed = false
	s.releaseFirstLocked(t)
	t.first = nil
	s.clearStartupBatchLocked(t)
	s.watchSendsLocked(t)
	return true
}

// unwriteFirstLocked 在首条消息确定没有到达 agent 时撤销 markFirstLocked。调用方持有 t.mu。
func (s *Service) unwriteFirstLocked(t *thread) {
	if t.first == nil || !t.first.written {
		return
	}
	if err := s.st.Q.DeleteThreadSend(context.Background(), db.DeleteThreadSendParams{ThreadID: t.id, Key: firstSendKey}); err != nil {
		slog.Warn("threads: 撤销首条消息的记录失败", "thread", t.id, "err", err)
		return
	}
	t.first.written = false
	t.sends = slices.DeleteFunc(t.sends, func(r *outSend) bool { return r.key == firstSendKey })
}

// unwriteFirstCmdLocked 同 unwriteFirstLocked，p 不是首条消息的命令时什么也不做。调用方持有 t.mu。
func (s *Service) unwriteFirstCmdLocked(t *thread, p *pendingCmd) {
	if t.first != nil && p != nil && t.first.p == p {
		s.unwriteFirstLocked(t)
	}
}

// waitItem 是一条还没写给 agent 的消息；first / send / held 恰有一个。
type waitItem struct {
	apigen.WaitingMessage
	first *firstInput
	send  *outSend
	held  *heldCmd
}

// waitingItemsLocked 按受理顺序列出主人能取回的消息。调用方持有 t.mu。
func (t *thread) waitingItemsLocked() []waitItem {
	var out []waitItem
	add := func(it waitItem, auto bool, tag string) {
		if auto && (t.kind != KindWork || tag == "") {
			return
		}
		it.Dispatched = auto
		out = append(out, it)
	}
	if f := t.first; f != nil && !f.written {
		tag, _ := takeTag(f.frame)
		add(waitItem{WaitingMessage: apigen.WaitingMessage{Key: firstSendKey, Text: Excerpt(taskText(f.typ, f.frame))}, first: f}, tag != "", tag)
	}
	for _, r := range t.sends {
		if r.state == sendQueued {
			add(waitItem{WaitingMessage: apigen.WaitingMessage{Key: r.key, Text: r.text}, send: r}, r.origin == originAuto, r.tag)
		}
	}
	for _, h := range t.swapHeld {
		tag, _ := takeTag(h.frame)
		add(waitItem{WaitingMessage: apigen.WaitingMessage{Key: heldSendKey(h.frame), Text: Excerpt(frameText(h.frame))}, held: h}, h.originLocked() == originAuto, tag)
	}
	return out
}

func (t *thread) waitingLocked() []apigen.WaitingMessage {
	var out []apigen.WaitingMessage
	for _, it := range t.waitingItemsLocked() {
		out = append(out, it.WaitingMessage)
	}
	return out
}

// WaitingCount 返回线程里还没写给 agent 的消息数。
func (s *Service) WaitingCount(ctx context.Context, threadID string) (int, error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.waitingLocked()), nil
}

// syncWaitingLocked 在还没写出的消息有变化时推给客户端。调用方持有 t.mu。
func (s *Service) syncWaitingLocked(t *thread) {
	now := t.waitingLocked()
	if slices.Equal(now, t.waitingSent) {
		return
	}
	t.waitingSent = now
	s.out().Waiting(t.id, now)
}

// taskText 是首条消息的正文：开场命令把任务放在各自的字段里。
func taskText(typ string, frame []byte) string {
	if typ == "prompt" {
		return frameText(frame)
	}
	var m map[string]json.RawMessage
	var text string
	if json.Unmarshal(frame, &m) == nil {
		_ = json.Unmarshal(m[chatSecretFields[typ]], &text)
	}
	return text
}

// attachmentToken 是网页在正文里给附件留的占位（web 的 lib/tokens），带着文件名。
var attachmentToken = regexp.MustCompile(`\[(?:Attachment|Image) #\d+[^\]]*\]`)

// Excerpt 是正文的一行摘要，不含附件块与附件占位（打过码的图连名字也不露出）。
func Excerpt(text string) string {
	text, _, _ = cutAttachmentBlock(text)
	text = attachmentToken.ReplaceAllString(text, "")
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) > waitingTextMax {
		return string(r[:waitingTextMax]) + "…"
	}
	return string(r)
}

// ReturnWaiting 把 keys 里还没写给 agent 的消息还给主人，逐个答复结果。要么全部取回，要么出错、一条不动。
func (s *Service) ReturnWaiting(ctx context.Context, threadID string, keys []string) ([]apigen.WaitingResult, error) {
	if len(keys) == 0 || len(keys) > 2*queueLimit {
		return nil, errf("invalid", fmt.Sprintf("keys must list 1 to %d messages", 2*queueLimit))
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx) // 客户端断开不能停在半路
	t.mu.Lock()
	var picked []waitItem
	for _, it := range t.waitingItemsLocked() {
		if slices.Contains(keys, it.Key) {
			picked = append(picked, it)
		}
	}
	w := withheldWriter{scope: threadID, now: s.now()}
	rev := int64(-1)
	out := make([]apigen.WaitingResult, 0, len(keys))
	var asides []string
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		w.q = q
		var err error
		if asides, err = s.returnWaitingTx(ctx, &w, t, picked, &rev, returnStopped); err != nil {
			return err
		}
		out = out[:0]
		for _, key := range keys {
			rows, err := q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: -1})
			if err != nil {
				return err
			}
			status := waitingHandedOver
			if len(rows) > 0 && rows[0].State == sendReturned {
				status = waitingReturned
			}
			out = append(out, apigen.WaitingResult{Key: key, Status: apigen.WaitingResultStatus(status)})
		}
		return nil
	})
	if err != nil {
		t.mu.Unlock()
		slog.Error("threads: 取回排队的消息失败", "thread", threadID, "err", err)
		return nil, errf("internal", "nothing was taken back: saving the messages failed; try again")
	}
	for _, it := range picked {
		s.forgetWaitingLocked(t, it, returnStopped)
	}
	for _, id := range asides {
		s.pushAside(ctx, threadID, id)
	}
	if len(picked) > 0 {
		t.startStopped = !t.agentReady()
		s.stopStartRetryLocked(t)
		s.recompute(ctx, t)
	}
	t.mu.Unlock()
	if rev >= 0 {
		s.composerSink(threadID, rev, "", ComposerDraftConflict)
		s.notifyWithheld(ctx, &w, "")
	}
	return out, nil
}

func (t *thread) firstUnsent() bool {
	return t.kind == KindWork && t.first != nil && !t.first.written
}

const archivedFirstReason = "归档时还没送出，没有执行"

// 归档和退回在同一事务里提交；事务外的通知与队列变更只在成功后执行。
type archivedFirstReturn struct {
	item waitItem
	w    withheldWriter
	rev  int64
}

func (s *Service) archiveFirstTx(ctx context.Context, q *db.Queries, t *thread, archivedAt int64, back *archivedFirstReturn) error {
	back.w = withheldWriter{scope: t.id, now: s.now(), q: q}
	back.item = waitItem{WaitingMessage: apigen.WaitingMessage{Key: firstSendKey}, first: t.first}
	if _, err := s.returnWaitingTx(ctx, &back.w, t, []waitItem{back.item}, &back.rev, returnArchived); err != nil {
		return err
	}
	tag, _ := takeTag(t.first.frame)
	if tag == "" {
		return nil
	}
	// 确切的未执行结论随副本落库。提交后、通知协调者前退出，重启也能按原标签查到。
	sha := textSha(strings.TrimSpace(frameText(t.first.frame)))
	if err := q.InsertTaggedInput(ctx, db.InsertTaggedInputParams{ThreadID: t.id, Tag: tag, Anchor: t.lastSeq, Sha: sha, WrittenAt: back.w.now}); err != nil {
		return err
	}
	if err := q.FailTaggedInput(ctx, db.FailTaggedInputParams{ThreadID: t.id, Tag: tag, Sha: sha, Failed: new(archivedFirstReason)}); err != nil {
		return err
	}
	// 沿用普通队列的一小时窗口。旧派发只留结论，不因升级唤醒协调者；已开始投递的回报不动。
	if back.w.now-archivedAt > resumeAge.Milliseconds() {
		return q.DropWaitingThreadReport(ctx, db.DropWaitingThreadReportParams{ThreadID: t.id, Gen: tag})
	}
	return nil
}

func (s *Service) returnArchivedFirstLocked(t *thread) error {
	t.first.retiring = true
	var back archivedFirstReturn
	ctx := context.Background()
	if err := s.st.Tx(ctx, func(q *db.Queries) error {
		return s.archiveFirstTx(ctx, q, t, *t.archivedAt, &back)
	}); err != nil {
		return err
	}
	s.finishArchivedFirstLocked(t, &back)
	return nil
}

func (s *Service) finishArchivedFirstLocked(t *thread, back *archivedFirstReturn) {
	for _, p := range back.item.first.setup {
		if !p.sent {
			t.withdrawCmdLocked(p)
		}
	}
	s.forgetWaitingLocked(t, back.item, returnArchived)
	if t.agentStatus == apigen.AgentStatusNone && !t.starting {
		t.live.AgentReady() // 与停止启动重试相同：没有进程也能离开准备中
		s.dropPassiveLocked(t, "thread archived")
	}
	s.composerSink(t.id, back.rev, "", ComposerDraftConflict)
	// 撤回附件可能反查同一线程，不能在加载锁或线程锁内同步调用。
	if len(back.w.touched) != 0 || back.w.library || back.w.revokeLibrary {
		s.go_(func(ctx context.Context) { s.notifyWithheld(ctx, &back.w, "") })
	}
}

// returnWaitingTx 把 items 一并结清为已还给主人，正文与附件放到输入框上方；主人手动停止的派发只结清，归档退回的留自动副本。
// 有正文放回时 rev 写成草稿的版本；asides 是跟着改成「已退回」的旁问卡片。
func (s *Service) returnWaitingTx(ctx context.Context, w *withheldWriter, t *thread, items []waitItem, rev *int64, why returnReason) (asides []string, err error) {
	var startup, held []json.RawMessage
	for _, it := range items {
		switch {
		case it.first != nil:
			startup = append(startup, it.first.frame)
			tag, frame := takeTag(it.first.frame)
			ids, frame, err := takeAttachments(it.first.typ, frame)
			if err != nil {
				return nil, err
			}
			if it.first.typ != "prompt" {
				frame, _ = json.Marshal(map[string]string{"type": "prompt", "message": taskText(it.first.typ, frame)})
			}
			m := newSend{key: firstSendKey, frame: frame, attachments: ids, tag: tag}
			if tag != "" {
				m.origin = originAuto
			}
			if err := s.recordSendTx(ctx, w.q, t.id, m, 0); err != nil {
				return nil, err
			}
		case it.held != nil:
			held = append(held, it.held.frame)
			if _, err := s.moveToSends(ctx, w.q, t.id, it.held.frame, it.held.originLocked()); err != nil {
				return nil, err
			}
		}
		row, err := w.q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: it.Key})
		if err != nil {
			return nil, err
		}
		if _, id := asideFlags(row.Frame); id != "" {
			if err := w.q.SetThreadAsideHandling(ctx, db.SetThreadAsideHandlingParams{Handling: asideReturned, ID: id}); err != nil {
				return nil, err
			}
			asides = append(asides, id)
		}
		if !it.Dispatched || why == returnArchived {
			if *rev, err = s.putBackTx(ctx, w, t.id, unsentMessage(row, why)); err != nil {
				return nil, err
			}
		}
		if _, err := w.q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: sendReturned, ThreadID: t.id, Key: it.Key}); err != nil {
			return nil, err
		}
	}
	if len(startup) == 0 && len(held) == 0 {
		return asides, nil
	}
	row, err := w.q.GetThread(ctx, t.id)
	if err != nil {
		return nil, err
	}
	rest := slices.DeleteFunc(decodeStartup(t.id, row.StartupFrames), func(f json.RawMessage) bool {
		// 首条消息不发了，首批命令里的开场模式也不再开启；模型与标题记在线程上
		return holdOf(f) == holdNone && len(startup) > 0 || heldIndex(held, metaOf(f).id) >= 0
	})
	return asides, writeStartup(ctx, w.q, t.id, rest, row.StartupAfter)
}

// forgetWaitingLocked 在取回落库之后把消息撤出内存里的队列，答复发送它的一方。调用方持有 t.mu。
func (s *Service) forgetWaitingLocked(t *thread, it waitItem, why returnReason) {
	var tag string
	var ps []*pendingCmd
	switch {
	case it.first != nil:
		tag, _ = takeTag(it.first.frame)
		ps = []*pendingCmd{it.first.gate, it.first.p}
		defer func() {
			s.releaseFirstLocked(t)
			t.first = nil
		}()
		t.firstReturned = true
		text := "首条消息已取回，没有发送；内容在输入框上方。"
		english := s.ownerLanguage(context.Background()) == apigen.En
		if english {
			text = "The first message was taken back and not sent; it is above the message box."
		}
		if why == returnArchived {
			text = archivedFirstReason + "。"
			if english {
				text = "The first message was still unsent when archived and did not run."
			}
		}
		notice, _ := json.Marshal(map[string]string{"type": "notice", "level": "info", "message": text, "source": "oryn", "code": startReturnedNotice})
		s.out().Frame(t.id, notice)
	case it.held != nil:
		tag, _ = takeTag(it.held.frame)
		ps = []*pendingCmd{it.held.p}
		t.swapHeld = slices.DeleteFunc(t.swapHeld, func(h *heldCmd) bool { return h == it.held })
	default:
		tag = it.send.tag
		ps = []*pendingCmd{it.send.p}
		untrackSendLocked(t, it.send)
	}
	for _, p := range ps {
		if p != nil && !p.sent {
			t.withdrawCmdLocked(p)
			p.tag = ""
		}
	}
	if tag != "" {
		ev := TurnEvent{Tag: tag, Status: TurnError, Error: returnError[why]}
		if why == returnArchived {
			ev.Error, ev.HasText, ev.NotRun = archivedFirstReason, true, true
		}
		s.endTurn(t.id, ev)
	}
	typ := "prompt"
	if it.send != nil {
		typ = it.send.cmdType
	}
	t.keys.finish(it.Key, returnedResponse(typ, why), true)
	// 发起方自己会重投的（GitHub 回流）到此为止。放在最后：定时先按没有开始记一次失败，同一个键先记下已取回
	for _, p := range ps {
		if p != nil && !p.sent && p.origin == originAuto && p.reply != nil {
			s.deliver(p, sendOK(p.cmdType))
		}
	}
}
