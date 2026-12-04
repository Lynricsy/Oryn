package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// fakeMCPTools 构造一个时钟可拨、探测可数的缓存：list 返回 tools / err（由 set 改），每次调用先等 gate（非 nil 时）。
type fakeMCPTools struct {
	c     *MCPToolCache
	calls atomic.Int32
	mu    sync.Mutex
	now   time.Time
	tools []mcpprobe.Tool
	err   error
	gate  chan struct{}
}

func newFakeMCPTools() *fakeMCPTools {
	f := &fakeMCPTools{now: time.Unix(1_800_000_000, 0)}
	f.c = NewMCPToolCache()
	f.c.now = func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
	f.c.list = func(ctx context.Context, url string, headers map[string]string) ([]mcpprobe.Tool, error) {
		f.calls.Add(1)
		if f.gate != nil {
			<-f.gate
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.tools, f.err
	}
	return f
}

func (f *fakeMCPTools) advance(d time.Duration) { f.mu.Lock(); f.now = f.now.Add(d); f.mu.Unlock() }

func (f *fakeMCPTools) set(tools []mcpprobe.Tool, err error) {
	f.mu.Lock()
	f.tools, f.err = tools, err
	f.mu.Unlock()
}

// M42 S4：注解缓存命中、10 分钟过期后重取；不同服务器（地址或请求头不同）各自缓存。
func TestMCPToolCacheHitAndExpiry(t *testing.T) {
	f := newFakeMCPTools()
	f.set([]mcpprobe.Tool{
		{Name: "send_mail", Annotations: mcpprobe.Annotations{Title: "Send", DestructiveHint: new(false), OpenWorldHint: new(true)}},
		{Name: "list_mail"},
	}, nil)
	rt := egress.MCPRoute{URL: "http://mcp.internal/mcp", Headers: map[string]string{"Authorization": "Bearer a"}}
	ctx := context.Background()

	a, ok := f.c.Annotations(ctx, rt, "send_mail")
	require.True(t, ok)
	assert.Equal(t, "Send", a.Title)
	assert.Equal(t, new(false), a.DestructiveHint)
	assert.Equal(t, new(true), a.OpenWorldHint)
	assert.Nil(t, a.ReadOnlyHint, "没声明的 hint 为 nil")
	a, ok = f.c.Annotations(ctx, rt, "list_mail")
	require.True(t, ok, "工具在但没有注解：返回全空的注解")
	assert.Equal(t, mcpprobe.Annotations{}, *a)
	_, ok = f.c.Annotations(ctx, rt, "nope")
	assert.False(t, ok, "没有这个工具")
	assert.Equal(t, int32(1), f.calls.Load(), "命中缓存")

	// 地址或请求头不同是另一台服务器
	_, _ = f.c.Tools(ctx, egress.MCPRoute{URL: rt.URL, Headers: map[string]string{"Authorization": "Bearer b"}})
	assert.Equal(t, int32(2), f.calls.Load())

	f.advance(mcpToolsTTL - time.Second)
	_, ok = f.c.Annotations(ctx, rt, "send_mail")
	assert.True(t, ok)
	assert.Equal(t, int32(2), f.calls.Load(), "未到期不重取")

	f.set([]mcpprobe.Tool{{Name: "send_mail", Annotations: mcpprobe.Annotations{DestructiveHint: new(true)}}}, nil)
	f.advance(time.Second)
	a, ok = f.c.Annotations(ctx, rt, "send_mail")
	require.True(t, ok)
	assert.Equal(t, new(true), a.DestructiveHint, "过期后重取到新注解")
	assert.Equal(t, int32(3), f.calls.Load())
	_, ok = f.c.Annotations(ctx, rt, "list_mail")
	assert.False(t, ok)
	assert.Equal(t, int32(3), f.calls.Load())
}

// M43 OAuth 路由：没有令牌来源时按未授权、不探测；有令牌时以 Bearer 覆盖配置里的 Authorization、其余头照带；令牌轮换
// 不换缓存键（仍命中）。
func TestMCPToolCacheOAuth(t *testing.T) {
	f := newFakeMCPTools()
	f.set([]mcpprobe.Tool{{Name: "search"}}, nil)
	var got map[string]string
	list := f.c.list
	f.c.list = func(ctx context.Context, url string, headers map[string]string) ([]mcpprobe.Tool, error) {
		got = headers
		return list(ctx, url, headers)
	}
	rt := egress.MCPRoute{
		Name: "notion", URL: "https://mcp.notion.example/mcp", OAuthKey: "k1",
		Headers: map[string]string{"authorization": "Bearer static", "X-Extra": "x"},
	}
	ctx := context.Background()

	_, err := f.c.Tools(ctx, rt)
	require.ErrorIs(t, err, ErrMCPNotAuthorized)
	assert.Zero(t, f.calls.Load(), "未授权不探测")

	f.advance(mcpToolsFailTTL + time.Second)
	tok := "tok-1"
	f.c.SetAuth(func(_ context.Context, key string) (string, error) {
		assert.Equal(t, "k1", key)
		return tok, nil
	})
	tools, err := f.c.Tools(ctx, rt)
	require.NoError(t, err)
	require.Len(t, tools, 1)
	assert.Equal(t, map[string]string{"Authorization": "Bearer tok-1", "X-Extra": "x"}, got)
	assert.Equal(t, "Bearer static", rt.Headers["authorization"], "不改路由自己的请求头")

	tok = "tok-2"
	_, err = f.c.Tools(ctx, rt)
	require.NoError(t, err)
	assert.Equal(t, int32(1), f.calls.Load(), "令牌轮换仍命中缓存")
}

// 并发请求同一服务器只探测一次；调用方的 ctx 先结束时自己返回，探测照常完成并写进缓存。
func TestMCPToolCacheSingleflight(t *testing.T) {
	f := newFakeMCPTools()
	f.set([]mcpprobe.Tool{{Name: "x", Annotations: mcpprobe.Annotations{ReadOnlyHint: new(true)}}}, nil)
	f.gate = make(chan struct{})
	rt := egress.MCPRoute{URL: "http://mcp.internal/mcp"}

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.c.Tools(cctx, rt)
	assert.ErrorIs(t, err, context.Canceled)

	var wg sync.WaitGroup
	got := make([]bool, 16)
	for i := range got {
		wg.Go(func() {
			a, ok := f.c.Annotations(context.Background(), rt, "x")
			got[i] = ok && a.ReadOnlyHint != nil && *a.ReadOnlyHint
		})
	}
	close(f.gate)
	wg.Wait()
	for i, ok := range got {
		assert.True(t, ok, i)
	}
	assert.Equal(t, int32(1), f.calls.Load(), "并发只探测一次（含已放弃等待的那次）")
}

// 上游失败：按无注解处理，失败结果短暂缓存，到期后重试成功。
func TestMCPToolCacheFailure(t *testing.T) {
	f := newFakeMCPTools()
	f.set(nil, errors.New("tools/list: connection refused"))
	rt := egress.MCPRoute{URL: "http://mcp.internal/sse"}
	ctx := context.Background()

	a, ok := f.c.Annotations(ctx, rt, "send_mail")
	assert.False(t, ok)
	assert.Nil(t, a)
	_, err := f.c.Tools(ctx, rt)
	require.Error(t, err)
	assert.Equal(t, int32(1), f.calls.Load(), "失败结果也缓存")

	f.set([]mcpprobe.Tool{{Name: "send_mail"}}, nil)
	f.advance(mcpToolsFailTTL)
	_, ok = f.c.Annotations(ctx, rt, "send_mail")
	assert.True(t, ok)
	assert.Equal(t, int32(2), f.calls.Load())
}

// 真实探测：经 mcpprobe 连上假的 Streamable HTTP 服务器（带路由注入的请求头）；出站代理的 MCPAnnotations 按路由键找到
// 同一份缓存，路由不存在时无注解。
func TestMCPAnnotationsViaResolver(t *testing.T) {
	var lists atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer up-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(b, &req)
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
		case "tools/list":
			lists.Add(1)
			result = map[string]any{"tools": []any{
				map[string]any{"name": "delete_event", "annotations": map[string]any{"destructiveHint": true, "readOnlyHint": false}},
			}}
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer up.Close()

	s := &Service{mcpTools: NewMCPToolCache(), policies: map[string]egress.Policy{
		"orb-c": {NoGit: true, MCP: map[string]egress.MCPRoute{
			"m0": {URL: up.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer up-secret"}},
		}},
	}}
	r := egressResolver{s: s, orbID: "orb-c"}
	ctx := context.Background()
	a, ok := r.MCPAnnotations(ctx, "m0", "delete_event")
	require.True(t, ok)
	assert.Equal(t, new(true), a.DestructiveHint)
	assert.Equal(t, new(false), a.ReadOnlyHint)
	_, ok = r.MCPAnnotations(ctx, "m0", "other")
	assert.False(t, ok)
	_, ok = r.MCPAnnotations(ctx, "m9", "delete_event")
	assert.False(t, ok, "路由不存在")
	tools, err := s.MCPTools().Tools(ctx, egress.MCPRoute{URL: up.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer up-secret"}})
	require.NoError(t, err)
	assert.Len(t, tools, 1)
	assert.Equal(t, int32(1), lists.Load(), "设置页按同一服务器取到同一份缓存")
}
