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
	unsure := 0
	imageNo := renumber(len(images), func(i int) bool {
		if unknown || i >= len(refs) || refs[i] == "" {
			unsure++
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
	if unsure > 0 {
		lines = append(lines, fmt.Sprintf(pick("- 另有 %d 张图片：无法确认是不是同一张图", "- %d more image(s): could not tell whether they show the same picture"), unsure))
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

var blockPathRE = regexp.MustCompile(`(?m)^- (/.*/((?:att|afl)_[0-9A-Z]{26})/[^/\n]+) \([^\n]*\)\n`)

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

// sentMessage 是写进 agent 流、模型可能还没读到的一条带附件的消息。
type sentMessage struct {
	text      string
	imageRefs []string
	refs      []string
	origin    cmdOrigin
	source    inputSource
}

// recheckLocked 在消息写进 agent 流的那一刻重新判定。返回要发送的帧；有发起方可以报错的返回错误，不发送。调用方持有 t.mu。
func (s *Service) recheckLocked(t *thread, typ string, frame []byte, p *pendingCmd) ([]byte, error) {
	if !attachmentCommands[typ] {
		return frame, nil
	}
	images := frameImageRefs(frame)
	refs := slices.Concat(blockRefs(frameText(frame)), known(images))
	ctx := context.Background()
	if len(refs) == 0 && len(images) == 0 {
		if typ == "steer_subagent" {
			return frame, s.noteSteerLocked(ctx, t, frame, nil, 0, p)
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
	if typ == "steer_subagent" { // 它不进主会话的队列
		return frame, s.noteSteerLocked(ctx, t, frame, refs, len(images), p)
	}
	if len(refs) > 0 || len(images) > 0 {
		m := sentMessage{text: strings.TrimSpace(frameText(frame)), imageRefs: images, refs: refs}
		if p != nil {
			m.origin, m.source = p.origin, p.source
		}
		t.sentRefs = append(t.sentRefs, m)
	}
	return frame, nil
}

// dropSentLocked 在会话静止时清掉 sentRefs：agent 没有排队的消息了。还有已写出、没应答的消息时留着：那是上一轮收尾与它在路上
// 交错，它可能正排着队。
func dropSentLocked(t *thread) {
	for _, p := range t.pending {
		if p.sent && messageCommands[p.cmdType] {
			return
		}
	}
	t.sentRefs = nil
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
		return
	}
	t.mu.Lock()
	pending := t.agentReady() && s.orbState(t.orbID) == orbStateReady && (!t.settled || len(t.sentRefs) > 0)
	t.mu.Unlock()
	s.go_(func(ctx context.Context) {
		s.revokeSteered(ctx, t)
		if pending {
			s.recallQueued(ctx, t)
		}
	})
}

type coreQueued struct {
	ID     string            `json:"id"`
	Text   string            `json:"text"`
	Images []json.RawMessage `json:"images"`
}

func (s *Service) recallQueued(ctx context.Context, t *thread) {
	t.recallMu.Lock()
	defer t.recallMu.Unlock()
	_, data, err := s.call(ctx, t, []byte(`{"type":"get_queue"}`))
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
	t.mu.Lock()
	sent := slices.Clone(t.sentRefs)
	t.mu.Unlock()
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
			s.recallOne(ctx, t, lane.behavior, e, sent, held)
		}
	}
}

// recallOne 撤回一条排队消息：带着不可发送的附件，或有内联图片、却分不清发出的是哪一条（控制面重启过，或有几条正文相同、图不同）。
func (s *Service) recallOne(ctx context.Context, t *thread, behavior string, e coreQueued, sent []sentMessage, held []string) {
	refs := blockRefs(e.Text)
	images := make([]string, len(e.Images))
	from := slices.DeleteFunc(slices.Clone(sent), func(m sentMessage) bool {
		return m.text != strings.TrimSpace(e.Text) || len(m.imageRefs) != len(e.Images)
	})
	isHeld := func(r string) bool { return slices.Contains(held, r) }
	// 正文与图片数相同、图不同的有好几条：分不出是哪一条，其中有不可发送的就当作来源不明，不套用某一条的身份
	same := !slices.ContainsFunc(from, func(m sentMessage) bool { return !slices.Equal(m.imageRefs, from[0].imageRefs) })
	unclear := len(e.Images) > 0 && (len(from) == 0 || !same && slices.ContainsFunc(from, func(m sentMessage) bool { return slices.ContainsFunc(m.refs, isHeld) }))
	if len(from) > 0 && same {
		copy(images, from[0].imageRefs)
		refs = append(refs, from[0].refs...)
	}
	if !unclear && !slices.ContainsFunc(refs, isHeld) {
		return
	}
	remove, _ := json.Marshal(map[string]string{"type": "queue_remove", "queueId": e.ID})
	if _, _, err := s.call(ctx, t, remove); err != nil {
		// 模型刚好读到了它：收不回来
		slog.Warn("threads: 排队中的消息没能撤回", "thread", t.id, "err", err)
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
	p := &pendingCmd{cmdType: "prompt", unattended: true}
	// 几条的来源不一致时按主人的消息算：协调者不会因此误停主人的回合
	if len(from) > 0 && !slices.ContainsFunc(from, func(m sentMessage) bool { return m.origin != from[0].origin || m.source != from[0].source }) {
		p.origin, p.source = from[0].origin, from[0].source
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s.revokeDelivered(t.id, t.orbID, mine)
	s.warnOwner(t.id, note)
	if err := s.enqueueLocked(t, out, p); err != nil {
		slog.Warn("threads: 撤回的消息没能重新排队", "thread", t.id, "err", err)
		notice, _ := json.Marshal(map[string]string{"type": "notice", "level": "error", "message": err.Error(), "source": "oryn"})
		s.out().Frame(t.id, notice)
	}
}
