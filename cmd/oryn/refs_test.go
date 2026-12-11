package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// runRefs 执行 `oryn refs …` 并复位 flag。
func runRefs(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"refs"}, args...))
	t.Cleanup(func() { root.SetOut(nil); root.SetArgs(nil) })
	_ = refsCmd.Flags().Set("json", "false")
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

// `oryn refs [kind]`：经 orbd.sock 发 refs.list（threadId 取 ORYN_THREAD_ID，kind 可省略）；表格里去掉标题中的控制字符；
// --json 原样输出；控制面的错误是退出码 2；不在 orb 内是调用错误。
func TestRefs(t *testing.T) {
	f := startFakeOrbd(t, func(_ context.Context, method string, params json.RawMessage, _ *orbsock.Responder) (any, error) {
		require.Equal(t, orbsock.MethodRefsList, method)
		var p map[string]any
		require.NoError(t, json.Unmarshal(params, &p))
		if p["kind"] == "item" {
			return nil, orbsock.Errorf("invalid_params", "refs: unknown kind \"item\"")
		}
		return map[string]any{"items": []map[string]any{
			{"ref": "oryn://thread/T-caller", "kind": "thread", "title": "Fix\x1b[31m login", "detail": "this thread"},
			{"ref": "oryn://secret/api-key", "kind": "secret", "title": "API key"},
		}}, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, err := runRefs(t)
	require.NoError(t, err)
	assert.Equal(t, "REF                     KIND    TITLE           DETAIL\n"+
		"oryn://thread/T-caller  thread  Fix [31m login  this thread\n"+
		"oryn://secret/api-key   secret  API key         \n", out, "控制字符换成空格")
	out, err = runRefs(t, "secret", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"items":[{"ref":"oryn://thread/T-caller","kind":"thread","title":"Fix\u001b[31m login","detail":"this thread"},
		{"ref":"oryn://secret/api-key","kind":"secret","title":"API key"}]}`, out)
	require.Len(t, f.reqs, 2)
	assert.JSONEq(t, `{"threadId":"T-caller"}`, string(f.reqs[0].Params))
	assert.JSONEq(t, `{"threadId":"T-caller","kind":"secret"}`, string(f.reqs[1].Params))

	_, err = runRefs(t, "item")
	var ec *exitCodeError
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)

	t.Setenv("ORYN_ORB", "")
	_, err = runRefs(t)
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.Len(t, f.reqs, 3, "不在 orb 内不发请求")
}
