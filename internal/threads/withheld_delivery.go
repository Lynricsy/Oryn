package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 受理之后、交给 agent 之前主人才打码（T28）：没有发起方可以报错的消息（新建线程的首条提示词、放出的暂持消息）仍要发出，
// 只去掉不可发送的附件，其余照常。内联图片随帧走，每张带着它是哪个附件（orynRef，交给 agent 之前删除）：确认无关的留下，
// 没有这个字段的（旧版页面、别的客户端）分不出来源，一并去掉。去掉了什么写在消息里，主人与 agent 都看得到。
//
// 投递完到模型读到之间还有两段排队，都重新判定：
//   - 控制面的队列（等前一条投递、等 agent 就绪）：写进 agent 流的那一刻再查（recheckLocked）；
//   - Core 的排队区（插话、后续消息，get_queue 列得出来的）：记录变化时撤回，去掉不可发送的附件后重新排队（recallWithheld）。
//
// 给子 agent 的插话不在其中，见 withheld_subagent.go。

// imageRefKey 是内联图片上的 Oryn 扩展字段：同一张图的附件 id、文件库文件 id，没有上传时是附件条目的 key。
const imageRefKey = "orynRef"

// recallAskTimeout 是撤回途中一次询问等多久：应答可能丢在半路，重复问结果相同。
const recallAskTimeout = 5 * time.Second

// recallFirstTimeout 是就绪后先撤回排队消息的时限：Core 不应答时不能让线程一直停着。
const recallFirstTimeout = 20 * time.Second

// frameImageRefs 取出帧里内联图片的来源（没有或格式不对的为空串），与 images 一一对应。
func frameImageRefs(frame []byte) []string {
	var f struct {
		Images []struct {
			Ref string `json:"orynRef"`
		} `json:"images"`
	}
	if !bytes.Contains(frame, []byte(`"images"`)) || json.Unmarshal(frame, &f) != nil {
		return nil
	}
	out := make([]string, len(f.Images))
	for i, img := range f.Images {
		if withheldRefRE.MatchString(img.Ref) {
			out[i] = img.Ref
		}
	}
	return out
}

func imageRefs(images []apigen.ImageContent) []string {
	var out []string
	for _, img := range images {
		if img.OrynRef != nil && withheldRefRE.MatchString(*img.OrynRef) {
			out = append(out, *img.OrynRef)
		}
	}
	return out
}

func known(refs []string) []string {
	return slices.DeleteFunc(slices.Clone(refs), func(r string) bool { return r == "" })
}

// withoutImageRefs 去掉内联图片上的 orynRef：omp 不认识它。
func withoutImageRefs(frame []byte) []byte {
	if !bytes.Contains(frame, []byte(`"`+imageRefKey+`"`)) {
		return frame
	}
	var m map[string]json.RawMessage
	var images []map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil || json.Unmarshal(m["images"], &images) != nil {
		return frame
	}
	for _, img := range images {
		delete(img, imageRefKey)
	}
	m["images"], _ = json.Marshal(images)
	out, _ := json.Marshal(m)
	return out
}

// withImageRefs 把来源写回内联图片；个数对不上时不动。
func withImageRefs(frame []byte, refs []string) []byte {
	var f struct {
		Images []map[string]json.RawMessage `json:"images"`
	}
	if json.Unmarshal(frame, &f) != nil || len(f.Images) != len(refs) {
		return frame
	}
	for i, ref := range refs {
		f.Images[i][imageRefKey], _ = json.Marshal(ref)
	}
	out, err := setFrameKeys(frame, map[string]any{"images": f.Images})
	if err != nil {
		return frame
	}
	return out
}

// deliverSendable 投递 ids 里可以发送的附件，返回要追加到消息末尾的附件块与没有发送的 ref。投递途中又有打码时重来，返回时
// 附件块里没有不可发送的。查不出记录时返回错误，调用方按全部来源不明处理。
func (s *Service) deliverSendable(ctx context.Context, t *thread, ids, refs []string, wait time.Duration) (text string, held []string, err error) {
	all := slices.Concat(ids, known(refs))
	for range len(all) + 2 {
		if held, err = s.st.Q.ListWithheldAmong(ctx, all); err != nil {
			return "", nil, err
		}
		rest := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(held, id) })
		text = ""
		if len(rest) > 0 {
			text, err = s.deliverAttachments(ctx, t, rest, wait)
		}
		var te *Error
		if err != nil && (!errors.As(asThreadErr(err), &te) || te.Code != CodeAttachmentWithheld) {
			return "", held, err
		}
		again, aerr := s.st.Q.ListWithheldAmong(ctx, all)
		if aerr != nil {
			return "", held, aerr
		}
		if err == nil && !slices.ContainsFunc(again, func(r string) bool { return !slices.Contains(held, r) }) {
			return text, held, nil
		}
	}
	return "", held, err
}

var frameRefRE = regexp.MustCompile(`\[(Image|Attachment) #([1-9]\d*)(\]|:)`)

// dropHeld 从帧里去掉不可发送的内联图片，把正文里 [Image #n]、[Attachment #n: 名字] 的编号对到剩下的，返回新的帧与写进消息
// 的说明。ids 是消息带的附件；unknown 为真表示查不出记录，全部内联图片都去掉。没有去掉任何东西时说明为空。
func (s *Service) dropHeld(ctx context.Context, frame []byte, ids, refs, held []string, unknown bool) ([]byte, string) {
	if len(held) == 0 && !unknown {
		return frame, ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return frame, "" // 帧在受理时已校验过
	}
	var images []json.RawMessage
	_ = json.Unmarshal(m["images"], &images)
	names := map[string]string{}
	for _, ref := range held {
		names[ref] = s.heldName(ctx, ref)
	}
	zh := s.ownerLanguage(ctx) != apigen.En
	pick := func(cn, en string) string {
		if zh {
			return cn
		}
		return en
	}
	// 编号 → 新编号；0 = 没有发送
	renumber := func(n int, dropped func(i int) bool) []int {
		out, next := make([]int, n), 0
		for i := range out {
			if !dropped(i) {
				next++
				out[i] = next
			}
		}
		return out
	}
	var unsure []string
	imageNo := renumber(len(images), func(i int) bool {
		if unknown || i >= len(refs) || refs[i] == "" {
			unsure = append(unsure, strconv.Itoa(i+1))
			return true
		}
		return slices.Contains(held, refs[i])
	})
	fileNo := renumber(len(ids), func(i int) bool { return slices.Contains(held, ids[i]) })
	kept := []json.RawMessage{}
	for i, img := range images {
		if imageNo[i] > 0 {
			kept = append(kept, img)
		}
	}
	delete(m, "images")
	if len(kept) > 0 {
		m["images"], _ = json.Marshal(kept)
	}
	var msg string
	_ = json.Unmarshal(m["message"], &msg)
	msg = frameRefRE.ReplaceAllStringFunc(msg, func(tok string) string {
		p := frameRefRE.FindStringSubmatch(tok)
		n, _ := strconv.Atoi(p[2])
		at, isImage := fileNo, p[1] == "Image"
		if isImage {
			at = imageNo
		}
		if n > len(at) || isImage != (p[3] == "]") {
			return tok
		}
		if at[n-1] > 0 {
			return fmt.Sprintf("[%s #%d%s", p[1], at[n-1], p[3])
		}
		if !isImage {
			return pick("[未发送的附件：", "[Attachment not sent:")
		}
		if n <= len(refs) && names[refs[n-1]] != "" {
			return pick("[未发送的图片：", "[Image not sent: ") + names[refs[n-1]] + "]"
		}
		return pick("[未发送的图片]", "[Image not sent]")
	})
	m["message"], _ = json.Marshal(msg)
	out, err := json.Marshal(m)
	if err != nil {
		return frame, ""
	}

	var lines []string
	seen := map[string]bool{}
	for _, ref := range held {
		if name := names[ref]; !seen[name] {
			seen[name] = true
			lines = append(lines, "- "+name+pick("：没有包含这张图的全部打码，可能露出要遮住的内容", ": doesn't include every redaction of this image, so it may show what was meant to be hidden"))
		}
	}
	if len(unsure) > 0 {
		lines = append(lines, fmt.Sprintf(pick("- 第 %s 张图片：认不出它是哪个附件，无法确认有没有遮住", "- image %s: can't tell which attachment it is, so it may not be redacted"), strings.Join(unsure, pick("、", ", "))))
	}
	return out, pick("有图片没有随这条消息发送：\n", "Some images were not sent with this message:\n") + strings.Join(lines, "\n") +
		pick("\n其余内容照常发送。要补发，请重新添加图片、遮住该遮的地方，再发一条消息。",
			"\nEverything else was sent. To send them, add the images again, redact what should be hidden, and send another message.")
}

// heldName 是主人认得出的文件名；附件已删除、只有条目 key 时从来源记录里找。
func (s *Service) heldName(ctx context.Context, ref string) string {
	w := withheldWriter{q: s.st.Q}
	if name, err := w.fileName(ctx, ref); err == nil && name != "" {
		return name
	}
	if edges, err := s.st.Q.ListLineageOfRef(ctx, ref); err == nil {
		for _, e := range edges {
			if e.Name != "" && (e.Child == ref || e.Kind == lineageSame) {
				return e.Name
			}
		}
	}
	if isContentRef(ref) {
		return "image"
	}
	return ref
}

// deliverRemaining 投递没有发起方可以报错的消息，返回最终的帧、要告诉主人的说明与投递失败的原因（都可能为空）。
func (s *Service) deliverRemaining(ctx context.Context, t *thread, frame []byte, ids []string, wait time.Duration) (final []byte, note, reason string, err error) {
	refs := frameImageRefs(frame)
	text, held, err := s.deliverSendable(ctx, t, ids, refs, wait)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", err
		}
		reason = "attachment delivery failed: " + err.Error()
		slog.Warn("threads: 附件投递失败", "thread", t.id, "err", err)
		text = "\n\n[Oryn: " + reason + "]"
	}
	// 投递失败的原因可能正是查不出记录，再查一次；仍查不出就当作来源不明
	unknown := false
	if err != nil {
		now, herr := s.st.Q.ListWithheldAmong(ctx, slices.Concat(ids, known(refs)))
		held, unknown = now, herr != nil
	}
	final, note = s.dropHeld(ctx, frame, ids, refs, held, unknown)
	if note != "" {
		text = "\n\n[Oryn: " + note + "]" + text
	}
	if f, aerr := appendMessage(final, text); aerr == nil {
		final = f
	}
	return final, note, reason, nil
}

// blockPathRE 认出附件块里的一行：线程附件是绝对路径，文件库文件以 ~/ 开头。
var blockPathRE = regexp.MustCompile(`(?m)^- (~?/.*/((?:att|afl)_[0-9A-Z]{26})/[^/\n]+) \([^\n]*\)\n`)

// blockRefs 是消息末尾附件块里列出的附件与文件库文件 id。
func blockRefs(msg string) []string {
	_, block, ok := cutAttachmentBlock(msg)
	if !ok {
		return nil
	}
	var out []string
	for _, m := range blockPathRE.FindAllStringSubmatch(block, -1) {
		out = append(out, m[2])
	}
	return out
}

// cutAttachmentBlock 拆开正文与末尾的附件块（控制面追加的，总在消息最后）。
func cutAttachmentBlock(msg string) (text, block string, ok bool) {
	i := strings.LastIndex(msg, attachmentBlockHead)
	if i < 0 || !strings.HasSuffix(strings.TrimSpace(msg), "</oryn-attachments>") {
		return msg, "", false
	}
	return strings.TrimRight(msg[:i], "\n"), msg[i:], true
}

func frameText(frame []byte) string {
	var m struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(frame, &m)
	return m.Message
}

// stripHeld 从已经带着附件块的帧里去掉不可发送的附件与内联图片，返回新的帧与说明；held 之外的照常。
func (s *Service) stripHeld(ctx context.Context, frame []byte, held []string, unknown bool) ([]byte, string) {
	text, block, _ := cutAttachmentBlock(frameText(frame))
	ids := blockRefs(frameText(frame))
	bare, err := setFrameKeys(frame, map[string]any{"message": text})
	if err != nil {
		return frame, ""
	}
	out, note := s.dropHeld(ctx, bare, ids, frameImageRefs(frame), held, unknown)
	tail := ""
	if note != "" {
		tail = "\n\n[Oryn: " + note + "]"
	}
	rest := blockPathRE.ReplaceAllStringFunc(block, func(line string) string {
		if slices.Contains(held, blockPathRE.FindStringSubmatch(line)[2]) {
			return ""
		}
		return line
	})
	if blockPathRE.MatchString(rest) {
		tail += "\n\n" + rest
	}
	if f, err := appendMessage(out, tail); err == nil {
		out = f
	}
	return out, note
}

// recheckLocked 在消息写进 agent 流的那一刻重新判定。返回要发送的帧；有发起方可以报错的返回错误，不发送。调用方持有 t.mu。
func (s *Service) recheckLocked(t *thread, typ string, frame []byte, p *pendingCmd) ([]byte, error) {
	if !attachmentCommands[typ] { // 旁路提问也能带图，不进排队区、没有附件块：不能发就整条退回
		refs := known(frameImageRefs(frame))
		if len(refs) == 0 {
			return frame, nil
		}
		held, err := s.st.Q.ListWithheldAmong(context.Background(), refs)
		if err == nil && len(held) > 0 {
			err = attachmentRefsError(CodeAttachmentWithheld, "not sent: an image in this message was redacted before it reached the agent", held)
		}
		return frame, err
	}
	if p != nil && len(p.imageRefs) > 0 { // 没写出去、重新下发的
		frame = withImageRefs(frame, p.imageRefs)
	}
	images := frameImageRefs(frame)
	refs := slices.Concat(blockRefs(frameText(frame)), known(images))
	ctx := context.Background()
	if len(refs) == 0 && len(images) == 0 {
		if typ == "steer_subagent" {
			return s.noteSteerLocked(ctx, t, frame, nil, nil, p)
		}
		return frame, nil
	}
	held, err := s.st.Q.ListWithheldAmong(ctx, refs)
	if err != nil || len(held) > 0 {
		s.revokeDelivered(t.id, t.orbID, held)
		if p != nil && !p.unattended {
			if err == nil {
				err = attachmentRefsError(CodeAttachmentWithheld, "not sent: an image in this message was redacted before it reached the agent", held)
			}
			return nil, err
		}
		if err != nil {
			held = refs // 查不出记录：都不交出去
		}
		var note string
		frame, note = s.stripHeld(ctx, frame, held, err != nil)
		s.warnOwner(t.id, note)
		refs = slices.DeleteFunc(refs, func(r string) bool { return slices.Contains(held, r) })
		images = frameImageRefs(frame)
	}
	if p != nil {
		p.imageRefs = images
	}
	if s.beforeNote != nil {
		s.beforeNote()
	}
	if typ == "steer_subagent" { // 它不进主会话的队列
		return s.noteSteerLocked(ctx, t, frame, refs, images, p)
	}
	return frame, s.noteSentLocked(ctx, t, frame, images, refs, p)
}

func (s *Service) warnOwner(threadID, note string) {
	if note == "" {
		return
	}
	notice, _ := json.Marshal(map[string]string{"type": "notice", "level": "warning", "message": note, "source": "oryn"})
	s.out().Frame(threadID, notice)
}

// revokeDelivered 删掉已经投递到 orb、但没有随消息交出去的副本：不留在 agent 读得到的地方。之后主人确认再发时会重新投递。
func (s *Service) revokeDelivered(threadID, orbID string, held []string) {
	ids := slices.DeleteFunc(slices.Clone(held), func(r string) bool { return !isAttachmentRef(r) })
	if s.attach == nil || orbID == "" || len(ids) == 0 {
		return
	}
	s.go_(func(ctx context.Context) { s.attach.Revoke(ctx, orbID, threadID, ids) })
}

// recallWithheld 在不可发送记录变化之后，撤回线程的 agent 已经收下、模型还没读到的消息：去掉不可发送的附件，其余重新排队。
// 模型已经读到的收不回来。
func (s *Service) recallWithheld(threadID string) {
	if threadID == HomeComposerID {
		return
	}
	s.mu.Lock()
	t := s.threads[threadID]
	s.mu.Unlock()
	if t == nil {
		if rows, err := s.st.Q.ListSentImages(context.Background(), threadID); err != nil || len(rows) == 0 {
			return // 没有 agent 收下过的消息
		}
		var err error
		if t, err = s.get(context.Background(), threadID); err != nil {
			slog.Warn("threads: 读取要撤回消息的线程失败", "thread", threadID, "err", err)
			return
		}
	}
	t.mu.Lock()
	// 登记已经提交、又拿到了 t.mu：更早通过检查的消息都已落盘，之后的都看得到登记
	s.judgeSentLocked(context.Background(), t, false)
	ready := t.agentReady() && s.orbState(t.orbID) == orbStateReady
	pending := ready
	// 给子 agent 的不在主会话的队列里
	if sent, err := s.sentMessages(context.Background(), t.id); err == nil && t.settled &&
		!slices.ContainsFunc(sent, func(m sentMessage) bool { return m.Agent == "" && m.Outcome == recallPending }) {
		pending = false
	}
	t.mu.Unlock()
	s.go_(func(ctx context.Context) {
		s.revokeSteered(ctx, t)
		if !ready { // 就绪时再撤（recallFirstLocked）
			return
		}
		t.recallMu.Lock()
		defer t.recallMu.Unlock()
		if pending {
			s.recallQueued(ctx, t)
		}
		s.recallSteers(ctx, t)
	})
}

type coreQueued struct {
	ID     string            `json:"id"`
	Text   string            `json:"text"`
	Images []json.RawMessage `json:"images"`
}

// recallFirstLocked 在 agent 就绪、放行排队的命令之前补一次撤回：断连、控制面重启期间打的码那时撤不回 Core 里排着的消息。返回真时
// 命令先排着，撤回完由它下发。没有打码记录的线程不必问。调用方持有 t.mu 且 agent 就绪。
func (s *Service) recallFirstLocked(ctx context.Context, t *thread) bool {
	if t.recalling {
		return true // 换了流：正在进行的那次会对着新的再来一遍
	}
	if !s.hasRedactions(ctx, t.id) {
		return false
	}
	t.recalling = s.go_(func(ctx context.Context) {
		s.revokeSteered(ctx, t)
		for done := false; !done; {
			t.mu.Lock()
			agent := t.agent
			t.mu.Unlock()
			t.recallMu.Lock()
			cctx, cancel := context.WithTimeout(ctx, recallFirstTimeout)
			s.recallQueued(cctx, t)
			s.recallSteers(cctx, t)
			cancel()
			t.recallMu.Unlock()
			t.mu.Lock()
			if done = t.agent == agent || !t.agentReady(); done {
				t.recalling = false
				if t.agentReady() && !t.stopping {
					s.dispatchReadyLocked(ctx, t)
				}
			}
			t.mu.Unlock()
		}
	})
	return t.recalling
}

// hasRedactions 报告线程有没有不可发送的记录，或没补发完的撤回；查不出时当作有。
func (s *Service) hasRedactions(ctx context.Context, threadID string) bool {
	marks, err := s.st.Q.ListWithheldMarks(ctx, threadID)
	if err != nil || len(marks) > 0 {
		return true
	}
	rows, err := s.st.Q.ListRecalledMessages(ctx, threadID)
	return err != nil || len(rows) > 0
}

// recheckQueueLocked 在 Core 的排队区变化时重新判定：受理之后它还要先处理图片，打码那一刻可能还没排进去、列不出来。
// 调用方持有 t.mu。
func (s *Service) recheckQueueLocked(ctx context.Context, t *thread, frame []byte) {
	if !bytes.Contains(frame, []byte(`"images"`)) && !bytes.Contains(frame, []byte("oryn-attachments")) || !s.hasRedactions(ctx, t.id) {
		return
	}
	s.go_(func(ctx context.Context) {
		t.recallMu.Lock()
		defer t.recallMu.Unlock()
		s.recallQueued(ctx, t)
	})
}

// recallCall 是撤回途中问 Core 的一步，不等 t.recalling；proc 非空时只问这个 Core 进程。
func (s *Service) recallCall(ctx context.Context, t *thread, frame []byte, proc string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err // 正在退出：不再写出去，留给下次就绪
	}
	_, data, err := s.callWith(ctx, t, frame, &pendingCmd{recall: true, proc: proc})
	return data, err
}

func (s *Service) recallQueued(ctx context.Context, t *thread) {
	t.mu.Lock()
	proc := t.rxProc
	t.mu.Unlock()
	data, err := s.recallAsk(ctx, t, []byte(`{"type":"get_queue"}`), proc)
	if err != nil {
		slog.Warn("threads: 读取 agent 的排队消息失败", "thread", t.id, "err", err)
		return
	}
	var q struct {
		Steering []coreQueued `json:"steering"`
		FollowUp []coreQueued `json:"followUp"`
	}
	if json.Unmarshal(data, &q) != nil {
		return
	}
	skip := s.resumeRecalled(ctx, t, proc)
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取写给 agent 的消息失败", "thread", t.id, "err", err) // 按没有记录处理：认不出的图都去掉
	}
	var all []string
	for _, m := range sent {
		all = append(all, m.refs...)
	}
	for _, e := range slices.Concat(q.Steering, q.FollowUp) {
		all = append(all, blockRefs(e.Text)...)
	}
	held, err := s.st.Q.ListWithheldAmong(ctx, all)
	if err != nil {
		slog.Warn("threads: 重新判定排队中的消息失败", "thread", t.id, "err", err)
		held = all // 查不出记录：都先撤下
	}
	marks, err := s.st.Q.ListWithheldMarks(ctx, t.id)
	if err == nil && len(marks) == 0 {
		return
	}
	for _, lane := range []struct {
		behavior string
		items    []coreQueued
	}{{"steer", q.Steering}, {"followUp", q.FollowUp}} {
		for _, e := range lane.items {
			if slices.Contains(skip, e.ID) {
				continue
			}
			s.recallOne(ctx, t, lane.behavior, proc, e, sent, held)
		}
	}
}

// recallOne 撤回一条排队消息：带着不可发送的附件，或有内联图片、却分不清发出的是哪一条（控制面重启过，或有几条正文相同、图不同）。
func (s *Service) recallOne(ctx context.Context, t *thread, behavior, proc string, e coreQueued, sent []sentMessage, held []string) {
	refs := blockRefs(e.Text)
	images := make([]string, len(e.Images))
	from := slices.DeleteFunc(slices.Clone(sent), func(m sentMessage) bool { return m.Agent != "" || m.Proc != proc || m.QueueID != e.ID })
	if len(from) == 0 { // 没见到它排进去的推送：按正文认，正文里的附件路径带着附件 id
		from = slices.DeleteFunc(candidates(sent, proc, e.Text, len(e.Images)), func(m sentMessage) bool { return m.QueueID != "" })
	}
	isHeld := func(r string) bool { return slices.Contains(held, r) }
	// 正文与图片数相同、图不同的有好几条：分不出是哪一条，其中有不可发送的就当作来源不明，不套用某一条的身份
	same := !slices.ContainsFunc(from, func(m sentMessage) bool { return !slices.Equal(m.imageRefs, from[0].imageRefs) })
	unclear := len(e.Images) > 0 && len(from) > 0 && !same && slices.ContainsFunc(from, func(m sentMessage) bool { return slices.ContainsFunc(m.refs, isHeld) })
	if len(from) > 0 && same {
		refs = append(refs, from[0].refs...)
		sums := from[0].hashes
		if len(sums) == 0 || slices.Equal(sums, imageSums(e.Images)) {
			copy(images, from[0].imageRefs)
		}
	}
	for i, raw := range e.Images { // 还不知道是哪个附件的，看内容；不按附件块的顺序猜
		var img apigen.ImageContent
		if images[i] != "" || json.Unmarshal(raw, &img) != nil {
			continue
		}
		if ref, err := s.identifyImage(ctx, t.id, img.Data); err == nil && ref != "" {
			images[i] = ref
			refs = append(refs, ref)
			if more, err := s.st.Q.ListWithheldAmong(ctx, []string{ref}); err != nil || len(more) > 0 {
				held = append(slices.Clone(held), ref)
			}
		}
	}
	// 没有登记（升级前发出的）又认不出内容的：可能就是打了码的那张
	unclear = unclear || len(from) == 0 && slices.Contains(images, "")
	if !unclear && !slices.ContainsFunc(refs, isHeld) {
		return
	}
	imgs := make([]map[string]json.RawMessage, 0, len(e.Images))
	for i, raw := range e.Images {
		var img map[string]json.RawMessage
		if json.Unmarshal(raw, &img) != nil {
			img = map[string]json.RawMessage{}
		}
		img[imageRefKey], _ = json.Marshal(images[i])
		imgs = append(imgs, img)
	}
	// prompt 带 streamingBehavior：回合还在跑就排队，刚好结束就开新回合
	m := map[string]any{"type": "prompt", "message": e.Text, "streamingBehavior": behavior}
	if len(imgs) > 0 {
		m["images"] = imgs
	}
	frame, _ := json.Marshal(m)
	mine := slices.DeleteFunc(slices.Clone(held), func(r string) bool { return !slices.Contains(refs, r) })
	out, note := s.stripHeld(ctx, frame, mine, unclear)
	p := &pendingCmd{cmdType: "prompt", unattended: true, recall: true, recallKey: ids.New("rcl")}
	// 几条的来源不一致时按主人的消息算：协调者不会因此误停主人的回合
	if len(from) > 0 && !slices.ContainsFunc(from, func(m sentMessage) bool { return m.Origin != from[0].Origin || m.Source != from[0].Source }) {
		p.origin, p.source = cmdOrigin(from[0].Origin), inputSource(from[0].Source)
	}
	out, err := setFrameKeys(out, map[string]any{"orynKey": p.recallKey})
	if err == nil {
		err = s.st.Q.InsertRecalledMessage(ctx, db.InsertRecalledMessageParams{Key: p.recallKey, ThreadID: t.id, QueueID: e.ID, Proc: proc, Message: e.Text, Frame: out, CreatedAt: s.now()})
	}
	if err != nil {
		slog.Warn("threads: 记录要撤回的消息失败", "thread", t.id, "err", err)
		if ctx.Err() != nil {
			return // 正在退出：下次就绪再撤
		}
		// 照样撤回：没遮的图送出去的代价更大
	}
	if err := s.removeQueued(ctx, t, e.ID, proc, p.recallKey); err != nil {
		slog.Warn("threads: 排队中的消息没能撤回", "thread", t.id, "err", err)
		if !answerLost(err) && !agentGone(err) { // 模型刚好读到了它：收不回来。不知道结果的留着记录，就绪时再处理（resumeRecalled）
			s.dropRecalled(p.recallKey)
		}
		return
	}
	if len(from) > 0 && (same || from[0].QueueID == e.ID) { // Core 答复已经移走：不会再读到
		s.forgetSent(ctx, t.id, from[0].Key)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s.revokeDelivered(t.id, t.orbID, mine)
	s.warnOwner(t.id, note)
	s.resendRecalledLocked(t, out, p)
}

// removeQueued 从 Core 的排队区移走一条。同一个 key 在一个 Core 进程里只执行一次、每次得到同一份应答，应答丢了可以放心再问。
func (s *Service) removeQueued(ctx context.Context, t *thread, id, proc, key string) error {
	frame, _ := json.Marshal(map[string]string{"type": "queue_remove", "queueId": id, "orynKey": key + "-rm"})
	if _, err := s.recallAsk(ctx, t, frame, proc); err != nil {
		return err
	}
	if err := s.st.Q.MarkRecalledMessageRemoved(context.WithoutCancel(ctx), db.MarkRecalledMessageRemovedParams{Key: key, Removed: 1}); err != nil {
		slog.Warn("threads: 记录消息已移走失败", "thread", t.id, "err", err)
	}
	return nil
}

// recallAsk 问到有应答为止。
func (s *Service) recallAsk(ctx context.Context, t *thread, frame []byte, proc string) (json.RawMessage, error) {
	for {
		once, stop := context.WithTimeout(ctx, recallAskTimeout)
		data, err := s.recallCall(once, t, frame, proc)
		stop()
		if err == nil || !answerLost(err) || ctx.Err() != nil {
			return data, err
		}
	}
}

// agentGone 报告命令因为 agent 进程已经退出而没有结果。
func agentGone(err error) bool {
	var e *Error
	return errors.As(err, &e) && (strings.HasSuffix(e.Message, undeliveredError) || strings.HasSuffix(e.Message, agentExitedReason))
}

// answerLost 报告命令可能执行过、只是应答没有回来：流断开丢了帧，或等得太久。
func answerLost(err error) bool {
	var e *Error
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &e) && (e.Code == "timeout" || strings.HasSuffix(e.Message, framesLostReason))
}

// resendRecalledLocked 重新下发撤回的消息，被受理（或明确被拒绝）后删掉记录。调用方持有 t.mu。
func (s *Service) resendRecalledLocked(t *thread, frame []byte, p *pendingCmd) {
	p.beforeSend = func(t *thread, _ []byte) {
		if err := s.st.Q.MarkRecalledMessageRemoved(context.Background(), db.MarkRecalledMessageRemovedParams{Key: p.recallKey, Removed: 2}); err != nil {
			slog.Warn("threads: 记录撤回的消息已补发失败", "thread", t.id, "err", err)
		}
	}
	p.after = func(_ *thread, env omprpc.Envelope, _ json.RawMessage) {
		if undelivered(env) { // 确定没有执行过
			if err := s.st.Q.MarkRecalledMessageRemoved(context.Background(), db.MarkRecalledMessageRemovedParams{Key: p.recallKey, Removed: 1}); err != nil {
				slog.Warn("threads: 记录撤回的消息没有补发失败", "err", err)
			}
		}
		if !undelivered(env) && !strings.HasSuffix(env.ErrorText(), agentExitedReason) && env.ErrorText() != framesLostReason { // 应答没回来的留着：带同一个 key 再发不会重复执行
			s.dropRecalled(p.recallKey)
		}
	}
	if err := s.enqueueLocked(t, frame, p); err != nil {
		if agentGone(err) {
			return // 记录还在，下次就绪时补发
		}
		slog.Warn("threads: 撤回的消息没能重新排队", "thread", t.id, "err", err)
		notice, _ := json.Marshal(map[string]string{"type": "notice", "level": "error", "message": err.Error(), "source": "oryn"})
		s.out().Frame(t.id, notice)
	}
}

// recallUnknownNotice 说明撤回到一半时 agent 重启、结果无从确认的消息。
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

func (s *Service) dropRecalled(key string) {
	if err := s.st.Q.DeleteRecalledMessage(context.Background(), key); err != nil {
		slog.Warn("threads: 删除撤回的消息记录失败", "err", err)
	}
}

// resumeRecalled 接着做上次没做完的撤回（控制面中途退出、应答没有回来）：再问一次移走了没有，移走了的重发。返回还没有结果的
// queue id，这一次不要再动它们。
func (s *Service) resumeRecalled(ctx context.Context, t *thread, proc string) (skip []string) {
	rows, err := s.st.Q.ListRecalledMessages(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取撤回的消息失败", "thread", t.id, "err", err)
		return nil
	}
	for _, r := range rows {
		t.mu.Lock()
		inFlight := false
		for _, p := range t.pending {
			inFlight = inFlight || p.recallKey == r.Key
		}
		t.mu.Unlock()
		if inFlight {
			continue
		}
		if r.Removed != 1 && r.Proc != proc {
			// 换了 Core 进程：旧队列没有了，那条读没读到无从知道。不重发（会重复），也不能按旧编号去动新队列
			s.dropRecalled(r.Key)
			s.warnOwner(t.id, s.recallUnknownNotice(ctx, r.Message))
			continue
		}
		var err error
		if r.Removed == 0 {
			err = s.removeQueued(ctx, t, r.QueueID, proc, r.Key)
		}
		if err != nil && (answerLost(err) || agentGone(err)) {
			skip = append(skip, r.QueueID)
			continue
		}
		if err != nil { // 当时没撤成，模型已经读到了
			slog.Info("threads: 上次的撤回没有成功", "thread", t.id, "err", err)
			s.dropRecalled(r.Key)
			continue
		}
		if sent, err := s.sentMessages(ctx, t.id); err == nil {
			for _, m := range sent {
				if m.Agent == "" && m.Proc == r.Proc && m.QueueID == r.QueueID && m.Taken == 0 {
					s.forgetSent(ctx, t.id, m.Key)
				}
			}
		}
		if r.Proc != proc { // 收下它的进程已经不在：不自动发给新的，由主人决定
			if s.returnToComposer(ctx, t.id, r.Message, frameImageRefs(r.Frame), returnedMain) {
				s.tellReturned(ctx, t.id, returnedMain)
				s.dropRecalled(r.Key)
			}
			continue
		}
		skip = append(skip, r.QueueID)
		t.mu.Lock()
		s.resendRecalledLocked(t, r.Frame, &pendingCmd{cmdType: "prompt", unattended: true, recall: true, recallKey: r.Key})
		t.mu.Unlock()
	}
	return skip
}
