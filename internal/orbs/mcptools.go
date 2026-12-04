package orbs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// MCP 工具清单缓存（M42 守门人）的时限。
const (
	// mcpToolsTTL 是一次成功的 tools/list 结果的缓存时长。
	mcpToolsTTL = 10 * time.Minute
	// mcpToolsFailTTL 是失败结果的缓存时长：SSE 传输或不可达的服务器不会让每次 tools/call 都重新探测一遍。
	mcpToolsFailTTL = 30 * time.Second
	// mcpToolsProbeTimeout 是一次探测的整体时限（与发起它的请求无关，合并进来的调用方共用）。
	mcpToolsProbeTimeout = 20 * time.Second
)

// MCPToolCache 按 MCP 服务器缓存它自报的工具清单与注解（M42）：第一次用到时以 mcpprobe.ListTools 列出，成功结果缓存
// mcpToolsTTL，失败缓存 mcpToolsFailTTL；同一服务器的并发请求经 singleflight 合并成一次探测。服务器按地址、注入的
// 请求头与 OAuth 路由键识别（不按路由键 m<i>：mcp.json 改动后同一个 m<i> 可能换了服务器或凭据；OAuth 令牌会轮换，
// 不进键），出站代理的路由与设置页按名字取到的服务器指向同一份缓存。并发安全。
type MCPToolCache struct {
	// now 与 list 只有测试替换。
	now  func() time.Time
	list func(ctx context.Context, url string, headers map[string]string) ([]mcpprobe.Tool, error)
	// auth 取 OAuth 路由（M43）的当前访问令牌；nil 时 OAuth 路由按未授权处理。SetAuth 在缓存被使用之前设置。
	auth func(ctx context.Context, key string) (string, error)

	sf      singleflight.Group
	mu      sync.Mutex
	entries map[string]mcpToolsEntry
}

// SetAuth 设置 OAuth 路由的令牌来源（M43）；须在缓存被使用之前调用。
func (c *MCPToolCache) SetAuth(auth func(ctx context.Context, key string) (string, error)) {
	c.auth = auth
}

// ErrMCPNotAuthorized 表示 OAuth 路由（M43）取不到访问令牌：主人还没授权，或授权已失效。
var ErrMCPNotAuthorized = errors.New("the MCP server needs OAuth authorization, which is missing or expired")

// mcpAuthHeaders 返回请求服务器 rt 时要带的请求头：普通路由原样返回 rt.Headers；OAuth 路由现取令牌，以 Bearer 覆盖
// 配置里的 Authorization（返回新 map，不改 rt）。取不到令牌时返回 ErrMCPNotAuthorized（不带底层原因，免得漏出凭据）。
func mcpAuthHeaders(ctx context.Context, rt egress.MCPRoute, auth func(context.Context, string) (string, error)) (map[string]string, error) {
	if rt.OAuthKey == "" {
		return rt.Headers, nil
	}
	if auth == nil {
		return nil, ErrMCPNotAuthorized
	}
	tok, err := auth(ctx, rt.OAuthKey)
	if err != nil || tok == "" {
		return nil, ErrMCPNotAuthorized
	}
	h := make(map[string]string, len(rt.Headers)+1)
	for k, v := range rt.Headers {
		if !strings.EqualFold(k, "Authorization") {
			h[k] = v
		}
	}
	h["Authorization"] = "Bearer " + tok
	return h, nil
}

type mcpToolsEntry struct {
	tools   []mcpprobe.Tool
	err     error
	expires time.Time
}

// NewMCPToolCache 构造空缓存。
func NewMCPToolCache() *MCPToolCache {
	return &MCPToolCache{
		now: time.Now,
		list: func(ctx context.Context, url string, headers map[string]string) ([]mcpprobe.Tool, error) {
			return mcpprobe.ListTools(ctx, nil, url, headers)
		},
		entries: map[string]mcpToolsEntry{},
	}
}

// Tools 返回服务器 rt 的工具清单（缓存未命中或已过期时探测）。返回的切片与其中的注解指针是缓存共享的，调用方不得修改。
// 探测失败返回 mcpprobe 的错误（已脱敏，不含地址与请求头的值）；ctx 结束时返回 ctx 的错误，探测照常进行并写入缓存。
func (c *MCPToolCache) Tools(ctx context.Context, rt egress.MCPRoute) ([]mcpprobe.Tool, error) {
	key := mcpServerKey(rt)
	if e, ok := c.lookup(key); ok {
		return e.tools, e.err
	}
	ch := c.sf.DoChan(key, func() (any, error) {
		// 上一轮探测可能刚在 lookup 与 DoChan 之间写入缓存
		if e, ok := c.lookup(key); ok {
			return e, nil
		}
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mcpToolsProbeTimeout)
		defer cancel()
		var tools []mcpprobe.Tool
		headers, err := mcpAuthHeaders(pctx, rt, c.auth)
		if err == nil {
			tools, err = c.list(pctx, rt.URL, headers)
		}
		ttl := mcpToolsTTL
		if err != nil {
			tools, ttl = nil, mcpToolsFailTTL
		}
		e := mcpToolsEntry{tools: tools, err: err, expires: c.now().Add(ttl)}
		c.store(key, e)
		return e, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		e := res.Val.(mcpToolsEntry)
		return e.tools, e.err
	}
}

// Annotations 返回服务器 rt 上工具 tool 自报的完整注解；清单取不到或没有这个工具时 ok 为假（按缺注解处理）。
// 服务器没声明的 hint 为 nil。
func (c *MCPToolCache) Annotations(ctx context.Context, rt egress.MCPRoute, tool string) (*mcpprobe.Annotations, bool) {
	tools, err := c.Tools(ctx, rt)
	if err != nil {
		return nil, false
	}
	for i := range tools {
		if tools[i].Name == tool {
			a := tools[i].Annotations
			return &a, true
		}
	}
	return nil, false
}

func (c *MCPToolCache) lookup(key string) (mcpToolsEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || !c.now().Before(e.expires) {
		return mcpToolsEntry{}, false
	}
	return e, true
}

// store 写入一条结果，顺带清掉已过期的条目（配置改动后旧服务器的条目不会一直留着）。
func (c *MCPToolCache) store(key string, e mcpToolsEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	maps.DeleteFunc(c.entries, func(_ string, old mcpToolsEntry) bool { return !now.Before(old.expires) })
	c.entries[key] = e
}

// mcpServerKey 是服务器在缓存里的键：地址与注入请求头的摘要（json 按键名排序，同一配置得到同一个键；不在内存里
// 以明文做键保存凭据）。
func mcpServerKey(rt egress.MCPRoute) string {
	b, _ := json.Marshal(struct {
		URL     string            `json:"u"`
		Headers map[string]string `json:"h"`
		OAuth   string            `json:"o,omitempty"`
	}{rt.URL, rt.Headers, rt.OAuthKey})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
