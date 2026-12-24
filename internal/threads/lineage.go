package threads

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 图片版本的来源关系（T28，attachment_lineage）与打码标记。同一张图的原图、别的标注副本里都可能露出某次打码遮住的内容，打过一次码的
// 副本也可能露出另一次打码遮住的内容。每个标注副本在进草稿、上传之前登记它由哪个条目而来；上传时把条目 key 与附件 id 记成同一份内容。
//
// 每次打码是一个独立标记：
//
//	画着的时候   客户端起的标记，记在正在标注的版本上
//	画完登记副本 换成 copy:<副本的条目 key>（服务端在同一事务里作废前一个标记），从此绑定在这份副本上
//
// 一个版本包含哪些打码只看它自己的派生链：链上有哪几份打码副本，就包含哪几次打码；只画箭头、裁剪的副本与来源包含的相同。
// 同一张图还有没撤销、而这个版本又不包含的标记，它就不可发送；每缺一个就在 withheld_attachments 里落一行，所以发送入口只按 id
// 查一次，不必再走关系图。原图不包含任何打码；两台设备各遮一处的两份副本互相缺对方那一次，都不可发送。
//
// 每次写入（登记标记、登记来源、上传、保存草稿）都在同一个写事务里给整个家族补齐这些行，写事务彼此串行，所以打码、确认、登记
// 新副本不论谁先到，结果都一样。来源只增不改，登记来源不能替别的版本声称包含了哪次打码。
//
// 主人确认（恢复）只对一个版本、对确认时看到的那组标记生效，留下墓碑；之后的打码照样让它重新不可发送。主人确认之后又在它上面标注
// 出来的副本沿用确认：登记时带着当时看到的记录版本（seenRev），那时已经确认的标记不再传给它。
//
// 没画完的打码（页面关掉、崩溃、断网）也是没撤销的标记，由主人明确放弃（withdraw），只作废点名的那一次。
//
// 升级前的副本和旧版页面做的副本没有来源记录。标注副本的名字都是「原名-annotated.png」，所以打码时，同一输入框里名字对得上、
// 又没有来源记录的图片无法排除同源：以 unsure: 标记先不发送，由主人确认；名字对不上的一定不是，不受影响。
// 升级前画着的标记没有记下由哪份副本完成：家族里只有一个这样的标记、一份打码副本时就是它完成的，否则分不清，先不发送、由主人确认。
//
// fork 出来的线程带着原线程到分叉点为止的消息。附件不复制：标记与来源按附件 id 记，所以在哪一边、fork 之前还是之后打码（以及主人的
// 确认），两边都是同一份。能不能用附件是另一回事（attachment_grants）：只有它继承的消息里列着的才能列出、放回输入框、发送；其余的
// 对它来说不存在，提示里也不出现名字与图片。原线程删掉后附件没有了，标记还在。

const (
	lineageSame     = "same"
	lineagePlain    = "plain"
	lineageRedacted = "redacted"
	lineageRoot     = "root"

	// copyMark 是一次完成的打码的标记，后接打码副本的条目 key。
	copyMark = "copy:"
	// lateSuffix 接在 copyMark 标记后面：主人放弃了这次打码，它的副本却还是上传了，重新算一次打码。
	lateSuffix = ":late"
	// unsureMark 后接引起它的那个标记：无法确认这张图与打过码的图是不是同源。
	unsureMark = "unsure:"

	// annotatedSuffix 是标注副本文件名的结尾（web 的 annotatedName）。
	annotatedSuffix = "-annotated.png"

	// maxLineageName 是登记的文件名的字节上限。
	maxLineageName = 1024
)

// lineageNode 是关系图上的一个版本。附件 / 文件 id 与聊天图片的内容（contentRef）全局唯一，scope 为空；条目 key 只在自己的输入框里有意义。
type lineageNode struct{ scope, ref string }

func nodeOf(scope, ref string) lineageNode {
	if isAttachmentRef(ref) || isLibraryRef(ref) || isContentRef(ref) {
		return lineageNode{ref: ref}
	}
	return lineageNode{scope, ref}
}

// markState 是一个版本上的一个标记。withdrawn 的（打码没有完成）不再传递。
type markState struct {
	released, withdrawn, legacy bool
	rev, at                     int64
}

// lineageFamily 是与某些版本连通的全部版本、关系与标记。
type lineageFamily struct {
	edges []db.AttachmentLineage
	marks map[lineageNode]map[string]markState
	// scope 是版本所在的输入框，新的标记记在它名下。
	scope map[lineageNode]string
	// covered 缓存 redactions 的结果。
	covered map[lineageNode]map[string]bool
}

func (w *withheldWriter) nodes(refs []string) []lineageNode {
	out := make([]lineageNode, len(refs))
	for i, r := range refs {
		out[i] = nodeOf(w.scope, r)
	}
	return out
}

func (w *withheldWriter) loadFamily(ctx context.Context, from []lineageNode) (*lineageFamily, error) {
	f := &lineageFamily{marks: map[lineageNode]map[string]markState{}, scope: map[lineageNode]string{}, covered: map[lineageNode]map[string]bool{}}
	todo := slices.Clone(from)
	for _, n := range todo {
		f.scope[n] = w.scope
	}
	type edgeKey struct{ scope, child, parent, kind string }
	seen := map[edgeKey]bool{}
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		if f.marks[n] != nil {
			continue
		}
		marks := map[string]markState{}
		f.marks[n] = marks
		rows, err := w.q.ListMarksOfRef(ctx, n.ref)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if nodeOf(r.Scope, r.Ref) != n {
				continue
			}
			st := markState{released: r.Released == 1, withdrawn: r.Withdrawn == 1, legacy: r.Legacy == 1, rev: r.Rev, at: r.CreatedAt}
			if cur, ok := marks[r.Mark]; !ok || cur.released && !st.released {
				marks[r.Mark] = st
			}
		}
		edges, err := w.q.ListLineageOfRef(ctx, n.ref)
		if err != nil {
			return nil, err
		}
		for _, e := range edges {
			child, parent := nodeOf(e.Scope, e.Child), nodeOf(e.Scope, e.Parent)
			if child != n && parent != n {
				continue // 别的输入框里撞号的 key
			}
			k := edgeKey{e.Scope, e.Child, e.Parent, e.Kind}
			if seen[k] {
				continue
			}
			seen[k] = true
			f.edges = append(f.edges, e)
			if e.Kind == lineageRoot {
				continue
			}
			for _, other := range []lineageNode{child, parent} {
				if _, ok := f.scope[other]; !ok {
					f.scope[other] = e.Scope
				}
				todo = append(todo, other)
			}
		}
	}
	return f, nil
}

// spread 给家族里的每个版本补上它不包含的标记，返回新得到标记的版本。
func (f *lineageFamily) spread() map[lineageNode]map[string]markState {
	added := map[lineageNode]map[string]markState{}
	give := func(to lineageNode, mark string, st markState) bool {
		if _, has := f.marks[to][mark]; has {
			return false
		}
		f.marks[to][mark] = st
		if added[to] == nil {
			added[to] = map[string]markState{}
		}
		added[to][mark] = st
		return true
	}
	// 同一份内容先照抄，有效的优先于确认过的
	for _, released := range []bool{false, true} {
		for again := true; again; {
			again = false
			for _, e := range f.edges {
				if e.Kind != lineageSame {
					continue
				}
				a, b := nodeOf(e.Scope, e.Child), nodeOf(e.Scope, e.Parent)
				for _, p := range [][2]lineageNode{{a, b}, {b, a}} {
					for m, st := range f.marks[p[0]] {
						if !st.withdrawn && st.released == released && give(p[1], m, st) {
							again = true
						}
					}
				}
			}
		}
	}
	for m := range f.live() {
		for n := range f.marks {
			if !f.redactions(n)[markBase(m)] {
				give(n, m, markState{})
			}
		}
	}
	return added
}

// live 是家族里没有作废的全部标记。
func (f *lineageFamily) live() map[string]bool {
	out := map[string]bool{}
	for _, marks := range f.marks {
		for m, st := range marks {
			if was, seen := out[m]; !seen || was {
				out[m] = !st.withdrawn
			}
		}
	}
	maps.DeleteFunc(out, func(_ string, live bool) bool { return !live })
	return out
}

// markBase 去掉 lateSuffix：两者是同一份副本完成的打码。
func markBase(m string) string {
	if strings.HasPrefix(m, copyMark) {
		return strings.TrimSuffix(m, lateSuffix)
	}
	return m
}

// redactions 是 n 的派生链上包含的打码标记。
func (f *lineageFamily) redactions(n lineageNode) map[string]bool {
	if r, ok := f.covered[n]; ok {
		return r
	}
	f.covered[n] = nil // 关系成环（旧版页面写入的坏数据）时什么也不包含
	from, own := f.madeFrom(n)
	out := map[string]bool{}
	for i, p := range from {
		r := f.redactions(p)
		if i == 0 {
			maps.Copy(out, r)
			continue
		}
		// 说法不一致时只算都包含的
		maps.DeleteFunc(out, func(m string, _ bool) bool { return !r[m] })
	}
	if own {
		out[copyMark+n.ref] = true
		if m := f.legacyMark(); m != "" && f.legacyCopies()[n] {
			out[m] = true
		}
	}
	f.covered[n] = out
	return out
}

// madeFrom 返回决定 n 的内容的版本；own 为真表示 n 自己是一份打码副本。附件的内容由上传它的条目决定，条目的内容由它登记的来源
// 决定；没有登记来源、内容也不是自己上传的条目（回退、旧消息放回来的附件）与它引用的附件相同。
func (f *lineageFamily) madeFrom(n lineageNode) (from []lineageNode, own bool) {
	if n.scope == "" && !isContentRef(n.ref) {
		var keys []lineageNode
		underived := false
		for _, e := range f.edges {
			if e.Kind != lineageSame || e.Child == e.Parent {
				continue
			}
			if isFileRef(e.Child) { // 由控制面复制出来的（RecordCopy）：内容由原件决定，反过来不影响原件
				if nodeOf(e.Scope, e.Child) == n {
					return []lineageNode{nodeOf(e.Scope, e.Parent)}, false
				}
				continue
			}
			if nodeOf(e.Scope, e.Parent) != n {
				continue
			}
			key := nodeOf(e.Scope, e.Child)
			if e.Uploaded != nil && *e.Uploaded == 1 {
				return []lineageNode{key}, false
			}
			keys = append(keys, key)
			underived = underived || !f.derived(key)
		}
		if underived {
			return nil, false
		}
		return keys, false
	}
	var ids []lineageNode
	derived, uploaded := false, false
	for _, e := range f.edges {
		if nodeOf(e.Scope, e.Child) != n {
			continue
		}
		parent := nodeOf(e.Scope, e.Parent)
		switch e.Kind {
		case lineageSame:
			if parent != n {
				ids = append(ids, parent)
				uploaded = uploaded || e.Uploaded != nil && *e.Uploaded == 1
			}
			continue
		case lineageRedacted:
			own = true
		}
		derived = true
		if e.Kind != lineageRoot && f.known(parent) {
			from = append(from, parent)
		}
	}
	if derived || uploaded {
		return from, own
	}
	return ids, false
}

// known 报告服务端知道这个版本的内容从哪来；附件条目刚放回草稿、还没保存时只有它的附件 id 有记录。
func (f *lineageFamily) known(n lineageNode) bool {
	return n.scope == "" || slices.ContainsFunc(f.edges, func(e db.AttachmentLineage) bool { return nodeOf(e.Scope, e.Child) == n })
}

// legacyCopies 是升级前登记的打码副本。
func (f *lineageFamily) legacyCopies() map[lineageNode]bool {
	out := map[lineageNode]bool{}
	for _, e := range f.edges {
		if e.Kind == lineageRedacted && e.Uploaded == nil {
			out[nodeOf(e.Scope, e.Child)] = true
		}
	}
	return out
}

// legacyMark 是升级前唯一一份打码副本画着时用的标记；不止一份、不止一个时分不清谁是谁的，返回空。
func (f *lineageFamily) legacyMark() string {
	found := ""
	for m := range f.live() {
		if strings.HasPrefix(m, copyMark) || strings.HasPrefix(m, unsureMark) ||
			!slices.ContainsFunc(slices.Collect(maps.Values(f.marks)), func(marks map[string]markState) bool { return marks[m].legacy }) {
			continue
		}
		if found != "" {
			return ""
		}
		found = m
	}
	if len(f.legacyCopies()) != 1 {
		return ""
	}
	return found
}

// copyOf 是标记 m 对应的打码副本的登记；m 不是完成的打码时为空。done 为假表示副本登记了来源、但从没进过草稿也没上传。
func (f *lineageFamily) copyOf(m string) (copied *db.AttachmentLineage, done bool) {
	key, ok := strings.CutPrefix(markBase(m), copyMark)
	if !ok {
		return nil, false
	}
	for i, e := range f.edges {
		if e.Child != key {
			continue
		}
		switch e.Kind {
		case lineageRedacted:
			copied = &f.edges[i]
			done = done || e.Uploaded == nil
		case lineageSame:
			done = true
		}
	}
	return copied, copied != nil && done
}

// sameAs 是与 n 同一份内容的全部版本（含它自己）。
func (f *lineageFamily) sameAs(n lineageNode) []lineageNode {
	out := []lineageNode{n}
	for i := 0; i < len(out); i++ {
		for _, e := range f.edges {
			if e.Kind != lineageSame {
				continue
			}
			a, b := nodeOf(e.Scope, e.Child), nodeOf(e.Scope, e.Parent)
			if a == out[i] && !slices.Contains(out, b) {
				out = append(out, b)
			}
			if b == out[i] && !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// derived 报告这个版本的来源登记过（由哪个版本标注而来，或来自聊天里没有 id 的图片）。
func (f *lineageFamily) derived(n lineageNode) bool {
	same := f.sameAs(n)
	return slices.ContainsFunc(f.edges, func(e db.AttachmentLineage) bool {
		return e.Kind != lineageSame && slices.Contains(same, nodeOf(e.Scope, e.Child))
	})
}

// spread 把这些 ref 各自所在的整个家族的标记传到底并落盘。refs 可以是互不相干的几张图（一起放回草稿的）：一家一家地传，
// 一家的标记不会落到另一家头上。
func (w *withheldWriter) spread(ctx context.Context, refs []string) error {
	done := map[lineageNode]bool{}
	for _, n := range w.nodes(refs) {
		if done[n] {
			continue
		}
		f, err := w.loadFamily(ctx, []lineageNode{n})
		if err != nil {
			return err
		}
		for n := range f.marks {
			done[n] = true
		}
		for n, marks := range f.spread() {
			for m, st := range marks {
				if err := w.add(ctx, f.scope[n], n.ref, m, st); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// link 登记一条关系；已经有了返回 false。uploaded 表示 child 的内容刚上传成 parent。
func (w *withheldWriter) link(ctx context.Context, child, parent, kind, name string, uploaded bool) (bool, error) {
	var up int64
	if uploaded {
		up = 1
	}
	n, err := w.q.AddLineage(ctx, db.AddLineageParams{Scope: w.scope, ThreadID: withheldScope(w.scope), Child: child, Parent: parent,
		Kind: kind, Name: truncateBytes(name, maxLineageName), Now: w.now, Uploaded: &up})
	return n > 0, err
}

func truncateBytes(s string, n int) string {
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// RecordUpload 在写入附件或文件库文件的事务里登记：条目 key 的内容上传成了 id。这个条目（或它的同源版本）已经不可发送时，
// id 从存在的那一刻起就不可发送。threadID 为空表示首页。
func RecordUpload(ctx context.Context, q *db.Queries, threadID, key, id, name string, now int64) error {
	if threadID == "" {
		threadID = HomeComposerID
	}
	w := withheldWriter{q: q, scope: threadID, now: now}
	if _, err := w.link(ctx, key, id, lineageSame, name, true); err != nil {
		return err
	}
	// 主人在别处放弃了这次打码，这份打码副本还是传完了：打码其实完成了，来源照样不可发送
	f, err := w.loadFamily(ctx, w.nodes([]string{key}))
	if err != nil {
		return err
	}
	if m := copyMark + key; !f.live()[m] {
		var parents []string
		for _, e := range f.edges {
			if e.Kind == lineageRedacted && e.Scope == w.scope && e.Child == key {
				parents = append(parents, e.Parent)
			}
		}
		if len(parents) > 0 {
			return w.withhold(ctx, parents, []string{m + lateSuffix})
		}
	}
	return w.spread(ctx, []string{key})
}

// RecordCopy 登记控制面自己复制的文件：copied 与 orig 是同一份内容，此后任一份打码另一份也受影响。threadID 是要求复制的对话。
func RecordCopy(ctx context.Context, q *db.Queries, threadID, copied, orig string, now int64) error {
	w := withheldWriter{q: q, scope: threadID, now: now}
	if _, err := w.link(ctx, copied, orig, lineageSame, "", false); err != nil {
		return err
	}
	return w.spread(ctx, []string{copied})
}

// StoredCopy 是控制面从 agent 那边取来、刚写进 q 的事务里的文件：ID、SHA256、Mime 是它自己的，SourceThreadID 是取自哪个线程，
// ThreadID 是存进哪个对话的文件库；两个线程至少有一个。
type StoredCopy struct {
	ID, SHA256, Mime, ThreadID, SourceThreadID string
	Now                                        int64
}

// RecordStored 登记取来的图片是谁的副本：与来源线程的附件、文件库里的文件字节相同的就是它（FindCopySource）。agent 重新编码、截图得到的认不出来。
// 主人自己上传的不走这里：重新上传同一张图算新附件。
func RecordStored(ctx context.Context, q *db.Queries, c StoredCopy) error {
	if !strings.HasPrefix(c.Mime, "image/") {
		return nil
	}
	from, err := q.FindCopySource(ctx, db.FindCopySourceParams{Sha256: c.SHA256, SourceThreadID: c.SourceThreadID, ThreadID: c.ThreadID, ID: c.ID})
	if err != nil || len(from) == 0 {
		return err
	}
	return RecordCopy(ctx, q, cmp.Or(c.ThreadID, c.SourceThreadID), c.ID, from[0], c.Now)
}

func isFileRef(ref string) bool { return isAttachmentRef(ref) || isLibraryRef(ref) }

// ValidItemKey 报告 key 是草稿附件条目的 key（不是附件或文件 id）。
func ValidItemKey(key string) bool { return isItemKey(key) }

func isItemKey(ref string) bool {
	return withheldRefRE.MatchString(ref) && !isAttachmentRef(ref) && !isLibraryRef(ref) && !isContentRef(ref)
}

// DerivationInput 登记一个标注副本的来源。
type DerivationInput struct {
	// Child 是副本的条目 key；一个副本只能登记一次。
	Child string
	// Parents 是来源条目的 key 与附件 id；空表示来源是聊天里没有 id 的图片，由 Image 认（见 lineage_content.go）。
	Parents []string
	// Image 是聊天里那张图的内容（字节的 sha256，十六进制）；Near 是同一条消息里可能是它的附件。
	Image string
	Near  []string
	// Redacted 为真表示副本里画了打码。
	Redacted bool
	// Marks 是这份打码副本画着时登记的标记：完成后作废，由绑定在副本上的标记接替。
	Marks []string
	Name  string
	// SeenRev 是标注时客户端手上不可发送记录的版本。
	SeenRev int64
	Device  string
}

func (in DerivationInput) check() error {
	switch {
	case !composerDeviceRE.MatchString(in.Device):
		return errf(CodeInvalidComposerDraft, "device must be 1-64 characters of [A-Za-z0-9_-]")
	case !isItemKey(in.Child):
		return errf(CodeInvalidComposerDraft, "child must be a draft item key")
	case len(in.Parents) > maxWithheldRefs || slices.Contains(in.Parents, in.Child) ||
		slices.ContainsFunc(in.Parents, func(r string) bool { return !withheldRefRE.MatchString(r) || isContentRef(r) }):
		return errf(CodeInvalidComposerDraft, "parents must be at most 64 other attachment ids or draft item keys")
	case len(in.Marks) > maxWithheldMarks || len(in.Marks) > 0 && !in.Redacted || slices.ContainsFunc(in.Marks, func(m string) bool { return !drawingMark(m) }):
		return errf(CodeInvalidComposerDraft, "marks must be the marks of the redaction this copy completes")
	case len(in.Name) > maxLineageName:
		return errf(CodeInvalidComposerDraft, "name is too long")
	case in.Redacted && len(in.Parents) == 0 && in.Image == "":
		return errf(CodeInvalidComposerDraft, "a redacted copy must name its source or the content of the image it was made from")
	case in.Image != "" && !imageSumRE.MatchString(in.Image):
		return errf(CodeInvalidComposerDraft, "image must be a hex sha256")
	case len(in.Near) > maxWithheldRefs || slices.ContainsFunc(in.Near, func(r string) bool { return !isAttachmentRef(r) && !isLibraryRef(r) || !withheldRefRE.MatchString(r) }):
		return errf(CodeInvalidComposerDraft, "near must be at most 64 attachment or library file ids")
	}
	return nil
}

// drawingMark 报告 m 是客户端在画打码时起的标记。
func drawingMark(m string) bool {
	return withheldMarkRE.MatchString(m) && !strings.HasPrefix(m, copyMark) && !strings.HasPrefix(m, unsureMark)
}

// RecordDerivation 登记标注副本的来源，返回之后的不可发送记录。打码副本使同一张图里不包含这次打码的全部版本不可发送；没打码的副本
// 包含的打码与来源相同。返回成功时已落盘，调用方之后才让副本进草稿、开始上传。重放同一请求没有变化。
func (s *Service) RecordDerivation(ctx context.Context, threadID string, in DerivationInput) (apigen.WithheldAttachments, error) {
	if err := in.check(); err != nil {
		return apigen.WithheldAttachments{}, err
	}
	origin, err := s.chatImage(ctx, threadID, in)
	if err != nil {
		return apigen.WithheldAttachments{}, err
	}
	var twins []string
	if in.Redacted {
		if twins, err = s.twins(ctx, threadID, slices.Concat(in.Parents, origin.refs)); err != nil {
			return apigen.WithheldAttachments{}, err
		}
	}
	out, err := s.updateWithheld(ctx, threadID, in.Device, func(w *withheldWriter) error {
		if err := w.requireUsable(ctx, in.Parents); err != nil {
			return err
		}
		given := in.Parents
		if len(given) == 0 && origin.content != "" {
			var err error
			if given, err = w.replayed(ctx, in.Child, &origin); err != nil {
				return err
			}
		}
		parents, err := w.contentParents(ctx, given, &origin)
		if err != nil {
			return err
		}
		if parents, err = w.addTwins(ctx, twins, in.Child, parents); err != nil {
			return err
		}
		if err := w.recordDerivation(ctx, in, parents); err != nil {
			return err
		}
		return w.flagNear(ctx, in, &origin)
	})
	if err == nil {
		out.Source = origin.source()
		if in.Redacted {
			out.SentToSubagents, err = s.tellSteered(ctx, threadID, in.Child)
		}
	}
	return out, err
}

// addTwins 把内容相同的别的图（见 twins）也算作副本 child 的来源；已经登记过的副本以那时登记的为准。
func (w *withheldWriter) addTwins(ctx context.Context, twins []string, child string, parents []string) ([]string, error) {
	if len(twins) == 0 {
		return parents, nil
	}
	edges, err := w.q.ListLineageOfRef(ctx, child)
	if err != nil || slices.ContainsFunc(edges, func(e db.AttachmentLineage) bool { return e.Scope == w.scope && e.Child == child }) {
		return parents, err
	}
	return slices.Concat(parents, twins), nil
}

// recordDerivation 登记副本 in.Child 由 parents 而来。
func (w *withheldWriter) recordDerivation(ctx context.Context, in DerivationInput, parents []string) error {
	kind := lineagePlain
	switch {
	case len(parents) == 0:
		kind, parents = lineageRoot, []string{""}
	case in.Redacted:
		kind = lineageRedacted
	}
	known, err := w.loadFamily(ctx, w.nodes([]string{in.Child}))
	if err != nil {
		return err
	}
	has := func(parent string) bool {
		return slices.ContainsFunc(known.edges, func(e db.AttachmentLineage) bool {
			return e.Scope == w.scope && e.Child == in.Child && e.Parent == parent && e.Kind == kind
		})
	}
	if len(known.edges) > 0 {
		if slices.ContainsFunc(parents, func(p string) bool { return !has(p) }) {
			return errf(CodeInvalidComposerDraft, "the source of this item is already recorded")
		}
		// 登记之后没能放进草稿、又接着画的：副本还没有内容，新画的也算在它里面
		if _, done := known.copyOf(copyMark + in.Child); kind != lineageRedacted || done {
			return nil
		}
		return w.complete(ctx, parents, in.Child, in.Marks)
	}
	if kind != lineageRoot {
		if err := w.inheritReleased(ctx, in.Child, parents, in.SeenRev); err != nil {
			return err
		}
	}
	for _, p := range parents {
		if _, err := w.link(ctx, in.Child, p, kind, in.Name, false); err != nil {
			return err
		}
	}
	if kind != lineageRedacted {
		return w.spread(ctx, []string{in.Child})
	}
	return w.complete(ctx, parents, in.Child, in.Marks)
}

// complete 把画着时的标记换成绑定在副本 child 上的标记：同一个家族里除了它（和以后由它而来的）都不可发送。
func (w *withheldWriter) complete(ctx context.Context, parents []string, child string, marks []string) error {
	done := copyMark + child
	for _, m := range marks {
		// 「无法确认」与主人对它的确认说的是同不同源，不因为打码完成而重来
		rows, err := w.q.ListRefsOfMark(ctx, unsureMark+m)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Withdrawn == 1 {
				continue
			}
			if err := w.add(ctx, r.Scope, r.Ref, unsureMark+done, markState{released: r.Released == 1, rev: r.Rev}); err != nil {
				return err
			}
		}
	}
	if len(marks) > 0 {
		if err := w.withdraw(ctx, parents, marks); err != nil {
			return err
		}
	}
	return w.withhold(ctx, parents, []string{done})
}

// inheritReleased 让新副本沿用来源上主人已经确认、并且标注时已经看到确认的标记。
func (w *withheldWriter) inheritReleased(ctx context.Context, child string, parents []string, seenRev int64) error {
	f, err := w.loadFamily(ctx, w.nodes(parents))
	if err != nil {
		return err
	}
	marks := map[string]markState{}
	for _, p := range w.nodes(parents) {
		for m, st := range f.marks[p] {
			if st.withdrawn {
				continue
			}
			if st.rev > seenRev {
				st.released = false
			}
			if cur, ok := marks[m]; !ok || cur.released {
				marks[m] = st
			}
		}
	}
	for m, st := range marks {
		if st.released {
			if err := w.add(ctx, w.scope, child, m, st); err != nil {
				return err
			}
		}
	}
	return nil
}

// withhold 给这些版本加上标记、传给全部同源的未打码版本，并找出无法排除同源的图片。
func (w *withheldWriter) withhold(ctx context.Context, refs, marks []string) error {
	var fresh []string
	for _, m := range marks {
		before := w.added
		for _, ref := range refs {
			if err := w.add(ctx, w.scope, ref, m, markState{}); err != nil {
				return err
			}
		}
		if w.added > before {
			fresh = append(fresh, m)
		}
	}
	if err := w.spread(ctx, refs); err != nil || len(fresh) == 0 {
		return err
	}
	states, err := composerStates(ctx, w.q, w.scope)
	if err != nil {
		return err
	}
	var items []draftItem
	for _, st := range states {
		items = append(items, draftItems(st)...)
	}
	return w.flagUnsure(ctx, refs, fresh[0], items)
}

// imageStem 拆开文件名：去掉扩展名与标注副本的结尾之后的名字，以及它是不是标注副本的名字。
func imageStem(name string) (stem string, annotated bool) {
	for strings.HasSuffix(name, annotatedSuffix) {
		name, annotated = strings.TrimSuffix(name, annotatedSuffix), true
		// 再标注一次的名字是「原名-annotated-annotated.png」：结尾之外都是上一次的主名
		if strings.HasSuffix(name, strings.TrimSuffix(annotatedSuffix, ".png")) {
			name += ".png"
			continue
		}
		return name, true
	}
	return strings.TrimSuffix(name, path.Ext(name)), annotated
}

// flagUnsure 处理没有来源记录的图片：refs 这一家刚加上（或早已有）标记 mark 时，items 里不在这一家、名字对得上，并且自己或这一家
// 里有来源不明的标注副本的，记为 unsure。主人已经就这一家确认过（恢复过）的不再问。
func (w *withheldWriter) flagUnsure(ctx context.Context, refs []string, mark string, items []draftItem) error {
	if !slices.ContainsFunc(items, draftItem.image) {
		return nil
	}
	fam, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return err
	}
	inFam := func(it draftItem) bool {
		return slices.ContainsFunc(w.nodes(it.refs()), func(n lineageNode) bool { return fam.marks[n] != nil })
	}
	stems := map[string]bool{}
	incomplete := false
	note := func(n lineageNode, name string) {
		if name == "" {
			return
		}
		stem, annotated := imageStem(name)
		stems[stem] = true
		incomplete = incomplete || annotated && !fam.derived(n)
	}
	for _, e := range fam.edges {
		note(nodeOf(e.Scope, e.Child), e.Name)
	}
	for _, it := range items {
		if inFam(it) {
			note(nodeOf(w.scope, it.Key), it.Name)
		}
	}
	for n := range fam.marks {
		name, err := w.fileName(ctx, n.ref)
		if err != nil {
			return err
		}
		note(n, name)
	}
	asked := func(f *lineageFamily, n lineageNode) bool {
		for m, st := range f.marks[n] {
			cause, ok := strings.CutPrefix(m, unsureMark)
			if !ok || st.withdrawn {
				continue
			}
			for _, marks := range fam.marks {
				if _, has := marks[cause]; has {
					return true
				}
			}
		}
		return false
	}
	for _, it := range items {
		stem, annotated := imageStem(it.Name)
		if !it.image() || inFam(it) || !stems[stem] {
			continue
		}
		key := nodeOf(w.scope, it.Key)
		own, err := w.loadFamily(ctx, w.nodes(it.refs()))
		if err != nil {
			return err
		}
		if !incomplete && (!annotated || own.derived(key)) || asked(own, key) {
			continue
		}
		for _, ref := range it.refs() {
			if a, err := w.access(ctx, ref); err != nil {
				return err
			} else if a != refUsable {
				continue
			}
			if err := w.add(ctx, w.scope, ref, unsureMark+mark, markState{}); err != nil {
				return err
			}
		}
		if err := w.spread(ctx, []string{it.Key}); err != nil {
			return err
		}
	}
	return nil
}

func (w *withheldWriter) fileName(ctx context.Context, ref string) (string, error) {
	var name string
	var err error
	switch {
	case isAttachmentRef(ref):
		var a db.Attachment
		a, err = w.q.GetAttachment(ctx, ref)
		name = a.Name
	case isLibraryRef(ref):
		var f db.AssistantFile
		f, err = w.q.GetAssistantFile(ctx, ref)
		name = f.Name
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// absorbDraft 在保存草稿（含存成冲突副本）的事务里维护来源与记录：条目 key 与附件 id 记成同一份内容；旧版页面写在 state 里的
// 标记并进来。只加不减，也不会让撤销过的标记复活。
func (w *withheldWriter) absorbDraft(ctx context.Context, state string) error {
	var changed []string
	var linked []draftItem
	for _, it := range draftItems(state) {
		isNew := false
		for _, id := range it.ids() {
			if a, err := w.access(ctx, id); err != nil {
				return err
			} else if a != refUsable {
				continue
			}
			if ok, err := w.mayLink(ctx, it.Key, id); err != nil {
				return err
			} else if !ok {
				continue
			}
			ok, err := w.link(ctx, it.Key, id, lineageSame, it.Name, false)
			if err != nil {
				return err
			}
			isNew = isNew || ok
		}
		if len(it.ids()) == 0 && isItemKey(it.Key) {
			if err := w.linkUnsent(ctx, it); err != nil {
				return err
			}
		}
		if isNew {
			changed, linked = append(changed, it.Key), append(linked, it)
		}
		for _, m := range it.Withheld {
			if !withheldMarkRE.MatchString(m) {
				continue
			}
			before := w.added
			if err := w.add(ctx, w.scope, it.Key, m, markState{}); err != nil {
				return err
			}
			if w.added > before {
				changed = append(changed, it.Key)
			}
		}
		for _, key := range it.Supersedes {
			if !isItemKey(key) || key == it.Key {
				continue
			}
			if _, err := w.link(ctx, it.Key, key, lineageRedacted, it.Name, false); err != nil {
				return err
			}
			if err := w.add(ctx, w.scope, key, copyMark+it.Key, markState{}); err != nil {
				return err
			}
			changed = append(changed, key)
		}
	}
	if err := w.spread(ctx, changed); err != nil {
		return err
	}
	return w.flagLateCopies(ctx, linked)
}

// mayLink 报告草稿里的条目 key 能不能记成与附件 id 同一份内容：key 上传成的是别的附件，或 key 是别的附件的标注副本时不能。
func (w *withheldWriter) mayLink(ctx context.Context, key, id string) (bool, error) {
	edges, err := w.q.ListLineageOfRef(ctx, key)
	if err != nil {
		return false, err
	}
	derived := false
	for _, e := range edges {
		if e.Scope != w.scope || e.Child != key {
			continue
		}
		if e.Kind != lineageSame {
			derived = derived || e.Uploaded != nil
		} else if e.Parent == id {
			return true, nil
		} else if e.Uploaded != nil && *e.Uploaded == 1 {
			return false, nil
		}
	}
	if !derived {
		return true, nil
	}
	if edges, err = w.q.ListLineageOfRef(ctx, id); err != nil {
		return false, err
	}
	return !slices.ContainsFunc(edges, func(e db.AttachmentLineage) bool {
		return e.Kind == lineageSame && e.Uploaded != nil && *e.Uploaded == 1
	}), nil
}

// linkUnsent 记下一份只随消息内联、不上传的打码副本已经进了草稿：它没有附件，但这次打码已经完成。
func (w *withheldWriter) linkUnsent(ctx context.Context, it draftItem) error {
	edges, err := w.q.ListLineageOfRef(ctx, it.Key)
	if err != nil || !slices.ContainsFunc(edges, func(e db.AttachmentLineage) bool {
		return e.Scope == w.scope && e.Child == it.Key && e.Kind == lineageRedacted
	}) {
		return err
	}
	_, err = w.link(ctx, it.Key, it.Key, lineageSame, it.Name, false)
	return err
}

// SettleLegacyRedactions 在启动时按现在的规则补齐升级前的标记（迁移 0159）：那时打过码的副本一律可以发送。
func (s *Service) SettleLegacyRedactions(ctx context.Context) error {
	return s.st.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListLegacyMarks(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			w := withheldWriter{q: q, scope: r.Scope, now: s.now()}
			if err := w.spread(ctx, []string{r.Ref}); err != nil {
				return err
			}
			states, err := composerStates(ctx, q, r.Scope)
			if err != nil {
				return err
			}
			var items []draftItem
			for _, st := range states {
				items = append(items, draftItems(st)...)
			}
			if err := w.flagUnsure(ctx, []string{r.Ref}, r.Mark, items); err != nil {
				return err
			}
		}
		return nil
	})
}

// flagLateCopies 处理打码之后才同步来的、没有来源记录的标注副本（旧版页面做的）：与这个输入框里打过码的图名字对得上的记为 unsure。
func (w *withheldWriter) flagLateCopies(ctx context.Context, linked []draftItem) error {
	var unknown []draftItem
	for _, it := range linked {
		if _, annotated := imageStem(it.Name); !annotated {
			continue
		}
		f, err := w.loadFamily(ctx, w.nodes([]string{it.Key}))
		if err != nil {
			return err
		}
		if !f.derived(nodeOf(w.scope, it.Key)) {
			unknown = append(unknown, it)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	rows, err := w.q.ListMarksOfScope(ctx, w.scope)
	if err != nil {
		return err
	}
	refs := map[string][]string{}
	for _, r := range rows {
		if r.Withdrawn == 0 && !strings.HasPrefix(r.Mark, unsureMark) {
			refs[r.Mark] = append(refs[r.Mark], r.Ref)
		}
	}
	for _, m := range slices.Sorted(maps.Keys(refs)) {
		if err := w.flagUnsure(ctx, refs[m], m, unknown); err != nil {
			return err
		}
	}
	return nil
}
