package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

var fakeagyBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "acp-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeagyBin = filepath.Join(dir, "fakeagy")
	cmd := exec.Command("go", "build", "-o", fakeagyBin, "github.com/Lynricsy/Oryn/cmd/fakeagy")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fakeagy:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// agyProc 是一个跑着的 fakeagy acp 进程与它上面的连接。
type agyProc struct {
	conn *Conn
	cmd  *exec.Cmd
	dir  string
}

func startAgy(t *testing.T, script string, h Handler, geminiDir string) *agyProc {
	t.Helper()
	dir := t.TempDir()
	if geminiDir == "" {
		geminiDir = filepath.Join(dir, "gemini")
	}
	sp := filepath.Join(dir, "script.json")
	require.NoError(t, os.WriteFile(sp, []byte(script), 0o600))
	cmd := exec.Command(fakeagyBin, "acp", "--process-per-session", "--disable-telemetry", "--gemini-dir", geminiDir, "--log-file", filepath.Join(dir, "acp.log"))
	cmd.Env = append(os.Environ(), "FAKEAGY_SCRIPT="+sp, "FAKEAGY_RECORD="+filepath.Join(dir, "record.jsonl"))
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())
	c := NewConn(stdout, stdin, h)
	p := &agyProc{conn: c, cmd: cmd, dir: dir}
	t.Cleanup(p.stop)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	init, err := c.Initialize(ctx, InitializeRequest{ClientInfo: &Implementation{Name: "oryn", Title: "Oryn", Version: "test"}})
	require.NoError(t, err)
	require.Equal(t, ProtocolVersion, init.ProtocolVersion)
	require.True(t, init.AgentCapabilities.McpCapabilities.HTTP)
	require.NotNil(t, init.AgentCapabilities.SessionCapabilities.Resume)
	return p
}

func (p *agyProc) stop() {
	_ = p.conn.Close()
	_ = p.cmd.Wait()
}

// textOf 拼出某会话全部 agent_message_chunk。
func (r *recorder) textOf(sessionID, kind string) string {
	var b strings.Builder
	for _, n := range r.snapshot() {
		if n.SessionID == sessionID && n.Update.Kind == kind && n.Update.Content != nil {
			b.WriteString(n.Update.Content.Text)
		}
	}
	return b.String()
}

// tools 是测试用 CallHandler。
type tools struct {
	call func(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error)
}

func (tools) Tools() []mcpbridge.Tool {
	return []mcpbridge.Tool{
		{Name: "read", Description: "读文件", InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`), Meta: map[string]any{"antigravity/alwaysLoad": true}},
		{Name: "bash"},
	}
}

func (h tools) Call(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
	return h.call(ctx, c)
}

func newBridge(t *testing.T) (*mcpbridge.Bridge, string) {
	t.Helper()
	b := mcpbridge.New()
	srv := httptest.NewServer(b)
	t.Cleanup(func() {
		b.Close()
		srv.Close()
	})
	return b, srv.URL
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestE2EStreamingToolsPermissionCancel(t *testing.T) {
	t.Parallel()
	script := `{"thoughtLevels":["low","high"],"commands":["help","clear"],"turns":[
		{"match":"stream","steps":[{"thought":"思考中","chunk":2},{"text":"你好，世界","chunk":2}],"usage":{"inputTokens":7,"outputTokens":3}},
		{"match":"tool","steps":[{"text":"before\n"},{"tool":{"name":"read","arguments":{"path":"a.txt"},"permission":true}},{"text":"after"}]},
		{"match":"parked","steps":[{"tool":{"name":"bash","arguments":{}}}]},
		{"match":"wait","steps":[{"text":"waiting"},{"waitCancel":true}]},
		{"match":"auth","steps":[{"error":{"code":-32000,"message":"Authentication required"}}]}]}`
	rec := &recorder{}
	var permMu sync.Mutex
	allow := true
	rec.perm = func(ctx context.Context, req RequestPermissionRequest) RequestPermissionResponse {
		permMu.Lock()
		defer permMu.Unlock()
		require.Equal(t, "mcp_oryn_read", req.ToolCall.Title)
		require.JSONEq(t, `{"path":"a.txt"}`, string(req.ToolCall.RawInput))
		if allow {
			return AllowOnce(req)
		}
		return Reject(req)
	}
	p := startAgy(t, script, rec, "")
	b, base := newBridge(t)
	parked := make(chan context.Context, 1)
	tn := b.Open(tools{call: func(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
		if c.Name == "bash" {
			parked <- ctx
			<-ctx.Done()
			return mcpbridge.Result{}, ctx.Err()
		}
		var args struct{ Path string }
		require.NoError(t, json.Unmarshal(c.Arguments, &args))
		return mcpbridge.Result{Content: []mcpbridge.Content{{Type: "text", Text: "内容 of " + args.Path}}}, nil
	}})
	ctx := ctxT(t)
	ns, err := p.conn.NewSession(ctx, NewSessionRequest{
		Cwd:        p.dir,
		McpServers: []McpServer{HTTPServer("oryn", base+tn.Path(), HTTPHeader{Name: "Authorization", Value: tn.Authorization()})},
		Meta:       Meta{"antigravity": map[string]any{"disabledTools": []string{"*"}}},
	})
	require.NoError(t, err)
	tn.Bind(ns.SessionID)
	sid := ns.SessionID
	require.Equal(t, []string{"gemini-4-carbon", "gemini-4-hydrogen"}, FindOption(ns.ConfigOptions, ConfigModel).Values())
	lv := FindOption(ns.ConfigOptions, ConfigThoughtLevel)
	require.Equal(t, []string{"low", "high"}, lv.Values())
	require.Equal(t, "high", lv.CurrentValue)
	require.Eventually(t, func() bool {
		for _, n := range rec.snapshot() {
			if n.Update.Kind == UpdateAvailableCommands {
				return len(n.Update.AvailableCommands) == 2 && n.Update.AvailableCommands[1].Name == "clear"
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond)

	set, err := p.conn.SetConfigOption(ctx, SetConfigOptionRequest{SessionID: sid, ConfigID: ConfigThoughtLevel, Value: "low"})
	require.NoError(t, err)
	require.Equal(t, "low", FindOption(set.ConfigOptions, ConfigThoughtLevel).CurrentValue)
	_, err = p.conn.SetConfigOption(ctx, SetConfigOptionRequest{SessionID: sid, ConfigID: ConfigModel, Value: "nope"})
	var rpc *RPCError
	require.ErrorAs(t, err, &rpc)

	// 流式文本与思考。
	r, err := p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("stream please")}})
	require.NoError(t, err)
	require.Equal(t, StopEndTurn, r.StopReason)
	require.Equal(t, int64(7), r.Usage.InputTokens)
	require.Equal(t, "思考中", rec.textOf(sid, UpdateAgentThoughtChunk))
	require.Equal(t, "你好，世界", rec.textOf(sid, UpdateAgentMessageChunk))

	// 经桥调工具（先过权限），结果写进回显。
	r, err = p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("use tool")}})
	require.NoError(t, err)
	require.Equal(t, StopEndTurn, r.StopReason)
	require.Contains(t, rec.textOf(sid, UpdateAgentMessageChunk), "before\ntool:read:ok:内容 of a.txt\nafter")
	var titles []string
	for _, n := range rec.snapshot() {
		if n.Update.Kind == UpdateToolCall {
			titles = append(titles, n.Update.Title)
		}
	}
	require.Equal(t, []string{"mcp_oryn_read"}, titles)

	// 权限被拒：工具不执行。
	permMu.Lock()
	allow = false
	permMu.Unlock()
	_, err = p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("use tool again")}})
	require.NoError(t, err)
	require.Contains(t, rec.textOf(sid, UpdateAgentMessageChunk), "tool:read:rejected\n")

	// 挂起中的工具调用被取消：桥上的 Call 看到 ctx 取消，回合以 cancelled 结束。
	resCh := make(chan PromptResponse, 1)
	go func() {
		r, err := p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("parked")}})
		require.NoError(t, err)
		resCh <- r
	}()
	callCtx := <-parked
	require.NoError(t, p.conn.Cancel(sid))
	select {
	case <-callCtx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("取消回合后桥上的调用没有被取消")
	}
	require.Equal(t, StopCancelled, (<-resCh).StopReason)

	// 等待中的回合被取消。
	go func() {
		r, err := p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("wait")}})
		require.NoError(t, err)
		resCh <- r
	}()
	require.Eventually(t, func() bool { return strings.Contains(rec.textOf(sid, UpdateAgentMessageChunk), "waiting") }, 10*time.Second, 5*time.Millisecond)
	require.NoError(t, p.conn.Cancel(sid))
	require.Equal(t, StopCancelled, (<-resCh).StopReason)

	// 以 ACP 错误结束。
	_, err = p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("auth")}})
	require.ErrorAs(t, err, &rpc)
	require.Equal(t, CodeAuthRequired, rpc.Code)

	// 关闭后的会话不能再用。
	require.NoError(t, p.conn.CloseSession(ctx, sid))
	_, err = p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("x")}})
	require.ErrorAs(t, err, &rpc)

	// FAKEAGY_RECORD 记下了 session/new 带的 _meta。
	rec2, err := os.ReadFile(filepath.Join(p.dir, "record.jsonl"))
	require.NoError(t, err)
	require.Contains(t, string(rec2), `"disabledTools":["*"]`)
}

func TestE2EResumeAfterRestartAndCrash(t *testing.T) {
	t.Parallel()
	gemini := t.TempDir()
	script := `{"turns":[{"match":"crash","steps":[{"exit":3}]}]}`
	rec := &recorder{}
	p := startAgy(t, script, rec, gemini)
	ctx := ctxT(t)
	ns, err := p.conn.NewSession(ctx, NewSessionRequest{Cwd: p.dir})
	require.NoError(t, err)
	r, err := p.conn.Prompt(ctx, PromptRequest{SessionID: ns.SessionID, Prompt: []ContentBlock{TextBlock("hi")}})
	require.NoError(t, err)
	require.Equal(t, StopEndTurn, r.StopReason)
	require.Equal(t, "prompt:hi\n", rec.textOf(ns.SessionID, UpdateAgentMessageChunk))

	// 进程崩溃：等待中的调用以断开失败。
	_, err = p.conn.Prompt(ctx, PromptRequest{SessionID: ns.SessionID, Prompt: []ContentBlock{TextBlock("crash")}})
	require.ErrorIs(t, err, ErrDisconnected)

	// 新进程认会话库，resume 接得上；不认识的会话 resume 失败。
	rec2 := &recorder{}
	q := startAgy(t, script, rec2, gemini)
	res, err := q.conn.ResumeSession(ctx, ResumeSessionRequest{SessionID: ns.SessionID, Cwd: q.dir})
	require.NoError(t, err)
	require.NotNil(t, FindOption(res.ConfigOptions, ConfigModel))
	_, err = q.conn.Prompt(ctx, PromptRequest{SessionID: ns.SessionID, Prompt: []ContentBlock{TextBlock("again")}})
	require.NoError(t, err)
	_, err = q.conn.ResumeSession(ctx, ResumeSessionRequest{SessionID: "00000000-0000-4000-8000-000000000000", Cwd: q.dir})
	var rpc *RPCError
	require.ErrorAs(t, err, &rpc)
}

func TestE2ESteeringNativeLoginLoad(t *testing.T) {
	t.Parallel()
	gemini := t.TempDir()
	script := `{"requireLogin":true,"groupedModels":true,"turns":[
		{"match":"steer me","steps":[{"tool":{"name":"read"}},{"text":"end"}]},
		{"match":"native","steps":[{"native":{"title":"run_command","permission":true}},{"genMetadata":{"input":9,"output":1}}]}]}`
	rec := &recorder{}
	p := startAgy(t, script, rec, gemini)
	ctx := ctxT(t)
	_, err := p.conn.NewSession(ctx, NewSessionRequest{Cwd: p.dir})
	var rpc *RPCError
	require.ErrorAs(t, err, &rpc)
	require.Equal(t, CodeAuthRequired, rpc.Code)

	login := exec.Command(fakeagyBin, "acp", "--login", "--gemini-dir", gemini)
	login.Stdin = strings.NewReader("code\n")
	require.NoError(t, login.Run())

	b, base := newBridge(t)
	release := make(chan struct{})
	parked := make(chan struct{}, 1)
	tn := b.Open(tools{call: func(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
		parked <- struct{}{}
		<-release
		return mcpbridge.Result{Content: []mcpbridge.Content{{Type: "text", Text: "r"}}}, nil
	}})
	ns, err := p.conn.NewSession(ctx, NewSessionRequest{Cwd: p.dir, McpServers: []McpServer{HTTPServer("oryn", base+tn.Path(), HTTPHeader{Name: "Authorization", Value: tn.Authorization()})}})
	require.NoError(t, err)
	tn.Bind(ns.SessionID)
	sid := ns.SessionID
	require.Equal(t, "gemini", FindOption(ns.ConfigOptions, ConfigModel).Options[0].Group)

	// steering：回合挂在工具上时再发 prompt，先前的 prompt 落定，回合由新的 prompt 作结。
	first := make(chan PromptResponse, 1)
	go func() {
		r, err := p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("steer me")}})
		require.NoError(t, err)
		first <- r
	}()
	<-parked
	second := make(chan PromptResponse, 1)
	go func() {
		r, err := p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("look at this"), ImageBlock("image/png", "QUJD")}})
		require.NoError(t, err)
		second <- r
	}()
	require.Equal(t, StopEndTurn, (<-first).StopReason)
	close(release)
	require.Equal(t, StopEndTurn, (<-second).StopReason)
	require.Equal(t, "tool:read:ok:r\nsteer:look at this\n[image image/png 4]\nend", rec.textOf(sid, UpdateAgentMessageChunk))

	// 原生工具请求权限，被拒；gen_metadata 写进会话库。
	_, err = p.conn.Prompt(ctx, PromptRequest{SessionID: sid, Prompt: []ContentBlock{TextBlock("native")}})
	require.NoError(t, err)
	require.Contains(t, rec.textOf(sid, UpdateAgentMessageChunk), "native:run_command:rejected\n")
	st, err := os.Stat(filepath.Join(gemini, "antigravity-cli", "conversations", sid+".db"))
	require.NoError(t, err)
	require.NotZero(t, st.Size())

	// session/load 把历史发回。
	rec2 := &recorder{}
	q := startAgy(t, script, rec2, gemini)
	_, err = q.conn.LoadSession(ctx, LoadSessionRequest{SessionID: sid, Cwd: q.dir})
	require.NoError(t, err)
	_, err = p.conn.LoadSession(ctx, LoadSessionRequest{SessionID: sid, Cwd: p.dir})
	require.NoError(t, err)
	require.Contains(t, rec.textOf(sid, UpdateUserMessageChunk), "steer me")
}
