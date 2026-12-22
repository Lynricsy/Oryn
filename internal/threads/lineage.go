package threads

import (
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

// 图片版本的来源关系（T28，attachment_lineage）：打码只发生在一个版本上，同一张图的原图和别的标注副本里都还有没遮住的内容。
// 每个标注副本在进草稿、上传之前登记它由哪个条目而来；上传时把条目 key 与附件 id 记成同一份内容。标记沿这些关系传递，并逐个
// 版本落成 withheld_attachments 里的行，所以发送入口只按 id 查一次，不必再走关系图：
//
//	same      两边是同一份内容：状态照抄（一边已恢复，另一边也是）
//	plain     没打码的标注副本与它的来源：互相传
//	redacted  打码副本 → 它的来源：只往上传。来源不可发送时，打码副本照常可以发送
//
// 每次写入（登记标记、登记来源、上传、保存草稿）都在同一个写事务里把标记传到底，写事务彼此串行，所以打码、恢复、登记新副本
// 不论谁先到，结果都一样。来源只增不改，登记来源只会让更多版本不可发送。
//
// 恢复只对一个版本生效：它的标记留成墓碑，但仍会传给之后才出现的同源版本。例外是主人恢复之后又在它上面标注出来的副本：登记时
// 带着当时看到的记录版本（seenRev），来源上那时已经撤销的标记不再传给它，否则恢复过的图一标注就又发不出去。
//
// 升级前的副本和旧版页面做的副本没有来源记录。标注副本的名字都是「原名-annotated.png」，所以打码时，同一输入框里名字对得上、
// 又没有来源记录的图片无法排除同源：以 unsure: 标记先不发送，由主人确认；名字对不上的一定不是，不受影响。

const (
	lineageSame     = "same"
	lineagePlain    = "plain"
	lineageRedacted = "redacted"
	lineageRoot     = "root"

	// copyMark 是打码副本登记来源时加在来源上的标记，后接副本的条目 key。
	copyMark = "copy:"
	// unsureMark 后接引起它的那个标记：无法确认这张图与打过码的图是不是同源。
	unsureMark = "unsure:"

	// annotatedSuffix 是标注副本文件名的结尾（web 的 annotatedName）。
	annotatedSuffix = "-annotated.png"

	// maxLineageName 是登记的文件名的字节上限。
	maxLineageName = 1024
)

// lineageNode 是关系图上的一个版本。附件 / 文件 id 全局唯一，scope 为空；条目 key 只在自己的输入框里有意义。
type lineageNode struct{ scope, ref string }

func nodeOf(scope, ref string) lineageNode {
	if isAttachmentRef(ref) || isLibraryRef(ref) {
		return lineageNode{ref: ref}
	}
	return lineageNode{scope, ref}
}

// markState 是一个版本上的一个标记。withdrawn 的（打码没有完成）不再传递。
type markState struct {
	released, withdrawn bool
	rev                 int64
}

// lineageFamily 是与某些版本连通的全部版本、关系与标记。
type lineageFamily struct {
	edges []db.AttachmentLineage
	marks map[lineageNode]map[string]markState
	// scope 是版本所在的输入框，新的标记记在它名下。
	scope map[lineageNode]string
}

func (w *withheldWriter) nodes(refs []string) []lineageNode {
	out := make([]lineageNode, len(refs))
	for i, r := range refs {
		out[i] = nodeOf(w.scope, r)
	}
	return out
}

func (w *withheldWriter) loadFamily(ctx context.Context, from []lineageNode) (*lineageFamily, error) {
	f := &lineageFamily{marks: map[lineageNode]map[string]markState{}, scope: map[lineageNode]string{}}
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
			st := markState{r.Released == 1, r.Withdrawn == 1, r.Rev}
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

// spread 把标记传到底，返回新得到标记的版本。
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
	// 同一份内容先照抄，有效的优先于恢复过的
	same := func() {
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
	}
	for again := true; again; {
		same()
		again = false
		for _, e := range f.edges {
			if e.Kind != lineagePlain && e.Kind != lineageRedacted {
				continue
			}
			child, parent := nodeOf(e.Scope, e.Child), nodeOf(e.Scope, e.Parent)
			for m, st := range f.marks[child] {
				if !st.withdrawn && give(parent, m, markState{}) {
					again = true
				}
			}
			if e.Kind == lineageRedacted {
				continue
			}
			for m, st := range f.marks[parent] {
				if !st.withdrawn && give(child, m, markState{}) {
					again = true
				}
			}
		}
	}
	return added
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

// spread 把这些 ref 所在的整个家族的标记传到底并落盘。
func (w *withheldWriter) spread(ctx context.Context, refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	f, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return err
	}
	for n, marks := range f.spread() {
		for m, st := range marks {
			if err := w.add(ctx, f.scope[n], n.ref, m, st); err != nil {
				return err
			}
		}
	}
	return nil
}

// link 登记一条关系；已经有了返回 false。
func (w *withheldWriter) link(ctx context.Context, child, parent, kind, name string) (bool, error) {
	n, err := w.q.AddLineage(ctx, db.AddLineageParams{Scope: w.scope, ThreadID: withheldScope(w.scope), Child: child, Parent: parent,
		Kind: kind, Name: truncateBytes(name, maxLineageName), Now: w.now})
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
	if _, err := w.link(ctx, key, id, lineageSame, name); err != nil {
		return err
	}
	return w.spread(ctx, []string{key})
}

// ValidItemKey 报告 key 是草稿附件条目的 key（不是附件或文件 id）。
func ValidItemKey(key string) bool { return isItemKey(key) }

func isItemKey(ref string) bool {
	return withheldRefRE.MatchString(ref) && !isAttachmentRef(ref) && !isLibraryRef(ref)
}

// DerivationInput 登记一个标注副本的来源。
type DerivationInput struct {
	// Child 是副本的条目 key；一个副本只能登记一次。
	Child string
	// Parents 是来源条目的 key 与附件 id；空表示来源是聊天里没有 id 的图片。
	Parents []string
	// Redacted 为真表示副本里画了打码。
	Redacted bool
	Name     string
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
		slices.ContainsFunc(in.Parents, func(r string) bool { return !withheldRefRE.MatchString(r) }):
		return errf(CodeInvalidComposerDraft, "parents must be at most 64 other attachment ids or draft item keys")
	case len(in.Name) > maxLineageName:
		return errf(CodeInvalidComposerDraft, "name is too long")
	}
	return nil
}

// RecordDerivation 登记标注副本的来源，返回之后的不可发送记录。打码副本使来源所在的全部未打码版本不可发送；没打码的副本与它的
// 来源同进退。返回成功时已落盘，调用方之后才让副本进草稿、开始上传。重放同一请求没有变化。
func (s *Service) RecordDerivation(ctx context.Context, threadID string, in DerivationInput) (apigen.WithheldAttachments, error) {
	if err := in.check(); err != nil {
		return apigen.WithheldAttachments{}, err
	}
	return s.updateWithheld(ctx, threadID, in.Device, func(w *withheldWriter) error {
		if err := w.requireUsable(ctx, in.Parents); err != nil {
			return err
		}
		kind, parents := lineagePlain, in.Parents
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
			return nil
		}
		if kind == lineagePlain {
			if err := w.inheritReleased(ctx, in.Child, parents, in.SeenRev); err != nil {
				return err
			}
		}
		for _, p := range parents {
			if _, err := w.link(ctx, in.Child, p, kind, in.Name); err != nil {
				return err
			}
		}
		if kind != lineageRedacted {
			return w.spread(ctx, []string{in.Child})
		}
		return w.withhold(ctx, parents, []string{copyMark + in.Child})
	})
}

// inheritReleased 让新副本沿用来源上主人已经恢复、并且标注时已经看到恢复的标记。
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
			ok, err := w.link(ctx, it.Key, id, lineageSame, it.Name)
			if err != nil {
				return err
			}
			isNew = isNew || ok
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
			if _, err := w.link(ctx, it.Key, key, lineageRedacted, it.Name); err != nil {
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
