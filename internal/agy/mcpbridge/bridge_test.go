package mcpbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// handler 是测试用 CallHandler。
type handler struct {
	tools []Tool
	call  func(ctx context.Context, c Call) (Result, error)
}

func (h *handler) Tools() []Tool { return h.tools }
func (h *handler) Call(ctx context.Context, c Call) (Result, error) {
	return h.call(ctx, c)
}

func setup(t *testing.T, h *handler) (*Bridge, *Tenant, string) {
	t.Helper()
	return setupKeepAlive(t, h, KeepAlive)
}

func setupKeepAlive(t *testing.T, h *handler, keepAlive time.Duration) (*Bridge, *Tenant, string) {
	t.Helper()
	b := New()
	b.keepAlive = keepAlive
	srv := httptest.NewServer(b)
	t.Cleanup(func() {
		b.Close()
		srv.Close()
	})
	tn := b.Open(h)
	tn.Bind("conv-1")
	return b, tn, srv.URL
}

type postOpt func(*http.Request)

func post(t *testing.T, ctx context.Context, url, auth, body string, opts ...postOpt) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func callBody(id, name, conv string) string {
	meta := `{"progressToken":"pt"`
	if conv != "" {
		meta += `,"antigravity.google/conversation_id":"` + conv + `"`
	}
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"` + name + `","arguments":{"x":1},"_meta":` + meta + `}}}`
}

// sse 读 SSE 事件：注释行原样返回（带 ":" 前缀），事件返回 data。
type sse struct{ sc *bufio.Scanner }

func newSSE(r io.Reader) *sse { return &sse{sc: bufio.NewScanner(r)} }

func (s *sse) next() (string, error) {
	var data []string
	for s.sc.Scan() {
		line := s.sc.Text()
		switch {
		case strings.HasPrefix(line, ":"):
			return line, nil
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: "))
		case line == "" && len(data) > 0:
			return strings.Join(data, "\n"), nil
		}
	}
	if err := s.sc.Err(); err != nil {
		return "", err
	}
	return "", io.EOF
}

func TestAuthFailures(t *testing.T) {
	t.Parallel()
	called := make(chan struct{}, 10)
	h := &handler{call: func(ctx context.Context, c Call) (Result, error) {
		called <- struct{}{}
		return Result{}, nil
	}}
	b, tn, base := setup(t, h)
	ctx := context.Background()
	url := base + tn.Path()
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	require.Equal(t, http.StatusOK, post(t, ctx, url, tn.Authorization(), ping).StatusCode)
	require.Equal(t, http.StatusUnauthorized, post(t, ctx, url, "Bearer wrong", ping).StatusCode)
	require.Equal(t, http.StatusUnauthorized, post(t, ctx, url, "", ping).StatusCode)
	require.Equal(t, http.StatusUnauthorized, post(t, ctx, url, tn.Secret, ping).StatusCode) // 少了 Bearer 前缀
	// 别的租户的 secret 不能用在这个租户上。
	other := b.Open(h)
	require.Equal(t, http.StatusUnauthorized, post(t, ctx, url, other.Authorization(), ping).StatusCode)
	// 非回环 Host / Origin（DNS 重绑定）。
	host := func(r *http.Request) { r.Host = "evil.example:80" }
	require.Equal(t, http.StatusForbidden, post(t, ctx, url, tn.Authorization(), ping, host).StatusCode)
	origin := func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }
	require.Equal(t, http.StatusForbidden, post(t, ctx, url, tn.Authorization(), ping, origin).StatusCode)
	local := func(r *http.Request) { r.Host = "localhost:1"; r.Header.Set("Origin", "http://[::1]:3") }
	require.Equal(t, http.StatusOK, post(t, ctx, url, tn.Authorization(), ping, local).StatusCode)
	// 路径不对。
	require.Equal(t, http.StatusNotFound, post(t, ctx, base+"/mcp/", tn.Authorization(), ping).StatusCode)
	require.Equal(t, http.StatusNotFound, post(t, ctx, base+tn.Path()+"/x", tn.Authorization(), ping).StatusCode)
	require.Equal(t, http.StatusNotFound, post(t, ctx, base+"/mcp/nokey", tn.Authorization(), ping).StatusCode)

	// conversation_id 不符、缺失，或租户还没绑定会话：tools/call 被拒，处理器不被调用。
	resp := post(t, ctx, url, tn.Authorization(), callBody("2", "read", "conv-2"))
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	var rpc rpcResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&rpc))
	require.JSONEq(t, `2`, string(rpc.ID))
	require.NotNil(t, rpc.Error)
	require.Equal(t, http.StatusForbidden, post(t, ctx, url, tn.Authorization(), callBody("3", "read", "")).StatusCode)
	other.Bind("")
	require.Equal(t, http.StatusForbidden, post(t, ctx, base+other.Path(), other.Authorization(), callBody("4", "read", "")).StatusCode)
	require.Empty(t, called)

	// 关闭的租户：404。
	tn.Close()
	tn.Close() // 可重复
	require.Equal(t, http.StatusNotFound, post(t, ctx, url, tn.Authorization(), ping).StatusCode)
	require.Equal(t, http.StatusNotFound, post(t, ctx, url, tn.Authorization(), callBody("5", "read", "conv-1")).StatusCode)
	require.Empty(t, called)
}

func TestMethods(t *testing.T) {
	t.Parallel()
	h := &handler{tools: []Tool{
		{Name: "read", Description: "读", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`), Meta: map[string]any{"antigravity/alwaysLoad": true}},
		{Name: "bare"},
	}}
	_, tn, base := setup(t, h)
	ctx := context.Background()
	url := base + tn.Path()
	rpc := func(body string) map[string]any {
		resp := post(t, ctx, url, tn.Authorization(), body)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
		var m map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&m))
		return m
	}
	init := rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"agy"}}}`)
	require.Equal(t, "2025-03-26", init["result"].(map[string]any)["protocolVersion"])
	init = rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2099-01-01"}}`)
	require.Equal(t, supportedVersions[0], init["result"].(map[string]any)["protocolVersion"])

	list := rpc(`{"jsonrpc":"2.0","id":"l","method":"tools/list"}`)
	require.Equal(t, "l", list["id"])
	raw, _ := json.Marshal(list["result"])
	require.JSONEq(t, `{"tools":[
		{"name":"read","description":"读","inputSchema":{"type":"object","properties":{}},"_meta":{"antigravity/alwaysLoad":true}},
		{"name":"bare","description":"","inputSchema":{"type":"object"}}]}`, string(raw))
	require.Nil(t, h.tools[1].InputSchema) // 不改处理器自己的切片

	unknown := rpc(`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`)
	require.Equal(t, float64(codeMethodNotFound), unknown["error"].(map[string]any)["code"])

	// 只有通知：202。
	resp := post(t, ctx, url, tn.Authorization(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	// 批量：逐个应答；tools/call 不能放在批里。
	resp = post(t, ctx, url, tn.Authorization(), `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},`+callBody("2", "read", "conv-1")+`]`)
	var batch []rpcResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&batch))
	require.Len(t, batch, 2)
	require.Nil(t, batch[0].Error)
	require.Equal(t, codeInvalidRequest, batch[1].Error.Code)

	// 解析失败、方法不对、DELETE。
	resp = post(t, ctx, url, tn.Authorization(), `{not json`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", tn.Authorization())
	get, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = get.Body.Close()
	require.Equal(t, http.StatusMethodNotAllowed, get.StatusCode)
}

func TestBodyLimit(t *testing.T) {
	t.Parallel()
	_, tn, base := setup(t, &handler{})
	body := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("a", MaxBody) + `"}}`
	resp := post(t, context.Background(), base+tn.Path(), tn.Authorization(), body)
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
}

func TestCallKeepAliveAndResult(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	got := make(chan Call, 1)
	h := &handler{call: func(ctx context.Context, c Call) (Result, error) {
		got <- c
		<-release
		return Result{Content: []Content{{Type: "text", Text: ""}, {Type: "image", Data: "QUJD", MimeType: "image/png"}}, IsError: true}, nil
	}}
	_, tn, base := setupKeepAlive(t, h, 20*time.Millisecond)
	resp := post(t, context.Background(), base+tn.Path(), tn.Authorization(), callBody(`"c-7"`, "read", "conv-1"))
	// 响应头立即到达，处理器还挂着。
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	c := <-got
	require.Equal(t, "c-7", c.ID)
	require.Equal(t, "read", c.Name)
	require.JSONEq(t, `{"x":1}`, string(c.Arguments))
	require.Equal(t, "conv-1", c.Meta[ConversationMetaKey])

	s := newSSE(resp.Body)
	ev, err := s.next()
	require.NoError(t, err)
	require.Equal(t, ": keepalive", ev)
	ev, err = s.next()
	require.NoError(t, err)
	require.JSONEq(t, `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"pt","progress":1,"message":"Oryn 正在执行工具"}}`, ev)
	close(release)
	for {
		ev, err = s.next()
		require.NoError(t, err)
		if !strings.HasPrefix(ev, ":") && !strings.Contains(ev, "notifications/progress") {
			break
		}
	}
	require.JSONEq(t, `{"jsonrpc":"2.0","id":"c-7","result":{"content":[{"type":"text","text":""},{"type":"image","data":"QUJD","mimeType":"image/png"}],"isError":true}}`, ev)
	_, err = s.next()
	require.ErrorIs(t, err, io.EOF)
}

func TestCallErrorAndTenantClose(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	h := &handler{call: func(ctx context.Context, c Call) (Result, error) {
		if c.Name == "boom" {
			return Result{}, errors.New("执行失败")
		}
		started <- struct{}{}
		<-ctx.Done()
		return Result{}, errors.New("租户已关闭")
	}}
	_, tn, base := setup(t, h)
	resp := post(t, context.Background(), base+tn.Path(), tn.Authorization(), callBody("1", "boom", "conv-1"))
	ev, err := newSSE(resp.Body).next()
	require.NoError(t, err)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"执行失败"}}`, ev)

	resp = post(t, context.Background(), base+tn.Path(), tn.Authorization(), callBody("2", "wait", "conv-1"))
	<-started
	tn.Close()
	ev, err = newSSE(resp.Body).next()
	require.NoError(t, err)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":2,"error":{"code":-32603,"message":"租户已关闭"}}`, ev)
}

func TestClientDisconnectCancelsCall(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	h := &handler{call: func(ctx context.Context, c Call) (Result, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return Result{}, ctx.Err()
	}}
	_, tn, base := setup(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	resp := post(t, ctx, base+tn.Path(), tn.Authorization(), callBody("1", "read", "conv-1"))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	<-started
	cancel()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("客户端断开后 Call 的 ctx 没有取消")
	}
}

func TestParallelCalls(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	arrived := 0
	both := make(chan struct{})
	h := &handler{call: func(ctx context.Context, c Call) (Result, error) {
		mu.Lock()
		arrived++
		if arrived == 2 {
			close(both)
		}
		mu.Unlock()
		// 两个调用都挂上之后才放行：串行处理的桥会在这里卡死。
		select {
		case <-both:
		case <-time.After(5 * time.Second):
			return Result{}, errors.New("另一个调用没有并发到达")
		}
		return Result{Content: []Content{{Type: "text", Text: "r-" + c.ID}}}, nil
	}}
	_, tn, base := setup(t, h)
	var wg sync.WaitGroup
	results := make([]string, 2)
	for i, id := range []string{"1", "2"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := post(t, context.Background(), base+tn.Path(), tn.Authorization(), callBody(id, "read", "conv-1"))
			ev, err := newSSE(resp.Body).next()
			if err == nil {
				results[i] = ev
			}
		}()
	}
	wg.Wait()
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"r-1"}]}}`, results[0])
	require.JSONEq(t, `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"r-2"}]}}`, results[1])
}

func TestTenantKeysRotate(t *testing.T) {
	t.Parallel()
	b := New()
	t1, t2 := b.Open(&handler{}), b.Open(&handler{})
	require.NotEqual(t, t1.Key, t2.Key)
	require.NotEqual(t, t1.Secret, t2.Secret)
	require.Len(t, t1.Key, 32)
	require.Equal(t, "/mcp/"+t1.Key, t1.Path())
	b.Close()
	require.Error(t, t1.ctx.Err())
	require.Error(t, t2.ctx.Err())
}
