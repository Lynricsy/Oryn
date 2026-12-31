package api_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// newTodosEnv 是只装配项目待办接口的控制面；changed 记录 Changed 回调收到的项目 id。
func newTodosEnv(t *testing.T) (*h2Env, *[]string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	changed := &[]string{}
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Todos = &api.TodosDeps{Service: todos.New(todos.Config{Changed: func(id string) { *changed = append(*changed, id) }}, st)}
	e := &h2Env{t: t, st: st, dataDir: dir}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(e.srv.Close)
	return e, changed
}

func TestProjectTodosAPI(t *testing.T) {
	e, changed := newTodosEnv(t)
	c := h2DeviceToken(t, e)
	ctx := context.Background()
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "prj_a", Name: "alpha", CreatedAt: 1, UpdatedAt: 1}))
	const base = "/api/v1/projects/prj_a/todos"

	list := func() []apigen.ProjectTodo {
		t.Helper()
		r := e.do("GET", base, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var l apigen.ProjectTodoList
		r.json(t, &l)
		return l.Todos
	}
	ids := func(l []apigen.ProjectTodo) []string {
		out := make([]string, 0, len(l))
		for _, td := range l {
			out = append(out, td.ID)
		}
		return out
	}
	create := func(text string) apigen.ProjectTodo {
		t.Helper()
		r := e.do("POST", base, c, map[string]string{"text": text})
		require.Equal(t, 201, r.status, string(r.body))
		var td apigen.ProjectTodo
		r.json(t, &td)
		return td
	}

	// ① 项目不存在
	r := e.do("GET", "/api/v1/projects/prj_nope/todos", c, nil)
	assert.Equal(t, 404, r.status)

	// ② 新增两条后的顺序与字段
	first, second := create("first"), create("second")
	got := list()
	assert.Equal(t, []string{first.ID, second.ID}, ids(got))
	assert.Equal(t, apigen.ProjectTodoOriginOwner, got[0].Origin)
	assert.Equal(t, "first", got[0].Text)
	assert.Nil(t, got[0].DoneAt)

	// ③ 完成后排到末尾并带 doneAt；重新打开回到未完成末尾
	r = e.do("PATCH", base+"/"+first.ID, c, map[string]bool{"done": true})
	require.Equal(t, 200, r.status, string(r.body))
	got = list()
	assert.Equal(t, []string{second.ID, first.ID}, ids(got))
	assert.NotNil(t, got[1].DoneAt)
	third := create("third")
	r = e.do("PATCH", base+"/"+first.ID, c, map[string]bool{"done": false})
	require.Equal(t, 200, r.status, string(r.body))
	assert.Equal(t, []string{second.ID, third.ID, first.ID}, ids(list()))

	// ④ 重排：未知 id 被忽略
	r = e.do("PUT", base, c, map[string][]string{"ids": {first.ID, "ptd_00000000000000000000000000", second.ID}})
	require.Equal(t, 200, r.status, string(r.body))
	var l apigen.ProjectTodoList
	r.json(t, &l)
	assert.Equal(t, []string{first.ID, second.ID, third.ID}, ids(l.Todos))

	// ⑤ 清除已完成的只删已完成
	r = e.do("PATCH", base+"/"+third.ID, c, map[string]bool{"done": true})
	require.Equal(t, 200, r.status, string(r.body))
	for _, query := range []string{"?ids=", "?ids=" + first.ID + "&ids=ptd_unknown"} {
		r = e.do("DELETE", base+query, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		assert.Equal(t, []string{first.ID, second.ID, third.ID}, ids(list()))
	}
	r = e.do("DELETE", base, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &l)
	assert.Equal(t, []string{first.ID, second.ID}, ids(l.Todos))
	assert.Equal(t, 204, e.do("DELETE", base+"/"+second.ID, c, nil).status)
	assert.Equal(t, 404, e.do("DELETE", base+"/"+second.ID, c, nil).status)

	// ⑦ 空 PATCH
	r = e.do("PATCH", base+"/"+first.ID, c, map[string]any{})
	assert.Equal(t, 400, r.status)

	// 协调者的改动记录：没改过是空表，别的项目或不存在的待办 404
	r = e.do("GET", base+"/"+first.ID+"/space-edits", c, nil)
	assert.Equal(t, 200, r.status)
	assert.JSONEq(t, `{"edits":[]}`, string(r.body))
	assert.Equal(t, 404, e.do("GET", base+"/ptd_nope/space-edits", c, nil).status)

	// ⑧ 每次成功的写都通知该项目
	assert.Len(t, *changed, 11)
	for _, id := range *changed {
		assert.Equal(t, "prj_a", id)
	}

	// ⑥ 归档后只读
	_, err := e.st.DB.ExecContext(ctx, `UPDATE projects SET archived_at = 5 WHERE id = 'prj_a'`)
	require.NoError(t, err)
	r = e.do("POST", base, c, map[string]string{"text": "late"})
	assert.Equal(t, 409, r.status)
	assert.Contains(t, string(r.body), "project_archived")
	assert.Equal(t, []string{first.ID}, ids(list()))
}
