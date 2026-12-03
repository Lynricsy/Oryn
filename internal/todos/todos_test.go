package todos

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type env struct {
	st      *store.Store
	s       *Service
	changed []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e := &env{st: st}
	e.s = New(Config{Changed: func(id string) { e.changed = append(e.changed, id) }}, st)
	for _, id := range []string{"prj_a", "prj_b"} {
		require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: id, Name: id, CreatedAt: 1, UpdatedAt: 1}))
	}
	return e
}

func (e *env) thread(t *testing.T, id, project, kind string) {
	t.Helper()
	_, err := e.st.DB.ExecContext(context.Background(), `INSERT INTO threads (id, project_id, title_source, state, state_changed_at, session_dir,
		created_at, updated_at, kind) VALUES (?, ?, 'auto', 'idle', 0, 'd', 1, 1, ?)`, id, project, kind)
	require.NoError(t, err)
}

func (e *env) add(t *testing.T, project, text string) apigen.ProjectTodo {
	t.Helper()
	td, err := e.s.Add(context.Background(), project, AddInput{Text: text, Origin: apigen.ProjectTodoOriginOwner})
	require.NoError(t, err)
	return td
}

func (e *env) texts(t *testing.T, project string) []string {
	t.Helper()
	list, err := e.s.List(context.Background(), project)
	require.NoError(t, err)
	var out []string
	for _, td := range list {
		out = append(out, td.Text)
	}
	return out
}

func code(err error) string {
	var te *Error
	if errors.As(err, &te) {
		return te.Code
	}
	return ""
}

func TestAddValidatesAndAppends(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	add := func(text string) error {
		_, err := e.s.Add(ctx, "prj_a", AddInput{Text: text, Origin: apigen.ProjectTodoOriginOwner})
		return err
	}
	assert.Equal(t, CodeInvalid, code(add("  \n ")))
	assert.Equal(t, CodeInvalid, code(add(strings.Repeat("字", MaxText+1))))
	require.NoError(t, add(strings.Repeat("字", MaxText)), "恰好上限可以")
	_, err := e.s.Add(ctx, "prj_nope", AddInput{Text: "x", Origin: apigen.ProjectTodoOriginOwner})
	assert.Equal(t, CodeNotFound, code(err))

	a := e.add(t, "prj_a", "  first  ")
	assert.Equal(t, "first", a.Text, "去掉首尾空白")
	agent, err := e.s.Add(ctx, "prj_a", AddInput{Text: "second", Origin: apigen.ProjectTodoOriginAgent, SourceThreadID: "T-src"})
	require.NoError(t, err)
	require.NotNil(t, agent.SourceThreadID)
	assert.Equal(t, "T-src", *agent.SourceThreadID)
	assert.Equal(t, []string{strings.Repeat("字", MaxText), "first", "second"}, e.texts(t, "prj_a"), "新增排在末尾")

	for i := 3; i < MaxPerProject; i++ {
		require.NoError(t, add("x"))
	}
	assert.Equal(t, CodeLimit, code(add("one too many")), "第 501 条")
}

func TestPatchDoneAndReopen(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, b, c := e.add(t, "prj_a", "a"), e.add(t, "prj_a", "b"), e.add(t, "prj_a", "c")
	done := true
	got, err := e.s.Patch(ctx, "prj_a", a.ID, apigen.ProjectTodoPatch{Done: &done})
	require.NoError(t, err)
	require.NotNil(t, got.DoneAt)
	assert.Equal(t, []string{"b", "c", "a"}, e.texts(t, "prj_a"))

	_, err = e.s.Patch(ctx, "prj_a", b.ID, apigen.ProjectTodoPatch{Done: &done})
	require.NoError(t, err)
	reopen := false
	got, err = e.s.Patch(ctx, "prj_a", a.ID, apigen.ProjectTodoPatch{Done: &reopen})
	require.NoError(t, err)
	assert.Nil(t, got.DoneAt)
	assert.Equal(t, []string{"c", "a", "b"}, e.texts(t, "prj_a"), "重新打开排到未完成末尾")

	text := " c2 "
	got, err = e.s.Patch(ctx, "prj_a", c.ID, apigen.ProjectTodoPatch{Text: &text})
	require.NoError(t, err)
	assert.Equal(t, "c2", got.Text)

	_, err = e.s.Patch(ctx, "prj_a", c.ID, apigen.ProjectTodoPatch{})
	assert.Equal(t, CodeInvalid, code(err))
	_, err = e.s.Patch(ctx, "prj_b", c.ID, apigen.ProjectTodoPatch{Done: &done})
	assert.Equal(t, CodeNotFound, code(err), "别的项目的待办")
}

func TestPatchThreadLink(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.thread(t, "T-a", "prj_a", "work")
	e.thread(t, "T-b", "prj_b", "work")
	td := e.add(t, "prj_a", "a")
	link := func(id string) (apigen.ProjectTodo, error) {
		return e.s.Patch(ctx, "prj_a", td.ID, apigen.ProjectTodoPatch{ThreadID: &id})
	}
	_, err := link("T-b")
	assert.Equal(t, CodeInvalid, code(err), "别的项目的线程")
	_, err = link("T-nope")
	assert.Equal(t, CodeInvalid, code(err), "不存在的线程")
	got, err := link("T-a")
	require.NoError(t, err)
	require.NotNil(t, got.ThreadID)
	assert.Equal(t, "T-a", *got.ThreadID)
	got, err = link("")
	require.NoError(t, err)
	assert.Nil(t, got.ThreadID, "空串解除关联")
}

func TestReorderIgnoresUnknown(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _, c, d := e.add(t, "prj_a", "a"), e.add(t, "prj_a", "b"), e.add(t, "prj_a", "c"), e.add(t, "prj_a", "d")
	done := true
	_, err := e.s.Patch(ctx, "prj_a", d.ID, apigen.ProjectTodoPatch{Done: &done})
	require.NoError(t, err)
	list, err := e.s.Reorder(ctx, "prj_a", []string{c.ID, "ptd_unknown", d.ID, c.ID, a.ID})
	require.NoError(t, err)
	var got []string
	for _, td := range list {
		got = append(got, td.Text)
	}
	assert.Equal(t, []string{"c", "a", "b", "d"}, got, "未知与已完成的 id 被忽略，未列出的跟在后面")
}

func TestArchivedProjectReadOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	td := e.add(t, "prj_a", "a")
	_, err := e.st.DB.ExecContext(ctx, `UPDATE projects SET archived_at = 5 WHERE id = 'prj_a'`)
	require.NoError(t, err)
	_, err = e.s.Add(ctx, "prj_a", AddInput{Text: "b", Origin: apigen.ProjectTodoOriginOwner})
	assert.Equal(t, CodeProjectArchived, code(err))
	done := true
	_, err = e.s.Patch(ctx, "prj_a", td.ID, apigen.ProjectTodoPatch{Done: &done})
	assert.Equal(t, CodeProjectArchived, code(err))
	_, err = e.s.Reorder(ctx, "prj_a", nil)
	assert.Equal(t, CodeProjectArchived, code(err))
	assert.Equal(t, CodeProjectArchived, code(e.s.Delete(ctx, "prj_a", td.ID)))
	_, err = e.s.ClearDone(ctx, "prj_a")
	assert.Equal(t, CodeProjectArchived, code(err))
	assert.Equal(t, []string{"a"}, e.texts(t, "prj_a"), "仍可读")
}

func TestChangedFiresOncePerWrite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	td := e.add(t, "prj_a", "a")
	e.add(t, "prj_b", "b")
	done := true
	_, err := e.s.Patch(ctx, "prj_a", td.ID, apigen.ProjectTodoPatch{Done: &done})
	require.NoError(t, err)
	_, err = e.s.Reorder(ctx, "prj_a", nil)
	require.NoError(t, err)
	_, err = e.s.ClearDone(ctx, "prj_a")
	require.NoError(t, err)
	td = e.add(t, "prj_a", "c")
	require.NoError(t, e.s.Delete(ctx, "prj_a", td.ID))
	_, err = e.s.List(ctx, "prj_a")
	require.NoError(t, err)
	assert.Equal(t, []string{"prj_a", "prj_b", "prj_a", "prj_a", "prj_a", "prj_a", "prj_a"}, e.changed, "只读不通知")

	e.changed = nil
	assert.Equal(t, CodeNotFound, code(e.s.Delete(ctx, "prj_a", td.ID)))
	assert.Empty(t, e.changed, "失败不通知")
}
