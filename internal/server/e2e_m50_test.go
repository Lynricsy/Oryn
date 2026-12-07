package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M50 端到端（计划 S8）：真实的 orynd（agy 经 `orynd agy-exec` 沙箱运行）、替身 agy（cmd/fakeagy，脚本放在可执行文件旁）、
// 一台 process 驱动的工作 orb；客户端按调研第 8 节抓到的 omp 线上形状，经 orb 自己的出站代理
// （orbd egress → link → orynd egress.Handler → Antigravity 网关）发请求。

// m50Script 是替身 agy 的剧本：一轮带思考与用量的文本，一轮工具调用往返。
const m50Script = `{"turns":[
 {"match":"M50-HELLO","steps":[{"genMetadata":{"input":40,"output":8,"cacheRead":2,"cacheWrite":0,"thought":3}},{"thought":"weighing"},{"text":"Hello from Antigravity","chunk":5}]},
 {"match":"M50-TOOL","steps":[{"tool":{"name":"read","arguments":{"path":"/etc/hostname"}}},{"text":"read done"}]}
]}`

// m50GitHost 只为让 setup 在 orb 的 git 配置里写出出站代理地址（测试据此找到这台 orb 的出站代理）。
const m50GitHost = "git.m50.example"

type m50Env struct {
	*stack
	agyDir string // antigravity 目录
	thread string
	orb    string
	home   string
	egress string // orb 的出站代理（http://127.0.0.1:<端口>）
}

func TestE2EM50(t *testing.T) {
	// 替身 agy 与它的剧本：放在一个所有人可达的目录里（root 运行时 agy 降权到专用账号）
	agyBin, err := os.MkdirTemp("", "oryn-e2e-agy-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(agyBin) })
	require.NoError(t, os.Chmod(agyBin, 0o755))
	raw, err := os.ReadFile(filepath.Join(binDir, "fakeagy"))
	require.NoError(t, err)
	agyPath := filepath.Join(agyBin, "agy")
	require.NoError(t, os.WriteFile(agyPath, raw, 0o755))
	require.NoError(t, os.WriteFile(agyPath+".json", []byte(m50Script), 0o644))
	agyDir, err := os.MkdirTemp("", "oryn-e2e-agydir-*")
	require.NoError(t, err)
	require.NoError(t, os.Chmod(agyDir, 0o755))
	t.Cleanup(func() { _ = os.RemoveAll(agyDir) })

	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)},
		func(c *config.Orynd) {
			c.Antigravity.AgyPath = agyPath
			c.Antigravity.Dir = filepath.Join(agyDir, "antigravity")
		})
	e := &m50Env{stack: s, agyDir: filepath.Join(agyDir, "antigravity")}

	var st m50Status
	e.rest("GET", "/api/v1/antigravity", nil, &st, 200)
	if !st.Available {
		if os.Getenv("ORYN_REQUIRE_SANDBOX") == "1" {
			t.Fatalf("本机不能运行 agy（ORYN_REQUIRE_SANDBOX=1）：%s", st.UnavailableReason)
		}
		t.Skipf("本机不能运行 agy：%s", st.UnavailableReason)
	}

	steps := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"启用与登录", e.stepEnableAndLogin},
		{"注入到工作orb且凭据不进orb", e.stepInjected},
		{"没同意时出站代理拒绝", e.stepConsent},
		{"按omp线上形状对话与工具往返", e.stepWire},
		{"登出撤掉注入", e.stepSignOut},
	}
	for _, st := range steps {
		ok := t.Run(st.name, func(sub *testing.T) {
			e.stack.t = sub
			defer func() { e.stack.t = t }()
			st.fn(sub)
		})
		if !ok {
			t.Fatalf("%s 失败，后续步骤依赖它，停止", st.name)
		}
	}
}

type m50Status struct {
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailableReason"`
	Sandbox           struct {
		SwitchUser    bool `json:"switchUser"`
		RestrictPaths bool `json:"restrictPaths"`
	} `json:"sandbox"`
	Enabled   bool  `json:"enabled"`
	RiskAckAt int64 `json:"riskAckAt"`
	Account   struct {
		State string `json:"state"`
		Email string `json:"email"`
	} `json:"account"`
	Models []struct {
		ID string `json:"id"`
	} `json:"models"`
}

// 1. 没确认风险就启用 → 409；确认并启用；替身的 --login：授权地址、授权码 → 账号 ok、名单非空、Active 为真。
func (e *m50Env) stepEnableAndLogin(t *testing.T) {
	var apiErr struct {
		Code string `json:"code"`
	}
	e.rest("PUT", "/api/v1/antigravity/settings", map[string]any{"enabled": true}, &apiErr, 409)
	assert.Equal(t, "risk_ack_required", apiErr.Code)
	assert.False(t, e.srv.Antigravity.Active())

	var st m50Status
	e.rest("PUT", "/api/v1/antigravity/settings", map[string]any{"acknowledgeRisk": true, "enabled": true}, &st, 200)
	assert.True(t, st.Enabled)
	assert.NotZero(t, st.RiskAckAt)
	assert.Equal(t, "signed_out", st.Account.State)
	assert.True(t, st.Sandbox.SwitchUser || st.Sandbox.RestrictPaths, "agy 经 agy-exec 隔离运行")
	assert.False(t, e.srv.Antigravity.Active(), "没登录不注入")

	var login struct {
		LoginID string `json:"loginId"`
		URL     string `json:"url"`
	}
	e.rest("POST", "/api/v1/antigravity/login", nil, &login, 200)
	require.NotEmpty(t, login.LoginID)
	assert.True(t, strings.HasPrefix(login.URL, "https://accounts.google.com/"), login.URL)
	e.rest("POST", "/api/v1/antigravity/login/"+login.LoginID+"/code", map[string]any{"code": "m50-auth-code"}, &st, 200)
	assert.Equal(t, "ok", st.Account.State)
	assert.Equal(t, "owner@example.com", st.Account.Email)
	require.NotEmpty(t, st.Models)
	assert.Equal(t, "gemini-4-carbon", st.Models[0].ID)
	assert.True(t, e.srv.Antigravity.Active())
	require.Len(t, e.srv.Antigravity.Builtins(), 1)
}

// 2. 新开的工作 orb 经 setup 拿到注入的 provider：baseUrl 指向出站代理的 /llm/antigravity/v1；agy 的凭据不在 orb 的任何
// 文件与进程环境里。
func (e *m50Env) stepInjected(t *testing.T) {
	_, err := e.srv.Vault.Put(context.Background(), "git/"+m50GitHost+"/token", "proxy", "m50-git-token", nil)
	require.NoError(t, err)
	var created struct {
		Thread threadView `json:"thread"`
	}
	e.rest("POST", "/api/v1/threads", map[string]any{
		"prompt":   "hello from m50",
		"executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"},
	}, &created, 201)
	th := e.waitThread(created.Thread.ID, 90*time.Second, func(v threadView) bool {
		return (v.State == "idle" || v.State == "awaiting_input") && v.OrbID != ""
	})
	e.thread, e.orb, e.home = th.ID, th.OrbID, e.drv.HomeDir(th.OrbID)

	cmd := exec.Command("git", "config", "--global", "--get", "http.http://"+m50GitHost+"/.proxy")
	cmd.Env = []string{"HOME=" + e.home, "PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
	out, err := cmd.Output()
	require.NoError(t, err, "orb 的 git 配置里应有出站代理")
	e.egress = strings.TrimSpace(string(out))
	require.True(t, strings.HasPrefix(e.egress, "http://127.0.0.1:"), e.egress)

	models := e.modelsYML(t)
	require.Contains(t, models, "antigravity:")
	assert.Contains(t, models, "/llm/antigravity/v1")
	assert.Contains(t, models, "openai-completions")
	assert.Contains(t, models, "x-oryn-agy-session")
	assert.Contains(t, models, "gemini-4-carbon")

	// 凭据不进 orb：替身登录时写的令牌（access / refresh）不出现在 orb 的任何文件与相关进程的环境里
	tokRaw, err := os.ReadFile(filepath.Join(e.agyDir, "gemini", "antigravity-cli", "antigravity-oauth-token"))
	require.NoError(t, err, "替身登录应把凭据写在控制面的 antigravity 目录里")
	var tok struct {
		Token struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
		} `json:"token"`
	}
	require.NoError(t, json.Unmarshal(tokRaw, &tok))
	secrets := [][]byte{[]byte(tok.Token.Access), []byte(tok.Token.Refresh), []byte("m50-auth-code")}
	require.NotEmpty(t, tok.Token.Access)
	files := 0
	require.NoError(t, filepath.WalkDir(filepath.Dir(e.home), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		files++
		for _, sec := range secrets {
			if bytes.Contains(b, sec) {
				t.Errorf("orb 文件 %s 含有 agy 的凭据", p)
			}
		}
		return nil
	}))
	assert.Positive(t, files)
	envs := 0
	ents, err := os.ReadDir("/proc")
	require.NoError(t, err)
	for _, de := range ents {
		if _, err := strconv.Atoi(de.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", de.Name(), "environ"))
		if err != nil || !bytes.Contains(b, []byte(e.orb)) {
			continue
		}
		envs++
		for _, sec := range secrets {
			assert.False(t, bytes.Contains(b, sec), "orb 的进程 %s 的环境含有 agy 的凭据", de.Name())
		}
	}
	assert.Positive(t, envs, "应找到这台 orb 的进程（orbd、agent）")
}

// 3. AI 数据同意：接收方 model:antigravity@antigravity.google 列在同意接口里；没同意时出站代理回 403 ai_consent_required，同意后放行。
func (e *m50Env) stepConsent(t *testing.T) {
	require.NoError(t, e.srv.Store.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "主人", UserHandle: []byte("m50"), CreatedAt: 1}))
	var consent struct {
		Recipients []struct {
			ID string `json:"id"`
		} `json:"recipients"`
		Required bool `json:"required"`
	}
	e.rest("GET", "/api/v1/settings/ai-data-consent", nil, &consent, 200)
	var ids []string
	for _, r := range consent.Recipients {
		ids = append(ids, r.ID)
	}
	require.Contains(t, ids, "model:antigravity@antigravity.google")
	assert.True(t, consent.Required)

	r := e.chat(t, "", m50Req(m50Sys(), m50User("M50-HELLO consent check")))
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Contains(t, r.raw, "ai_consent_required")

	e.rest("PUT", "/api/v1/settings/ai-data-consent", map[string]any{"recipientIds": ids}, &consent, 200)
	assert.False(t, consent.Required)
}

// 4. 按 omp 19.4.3 的线上形状：先打 6 个探测 GET；一轮文本（思考、正文、用量），一轮工具调用往返（assistant 的
// tool_calls 参数被重新序列化、role:tool 结果）续在同一个会话上。
func (e *m50Env) stepWire(t *testing.T) {
	for _, p := range []string{"/v1/models", "/version", "/live", "/.well-known/serviceinfo", "/v1/cluster/auth", "/v1/system/info"} {
		resp, err := http.Get(e.egress + "/llm/antigravity" + p)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Contains(t, []int{200, 404}, resp.StatusCode, "探测 %s：%s", p, body)
		if p == "/v1/models" {
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Contains(t, string(body), "gemini-4-carbon")
		}
	}

	session := "019aee5e-m50-session"
	first := []map[string]any{m50Sys(), m50User("M50-HELLO, please greet me.")}
	r1 := e.chat(t, session, m50Req(first...))
	require.Equal(t, http.StatusOK, r1.status, r1.raw)
	assert.Equal(t, "Hello from Antigravity", r1.content)
	assert.Equal(t, "weighing", r1.reasoning)
	assert.Equal(t, "stop", r1.finish)
	require.NotNil(t, r1.usage, r1.raw)
	assert.Equal(t, 42, r1.usage.PromptTokens)
	assert.Equal(t, 11, r1.usage.CompletionTokens)
	assert.Equal(t, 2, r1.usage.Details.Cached)
	assert.Equal(t, 3, r1.usage.Completion.Reasoning)
	assert.True(t, r1.done)

	second := append(first,
		map[string]any{"role": "assistant", "content": r1.content, "reasoning_content": r1.reasoning},
		m50User("M50-TOOL: read the hostname."))
	r2 := e.chat(t, session, m50Req(second...))
	require.Equal(t, http.StatusOK, r2.status, r2.raw)
	assert.Equal(t, "tool_calls", r2.finish)
	require.Len(t, r2.calls, 1, r2.raw)
	call := r2.calls[0]
	assert.Equal(t, "read", call.Function.Name)
	assert.JSONEq(t, `{"path":"/etc/hostname"}`, call.Function.Arguments)
	require.NotNil(t, r2.usage)

	// omp 回放时重新序列化参数（空白归一、键序保留）
	var args any
	require.NoError(t, json.Unmarshal([]byte(call.Function.Arguments), &args))
	reser, _ := json.MarshalIndent(args, "", " ")
	call.Function.Arguments = string(reser)
	third := append(second,
		map[string]any{"role": "assistant", "content": "", "tool_calls": []m50ToolCall{call}},
		map[string]any{"role": "tool", "tool_call_id": call.ID, "content": "m50-host"})
	r3 := e.chat(t, session, m50Req(third...))
	require.Equal(t, http.StatusOK, r3.status, r3.raw)
	assert.Equal(t, "tool:read:ok:m50-host\nread done", r3.content)
	assert.Equal(t, "stop", r3.finish)
	require.NotNil(t, r3.usage)

	var st struct {
		ActiveSessions int `json:"activeSessions"`
	}
	e.rest("GET", "/api/v1/antigravity", nil, &st, 200)
	assert.Equal(t, 1, st.ActiveSessions, "三次请求续在同一个 agy 会话上")
}

// 5. 登出：账号 signed_out、名单清空、Builtins 为空，下发到 orb 的 models.yml 不再有 antigravity。
func (e *m50Env) stepSignOut(t *testing.T) {
	var st m50Status
	e.rest("DELETE", "/api/v1/antigravity/account", nil, &st, 200)
	assert.Equal(t, "signed_out", st.Account.State)
	assert.Empty(t, st.Models)
	assert.False(t, e.srv.Antigravity.Active())
	assert.Empty(t, e.srv.Antigravity.Builtins())
	require.Eventually(t, func() bool {
		return !strings.Contains(e.modelsYML(t), "antigravity")
	}, 60*time.Second, 100*time.Millisecond, "登出后下发的 models.yml 应撤掉 antigravity")
	r := e.chat(t, "", m50Req(m50Sys(), m50User("M50-HELLO after sign-out")))
	assert.NotEqual(t, http.StatusOK, r.status, "登出后出站路由不再放行")
}

func (e *m50Env) modelsYML(t *testing.T) string {
	b, err := os.ReadFile(filepath.Join(e.home, ".omp", "agent", "models.yml"))
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return string(b)
}

// ---------------------------------------------------------------- omp 的线上形状

func m50Sys() map[string]any {
	return map[string]any{"role": "system", "content": "You are omp's trusted coding assistant.\n\n## functions\n\n### read\nRead a file from the workspace."}
}

// m50User 是 omp 的用户消息：两个文本块，先 <system-reminder>（日期与工作目录），再是输入。
func m50User(text string) map[string]any {
	return map[string]any{"role": "user", "content": []map[string]any{
		{"type": "text", "text": "<system-reminder>\nToday: 2026-12-07; current working directory: '/home/user/workspace'.\n</system-reminder>"},
		{"type": "text", "text": text},
	}}
}

func m50Req(msgs ...map[string]any) map[string]any {
	return map[string]any{
		"model": "gemini-4-carbon", "messages": msgs, "stream": true,
		"stream_options": map[string]any{"include_usage": true}, "reasoning_effort": "medium", "max_completion_tokens": 65536,
		"tools": []map[string]any{{"type": "function", "function": map[string]any{
			"name": "read", "description": "",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []string{"path"}},
		}}},
	}
}

type m50ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type m50Result struct {
	status             int
	raw                string
	content, reasoning string
	finish             string
	calls              []m50ToolCall
	usage              *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		Details          struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		Completion struct {
			Reasoning int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	}
	done bool
}

// chat 以 omp 的身份经 orb 的出站代理发一次流式补全（session 非空时带 x-oryn-agy-session），解析 SSE。
func (e *m50Env) chat(t *testing.T, session string, body map[string]any) *m50Result {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, e.egress+"/llm/antigravity/v1/chat/completions", bytes.NewReader(b))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set("x-oryn-agy-session", session)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	r := &m50Result{status: resp.StatusCode}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		raw, _ := io.ReadAll(resp.Body)
		r.raw = string(raw)
		return r
	}
	var all strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		all.WriteString(sc.Text() + "\n")
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			r.done = true
			break
		}
		var ch struct {
			Choices []struct {
				Delta struct {
					Content          string        `json:"content"`
					ReasoningContent string        `json:"reasoning_content"`
					ToolCalls        []m50ToolCall `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage json.RawMessage `json:"usage"`
		}
		require.NoError(t, json.Unmarshal([]byte(data), &ch), data)
		if len(ch.Usage) > 0 && string(ch.Usage) != "null" {
			require.NoError(t, json.Unmarshal(ch.Usage, &r.usage))
		}
		for _, c := range ch.Choices {
			r.content += c.Delta.Content
			r.reasoning += c.Delta.ReasoningContent
			r.calls = append(r.calls, c.Delta.ToolCalls...)
			if c.FinishReason != nil {
				r.finish = *c.FinishReason
			}
		}
	}
	r.raw = all.String()
	return r
}
