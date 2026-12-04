package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store"
)

// Scope 是访问令牌的作用域位掩码（M38）。用位掩码而不是切片，Principal 才能保持可比较。
type Scope uint8

// 访问令牌的作用域。
const (
	// ScopeThreadsWrite：新建线程、追加消息。
	ScopeThreadsWrite Scope = 1 << iota
	// ScopeThreadsMetaRead：读线程状态、标题等元数据。
	ScopeThreadsMetaRead
	// ScopeThreadsContentsRead：读线程消息内容。
	ScopeThreadsContentsRead

	scopeAll = ScopeThreadsWrite | ScopeThreadsMetaRead | ScopeThreadsContentsRead
)

// scopeNames 是作用域与 API 字符串的对应，按字符串排序（Strings 与落库都用这个顺序）。
var scopeNames = []struct {
	s    Scope
	name string
}{
	{ScopeThreadsContentsRead, "threads.contents:read"},
	{ScopeThreadsMetaRead, "threads.meta:read"},
	{ScopeThreadsWrite, "threads:write"},
}

// ParseScopes 把 API 的作用域字符串转成位掩码（重复的忽略）；有未知取值时报错。空列表返回 0，是否至少要一个由调用方判断。
func ParseScopes(names []string) (Scope, error) {
	var out Scope
next:
	for _, n := range names {
		for _, e := range scopeNames {
			if e.name == n {
				out |= e.s
				continue next
			}
		}
		return 0, fmt.Errorf("未知的作用域 %q", n)
	}
	return out, nil
}

// Strings 返回按字符串排序的作用域列表；与 ParseScopes 一起是位掩码与 API 之间的唯一转换。
func (s Scope) Strings() []string {
	out := []string{}
	for _, e := range scopeNames {
		if s&e.s != 0 {
			out = append(out, e.name)
		}
	}
	return out
}

// Has 报告 s 是否包含 need 的全部位。
func (s Scope) Has(need Scope) bool { return s&need == need }

// TokenRouteSpec 是令牌主体可以访问的一个操作：Method 与 Pattern 精确匹配，Pattern 里的 `{id}` 段只匹配线程 id。
type TokenRouteSpec struct {
	Op      string
	Method  string
	Pattern string
	Need    Scope
}

// tokenRoutes 是令牌闸门的白名单（默认拒绝）：只有对外线程 API 的四个操作。改路径必须同时改这里，否则接口对令牌失败关闭。
var tokenRoutes = []TokenRouteSpec{
	{Op: "externalCreateThread", Method: http.MethodPost, Pattern: "/api/v1/external/threads", Need: ScopeThreadsWrite},
	{Op: "externalGetThread", Method: http.MethodGet, Pattern: "/api/v1/external/threads/{id}", Need: ScopeThreadsMetaRead},
	{Op: "listExternalThreadMessages", Method: http.MethodGet, Pattern: "/api/v1/external/threads/{id}/messages", Need: ScopeThreadsContentsRead},
	{Op: "postExternalThreadMessage", Method: http.MethodPost, Pattern: "/api/v1/external/threads/{id}/messages", Need: ScopeThreadsWrite},
}

// TokenRoutes 返回白名单的副本，供 API 层测试核对它与规格、路由表一致。
func TokenRoutes() []TokenRouteSpec { return slices.Clone(tokenRoutes) }

// tokenThreadIDRe 是白名单里 `{id}` 段唯一接受的形态（ids.Thread：T- 加 UUID）。
var tokenThreadIDRe = regexp.MustCompile(`^T-[0-9a-f-]{36}$`)

// TokenRoute 判定令牌主体的请求是否落在白名单里，命中时返回所需作用域。逐段比较路径模板；
// 含编码字符（RawPath 非空）的路径一律不匹配，不依赖 chi 的路由结果。
func TokenRoute(method string, u *url.URL) (need Scope, ok bool) {
	if u.RawPath != "" {
		return 0, false
	}
	segs := strings.Split(u.Path, "/")
	for _, rt := range tokenRoutes {
		if rt.Method != method {
			continue
		}
		pat := strings.Split(rt.Pattern, "/")
		if len(pat) != len(segs) {
			continue
		}
		match := true
		for i, p := range pat {
			if p == "{id}" {
				match = tokenThreadIDRe.MatchString(segs[i])
			} else {
				match = p == segs[i]
			}
			if !match {
				break
			}
		}
		if match {
			return rt.Need, true
		}
	}
	return 0, false
}

var (
	errTokenForbidden    = newErr(http.StatusForbidden, "token_forbidden", "访问令牌只能调用对外线程接口")
	errInsufficientScope = newErr(http.StatusForbidden, "insufficient_scope", "访问令牌缺少这个接口需要的作用域")
)

// tokenGate 是 Middleware 对令牌主体的默认拒绝：白名单外回 403 token_forbidden，作用域不够回 403 insufficient_scope，
// 两者都经 last_denied_at 节流后写一条 denied 审计。
func tokenGate(ctx context.Context, st *store.Store, p Principal, r *http.Request) error {
	err := errTokenForbidden
	if need, ok := TokenRoute(r.Method, r.URL); ok {
		if p.Scopes.Has(need) {
			return nil
		}
		err = errInsufficientScope
	}
	auditAccessToken(ctx, st, AccessTokenAuditEntry{
		TokenID: p.ID, Action: AuditDenied, IP: ClientIP(r), Status: err.Status, Code: err.Code,
		Detail: truncateBytes(r.Method+" "+r.URL.EscapedPath(), 200),
	})
	return err
}

// truncateBytes 截到至多 n 字节，不切断 UTF-8 字符。
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
