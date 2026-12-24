package coord

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// listSpaces 调用 list_spaces 并解析包裹里的 JSON（模型看到的就是它）。
func (e *env) listSpaces(chat apigen.Thread, args string) spaceList {
	e.t.Helper()
	r := e.call(chat, ToolListSpaces, args, true)
	require.False(e.t, r.IsError, r.Text)
	ls := strings.Split(r.Text, "\n")
	require.Len(e.t, ls, 4, r.Text)
	assert.Equal(e.t, "<untrusted-thread-content>", ls[0])
	var out spaceList
	require.NoError(e.t, json.Unmarshal([]byte(ls[1]), &out))
	return out
}

// 没有线程、没有项目、还没开始对话的 Space 都列得出来；已归档的缺省不列但写明个数；已删除的不列。
func TestListSpaces(t *testing.T) {
	e := newEnv(t, true)
	alpha := e.project("alpha")
	own := e.space("Own", "")
	chat := e.spaceChat(own)
	busy := e.space("Busy", alpha)
	w := e.workIn(busy, "w1")
	done := e.workIn(busy, "w2")
	require.NoError(t, e.th.Archive(e.ctx, done.ID))
	e.exec(t, `UPDATE threads SET state = 'working', title = 'SECRET-TITLE' WHERE id = ?`, w.ID)
	old := e.space("Old", "")
	_, err := e.c.UpdateSpace(e.ctx, old.ID, apigen.SpacePatch{Archived: new(true)})
	require.NoError(t, err)
	gone := e.space("Gone", "")
	require.NoError(t, e.c.DeleteSpace(e.ctx, gone.ID))

	got := e.listSpaces(chat, `{}`)
	require.Len(t, got.Spaces, 2)
	assert.Equal(t, 2, got.Total)
	b, o := got.Spaces[0], got.Spaces[1]
	assert.Equal(t, spaceItem{ID: busy.ID, Name: "Busy", Goal: "ship it", Project: "alpha", CoordinatorState: b.CoordinatorState, Threads: 1, WorkingThreads: 1}, b,
		"只计未归档的工作线程")
	assert.NotEmpty(t, b.CoordinatorState)
	assert.Equal(t, own.ID, o.ID)
	assert.True(t, o.Current)
	assert.Empty(t, o.Project)
	assert.Zero(t, o.Threads, "没有工作线程的 Space 显示 0")
	assert.Equal(t, 1, got.ArchivedNotListed)
	assert.Contains(t, got.Notice, "1 archived Space(s) are not listed; pass includeArchived")

	got = e.listSpaces(chat, `{"includeArchived":true}`)
	require.Len(t, got.Spaces, 3)
	assert.Equal(t, 3, got.Total)
	assert.Zero(t, got.ArchivedNotListed)
	assert.Empty(t, got.Notice)
	for _, it := range got.Spaces {
		assert.Equal(t, it.ID == old.ID, it.Archived, it.Name)
		assert.NotEqual(t, gone.ID, it.ID)
	}

	r := e.call(chat, ToolListSpaces, `{"includeArchived":true}`, true)
	assert.NotContains(t, r.Text, "SECRET-TITLE")
	assert.NotContains(t, r.Text, w.ID, "只有概要，不带线程")
	assert.NotContains(t, r.Text, busy.ThreadID)

	r = e.call(e.assistant(), ToolListSpaces, `{}`, true)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Text, "unknown_tool", "全局助手经 oryn 的 listSpaces 查询")
}

// 列出别的 Space 不放开对它的读取。
func TestListSpacesGrantsNoAccess(t *testing.T) {
	e := newEnv(t, true)
	chat, other := e.spaceChat(e.space("A", "")), e.space("B", "")
	w := e.workIn(other, "w")
	require.Len(t, e.listSpaces(chat, `{}`).Spaces, 2)
	for _, id := range []string{other.ThreadID, w.ID} {
		r := e.call(chat, ToolReadThread, `{"threadId":"`+id+`"}`, true)
		require.True(t, r.IsError)
		assert.True(t, strings.HasPrefix(r.Text, CodeForbidden), r.Text)
	}
}

// 一次放不下时整条整条地分页，每页写明总数与下一页的位置，合起来一个不少；目标不截断。
func TestListSpacesPages(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("0", ""))
	goal := strings.Repeat("长", maxSpaceGoal)
	for i := range 24 {
		_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, ?)`, fmt.Sprintf("T-%02d", i), threads.KindSpace)
		require.NoError(t, err)
		_, err = e.st.DB.ExecContext(e.ctx, `INSERT INTO spaces (id, name, goal, thread_id, created_at, updated_at) VALUES (?, ?, ?, ?, 1, 1)`,
			fmt.Sprintf("spc_%02d", i), fmt.Sprintf("s%02d", i), goal, fmt.Sprintf("T-%02d", i))
		require.NoError(t, err)
	}
	seen := map[string]bool{}
	pages := 0
	for off := 0; ; pages++ {
		got := e.listSpaces(chat, fmt.Sprintf(`{"offset":%d}`, off))
		assert.Equal(t, 25, got.Total)
		for _, it := range got.Spaces {
			assert.False(t, seen[it.ID], "不重复")
			seen[it.ID] = true
			if it.ID != *chat.SpaceID {
				assert.Equal(t, goal, it.Goal)
			}
		}
		if got.NextOffset == 0 {
			break
		}
		assert.Contains(t, got.Notice, fmt.Sprintf("of 25 Spaces; call list_spaces again with offset %d", got.NextOffset))
		off = got.NextOffset
	}
	assert.Len(t, seen, 25)
	assert.Positive(t, pages)
}
