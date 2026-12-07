package mcpbridge_test

import (
	"context"
	"errors"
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

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

var fakeagyBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mcpbridge-test-")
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

type updates struct {
	mu   sync.Mutex
	text strings.Builder
}

func (u *updates) Update(n acp.SessionNotification) {
	if n.Update.Kind == acp.UpdateAgentMessageChunk && n.Update.Content != nil {
		u.mu.Lock()
		u.text.WriteString(n.Update.Content.Text)
		u.mu.Unlock()
	}
}

func (u *updates) RequestPermission(_ context.Context, req acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	return acp.Reject(req)
}

func (u *updates) String() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.text.String()
}

// barrier 是两个调用都到了才一起放行的工具处理器。
type barrier struct {
	mu      sync.Mutex
	arrived int
	both    chan struct{}
	calls   []mcpbridge.Call
}

func (b *barrier) Tools() []mcpbridge.Tool {
	return []mcpbridge.Tool{{Name: "a"}, {Name: "b"}, {Name: "call_tool"}}
}

func (b *barrier) Call(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
	b.mu.Lock()
	b.arrived++
	b.calls = append(b.calls, c)
	if b.arrived == 2 {
		close(b.both)
	}
	b.mu.Unlock()
	select {
	case <-b.both:
	case <-ctx.Done():
		return mcpbridge.Result{}, ctx.Err()
	case <-time.After(10 * time.Second):
		return mcpbridge.Result{}, errors.New("并行调用没有同时到达")
	}
	return mcpbridge.Result{Content: []mcpbridge.Content{{Type: "text", Text: "done-" + c.Name}}}, nil
}

func TestE2EParallelToolsThroughFakeagy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sp := filepath.Join(dir, "script.json")
	require.NoError(t, os.WriteFile(sp, []byte(`{"turns":[{"match":"go","steps":[
		{"listTools":true},
		{"tools":[{"name":"a","arguments":{"n":1}},{"name":"b"}]},
		{"tool":{"name":"a","conversationId":"someone-else"}}]}]}`), 0o600))
	cmd := exec.Command(fakeagyBin, "acp", "--process-per-session")
	cmd.Env = append(os.Environ(), "FAKEAGY_SCRIPT="+sp)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())
	up := &updates{}
	conn := acp.NewConn(stdout, stdin, up)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = cmd.Wait()
	})

	br := mcpbridge.New()
	srv := httptest.NewServer(br)
	t.Cleanup(srv.Close)
	h := &barrier{both: make(chan struct{})}
	tn := br.Open(h)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = conn.Initialize(ctx, acp.InitializeRequest{ClientInfo: &acp.Implementation{Name: "oryn", Version: "test"}})
	require.NoError(t, err)
	ns, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: dir, McpServers: []acp.McpServer{
		acp.HTTPServer("oryn", srv.URL+tn.Path(), acp.HTTPHeader{Name: "Authorization", Value: tn.Authorization()}),
	}})
	require.NoError(t, err)
	tn.Bind(ns.SessionID)
	resp, err := conn.Prompt(ctx, acp.PromptRequest{SessionID: ns.SessionID, Prompt: []acp.ContentBlock{acp.TextBlock("go")}})
	require.NoError(t, err)
	require.Equal(t, acp.StopEndTurn, resp.StopReason)
	out := up.String()
	require.Contains(t, out, "tools:a,b,call_tool\n")
	require.Contains(t, out, "tool:a:ok:done-a\ntool:b:ok:done-b\n")
	// 冒用别的会话 id 的调用被桥拒在门外，处理器只见过那两次。
	require.Contains(t, out, "tool:a:httperror:HTTP 403")
	h.mu.Lock()
	defer h.mu.Unlock()
	require.Len(t, h.calls, 2)
	for _, c := range h.calls {
		require.Equal(t, ns.SessionID, c.Meta[mcpbridge.ConversationMetaKey])
	}
}
