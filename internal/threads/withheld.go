package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 不可发送的附件（T28）：主人给图片打码后，原图不能再交给 agent，直到主人明确恢复。记录（withheld_attachments）按附件 id
// 存在服务端、与输入框草稿分开：保存草稿、发送、移除附件、处理冲突副本都不清除它。
//
// 把关分两层，都查这份记录、与它属于哪个输入框无关：
//   - 受理时：command（WS 与 REST 的全部消息命令、引导子 agent）、Create、CreateCoordinator、ClaimSpare；
//   - 真正交出时：绑定附件（attachments.Bind，建线程的事务与每次投递都经过它）、绑定文件库文件（libraryBlockTx）、
//     文件库同步进协调宿主的清单、协调者工具取库文件。受理之后才登记的由这一层拦住。
//
// 并发规则：每次打码是一个新标记，恢复只撤销主人当时看得到的那些标记，还有别的标记就仍不可发送；撤销过的标记留有墓碑，
// 迟到或重放的登记（旧草稿、断网重试）不会让它复活。所以一台恢复、另一台又打码时，不论谁先到都是不可发送。

const (
	// CodeAttachmentWithheld 表示消息里有主人打过码、还没恢复的附件（409；Body 为 apigen.AttachmentRefsError）。
	CodeAttachmentWithheld = "attachment_withheld"

	// ComposerDraftWithheld 是不可发送记录变化的推送原因。
	ComposerDraftWithheld = "withheld"

	// maxWithheldRefs / maxWithheldMarks 是一次登记或恢复的上限。
	maxWithheldRefs  = 64
	maxWithheldMarks = 64
)

var (
	withheldRefRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	withheldMarkRE = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,128}$`)
)

// ref 有三种：线程附件 id、文件库文件 id，其余是草稿附件条目的 key（前端生成，形如 att-xxxxxx-1）。
func isAttachmentRef(ref string) bool { return strings.HasPrefix(ref, "att_") }
func isLibraryRef(ref string) bool    { return strings.HasPrefix(ref, "afl_") }

// attachmentRefsError 构造点名附件的错误：refs 只来自请求本身，不带附件名等信息。
func attachmentRefsError(code, msg string, refs []string) *Error {
	e := errf(code, msg)
	e.Body = apigen.AttachmentRefsError{Code: code, Message: msg, AttachmentIds: refs}
	return e
}

// CheckWithheld 查对话 threadID（空 = 新线程）要用的附件 / 文件库文件里有没有不可发送的；有则返回 attachment_withheld 并
// 列出它们。属于别的对话的不在这里点名：它们随后按「不存在」被拒，不透露记录。已删除的附件照样点名（图片的内联副本还能发出）。
func CheckWithheld(ctx context.Context, q *db.Queries, threadID string, refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	hit, err := q.ListWithheldAmong(ctx, refs)
	if err != nil {
		return err
	}
	w := withheldWriter{q: q, scope: threadID}
	named := hit[:0]
	for _, ref := range hit {
		a, err := w.access(ctx, ref)
		if err != nil {
			return err
		}
		if a != refForeign {
			named = append(named, ref)
		}
	}
	if hit = named; len(hit) == 0 {
		return nil
	}
	return attachmentRefsError(CodeAttachmentWithheld,
		"not sent: the original of a redacted image is withheld ("+strings.Join(hit, ", ")+"); remove it, or restore it in the composer first", hit)
}

// withoutWithheldImages 用于附件没投递成、消息仍降级发出时：附件里有不可发送的（或查不出来）就去掉帧里的全部内联图片——
// 图片的内联副本随帧走、不带附件 id，分不出哪张是它的。
func (s *Service) withoutWithheldImages(ctx context.Context, frame []byte, ids []string) []byte {
	if hit, err := s.st.Q.ListWithheldAmong(ctx, ids); err == nil && len(hit) == 0 {
		return frame
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return frame // 帧在受理时已校验过
	}
	delete(m, "images")
	out, _ := json.Marshal(m)
	return out
}

// withheldScope 是记录所属的输入框：线程，或首页（threadID = HomeComposerID，外键列为 NULL）。
func withheldScope(threadID string) *string {
	if threadID == HomeComposerID {
		return nil
	}
	return &threadID
}

// getWithheld 读一个输入框现有的记录。
func getWithheld(ctx context.Context, q *db.Queries, threadID string) (apigen.WithheldAttachments, error) {
	out := apigen.WithheldAttachments{Items: []apigen.WithheldAttachment{}}
	rows, err := q.ListWithheldMarks(ctx, threadID)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if n := len(out.Items); n > 0 && out.Items[n-1].Ref == r.Ref {
			out.Items[n-1].Marks = append(out.Items[n-1].Marks, r.Mark)
			continue
		}
		out.Items = append(out.Items, apigen.WithheldAttachment{Ref: r.Ref, Marks: []string{r.Mark}})
	}
	out.Rev, err = q.GetWithheldRev(ctx)
	return out, err
}

// WithheldInput 是一次登记（release 为假）或恢复。
type WithheldInput struct {
	Refs, Marks []string
	Device      string
	Release     bool
}

func (in WithheldInput) check() error {
	switch {
	case !composerDeviceRE.MatchString(in.Device):
		return errf(CodeInvalidComposerDraft, "device must be 1-64 characters of [A-Za-z0-9_-]")
	case len(in.Refs) == 0 || len(in.Refs) > maxWithheldRefs || slices.ContainsFunc(in.Refs, func(r string) bool { return !withheldRefRE.MatchString(r) }):
		return errf(CodeInvalidComposerDraft, "refs must be 1-64 attachment ids or draft item keys")
	case len(in.Marks) == 0 || len(in.Marks) > maxWithheldMarks || slices.ContainsFunc(in.Marks, func(m string) bool { return !withheldMarkRE.MatchString(m) }):
		return errf(CodeInvalidComposerDraft, "marks must be 1-64 strings of [A-Za-z0-9:_-]")
	}
	return nil
}

// SetWithheld 登记或恢复一个输入框里的不可发送附件，返回之后的记录。返回成功时已落盘。
func (s *Service) SetWithheld(ctx context.Context, threadID string, in WithheldInput) (apigen.WithheldAttachments, error) {
	var out apigen.WithheldAttachments
	if err := s.checkComposerTarget(ctx, threadID); err != nil {
		return out, err
	}
	if err := in.check(); err != nil {
		return out, err
	}
	var changed, library bool
	var draftRev int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		w := withheldWriter{q: q, scope: threadID, now: s.now()}
		var missing []string
		for _, ref := range in.Refs {
			a, err := w.access(ctx, ref)
			if err != nil {
				return err
			}
			if a != refUsable {
				missing = append(missing, ref)
			}
		}
		if len(missing) > 0 {
			return attachmentRefsError("attachment_not_found", "attachment not found: "+strings.Join(missing, ", "), missing)
		}
		for _, ref := range in.Refs {
			if err := w.set(ctx, ref, in.Marks, in.Release); err != nil {
				return err
			}
		}
		if !in.Release {
			states, err := composerStates(ctx, q, threadID)
			if err != nil {
				return err
			}
			if err := w.propagate(ctx, states); err != nil {
				return err
			}
		}
		changed, library = w.changed, w.library
		row, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		draftRev = row.Rev
		out, err = getWithheld(ctx, q, threadID)
		return err
	})
	if err != nil {
		return apigen.WithheldAttachments{}, err
	}
	if changed {
		s.composerSink(threadID, draftRev, in.Device, ComposerDraftWithheld)
	}
	if library {
		s.syncWithheldLibrary(threadID)
	}
	return out, nil
}

// syncWithheldLibrary 在后台把文件库重新同步进协调宿主：上传后、随消息发出前的库文件已经在宿主上，登记后要撤掉。
// 失败只记录：之后每次带文件的消息与 agent 启动都会再同步。
func (s *Service) syncWithheldLibrary(threadID string) {
	if s.lib == nil || threadID == HomeComposerID {
		return
	}
	s.go_(func(ctx context.Context) {
		t, err := s.get(ctx, threadID)
		if err != nil {
			return
		}
		t.mu.Lock()
		orbID := t.orbID
		t.mu.Unlock()
		if err := s.lib.SyncHost(ctx, orbID); err != nil {
			slog.Warn("threads: 同步文件库到协调宿主失败", "thread", threadID, "orb", orbID, "err", err)
		}
	})
}

// withheldWriter 在一个事务里改一个输入框的记录；同一事务的改动共用一个新 rev。
type withheldWriter struct {
	q       *db.Queries
	scope   string
	now     int64
	rev     int64
	changed bool
	// library 为真表示动过文件库文件：协调宿主上的副本要随之撤掉或放回。
	library bool
}

func (w *withheldWriter) set(ctx context.Context, ref string, marks []string, release bool) error {
	if w.rev == 0 {
		cur, err := w.q.GetWithheldRev(ctx)
		if err != nil {
			return err
		}
		w.rev = max(cur+1, w.now)
	}
	for _, m := range marks {
		add := db.AddWithheldMarkParams{Scope: w.scope, ThreadID: withheldScope(w.scope), Ref: ref, Mark: m, Rev: w.rev, Now: w.now}
		var n int64
		var err error
		if release {
			n, err = w.q.ReleaseWithheldMark(ctx, db.ReleaseWithheldMarkParams{Rev: w.rev, Now: w.now, Ref: ref, Mark: m, Scope: w.scope})
			if err == nil {
				err = w.q.AddWithheldTombstone(ctx, db.AddWithheldTombstoneParams(add))
			}
		} else {
			n, err = w.q.AddWithheldMark(ctx, add)
		}
		if err != nil {
			return err
		}
		if n > 0 {
			w.changed = true
			w.library = w.library || isLibraryRef(ref)
		}
	}
	return nil
}

// refAccess 是一个输入框对 ref 的关系。
type refAccess int

const (
	refUsable  refAccess = iota
	refMissing           // 附件或库文件不存在
	refForeign           // 属于别的对话
)

// access 判断这个输入框能不能动 ref：线程附件须已绑定到本线程或还没绑定（首页与新线程只能动没绑定的），库文件须属于本对话、
// 还没有归属或已共享；附件条目的 key 只在本输入框内有意义，总是可以。
func (w *withheldWriter) access(ctx context.Context, ref string) (refAccess, error) {
	var owner *string
	var shared bool
	var err error
	switch {
	case isAttachmentRef(ref):
		var a db.Attachment
		a, err = w.q.GetAttachment(ctx, ref)
		owner = a.ThreadID
	case isLibraryRef(ref):
		var f db.AssistantFile
		f, err = w.q.GetAssistantFile(ctx, ref)
		owner, shared = f.ThreadID, f.Scope == "shared"
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refMissing, nil
	case err != nil:
		return refMissing, err
	case owner == nil || *owner == w.scope || shared:
		return refUsable, nil
	}
	return refForeign, nil
}

// draftItem 是草稿 state 里的一个附件条目，只取与不可发送有关的字段。withheld / supersedes 由旧版页面写入：
// 前者是条目自己的标记，后者是这份打码副本替换掉的原图 key。
type draftItem struct {
	Key        string `json:"key"`
	Attachment struct {
		ID string `json:"id"`
	} `json:"attachment"`
	LibraryFile struct {
		ID string `json:"id"`
	} `json:"libraryFile"`
	Withheld   []string `json:"withheld"`
	Supersedes []string `json:"supersedes"`
}

// draftItems 解出 state 里的附件条目；别的写法（坏数据、将来的格式）当作没有。
func draftItems(state string) []draftItem {
	var st struct {
		Attachments []json.RawMessage `json:"attachments"`
	}
	if state == "" || json.Unmarshal([]byte(state), &st) != nil {
		return nil
	}
	out := make([]draftItem, 0, len(st.Attachments))
	for _, raw := range st.Attachments {
		var it draftItem
		if json.Unmarshal(raw, &it) == nil && withheldRefRE.MatchString(it.Key) {
			out = append(out, it)
		}
	}
	return out
}

// composerStates 是一个输入框的主草稿与全部冲突副本的 state。
func composerStates(ctx context.Context, q *db.Queries, threadID string) ([]string, error) {
	row, err := getComposerRow(ctx, q, threadID)
	if err != nil {
		return nil, err
	}
	d, err := composerDraftFrom(ctx, q, row)
	if err != nil {
		return nil, err
	}
	out := []string{d.State}
	for _, c := range d.Conflicts {
		out = append(out, c.State)
	}
	return out, nil
}

// propagate 把记在条目 key 上的标记补到这些草稿里同 key 条目的附件 id 上：打码时原图可能还没传完、只有 key。
func (w *withheldWriter) propagate(ctx context.Context, states []string) error {
	rows, err := w.q.ListWithheldMarks(ctx, w.scope)
	if err != nil {
		return err
	}
	byKey := map[string][]string{}
	for _, r := range rows {
		if !isAttachmentRef(r.Ref) && !isLibraryRef(r.Ref) {
			byKey[r.Ref] = append(byKey[r.Ref], r.Mark)
		}
	}
	if len(byKey) == 0 {
		return nil
	}
	for _, state := range states {
		for _, it := range draftItems(state) {
			marks := byKey[it.Key]
			if len(marks) == 0 {
				continue
			}
			for _, ref := range []string{it.Attachment.ID, it.LibraryFile.ID} {
				if !isAttachmentRef(ref) && !isLibraryRef(ref) {
					continue
				}
				if a, err := w.access(ctx, ref); err != nil {
					return err
				} else if a != refUsable {
					continue
				}
				if err := w.set(ctx, ref, marks, false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// absorbDraftMarks 在保存草稿（含存成冲突副本）的事务里维护记录：旧版页面写在 state 里的标记并进来，条目 key 上的标记补到
// 附件 id 上。只加不减，也不会让撤销过的标记复活；没打过码的草稿只多一次索引查询。
func (w *withheldWriter) absorbDraftMarks(ctx context.Context, state string) error {
	states := []string{state}
	if strings.Contains(state, `"withheld"`) || strings.Contains(state, `"supersedes"`) {
		for _, it := range draftItems(state) {
			marks := slices.DeleteFunc(it.Withheld, func(m string) bool { return !withheldMarkRE.MatchString(m) })
			if err := w.set(ctx, it.Key, marks, false); err != nil {
				return err
			}
			for _, key := range it.Supersedes {
				if !withheldRefRE.MatchString(key) {
					continue
				}
				if err := w.set(ctx, key, []string{"copy:" + it.Key}, false); err != nil {
					return err
				}
			}
		}
		// 副本替换掉的原图可能只在别的草稿版本里
		all, err := composerStates(ctx, w.q, w.scope)
		if err != nil {
			return err
		}
		states = append(states, all...)
	}
	return w.propagate(ctx, states)
}
