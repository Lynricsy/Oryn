package coord

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeAPI 记录进程内 REST 请求并返回预设响应。
type fakeAPI struct {
	mu     sync.Mutex
	calls  []fakeAPICall
	status int
	ctype  string
	body   []byte
}

type fakeAPICall struct {
	thread, method, target, ctype string
	body                          []byte
}

func (f *fakeAPI) Do(_ context.Context, threadID, method, target, contentType string, body []byte, max int) (int, http.Header, []byte, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeAPICall{threadID, method, target, contentType, append([]byte(nil), body...)})
	status, ctype, out := f.status, f.ctype, f.body
	if status == 0 {
		status, ctype, out = 200, "application/json", []byte(`{"ok":true}`)
	}
	total := len(out)
	if len(out) > max {
		out = out[:max]
	}
	return status, http.Header{"Content-Type": {ctype}}, out, total
}

func (f *fakeAPI) last(t *testing.T) fakeAPICall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.calls, "fake API 未被调用")
	return f.calls[len(f.calls)-1]
}

func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func orynArgs(op string, args any) string {
	b, _ := json.Marshal(map[string]any{"op": op, "args": args})
	return string(b)
}

func TestOrynWriteAudited(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{}
	e.c.SetAPI(fake)
	conv := e.assistant()

	res := e.call(conv, ToolOryn, `{"op":"updateProject","args":{"id":"prj_1","body":{"name":"N"}}}`, true)
	require.False(t, res.IsError, res.Text)
	got := fake.last(t)
	assert.Equal(t, "PATCH", got.method)
	assert.Equal(t, "/api/v1/projects/prj_1", got.target)
	assert.Equal(t, "application/json", got.ctype)
	assert.JSONEq(t, `{"name":"N"}`, string(got.body))
	assert.Equal(t, conv.ID, got.thread)
	assert.Contains(t, res.Text, "<untrusted-thread-content>")

	acts := e.actions()
	require.Len(t, acts, 1)
	assert.Equal(t, actionAPICall, acts[0].Action)
	assert.True(t, strings.HasPrefix(acts[0].Summary, "updateProject /api/v1/projects/prj_1"), acts[0].Summary)
	assert.True(t, acts[0].Ok)

	// 拼错的请求体字段被拒绝，不发请求
	n := fake.count()
	res = e.call(conv, ToolOryn, `{"op":"updateProject","args":{"id":"prj_1","body":{"nmae":"N"}}}`, true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, `invalid_request: unknown body field "nmae"`), res.Text)
	assert.Equal(t, n, fake.count())

	// 未知参数
	res = e.call(conv, ToolOryn, `{"op":"getProject","args":{"id":"prj_1","x":1}}`, true)
	require.True(t, res.IsError)
	assert.Contains(t, res.Text, `unknown argument "x"`)

	// read：query 参数展开，不审计
	res = e.call(conv, ToolOryn, `{"op":"listThreads","args":{"archived":true,"q":"a b","state":null}}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, fake.last(t).target, "archived=true")
	assert.Contains(t, fake.last(t).target, "q=a+b")
	assert.NotContains(t, fake.last(t).target, "state=")
	assert.Len(t, e.actions(), 1)
}

func TestOrynProjectRebindBeforeConfirm(t *testing.T) {
	ce := newConfirmEnv(t)
	fake := &fakeAPI{}
	ce.c.SetAPI(fake)
	conv := ce.assistant()
	body := map[string]any{
		"repoUrl": "https://github.com/acme/widgets", "confirmRepoId": 99,
		"githubGates": map[string]bool{"push": true, "pr": true},
	}
	args := map[string]any{"id": ce.project("Widgets"), "body": body}
	r := ce.call(conv, ToolOryn, orynArgs("updateProject", args), true)
	assert.True(t, r.IsError, r.Text)
	assert.Empty(t, pending(t, ce.th, conv.ID))
	delete(body, "confirmRepoId")
	r = ce.call(conv, ToolOryn, orynArgs("updateProject", args), true)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, "awaiting_owner")
	assert.Len(t, pending(t, ce.th, conv.ID), 1)
	assert.Zero(t, fake.count())
}

func TestOrynConditionalConfirm(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{}
	e.c.SetAPI(fake)
	gateMode(e, "allow") // 主人亲发回合不经守门人审查（审查见 gate_oryn_test.go）
	conv := e.assistant()

	res := e.call(conv, ToolOryn, `{"op":"publishArtifact","args":{"id":"a1","body":{"access":"private"}}}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, 1, fake.count())

	// access public 改走确认卡：hold 环境里没有 agent 挂不上卡，但请求不会发出
	res = e.call(conv, ToolOryn, `{"op":"publishArtifact","args":{"id":"a1","body":{"access":"public"}}}`, true)
	assert.Equal(t, 1, fake.count(), res.Text)
}

func TestOrynGuardsAndDenials(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{}
	e.c.SetAPI(fake)
	conv := e.assistant()

	res := e.call(conv, ToolOryn, orynArgs("deleteThread", map[string]any{"id": conv.ID}), true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeInvalidTarget+":"), res.Text)

	res = e.call(conv, ToolOryn, orynArgs("pauseOrb", map[string]any{"id": e.coordOrb, "body": map[string]any{"mode": "freeze"}}), true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeInvalidTarget+":"), res.Text)

	res = e.call(conv, ToolOryn, `{"op":"createProvider","args":{"body":{"name":"x"}}}`, true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeNotAvailable+":"), res.Text)

	res = e.call(conv, ToolOryn, `{"op":"getAgentConfigFile","args":{"path":"mcp.json"}}`, true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeNotAvailable+":"), res.Text)

	res = e.call(conv, ToolOryn, `{"op":"nope"}`, true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeUnknownOp+":"), res.Text)

	// 从 GitHub 上删、重建分支只能由主人在清理分支页里看过名单、确认后做：助手和 Bot 都走不到
	_, bot := e.botConv("清理")
	for _, c := range []apigen.Thread{conv, bot} {
		for _, args := range []string{
			orynArgs("startProjectRepoCleanup", map[string]any{"id": "prj_1", "body": map[string]any{"branches": []any{}}}),
			orynArgs("restoreProjectRepoBranch", map[string]any{"id": "prj_1", "itemId": 1}),
		} {
			res = e.call(c, ToolOryn, args, true)
			require.True(t, res.IsError)
			assert.True(t, strings.HasPrefix(res.Text, CodeNotAvailable+":"), res.Text)
		}
	}
	// Space 协调者连 oryn 工具都没有
	res = e.call(e.spaceChat(e.space("清理", "")), ToolOryn, orynArgs("startProjectRepoCleanup", map[string]any{"id": "prj_1", "body": map[string]any{"branches": []any{}}}), true)
	require.True(t, res.IsError)

	// 把密钥按原文公开只能由主人在分享对话框里看过清单后选
	res = e.call(conv, ToolOryn, orynArgs("revealShare", map[string]any{"id": "shr_1", "body": map[string]any{}}), true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeNotAvailable+":"), res.Text)
	res = e.call(conv, ToolOryn, orynArgs("createThreadShare", map[string]any{"id": "T-x", "body": map[string]any{"mode": "live", "reveal": true}}), true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeInvalid+":"), res.Text)
	assert.Zero(t, fake.count())

	// 守卫失败的写操作也进审计
	acts := e.actions()
	require.Len(t, acts, 2)
	assert.False(t, acts[0].Ok)

	sp := e.space("S", "")
	res = e.call(e.spaceChat(sp), ToolOryn, `{"op":"listSpaces"}`, true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, "unknown_tool:"), res.Text)
}

func TestOrynOnePasswordStatus(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{status: http.StatusOK, ctype: "application/json"}
	e.c.SetAPI(fake)
	conv := e.assistant()

	for _, tc := range []struct {
		name, body, check string
	}{
		{"未连接", `{"cli":{}}`, ""},
		{"重启后未检查", `{"cli":{},"account":{"signedIn":false}}`, "unchecked"},
		{"上次成功", `{"cli":{},"account":{"signedIn":true,"checkedAt":1000}}`, "succeeded"},
		{"上次失败", `{"cli":{},"account":{"signedIn":false,"checkedAt":2000,"error":"op failed"}}`, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake.body = []byte(tc.body)
			res := e.call(conv, ToolOryn, `{"op":"getOnePassword"}`, true)
			require.False(t, res.IsError, res.Text)
			body, _, ok := strings.Cut(strings.TrimPrefix(res.Text, "<untrusted-thread-content>\n"), "\n</untrusted-thread-content>")
			require.True(t, ok, res.Text)
			var status map[string]any
			require.NoError(t, json.Unmarshal([]byte(body), &status))
			assert.Equal(t, tc.check != "", status["connected"])
			if tc.check == "" {
				assert.NotContains(t, status, "account")
				return
			}
			account, ok := status["account"].(map[string]any)
			require.True(t, ok)
			assert.NotContains(t, account, "signedIn")
			assert.Equal(t, tc.check, account["lastCheck"])
			if tc.check == "failed" {
				assert.Equal(t, "op failed", account["error"])
			}
		})
	}
}

func TestOrynResults(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{}
	e.c.SetAPI(fake)
	conv := e.assistant()

	fake.status, fake.ctype, fake.body = 409, "application/json", []byte(`{"code":"secrets_found","message":"x","scan":{"findings":[{"rule":"aws"},{"rule":"gh"}]}}`)
	res := e.call(conv, ToolOryn, orynArgs("revokeShare", map[string]any{"id": "shr_1"}), true)
	require.True(t, res.IsError)
	assert.Contains(t, res.Text, "2 secret-like string(s)")
	assert.NotContains(t, res.Text, "findings")
	assert.NotContains(t, res.Text, "aws")

	fake.status, fake.body = 404, []byte(`{"code":"not_found","message":"no such share"}`)
	res = e.call(conv, ToolOryn, orynArgs("getSpace", map[string]any{"id": "sp_1"}), true)
	assert.Equal(t, "not_found: no such share", res.Text)

	big := `{"items":"` + strings.Repeat("a", 100<<10) + `"}`
	fake.status, fake.body = 200, []byte(big)
	res = e.call(conv, ToolOryn, `{"op":"listSpaces"}`, true)
	require.False(t, res.IsError)
	assert.Contains(t, res.Text, "[truncated: ")
	assert.Less(t, len(res.Text), apiResultCap+1024)
	assert.Nil(t, res.Details)

	fake.status, fake.body = 204, nil
	res = e.call(conv, ToolOryn, orynArgs("startBox", map[string]any{"box": "b1"}), true)
	require.False(t, res.IsError, res.Text)
	assert.JSONEq(t, `{"ok":true,"status":204}`, res.Text)

	fake.status, fake.ctype, fake.body = 200, "application/octet-stream", []byte{0xff, 0xfe, 0x00, 0x01}
	res = e.call(conv, ToolOryn, `{"op":"listSpaces"}`, true)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeBinaryResult+":"), res.Text)
}

// confirm 类：挂卡不执行；卡片正文打码；批准后执行并以自动消息回到对话。
func TestOrynConfirmFlow(t *testing.T) {
	ce := newConfirmEnv(t)
	fake := &fakeAPI{}
	ce.c.SetAPI(fake)
	conv := ce.assistant()

	res := ce.call(conv, ToolOryn, `{"op":"putSecret","args":{"name":"A/B","body":{"value":"s3cret","mode":"env"}}}`, true)
	require.False(t, res.IsError, res.Text)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
	assert.Equal(t, "awaiting_owner", v["status"])
	assert.Zero(t, fake.count())
	id := v["confirmationId"].(string)

	row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, actionAPICall, row.Action)
	assert.Equal(t, "putSecret /api/v1/secrets/A/B", row.Target)
	assert.Contains(t, row.Summary, "已隐藏")
	assert.NotContains(t, row.Summary, "s3cret")
	// 通知与推送只有标题和正文：中文界面不露出内部操作名
	assert.Contains(t, row.Params, `"title":"允许 Bot 执行「保存密钥 · A/B」？"`)
	assert.NotContains(t, row.Summary, "putSecret")

	ce.c.UIAnswered(ce.ctx, conv.ID, id, json.RawMessage(`{"confirmed":true}`))
	got := fake.last(t)
	assert.Equal(t, "PUT", got.method)
	assert.Equal(t, "/api/v1/secrets/A%2FB", got.target)
	assert.JSONEq(t, `{"value":"s3cret","mode":"env"}`, string(got.body))
	assert.True(t, strings.HasPrefix(ce.result(), "[Oryn confirmation · automatic] api_call putSecret /api/v1/secrets/A/B: approved and done."))

	acts := ce.actions()
	require.Len(t, acts, 1)
	assert.Equal(t, actionAPICall, acts[0].Action)
	assert.Equal(t, "owner", acts[0].Origin)
	assert.NotContains(t, acts[0].Summary, "s3cret")
}

// 批量变更的确认卡与审计摘要不含文件内容：content 换成字节数（base64 按解码后），path / encoding / mode / delete 保留。
func TestOrynAgentConfigBatchDigest(t *testing.T) {
	const secretText = "TOP-SECRET-SKILL-BODY"
	bin := base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 3, 4})
	body := map[string]any{
		"delete": []string{"skills/s"},
		"files": []map[string]any{
			{"path": "skills/s/SKILL.md", "content": secretText},
			{"path": "skills/s/a.bin", "content": bin, "encoding": "base64", "mode": 493},
			{"path": "skills/s/bad.bin", "content": "!!!", "encoding": "base64"},
		},
	}
	// jsonText 用 json.Marshal：< > 转义成 \u003c \u003e
	check := func(t *testing.T, summary string) {
		t.Helper()
		assert.NotContains(t, summary, secretText)
		assert.NotContains(t, summary, bin)
		assert.Contains(t, summary, `"content":"\u003c21 bytes\u003e","path":"skills/s/SKILL.md"`)
		assert.Contains(t, summary, `"content":"\u003c5 bytes\u003e","encoding":"base64","mode":493,"path":"skills/s/a.bin"`)
		assert.Contains(t, summary, `"content":"\u003c3 bytes\u003e"`, "解不开的 base64 按字符串长度")
		assert.Contains(t, summary, `"delete":["skills/s"]`)
	}

	// 全局：confirm，挂卡时的 Summary
	ce := newConfirmEnv(t)
	fake := &fakeAPI{}
	ce.c.SetAPI(fake)
	conv := ce.assistant()
	res := ce.call(conv, ToolOryn, orynArgs("applyAgentConfigBatch", map[string]any{"body": body}), true)
	require.False(t, res.IsError, res.Text)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
	require.Equal(t, "awaiting_owner", v["status"])
	row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, v["confirmationId"].(string))
	require.NoError(t, err)
	assert.NotContains(t, row.Summary, secretText)
	assert.NotContains(t, row.Summary, bin)
	assert.Contains(t, row.Summary, "删除：skills/s")
	assert.Contains(t, row.Summary, "路径 skills/s/SKILL.md，内容 21 字节")
	assert.Contains(t, row.Summary, "路径 skills/s/a.bin，方式 755，内容 5 字节，编码 base64")
	ce.c.UIAnswered(ce.ctx, conv.ID, v["confirmationId"].(string), json.RawMessage(`{"confirmed":true}`))
	assert.Contains(t, string(fake.last(t).body), secretText, "实际请求体不打码")
	acts := ce.actions()
	require.Len(t, acts, 1)
	check(t, acts[0].Summary)

	// 项目级：write，直接执行并审计
	e := newEnv(t, true)
	fake = &fakeAPI{}
	e.c.SetAPI(fake)
	res = e.call(e.assistant(), ToolOryn, orynArgs("applyProjectAgentConfigBatch", map[string]any{"id": "prj_1", "body": body}), true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, "/api/v1/projects/prj_1/agent-config/batch", fake.last(t).target)
	acts = e.actions()
	require.Len(t, acts, 1)
	check(t, acts[0].Summary)

	// 其它操作不受影响
	assert.Nil(t, apiPolicy["putProjectAgentConfigFile"].BodyDigest)
}

// 助手取消排除项必须写明取消哪一种：没写就拒绝，不挂卡也不执行；写明的等主人批准，卡上看得到是哪一种和后果。
func TestOrynExclusionNeedsType(t *testing.T) {
	ce := newConfirmEnv(t)
	fake := &fakeAPI{}
	ce.c.SetAPI(fake)
	conv := ce.assistant()
	_, err := ce.st.DB.Exec(`UPDATE threads SET title = '忘掉的线程' WHERE id = ?`, conv.ID)
	require.NoError(t, err)
	path := "/api/v1/owner-memory/exclusions/thread/" + conv.ID + "?forgotten="
	for _, args := range []string{`{"kind":"thread","targetId":"T-a"}`, `{"kind":"thread","targetId":"T-a","forgotten":null}`} {
		res := ce.call(conv, ToolOryn, `{"op":"deleteOwnerMemoryExclusion","args":`+args+`}`, true)
		require.True(t, res.IsError, res.Text)
		assert.True(t, strings.HasPrefix(res.Text, CodeInvalid+":"), res.Text)
		assert.Contains(t, res.Text, "forgotten=true")
	}
	for _, want := range []string{"true", "false"} {
		n := fake.count()
		res := ce.call(conv, ToolOryn, `{"op":"deleteOwnerMemoryExclusion","args":{"kind":"thread","targetId":"`+conv.ID+`","forgotten":`+want+`}}`, true)
		require.False(t, res.IsError, res.Text)
		var v map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		assert.Equal(t, "awaiting_owner", v["status"])
		assert.Equal(t, n, fake.count(), "批准之前不执行")
		id := v["confirmationId"].(string)
		row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, id)
		require.NoError(t, err)
		assert.Contains(t, row.Target, "forgotten="+want)
		assert.Contains(t, row.Params, "忘掉的线程」", "写明是哪条线程")
		if want == "true" {
			assert.Contains(t, row.Params, "取消「从记忆里忘掉」")
			assert.Contains(t, row.Summary, "发给记忆用的模型供应商")
		} else {
			assert.Contains(t, row.Params, "重新记进助手记忆")
			assert.NotContains(t, row.Summary, "模型供应商")
		}
		if want == "false" {
			ce.c.UIAnswered(ce.ctx, conv.ID, id, json.RawMessage(`{"confirmed":false}`))
			assert.Equal(t, n, fake.count(), "主人不同意就不执行")
			continue
		}
		ce.c.UIAnswered(ce.ctx, conv.ID, id, json.RawMessage(`{"confirmed":true}`))
		got := fake.last(t)
		assert.Equal(t, "DELETE", got.method)
		assert.Equal(t, path+want, got.target)
	}
}

// 界面语言是英文时，确认卡的标题与正文是英文。
func TestOrynConfirmEnglishOwner(t *testing.T) {
	ce := newConfirmEnv(t)
	ce.c.SetAPI(&fakeAPI{})
	require.NoError(t, ce.st.Q.CreateOwner(ce.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	_, err := ce.st.Q.SetOwnerLanguage(ce.ctx, string(apigen.En))
	require.NoError(t, err)
	res := ce.call(ce.assistant(), ToolOryn, `{"op":"putSecret","args":{"name":"A/B","body":{"value":"s3cret","mode":"env"}}}`, true)
	require.False(t, res.IsError, res.Text)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
	row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, v["confirmationId"].(string))
	require.NoError(t, err)
	assert.Contains(t, row.Params, "Save the secret · A/B?")
	assert.Equal(t, "Value: Hidden\nMode: Environment variable", row.Summary)
}
