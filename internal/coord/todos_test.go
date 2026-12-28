package coord

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// fakeTodos 记录 Add / EditOwn / RemoveOwn 的输入，按 addErr / fixErr 返回错误。
type fakeTodos struct {
	list   []apigen.ProjectTodo
	adds   []todos.AddInput
	fixes  []string // "<edit|remove|done> <项目> <线程> <待办>[ <文本或提交>]"
	projs  []string
	addErr error
	fixErr error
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

func (f *fakeTodos) Get(context.Context, string, string) (apigen.ProjectTodo, error) {
	return apigen.ProjectTodo{}, errors.New("not used")
}

func (f *fakeTodos) SpaceEditors(context.Context, string) ([]string, error) { return nil, nil }

func (f *fakeTodos) EditBySpace(context.Context, string, string, todos.SpaceEdit) (apigen.ProjectTodo, error) {
	return apigen.ProjectTodo{}, errors.New("not used")
}

func (f *fakeTodos) EditOwn(_ context.Context, projectID, threadID, id, text string) (apigen.ProjectTodo, error) {
	if f.fixErr != nil {
		return apigen.ProjectTodo{}, f.fixErr
	}
	f.fixes = append(f.fixes, "edit "+projectID+" "+threadID+" "+id+" "+text)
	return apigen.ProjectTodo{ID: id, Text: text, Origin: apigen.ProjectTodoOriginAgent}, nil
}

func (f *fakeTodos) RemoveOwn(_ context.Context, projectID, threadID, id string) error {
	if f.fixErr != nil {
		return f.fixErr
	}
	f.fixes = append(f.fixes, "remove "+projectID+" "+threadID+" "+id)
	return nil
}

func (f *fakeTodos) Complete(_ context.Context, projectID, threadID, id, commit string) (apigen.ProjectTodo, error) {
	if f.fixErr != nil {
		return apigen.ProjectTodo{}, f.fixErr
	}
	f.fixes = append(f.fixes, "done "+projectID+" "+threadID+" "+id+" "+commit)
	return apigen.ProjectTodo{ID: id, Text: "t", Origin: apigen.ProjectTodoOriginOwner, DoneThreadID: &threadID}, nil
}

func TestOnTodoDone(t *testing.T) {
	e := newEnv(t, true)
	ft := &fakeTodos{}
	e.c.SetTodos(ft)
	x, y := e.newOrb(), e.newOrb()
	prj := e.project("p")
	th := e.threadOn(x, "", prj, "")
	done := func(orb, thread string, commit *string) (any, error) {
		return e.c.onTodoDone(e.ctx, orb, raw(apigen.LinkCtlTodoDoneParams{ThreadID: thread, TodoID: "ptd_x", Commit: commit}))
	}
	hash := "abc1234"

	res, err := done(x, th.ID, &hash)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlTodoDoneResult{Todo: apigen.ProjectTodo{ID: "ptd_x", Text: "t", Origin: apigen.ProjectTodoOriginOwner,
		DoneThreadID: &th.ID}}, res)
	_, err = done(x, th.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"done " + prj + " " + th.ID + " ptd_x abc1234", "done " + prj + " " + th.ID + " ptd_x "}, ft.fixes)
	acts := e.actions()
	require.Len(t, acts, 2)
	var sums []string
	for _, a := range acts {
		assert.Equal(t, string(apigen.ActionDoneTodo), a.Action)
		assert.Equal(t, th.ID, deref(a.ActorThreadID))
		sums = append(sums, a.Summary)
	}
	assert.ElementsMatch(t, []string{"ptd_x abc1234", "ptd_x"}, sums)

	// 别的 orb：forbidden，不记审计
	_, err = done(y, th.ID, nil)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	assert.Len(t, e.actions(), 2)

	// 服务的错误码原样透传
	ft.fixErr = &todos.Error{Code: todos.CodeInvalid, Message: "todo is already done"}
	_, err = done(x, th.ID, nil)
	assert.Equal(t, todos.CodeInvalid, ctlCode(t, err))
	ft.fixErr = nil

	// 与 todo.edit / remove 分开计数：每线程 30 次 / 10 分钟（上面已用掉 3 次），一天里不另设总量
	for i := range 27 {
		_, err := done(x, th.ID, nil)
		require.NoError(t, err, i)
	}
	_, err = done(x, th.ID, nil)
	assert.Equal(t, CodeRateLimited, ctlCode(t, err))
	_, err = e.c.onTodoEdit(e.ctx, x, raw(apigen.LinkCtlTodoEditParams{ThreadID: th.ID, TodoID: "ptd_x", Text: "仍可改"}))
	require.NoError(t, err)
	for i := range 90 {
		if i%30 == 0 {
			e.clk.Add(11 * time.Minute)
		}
		_, err := done(x, th.ID, nil)
		require.NoError(t, err, i)
	}

	// 全自动 orb：forbidden
	z := e.newOrb()
	auto := e.threadOn(z, "", prj, "")
	e.setAutomation(z)
	_, err = done(z, auto.ID, nil)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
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

func TestOnTodoEditAndRemove(t *testing.T) {
	e := newEnv(t, true)
	ft := &fakeTodos{}
	e.c.SetTodos(ft)
	x, y := e.newOrb(), e.newOrb()
	prj := e.project("p")
	th := e.threadOn(x, "", prj, "")
	edit := func(orb, thread string) (any, error) {
		return e.c.onTodoEdit(e.ctx, orb, raw(apigen.LinkCtlTodoEditParams{ThreadID: thread, TodoID: "ptd_x", Text: "改对了"}))
	}
	remove := func(orb, thread string) (any, error) {
		return e.c.onTodoRemove(e.ctx, orb, raw(apigen.LinkCtlTodoRemoveParams{ThreadID: thread, TodoID: "ptd_x"}))
	}

	res, err := edit(x, th.ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlTodoEditResult{Todo: apigen.ProjectTodo{ID: "ptd_x", Text: "改对了", Origin: apigen.ProjectTodoOriginAgent}}, res)
	res, err = remove(x, th.ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlOkResult{Ok: true}, res)
	assert.Equal(t, []string{"edit " + prj + " " + th.ID + " ptd_x 改对了", "remove " + prj + " " + th.ID + " ptd_x"}, ft.fixes,
		"归属检查交给服务：项目与线程都取调用方的")
	acts := e.actions()
	require.Len(t, acts, 2)
	var names []string
	for _, a := range acts {
		names = append(names, a.Action)
		assert.Equal(t, string(apigen.ActorKindAgent), a.ActorKind)
		assert.Equal(t, th.ID, deref(a.ActorThreadID))
		assert.True(t, a.Ok)
	}
	assert.ElementsMatch(t, []string{string(apigen.ActionEditTodo), string(apigen.ActionRemoveTodo)}, names)

	// 别的 orb：forbidden，不记审计
	_, err = edit(y, th.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	_, err = remove(y, th.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	assert.Len(t, e.actions(), 2)

	// 不是自己登记的：服务的 forbidden 原样透传，并记失败的审计
	ft.fixErr = &todos.Error{Code: todos.CodeForbidden, Message: "only todos added by this thread can be edited or removed here"}
	_, err = edit(x, th.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	_, err = remove(x, th.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	assert.Len(t, e.actions(), 4)
	ft.fixErr = nil

	// edit 与 remove 合计每线程 10 次 / 10 分钟（上面已用掉 4 次），与 todo.add 的额度分开
	for i := range 6 {
		_, err := remove(x, th.ID)
		require.NoError(t, err, i)
	}
	_, err = edit(x, th.ID)
	assert.Equal(t, CodeRateLimited, ctlCode(t, err))
	_, err = e.c.onTodoAdd(e.ctx, x, raw(apigen.LinkCtlTodoAddParams{ThreadID: th.ID, Text: "还能加"}))
	require.NoError(t, err)

	// 全自动 orb：forbidden
	z := e.newOrb()
	auto := e.threadOn(z, "", prj, "")
	e.setAutomation(z)
	_, err = edit(z, auto.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
}
