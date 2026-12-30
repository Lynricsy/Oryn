package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 不可发送的附件（T28）：主人给图片打码后，同一张图里不包含这次打码的版本不能再交给 agent，直到主人明确确认。记录
// （withheld_attachments）按附件 id 存在服务端、与输入框草稿分开：保存草稿、发送、移除附件、处理冲突副本都不清除它。哪些版本
// 同源见 lineage.go。
//
// 把关分两层，都查这份记录、与它属于哪个输入框无关：
//   - 受理时（连同内联图片的来源）：command（WS 与 REST 的全部消息命令、引导子 agent）、Create、CreateCoordinator、ClaimSpare；
//   - 真正交出时：绑定附件（attachments.Bind，建线程的事务与每次投递都经过它）、绑定文件库文件（libraryBlockTx）、
//     文件库同步进协调宿主的清单、协调者工具取库文件。受理之后才登记的由这一层拦住。
//
// 并发规则：每次打码是一个新标记，一个版本缺哪几次打码见 lineage.go。主人的确认只对那一份、对确认框里列出的那组标记生效，
// 之后又有过打码就整个不生效；撤销过的标记留有墓碑，迟到或重放的登记（旧草稿、断网重试）不会让它复活。打码没有完成（撤销、放弃）
// 时作废那个标记，它从全部版本上一并去掉，别的打码不动。
const (
	// CodeAttachmentWithheld 表示消息里有没包含全部打码、主人还没确认的附件（409；Body 为 apigen.AttachmentRefsError）。
	CodeAttachmentWithheld = "attachment_withheld"
	// CodeWithheldChanged 表示主人确认时看到的打码情况已经变了，确认没有生效（409；Body 为 apigen.WithheldChangedError）。
	CodeWithheldChanged = "withheld_changed"

	// ComposerDraftWithheld 是不可发送记录变化的推送原因。
	ComposerDraftWithheld = "withheld"

	// maxWithheldRefs / maxWithheldMarks 是一次登记或恢复的上限。
	maxWithheldRefs  = 64
	maxWithheldMarks = 64
)

var (
	withheldRefRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	imageExtRE     = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp|avif)$`)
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
		"not sent: this version of a redacted image does not include every redaction and is withheld ("+strings.Join(hit, ", ")+"); remove it, or confirm it in the composer first", hit)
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
	out := apigen.WithheldAttachments{Items: []apigen.WithheldAttachment{}, Redactions: []apigen.WithheldRedaction{}, Recalls: []apigen.WithheldRecall{}}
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
	if out.Recalls, err = listRecalls(ctx, q, threadID); err != nil {
		return out, err
	}
	if out.Rev, err = q.GetWithheldRev(ctx); err != nil || len(out.Items) == 0 {
		return out, err
	}
	w := withheldWriter{q: q, scope: threadID}
	refs := make([]string, len(out.Items))
	for i, it := range out.Items {
		refs[i] = it.Ref
	}
	f, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	for i, n := range w.nodes(refs) {
		out.Items[i].Redacted = len(f.redactions(n)) > 0
		for _, m := range out.Items[i].Marks {
			if seen[m] || strings.HasPrefix(m, unsureMark) {
				continue
			}
			seen[m] = true
			r, err := w.describe(ctx, f, m, f.marks[n][m].at)
			if err != nil {
				return out, err
			}
			out.Redactions = append(out.Redactions, r)
		}
	}
	return out, nil
}

// describe 说明一次打码：画完没有、什么时候画的，画完的是哪份副本（还在的话给出附件，界面据此并排显示）。
func (w *withheldWriter) describe(ctx context.Context, f *lineageFamily, mark string, at int64) (apigen.WithheldRedaction, error) {
	r := apigen.WithheldRedaction{Mark: mark, At: at}
	c, done := f.copyOf(mark)
	r.Done = done
	if c == nil {
		return r, nil
	}
	r.At, r.Name = c.CreatedAt, c.Name
	if c.Scope != w.scope && c.Scope != HomeComposerID {
		// 另一条线程里画的（fork 的另一边）：看不到那份副本时只说有过这次打码，不给名字
		r.Name, r.Elsewhere = "", new(true)
	}
	for _, e := range f.edges {
		if e.Kind != lineageSame || e.Scope != c.Scope || e.Child != c.Child || e.Parent == e.Child {
			continue
		}
		if a, err := w.access(ctx, e.Parent); err != nil {
			return r, err
		} else if a == refUsable {
			r.Ref, r.Name, r.Elsewhere = &e.Parent, c.Name, nil
			break
		}
	}
	return r, nil
}

// WithheldInput 是一次登记（Release 为假）或确认。Withdraw 只随 Release：这次打码没有完成，标记从全部同源版本上作废。
type WithheldInput struct {
	Refs, Marks []string
	// SeenRev 是主人确认时界面上那份记录的版本。
	SeenRev           int64
	Device            string
	Release, Withdraw bool
}

func (in WithheldInput) check() error {
	switch {
	case !composerDeviceRE.MatchString(in.Device):
		return errf(CodeInvalidComposerDraft, "device must be 1-64 characters of [A-Za-z0-9_-]")
	case len(in.Refs) == 0 || len(in.Refs) > maxWithheldRefs || slices.ContainsFunc(in.Refs, func(r string) bool { return !withheldRefRE.MatchString(r) || isContentRef(r) }):
		return errf(CodeInvalidComposerDraft, "refs must be 1-64 attachment ids or draft item keys")
	case len(in.Marks) == 0 || len(in.Marks) > maxWithheldMarks || slices.ContainsFunc(in.Marks, func(m string) bool { return !withheldMarkRE.MatchString(m) }):
		return errf(CodeInvalidComposerDraft, "marks must be 1-64 strings of [A-Za-z0-9:_-]")
	}
	return nil
}

// SetWithheld 登记或恢复一个输入框里的不可发送附件，返回之后的记录。返回成功时已落盘。
func (s *Service) SetWithheld(ctx context.Context, threadID string, in WithheldInput) (apigen.WithheldAttachments, error) {
	if err := in.check(); err != nil {
		return apigen.WithheldAttachments{}, err
	}
	return s.updateWithheld(ctx, threadID, in.Device, func(w *withheldWriter) error {
		if err := w.requireUsable(ctx, in.Refs); err != nil {
			return err
		}
		switch {
		case in.Withdraw:
			return w.abandon(ctx, in.Refs, in.Marks)
		case in.Release:
			return w.confirm(ctx, in.Refs, in.Marks, in.SeenRev)
		}
		return w.withhold(ctx, in.Refs, in.Marks)
	})
}

// updateWithheld 在一个事务里改输入框 threadID 的记录，返回之后的记录，并通知受影响的输入框与协调宿主。
func (s *Service) updateWithheld(ctx context.Context, threadID, device string, fn func(w *withheldWriter) error) (apigen.WithheldAttachments, error) {
	var out apigen.WithheldAttachments
	if err := s.checkComposerTarget(ctx, threadID); err != nil {
		return out, err
	}
	w := withheldWriter{scope: threadID, now: s.now()}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		w.q = q
		if err := fn(&w); err != nil {
			return err
		}
		var err error
		out, err = getWithheld(ctx, q, threadID)
		return err
	})
	if err != nil {
		return apigen.WithheldAttachments{}, err
	}
	s.notifyWithheld(ctx, &w, device)
	out.Recalls = s.awaitRecall(ctx, threadID)
	return out, nil
}

// notifyWithheld 在提交之后通知记录有变化的输入框重取：标记会传到别的输入框（首页上传、后来归了某个线程的附件）。
func (s *Service) notifyWithheld(ctx context.Context, w *withheldWriter, device string) {
	if w.revokeLibrary && s.lib != nil {
		s.lib.RevokeHost()
	}
	scopes := map[string]bool{}
	for n, scope := range w.touched {
		scopes[scope] = true
		if isAttachmentRef(n.ref) {
			if a, err := s.st.Q.GetAttachment(ctx, n.ref); err == nil && a.ThreadID != nil {
				scopes[*a.ThreadID] = true
			}
			forks, err := s.st.Q.ListAttachmentGrantees(ctx, n.ref)
			if err != nil {
				slog.Warn("threads: 读取继承附件的线程失败", "attachment", n.ref, "err", err)
			}
			for _, id := range forks {
				scopes[id] = true
			}
		}
		if isLibraryRef(n.ref) || isAttachmentRef(n.ref) { // 共享的、原对话已删掉的文件，别的对话也可能正发着；环境里也可能有
			using, err := s.st.Q.ListThreadsSentRef(ctx, n.ref)
			if err != nil {
				slog.Warn("threads: 读取发过文件的对话失败", "file", n.ref, "err", err)
			}
			for _, id := range using {
				scopes[id] = true
			}
		}
	}
	for scope := range scopes {
		s.recallWithheld(scope)
		row, err := getComposerRow(ctx, s.st.Q, scope)
		if err != nil {
			slog.Warn("threads: 读取输入框草稿版本失败", "thread", scope, "err", err)
			continue
		}
		from := ""
		if scope == w.scope {
			from = device
		}
		s.composerSink(scope, row.Rev, from, ComposerDraftWithheld)
	}
	if w.library {
		s.clearHostSoon()
	}
}

// clearHostSoon 在后台把不可发送的库文件从协调宿主上删掉，删不掉就隔一会儿再试；宿主不在线时由下一个就绪的对话先删再放行。
func (s *Service) clearHostSoon() {
	if s.lib == nil {
		return
	}
	s.go_(func(ctx context.Context) {
		orb, err := s.st.Q.GetCoordinatorOrb(ctx)
		if err != nil {
			return
		}
		for wait := time.Second; s.clearHost(ctx, orb.ID, true) && s.orbState(orb.ID) == orbStateReady; wait = min(2*wait, time.Minute) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	})
}

// withheldWriter 在一个事务里改一个输入框的记录；同一事务的改动共用一个新 rev。
type withheldWriter struct {
	q     *db.Queries
	scope string
	now   int64
	rev   int64
	// added 是新写入的行数。
	added int
	// touched 是能不能发送有变化的版本，值是记录所在的输入框。
	touched map[lineageNode]string
	// library 为真表示动过文件库文件：协调宿主上的副本要随之撤掉或放回。
	library       bool
	revokeLibrary bool // 新增了生效的标记，不包括确认放行和撤销标记
}

func (w *withheldWriter) nextRev(ctx context.Context) error {
	if w.rev != 0 {
		return nil
	}
	cur, err := w.q.GetWithheldRev(ctx)
	if err == nil {
		w.rev = max(cur+1, w.now)
	}
	return err
}

func (w *withheldWriter) touch(scope, ref string) {
	if w.touched == nil {
		w.touched = map[lineageNode]string{}
	}
	w.touched[nodeOf(scope, ref)] = scope
	w.library = w.library || isLibraryRef(ref)
}

// add 给一个版本记上标记；它已经有这个标记（包括撤销过的）时没有变化。st 是照抄来的恢复状态时留下同样的墓碑。
func (w *withheldWriter) add(ctx context.Context, scope, ref, mark string, st markState) error {
	p := db.AddWithheldMarkParams{Scope: scope, Ref: ref, Mark: mark, Rev: st.rev, Now: w.now}
	if st.released {
		p.Released = 1
	} else {
		if err := w.nextRev(ctx); err != nil {
			return err
		}
		p.Rev = w.rev
	}
	n, err := w.q.AddWithheldMark(ctx, p)
	if err != nil {
		return err
	}
	w.added += int(n)
	if n > 0 && !st.released {
		w.touch(scope, ref)
		w.revokeLibrary = w.revokeLibrary || isLibraryRef(ref)
	}
	return nil
}

// confirm 是主人看过之后明确要发送一个版本：只对这一份内容（它的条目 key 与附件 id）、只对确认时列出的标记生效。确认框打开之后
// 有过别的打码（哪怕后来又放弃了）就整个不生效，由主人重新看；所以迟到、重放的确认既不会放行后来的打码，被拒绝过的也不会再生效。
func (w *withheldWriter) confirm(ctx context.Context, refs, marks []string, seenRev int64) error {
	refs, same, f, err := w.oneVersion(ctx, refs)
	if err != nil {
		return err
	}
	active := map[string]bool{}
	changed := false
	for _, v := range same {
		for m, st := range f.marks[v] {
			listed := slices.Contains(marks, m)
			if !st.released {
				active[m] = true
			}
			changed = changed || !listed && (!st.released || st.rev > seenRev)
		}
	}
	if len(active) == 0 {
		return nil // 已经确认过，或标记都已作废
	}
	if changed {
		rec, err := getWithheld(ctx, w.q, w.scope)
		if err != nil {
			return err
		}
		e := errf(CodeWithheldChanged, "not confirmed: this image was redacted again; look at it once more")
		e.Body = apigen.WithheldChangedError{Code: e.Code, Message: e.Message, Withheld: rec}
		return e
	}
	return w.release(ctx, refs, slices.Collect(maps.Keys(active)))
}

// oneVersion 要求 refs 全部是同一份内容：以附件 id 为准（还没上传、只内联的只有条目 key），其余必须是登记过的别名，夹带别的版本
// 就拒绝。服务端完全没见过的条目 key 是刚放回输入框、草稿还没保存的那种，在这里登记成这份附件的条目，与保存草稿时一样。
func (w *withheldWriter) oneVersion(ctx context.Context, refs []string) ([]string, []lineageNode, *lineageFamily, error) {
	base := refs[0]
	if i := slices.IndexFunc(refs, func(r string) bool { return isAttachmentRef(r) || isLibraryRef(r) }); i >= 0 {
		base = refs[i]
	}
	f, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return nil, nil, nil, err
	}
	same := f.sameAs(nodeOf(w.scope, base))
	linked := false
	for _, ref := range refs {
		n := nodeOf(w.scope, ref)
		if slices.Contains(same, n) {
			continue
		}
		if !isItemKey(ref) || isItemKey(base) || slices.ContainsFunc(f.edges, func(e db.AttachmentLineage) bool {
			return nodeOf(e.Scope, e.Child) == n || nodeOf(e.Scope, e.Parent) == n
		}) {
			return nil, nil, nil, errf(CodeInvalidComposerDraft, "refs must be one image")
		}
		if _, err := w.link(ctx, ref, base, lineageSame, "", false); err != nil {
			return nil, nil, nil, err
		}
		linked = true
	}
	if linked {
		if f, err = w.loadFamily(ctx, w.nodes(refs)); err != nil {
			return nil, nil, nil, err
		}
		same = f.sameAs(nodeOf(w.scope, base))
	}
	return []string{base}, same, f, nil
}

// abandon 作废没有画完的打码。画完的打码（副本进过草稿或已上传）不能作废。
func (w *withheldWriter) abandon(ctx context.Context, refs, marks []string) error {
	f, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return err
	}
	for _, m := range marks {
		if drawingMark(m) {
			continue
		}
		c, done := f.copyOf(m)
		if c == nil {
			// 登记来源的请求可能没送到：服务端没见过的副本照样留下墓碑；见过的必须在这个家族里
			key, ok := strings.CutPrefix(m, copyMark)
			edges, err := w.q.ListLineageOfRef(ctx, key)
			if err != nil {
				return err
			}
			done = !ok || len(edges) > 0
		}
		if done {
			return errf(CodeInvalidComposerDraft, "only the mark of an unfinished redaction can be withdrawn")
		}
	}
	return w.withdraw(ctx, refs, marks)
}

// release 在这些版本上撤销列出的标记，还没到的留下墓碑。同一份内容的 key 与附件 id 一起，同源的其他版本不动。
func (w *withheldWriter) release(ctx context.Context, refs, marks []string) error {
	if err := w.nextRev(ctx); err != nil {
		return err
	}
	f, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return err
	}
	for _, n := range w.nodes(refs) {
		for _, v := range f.sameAs(n) {
			scope := f.scope[v]
			for _, m := range marks {
				changed, err := w.q.ReleaseWithheldMark(ctx, db.ReleaseWithheldMarkParams{Rev: w.rev, Now: w.now, Ref: v.ref, Mark: m, Scope: scope})
				if err != nil {
					return err
				}
				if changed > 0 {
					w.touch(scope, v.ref)
				}
				if err := w.add(ctx, scope, v.ref, m, markState{released: true, rev: w.rev}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// withdraw 撤回没有完成的打码：标记从它传到过的全部版本上作废，由它引起的「无法确认」一并作废。只能撤回列出的版本上有的标记；
// 先于登记到达时留下墓碑，迟到的登记不再生效。
func (w *withheldWriter) withdraw(ctx context.Context, refs, marks []string) error {
	if err := w.release(ctx, refs, marks); err != nil {
		return err
	}
	for _, m := range marks {
		for _, mark := range []string{m, unsureMark + m} {
			rows, err := w.q.WithdrawWithheldMark(ctx, db.WithdrawWithheldMarkParams{Rev: w.rev, Now: w.now, Mark: mark})
			if err != nil {
				return err
			}
			for _, r := range rows {
				w.touch(r.Scope, r.Ref)
			}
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

// access 判断这个输入框能不能动 ref：线程附件须已绑定到本线程、由 fork 继承来或还没绑定（首页与新线程只能动没绑定的），库文件须属于本对话、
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
	if isAttachmentRef(ref) {
		ok, err := w.q.HasAttachmentGrant(ctx, db.HasAttachmentGrantParams{ThreadID: w.scope, AttachmentID: ref})
		if err != nil {
			return refMissing, err
		}
		if ok {
			return refUsable, nil
		}
	}
	return refForeign, nil
}

// requireUsable 要求全部 ref 都能由这个输入框动，否则点名报错（不区分不存在与属于别的对话），整个请求不生效。
func (w *withheldWriter) requireUsable(ctx context.Context, refs []string) error {
	var missing []string
	for _, ref := range refs {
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
	return nil
}

// draftItem 是草稿 state 里的一个附件条目，只取与不可发送有关的字段。withheld / supersedes 由旧版页面写入：
// 前者是条目自己的标记，后者是这份打码副本替换掉的原图 key。
type draftItem struct {
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Attachment  draftFile `json:"attachment"`
	LibraryFile draftFile `json:"libraryFile"`
	Withheld    []string  `json:"withheld"`
	Supersedes  []string  `json:"supersedes"`
}

type draftFile struct {
	ID   string `json:"id"`
	Mime string `json:"mime"`
}

// ids 是条目上传成的附件与文件库文件 id。
func (it draftItem) ids() []string {
	var out []string
	if withheldRefRE.MatchString(it.Attachment.ID) && isAttachmentRef(it.Attachment.ID) {
		out = append(out, it.Attachment.ID)
	}
	if withheldRefRE.MatchString(it.LibraryFile.ID) && isLibraryRef(it.LibraryFile.ID) {
		out = append(out, it.LibraryFile.ID)
	}
	return out
}

func (it draftItem) refs() []string { return append(it.ids(), it.Key) }

// image 报告条目是图片：上传过的看类型，只在本机内联的看扩展名。
func (it draftItem) image() bool {
	if m := it.Attachment.Mime + it.LibraryFile.Mime; m != "" {
		return strings.HasPrefix(m, "image/")
	}
	return imageExtRE.MatchString(it.Name)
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
		if json.Unmarshal(raw, &it) == nil && isItemKey(it.Key) {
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
