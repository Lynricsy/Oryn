package orbdrt

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 撤回与恢复不惊动 agent：主人发下一条消息时，扩展拿当前分支上有哪几轮、已经说过哪几件来问，这里答还有什么要说。
// 说没说过记在对话分支里（那条说明的 details），不记在环境里：切换分支、回退、撤销回退之后，每条分支上都恰好知道该知道的。

const (
	// noticeFiles 是说明里一次撤回至多列出的文件数。
	noticeFiles = 40
	// restoreKeep 是留着待告诉 agent 的恢复次数，与撤回的留存数一致。
	restoreKeep = undoKeep
)

// undoLeft 是撤回时清单里有、但没有撤的一项。
type undoLeft struct {
	Path  string   `json:"path"`
	Turns []string `json:"turns"`
}

// undoRestored 是一次恢复放回来的文件。
type undoRestored struct {
	ID    string              `json:"id"`
	Undo  string              `json:"undo"`
	Repos []undoRestoredFiles `json:"repos"`
}

type undoRestoredFiles struct {
	Mount string   `json:"mount,omitempty"`
	Top   string   `json:"top"`
	Paths []string `json:"paths"`
}

func (st *undoState) addRestored(undo string, repos []undoRestoredFiles) {
	n := 0
	for _, r := range st.Restores {
		if r.Undo == undo {
			n++
		}
	}
	st.Restores = append(st.Restores, undoRestored{ID: undo + "." + strconv.Itoa(n+1), Undo: undo, Repos: repos})
	if over := len(st.Restores) - restoreKeep; over > 0 {
		st.Restores = slices.Delete(st.Restores, 0, over)
	}
}

// undoNoticeCall 实现 undo.notice。正在写的撤回写完才答。
func (r *Runtime) undoNoticeCall(params json.RawMessage) (any, error) {
	var p orbsock.UndoNoticeParams
	if err := decodeSock(params, &p); err != nil {
		return nil, err
	}
	r.undoMu.RLock()
	st, err := r.readUndoState()
	r.undoMu.RUnlock()
	if err != nil {
		return nil, err
	}
	return st.notice(p), nil
}

type noticeFile struct{ top, path string }

// notice 写出这条分支还不知道的撤回与恢复。只说分支上有的轮次；没说过就恢复了的一概不提。
func (st *undoState) notice(p orbsock.UndoNoticeParams) orbsock.UndoNoticeResult {
	var res orbsock.UndoNoticeResult
	label := map[string]string{}
	for _, t := range p.Turns {
		label[t.ID] = t.Text
	}
	onBranch := func(turns []string) bool {
		return slices.ContainsFunc(turns, func(t string) bool { _, ok := label[t]; return ok })
	}
	undone := map[noticeFile]bool{} // 此刻撤回着的
	for _, u := range st.Undos {
		for _, repo := range u.Repos {
			for _, f := range repo.Files {
				if onBranch(f.Turns) {
					undone[noticeFile{repo.Top, f.Path}] = true
				}
			}
		}
	}
	var b strings.Builder
	for _, u := range st.Undos {
		if slices.Contains(p.Told, u.ID) {
			continue
		}
		var files, left []string
		for _, repo := range u.Repos {
			for _, f := range repo.Files {
				if onBranch(f.Turns) {
					files = append(files, describeUndone(repo, f.TurnUndoFile))
				}
			}
			for _, f := range repo.Left {
				if onBranch(f.Turns) && !undone[noticeFile{repo.Top, f.Path}] {
					left = append(left, noticePath(repo.Mount, repo.Top, f.Path))
				}
			}
		}
		if len(files) == 0 {
			continue
		}
		res.Told = append(res.Told, u.ID)
		for _, r := range st.Restores { // 列出的已经是恢复之后还撤着的
			if r.Undo == u.ID {
				res.Told = append(res.Told, r.ID)
			}
		}
		var names []string
		for _, t := range p.Turns {
			if slices.Contains(u.Turns, t.ID) && t.Text != "" {
				names = append(names, "「"+t.Text+"」")
			}
		}
		fmt.Fprintf(&b, "\n撤回了%s这%s的文件改动：\n", strings.Join(names, "、"), map[bool]string{true: "一轮", false: "几轮"}[len(names) < 2])
		writeNoticeList(&b, files)
		if len(left) > 0 {
			b.WriteString("这些文件没有撤回，还是现在的样子：\n")
			writeNoticeList(&b, left)
		}
	}
	for _, r := range st.Restores {
		if !slices.Contains(p.Told, r.Undo) || slices.Contains(p.Told, r.ID) {
			continue
		}
		res.Told = append(res.Told, r.ID)
		var files []string
		for _, repo := range r.Repos {
			for _, path := range repo.Paths {
				if !undone[noticeFile{repo.Top, path}] { // 之后又撤回了的，上面已经说了
					files = append(files, noticePath(repo.Mount, repo.Top, path))
				}
			}
		}
		if len(files) > 0 {
			b.WriteString("\n之前告诉过你撤回了的这些文件，主人又恢复了，那次改动重新生效：\n")
			writeNoticeList(&b, files)
		}
	}
	if b.Len() > 0 {
		res.Text = "[Oryn] 主人在界面上动过工作区里的文件，和你在上文看到的不一样了。提交记录与暂存区没有动，没有列出的改动都还在。\n" + b.String() +
			"\n以文件现在的内容为准，要用时重新读；除非主人要求，不要把撤回的改动重做一遍。"
	}
	return res
}

func writeNoticeList(b *strings.Builder, lines []string) {
	for _, s := range lines[:min(len(lines), noticeFiles)] {
		b.WriteString("- " + s + "\n")
	}
	if len(lines) > noticeFiles {
		fmt.Fprintf(b, "- …等共 %d 个文件\n", len(lines))
	}
}

func describeUndone(repo undoRecordRepo, f apigen.TurnUndoFile) string {
	p := noticePath(repo.Mount, repo.Top, f.Path)
	switch f.Action {
	case apigen.TurnUndoDelete:
		return p + "（已删除，它是那时新建的）"
	case apigen.TurnUndoCreate:
		return p + "（已放回来，它是那时删掉的）"
	case apigen.TurnUndoRename:
		if f.OldPath != nil {
			return p + " 改回原名 " + noticePath(repo.Mount, repo.Top, *f.OldPath)
		}
	}
	return p
}

// noticePath 是写给 agent 的路径：主仓库内用相对路径，关联仓库用绝对路径。文件名里的控制字符转义，免得它冒充说明的下一行。
func noticePath(mount, top, path string) string {
	if mount != "" {
		path = top + "/" + path
	}
	if strings.ContainsFunc(path, unicode.IsControl) {
		return strconv.Quote(path)
	}
	return path
}
