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

// returnedDevice 是这种冲突副本的设备 id 前缀，之后是收件人：前端据此说明来由；每条各一份，不受每设备一份、最多几份的限制。
const (
	returnedDevice = "recalled-"
	returnedMain   = "main"
)

// returnToComposer 把撤回的消息放回输入框，返回是否已经落盘。refs 是内联图片的来源；text 可以带附件块。
func (s *Service) returnToComposer(ctx context.Context, threadID, message string, refs []string, to string) bool {
	text, _, _ := cutAttachmentBlock(message)
	var all []string
	for _, r := range slices.Concat(blockRefs(message), refs) {
		if r != "" && !slices.Contains(all, r) {
			all = append(all, r)
		}
	}
	id := ids.New("tcc")
	w := withheldWriter{scope: threadID, now: s.now()}
	rev := int64(0)
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		w.q = q
		held, err := q.ListWithheldAmong(ctx, all)
		if err != nil {
			return err
		}
		items := []any{}
		for _, ref := range all {
			if slices.Contains(held, ref) {
				continue
			}
			if a, err := w.access(ctx, ref); err != nil {
				return err
			} else if a != refUsable {
				continue
			}
			item := map[string]any{"key": uuid.NewString(), "restoredTag": returnedDevice + id}
			switch {
			case isAttachmentRef(ref):
				a, err := q.GetAttachment(ctx, ref)
				if err != nil {
					return err
				}
				item["name"], item["size"], item["inline"] = a.Name, a.Size, strings.HasPrefix(a.Mime, "image/")
				item["attachment"] = apigen.Attachment{ID: a.ID, Name: a.Name, Mime: a.Mime, Size: a.Size, Sha256: a.Sha256, CreatedAt: a.CreatedAt, ThreadID: a.ThreadID}
			case isLibraryRef(ref):
				f, err := q.GetAssistantFile(ctx, ref)
				if err != nil {
					return err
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
			return err
		}
		rev = cur.Rev
		if err := q.UpsertThreadComposerConflict(ctx, db.UpsertThreadComposerConflictParams{
			ThreadID: threadID, ID: id, Device: returnedDevice + id + "-" + to, Text: strings.TrimSpace(text), State: state, BaseRev: cur.Rev, CreatedAt: s.now(),
		}); err != nil {
			return err
		}
		return w.absorbDraft(ctx, state)
	})
	if err != nil {
		slog.Error("threads: 撤回的消息没能放回输入框", "thread", threadID, "err", err)
		return false
	}
	s.composerSink(threadID, rev, "", ComposerDraftConflict)
	s.notifyWithheld(ctx, &w, "")
	return true
}

// tellReturned 在对话里说明一条撤回的消息放回了输入框。
func (s *Service) tellReturned(ctx context.Context, threadID, to string) {
	who := "agent"
	if to != returnedMain {
		who = "子 agent " + to
	}
	note := "一条带着打码图片的消息已撤回、没有送达：" + who + " 原来的会话已经结束，没有自动重发。文字和可以发送的附件在输入框上方，可以取回、复制或丢弃。"
	if s.ownerLanguage(ctx) == apigen.En {
		if to != returnedMain {
			who = "subagent " + to
		}
		note = "A message with a redacted image was withdrawn and not delivered: the session of " + who + " it was sent to has ended, so it was not sent again. Its text and the attachments that may be sent are above the message box."
	}
	s.warnOwner(threadID, note)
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
