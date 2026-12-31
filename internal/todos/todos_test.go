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

func TestClearDoneScope(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	a, b := e.add(t, "prj_a", "甲"), e.add(t, "prj_b", "乙")
	for project, id := range map[string]string{"prj_a": a.ID, "prj_b": b.ID} {
		_, err := e.s.Patch(ctx, project, id, apigen.ProjectTodoPatch{Done: new(true)}, apigen.ProjectTodoEditorOwner)
		require.NoError(t, err)
	}
	_, err := e.s.ClearDone(ctx, "prj_a", make([]string, MaxPerProject+1))
	require.Equal(t, CodeInvalid, code(err))
	for _, ids := range [][]string{{}, {b.ID}} {
		left, err := e.s.ClearDone(ctx, "prj_a", ids)
		require.NoError(t, err)
		require.Len(t, left, 1)
		assert.Equal(t, a.ID, left[0].ID)
	}
	ids := make([]string, MaxPerProject)
	ids[MaxPerProject-1] = a.ID
	left, err := e.s.ClearDone(ctx, "prj_a", ids)
	require.NoError(t, err)
	assert.Empty(t, left)
	assert.Equal(t, []string{"乙"}, e.texts(t, "prj_b"))
}

func TestPatchDoneAndReopen(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, b, c := e.add(t, "prj_a", "a"), e.add(t, "prj_a", "b"), e.add(t, "prj_a", "c")
	done := true
	got, err := e.s.Patch(ctx, "prj_a", a.ID, apigen.ProjectTodoPatch{Done: &done}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	require.NotNil(t, got.DoneAt)
	assert.Equal(t, []string{"b", "c", "a"}, e.texts(t, "prj_a"))

	_, err = e.s.Patch(ctx, "prj_a", b.ID, apigen.ProjectTodoPatch{Done: &done}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	reopen := false
	got, err = e.s.Patch(ctx, "prj_a", a.ID, apigen.ProjectTodoPatch{Done: &reopen}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	assert.Nil(t, got.DoneAt)
	assert.Equal(t, []string{"c", "a", "b"}, e.texts(t, "prj_a"), "重新打开排到未完成末尾")

	text := " c2 "
	got, err = e.s.Patch(ctx, "prj_a", c.ID, apigen.ProjectTodoPatch{Text: &text}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	assert.Equal(t, "c2", got.Text)

	_, err = e.s.Patch(ctx, "prj_a", c.ID, apigen.ProjectTodoPatch{}, apigen.ProjectTodoEditorOwner)
	assert.Equal(t, CodeInvalid, code(err))
	_, err = e.s.Patch(ctx, "prj_b", c.ID, apigen.ProjectTodoPatch{Done: &done}, apigen.ProjectTodoEditorOwner)
	assert.Equal(t, CodeNotFound, code(err), "别的项目的待办")
}

func TestPatchThreadLink(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.thread(t, "T-a", "prj_a", "work")
	e.thread(t, "T-b", "prj_b", "work")
	td := e.add(t, "prj_a", "a")
	link := func(id string) (apigen.ProjectTodo, error) {
		return e.s.Patch(ctx, "prj_a", td.ID, apigen.ProjectTodoPatch{ThreadID: &id}, apigen.ProjectTodoEditorOwner)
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
	_, err := e.s.Patch(ctx, "prj_a", d.ID, apigen.ProjectTodoPatch{Done: &done}, apigen.ProjectTodoEditorOwner)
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
	_, err = e.s.Patch(ctx, "prj_a", td.ID, apigen.ProjectTodoPatch{Done: &done}, apigen.ProjectTodoEditorOwner)
	assert.Equal(t, CodeProjectArchived, code(err))
	_, err = e.s.Reorder(ctx, "prj_a", nil)
	assert.Equal(t, CodeProjectArchived, code(err))
	assert.Equal(t, CodeProjectArchived, code(e.s.Delete(ctx, "prj_a", td.ID)))
	_, err = e.s.ClearDone(ctx, "prj_a", nil)
	assert.Equal(t, CodeProjectArchived, code(err))
	assert.Equal(t, []string{"a"}, e.texts(t, "prj_a"), "仍可读")
}

func TestChangedFiresOncePerWrite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	td := e.add(t, "prj_a", "a")
	e.add(t, "prj_b", "b")
	done := true
	_, err := e.s.Patch(ctx, "prj_a", td.ID, apigen.ProjectTodoPatch{Done: &done}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	_, err = e.s.Reorder(ctx, "prj_a", nil)
	require.NoError(t, err)
	_, err = e.s.ClearDone(ctx, "prj_a", nil)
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

// orb 内 agent 只能更正、撤回本线程登记、未完成、未派出的待办；其余由主人决定。
func TestEditOwnAndRemoveOwnOnlyTouchOwnOpenTodos(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.thread(t, "T-work", "prj_a", "work")
	byAgent := func(thread, text string) apigen.ProjectTodo {
		t.Helper()
		td, err := e.s.Add(ctx, "prj_a", AddInput{Text: text, Origin: apigen.ProjectTodoOriginAgent, SourceThreadID: thread})
		require.NoError(t, err)
		return td
	}
	mine := byAgent("T-me", "写错了")
	other := byAgent("T-other", "别的线程的")
	owner := e.add(t, "prj_a", "主人的")
	done := byAgent("T-me", "已完成的")
	yes := true
	_, err := e.s.Patch(ctx, "prj_a", done.ID, apigen.ProjectTodoPatch{Done: &yes}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	taken := byAgent("T-me", "已派出的")
	work := "T-work"
	_, err = e.s.Patch(ctx, "prj_a", taken.ID, apigen.ProjectTodoPatch{ThreadID: &work}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	e.changed = nil

	for _, id := range []string{other.ID, owner.ID, done.ID, taken.ID} {
		_, err := e.s.EditOwn(ctx, "prj_a", "T-me", id, "x")
		assert.Equal(t, CodeForbidden, code(err), id)
		assert.Equal(t, CodeForbidden, code(e.s.RemoveOwn(ctx, "prj_a", "T-me", id)), id)
	}
	_, err = e.s.EditOwn(ctx, "prj_b", "T-me", mine.ID, "x")
	assert.Equal(t, CodeNotFound, code(err), "别的项目里看不到")
	_, err = e.s.EditOwn(ctx, "prj_a", "T-me", mine.ID, "  ")
	assert.Equal(t, CodeInvalid, code(err))
	assert.Empty(t, e.changed, "被拒绝的不通知")
	assert.ElementsMatch(t, []string{"写错了", "别的线程的", "主人的", "已完成的", "已派出的"}, e.texts(t, "prj_a"), "被拒绝的一条都没动")

	before := positionOf(t, e, mine.ID)
	got, err := e.s.EditOwn(ctx, "prj_a", "T-me", mine.ID, " 改对了 ")
	require.NoError(t, err)
	assert.Equal(t, "改对了", got.Text)
	assert.Equal(t, apigen.ProjectTodoOriginAgent, got.Origin)
	require.NotNil(t, got.SourceThreadID)
	assert.Equal(t, "T-me", *got.SourceThreadID)
	assert.Equal(t, before, positionOf(t, e, mine.ID), "位置不变")

	require.NoError(t, e.s.RemoveOwn(ctx, "prj_a", "T-me", mine.ID))
	assert.Equal(t, CodeNotFound, code(e.s.RemoveOwn(ctx, "prj_a", "T-me", mine.ID)))
	assert.NotContains(t, e.texts(t, "prj_a"), "改对了")
	assert.Equal(t, []string{"prj_a", "prj_a"}, e.changed)
}

// orb 内 agent 能勾选项目里任何未完成的待办并附提交；已完成的不覆盖，主人重新打开时清掉勾选记录。
func TestCompleteAnyOpenTodo(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.thread(t, "T-work", "prj_a", "work")
	owner := e.add(t, "prj_a", "主人登记、已派出的")
	work := "T-work"
	_, err := e.s.Patch(ctx, "prj_a", owner.ID, apigen.ProjectTodoPatch{ThreadID: &work}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	plain := e.add(t, "prj_a", "不附提交")
	e.changed = nil

	_, err = e.s.Complete(ctx, "prj_a", "T-me", owner.ID, "not-a-hash")
	assert.Equal(t, CodeInvalid, code(err))
	_, err = e.s.Complete(ctx, "prj_a", "T-me", owner.ID, "abc12")
	assert.Equal(t, CodeInvalid, code(err), "短于 7 位")
	_, err = e.s.Complete(ctx, "prj_b", "T-me", owner.ID, "")
	assert.Equal(t, CodeNotFound, code(err), "别的项目里看不到")
	assert.Empty(t, e.changed, "被拒绝的不通知")

	got, err := e.s.Complete(ctx, "prj_a", "T-me", owner.ID, " ABCDEF1234 ")
	require.NoError(t, err)
	require.NotNil(t, got.DoneAt)
	require.NotNil(t, got.DoneThreadID)
	assert.Equal(t, "T-me", *got.DoneThreadID)
	require.NotNil(t, got.DoneCommit)
	assert.Equal(t, "abcdef1234", *got.DoneCommit, "去空白、转小写")
	require.NotNil(t, got.ThreadID)
	assert.Equal(t, "T-work", *got.ThreadID, "承接线程不变")

	_, err = e.s.Complete(ctx, "prj_a", "T-other", owner.ID, "")
	assert.Equal(t, CodeInvalid, code(err), "已完成的不覆盖别人的勾选记录")

	got, err = e.s.Complete(ctx, "prj_a", "T-me", plain.ID, "")
	require.NoError(t, err)
	assert.NotNil(t, got.DoneThreadID)
	assert.Nil(t, got.DoneCommit)
	assert.Equal(t, []string{"prj_a", "prj_a"}, e.changed)

	no := false
	got, err = e.s.Patch(ctx, "prj_a", owner.ID, apigen.ProjectTodoPatch{Done: &no}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	assert.Nil(t, got.DoneAt)
	assert.Nil(t, got.DoneThreadID, "重新打开清掉勾选线程")
	assert.Nil(t, got.DoneCommit, "重新打开清掉提交")
	yes := true
	got, err = e.s.Patch(ctx, "prj_a", owner.ID, apigen.ProjectTodoPatch{Done: &yes}, apigen.ProjectTodoEditorOwner)
	require.NoError(t, err)
	assert.NotNil(t, got.DoneAt)
	assert.Nil(t, got.DoneThreadID, "主人勾选不记勾选线程")
}

func positionOf(t *testing.T, e *env, id string) int64 {
	t.Helper()
	row, err := e.st.Q.GetProjectTodo(context.Background(), db.GetProjectTodoParams{ID: id, ProjectID: "prj_a"})
	require.NoError(t, err)
	return row.Position
}
