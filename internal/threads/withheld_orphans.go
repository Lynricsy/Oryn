package threads

import (
	"context"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orphanBatch 是一个写事务里清掉的版本数：清理不能长时间占着唯一的写连接。
const orphanBatch = 500

// DropOrphanMarks 清掉没有用处的来源关系与不可发送记录：对话删除后留下的（thread_id 为空），以及首页早于 before 的。
//
// 按整个家族（连通分量）判断：同源的版本里只要还有一个文件、一行属于还在的对话、或一行是首页近期的，就全部留下。中间那几段的
// 文件和对话都删掉了也一样，没有它们，之后打的码传不到另一头。
func DropOrphanMarks(ctx context.Context, st *store.Store, before int64) error {
	q := st.Reader()
	// 先读文件再读记录：其间新出现的文件，它的记录属于还在的对话或是首页近期的，照样留下
	files, err := q.ListRecordedFiles(ctx)
	if err != nil {
		return err
	}
	links, err := q.ListLineageLinks(ctx)
	if err != nil {
		return err
	}
	marks, err := q.ListMarkedRefs(ctx)
	if err != nil {
		return err
	}
	fam := families{}
	for _, l := range links {
		child := nodeOf(l.Scope, l.Child)
		if l.Kind != lineageRoot {
			fam.join(child, nodeOf(l.Scope, l.Parent))
		}
	}
	used := map[lineageNode]bool{}
	for _, f := range files {
		used[fam.find(nodeOf("", f))] = true
	}
	for _, l := range links {
		if l.ThreadID != nil || l.Scope == HomeComposerID && l.CreatedAt >= before {
			used[fam.find(nodeOf(l.Scope, l.Child))] = true
		}
	}
	for _, m := range marks {
		if m.ThreadID != nil {
			used[fam.find(nodeOf(m.Scope, m.Ref))] = true
		}
	}
	dead := map[lineageNode]bool{} // 这里 scope 是记录所在的输入框
	for _, l := range links {
		if l.ThreadID == nil && !used[fam.find(nodeOf(l.Scope, l.Child))] {
			dead[lineageNode{l.Scope, l.Child}] = true
		}
	}
	for _, m := range marks {
		if m.ThreadID == nil && m.Scope != HomeComposerID && !used[fam.find(nodeOf(m.Scope, m.Ref))] {
			dead[lineageNode{m.Scope, m.Ref}] = true
		}
	}
	list := make([]lineageNode, 0, len(dead))
	for n := range dead {
		list = append(list, n)
	}
	for part := range slices.Chunk(list, orphanBatch) {
		err := st.Tx(ctx, func(q *db.Queries) error {
			for _, n := range part {
				if n.scope != HomeComposerID {
					if err := q.DeleteOrphanMarks(ctx, db.DeleteOrphanMarksParams{Scope: n.scope, Ref: n.ref}); err != nil {
						return err
					}
				}
				if err := q.DeleteOrphanLineage(ctx, db.DeleteOrphanLineageParams{Scope: n.scope, Child: n.ref}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// families 是图片版本的并查集；没有出现过的版本自成一家。
type families map[lineageNode]lineageNode

func (f families) find(n lineageNode) lineageNode {
	root := n
	for p, ok := f[root]; ok; p, ok = f[root] {
		root = p
	}
	for n != root {
		n, f[n] = f[n], root
	}
	return root
}

func (f families) join(a, b lineageNode) {
	if a, b = f.find(a), f.find(b); a != b {
		f[a] = b
	}
}
