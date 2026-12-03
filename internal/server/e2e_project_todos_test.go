package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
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

	s.rest("PATCH", "/api/v1/threads/"+created.Thread.ID, map[string]bool{"shipped": true}, nil, 200)
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "project_todos.changed" && m.ProjectID == prj.ID })
	got = get()
	require.NotNil(t, got.DoneAt, "交付后自动完成")
	assert.Equal(t, created.Thread.ID, got.ThreadID)
}
