package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主人给子 agent 的插话（steer_subagent）进的是子 agent 自己的队列，主会话的 get_queue 看不到。每条写出时登记在 subagent_steers，
// 登记的 key 随命令交给 Core（orynMessageId），全局唯一、不复用。之后据此
//   - 在子 agent 的页面上显示发出了、还没读到的；
//   - 又有打码时按 key 一步撤回（subagent_queue_remove）：撤回了的去掉不可发送的图，补发给原来那个会话；会话已经不在的放回输入框，
//     不发给同名的新会话；读到了的、无法确认的、Core 不支持的，如实告诉主人；并删掉 orb 里的副本。

const (
	steerIDKey       = "orynMessageId"
	steerInstanceKey = "orynInstance"
	// steerAskTimeout 是撤回途中问 Core 一次等多久；steerAskFor 是应答一直没回来时总共问多久，之后留到下次就绪。
	steerAskTimeout = 5 * time.Second
	steerAskFor     = time.Minute

	steerRemoved     = "removed"
	steerResent      = "resent"
	steerReturned    = "returned"
	steerTaken       = "taken"
	steerUnknown     = "unknown"
	steerUnsupported = "unsupported"
	steerDiscarded   = "discarded"

	CodeSteerNotFound = "steer_not_found"
	CodeSteerRead     = "steer_read"
	CodeSteerPending  = "steer_pending"
)

// noteSteerLocked 登记一条正要写出的插话，返回带着标识的帧。登记不上就不发：之后打码时会漏掉它。调用方持有 t.mu。
func (s *Service) noteSteerLocked(ctx context.Context, t *thread, frame []byte, refs, images []string, p *pendingCmd) ([]byte, error) {
	if p == nil {
		return frame, nil
	}
	if p.steerKey != "" { // 没写出去、重新下发的已经登记过
		return setFrameKeys(frame, map[string]any{steerIDKey: p.steerKey})
	}
	var h struct {
		SubagentID string `json:"subagentId"`
	}
	_ = json.Unmarshal(frame, &h)
	if refs == nil {
		refs = []string{}
	}
	if images == nil {
		images = []string{}
	}
	list, _ := json.Marshal(refs)
	each, _ := json.Marshal(images)
	key := p.steerResend
	if key == "" {
		key = ids.New("ste")
	}
	if err := s.st.Q.InsertSubagentSteer(ctx, db.InsertSubagentSteerParams{Key: key, ThreadID: t.id, SubagentID: h.SubagentID,
		Message: frameText(frame), Images: int64(len(images)), Refs: string(list), ImageRefs: string(each), CreatedAt: s.now()}); err != nil {
		return nil, err
	}
	p.steerKey = key
	return setFrameKeys(frame, map[string]any{steerIDKey: key})
}

// dropSteer 删掉没被受理的插话的登记：子 agent 不会读到它。
func (s *Service) dropSteer(p *pendingCmd) {
	if p == nil || p.steerKey == "" {
		return
	}
	if err := s.st.Q.DeleteSubagentSteer(context.Background(), p.steerKey); err != nil {
		slog.Warn("threads: 删除没受理的插话登记失败", "err", err)
	}
}

// revokeSteered 删掉随插话投递到 orb、之后又打了码的附件副本。orb 不可用时留到下次。
func (s *Service) revokeSteered(ctx context.Context, t *thread) {
	rows, err := s.st.Q.ListUnrevokedSubagentSteers(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取给子 agent 的插话失败", "thread", t.id, "err", err)
		return
	}
	for _, r := range rows {
		held, err := s.st.Q.ListWithheldAmong(ctx, steerRefs(r))
		if err != nil || len(held) == 0 {
			continue
		}
		t.mu.Lock()
		ready := s.orbState(t.orbID) == orbStateReady
		if ready {
			s.revokeDelivered(t.id, t.orbID, held)
		}
		t.mu.Unlock()
		if !ready {
			return
		}
		if err := s.st.Q.MarkSubagentSteerRevoked(ctx, r.Key); err != nil {
			slog.Warn("threads: 记录插话的副本已删除失败", "thread", t.id, "err", err)
		}
	}
}

func steerRefs(r db.SubagentSteer) (refs []string) {
	_ = json.Unmarshal([]byte(r.Refs), &refs)
	return refs
}

// tellSteered 在副本 child 的打码登记之后，找出收到过没遮版本的子 agent：返回本线程的，由标注的页面当场提示；收不收得回来由
// recallSteers 在各自的对话里说明，agent 不在线的先说明稍后再试。
func (s *Service) tellSteered(ctx context.Context, threadID, child string) ([]string, error) {
	rows, err := s.st.Q.ListSubagentsSentMarked(ctx, []string{copyMark + child, unsureMark + copyMark + child})
	if err != nil {
		return nil, err
	}
	var here []string
	offline := map[string][]string{}
	for _, r := range rows {
		if r.ThreadID == threadID {
			here = append(here, r.SubagentID)
		}
		if !s.agentOnline(r.ThreadID) {
			offline[r.ThreadID] = append(offline[r.ThreadID], r.SubagentID)
		}
	}
	for id, subs := range offline {
		format := "刚打码的图片，没有遮住的版本之前发给了子 agent %s。agent 现在不在线，恢复后会尝试撤回，并在这里说明结果。"
		if s.ownerLanguage(ctx) == apigen.En {
			format = "An unredacted version of the image you just redacted was sent to subagent %s earlier. The agent is offline; Oryn will try to take it back once it is online again and report the result here."
		}
		s.warnOwner(id, fmt.Sprintf(format, strings.Join(subs, ", ")))
	}
	return here, nil
}

func (s *Service) agentOnline(threadID string) bool {
	s.mu.Lock()
	t := s.threads[threadID]
	s.mu.Unlock()
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.agentReady() && s.orbState(t.orbID) == orbStateReady
}

// recallSteers 撤回子 agent 还没读到、带着不可发送版本的插话，并接着做上次没做完的。调用方持有 t.recallMu，agent 就绪。
func (s *Service) recallSteers(ctx context.Context, t *thread) {
	rows, err := s.st.Q.ListOpenSubagentSteers(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取给子 agent 的插话失败", "thread", t.id, "err", err)
		return
	}
	for _, r := range rows {
		held, err := s.st.Q.ListWithheldAmong(ctx, steerRefs(r))
		if err != nil {
			slog.Warn("threads: 重新判定给子 agent 的插话失败", "thread", t.id, "err", err)
			return
		}
		if len(held) == 0 && r.Outcome == "" {
			continue
		}
		if !s.recallSteer(ctx, t, r, held) {
			return // agent 断开或在退出：其余的也问不到，下次就绪再来
		}
	}
}

// steerRemoval 是 subagent_queue_remove 的应答。
type steerRemoval struct {
	Status          string            `json:"status"`
	Instance        string            `json:"instance"`
	CurrentInstance string            `json:"currentInstance"`
	Text            *string           `json:"text"` // 没有：内容已经丢掉，不能补发
	Images          []json.RawMessage `json:"images"`
}

// recallSteer 撤回一条插话并处理结果，返回是否有了结果。没有结果的留着登记，之后用同一个标识再问，Core 的回答相同。
func (s *Service) recallSteer(ctx context.Context, t *thread, r db.SubagentSteer, held []string) bool {
	frame, _ := json.Marshal(map[string]string{"type": "subagent_queue_remove", "subagentId": r.SubagentID, "messageId": r.Key})
	data, err := s.askSteer(ctx, t, frame, "")
	var d steerRemoval
	switch {
	case err == nil:
		_ = json.Unmarshal(data, &d)
	case answerLost(err) || agentGone(err):
		slog.Warn("threads: 还不知道给子 agent 的插话撤回了没有", "thread", t.id, "subagent", r.SubagentID, "err", err)
		return false
	default: // 旧 Core：Unknown command
		slog.Info("threads: 给子 agent 的插话不能撤回", "thread", t.id, "subagent", r.SubagentID, "err", err)
		d.Status = steerUnsupported
	}
	if d.Status != steerRemoved {
		if r.Outcome == steerRemoved { // 上次确实撤回了，Core 重启后不记得：原来的会话也不在了
			if sent, err := s.st.Q.HasSubagentSteer(ctx, r.ResendKey); err == nil && !sent {
				return s.returnSteer(ctx, t, r)
			}
			// 去掉图的那条已经发出去了，只是没等到应答
			s.warnOwner(t.id, s.recallUnknownNotice(ctx, r.Message))
			return s.settleSteer(ctx, t, r, steerResent, r.ResendKey)
		}
		if d.Status != steerTaken && d.Status != steerUnsupported {
			d.Status = steerUnknown
		}
		s.warnOwner(t.id, s.steerNotice(ctx, r, d.Status, held))
		return s.settleSteer(ctx, t, r, d.Status, "")
	}
	if r.ResendKey == "" {
		r.ResendKey = ids.New("ste")
	}
	// 先记下已经撤回、补发用哪个标识：中途退出后接着用同一个，不会补发两次
	if !s.settleSteer(ctx, t, r, steerRemoved, r.ResendKey) {
		return false
	}
	if d.Text == nil || d.CurrentInstance != d.Instance {
		return s.returnSteer(ctx, t, r)
	}
	return s.resendSteer(ctx, t, r, d, held)
}

// resendSteer 把撤回的插话去掉不可发送的内容，补发给原来那个会话；Core 在交给它之前核对，会话换了即拒收。
func (s *Service) resendSteer(ctx context.Context, t *thread, r db.SubagentSteer, d steerRemoval, held []string) bool {
	var refs []string
	_ = json.Unmarshal([]byte(r.ImageRefs), &refs)
	unclear := len(d.Images) != len(refs)
	m := map[string]any{"type": "steer_subagent", "subagentId": r.SubagentID, "message": r.Message, steerInstanceKey: d.Instance}
	if len(d.Images) > 0 {
		imgs := make([]map[string]json.RawMessage, len(d.Images))
		for i, raw := range d.Images {
			if json.Unmarshal(raw, &imgs[i]) != nil {
				imgs[i] = map[string]json.RawMessage{}
			}
			if !unclear {
				imgs[i][imageRefKey], _ = json.Marshal(refs[i])
			}
		}
		m["images"] = imgs
	}
	frame, _ := json.Marshal(m)
	out, _ := s.stripHeld(ctx, frame, held, unclear)
	_, err := s.askSteer(ctx, t, out, r.ResendKey)
	switch {
	case err == nil:
		s.warnOwner(t.id, s.steerRequeuedNotice(ctx, r, held, unclear))
		return s.settleSteer(ctx, t, r, steerResent, r.ResendKey)
	case answerLost(err) || agentGone(err):
		return false
	}
	slog.Info("threads: 撤回的插话没有补发", "thread", t.id, "subagent", r.SubagentID, "err", err)
	return s.returnSteer(ctx, t, r)
}

// returnSteer 把撤回了、原来的会话已经不在的插话放回输入框。
func (s *Service) returnSteer(ctx context.Context, t *thread, r db.SubagentSteer) bool {
	if !s.returnToComposer(ctx, t.id, r.Message, steerRefs(r), r.SubagentID) {
		return false
	}
	return s.settleSteer(ctx, t, r, steerReturned, "")
}

// settleSteer 记下一条插话撤回到哪一步，给主人看的撤回结果随之更新。
func (s *Service) settleSteer(ctx context.Context, t *thread, r db.SubagentSteer, outcome, resend string) bool {
	ctx = context.WithoutCancel(ctx)
	t.mu.Lock() // judgeSentLocked 在同一把锁里读登记、写结果
	defer t.mu.Unlock()
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetSubagentSteerOutcome(ctx, db.SetSubagentSteerOutcomeParams{Key: r.Key, Outcome: outcome, ResendKey: resend}); err != nil {
			return err
		}
		if recall := steerRecall(outcome); recall != "" {
			return q.SetSentImagesOutcome(ctx, db.SetSentImagesOutcomeParams{Key: r.Key, Outcome: recall, Message: messagePreview(r.Message)})
		}
		return q.DeleteSentImages(ctx, r.Key)
	})
	if err != nil {
		slog.Error("threads: 记录插话的撤回结果失败", "thread", t.id, "err", err)
		return false
	}
	s.go_(func(ctx context.Context) { s.notifyRecalls(ctx, t.id) })
	return true
}

// steerRecall 是插话的登记对应的撤回结果；撤回了、处理完的为空。
func steerRecall(outcome string) string {
	switch outcome {
	case "", steerRemoved:
		return recallPending
	case steerTaken:
		return recallRead
	case steerUnknown, steerUnsupported:
		return recallUnknown
	}
	return ""
}

// askSteer 问 Core 一步，应答丢失时原样再问：按标识撤回、按标识补发重复执行结果相同。每次只等一小会儿，子 agent 随时会读到。
func (s *Service) askSteer(ctx context.Context, t *thread, frame []byte, resend string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, steerAskFor)
	defer cancel()
	t.mu.Lock()
	proc := t.rxProc
	t.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		once, stop := context.WithTimeout(ctx, steerAskTimeout)
		_, data, err := s.callWith(once, t, frame, &pendingCmd{recall: true, unattended: true, proc: proc, steerResend: resend})
		stop()
		if err == nil || !answerLost(err) {
			return data, err
		}
	}
}

// steerRequeuedNotice 说明一条插话去掉图后重新排了队：排上了不等于读到了。
func (s *Service) steerRequeuedNotice(ctx context.Context, r db.SubagentSteer, held []string, unclear bool) string {
	en := s.ownerLanguage(ctx) == apigen.En
	var lines []string
	for _, ref := range held {
		if line := "- " + s.heldName(ctx, ref); !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if unclear {
		line := "- 其余内联图片（分不清是不是同一张图）"
		if en {
			line = "- the other inline images (could not tell whether they show the same picture)"
		}
		lines = append(lines, line)
	}
	format := "给子 agent %s 的插话已撤回，去掉下面的图后重新排队。它还没有读到；读没读到以它的页面为准。\n%s"
	if en {
		format = "The message to subagent %s was taken back and queued again without the images below. It has not read it yet; its page shows whether it has.\n%s"
	}
	return fmt.Sprintf(format, r.SubagentID, strings.Join(lines, "\n"))
}

// CloseSubagentSteer 处理一条子 agent 没读到就结束了的插话：restore 为真时正文与没有被禁的附件放回输入框，否则丢弃。
// 先让 Core 按标识撤掉，它之后就不会再读到；已经读到的（409 steer_read）、还在运行又撤不掉的（409 steer_pending）不动。
func (s *Service) CloseSubagentSteer(ctx context.Context, threadID, subagentID, key string, restore bool) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	t.recallMu.Lock()
	defer t.recallMu.Unlock()
	r, err := s.st.Q.GetSubagentSteer(ctx, db.GetSubagentSteerParams{Key: key, ThreadID: threadID, SubagentID: subagentID})
	if errors.Is(err, sql.ErrNoRows) {
		return errf(CodeSteerNotFound, "this message is not listed any more")
	} else if err != nil {
		return err
	}
	if r.Outcome == steerTaken {
		return errf(CodeSteerRead, "the subagent has already read this message")
	}
	removed := false
	if r.Outcome == "" && s.agentOnline(threadID) {
		frame, _ := json.Marshal(map[string]string{"type": "subagent_queue_remove", "subagentId": subagentID, "messageId": key})
		data, err := s.askSteer(ctx, t, frame, "")
		var d steerRemoval
		switch {
		case err == nil:
			_ = json.Unmarshal(data, &d)
		case answerLost(err):
			return err
		}
		if d.Status == steerTaken {
			s.settleSteer(ctx, t, r, steerTaken, "")
			return errf(CodeSteerRead, "the subagent has already read this message")
		}
		removed = d.Status == steerRemoved
	}
	if !removed && s.subagentRunning(threadID, subagentID) {
		return errf(CodeSteerPending, "the subagent is still running and may read this message")
	}
	outcome := steerDiscarded
	if restore {
		// 去图补发的那条正文里有写给 agent 的说明：放回主人原来写的
		own := r
		for key := r.Key; ; key = own.Key {
			prev, err := s.st.Q.GetReplacedSubagentSteer(ctx, db.GetReplacedSubagentSteerParams{ThreadID: threadID, Key: key})
			if errors.Is(err, sql.ErrNoRows) {
				break
			} else if err != nil {
				return err
			}
			own = prev
		}
		if err := s.putBack(ctx, threadID, returned{message: own.Message, refs: steerRefs(own), device: returnedDevice, to: subagentID}); err != nil {
			return fmt.Errorf("put the message back: %w", err)
		}
		outcome = steerReturned
	}
	if !s.settleSteer(ctx, t, r, outcome, "") {
		return errors.New("could not record the result")
	}
	return nil
}

func (s *Service) subagentRunning(threadID, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.subagents[threadID], func(e rosterEntry) bool { return e.id == id })
}

// steerNotice 说明一条插话为什么收不回来。
func (s *Service) steerNotice(ctx context.Context, r db.SubagentSteer, outcome string, held []string) string {
	names := make([]string, len(held))
	for i, ref := range held {
		names[i] = s.heldName(ctx, ref)
	}
	en := s.ownerLanguage(ctx) == apigen.En
	format := map[string][2]string{
		steerTaken:       {"子 agent %s 已经读到了没有遮住的图片，收不回来：%s", "Subagent %s has already read the unredacted image; it can't be taken back: %s"},
		steerUnknown:     {"没有遮住的图片之前发给了子 agent %s，它可能已经读到，无法确认撤回：%s", "The unredacted image was sent to subagent %s earlier. It may have been read already; the withdrawal can't be confirmed: %s"},
		steerUnsupported: {"没有遮住的图片之前发给了子 agent %s，这台 agent 的版本不能撤回：%s", "The unredacted image was sent to subagent %s earlier. This agent version can't take it back: %s"},
	}[outcome]
	if en {
		return fmt.Sprintf(format[1], r.SubagentID, strings.Join(names, ", "))
	}
	return fmt.Sprintf(format[0], r.SubagentID, strings.Join(names, "、"))
}

// SubagentSteers 列出主人给一个子 agent 发过的插话。
func (s *Service) SubagentSteers(ctx context.Context, threadID, subagentID string) ([]apigen.SubagentSteer, error) {
	if _, err := s.get(ctx, threadID); err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListSubagentSteers(ctx, db.ListSubagentSteersParams{ThreadID: threadID, SubagentID: subagentID})
	if err != nil {
		return nil, err
	}
	out := make([]apigen.SubagentSteer, len(rows))
	for i, r := range rows {
		held, err := s.st.Q.ListWithheldAmong(ctx, steerRefs(r))
		if err != nil {
			return nil, err
		}
		out[i] = apigen.SubagentSteer{Key: r.Key, Message: r.Message, Images: int(r.Images), CreatedAt: r.CreatedAt, Redacted: len(held) > 0}
	}
	return out, nil
}

// recallUnknownNotice 说明补发到一半时 agent 重启、结果无从确认的插话。
func (s *Service) recallUnknownNotice(ctx context.Context, message string) string {
	text, _, _ := cutAttachmentBlock(message)
	if r := []rune(strings.TrimSpace(text)); len(r) > 80 {
		text = string(r[:80]) + "…"
	}
	if s.ownerLanguage(ctx) == apigen.En {
		return "The agent restarted while a queued message with a redacted image was being taken back. It may or may not have been read, and was not sent again: " + text
	}
	return "正在撤回一条带着打码图片的排队消息时 agent 重启了，无法确认它有没有被读到，也没有重发：" + text
}
