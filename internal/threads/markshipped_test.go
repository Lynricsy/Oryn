package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestMarkShipped(t *testing.T) {
	f := newFixture(t, Config{})
	w := f.thread(f.orb("ready"), "idle")

	require.NoError(t, f.s.MarkShipped(f.ctx, w.id, 1234))
	got, err := f.s.Get(f.ctx, w.id)
	require.NoError(t, err)
	require.NotNil(t, got.ShippedAt)
	assert.EqualValues(t, 1234, *got.ShippedAt)
	assert.Nil(t, got.ArchivedAt, "合并即交付不归档")

	// 已有 shipped_at 时不改写
	require.NoError(t, f.s.MarkShipped(f.ctx, w.id, 9999))
	got, err = f.s.Get(f.ctx, w.id)
	require.NoError(t, err)
	assert.EqualValues(t, 1234, *got.ShippedAt)

	assert.ErrorIs(t, f.s.MarkShipped(f.ctx, "T-missing", 1), ErrNotFound)
}

func TestShipCompletesLinkedTodos(t *testing.T) {
	var changed []string
	f := newFixture(t, Config{ProjectTodosChanged: func(id string) { changed = append(changed, id) }})
	orb := f.orb("ready")
	w, other := f.thread(orb, "idle"), f.thread(orb, "idle")
	require.NoError(t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: "prj_a", Name: "a", CreatedAt: 1, UpdatedAt: 1}))
	todo := func(id, thread string, doneAt *int64) {
		require.NoError(t, f.st.Q.InsertProjectTodo(f.ctx, db.InsertProjectTodoParams{ID: id, ProjectID: "prj_a", Text: id, Position: 1,
			Origin: "owner", CreatedAt: 1, UpdatedAt: 1}))
		_, err := f.st.Q.UpdateProjectTodo(f.ctx, db.UpdateProjectTodoParams{Text: id, Position: 1, DoneAt: doneAt, ThreadID: &thread,
			UpdatedAt: 1, ID: id, ProjectID: "prj_a"})
		require.NoError(t, err)
	}
	doneAt := func(id string) *int64 {
		r, err := f.st.Q.GetProjectTodo(f.ctx, db.GetProjectTodoParams{ID: id, ProjectID: "prj_a"})
		require.NoError(t, err)
		return r.DoneAt
	}
	old := int64(7)
	todo("ptd_open", w.id, nil)
	todo("ptd_done", w.id, &old)
	todo("ptd_other", other.id, nil)

	require.NoError(t, f.s.MarkShipped(f.ctx, w.id, 1234))
	require.NotNil(t, doneAt("ptd_open"))
	assert.EqualValues(t, 1234, *doneAt("ptd_open"), "关联的未完成待办随交付完成")
	assert.EqualValues(t, 7, *doneAt("ptd_done"), "已完成的不改")
	assert.Nil(t, doneAt("ptd_other"), "别的线程的不动")
	assert.Equal(t, []string{"prj_a"}, changed)

	shipped := true
	_, err := f.s.Patch(f.ctx, other.id, apigen.ThreadPatch{Shipped: &shipped})
	require.NoError(t, err)
	assert.NotNil(t, doneAt("ptd_other"), "Patch 交付同样完成")
	assert.Equal(t, []string{"prj_a", "prj_a"}, changed)

	unship := false
	_, err = f.s.Patch(f.ctx, other.id, apigen.ThreadPatch{Shipped: &unship})
	require.NoError(t, err)
	assert.NotNil(t, doneAt("ptd_other"), "取消交付不重新打开")
	assert.Len(t, changed, 2)
}
