package threads

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 写给 agent 的带附件的消息（T28，sent_images）。登记打码与写出消息是两件事，Core 又在另一个进程里：登记之后，更早通过检查的消息可能
// 还在路上、排着队，或者正被模型取走。每条在写出之前落盘，由它给出如实的结果：
//
//   - 检查与落盘在同一段 t.mu 里，登记提交之后才取 t.mu 来看记录：要么检查看得到登记，要么这里看得到消息，没有漏掉的次序；
//   - 打了码的先记为 pending。只有 Core 答复已移走才删掉记录；没排进队列也没写进会话的仍算在途，等它排进去再撤；
//   - 会话里出现了这条消息才算 read；会话静止、进程退出还不知道去向的是 unknown，不说成已撤回。
//
// 结果随输入框的记录给主人看（刷新、换设备都在），看过后清掉正文。

const (
	recallPending = "pending"
	recallRead    = "read"
	recallUnknown = "unknown"
	// recallSeen 是不必再说的：主人看过了，或主人自己从排队里移走了。
	recallSeen = "seen"
	// procGone 是已经退出的 Core 进程。
	procGone = "-"
	// defaultRecallWait 是登记打码的请求等撤回结果多久：之后先答复「正在撤回」，有结果再推送。
	defaultRecallWait = 3 * time.Second
)

// sentMessage 是一条写出的消息。imageRefs 与它的内联图片一一对应（来源不明的为空串），refs 还包括附件块里的文件。
type sentMessage struct {
	db.SentImage
	imageRefs, refs, hashes []string
}

func jsonList(list []string) string {
	if list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return string(b)
}

func (s *Service) sentMessages(ctx context.Context, threadID string) ([]sentMessage, error) {
	rows, err := s.st.Q.ListSentImages(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := make([]sentMessage, len(rows))
	for i, r := range rows {
		out[i].SentImage = r
		_ = json.Unmarshal([]byte(r.ImageRefs), &out[i].imageRefs)
		_ = json.Unmarshal([]byte(r.Refs), &out[i].refs)
		_ = json.Unmarshal([]byte(r.Hashes), &out[i].hashes)
	}
	return out, nil
}

// noteSentLocked 登记一条正要写出的消息；登记不上就不发：之后打码时会漏掉它。调用方持有 t.mu。
func (s *Service) noteSentLocked(ctx context.Context, t *thread, frame []byte, images, refs []string, p *pendingCmd) error {
	key := ids.New("snt")
	if p != nil && p.send != nil {
		if p.send.state != sendQueued {
			return nil // 用同一个键再写一次：agent 可能早已收下第一次的，留着那时的登记才认得出它
		}
		key = sentImagesKey(p.send)
		p.sentKey = key // 上一次没写出去的可能还留着
	}
	if p != nil && p.sentKey != "" { // 没写出去、重新下发的：内容可能又少了几张
		if err := s.st.Q.DeleteSentImages(ctx, p.sentKey); err != nil {
			return err
		}
		p.sentKey = ""
	}
	if len(refs) == 0 && len(images) == 0 {
		return nil
	}
	refs = slices.Clone(refs)
	for i, sum := range frameImageSums(frame) { // 没有附件的图：之后可能从排队条、聊天里直接打码
		if i < len(images) && images[i] == "" {
			ref, err := s.chatImageRef(ctx, t.id, sum)
			if err != nil {
				return err
			}
			refs = append(refs, ref)
		}
	}
	row := db.InsertSentImagesParams{Key: key, ThreadID: t.id, Proc: t.rxProc, Message: strings.TrimSpace(frameText(frame)),
		Refs: jsonList(refs), ImageRefs: jsonList(images), CreatedAt: s.now()}
	if p != nil {
		row.Origin, row.Source = int64(p.origin), int64(p.source)
	}
	if _, err := s.st.Q.InsertSentImages(ctx, row); err != nil {
		return err
	}
	if p != nil {
		p.sentKey = row.Key
	}
	return nil
}

func frameImageSums(frame []byte) []string {
	var f struct {
		Images []json.RawMessage `json:"images"`
	}
	_ = json.Unmarshal(frame, &f)
	return imageSums(f.Images)
}

// imageSums 是各张内联图片字节的 sha256，解不开的为空串。
func imageSums(images []json.RawMessage) []string {
	out := make([]string, len(images))
	for i, raw := range images {
		var img apigen.ImageContent
		if json.Unmarshal(raw, &img) != nil {
			continue
		}
		if b, err := base64.StdEncoding.DecodeString(img.Data); err == nil {
			sum := sha256.Sum256(b)
			out[i] = hex.EncodeToString(sum[:])
		}
	}
	return out
}

// dropSent 删掉没被受理、没写出去的消息的登记：agent 不会读到它。
func (s *Service) dropSent(p *pendingCmd) {
	if p == nil {
		return
	}
	for _, key := range []string{p.sentKey, p.steerKey} {
		if key == "" {
			continue
		}
		if err := s.st.Q.DeleteSentImages(context.Background(), key); err != nil {
			slog.Warn("threads: 删除没受理的消息登记失败", "err", err)
		}
	}
	s.dropSteer(p)
}

// forgetSent 删掉一条确定移走了的消息的登记。
func (s *Service) forgetSent(ctx context.Context, threadID, key string) {
	if err := s.st.Q.DeleteSentImages(context.WithoutCancel(ctx), key); err != nil {
		slog.Warn("threads: 删除已撤回消息的登记失败", "thread", threadID, "err", err)
		return
	}
	s.notifyRecalls(context.WithoutCancel(ctx), threadID)
}

// candidates 是可能就是这条正文的登记。
func candidates(sent []sentMessage, proc, text string, images int) []sentMessage {
	text = strings.TrimSpace(text)
	return slices.DeleteFunc(slices.Clone(sent), func(m sentMessage) bool {
		return m.Agent != "" || m.Proc != proc || m.Taken != 0 || m.Message != text || len(m.imageRefs) != images
	})
}

// bindQueuedLocked 从 Core 推送的排队区记下每条登记的队列 id 与转码之后的图片：之后撤回、重启后都按它认。调用方持有 t.mu。
func (s *Service) bindQueuedLocked(ctx context.Context, t *thread, frame []byte) {
	var q struct {
		Steering []coreQueued `json:"steering"`
		FollowUp []coreQueued `json:"followUp"`
	}
	if !strings.Contains(string(frame), `"images"`) && !strings.Contains(string(frame), attachmentBlockHead[:len("<oryn-attachments>")]) || json.Unmarshal(frame, &q) != nil {
		return
	}
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil || len(sent) == 0 {
		return
	}
	bound := map[string]bool{}
	for _, m := range sent {
		if m.Proc == t.rxProc && m.QueueID != "" {
			bound[m.QueueID] = true
		}
	}
	for _, e := range slices.Concat(q.Steering, q.FollowUp) {
		if bound[e.ID] {
			continue
		}
		free := slices.DeleteFunc(candidates(sent, t.rxProc, e.Text, len(e.Images)), func(m sentMessage) bool { return m.QueueID != "" })
		if len(free) == 0 || len(free) > 1 && slices.ContainsFunc(free, func(m sentMessage) bool { return m.Refs != free[0].Refs || m.ImageRefs != free[0].ImageRefs }) {
			continue // 分不清是哪一条：撤回时按来源不明处理
		}
		m, sums := free[0], imageSums(e.Images)
		for i, sum := range sums {
			if m.imageRefs[i] == "" && sum != "" {
				if ref, err := s.chatImageRef(ctx, t.id, sum); err == nil {
					m.refs = append(m.refs, ref)
				}
			}
		}
		if err := s.st.Q.BindSentImages(ctx, db.BindSentImagesParams{Key: m.Key, QueueID: e.ID, Hashes: jsonList(sums), Refs: jsonList(m.refs)}); err != nil {
			slog.Warn("threads: 记录消息的队列 id 失败", "thread", t.id, "err", err)
			continue
		}
		for i := range sent {
			if sent[i].Key == m.Key {
				sent[i].QueueID = e.ID
			}
		}
	}
}

// noteTakenLocked 处理会话里出现的主人消息：模型读到它了。调用方持有 t.mu。
func (s *Service) noteTakenLocked(ctx context.Context, t *thread, line []byte) {
	var f struct {
		Message json.RawMessage `json:"message"`
	}
	var h struct {
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
	}
	if json.Unmarshal(line, &f) != nil || json.Unmarshal(f.Message, &h) != nil || h.Role != "user" {
		return
	}
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil || len(sent) == 0 {
		return
	}
	images := slices.DeleteFunc(slices.Clone(h.Content), func(b json.RawMessage) bool {
		var c struct {
			Type string `json:"type"`
		}
		return json.Unmarshal(b, &c) != nil || c.Type != "image"
	})
	_, text := messageText(f.Message)
	from := candidates(sent, t.rxProc, text, len(images))
	if len(from) > 1 && slices.ContainsFunc(from, func(m sentMessage) bool { return m.Refs != from[0].Refs }) {
		sums := imageSums(images)
		from = slices.DeleteFunc(from, func(m sentMessage) bool { return !slices.Equal(m.hashes, sums) })
	}
	if len(from) == 0 {
		return
	}
	if err := s.st.Q.MarkSentImagesTaken(ctx, from[0].Key); err != nil {
		slog.Warn("threads: 记录消息已被读到失败", "thread", t.id, "err", err)
		return
	}
	s.judgeSentLocked(ctx, t, false)
}

// judgeSentLocked 按现在的不可发送记录重新给出每条消息的结果；over 为真表示不会再有新的消息去向（会话静止、进程退出）。
// 调用方持有 t.mu。
func (s *Service) judgeSentLocked(ctx context.Context, t *thread, over bool) {
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取写给 agent 的消息失败", "thread", t.id, "err", err)
		return
	}
	steers, err := s.st.Q.ListUnrevokedSubagentSteers(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取给子 agent 的插话失败", "thread", t.id, "err", err)
	}
	var all []string
	for _, m := range sent {
		all = append(all, m.refs...)
	}
	for _, r := range steers {
		all = append(all, steerRefs(r)...)
	}
	if len(all) == 0 {
		return
	}
	held, err := s.st.Q.ListWithheldAmong(ctx, all)
	if err != nil {
		slog.Warn("threads: 重新判定写给 agent 的消息失败", "thread", t.id, "err", err)
		return
	}
	isHeld := func(r string) bool { return slices.Contains(held, r) }
	changed := false
	for _, m := range sent {
		if m.Agent != "" || m.Outcome != "" && m.Outcome != recallPending {
			continue
		}
		next, message := "", m.Message
		if slices.ContainsFunc(m.refs, isHeld) {
			next = recallPending
			if m.Taken != 0 {
				next = recallRead
			} else if over || m.Proc == procGone || t.rxProc != "" && m.Proc != t.rxProc {
				next = recallUnknown
			}
		}
		if next == m.Outcome {
			continue
		}
		if next == recallRead || next == recallUnknown {
			message = messagePreview(m.Message)
		}
		if err := s.st.Q.SetSentImagesOutcome(ctx, db.SetSentImagesOutcomeParams{Key: m.Key, Outcome: next, Message: message}); err != nil {
			slog.Warn("threads: 记录撤回结果失败", "thread", t.id, "err", err)
			continue
		}
		changed = true
	}
	for _, r := range steers { // 给子 agent 的按标识撤回（见 withheld_subagent.go），结果由 settleSteer 更新
		if refs, next := steerRefs(r), steerRecall(r.Outcome); next != "" && slices.ContainsFunc(refs, isHeld) {
			n, err := s.st.Q.InsertSentImages(ctx, db.InsertSentImagesParams{Key: r.Key, ThreadID: t.id, Agent: r.SubagentID, Proc: t.rxProc,
				Message: messagePreview(r.Message), Refs: r.Refs, ImageRefs: r.ImageRefs, Outcome: next, CreatedAt: r.CreatedAt})
			if err != nil {
				slog.Warn("threads: 记录要撤回的插话失败", "thread", t.id, "err", err)
			}
			changed = changed || n > 0
		}
	}
	if changed {
		s.go_(func(ctx context.Context) { s.notifyRecalls(ctx, t.id) })
	}
}

// notifyRecalls 让打开着的输入框重取撤回结果。
func (s *Service) notifyRecalls(ctx context.Context, threadID string) {
	row, err := getComposerRow(ctx, s.st.Q, threadID)
	if err != nil {
		slog.Warn("threads: 读取输入框草稿版本失败", "thread", threadID, "err", err)
		return
	}
	s.composerSink(threadID, row.Rev, "", ComposerDraftWithheld)
}

var frameTokenRE = regexp.MustCompile(`\[(?:Image|Attachment) #\d+(?::[^\]]*)?\]`)

// messagePreview 是消息开头的一小段，不含附件块与图片占位。
func messagePreview(message string) string {
	if text, _, ok := cutAttachmentBlock(message); ok {
		message = text
	}
	message = strings.Join(strings.Fields(frameTokenRE.ReplaceAllString(message, "")), " ")
	if r := []rune(strings.TrimSpace(message)); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return strings.TrimSpace(message)
}

// dropSentLocked 在会话静止时结清登记与落库的正文（outbox.go）：agent 没有排队的消息了。还有已写出、没应答的消息时留着：那是上一轮收尾与它在路上交错，
// 它可能正排着队。调用方持有 t.mu。
func (s *Service) dropSentLocked(ctx context.Context, t *thread) {
	for _, p := range t.pending {
		if p.sent && messageCommands[p.cmdType] {
			return
		}
	}
	s.settleSendsLocked(t)
	s.watchSendsLocked(t)
	s.judgeSentLocked(ctx, t, true)
	if err := s.st.Q.DeleteSettledSentImages(ctx, t.id); err != nil {
		slog.Warn("threads: 清理写给 agent 的消息登记失败", "thread", t.id, "err", err)
	}
}

// orphanSentLocked 处理 Core 进程退出：它的队列没有了，没写进会话的不知道读没读到。调用方持有 t.mu。
func (s *Service) orphanSentLocked(ctx context.Context, t *thread) {
	s.judgeSentLocked(ctx, t, true)
	if err := s.st.Q.OrphanSentImages(ctx, t.id); err != nil {
		slog.Warn("threads: 记录 agent 进程已退出失败", "thread", t.id, "err", err)
	}
}

// awaitRecall 等线程的撤回有结果，最多 s.recallWait；agent 不在线时不等。返回这时的结果。
func (s *Service) awaitRecall(ctx context.Context, threadID string) []apigen.WithheldRecall {
	deadline := time.NewTimer(s.recallWait)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for wait := true; wait; {
		n, err := s.st.Q.CountPendingSentImages(ctx, threadID)
		if err != nil {
			break
		}
		if left, err := s.st.Q.ListWithheldOrbCopies(ctx, threadID); err != nil || n == 0 && len(left) == 0 {
			break
		}
		s.mu.Lock()
		t := s.threads[threadID]
		s.mu.Unlock()
		if t == nil {
			break
		}
		t.mu.Lock()
		wait = t.agentReady()
		t.mu.Unlock()
		if !wait {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			wait = false
		case <-ctx.Done():
			wait = false
		}
	}
	out, err := listRecalls(context.WithoutCancel(ctx), s.st.Q, threadID)
	if err != nil {
		slog.Warn("threads: 读取撤回结果失败", "thread", threadID, "err", err)
	}
	return out
}

// listRecalls 列出没遮的图正在撤回、已经送达、无法确认的消息，以及环境里还没删掉的副本。打码撤销或确认之后不再列出。
func listRecalls(ctx context.Context, q *db.Queries, threadID string) ([]apigen.WithheldRecall, error) {
	out := []apigen.WithheldRecall{}
	rows, err := q.ListRecallImages(ctx, threadID)
	if err != nil {
		return out, err
	}
	copies, err := q.ListOrbCopyStates(ctx, threadID)
	if err != nil {
		return out, err
	}
	states, told := copyStates(copies), map[string]bool{}
	for _, r := range rows {
		if n := len(out); n == 0 || out[n-1].Key != r.Key {
			v := apigen.WithheldRecall{Key: r.Key, Status: apigen.WithheldRecallStatus(r.Outcome), Message: messagePreview(r.Message), Images: []string{}, CreatedAt: r.CreatedAt}
			if r.Agent != "" {
				v.SubagentID = &r.Agent
			}
			out = append(out, v)
		}
		v := &out[len(out)-1]
		if r.Name != "" && !slices.Contains(v.Images, r.Name) {
			v.Images = append(v.Images, r.Name)
		}
		var inline []string
		_ = json.Unmarshal([]byte(r.ImageRefs), &inline)
		// 有认不出是哪个附件的内联图时，当作它就是那张
		v.Inline = v.Inline || slices.Contains(inline, r.Ref) || slices.Contains(inline, "")
		if c := states[r.Ref]; c != "" {
			if v.Copy != nil {
				c = worseCopy(*v.Copy, c)
			}
			v.Copy = &c
			told[r.Ref] = true
		}
	}
	var rest *apigen.WithheldRecall // 没有哪条消息可以写上的：早就读完了的、主人已经收起的
	for _, r := range copies {
		c := states[r.Ref]
		if told[r.Ref] || c == apigen.RecallCopyDeleted {
			continue
		}
		if rest == nil {
			rest = &apigen.WithheldRecall{Key: recallCopies, Status: apigen.RecallStatusCopy, Images: []string{}, CreatedAt: r.DeliveredAt / 1e6, Copy: &c}
		}
		c = worseCopy(*rest.Copy, c)
		rest.Copy = &c
		if r.Name != "" && !slices.Contains(rest.Images, r.Name) {
			rest.Images = append(rest.Images, r.Name)
		}
	}
	if rest != nil {
		out = append(out, *rest)
	}
	return out, nil
}

// DismissRecall 收起一条主人已经看过的撤回结果，清掉留着的正文。
func (s *Service) DismissRecall(ctx context.Context, threadID, key string) error {
	if err := s.checkComposerTarget(ctx, threadID); err != nil {
		return err
	}
	n, err := s.st.Q.DismissSentImages(ctx, db.DismissSentImagesParams{Key: key, ThreadID: threadID})
	if err != nil {
		return err
	}
	if n == 0 {
		return errf(CodeRecallNotFound, "no finished recall "+key)
	}
	s.notifyRecalls(ctx, threadID)
	return nil
}
