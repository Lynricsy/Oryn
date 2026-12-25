package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 没有送达、又不能补发的消息（T28）：收下它的会话已经不在（Core 进程换了、子 agent 结束或同名重建），自动发给新的会话会把主人没打算给它的
// 内容送过去。正文与没有被禁的附件作为一份冲突副本放在输入框上方，由主人取回、复制或丢弃。

// returnedDevice 是这种冲突副本的设备 id 前缀，之后是收件人：前端据此说明来由；每条各一份，不受最多几份的限制。
const (
	returnedDevice = "recalled-"
	returnedMain   = "main"
	// unsentDevice 是没送达、或无法确认有没有送达的消息，之后是原因（见 returnReason）。
	unsentDevice = "unsent-"
	// autoCopy 是自动发来的消息的收件人或原因的后缀（ComposerConflict.Auto）。
	autoCopy = "-auto"
)

// returned 是一条要放回输入框的消息。message 可以带附件块，refs 是附件 id 与内联图片的来源。
type returned struct {
	message string
	refs    []string
	device  string // 设备 id 前缀
	to      string
	note    [2]string // 提示：中文、英文
	settle  func(q *db.Queries, copyID string) error
	code    string // 提示带的 code，见 startReturnedNotice
}

// returnToComposer 把撤回的消息放回输入框，返回是否已经落盘。refs 是内联图片的来源；text 可以带附件块。
func (s *Service) returnToComposer(ctx context.Context, threadID, message string, refs []string, to string) bool {
	zh, en := "agent", "agent"
	if to != returnedMain {
		zh, en = "子 agent "+to, "subagent "+to
	}
	err := s.putBack(ctx, threadID, returned{message: message, refs: refs, device: returnedDevice, to: to, note: [2]string{
		"一条带着打码图片的消息已撤回、没有送达：" + zh + " 原来的会话已经结束，没有自动重发。文字和可以发送的附件在输入框上方，可以取回、复制或丢弃。",
		"A message with a redacted image was withdrawn and not delivered: the session of " + en + " it was sent to has ended, so it was not sent again. Its text and the attachments that may be sent are above the message box.",
	}})
	if err != nil {
		slog.Error("threads: 撤回的消息没能放回输入框", "thread", threadID, "err", err)
	}
	return err == nil
}

// putBackTx 把一条没有送达的消息作为冲突副本放到输入框上方，返回草稿的版本；提交后由调用方通知。
func (s *Service) putBackTx(ctx context.Context, w *withheldWriter, threadID string, r returned) (int64, error) {
	q := w.q
	text, _, _ := cutAttachmentBlock(r.message)
	var all []string
	for _, ref := range slices.Concat(blockRefs(r.message), r.refs) {
		if ref != "" && !slices.Contains(all, ref) {
			all = append(all, ref)
		}
	}
	id := ids.New("tcc")
	held, err := q.ListWithheldAmong(ctx, all)
	if err != nil {
		return 0, err
	}
	items := []any{}
	for _, ref := range all {
		if slices.Contains(held, ref) {
			continue
		}
		if a, err := w.access(ctx, ref); err != nil {
			return 0, err
		} else if a != refUsable {
			continue
		}
		item := map[string]any{"key": uuid.NewString(), "restoredTag": r.device + id}
		switch {
		case isAttachmentRef(ref):
			a, err := q.GetAttachment(ctx, ref)
			if err != nil {
				return 0, err
			}
			item["name"], item["size"], item["inline"] = a.Name, a.Size, strings.HasPrefix(a.Mime, "image/")
			item["attachment"] = apigen.Attachment{ID: a.ID, Name: a.Name, Mime: a.Mime, Size: a.Size, Sha256: a.Sha256, CreatedAt: a.CreatedAt, ThreadID: a.ThreadID}
		case isLibraryRef(ref):
			f, err := q.GetAssistantFile(ctx, ref)
			if err != nil {
				return 0, err
			}
			item["name"], item["size"], item["inline"] = f.Name, f.Size, strings.HasPrefix(f.Mime, "image/")
			item["libraryFile"] = apigen.AssistantFile{ID: f.ID, Name: f.Name, Mime: f.Mime, Size: f.Size, Sha256: f.Sha256, CreatedAt: f.CreatedAt, ThreadID: f.ThreadID, Scope: apigen.AssistantFileScope(f.Scope)}
		default: // 没有上传过的内联图没有可以放回的文件
			continue
		}
		items = append(items, item)
	}
	state := ""
	if len(items) > 0 {
		state = sortedJSON(map[string]any{"attachments": items, "tokens": []any{}})
	}
	cur, err := getComposerRow(ctx, q, threadID)
	if err != nil {
		return 0, err
	}
	if err := q.InsertThreadComposerConflict(ctx, db.InsertThreadComposerConflictParams{
		ThreadID: threadID, ID: id, Device: r.device + id + "-" + r.to, Text: strings.TrimSpace(text), State: state, BaseRev: cur.Rev, CreatedAt: s.now(),
	}); err != nil {
		return 0, err
	}
	if r.settle != nil {
		if err := r.settle(q, id); err != nil {
			return 0, err
		}
	}
	return cur.Rev, w.absorbDraft(ctx, state)
}

// putBack 是单独一个事务的 putBackTx，并告诉主人。调用方不能持有线程锁。
func (s *Service) putBack(ctx context.Context, threadID string, r returned) error {
	w := withheldWriter{scope: threadID, now: s.now()}
	rev := int64(0)
	err := s.st.Tx(ctx, func(q *db.Queries) (err error) {
		w.q = q
		rev, err = s.putBackTx(ctx, &w, threadID, r)
		return err
	})
	if err != nil {
		return err
	}
	s.composerSink(threadID, rev, "", ComposerDraftConflict)
	s.notifyWithheld(ctx, &w, "")
	if r.note[0] == "" { // 主人自己取回的，不用再提示
		return nil
	}
	note := r.note[0]
	if s.ownerLanguage(ctx) == apigen.En {
		note = r.note[1]
	}
	s.warnOwnerCode(threadID, note, r.code)
	return nil
}

// sortedJSON 与前端的 stableStringify 编码相同：键按字典序，不转义 HTML 字符。
func sortedJSON(v any) string {
	raw, _ := json.Marshal(v)
	var plain any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&plain)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(plain)
	return strings.TrimSpace(out.String())
}
