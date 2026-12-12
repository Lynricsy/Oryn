package wsinspect

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M53：关联仓库在 tree 之后按挂载名比对；源端有、恢复端没有的挂载报 linked.<名>，只在恢复端出现的不算不一致。
func TestDiffLinked(t *testing.T) {
	sum := "abc"
	base := func() apigen.WorkspaceInspect {
		return apigen.WorkspaceInspect{
			Mode: apigen.WorkspaceArchiveGit, Root: apigen.WorkspaceRootRepo, Head: "ref:refs/heads/main", Tree: "t",
			Refs: []apigen.WorkspaceRef{}, Threads: map[string]string{},
			Linked: map[string]apigen.WorkspaceLinkedInspect{
				"alpha": {Head: "ref:refs/heads/main", Refs: []apigen.WorkspaceRef{{Name: "refs/heads/main", Oid: "1"}}, Tree: "a"},
				"beta":  {Head: "ref:refs/heads/main", Tree: "b", TreeEntries: []apigen.WorkspaceTreeEntry{{Path: "x", Type: apigen.WorkspaceTreeFile, Sha256: &sum}}},
			},
		}
	}
	assert.True(t, Diff(base(), base()).OK())

	got := base()
	l := got.Linked["alpha"]
	l.Head = "sha:2"
	got.Linked["alpha"] = l
	assert.Equal(t, "linked.alpha.head", Diff(base(), got).String())

	got = base()
	l = got.Linked["alpha"]
	l.Refs = []apigen.WorkspaceRef{{Name: "refs/heads/main", Oid: "9"}}
	got.Linked["alpha"] = l
	assert.Equal(t, "linked.alpha.refs", Diff(base(), got).String())

	got = base()
	other := "def"
	l = got.Linked["beta"]
	l.Tree = "b2"
	l.TreeEntries = []apigen.WorkspaceTreeEntry{{Path: "x", Type: apigen.WorkspaceTreeFile, Sha256: &other}}
	got.Linked["beta"] = l
	assert.Equal(t, Mismatch{Field: "linked.beta.tree", Path: "x"}, Diff(base(), got))

	got = base()
	delete(got.Linked, "beta")
	assert.Equal(t, Mismatch{Field: "linked.beta"}, Diff(base(), got), "源端的挂载在恢复端缺失")

	got = base()
	got.Linked["gamma"] = apigen.WorkspaceLinkedInspect{Head: "ref:refs/heads/main"}
	assert.True(t, Diff(base(), got).OK(), "恢复端新克隆的挂载不算不一致")

	// 顶层字段先于关联仓库
	got = base()
	got.Tree = "t2"
	delete(got.Linked, "alpha")
	assert.Equal(t, "tree", Diff(base(), got).Field)
}
