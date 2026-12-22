package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// runTodo 执行 `oryn todo …` 并复位各子命令的 flag。
func runTodo(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"todo"}, args...))
	t.Cleanup(func() { root.SetOut(nil); root.SetArgs(nil) })
	for _, name := range []string{"all", "json"} {
		_ = todoLsCmd.Flags().Set(name, "false")
	}
	_ = todoAddCmd.Flags().Set("json", "false")
	_ = todoEditCmd.Flags().Set("json", "false")
	_ = todoDoneCmd.Flags().Set("json", "false")
	_ = todoDoneCmd.Flags().Set("commit", "")
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestTodoAdd(t *testing.T) {
	f := startFakeOrbd(t, func(_ context.Context, method string, params json.RawMessage, _ *orbsock.Responder) (any, error) {
		require.Equal(t, orbsock.MethodTodoAdd, method)
		var p map[string]any
		require.NoError(t, json.Unmarshal(params, &p))
		if p["text"] == "太多了" {
			return nil, orbsock.Errorf("rate_limited", "project todos are limited to 10 per 10 minutes and 40 per 24 hours per thread")
		}
		return map[string]any{"todo": map[string]any{"id": "ptd_01JX", "text": p["text"], "origin": "agent", "createdAt": 1, "updatedAt": 1}}, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, err := runTodo(t, "add", "补测试")
	require.NoError(t, err)
	assert.Equal(t, "ptd_01JX\n", out)
	require.Len(t, f.reqs, 1)
	assert.JSONEq(t, `{"threadId":"T-caller","text":"补测试"}`, string(f.reqs[0].Params))

	out, err = runTodo(t, "add", "补测试", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"todo":{"id":"ptd_01JX","text":"补测试","origin":"agent","revision":0,"createdAt":1,"updatedAt":1}}`, out)

	// 空文本：调用错误，不发请求
	n := len(f.reqs)
	_, err = runTodo(t, "add", "  ")
	var ec *exitCodeError
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.Len(t, f.reqs, n)

	// 控制面拒绝：退出码 2，错误里带错误码
	_, err = runTodo(t, "add", "太多了")
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.ErrorContains(t, err, "rate_limited")
}

func TestTodoLs(t *testing.T) {
	result := map[string]any{"todos": []map[string]any{
		{"id": "ptd_A", "text": "第一行\n第二行", "origin": "owner", "revision": 1, "threadId": "T-work", "createdAt": 1, "updatedAt": 1},
		{"id": "ptd_B", "text": "已完成的", "origin": "agent", "revision": 2, "doneAt": 5, "createdAt": 1, "updatedAt": 5},
	}}
	f := startFakeOrbd(t, func(_ context.Context, method string, _ json.RawMessage, _ *orbsock.Responder) (any, error) {
		require.Equal(t, orbsock.MethodTodoList, method)
		return result, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, err := runTodo(t, "ls")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 2, out)
	assert.Equal(t, []string{"ID", "STATE", "THREAD", "TEXT"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"ptd_A", "open", "T-work", "第一行", "第二行"}, strings.Fields(lines[1]), "多行文本在表格里是一行")
	assert.JSONEq(t, `{"threadId":"T-caller"}`, string(f.reqs[0].Params))

	out, err = runTodo(t, "ls", "--all")
	require.NoError(t, err)
	assert.Contains(t, out, "ptd_B")
	assert.Contains(t, out, "done")

	out, err = runTodo(t, "ls", "--json")
	require.NoError(t, err)
	want, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), out, "--json 原样输出（含已完成）")

	result = map[string]any{"todos": []map[string]any{result["todos"].([]map[string]any)[1]}}
	out, err = runTodo(t, "ls")
	require.NoError(t, err)
	assert.Equal(t, "本项目没有未完成的待办\n", out)
}

// --commit 在当前仓库里认得的（HEAD、短哈希）换成完整哈希，认不得的原样交给控制面。
func TestTodoDone(t *testing.T) {
	f := startFakeOrbd(t, func(_ context.Context, method string, params json.RawMessage, _ *orbsock.Responder) (any, error) {
		require.Equal(t, orbsock.MethodTodoDone, method)
		var p map[string]any
		require.NoError(t, json.Unmarshal(params, &p))
		if p["todoId"] == "ptd_DONE" {
			return nil, orbsock.Errorf("invalid_request", "todo is already done")
		}
		return map[string]any{"todo": map[string]any{"id": p["todoId"], "text": "t", "origin": "owner", "doneAt": 2,
			"doneThreadId": p["threadId"], "createdAt": 1, "updatedAt": 2}}, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")
	repo := t.TempDir()
	gitT(t, repo, "init", "-q")
	gitT(t, repo, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "-m", "x")
	head := gitT(t, repo, "rev-parse", "HEAD")
	t.Chdir(repo)

	out, err := runTodo(t, "done", "ptd_A")
	require.NoError(t, err)
	assert.Equal(t, "ptd_A\n", out)
	assert.JSONEq(t, `{"threadId":"T-caller","todoId":"ptd_A"}`, string(f.reqs[0].Params), "不附提交时不带 commit")

	_, err = runTodo(t, "done", "ptd_A", "--commit", "HEAD")
	require.NoError(t, err)
	assert.JSONEq(t, `{"threadId":"T-caller","todoId":"ptd_A","commit":"`+head+`"}`, string(f.reqs[1].Params))
	_, err = runTodo(t, "done", "ptd_A", "--commit", head[:7])
	require.NoError(t, err)
	assert.JSONEq(t, `{"threadId":"T-caller","todoId":"ptd_A","commit":"`+head+`"}`, string(f.reqs[2].Params), "短哈希补全")
	_, err = runTodo(t, "done", "ptd_A", "--commit", "deadbeef00", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"threadId":"T-caller","todoId":"ptd_A","commit":"deadbeef00"}`, string(f.reqs[3].Params), "别的仓库的提交原样传")

	var ec *exitCodeError
	_, err = runTodo(t, "done", "ptd_DONE")
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.ErrorContains(t, err, "invalid_request")
}

func TestTodoEditAndRm(t *testing.T) {
	f := startFakeOrbd(t, func(_ context.Context, method string, params json.RawMessage, _ *orbsock.Responder) (any, error) {
		var p map[string]any
		require.NoError(t, json.Unmarshal(params, &p))
		if p["todoId"] == "ptd_OWNER" {
			return nil, orbsock.Errorf("forbidden", "only todos added by this thread can be edited or removed here")
		}
		switch method {
		case orbsock.MethodTodoEdit:
			return map[string]any{"todo": map[string]any{"id": p["todoId"], "text": p["text"], "origin": "agent", "createdAt": 1, "updatedAt": 2}}, nil
		case orbsock.MethodTodoRemove:
			return map[string]any{"ok": true}, nil
		}
		t.Fatalf("unexpected method %s", method)
		return nil, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, err := runTodo(t, "edit", "ptd_MINE", "改对了")
	require.NoError(t, err)
	assert.Equal(t, "ptd_MINE\n", out)
	assert.Equal(t, orbsock.MethodTodoEdit, f.reqs[0].Method)
	assert.JSONEq(t, `{"threadId":"T-caller","todoId":"ptd_MINE","text":"改对了"}`, string(f.reqs[0].Params))

	out, err = runTodo(t, "rm", "ptd_MINE")
	require.NoError(t, err)
	assert.Empty(t, out, "确认写到 stderr")
	assert.Equal(t, orbsock.MethodTodoRemove, f.reqs[1].Method)
	assert.JSONEq(t, `{"threadId":"T-caller","todoId":"ptd_MINE"}`, string(f.reqs[1].Params))

	// 空文本：调用错误，不发请求
	var ec *exitCodeError
	_, err = runTodo(t, "edit", "ptd_MINE", " ")
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.Len(t, f.reqs, 2)

	// 不是自己登记的：控制面拒绝，错误里带错误码
	for _, args := range [][]string{{"edit", "ptd_OWNER", "x"}, {"rm", "ptd_OWNER"}} {
		_, err = runTodo(t, args...)
		require.ErrorAs(t, err, &ec, args)
		assert.Equal(t, 2, ec.code, args)
		assert.ErrorContains(t, err, "forbidden", args)
	}
}
