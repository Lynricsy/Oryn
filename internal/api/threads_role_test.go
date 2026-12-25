package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// createThread 带 role：首批命令（落库的 startup frames）在 prompt 之前有 oryn_select_model{role}。
// orb 停在 requested，首批命令不会被下发清掉。
func TestCreateThreadWithRole(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "data"))
	require.NoError(t, err)
	orbs, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"))
	require.NoError(t, err)
	orbs.Hold(true)
	svc := threads.New(threads.Config{DataDir: filepath.Join(dir, "data")}, st, orbs)
	cfg := config.DefaultOrynd()
	cfg.DataDir = filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Threads = &api.ThreadsDeps{Service: svc}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		orbs.Close()
		svc.Close()
		_ = st.Close()
	})
	e := &threadsEnv{t: t, st: st, svc: svc, srv: srv, dir: dir}

	code, body := e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": "role hello", "executor": map[string]any{"kind": "new_orb"}, "role": "Cyrene", "thinkingLevel": "high",
	})
	require.Equal(t, http.StatusCreated, code, string(body))
	var env apigen.ThreadEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	row, err := st.Q.GetThread(context.Background(), env.Thread.ID)
	require.NoError(t, err)
	frames := string(row.StartupFrames)
	sel := strings.Index(frames, `"oryn_select_model"`)
	prompt := strings.Index(frames, `role hello`)
	require.GreaterOrEqual(t, sel, 0, frames)
	assert.Contains(t, frames, `"role":"Cyrene"`)
	assert.Less(t, sel, prompt, "oryn_select_model 排在 prompt 之前")

	// 不带 role：首批命令里没有 oryn_select_model
	code, body = e.do("POST", "/api/v1/threads", map[string]any{"prompt": "plain", "executor": map[string]any{"kind": "new_orb"}})
	require.Equal(t, http.StatusCreated, code, string(body))
	require.NoError(t, json.Unmarshal(body, &env))
	row, err = st.Q.GetThread(context.Background(), env.Thread.ID)
	require.NoError(t, err)
	assert.NotContains(t, string(row.StartupFrames), "oryn_select_model")

	// startMode plan：set_plan_mode 排在 oryn_select_model 之后、prompt 之前
	code, body = e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": "plan hello", "executor": map[string]any{"kind": "new_orb"}, "role": "Cyrene", "startMode": "plan",
	})
	require.Equal(t, http.StatusCreated, code, string(body))
	require.NoError(t, json.Unmarshal(body, &env))
	row, err = st.Q.GetThread(context.Background(), env.Thread.ID)
	require.NoError(t, err)
	frames = string(row.StartupFrames)
	sel = strings.Index(frames, `"oryn_select_model"`)
	plan := strings.Index(frames, `{"enabled":true,"type":"set_plan_mode"}`)
	prompt = strings.Index(frames, `plan hello`)
	require.GreaterOrEqual(t, plan, 0, frames)
	assert.Less(t, sel, plan, "set_plan_mode 排在 oryn_select_model 之后")
	assert.Less(t, plan, prompt, "set_plan_mode 排在 prompt 之前")

	// startMode goal：不落 prompt，set_goal 带目标；带图片或未知模式 → 400
	code, body = e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": " 把测试补齐 ", "executor": map[string]any{"kind": "new_orb"}, "startMode": "goal",
	})
	require.Equal(t, http.StatusCreated, code, string(body))
	require.NoError(t, json.Unmarshal(body, &env))
	row, err = st.Q.GetThread(context.Background(), env.Thread.ID)
	require.NoError(t, err)
	assertFrame(t, row.StartupFrames, map[string]any{"type": "set_goal", "objective": "把测试补齐"})
	assert.NotContains(t, string(row.StartupFrames), `"prompt"`)
	code, body = e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": "x", "executor": map[string]any{"kind": "new_orb"}, "startMode": "goal",
		"images": []map[string]any{{"type": "image", "data": "AA==", "mimeType": "image/png"}},
	})
	assert.Equal(t, http.StatusBadRequest, code, string(body))
	// startMode loop：不落 prompt，set_loop_mode 带 `/loop` 参数原文；--while / --until 条件同样原样带上（旧 Core 在写出时拦下，见 threads.checkLoopConditionLocked）
	code, body = e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": "5 修好单测", "executor": map[string]any{"kind": "new_orb"}, "startMode": "loop",
	})
	require.Equal(t, http.StatusCreated, code, string(body))
	require.NoError(t, json.Unmarshal(body, &env))
	row, err = st.Q.GetThread(context.Background(), env.Thread.ID)
	require.NoError(t, err)
	assertFrame(t, row.StartupFrames, map[string]any{"type": "set_loop_mode", "enabled": true, "args": "5 修好单测"})
	assert.NotContains(t, string(row.StartupFrames), `"prompt"`)
	code, body = e.do("POST", "/api/v1/threads", map[string]any{
		"prompt": "5 --until 'make test' 修好单测", "executor": map[string]any{"kind": "new_orb"}, "startMode": "loop",
	})
	require.Equal(t, http.StatusCreated, code, string(body))
	require.NoError(t, json.Unmarshal(body, &env))
	row, err = st.Q.GetThread(context.Background(), env.Thread.ID)
	require.NoError(t, err)
	assertFrame(t, row.StartupFrames, map[string]any{"type": "set_loop_mode", "enabled": true, "args": "5 --until 'make test' 修好单测"})
	code, body = e.do("POST", "/api/v1/threads", map[string]any{"prompt": "x", "executor": map[string]any{"kind": "new_orb"}, "startMode": "bogus"})
	assert.Equal(t, http.StatusBadRequest, code, string(body))

	// 首条提示词是会换会话文件 / 改 SSH 目录的内置斜杠命令：与 Command 一样拦下，不建线程
	for _, msg := range []string{"/move /tmp", "/wt feature", "/session delete", "/ssh add box user@h"} {
		code, body = e.do("POST", "/api/v1/threads", map[string]any{"prompt": msg, "executor": map[string]any{"kind": "new_orb"}})
		assert.NotEqual(t, http.StatusCreated, code, msg)
		assert.Contains(t, string(body), "managed_by_oryn", msg)
	}

	// 新建线程的命令补全：没有项目的线程上报过的非内置命令；不存在的项目 → 404
	code, body = e.do("GET", "/api/v1/slash-commands", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	assert.JSONEq(t, `{"commands":[]}`, string(body))
	code, body = e.do("GET", "/api/v1/slash-commands?projectId=prj_01JD2NOPE00000000000000000", nil)
	assert.Equal(t, http.StatusNotFound, code, string(body))

	// 非法 role → 400
	code, body = e.do("POST", "/api/v1/threads", map[string]any{"prompt": "x", "executor": map[string]any{"kind": "new_orb"}, "role": "a\nb"})
	assert.Equal(t, http.StatusBadRequest, code, string(body))
}

// 真正经过鉴权中间件，orb 停在 requested，检查已受理且可重启恢复的首批命令。
func TestCreateThreadPreciseAndGuidedGoal(t *testing.T) {
	e := newMessagesEnv(t)
	e.orbs.Hold(true)
	const path = "/api/v1/threads"
	exec := map[string]any{"kind": "new_orb"}
	images := []map[string]any{{"type": "image", "data": "AA==", "mimeType": "image/png"}}
	attachments := []string{"att_01JZ0000000000000000000001"}
	for _, mode := range []string{"precise", "guided-goal"} {
		r := e.do("POST", path, h2Cred{}, map[string]any{"prompt": "task", "executor": exec, "startMode": mode})
		assert.Equal(t, http.StatusUnauthorized, r.status, string(r.body))
	}
	for _, req := range []map[string]any{
		{"startMode": "precise", "prompt": " "},
		{"startMode": "guided-goal"},
		{"startMode": "guided-goal", "prompt": nil},
		{"startMode": "guided-goal", "prompt": "task", "images": images},
		{"startMode": "guided-goal", "prompt": "", "attachments": attachments},
	} {
		req["executor"] = exec
		r := e.do("POST", path, e.dev, req)
		assert.Equal(t, http.StatusBadRequest, r.status, "%v: %s", req, r.body)
	}
	create := func(req map[string]any) []json.RawMessage {
		t.Helper()
		req["executor"] = exec
		r := e.do("POST", path, e.dev, req)
		require.Equal(t, http.StatusCreated, r.status, string(r.body))
		var env apigen.ThreadEnvelope
		r.json(t, &env)
		row, err := e.st.Q.GetThread(e.ctx, env.Thread.ID)
		require.NoError(t, err)
		var frames []json.RawMessage
		require.NoError(t, json.Unmarshal(row.StartupFrames, &frames))
		return frames
	}
	frames := create(map[string]any{"startMode": "precise", "role": "Cyrene", "prompt": "", "images": images, "attachments": attachments})
	require.Len(t, frames, 3)
	assert.Contains(t, string(frames[0]), `"oryn_select_model"`)
	assert.JSONEq(t, `{"type":"set_precise_mode","enabled":true}`, string(frames[1]))
	var prompt map[string]any
	require.NoError(t, json.Unmarshal(frames[2], &prompt))
	assert.Equal(t, "prompt", prompt["type"])
	assert.Equal(t, []any{images[0]}, prompt["images"])
	assert.Equal(t, []any{attachments[0]}, prompt["orynAttachments"])
	for _, text := range []string{"", " \t", " 目标 "} {
		frames := create(map[string]any{"startMode": "guided-goal", "prompt": text})
		require.Len(t, frames, 1)
		var cmd map[string]any
		require.NoError(t, json.Unmarshal(frames[0], &cmd))
		assert.Equal(t, "guided_goal", cmd["type"])
		if strings.TrimSpace(text) == "" {
			assert.NotContains(t, cmd, "initial")
		} else {
			assert.Equal(t, "目标", cmd["initial"])
		}
	}
}

// assertFrame 断言首批命令只有一条，除幂等键外正是 want。
func assertFrame(t *testing.T, startup []byte, want map[string]any) {
	t.Helper()
	var frames []map[string]any
	require.NoError(t, json.Unmarshal(startup, &frames))
	require.Len(t, frames, 1)
	assert.NotEmpty(t, frames[0]["orynKey"], "重启后重发不能执行两次")
	delete(frames[0], "orynKey")
	assert.Equal(t, want, frames[0])
}
