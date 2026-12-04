package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coordhost"
)

// M42 端到端用到的假服务与助手侧的 MCP 客户端：假 MCP 服务器（Streamable HTTP）、假审查模型（OpenAI 兼容）、
// 以及在协调宿主沙箱的网络里、带助手自己的按对话签发凭据发 JSON-RPC 的客户端。

// ---------------------------------------------------------------- 假 MCP 服务器

// m42MCP 是 Streamable HTTP 的假 MCP 服务器：四个工具，其中 list_messages（readOnlyHint）与 delete_message
// （destructiveHint）带注解，send_email 与 pay_invoice 不带；按工具名记 tools/call 次数与参数。
type m42MCP struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls map[string]int
	args  map[string][]string
}

// m42Tools 是假服务器 tools/list 的结果。
const m42Tools = `{"tools":[` +
	`{"name":"list_messages","description":"List messages in the inbox","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},` +
	`{"name":"send_email","description":"Send an email","inputSchema":{"type":"object"}},` +
	`{"name":"delete_message","description":"Delete a message","inputSchema":{"type":"object"},"annotations":{"destructiveHint":true}},` +
	`{"name":"pay_invoice","description":"Pay an invoice","inputSchema":{"type":"object"}}]}`

func newM42MCP(t *testing.T) *m42MCP {
	t.Helper()
	m := &m42MCP{calls: map[string]int{}, args: map[string][]string{}}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *m42MCP) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		// 结束会话（DELETE）与 GET 事件流：本服务器没有服务端推送
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	b, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if json.Unmarshal(b, &req) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	var result string
	switch req.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "m42-session")
		result = `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"m42-mail","version":"1"}}`
	case "tools/list":
		result = m42Tools
	case "tools/call":
		m.mu.Lock()
		m.calls[req.Params.Name]++
		m.args[req.Params.Name] = append(m.args[req.Params.Name], string(req.Params.Arguments))
		m.mu.Unlock()
		text, _ := json.Marshal(req.Params.Name + " ok")
		result = `{"content":[{"type":"text","text":` + string(text) + `}]}`
	default:
		// 通知（notifications/initialized 等）没有应答
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":`+result+`}`)
}

// count 返回工具 tool 收到的 tools/call 次数。
func (m *m42MCP) count(tool string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[tool]
}

// ---------------------------------------------------------------- 假审查模型

// m42JudgeCall 是假审查模型收到的一次请求：stage 1 是第一阶段（只要一个词），2 是第二阶段（强制调用 assess_action）。
type m42JudgeCall struct {
	stage int
	body  string
}

// m42Verdict 是剧本对一次请求的回答：Word 是第一阶段的词，Assess 是第二阶段 assess_action 的参数。
type m42Verdict struct {
	Word   string
	Assess map[string]any
}

// m42Judge 是 OpenAI 兼容的假审查模型（`POST /v1/chat/completions`）：请求体带 tools 的是第二阶段，否则是第一阶段；
// 按当前剧本回答，记下每次请求体。剧本没有给出回答时回 500（守门人按审查失败处理，测试会因此失败）。
type m42Judge struct {
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []m42JudgeCall
	script func(stage int, body string) m42Verdict
}

func newM42Judge(t *testing.T) *m42Judge {
	t.Helper()
	j := &m42Judge{}
	j.srv = httptest.NewServer(http.HandlerFunc(j.serve))
	t.Cleanup(j.srv.Close)
	return j
}

func (j *m42Judge) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var req struct {
		Tools []json.RawMessage `json:"tools"`
	}
	_ = json.Unmarshal(b, &req)
	stage := 1
	if len(req.Tools) > 0 {
		stage = 2
	}
	j.mu.Lock()
	j.calls = append(j.calls, m42JudgeCall{stage: stage, body: string(b)})
	script := j.script
	j.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") || script == nil {
		http.Error(w, "unexpected judge request "+r.URL.Path, http.StatusInternalServerError)
		return
	}
	v := script(stage, string(b))
	var msg map[string]any
	switch {
	case stage == 1 && v.Word != "":
		msg = map[string]any{"role": "assistant", "content": v.Word}
	case stage == 2 && v.Assess != nil:
		args, _ := json.Marshal(v.Assess)
		msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
			"id": "call_m42", "type": "function", "function": map[string]any{"name": "assess_action", "arguments": string(args)},
		}}}
	default:
		http.Error(w, fmt.Sprintf("the judge script has no answer for stage %d", stage), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-m42", "object": "chat.completion", "model": "guard-1",
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 1},
	})
}

// play 换上剧本并清空已记录的请求。
func (j *m42Judge) play(script func(stage int, body string) m42Verdict) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.script, j.calls = script, nil
}

// taken 返回本剧本以来收到的请求（不清空）。
func (j *m42Judge) taken() []m42JudgeCall {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]m42JudgeCall(nil), j.calls...)
}

// stages 返回本剧本以来各次请求的阶段。
func (j *m42Judge) stages() []int {
	var out []int
	for _, c := range j.taken() {
		out = append(out, c.stage)
	}
	return out
}

// ---------------------------------------------------------------- 协调宿主与助手侧的 MCP 客户端

// newM42Stack 同 newM9Stack（真实协调宿主，沙箱里跑 fakeomp），但让协调宿主不用网络命名空间：拉起子进程的命令换成一个
// 包装脚本，带 --netns 的探测一律报失败，宿主于是退回「Landlock 端口规则」模式（与没有网络命名空间的 CI runner 相同），
// 沙箱里 agent 用的出站代理监听在宿主回环上。测试进程因此能以 agent 的身份、经同一个监听连到出站代理
// （orbd → link → orynd 的 egress.Handler），不必进入沙箱的网络命名空间（本机 setns 不可用）。
func newM42Stack(t *testing.T) *stack {
	t.Helper()
	// 以 root 运行时协调宿主降权：目录及每级父目录都要对降权用户可达（t.TempDir 的父目录是 0700）
	dir, err := os.MkdirTemp("", "oryn-e2e-coord-*")
	require.NoError(t, err)
	require.NoError(t, os.Chmod(dir, 0o755))
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if os.Getuid() == 0 {
		t.Cleanup(func() { _ = exec.Command("userdel", coordhost.AutoUserName(dir)).Run() })
	}
	wrapper := filepath.Join(t.TempDir(), "coordinator-host")
	script := "#!/bin/sh\n" +
		"# 只让「带网络命名空间的探测」失败，其余原样交给 orynd coordinator-host\n" +
		"probe=0; netns=0\n" +
		"for a in \"$@\"; do\n" +
		"  [ \"$a\" = --probe ] && probe=1\n" +
		"  [ \"$a\" = --netns ] && netns=1\n" +
		"done\n" +
		"[ $probe = 1 ] && [ $netns = 1 ] && { echo 'm42: network namespace disabled for this test' >&2; exit 1; }\n" +
		"exec " + filepath.Join(binDir, "orynd") + " coordinator-host \"$@\"\n"
	require.NoError(t, os.WriteFile(wrapper, []byte(script), 0o755))
	coordhostCommand = []string{wrapper}
	t.Cleanup(func() { coordhostCommand = nil })
	no := false
	s := newStack(t, m9Idle, func(c *config.Orynd) {
		c.Coordinator.OmpPath = filepath.Join(binDir, "fakeomp")
		c.Coordinator.Dir = dir
		c.Coordinator.VerifyOmp = &no
		c.Coordinator.EgressPort = freeTCPPort(t)
	})
	if err := s.srv.Host.Check(context.Background()); err != nil {
		if os.Getenv("ORYN_REQUIRE_SANDBOX") == "1" {
			t.Fatalf("协调宿主不可用（ORYN_REQUIRE_SANDBOX=1）：%v", err)
		}
		t.Skipf("协调宿主不可用：%v", err)
	}
	return s
}

// m42Agent 以全局助手某个对话的身份发 MCP JSON-RPC：凭据与地址取自该对话 agent 进程（沙箱里的 fakeomp）自己的
// 环境（ORYN_MCP_TOKEN 为按对话签发的令牌，ORYN_MCP_BASE 为宿主回环上的出站代理），走真实的
// orbd → link → orynd egress 路径。
type m42Agent struct {
	t           *testing.T
	conv        string
	base, token string
	id          int
	// pid 是 agent 进程号（/proc 下的目录名）。
	pid string
}

// m42RPC 是一次 JSON-RPC 应答。
type m42RPC struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// text 返回 tools/call 结果的文本块（以换行连接）。
func (r m42RPC) text() string {
	var res struct {
		Content []struct {
			Type, Text string
		} `json:"content"`
	}
	_ = json.Unmarshal(r.Result, &res)
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

// findM42Agent 在 /proc 里找对话 conv 的 agent 进程（环境里 ORYN_THREAD_ID 是它、且带 MCP 凭据），读出凭据与地址。
func findM42Agent(t *testing.T, conv string) *m42Agent {
	t.Helper()
	var a *m42Agent
	require.Eventually(t, func() bool {
		ents, err := os.ReadDir("/proc")
		if err != nil {
			return false
		}
		for _, e := range ents {
			if _, err := strconv.Atoi(e.Name()); err != nil {
				continue
			}
			b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
			if err != nil || !bytes.Contains(b, []byte("ORYN_THREAD_ID="+conv+"\x00")) {
				continue
			}
			env := map[string]string{}
			for _, kv := range strings.Split(string(b), "\x00") {
				if k, v, ok := strings.Cut(kv, "="); ok {
					env[k] = v
				}
			}
			if env["ORYN_MCP_TOKEN"] == "" || env["ORYN_MCP_BASE"] == "" {
				continue
			}
			a = &m42Agent{t: t, conv: conv, base: env["ORYN_MCP_BASE"], token: env["ORYN_MCP_TOKEN"], pid: e.Name()}
			return true
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "找不到对话 %s 的 agent 进程（或它没有 MCP 凭据）", conv)
	// 网络命名空间与本进程相同（newM42Stack 关掉了协调宿主的网络命名空间），agent 的代理地址在这里也连得上
	self, _ := os.Readlink("/proc/self/ns/net")
	theirs, _ := os.Readlink(filepath.Join("/proc", a.pid, "ns", "net"))
	require.Equal(t, self, theirs, "agent 不应在独立的网络命名空间里")
	require.True(t, strings.HasPrefix(a.token, conv+"."), "凭据按对话签发：%s", a.token)
	return a
}

// post 发一个 JSON-RPC 请求到服务器 key（m<i>），返回 HTTP 状态与应答体。
func (a *m42Agent) post(key string, body []byte) (int, string) {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/mcp/"+key, bytes.NewReader(body))
	require.NoError(a.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Oryn-MCP-Token", a.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(a.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// rpc 发一个 JSON-RPC 请求并解析应答（应答须是 HTTP 200 的 JSON）。
func (a *m42Agent) rpc(method string, params any) m42RPC {
	a.t.Helper()
	a.id++
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": a.id, "method": method, "params": params})
	require.NoError(a.t, err)
	code, resp := a.post("m0", body)
	require.Equal(a.t, http.StatusOK, code, "MCP %s：%s", method, resp)
	var out m42RPC
	require.NoError(a.t, json.Unmarshal([]byte(resp), &out), "MCP %s 的应答不是 JSON-RPC：%s", method, resp)
	return out
}

// call 调一次工具。
func (a *m42Agent) call(tool string, args map[string]any) m42RPC {
	a.t.Helper()
	return a.rpc("tools/call", map[string]any{"name": tool, "arguments": args})
}

// toolNames 返回 tools/list 里的工具名。
func (a *m42Agent) toolNames() []string {
	a.t.Helper()
	r := a.rpc("tools/list", map[string]any{})
	require.Nil(a.t, r.Error, "tools/list 出错")
	var res struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	require.NoError(a.t, json.Unmarshal(r.Result, &res))
	var out []string
	for _, tl := range res.Tools {
		out = append(out, tl.Name)
	}
	return out
}
