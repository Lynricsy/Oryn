package coord

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// fakeTodos 记录 Add 的输入，按 addErr 返回错误。
type fakeTodos struct {
	list   []apigen.ProjectTodo
	adds   []todos.AddInput
	projs  []string
	addErr error
}

func (f *fakeTodos) List(_ context.Context, projectID string) ([]apigen.ProjectTodo, error) {
	f.projs = append(f.projs, projectID)
	return f.list, nil
}

func (f *fakeTodos) Add(_ context.Context, projectID string, in todos.AddInput) (apigen.ProjectTodo, error) {
	if f.addErr != nil {
		return apigen.ProjectTodo{}, f.addErr
	}
	f.projs = append(f.projs, projectID)
	f.adds = append(f.adds, in)
	return apigen.ProjectTodo{ID: "ptd_new", Text: in.Text, Origin: in.Origin}, nil
}

// setAutomation 把 orb 标为全自动入口建立的。
func (e *env) setAutomation(orbID string) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET automation = 1 WHERE id = ?`, orbID)
	require.NoError(e.t, err)
}

func TestOnTodoAdd(t *testing.T) {
	e := newEnv(t, true)
	ft := &fakeTodos{}
	e.c.SetTodos(ft)
	x, y := e.newOrb(), e.newOrb()
	prj := e.project("p")
	th := e.threadOn(x, "", prj, "")
	add := func(orb, thread, text string) (any, error) {
		return e.c.onTodoAdd(e.ctx, orb, raw(apigen.LinkCtlTodoAddParams{ThreadID: thread, Text: text}))
	}

	res, err := add(x, th.ID, "补测试")
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlTodoAddResult{Todo: apigen.ProjectTodo{ID: "ptd_new", Text: "补测试", Origin: apigen.ProjectTodoOriginAgent}}, res)
	assert.Equal(t, []todos.AddInput{{Text: "补测试", Origin: apigen.ProjectTodoOriginAgent, SourceThreadID: th.ID}}, ft.adds)
	assert.Equal(t, []string{prj}, ft.projs)
	acts := e.actions()
	require.Len(t, acts, 1)
	assert.Equal(t, string(apigen.ActionAddTodo), acts[0].Action)
	assert.Equal(t, string(apigen.ActorKindAgent), acts[0].ActorKind)
	assert.Equal(t, th.ID, deref(acts[0].ActorThreadID))
	assert.Equal(t, "补测试", acts[0].Summary)
	assert.True(t, acts[0].Ok)

	// 别的 orb：forbidden，不记审计
	_, err = add(y, th.ID, "x")
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	// 线程没有项目
	noProject := e.threadOn(x, "", "", "")
	_, err = add(x, noProject.ID, "x")
	assert.Equal(t, CodeInvalid, ctlCode(t, err))
	assert.Len(t, e.actions(), 1, "前置检查失败不记审计")

	// 服务的错误码原样转成 ctl 错误，并记一条失败的审计
	ft.addErr = &todos.Error{Code: todos.CodeLimit, Message: "full"}
	_, err = add(x, th.ID, "x")
	assert.Equal(t, todos.CodeLimit, ctlCode(t, err))
	acts = e.actions()
	require.Len(t, acts, 2)
	ft.addErr = nil

	// 每线程 10 条 / 10 分钟（上面已用掉 2 次）
	for i := range 8 {
		_, err := add(x, th.ID, "x")
		require.NoError(t, err, i)
	}
	_, err = add(x, th.ID, "x")
	assert.Equal(t, CodeRateLimited, ctlCode(t, err))

	// 全自动 orb：forbidden
	z := e.newOrb()
	auto := e.threadOn(z, "", prj, "")
	e.setAutomation(z)
	_, err = add(z, auto.ID, "x")
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
}

func TestOnTodoList(t *testing.T) {
	e := newEnv(t, true)
	ft := &fakeTodos{list: []apigen.ProjectTodo{{ID: "ptd_a", Text: "a", Origin: apigen.ProjectTodoOriginOwner}}}
	x := e.newOrb()
	prj := e.project("p")
	th := e.threadOn(x, "", prj, "")
	list := func(orb, thread string) (any, error) {
		return e.c.onTodoList(e.ctx, orb, raw(apigen.LinkCtlTodoListParams{ThreadID: thread}))
	}

	_, err := list(x, th.ID)
	assert.Equal(t, CodeCoordinatorUnavailable, ctlCode(t, err), "未注入服务")

	e.c.SetTodos(ft)
	res, err := list(x, th.ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlTodoListResult{Todos: ft.list}, res)
	assert.Equal(t, []string{prj}, ft.projs)
	assert.Empty(t, e.actions(), "只读不审计")

	e.setAutomation(x)
	_, err = list(x, th.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
}
