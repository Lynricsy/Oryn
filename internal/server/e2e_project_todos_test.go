package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestE2EProjectTodos：从待办派发新线程时原子关联，线程标记已交付后待办自动完成，两次都推送 project_todos.changed。
func TestE2EProjectTodos(t *testing.T) {
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	var prj struct {
		ID string `json:"id"`
	}
	s.rest("POST", "/api/v1/projects", map[string]any{"name": "todos"}, &prj, 201)
	type todoView struct {
		ID       string `json:"id"`
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
		DoneAt   *int64 `json:"doneAt"`
	}
	var todo, done todoView
	s.rest("POST", "/api/v1/projects/"+prj.ID+"/todos", map[string]string{"text": "补一条回归测试"}, &todo, 201)
	s.rest("POST", "/api/v1/projects/"+prj.ID+"/todos", map[string]string{"text": "已完成的"}, &done, 201)
	s.rest("PATCH", "/api/v1/projects/"+prj.ID+"/todos/"+done.ID, map[string]bool{"done": true}, nil, 200)
	get := func() todoView {
		var l struct {
			Todos []todoView `json:"todos"`
		}
		s.rest("GET", "/api/v1/projects/"+prj.ID+"/todos", nil, &l, 200)
		for _, td := range l.Todos {
			if td.ID == todo.ID {
				return td
			}
		}
		t.Fatalf("待办 %s 不见了", todo.ID)
		return todoView{}
	}
	countThreads := func() int {
		var l struct {
			Threads []struct{} `json:"threads"`
		}
		s.rest("GET", "/api/v1/threads", nil, &l, 200)
		return len(l.Threads)
	}
	executor := map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}

	// 校验：todoId 须带 projectId；已完成的待办 → 404，且不白建线程
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "x", "executor": executor, "todoId": todo.ID}, nil, 400)
	before := countThreads()
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "x", "projectId": prj.ID, "executor": executor, "todoId": done.ID}, nil, 404)
	assert.Equal(t, before, countThreads(), "预检失败不建线程")

	ws := s.dial()
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "x", "projectId": prj.ID, "executor": executor, "todoId": todo.ID}, &created, 201)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "project_todos.changed" && m.ProjectID == prj.ID })
	got := get()
	assert.Equal(t, created.Thread.ID, got.ThreadID, "建线程时关联")
	assert.Nil(t, got.DoneAt)

	// orb 里的 agent：真实的 `oryn todo add / ls` 经 orbd.sock → ctl todo.add / todo.list，推送 project_todos.changed 并记 add_todo
	th := s.waitThread(created.Thread.ID, 90*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
	home := s.drv.HomeDir(th.OrbID)
	code, out, errOut := orynCLI(t, home, th.ID, "todo", "add", "补一条回归测试")
	require.Equal(t, 0, code, "stdout=%s stderr=%s", out, errOut)
	agentID := strings.TrimSpace(out)
	require.NotEmpty(t, agentID)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "project_todos.changed" && m.ProjectID == prj.ID })
	var all struct {
		Todos []apigen.ProjectTodo `json:"todos"`
	}
	s.rest("GET", "/api/v1/projects/"+prj.ID+"/todos", nil, &all, 200)
	var agentTodo *apigen.ProjectTodo
	for i := range all.Todos {
		if all.Todos[i].ID == agentID {
			agentTodo = &all.Todos[i]
		}
	}
	require.NotNil(t, agentTodo, "CLI 加的待办在清单里")
	assert.Equal(t, "补一条回归测试", agentTodo.Text)
	assert.Equal(t, apigen.ProjectTodoOriginAgent, agentTodo.Origin)
	require.NotNil(t, agentTodo.SourceThreadID)
	assert.Equal(t, th.ID, *agentTodo.SourceThreadID)
	acts, err := s.srv.Store.Q.ListCoordActions(context.Background(), db.ListCoordActionsParams{Limit: 50})
	require.NoError(t, err)
	audited := false
	for _, a := range acts {
		if a.Action == string(apigen.ActionAddTodo) && a.ActorKind == string(apigen.ActorKindAgent) && a.Ok &&
			a.ActorThreadID != nil && *a.ActorThreadID == th.ID {
			audited = true
		}
	}
	assert.True(t, audited, "操作记录里有 add_todo")
	code, out, errOut = orynCLI(t, home, th.ID, "todo", "ls")
	require.Equal(t, 0, code, "stdout=%s stderr=%s", out, errOut)
	assert.Contains(t, out, agentID)
	assert.Contains(t, out, "补一条回归测试")
	code, _, errOut = orynCLI(t, home, th.ID, "todo", "add", "  ")
	assert.Equal(t, 2, code, "空文本是调用错误：%s", errOut)

	// 更正与撤回只限本线程登记的：改自己的 → 生效并推送；动主人的 → forbidden（退出码 2），原文不变
	code, out, errOut = orynCLI(t, home, th.ID, "todo", "edit", agentID, "补一条交付后自动勾选的回归测试")
	require.Equal(t, 0, code, "stdout=%s stderr=%s", out, errOut)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "project_todos.changed" && m.ProjectID == prj.ID })
	code, out, errOut = orynCLI(t, home, th.ID, "todo", "ls")
	require.Equal(t, 0, code, "stdout=%s stderr=%s", out, errOut)
	assert.Contains(t, out, "补一条交付后自动勾选的回归测试")
	code, _, errOut = orynCLI(t, home, th.ID, "todo", "edit", todo.ID, "被 agent 改掉")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "forbidden")
	code, _, errOut = orynCLI(t, home, th.ID, "todo", "rm", todo.ID)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "forbidden")
	assert.Equal(t, "补一条回归测试", get().Text, "主人的待办没被改")
	code, out, errOut = orynCLI(t, home, th.ID, "todo", "rm", agentID)
	require.Equal(t, 0, code, "stdout=%s stderr=%s", out, errOut)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "project_todos.changed" && m.ProjectID == prj.ID })
	code, out, _ = orynCLI(t, home, th.ID, "todo", "ls", "--all")
	require.Equal(t, 0, code)
	assert.NotContains(t, out, agentID, "撤回后不在清单里")

	s.rest("PATCH", "/api/v1/threads/"+created.Thread.ID, map[string]bool{"shipped": true}, nil, 200)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "project_todos.changed" && m.ProjectID == prj.ID })
	got = get()
	require.NotNil(t, got.DoneAt, "交付后自动完成")
	assert.Equal(t, created.Thread.ID, got.ThreadID)
}
