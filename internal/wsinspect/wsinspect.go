// Package wsinspect 比较两份工作区比对项（apigen.WorkspaceInspect，M39 docs/plan-m39.md 第 4、6 节）：源端在导出时算一份，
// 恢复端（验收沙箱或新 orb）导入后算一份，全部字段相等才算恢复一致。orbd 与控制面共用这一份规则，所以单独成包、只依赖 apigen。
package wsinspect

import (
	"maps"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// Mismatch 是第一处不一致：Field 是字段名（线程摘要为 `threads.<id>`），Path 是 `tree` 不一致时的首个差异路径
// （两边都带 treeEntries 时才有）。零值表示一致。
type Mismatch struct {
	Field string
	Path  string
}

// OK 报告两份比对项是否一致。
func (m Mismatch) OK() bool { return m.Field == "" }

// String 返回 `field` 或 `field:path`（一致时为空串）；控制面的错误文本 `inspect_mismatch:<String()>` 用它。
func (m Mismatch) String() string {
	if m.Path == "" {
		return m.Field
	}
	return m.Field + ":" + m.Path
}

// Diff 按固定顺序逐字段比较 want（源端）与 got（恢复端），返回第一处不一致。treeEntries 不参与比较，只用来定位 tree 的差异路径。
func Diff(want, got apigen.WorkspaceInspect) Mismatch {
	switch {
	case want.Mode != got.Mode:
		return Mismatch{Field: "mode"}
	case want.Root != got.Root:
		return Mismatch{Field: "root"}
	case want.Head != got.Head:
		return Mismatch{Field: "head"}
	case !slices.Equal(want.Refs, got.Refs):
		return Mismatch{Field: "refs"}
	case want.IndexTree != got.IndexTree:
		return Mismatch{Field: "indexTree"}
	case want.Status != got.Status:
		return Mismatch{Field: "status"}
	case want.Shallow != got.Shallow:
		return Mismatch{Field: "shallow"}
	}
	ids := slices.Sorted(maps.Keys(want.Threads))
	for id := range got.Threads {
		if _, ok := want.Threads[id]; !ok {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		w, wok := want.Threads[id]
		g, gok := got.Threads[id]
		if wok != gok || w != g {
			return Mismatch{Field: "threads." + id}
		}
	}
	if want.Backup != got.Backup {
		return Mismatch{Field: "backup"}
	}
	if want.Tree != got.Tree {
		return Mismatch{Field: "tree", Path: FirstEntryDiff(want.TreeEntries, got.TreeEntries)}
	}
	return Mismatch{}
}

// FirstEntryDiff 返回两份清单（均按路径字节序排序）中按路径顺序第一条不同的路径：任一字段不同、或只在一边出现。
// 任一边为空（没带逐项清单）或完全相同时返回空串。
func FirstEntryDiff(a, b []apigen.WorkspaceTreeEntry) string {
	if len(a) == 0 || len(b) == 0 {
		return ""
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i].Path < b[j].Path:
			return a[i].Path
		case a[i].Path > b[j].Path:
			return b[j].Path
		case !sameEntry(a[i], b[j]):
			return a[i].Path
		}
		i++
		j++
	}
	if i < len(a) {
		return a[i].Path
	}
	if j < len(b) {
		return b[j].Path
	}
	return ""
}

func sameEntry(a, b apigen.WorkspaceTreeEntry) bool {
	return a.Type == b.Type && a.Mode == b.Mode && a.Size == b.Size && deref(a.Sha256) == deref(b.Sha256) && deref(a.Target) == deref(b.Target)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
