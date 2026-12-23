// Package aiconsent 给出「会收到主人数据的第三方」的接收方 id 规则（设置页与 iOS App 的同意框按它列出），以及全局助手
// 联网的同意判定 Gate。
//
// 模型上游与记忆接口都是主人自己配置的，配置即同意：发往它们的请求不查任何同意记录，这里只用来列出接收方。iOS App 为
// App Store 审核指南 5.1.2(i) 展示的同意只记在那台设备上（web/src/api/ai-consent-queries.ts），服务端不知道也不依赖它。
// 唯一由服务端判定的是全局助手联网（WebRecipientID）：目标是公网上的任意网站，不是主人配置的服务。
//
// 接收方 id：
//   - 模型上游：`model:<provider>@<host>`（主机未知时为 `model:<provider>`），见 ModelRecipient；
//   - 记忆的嵌入 / 重排接口与助手记忆的判断模型：`memory-embed:<host>` / `memory-rerank:<host>` / `memory-decide:<host>`，
//     见 EndpointRecipient；
//   - 全局助手联网：`web:public`。
//
// 上游在本机、内网、链路本地或单标签主机名上的不算第三方（IsLocalHost），不列出；没写 baseUrl 的 ollama / lmstudio 同样。
package aiconsent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/decision"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Code 是拒绝响应里稳定的错误码。
const Code = "ai_consent_required"

// CodeUnavailable 是读不到同意记录时稳定的错误码：同样不放行，但属于临时故障，稍后重试即可，不需要重新同意。
const CodeUnavailable = "ai_consent_unavailable"

// Hint 是拒绝时给主人与 agent 看的去处。
const Hint = "请在「设置 → 隐私与数据」（Settings → Privacy & data）中同意后重试"

// WebRecipientID 是全局助手联网的接收方：搜索词与打开的网址发往公网网站。
const WebRecipientID = "web:public"

// 记忆接口接收方 id 的前缀。
const (
	PrefixMemoryEmbed  = "memory-embed:"
	PrefixMemoryRerank = "memory-rerank:"
	PrefixMemoryDecide = "memory-decide:"
)

// LocalProviders 是没写 baseUrl 时默认连本机的 provider，不是第三方。
var LocalProviders = map[string]bool{"ollama": true, "lmstudio": true}

// URLHost 返回地址的小写主机名；解析不了时为空。
func URLHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// cgnat 是 CGNAT 共享地址（100.64.0.0/10，Tailscale 等）。
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// IsLocalHost 判断主机是否在主人自己的机器或内网：localhost、*.localhost / *.local / *.internal、单标签主机名
// （容器网络里的服务名），以及回环、私有、链路本地、未指定与 CGNAT 地址。空主机返回 false。
func IsLocalHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || cgnat.Contains(ip)
	}
	if net.ParseIP(host) != nil {
		return false
	}
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	for _, suf := range []string{".localhost", ".local", ".internal"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// ModelRecipient 返回 provider 经主机 host（小写，可为空）上游时的接收方 id；thirdParty 为假表示上游不是第三方
// （本机 / 内网，或没有主机的本机 provider）。
func ModelRecipient(provider, host string) (id string, thirdParty bool) {
	host = strings.ToLower(host)
	if (host == "" && LocalProviders[provider]) || IsLocalHost(host) {
		return "", false
	}
	id = "model:" + provider
	if host != "" {
		id += "@" + host
	}
	return id, true
}

// EndpointRecipient 返回记忆接口（嵌入、重排、判断模型）的接收方 id：prefix 是 Prefix* 之一，baseURL 是接口地址，
// model 是配置的模型名。地址解析不出主机时 thirdParty 为假且 id 为空（请求本身发不出去）。
func EndpointRecipient(prefix, baseURL, model string) (id string, thirdParty bool) {
	host := URLHost(baseURL)
	if host == "" {
		return "", false
	}
	if IsLocalHost(host) {
		// 随项目构建的重排适配器（cmd/decision-rerank）只监听回环，却把请求按模型名转给判断模型的官方上游，没有别的上游：
		// 接口地址在本机、模型是判断模型时，真正的接收方是那个上游
		p := decision.Of(model)
		if p == nil {
			return "", false
		}
		host = p.Host
	}
	return prefix + host, true
}

// Checker 判断主人是否已同意全局助手联网；nil 错误表示放行，否则是拒绝原因：没有同意为 *DeniedError，
// 读不到同意记录为 *UnavailableError。
type Checker func(ctx context.Context) error

// Check 判定一次；c 为 nil 时一律拒绝（没有接上同意来源的出站卡点不放行）。
func (c Checker) Check(ctx context.Context) error {
	if c == nil {
		return &DeniedError{}
	}
	return c(ctx)
}

// DeniedError 是主人尚未同意全局助手联网时的拒绝。
type DeniedError struct{}

func (e *DeniedError) Error() string {
	return Code + "：主人尚未同意助手联网（" + WebRecipientID + "），请求没有发出。" + Hint
}

// UnavailableError 是读不到同意记录、因此无法确认能否联网时的拒绝。
type UnavailableError struct {
	Err error
}

func (e *UnavailableError) Error() string {
	return CodeUnavailable + "：暂时读不到同意记录，无法确认助手能否联网（" + WebRecipientID + "），请求没有发出。请稍后重试，不需要重新同意"
}

func (e *UnavailableError) Unwrap() error { return e.Err }

// HTTPStatus 返回 Check 的错误对应的 HTTP 状态：读不到同意记录是 503，其余是 403。
func HTTPStatus(err error) int {
	var u *UnavailableError
	if errors.As(err, &u) {
		return http.StatusServiceUnavailable
	}
	return http.StatusForbidden
}

// Store 是 Gate 读同意记录的来源（*store.Store 实现）。只要只读入口：每个联网请求都要判定，走唯一的写连接会排在
// 写事务后面，写库一停顿就读超时。
type Store interface {
	Reader() *db.Queries
}

// readTimeout 是一次读同意记录的上限（调用方的 context 没有期限时也不会被卡住）。
const readTimeout = 5 * time.Second

// Gate 按主人当前的同意记录判定全局助手联网：每次现读 owner 行（单行主键查询），设置页的同意与撤回对下一个请求立即生效，
// 不需要缓存失效。没有同意记录、记录无法解析时返回 *DeniedError，读库失败返回 *UnavailableError，都不放行。
// 连续拒绝只记一条日志，放行后重新计。
type Gate struct {
	st     Store
	logged atomic.Bool
}

// NewGate 构造 Gate。
func NewGate(st Store) *Gate { return &Gate{st: st} }

// Check 是一次判定，签名同 Checker。
func (g *Gate) Check(ctx context.Context) error {
	ok, err := g.consented(ctx)
	if ok {
		g.logged.Store(false)
		return nil
	}
	first := !g.logged.Swap(true)
	if err != nil {
		if first {
			slog.Warn("助手联网同意：读同意记录失败，暂不放行", "err", err)
		}
		return &UnavailableError{Err: err}
	}
	if first {
		slog.Warn("助手联网同意：主人尚未同意，拒绝联网（连续拒绝只记一次）")
	}
	return &DeniedError{}
}

// consented 现读同意记录；err 只表示读库失败。
func (g *Gate) consented(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	defer cancel()
	row, err := g.st.Reader().GetOwnerAiConsent(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.AiConsentAt == nil {
		return false, nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(row.AiConsentRecipients), &ids); err != nil {
		// 重试没有用，重新同意会整体改写记录：按没有同意处理（设置页同样如此）
		slog.Warn("助手联网同意：同意记录无法解析，按未同意处理", "err", err)
		return false, nil
	}
	return slices.Contains(ids, WebRecipientID), nil
}
