// Package egress 是控制面侧的出站代理：orb 内 agent 的模型 / git / GitHub API 请求经 link 的 egress 流到达这里，
// 在此把占位令牌替换为真实密钥后转发到上游。真实密钥从不进入 orb。
//
// 安全约束（orb 内代码可任意构造请求，并能看到全部占位符）：
//   - 占位符只在固定的凭据位置（若干请求头与 query 参数 key）被替换，出现在其它任何位置一律拒绝；
//   - 每个模型路由只接受绑定到它的密钥 id：路由自己的 apiKey 密钥（hosts 为空时只能用在它自己的路由上），
//     以及 hosts 非空且与路由上游主机匹配的其它密钥；git 路由不接受任何占位符；
//   - git 路由（/git/<host>/…，或 orb 内 git 经 `http.<url>.proxy` 发来的代理形式 `http://<host>/…`）只放行 smart-HTTP 端点
//     与 Git LFS 接口（<仓库>.git/info/lfs/…，M24，见 lfs.go）；有项目仓库时只放行该仓库（读写），否则任意仓库只读；
//     路径含 `.`、`..`、空段或不是规范形式的一律 400；
//   - GitHub API 路由（/gh/api.github.com/…、/gh/uploads.github.com/…）只在策略开放时可用，注入 OAuth 用户令牌；
//     GitHub 写操作（REST 非 GET、GraphQL mutation、github.com 的 git-receive-pack）转发前交给 Resolver 预登记（可拒绝），
//     响应后回报状态码与补充键（M15 防回流与审计）；请求体原样转发，不改写；几类 CI 读请求（gh pr checks、gh run view 等，
//     ciread.go）的 200 JSON 响应体读入后交给 Resolver 的 CIReadRecorder，读后复原；
//   - 响应头与响应体中出现的真实值会被换回占位符，防止上游回显泄露（101 升级后的字节流只脱敏响应头，
//     改写升级后的协议帧会破坏其分帧）；
//   - 记忆路由（/memory/t/<threadId>/…，M16）不走占位符替换，线程归属经 Resolver.Caller 校验后交给记忆网关
//     （internal/memory/gateway.go），由网关强制 bank、标签与放行清单并注入 Hindsight key；
//   - 正向代理（M19，web.go）只给协调宿主（NoGit）：策略带 Web 时放行 CONNECT 与 http 的 absolute-form 请求，
//     在连接建立时按实际连接的 IP 只放行公网地址（AllowHosts 例外）；没有 Web 时一律 403；
//   - MCP 路由（/mcp/<key>/…，M19）转发到主人配置的 MCP 服务器：丢掉入站的 Authorization 后注入路由的请求头，
//     凭据类请求头的值从响应里抹掉；持后台研究凭据（M26）的请求只能到达开放给研究的路由，且 JSON-RPC 请求逐个
//     经工具白名单过滤（web.go 的 mcpResearchFilter）；OAuth 路由（M43）的访问令牌每次现取后以 Bearer 注入并从响应里
//     抹掉，上游回 401 时刷新重放一次，仍失败回不带 WWW-Authenticate 的 401（web.go 的 mcpOAuthRetry）；助手凭据的请求在
//     Resolver 实现 MCPGate 时经守门人（M42，mcpgate.go）：tools/call 先审后转发，tools/list 的应答按调用方的可见范围
//     （工具级 deny 与按 Bot 的访问规则）剔除工具，受限时过滤不了的应答不转交；
//   - 模型路由的上游都是主人自己配置的，配置即同意，转发之前不查任何同意记录；
//   - 正向代理的公网目标不是主人配置的服务，拨号之前经 Resolver.WebConsent 现查主人是否已同意助手联网
//     （internal/aiconsent）：没有同意回 403 `ai_consent_required`，读不到同意记录回 503 `ai_consent_unavailable`。
package egress

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/lfs"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/nettunnel"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// Route 是一条模型路由：上游前缀与允许在该路由上使用的密钥 id。
type Route struct {
	Origin string `json:"origin"`
	// SecretIDs 是路由所属 provider 自己的 apiKey 密钥：hosts 为空时不限主机（只绑定在它自己的路由上），
	// 非空时须与上游主机匹配。
	SecretIDs []string `json:"secretIds"`
	// HostBoundIDs 是 provider 子树里引用的其它密钥：只有 hosts 非空且与上游主机匹配时才可注入。
	HostBoundIDs []string `json:"hostBoundIds,omitempty"`
	// Builtin 非空时交给控制面进程内的模型网关：没有 Origin，出站代理只去掉 /llm/<键> 前缀。
	Builtin string `json:"builtin,omitempty"`
	// Err 非空表示这个 provider 的配置有误（引用的密钥不存在、地址无效等）：请求一律拒绝并说明原因（见 writeResolveError）。
	Err error `json:"-"`
}

// ProviderError 表示一个模型 provider 的配置有误；Reason 会显示给主人，不得带密钥值。
type ProviderError struct{ Reason string }

func (e *ProviderError) Error() string { return e.Reason }

// BuiltinAntigravity 是 Antigravity 订阅网关（M50）的内置路由名，也是它注入 models.yml 的 provider 键。
const BuiltinAntigravity = "antigravity"

// AntigravityRecipientHost 是 Antigravity 网关在接收方清单里的主机（aiconsent.ModelRecipient）。
const AntigravityRecipientHost = "antigravity.google"

// ProviderHost 返回托管登录在接收方清单里的主机，未支持的 provider 返回空串。
func ProviderHost(key string) string {
	switch key {
	case "stencil":
		return "cloud.stencil.so"
	case "openai-codex":
		return "chatgpt.com"
	case "anthropic":
		return "api.anthropic.com"
	}
	return ""
}

// ProviderLookup 按托管登录的 provider 键选择网关，未登录时返回 nil。
type ProviderLookup interface {
	ProviderHandler(key string) http.Handler
}

// BillingRecorder 是可选接口：Resolver 实现它时，每个转发的模型请求都告诉它实际用的是哪种凭据（internal/billing）。
type BillingRecorder interface {
	// BuiltinBilling 是内置网关 key 此刻的计费方式。
	BuiltinBilling(key string) billing.Mode
	// ModelRequest 记下 provider 的一次请求，返回的函数在响应结束时调用。
	ModelRequest(provider string, mode billing.Mode) (end func())
}

// QuotaObserver 是可选接口：Resolver 实现它时，models.yml 供应商的每个模型响应都把响应头给它看，里面可能有订阅额度。
type QuotaObserver interface {
	ModelResponse(provider string, header http.Header)
}

// ProviderHandlerFunc 将控制面的网关查询函数适配为 ProviderLookup。
type ProviderHandlerFunc func(string) http.Handler

// ProviderHandler 在未设置网关时按未登录处理。
func (f ProviderHandlerFunc) ProviderHandler(key string) http.Handler {
	if f == nil {
		return nil
	}
	return f(key)
}

// AntigravityLookup 是可选接口：Resolver 实现它时 Builtin 路由交给返回的网关；没实现或返回 nil 时回 404。
type AntigravityLookup interface {
	Antigravity() http.Handler
}

// LLMCaller 是内置模型网关看到的调用方（M50）：由出站代理按这台 orb 填写，网关不信任请求里的任何身份字段。
type LLMCaller struct {
	OrbID     string
	Untrusted bool
}

type llmCallerKey struct{}

// WithLLMCaller 把调用方放进 ctx。
func WithLLMCaller(ctx context.Context, c LLMCaller) context.Context {
	return context.WithValue(ctx, llmCallerKey{}, c)
}

// LLMCallerFrom 取出出站代理放进 ctx 的调用方；没有时 ok 为假。
func LLMCallerFrom(ctx context.Context) (LLMCaller, bool) {
	c, ok := ctx.Value(llmCallerKey{}).(LLMCaller)
	return c, ok
}

// Policy 是一台 orb 的出站策略。
type Policy struct {
	// Routes 是模型路由键 → 路由。
	Routes map[string]Route
	// GitRepos 是 git 主机 → 允许读写的仓库路径（如 "owner/repo"）。非空时只放行其中列出的仓库
	// （其它主机、同主机其它仓库一律拒绝）；为空时（无项目的 orb）任意有令牌主机上的任意仓库只读，
	// 拒绝 git-receive-pack。
	GitRepos map[string][]string
	// NoGit 为真时 /git/… 一律 403（协调宿主没有任何 git 访问）。
	NoGit bool
	// GitHub 非 nil 时放行 /gh/api.github.com/… 与 /gh/uploads.github.com/…（M14/M15），并对 github.com 的 git 不按仓库限制（M15）。
	GitHub *GitHubAccess
	// Web 非 nil 时（只用于协调宿主）正向代理放行公网访问（M19，web.go）；nil 时 CONNECT 与转发一律 403。
	Web *WebPolicy
	// MCP 是 MCP 路由键 → 路由（`/mcp/<key>/…`，M19）。
	MCP map[string]MCPRoute
	// MCPToken 是 /mcp/ 路由的主凭据（请求头 MCPTokenHeader，M19 D10）：全局助手的 agent 持有按对话签发的凭据
	// （SignMCPToken，M42），旧格式（等于它本身）在一个版本内仍接受、记为未归属；Space 协调者没有；为空时 /mcp/ 一律 403。
	// 转发前去掉该头。
	MCPToken string
	// MCPResearchToken 是后台研究（M26）的 /mcp/ 凭据（同一个请求头）：只经 agent.start 交给 MCP 运行里的私有研究员；
	// 只能访问 ResearchTools 非 nil 的路由，tools/call 只放行其中列出的工具。为空时研究凭据不存在。
	MCPResearchToken string
	// MCPOrbOpen 为真时 /mcp/ 不要求 MCPTokenHeader（M43）：只给可信的普通 orb（其 mcp.json 里的 OAuth 服务器改写成经
	// 代理访问），等同助手凭据，不受研究白名单限制。协调宿主为假。
	MCPOrbOpen bool
	// HostedGit 是 orb 可访问的 Oryn 托管仓库（M24 阶段 ③；M53 起含已挂载的托管关联项目）：主机等于其中某条 Host 的 git
	// 请求只放行这些路由的 Repo，交给 Resolver.HostedGit 在本地服务，不转发、不注入令牌。
	HostedGit []HostedGitRoute
	// Untrusted 为真时这台 orb 不可信（M38 第 3a 节：令牌线程、webhook 运行及其子线程）：主人凭据只放行 Allow 里列出的。
	// 模型路由上 provider 自己的 apiKey、/gh/（Agent 槽位）、github.com 的 git（GitHub 集成开放时）与托管仓库照常；
	// 其余 host-bound 占位符、别的 git 主机令牌、/mcp/ 与 /memory/ 不在 Allow 里时回 403 CodeUntrustedDenied。
	Untrusted bool
	// Allow 是不可信 orb 上项目显式允许的主人凭据（Untrusted 为假时不看）。
	Allow UntrustedAllow
}

// UntrustedAllow 是不可信 orb 上逐项放行的主人凭据（由 setup 按项目的 untrusted_credentials 生成）。
type UntrustedAllow struct {
	// SecretIDs 是允许在模型路由上替换的 proxy 模式密钥 id（provider 自己的 apiKey 不需要列出）。
	SecretIDs []string
	// GitHosts 是允许注入令牌的 git 主机（小写 host[:port]）。
	GitHosts []string
	// MCP 是允许的 /mcp/ 路由键。
	MCP []string
	// Memory 为真时放行 /memory/。
	Memory bool
}

// CodeUntrustedDenied 是不可信 orb 用了项目没有允许的主人凭据时的错误码（M38 第 3a 节，HTTP 403）。
const CodeUntrustedDenied = "untrusted_credential_denied"

// writeUntrustedDenied 回不可信 orb 的凭据拒绝：403 JSON，同时带 Anthropic（type / error.type）与 OpenAI（error.code）
// 认得的字段，agent 能把原因原样转述。
func writeUntrustedDenied(w http.ResponseWriter, msg string) {
	writeJSONError(w, http.StatusForbidden, CodeUntrustedDenied, msg)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	body, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": code, "code": code, "message": "oryn: " + msg},
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// GitHubAccess 是 orb 的 GitHub 访问：非 nil 时放行 `/gh/api.github.com/…`、`/gh/uploads.github.com/…`；
// GitOrigin 是 `github.com` 的 git 上游，默认 https://github.com；UploadsOrigin 是上传主机的上游，空 = https://uploads.github.com。
// 两者只有测试会指向别处。
//
// Gates 是出站代理门禁（M15 步骤 5.4，见 gate.go）里 setup 时固定的部分：项目的 github_gates。线程限制（只读评审、只发
// COMMENT、实现需授权）与其它会在线程期间变化的状态都经 GateLookup 每次写请求现查。
type GitHubAccess struct {
	APIOrigin, GitOrigin, UploadsOrigin string
	// Gates 是项目的推送 / PR 门禁；nil = 项目没有门禁（含无项目的 orb）。
	Gates *GateConfig
	// RepoGates 是 orb 挂载的关联项目（M53）各自的门禁：键是小写 owner/repo，只放已挂载的 GitHub 仓库；值为 nil 表示
	// 该项目没有门禁。不在其中的仓库沿用 Gates。
	RepoGates map[string]*GateConfig
}

// gatesFor 返回写往 repo（owner/repo）的门禁：repo 是已挂载的关联仓库时取该项目的，否则取主项目的 Gates。
func (a *GitHubAccess) gatesFor(repo string) *GateConfig {
	if g, ok := a.RepoGates[NormalizeRepo(repo)]; ok {
		return g
	}
	return a.Gates
}

// defaultUploadsOrigin 是 GitHub 上传 API（release 附件）的上游。
const defaultUploadsOrigin = "https://uploads.github.com"

// GitHub 写请求的读取上限（docs/plan-m15.md「全局约束」）：REST / GraphQL 请求体与 git-receive-pack 的命令段。
const (
	ghWriteBodyMax     = 1 << 20
	receivePackHeadMax = 64 << 10
)

// MethodPush 是 git-receive-pack 推送在 GitHubWrite.Method 与审计里的方法名。
const MethodPush = "PUSH"

// GitHubWrite 是出站代理观察到的一次 GitHub 写操作（M15）：一个非 GET 的 REST 请求、GraphQL mutation 文档里的
// 一个根字段，或一次 github.com 的 git-receive-pack。GraphQL query 不算写操作。
type GitHubWrite struct {
	Method     string // HTTP 方法（大写）；git 推送为 MethodPush
	Category   string // Cat*；只有路径级信息且路径不认识时为空
	Target     string // 防回流预登记目标（GitHubOp.Target）：REST 为规范化路径，GraphQL 为 input 里的 node id
	Op         string // REST 路径模板、mutation 字段名，或 "git-receive-pack"
	Repo       string // owner/repo：取自路径，REST 路径里没有时取自响应；都取不到为空
	BodySHA256 string // BodyHash(正文)；没有正文为空
	Refs       []RefUpdate
	// Unparsed 为真表示请求体超过上限、带压缩编码或无法解析，只有路径级信息。门禁关闭时只审计，
	// 门禁开启时出站代理拒绝（R19「失败即拒绝」，gate.go）。
	Unparsed bool
	// Gate 是门禁结论：""（未经门禁）、GatePass、GateSkipped，或拒绝原因（出站代理门禁或 GitHubWriteBegin 的返回值），随 GitHubWriteEnd 记进审计。
	Gate string
	// Rejected 为真表示出站代理的门禁拒绝了这个请求：没有调用 GitHubWriteBegin，GitHubWriteEnd 只记审计。
	Rejected bool
}

// Resolver 提供策略与密钥查询。
type Resolver interface {
	// Policy 返回该 orb 当前的出站策略；错误的含义同 SecretByID（策略要读配置与密钥才能生成）。
	Policy() (Policy, error)
	// SecretByID 按密钥 id 返回明文与允许的上游主机列表（空 = 未绑定主机）。secrets.ErrNotFound 与 secrets.ErrUnreadable
	// 明确拒绝，其余错误是暂时读不到，回可重试的 503（见 writeResolveError）。
	SecretByID(ctx context.Context, id string) (value string, hosts []string, err error)
	// GitToken 返回 git 主机的访问令牌（密钥 git/<host>/token）。repo 是请求的仓库（NormalizeRepo 形式，取不到为空），
	// 用来选该仓库所属项目的令牌（M53 关联仓库）。
	GitToken(host, repo string) (token string, ok bool)
	// GitHubToken 返回这台 orb 的 GitHub API 令牌（M15：线程身份槽位的 OAuth 令牌，账号能做什么就能做什么，不按仓库限制）；
	// 这台 orb 不由 GitHub 集成下发凭据或拿不到时 ok 为假。
	GitHubToken() (token string, ok bool)
	// GitHubTokenRejected 在出站代理注入的 GitHub 令牌被上游回 401 时调用（R2，GET 与写请求都调）：/gh/ 路由的 GitHubToken，
	// 以及 github.com git 路由的 GitToken("github.com")。令牌原样传回，由身份层按令牌找槽位；不是槽位令牌的（如 PAT）忽略。
	GitHubTokenRejected(token string)
	// GitHubWriteBegin 在转发 GitHub 写操作之前调用（预登记防回流记录），出站代理门禁放行之后才调用。返回非空表示拒绝，
	// 内容是给 agent 看的原因（代理回 `oryn: <原因>`；推送按 receive-pack 的 ng 行回）。一个请求含多个写操作时逐个调用，遇到拒绝即停。
	GitHubWriteBegin(w GitHubWrite) (gate string)
	// GitHubWriteEnd 对每个写操作恰好调用一次：status 是回给 orb 的状态码（上游不可达为 502），
	// respKeys 是 REST 写操作 JSON 响应里的补充键（RespKeys；GraphQL 与推送为空）。
	GitHubWriteEnd(w GitHubWrite, status int, respKeys []string)
	// GateLookup 是门禁现查的控制面状态（M15 步骤 5.4）。
	GateLookup
	// MemoryLookup 是记忆网关（M16 步骤 2.2）。
	MemoryLookup
	// HostedGitLookup 是托管仓库通道（M24 阶段 ③）。
	HostedGitLookup
	// ConsentLookup 是全局助手联网的同意（M19 正向代理）。
	ConsentLookup
	// MCPAuthLookup 是 MCP OAuth 路由的令牌来源（M43）。
	MCPAuthLookup
}

// ConsentLookup 判定主人是否已同意全局助手联网。
type ConsentLookup interface {
	// WebConsent 返回 nil 表示放行；否则是拒绝原因，不拨号，状态码取自 aiconsent.HTTPStatus。只在策略带 Web 时调用。
	WebConsent() error
}

// NoWebConsent 是策略从不带 Web 的 Resolver 用的 ConsentLookup。
type NoWebConsent struct{}

func (NoWebConsent) WebConsent() error { return &aiconsent.DeniedError{} }

// ErrForeignThread 表示记忆请求路径里的线程不属于发出请求的 orb（R14）。
var ErrForeignThread = errors.New("egress: 线程不属于这台 orb")

// MemoryLookup 提供 `/memory/t/<threadId>/…` 的处理器与可信调用方身份（M16）。
type MemoryLookup interface {
	// Memory 返回记忆网关；nil 表示这个 Resolver 没有记忆通道（/memory/ 一律 403）。
	Memory() http.Handler
	// Caller 按路径里的线程号解析调用方身份：线程必须属于这台 orb（runner 同理），否则返回 ErrForeignThread（代理回 403，R14）；
	// 其余错误是暂时读不到，回 503。
	Caller(threadID string) (memory.Caller, error)
}

// NoMemory 是没有记忆通道的 Resolver 用的 MemoryLookup。
type NoMemory struct{}

func (NoMemory) Memory() http.Handler { return nil }
func (NoMemory) Caller(string) (memory.Caller, error) {
	return memory.Caller{}, errors.New("egress: 没有记忆通道")
}

var placeholderRe = regexp.MustCompile(`oryn-ph-([A-Za-z0-9_]+)`)

// credentialHeaders 是允许出现占位符的请求头（规范化名）。
var credentialHeaders = map[string]bool{
	"Authorization":  true,
	"X-Api-Key":      true,
	"X-Goog-Api-Key": true,
	"Api-Key":        true,
}

// credentialQuery 是允许出现占位符的 query 参数。
const credentialQuery = "key"

// Handler 为一台 orb 的 egress 流提供代理服务。
type Handler struct {
	OrbID string
	R     Resolver
	// branches 缓存门禁查过的仓库默认分支，repoNames 缓存数值 id / node id 换出的 owner/repo（gate.go）。
	branches  branchCache
	repoNames branchCache
	// lfsTickets 是 batch 响应里改写过的同主机传输地址（lfs.go）：键 `<方法> http://<gitHost><路径>[?查询]`。
	lfsMu      sync.Mutex
	lfsTickets map[string]lfsTicket
	// now 为 nil 时用 time.Now（只有测试赋值）。
	now func() time.Time
	// transport 为 nil 时用 http.DefaultTransport（只有测试赋值：把非本机主机名的上游拨到测试服务器）。
	transport http.RoundTripper
	// tunnels 是这个代理的 CONNECT 隧道（tunnel.go）：接管后的连接不归 http.Server 管，由 Close 回收。
	tunnels *nettunnel.Set
}

// NewHandler 构造代理。
func NewHandler(orbID string, r Resolver) *Handler {
	return &Handler{OrbID: orbID, R: r, tunnels: newTunnelSet()}
}

// Close 关掉这个代理的全部 CONNECT 隧道，此后不再接受新隧道。承载它的 http.Server 关闭时一并调用：
// Server.Close 只关它仍在跟踪的连接，已被接管的隧道要靠这里回收。
func (h *Handler) Close() { h.tunnels.Close() }

type target struct {
	// provider 是模型路由所属的 provider 键（条目自带 baseUrl 的 `<provider>.m<n>` 归到 provider）。
	provider string
	// err 非空时按 writeResolveError 拒绝。
	err    error
	url    *url.URL
	auth   string   // 非空时覆盖 Authorization（git、gh）
	redact []string // 要从响应里抹掉的真实值（换成 oryn-redacted）
	// ghToken 是注入的 GitHub 令牌（/gh/ 路由与 github.com 的 git 路由）；上游回 401 时交给 Resolver.GitHubTokenRejected。
	ghToken string
	// stripEncoding 为真时去掉客户端的 Accept-Encoding，让 Transport 自己协商并解压（M15：上游 gzip 时响应脱敏与写操作识别读到的是明文）。
	stripEncoding bool
	own           []string // 路由自己的 apiKey 密钥 id
	hostBound     []string // 须 hosts 匹配的其它密钥 id
	// GitHub 写操作识别（M15）：gh 为真时是 /gh/ 路由，ghPath / ghRawPath 是上游路径（不含 /gh/<host> 与 APIOrigin 的路径前缀），
	// ghUpload 为真时是上传主机（请求体是二进制附件，不读）；receivePack 为真时是 github.com 的推送，repo 是 owner/repo。
	// ghAccess 是解析请求时的 GitHub 策略（门禁用）。
	gh                bool
	ghUpload          bool
	ghPath, ghRawPath string
	receivePack       bool
	repo              string
	ghAccess          *GitHubAccess
	// headers 非 nil 时（MCP 路由）先删掉入站的 Authorization，再逐个设置这些请求头；query 是上游地址自带的查询串，
	// 拼在入站查询串之前。
	headers map[string]string
	query   string
	// mcpKey / mcpBase 非空时是 MCP 路由：上游的重定向经 mcpRedirect 处理（同源且在路由路径下的改写回 /mcp/<key>/…，
	// 其余拦成 502），客户端不会带着 MCP 凭据头直接跳到别的服务器。
	mcpKey  string
	mcpBase *url.URL
	// mcpAllow 非 nil 时请求持的是后台研究凭据（M26）：转发前经 mcpResearchFilter 过滤，tools/call 只放行其中的工具
	// （空切片 = 一个也不放行）。
	mcpAllow []string
	// mcpCaller 是 MCP 路由通过凭据核对后的调用方（M42）：对话 id 与是否已归属，供 MCP 守门人挂钩使用；mcpRoute 是解析
	// 请求时的路由（服务器名、研究可用工具）。
	mcpCaller MCPCaller
	mcpRoute  MCPRoute
	// mcpOAuth 非空时是 OAuth 路由的凭据键（M43）：auth 已是现取的 Bearer 令牌，mcpTok 是其中的令牌；上游 401 经
	// mcpOAuthRetry 刷新重放。
	mcpOAuth, mcpTok string
	// deny 非空时是 resolve 拒绝（非 200）的原因，代替按状态码给出的通用文案。
	deny string
	// push 为真时是 git-receive-pack 端点（任意主机），gitHost 是 git 主机（小写）；上游以 200 应答推送后交给 PushRecorder（M24）。
	push    bool
	gitHost string
	// lfs 为真时是 Git LFS 端点（或门票）：拒绝回 LFS JSON 错误体；lfsBatch 为真时是 objects/batch，200 响应经 lfsRewrite 重写（M24）。
	lfs, lfsBatch bool
	// hostedProject 非空时是托管仓库请求（M24 阶段 ③）：不转发，交给 Resolver.HostedGit 在本地服务；hostedEndpoint 是
	// 相对 <repo>.git/ 的端点。
	hostedProject, hostedEndpoint string
	// builtin 非空时交给内置模型网关，builtinPath 是 /llm/<键> 之后的路径。
	builtin, builtinPath string
	// model 为真表示模型路由（/llm/）：上游的 3xx 不转给调用方（见 blockRedirect），免得调用方跟着 Location
	// 把完整请求直接发给主人没有配置过的另一台主机。
	model bool
	// untrusted 非 nil 时这台 orb 不可信（M38）：host-bound 占位符只替换其中 SecretIDs 列出的。untrustedDeny 非空时是 resolve
	// 因不可信凭据边界拒绝（403 CodeUntrustedDenied）的原因。
	untrusted     *UntrustedAllow
	untrustedDeny string
}

// 取策略或密钥失败时的错误码。
const (
	CodeSecretMissing    = "secret_missing"
	CodeSecretUnreadable = "secret_unreadable"
	CodeStoreBusy        = "control_plane_busy"
	CodeModelMissing     = "model_provider_missing"
	CodeModelInvalid     = "model_config_invalid"
)

// writeResolveError 回取策略、密钥或线程归属失败：没有配置、解不开、配置有误是确定的结论，回 403（omp 不重试，要主人去改设置）；
// 其余是暂时读不到，回 503，omp 自动重试。两种情况都没有向上游发送任何字节，正文不带密钥信息。
func (h *Handler) writeResolveError(w http.ResponseWriter, err error) {
	status, code, msg := http.StatusServiceUnavailable, CodeStoreBusy, "控制面暂时读不到配置，请稍后重试"
	var pe *ProviderError
	switch {
	case errors.As(err, &pe):
		status, code, msg = http.StatusForbidden, CodeModelInvalid, "这个模型服务的配置有误："+pe.Reason+"。请在设置里修改"
	case errors.Is(err, secrets.ErrNotFound):
		status, code, msg = http.StatusForbidden, CodeSecretMissing, "引用的密钥没有配置或已经删除，请在设置里填写"
	case errors.Is(err, secrets.ErrUnreadable):
		status, code, msg = http.StatusForbidden, CodeSecretUnreadable, "保存的密钥解不开，请在设置里重新填写"
	}
	slog.Warn("egress：取不到策略或密钥", "orb", h.OrbID, "status", status, "err", err)
	writeJSONError(w, status, code, msg)
}

// WriteModelMissing 回模型服务没有配置、已撤掉（停用）或已登出：404，omp 不重试。
func WriteModelMissing(w http.ResponseWriter) {
	writeJSONError(w, http.StatusNotFound, CodeModelMissing, "这个模型服务没有配置，或已停用、登出，请在设置里检查模型配置")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pol, err := h.R.Policy()
	if err != nil {
		h.writeResolveError(w, err)
		return
	}
	// 按请求形式分开路由：absolute-form（代理形式，r.URL.Host 非空）在普通 orb 上只走 git 路由（resolve），在协调宿主（NoGit）上
	// 是正向代理（serveForward）；记忆、模型、/gh/ 与 /mcp/ 都只认 origin-form。同一个路径不会按两种语义解析，owner 叫 memory 的
	// 仓库也能经代理形式访问。CONNECT 的 r.URL.Host 也非空，先于 absolute-form 分流。
	if r.URL.Host == "" && strings.HasPrefix(r.URL.Path, "/memory/") {
		h.serveMemory(w, r, pol)
		return
	}
	if pol.NoGit && pol.Web != nil && len(pol.Web.AllowHosts) != 0 && (r.Method == http.MethodConnect || r.URL.Host != "") {
		// Space 只能用公网，不能继承全局助手按主机名放行的内网服务。
		if user, _, ok := proxyBasicAuth(r); ok && user == "space" {
			pol.Web = &WebPolicy{}
		}
	}
	if r.Method == http.MethodConnect {
		h.serveConnect(w, r, pol.Web)
		return
	}
	if r.URL.Host != "" && pol.NoGit {
		h.serveForward(w, r, pol.Web)
		return
	}
	t, status := h.resolve(r, pol)
	// 托管搜索走模型路由，不经过正向代理；联网关闭或撤回同意后，运行中的会话也不能再发出搜索词。
	if pol.NoGit && t.builtin == "stencil" && t.builtinPath == "/v1/search" {
		if pol.Web == nil {
			http.Error(w, "web access is turned off", http.StatusForbidden)
			return
		}
		if err := h.R.WebConsent(); err != nil {
			http.Error(w, err.Error(), aiconsent.HTTPStatus(err))
			return
		}
	}
	if status != http.StatusOK {
		if t.err != nil {
			h.writeResolveError(w, t.err)
			return
		}
		if t.untrustedDeny != "" && !t.lfs {
			writeUntrustedDenied(w, t.untrustedDeny)
			return
		}
		if status == http.StatusNotFound && r.URL.Host == "" && strings.HasPrefix(r.URL.Path, "/llm/") {
			WriteModelMissing(w)
			return
		}
		msg := "oryn egress: 未知或不允许的路由"
		switch {
		case t.deny != "":
			msg = "oryn: " + t.deny
		case status == http.StatusBadRequest:
			msg = "oryn egress: 路径不是规范形式"
		case status == http.StatusBadGateway:
			msg = "oryn egress: GitHub 令牌不可用（身份未连接或签发失败）"
		}
		if t.lfs {
			lfs.WriteError(w, status, msg)
			return
		}
		http.Error(w, msg, status)
		return
	}
	if t.hostedProject != "" {
		h.serveHosted(w, r, t)
		return
	}
	if t.builtin != "" {
		h.serveBuiltin(w, r, t)
		return
	}
	if t.mcpAllow != nil && mcpResearchFilter(w, r, t.mcpAllow) {
		return
	}
	// M42：助手凭据的 MCP 请求经守门人（研究凭据已由上面的白名单过滤；M43 免凭据的普通 orb 不是助手，不经守门人）
	var mg *mcpGated
	parsed := t.mcpAllow != nil
	if t.mcpKey != "" && t.mcpAllow == nil && !t.mcpCaller.Orb {
		if g, ok := h.R.(MCPGate); ok {
			var handled bool
			if mg, handled = h.mcpGate(w, r, t, g); handled {
				return
			}
			parsed = true
			// 要读应答：让 Transport 自己协商并解压
			t.stripEncoding = true
		}
	}
	// 取支付卡凭据的 tools/call 不论调用方一律不转发（readMCPRequest 里判断）：研究过滤与守门人已经严格解析过，其余 MCP
	// 请求（免凭据的普通 orb、没有守门人挂钩时）经 mcpPaymentFilter
	if t.mcpKey != "" && !parsed && mcpPaymentFilter(w, r) {
		return
	}
	used, ok, untrustedDenied, err := h.substitute(r, t)
	if err != nil {
		h.writeResolveError(w, err)
		return
	}
	if untrustedDenied {
		writeUntrustedDenied(w, "这台 orb 不可信，项目没有允许它使用这个密钥（项目设置 → 外部触发线程可用的凭据）")
		return
	}
	if !ok {
		http.Error(w, "oryn egress: 占位符位置无效或不允许用于该路由", http.StatusForbidden)
		return
	}
	if t.model {
		mode := billing.Unknown
		for _, id := range t.own {
			if v, ok := used[id]; ok {
				mode = billing.OfKey(t.url.Hostname(), v)
			}
		}
		defer h.billed(r, t.provider, mode)()
	}
	aud, responded := h.beginGitHubWrites(w, r, t)
	if responded {
		return
	}
	var ci *CIRead
	if aud == nil {
		ci = h.ciReadRequest(r, t)
	}
	pushed := h.pushRefs(r, t, aud)
	secretsUsed := make([][2]string, 0, len(used)+len(t.redact)) // 真实值 → 占位符，用于响应脱敏
	for id, v := range used {
		secretsUsed = append(secretsUsed, [2]string{v, "oryn-ph-" + id})
	}
	for _, v := range t.redact {
		secretsUsed = append(secretsUsed, [2]string{v, "oryn-redacted"})
	}
	transport := h.transport
	var oa *mcpOAuthRetry
	if t.mcpOAuth != "" {
		base := h.transport
		if base == nil {
			base = http.DefaultTransport
		}
		oa = &mcpOAuthRetry{base: base, auth: h.R, key: t.mcpOAuth, tok: t.mcpTok}
		if !oa.buffer(w, r) {
			return
		}
		transport = oa
	}
	p := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1, // SSE 逐块立即 flush
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = t.url.Scheme
			pr.Out.URL.Host = t.url.Host
			pr.Out.URL.Path = t.url.Path
			pr.Out.URL.RawPath = t.url.RawPath
			pr.Out.Host = t.url.Host
			pr.Out.Header.Del("X-Forwarded-For")
			pr.Out.Header.Del(MCPTokenHeader)
			if t.headers != nil {
				pr.Out.Header.Del("Authorization")
				for k, v := range t.headers {
					pr.Out.Header.Set(k, v)
				}
			}
			// 在路由请求头之后设置：OAuth 路由（M43）以现取的令牌为准
			if t.auth != "" {
				pr.Out.Header.Set("Authorization", t.auth)
			}
			if t.query != "" {
				q := t.query
				if pr.Out.URL.RawQuery != "" {
					q += "&" + pr.Out.URL.RawQuery
				}
				pr.Out.URL.RawQuery = q
			}
			if t.stripEncoding {
				pr.Out.Header.Del("Accept-Encoding")
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			pairs := secretsUsed
			if oa != nil {
				for _, v := range oa.fresh {
					pairs = append(pairs, [2]string{v, "oryn-redacted"})
				}
				if resp.StatusCode == http.StatusUnauthorized {
					mcpUnauthorized(resp, h.R, t.mcpOAuth)
				}
			}
			if o, ok := h.R.(QuotaObserver); ok && t.model {
				o.ModelResponse(t.provider, resp.Header)
			}
			if t.model && resp.StatusCode/100 == 3 {
				blockRedirect(resp, t.url.Host)
			}
			if resp.StatusCode == http.StatusOK && len(pushed) > 0 {
				if pr, ok := h.R.(PushRecorder); ok {
					pr.GitPushed(GitPush{Host: t.gitHost, Repo: t.repo, Refs: pushed})
				}
			}
			aud.response(resp)
			h.ciReadResponse(resp, ci)
			if resp.StatusCode == http.StatusUnauthorized && t.ghToken != "" {
				h.R.GitHubTokenRejected(t.ghToken)
			}
			if t.mcpKey != "" {
				mcpRedirect(resp, t.mcpKey, t.mcpBase)
			}
			if mg != nil {
				mg.response(resp)
			}
			if t.lfsBatch {
				switch {
				case resp.StatusCode == http.StatusOK:
					h.lfsRewrite(resp, t)
				case resp.StatusCode/100 == 2:
					lfsBadGateway(resp, lfsRespNot200)
				}
			}
			if len(pairs) == 0 {
				return nil
			}
			for k, vs := range resp.Header {
				for i, v := range vs {
					resp.Header[k][i] = redact(v, pairs)
				}
			}
			// 101：ReverseProxy 需要原样的双向 body（io.ReadWriteCloser）来桥接升级后的连接；
			// 替换成只读的脱敏读取器会让升级失败（502）。升级后的协议有自己的分帧，不做按字节替换。
			if resp.StatusCode == http.StatusSwitchingProtocols {
				return nil
			}
			resp.Body = newRedactReader(resp.Body, pairs)
			resp.ContentLength = -1
			resp.Header.Del("Content-Length")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("egress 上游错误", "orb", h.OrbID, "host", t.url.Host, "err", err)
			aud.end(http.StatusBadGateway, nil)
			http.Error(w, "oryn egress: 上游不可达", http.StatusBadGateway)
		},
	}
	p.ServeHTTP(w, r)
}

// blockRedirect 把模型上游的重定向换成 502：Location 指向的主机不是主人配置的，调用方（omp、Hindsight 的
// SDK）若照着跟随，会绕开出站代理把完整请求直接发过去。模型 API 本身不需要重定向。
// 日志只记上游主机、状态码与 Location 的目标主机：Location 可能原样带回注入过真实凭据的查询串，不得写进日志。
func blockRedirect(resp *http.Response, host string) {
	target := ""
	if u, err := resp.Location(); err == nil {
		target = u.Host
	}
	slog.Warn("egress：拦下模型上游的重定向", "host", host, "status", resp.StatusCode, "target", target)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	body, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": "upstream_redirect", "code": "upstream_redirect", "message": "oryn egress: 模型上游返回了重定向，已拦下（不跟随到没有配置过的主机）"},
	})
	resp.StatusCode, resp.Status = http.StatusBadGateway, "502 Bad Gateway"
	resp.Header = http.Header{"Content-Type": {"application/json"}}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
}

// serveMemory 处理 `/memory/t/<threadId>/<Hindsight 路径>`（M16）：线程号只从路径取，经 Resolver.Caller 校验归属
// 并解析出项目后，把剩余路径与调用方身份交给记忆网关。不做占位符替换：网关自己注入 Hindsight key，
// 客户端的 Authorization 不会被转发。不可信 orb（M38）只在项目允许了记忆时放行。
func (h *Handler) serveMemory(w http.ResponseWriter, r *http.Request, pol Policy) {
	if pol.Untrusted && !pol.Allow.Memory {
		memory.WriteError(w, http.StatusForbidden, CodeUntrustedDenied, "oryn: 这台 orb 不可信，项目没有允许它使用主人的记忆")
		return
	}
	gw := h.R.Memory()
	if gw == nil {
		memory.WriteError(w, http.StatusForbidden, "memory_forbidden", "oryn egress: 未知或不允许的路由")
		return
	}
	segs := strings.SplitN(strings.TrimPrefix(r.URL.EscapedPath(), "/memory/"), "/", 3)
	if len(segs) < 3 || segs[0] != "t" {
		memory.WriteError(w, http.StatusForbidden, "memory_forbidden", "记忆请求路径必须是 /memory/t/<threadId>/…")
		return
	}
	tid, err := url.PathUnescape(segs[1])
	if err != nil || tid == "" || strings.ContainsAny(tid, "/\\") {
		memory.WriteError(w, http.StatusForbidden, "memory_forbidden", "记忆请求路径里的线程号无效")
		return
	}
	c, err := h.R.Caller(tid)
	if err != nil && !errors.Is(err, ErrForeignThread) {
		h.writeResolveError(w, err)
		return
	}
	if err != nil {
		slog.Info("记忆请求被拒绝", "orb", h.OrbID, "thread", tid, "err", err)
		memory.WriteError(w, http.StatusForbidden, "memory_forbidden", "线程不属于发出请求的 orb")
		return
	}
	rawRest := "/" + segs[2]
	rest, err := url.PathUnescape(rawRest)
	if err != nil {
		memory.WriteError(w, http.StatusForbidden, "memory_forbidden", "记忆请求路径无效")
		return
	}
	r2 := r.Clone(memory.WithCaller(r.Context(), c))
	r2.URL.Path, r2.URL.RawPath = rest, rawRest
	r2.Header.Del("Authorization")
	gw.ServeHTTP(w, r2)
}

// modelRouteRe 匹配 agentcfg 给自带 baseUrl 的模型条目另建的路由键后缀。
var modelRouteRe = regexp.MustCompile(`\.m\d+$`)

// billed 把一次生成请求走的凭据告诉 Resolver；读模型列表之类的 GET 不产生用量，不记。
func (h *Handler) billed(r *http.Request, provider string, mode billing.Mode) (end func()) {
	if b, ok := h.R.(BillingRecorder); ok && r.Method == http.MethodPost {
		return b.ModelRequest(provider, mode)
	}
	return func() {}
}

// serveBuiltin 在 resolve 判定同意后去掉前缀和客户端凭据，把调用方身份放进 ctx。网关负责自己的上游鉴权与脱敏。
func (h *Handler) serveBuiltin(w http.ResponseWriter, r *http.Request, t target) {
	var gw http.Handler
	if t.builtin == BuiltinAntigravity {
		if l, ok := h.R.(AntigravityLookup); ok {
			gw = l.Antigravity()
		}
	} else if l, ok := h.R.(ProviderLookup); ok {
		gw = l.ProviderHandler(t.builtin)
	}
	if gw == nil {
		WriteModelMissing(w)
		return
	}
	if b, ok := h.R.(BillingRecorder); ok {
		defer h.billed(r, t.provider, b.BuiltinBilling(t.builtin))()
	}
	c := LLMCaller{OrbID: h.OrbID, Untrusted: t.untrusted != nil}
	r2 := r.Clone(WithLLMCaller(r.Context(), c))
	r2.URL.Path, r2.URL.RawPath = t.builtinPath, ""
	r2.Header.Del("Authorization")
	r2.Header.Del("Cookie")
	r2.Header.Del("X-Api-Key")
	gw.ServeHTTP(w, r2)
}

// resolve 把 /llm/<key>/…、/git/<host>/…、/gh/api.github.com/… 或 /mcp/<key>/… 映射为上游；返回 HTTP 状态（200 = 放行）。
// 代理形式的请求（`GET http://<host>/<owner>/<repo>/… HTTP/1.1`，orb 内 git 经 `http.<url>.proxy` 发来）只走 git 路由，
// 等同于 /git/<host>/<owner>/<repo>/…：不是 http 绝对地址或路径不规范回 400，不是 git 端点（smart-HTTP、Git LFS）又没有
// 有效 LFS 门票的回 403。
func (h *Handler) resolve(r *http.Request, pol Policy) (target, int) {
	if r.URL.Host != "" {
		host, ok := proxyGitHost(r)
		if !ok || !canonicalPath(r.URL.Path) {
			return target{}, http.StatusBadRequest
		}
		return h.resolveGit(r, pol, host, r.URL.Path)
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 3)
	if len(parts) < 2 {
		return target{}, http.StatusNotFound
	}
	rest := "/"
	if len(parts) == 3 {
		rest += parts[2]
	}
	switch parts[0] {
	case "llm":
		rt, ok := pol.Routes[parts[1]]
		if !ok {
			return target{}, http.StatusNotFound
		}
		if rt.Err != nil {
			return target{err: rt.Err}, http.StatusForbidden
		}
		if rt.Builtin != "" {
			if rt.Builtin != BuiltinAntigravity && ProviderHost(rt.Builtin) == "" {
				return target{}, http.StatusNotFound
			}
			t := target{provider: rt.Builtin, builtin: rt.Builtin, builtinPath: rest, model: true}
			if pol.Untrusted {
				t.untrusted = &pol.Allow
			}
			return t, http.StatusOK
		}
		u, err := url.Parse(rt.Origin)
		if err != nil || u.Host == "" {
			return target{}, http.StatusNotFound
		}
		u.Path = rest
		t := target{provider: modelRouteRe.ReplaceAllString(parts[1], ""), url: u, own: rt.SecretIDs, hostBound: rt.HostBoundIDs, model: true}
		if pol.Untrusted {
			t.untrusted = &pol.Allow
		}
		return t, http.StatusOK
	case "git":
		return h.resolveGit(r, pol, strings.ToLower(parts[1]), rest)
	case "gh":
		// GitHub API（M14/M15）：令牌由出站代理注入，这里不做路径白名单；保留原始转义（如 contents 路径里的 %2F）。
		if pol.GitHub == nil {
			return target{}, http.StatusForbidden
		}
		origin, upload := pol.GitHub.APIOrigin, false
		switch strings.ToLower(parts[1]) {
		case "api.github.com":
		case "uploads.github.com":
			origin, upload = cmp.Or(pol.GitHub.UploadsOrigin, defaultUploadsOrigin), true
		default:
			return target{}, http.StatusNotFound
		}
		o, err := url.Parse(origin)
		if err != nil || o.Host == "" {
			return target{}, http.StatusNotFound
		}
		tok, ok := h.R.GitHubToken()
		if !ok {
			return target{}, http.StatusBadGateway
		}
		rawRest := strings.TrimPrefix(r.URL.EscapedPath(), "/gh/"+parts[1])
		up := &url.URL{
			Scheme:  o.Scheme,
			Host:    o.Host,
			Path:    o.Path + rest,
			RawPath: o.Path + rawRest,
		}
		return target{
			url: up, auth: "Bearer " + tok, ghToken: tok, redact: []string{tok}, stripEncoding: true,
			gh: true, ghUpload: upload, ghPath: rest, ghRawPath: rawRest, ghAccess: pol.GitHub,
		}, http.StatusOK
	case "mcp":
		// MCP（M19）：主人配置的地址可以是内网，按普通方式拨号；请求路径在 /mcp/<key> 之后的部分追加到上游路径之后。
		// 先核对凭据（D10）：任何方法、任何子路径（含 SSE 的 GET）都要带对，否则 403，不暴露路由是否存在。
		// 助手凭据不受限制（按对话签发的取回对话 id，M42）；后台研究凭据（M26）只能访问开放给研究的路由，请求经工具白名单
		// 过滤；MCPOrbOpen（M43）的普通 orb 不要求凭据，等同助手但不经守门人。不可信 orb（M38）只能到达项目允许的路由，
		// 在核对凭据之前判定。
		if pol.Untrusted && !slices.Contains(pol.Allow.MCP, parts[1]) {
			return target{untrustedDeny: "这台 orb 不可信，项目没有允许它使用这个 MCP 服务器"}, http.StatusForbidden
		}
		caller, ok := verifyMCPToken(pol, r.Header.Get(MCPTokenHeader))
		if !ok && pol.MCPOrbOpen {
			caller, ok = MCPCaller{Orb: true}, true
		}
		if !ok {
			return target{deny: "MCP 只对全局助手开放"}, http.StatusForbidden
		}
		research := caller.Research
		rt, ok := pol.MCP[parts[1]]
		if !ok {
			return target{}, http.StatusNotFound
		}
		var allow []string
		if research {
			if rt.ResearchTools == nil {
				return target{deny: "这个 MCP 服务器没有开放给后台研究"}, http.StatusForbidden
			}
			allow = rt.ResearchTools
		}
		u, err := url.Parse(rt.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return target{}, http.StatusNotFound
		}
		base := *u
		if len(parts) == 3 {
			u.Path = strings.TrimSuffix(u.Path, "/") + rest
			u.RawPath = ""
		}
		hdr := rt.Headers
		if hdr == nil {
			hdr = map[string]string{}
		}
		t := target{
			url: u, headers: hdr, query: u.RawQuery, mcpKey: parts[1], mcpBase: &base, mcpAllow: allow,
			mcpCaller: caller, mcpRoute: rt,
		}
		if rt.OAuthKey == "" {
			t.redact = mcpRedact(rt.Headers)
			return t, http.StatusOK
		}
		// OAuth 路由（M43）：令牌现取，取不到就不转发；路由请求头里的 Authorization 以 OAuth 为准，不再注入
		tok, ok, reason := h.R.MCPAccessToken(rt.OAuthKey)
		if !ok {
			return target{deny: cmp.Or(reason, mcpReauthMsg)}, http.StatusUnauthorized
		}
		hdr = make(map[string]string, len(rt.Headers))
		for k, v := range rt.Headers {
			if !strings.EqualFold(k, "Authorization") {
				hdr[k] = v
			}
		}
		t.headers, t.redact = hdr, mcpRedact(hdr)
		if len(tok) >= mcpRedactMin {
			t.redact = append(t.redact, tok)
		}
		t.auth, t.mcpOAuth, t.mcpTok = "Bearer "+tok, rt.OAuthKey, tok
		return t, http.StatusOK
	}
	return target{}, http.StatusNotFound
}

// denyProxyNotGit 是代理形式请求不是 git 端点、也没有有效门票时的拒绝原因。
const denyProxyNotGit = "代理形式的请求只接受 git smart-HTTP（info/refs、git-upload-pack、git-receive-pack）、" +
	"Git LFS 接口（<仓库>.git/info/lfs/…）与 LFS 批量接口给出的传输地址"

// git 仓库限制的拒绝原因（PAT 主机）。
const (
	denyGitOtherRepo = "这个 orb 只能访问项目仓库"
	denyGitReadOnly  = "没有项目的 orb 对 git 仓库只读（不能推送，也不能上传 Git LFS 对象或改动文件锁）"
)

// proxyGitHost 返回代理形式 git 请求的 git 主机键：请求行须是 `http://<host>[:<port>]/…` 绝对地址，键是小写的
// `host[:port]`，与 /git/<host>/ 路径形式里的主机段同义（带端口的 PAT 主机如 `git.corp.example:8443`）。
// orb 内 git 的 insteadOf 只把 `https://<host>/<owner>/<repo>` 换成 `http://<host>/<owner>/<repo>`，再用
// `http.http://<host>/.proxy` 把这些请求送到本机 egress——`git remote -v` 显示的仍是真实主机与 owner/repo，
// gh 据此推断仓库。其余路由（模型、gh.sock、记忆）都是 origin-form 请求，不受影响。
func proxyGitHost(r *http.Request) (string, bool) {
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		return "", false
	}
	return strings.ToLower(r.URL.Host), true
}

// resolveGit 处理 git 路由（/git/<host>/<rest> 与代理形式）：只放行 smart-HTTP 端点与 Git LFS 接口，按策略限定仓库与读写，
// 注入主机令牌；代理形式下认不出的路径再查 LFS 门票（lfs.go）。
func (h *Handler) resolveGit(r *http.Request, pol Policy, host, rest string) (target, int) {
	if pol.NoGit {
		return target{}, http.StatusForbidden
	}
	// 解码后的路径（%2e%2e 已还原为 ..）原样转发，因此在这里拒绝一切非规范形式。
	if !canonicalPath(rest) {
		return target{}, http.StatusBadRequest
	}
	hosted := slices.ContainsFunc(pol.HostedGit, func(r HostedGitRoute) bool { return r.Host == host })
	req, ok := classifyGit(r, rest, hosted)
	if !ok {
		if r.URL.Host == "" {
			return target{}, http.StatusNotFound
		}
		// 只有 classifyGit 不认的路径才查门票：门票不能遮蔽已识别的 git / LFS 端点。
		if t, st, ok := h.lfsTicketTarget(r, pol, host); ok {
			return t, st
		}
		return target{deny: denyProxyNotGit}, http.StatusForbidden
	}
	if req.reject != 0 {
		return target{deny: req.rejectMsg, lfs: true}, req.reject
	}
	// 托管仓库（M24 阶段 ③）：public_url 主机上只放行本项目的仓库，在本地服务，不查令牌、不经 github.com 规则。
	// 写操作（推送、LFS 上传与对象 PUT、锁的写操作）在只读评审线程里拒绝。
	if hosted {
		i := slices.IndexFunc(pol.HostedGit, func(r HostedGitRoute) bool { return r.Host == host && r.Repo == req.repo })
		if i < 0 {
			return target{deny: denyHostedOther, lfs: req.lfs}, http.StatusForbidden
		}
		if req.write {
			switch tg := h.threadGates(); {
			case tg.CheckOnly:
				return target{deny: denyCheckOnly, lfs: req.lfs}, http.StatusForbidden
			case tg.ReviewOnly:
				return target{deny: denyReviewOnly, lfs: req.lfs}, http.StatusForbidden
			}
		}
		return target{hostedProject: pol.HostedGit[i].ProjectID, hostedEndpoint: req.endpoint, lfs: req.lfs}, http.StatusOK
	}
	receivePack := req.endpoint == "git-receive-pack"
	if deny, st := h.gitAllowed(pol, host, req.repo, req.write, receivePack); st != 0 {
		return target{deny: deny, lfs: req.lfs}, st
	}
	// 不可信 orb（M38）：github.com 在 GitHub 集成开放时用 Agent 槽位的令牌照常；其它主机的令牌要项目显式允许
	if pol.Untrusted && !(host == "github.com" && pol.GitHub != nil) && !slices.Contains(pol.Allow.GitHosts, host) {
		const msg = "这台 orb 不可信，项目没有允许它使用这个 git 主机的令牌"
		return target{deny: CodeUntrustedDenied + ": " + msg, untrustedDeny: msg, lfs: req.lfs}, http.StatusForbidden
	}
	tok, ok := h.R.GitToken(host, req.repo)
	if !ok {
		return target{lfs: req.lfs}, http.StatusNotFound
	}
	auth := gitBasicAuth(tok)
	up := &url.URL{Scheme: "https", Host: host, Path: rest}
	if host == "github.com" && pol.GitHub != nil && pol.GitHub.GitOrigin != "" {
		o, err := url.Parse(pol.GitHub.GitOrigin)
		if err != nil || o.Host == "" {
			return target{lfs: req.lfs}, http.StatusNotFound
		}
		up.Scheme, up.Host = o.Scheme, o.Host
	}
	githubOpen := host == "github.com" && pol.GitHub != nil
	t := target{
		url: up, auth: auth, redact: []string{strings.TrimPrefix(auth, "Basic "), tok},
		receivePack: githubOpen && receivePack, repo: req.repo,
		push: receivePack, gitHost: strings.ToLower(host),
		lfs: req.lfs, lfsBatch: req.lfsBatch, stripEncoding: req.lfsBatch,
	}
	if githubOpen {
		t.ghAccess = pol.GitHub
		t.ghToken = tok
	}
	return t, http.StatusOK
}

// gitAllowed 按策略判定一次 git / LFS 访问（status 为 0 表示放行）：github.com 开放时（M15）不按仓库限制，令牌是 OAuth
// 用户令牌，账号能做什么取决于账号自身；其它主机（PAT）维持 M2 规则：有项目时只放行项目仓库，无项目时任意仓库只读。
// 只读评审线程（R21，线程限制现查）在 github.com 上拒绝推送以外的写操作：推送协商（info/refs?service=git-receive-pack）、
// LFS 上传、建锁、解锁与 locks/verify；推送本身（receivePack）由门禁回 ng。
func (h *Handler) gitAllowed(pol Policy, host, repo string, write, receivePack bool) (deny string, status int) {
	if write && h.threadGates().CheckOnly {
		return denyCheckOnly, http.StatusForbidden
	}
	githubOpen := host == "github.com" && pol.GitHub != nil
	if !githubOpen {
		if len(pol.GitRepos) > 0 {
			if !slices.ContainsFunc(pol.GitRepos[host], func(a string) bool { return NormalizeRepo(a) == repo }) {
				return denyGitOtherRepo, http.StatusForbidden
			}
		} else if write {
			return denyGitReadOnly, http.StatusForbidden
		}
	}
	if githubOpen && write && !receivePack && h.threadGates().ReviewOnly {
		return denyReviewOnly, http.StatusForbidden
	}
	return "", 0
}

// canonicalPath 报告 p（以 / 开头）不含 `.`、`..` 与空段，且与 path.Clean 的结果一致。
func canonicalPath(p string) bool {
	if p == "/" || path.Clean(p) != p {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// gitEndpoint 只认 git smart-HTTP 端点，返回规范化的仓库路径与是否为写操作（receive-pack）。
func gitEndpoint(p, service string) (repo string, write, ok bool) {
	var base string
	switch {
	case strings.HasSuffix(p, "/info/refs"):
		if service != "git-upload-pack" && service != "git-receive-pack" {
			return "", false, false
		}
		base, write = strings.TrimSuffix(p, "/info/refs"), service == "git-receive-pack"
	case strings.HasSuffix(p, "/git-upload-pack"):
		base = strings.TrimSuffix(p, "/git-upload-pack")
	case strings.HasSuffix(p, "/git-receive-pack"):
		base, write = strings.TrimSuffix(p, "/git-receive-pack"), true
	default:
		return "", false, false
	}
	repo = NormalizeRepo(base)
	if strings.Count(repo, "/") < 1 {
		return "", false, false
	}
	return repo, write, true
}

// NormalizeRepo 把 "Owner/Repo.git" 规范为 "owner/repo"。
func NormalizeRepo(r string) string {
	return strings.ToLower(strings.TrimSuffix(strings.Trim(r, "/"), ".git"))
}

// substitute 把凭据位置上的占位符替换为真实值；返回用到的 id → 值。
// 任一占位符出现在非凭据位置、不属于该路由或主机不被允许，ok 为假。不可信 orb（t.untrusted 非 nil，M38）上的 host-bound
// 占位符不在项目允许的密钥之列时原样不替换，untrustedDenied 与 ok 同时给出（调用方回 403 CodeUntrustedDenied，不转发）。
// err 是取密钥的错误（见 Resolver.SecretByID）。
func (h *Handler) substitute(r *http.Request, t target) (used map[string]string, ok, untrustedDenied bool, err error) {
	used = map[string]string{}
	valid := true
	host := t.url.Hostname()
	repl := func(s string) string {
		return placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
			id := placeholderRe.FindStringSubmatch(m)[1]
			own, bound := slices.Contains(t.own, id), slices.Contains(t.hostBound, id)
			if !own && !bound {
				valid = false
				return m
			}
			if !own && t.untrusted != nil && !slices.Contains(t.untrusted.SecretIDs, id) {
				valid, untrustedDenied = false, true
				return m
			}
			v, hosts, serr := h.R.SecretByID(r.Context(), id)
			if serr != nil {
				err = serr
				return m
			}
			// hosts 为空的密钥只能用作它自己 provider 路由的 apiKey；其它引用必须绑定了匹配的主机。
			if (len(hosts) == 0 && !own) || (len(hosts) > 0 && !hostAllowed(hosts, host)) {
				valid = false
				return m
			}
			used[id] = v
			return v
		})
	}
	if strings.Contains(r.URL.Path, "oryn-ph-") || strings.Contains(r.URL.RawPath, "oryn-ph-") {
		return nil, false, false, nil
	}
	for k, vs := range r.Header {
		if strings.Contains(k, "oryn-ph-") {
			return nil, false, false, nil
		}
		for i, v := range vs {
			if !strings.Contains(v, "oryn-ph-") {
				continue
			}
			if !credentialHeaders[http.CanonicalHeaderKey(k)] {
				return nil, false, false, nil
			}
			r.Header[k][i] = repl(v)
		}
	}
	if strings.Contains(r.URL.RawQuery, "oryn-ph-") {
		vals, perr := url.ParseQuery(r.URL.RawQuery)
		if perr != nil {
			return nil, false, false, nil
		}
		for k, vs := range vals {
			for i, v := range vs {
				if !strings.Contains(v, "oryn-ph-") && !strings.Contains(k, "oryn-ph-") {
					continue
				}
				if k != credentialQuery {
					return nil, false, false, nil
				}
				vals[k][i] = repl(v)
			}
		}
		r.URL.RawQuery = vals.Encode()
	}
	return used, valid, untrustedDenied, err
}

// HostAllowed 报告 host 是否在 hosts 之列（支持 `*.example.com` 通配）；hosts 为空时为 false。
func HostAllowed(hosts []string, host string) bool { return hostAllowed(hosts, host) }

func hostAllowed(hosts []string, host string) bool {
	h := strings.ToLower(host)
	for _, a := range hosts {
		a = strings.ToLower(a)
		if a == h || (strings.HasPrefix(a, "*.") && strings.HasSuffix(h, a[1:])) {
			return true
		}
	}
	return false
}

func redact(s string, pairs [][2]string) string {
	for _, p := range pairs {
		if p[0] != "" {
			s = strings.ReplaceAll(s, p[0], p[1])
		}
	}
	return s
}

// redactReader 流式地把真实值替换为占位符。只扣留「可能是某个真实值前缀」的尾部字节，
// 因此普通流式文本（SSE 事件以 \n\n 结尾）不会被延迟。
type redactReader struct {
	src   io.ReadCloser
	pairs []redactPair
	buf   []byte // 扣留的后缀，或随读错一起收到、尚未处理的字节
	out   []byte // 待交付；与 buf 都可能指向 chunk，交付完才能复用
	chunk []byte
	eof   bool
}

type redactPair struct {
	value, placeholder []byte
}

// RedactCredential 将响应流中回显的凭据替换为 [redacted]，包括跨两个读取块的匹配。
func RedactCredential(body io.ReadCloser, token string) io.ReadCloser {
	if token == "" {
		return body
	}
	return newRedactReader(body, [][2]string{{token, "[redacted]"}})
}

func newRedactReader(src io.ReadCloser, pairs [][2]string) *redactReader {
	ps := make([]redactPair, 0, len(pairs))
	for _, p := range pairs {
		if p[0] != "" {
			ps = append(ps, redactPair{[]byte(p[0]), []byte(p[1])})
		}
	}
	return &redactReader{src: src, pairs: ps}
}

func (r *redactReader) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		if r.eof {
			if len(r.buf) == 0 {
				return 0, io.EOF
			}
			r.out, r.buf = r.replace(r.buf), nil
			break
		}
		// 只前移扣留的后缀，给上游的读取窗口仍为完整的 32 KiB。
		const size = 32 << 10
		held := len(r.buf)
		r.chunk = slices.Grow(r.chunk[:0], held+size)
		copy(r.chunk[:held], r.buf)
		n, err := r.src.Read(r.chunk[held : held+size])
		r.buf = r.chunk[:held+n]
		if err == io.EOF {
			r.eof = true
		} else if err != nil {
			return 0, err
		}
		r.buf = r.replace(r.buf)
		cut := len(r.buf) - r.holdback()
		r.out, r.buf = r.buf[:cut], r.buf[cut:]
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}

func (r *redactReader) replace(buf []byte) []byte {
	for _, pr := range r.pairs {
		// ReplaceAll 未命中时也复制整块；普通 SSE 事件直接交付原缓冲区。
		old, repl := pr.value, pr.placeholder
		dst, rest, found := bytes.Cut(buf, old)
		if !found {
			continue
		}
		if len(repl) > len(old) {
			buf = bytes.ReplaceAll(buf, old, repl)
			continue
		}
		// 占位符不长于原值时，就地压紧，不会覆盖还没扫描的部分。
		for {
			dst = append(dst, repl...)
			before, after, found := bytes.Cut(rest, old)
			dst = append(dst, before...)
			if !found {
				break
			}
			rest = after
		}
		buf = dst
	}
	return buf
}

// holdback 返回 buf 末尾中是某个真实值真前缀的最长后缀长度。
func (r *redactReader) holdback() int {
	best := 0
	for _, pr := range r.pairs {
		s := pr.value
		// 只检查可能的起点，按后缀从长到短匹配。
		tail := r.buf[max(0, len(r.buf)-len(s)+1):]
		for len(tail) > best {
			i := bytes.IndexByte(tail[:len(tail)-best], s[0])
			if i < 0 {
				break
			}
			tail = tail[i:]
			if bytes.HasPrefix(s, tail) {
				best = len(tail)
				break
			}
			tail = tail[1:]
		}
	}
	return best
}

func (r *redactReader) Close() error { return r.src.Close() }

// ---- GitHub 写操作：识别、预登记与审计（M15 步骤 2.3） ----

// ghAudit 跟踪一个请求里已 Begin 的 GitHub 写操作，保证每个恰好 End 一次。
type ghAudit struct {
	r      Resolver
	writes []GitHubWrite
	// readResp 为真时（REST 写操作）从 2xx JSON 响应里取补充键与仓库。GraphQL 写操作只按 picks（请求 AST 绑定的新建对象
	// 位置）取补充键（GraphQLRespKeys）；picks 为空时不读响应。
	readResp bool
	picks    []GQLPick
	done     bool
}

// end 以 status 结束全部写操作；nil 或已结束时什么都不做。
func (a *ghAudit) end(status int, keys []string) {
	if a == nil || a.done {
		return
	}
	a.done = true
	for _, w := range a.writes {
		a.r.GitHubWriteEnd(w, status, keys)
	}
}

// response 在响应交回 orb 之前结束写操作：2xx JSON 响应读入（上限 ghWriteBodyMax）取补充键（REST 另取仓库），读后复原响应体。
func (a *ghAudit) response(resp *http.Response) {
	if a == nil || a.done {
		return
	}
	var keys []string
	if (a.readResp || len(a.picks) > 0) && resp.StatusCode/100 == 2 && strings.Contains(resp.Header.Get("Content-Type"), "json") {
		buf, err := io.ReadAll(io.LimitReader(resp.Body, ghWriteBodyMax+1))
		resp.Body = readCloser{io.MultiReader(bytes.NewReader(buf), resp.Body), resp.Body}
		if err == nil && len(buf) <= ghWriteBodyMax {
			if !a.readResp {
				keys = GraphQLRespKeys(buf, a.picks)
			} else {
				keys = RespKeys(buf)
				if repo := respRepo(buf); repo != "" {
					for i := range a.writes {
						if a.writes[i].Repo == "" {
							a.writes[i].Repo = repo
						}
					}
				}
			}
		}
	}
	a.end(resp.StatusCode, keys)
}

type readCloser struct {
	io.Reader
	io.Closer
}

// beginGitHubWrites 识别请求里的 GitHub 写操作，先过出站代理门禁（gate.go），再逐个调用 GitHubWriteBegin。
// 被拒绝时已写出响应并结束审计，responded 为真；不是写操作时 aud 为 nil。
//
// 门禁对请求里的全部写操作求值之后才调用 Begin：任一被拒绝则整个请求不转发，全部写操作都不 Begin（不预登记防回流），
// 以 Rejected 与拒绝原因记审计。
func (h *Handler) beginGitHubWrites(rw http.ResponseWriter, r *http.Request, t target) (aud *ghAudit, responded bool) {
	sideband := false
	var ops []GitHubOp
	switch {
	case t.receivePack && r.Method == http.MethodPost:
		var w GitHubWrite
		w, sideband = receivePackWrite(r, t.repo)
		aud = &ghAudit{r: h.R, writes: []GitHubWrite{w}}
	case t.gh && r.Method != http.MethodGet && r.Method != http.MethodHead:
		var writes []GitHubWrite
		var picks []GQLPick
		var rest bool
		writes, ops, picks, rest = ghRequestWrites(r, t)
		if len(writes) == 0 {
			return nil, false
		}
		aud = &ghAudit{r: h.R, writes: writes, readResp: rest, picks: picks}
	default:
		return nil, false
	}
	g := gateRun{h: h, gh: t.ghAccess}
	for i := range aud.writes {
		var op *GitHubOp
		if i < len(ops) {
			op = &ops[i]
		}
		verdict, denied := g.check(aud.writes[i], op)
		if !denied {
			aud.writes[i].Gate = verdict
			continue
		}
		for j := range aud.writes {
			aud.writes[j].Gate, aud.writes[j].Rejected = verdict, true
		}
		aud.end(denyGitHubWrite(rw, r, aud.writes, "oryn: "+verdict, sideband), nil)
		return nil, true
	}
	for i := range aud.writes {
		gate := h.R.GitHubWriteBegin(aud.writes[i])
		if gate == "" {
			continue
		}
		aud.writes = aud.writes[:i+1]
		aud.writes[i].Gate = gate
		aud.end(denyGitHubWrite(rw, r, aud.writes, "oryn: "+gate, sideband), nil)
		return nil, true
	}
	return aud, false
}

// 拒绝推送时排空请求体的上限：git 要发完整个包才读响应，排空了才能看到 `ng` 原因；但拒绝路径不该替被拒的推送
// 无限搬运数据。超出字节或时间就不再读，照样写出报告，连接随之关闭（客户端看到的是断开而不是原因）。
const (
	denyDrainMax     = 64 << 20
	denyDrainTimeout = 30 * time.Second
)

// denyGitHubWrite 写出拒绝响应并返回状态码：解析出命令的推送排空请求体（有字节与时间上限）后回 200 + 每个 ref 的 `ng`
// （附录 B-7：git 显示 `! [remote rejected] … (oryn: <原因>)`），其余回 403。
func denyGitHubWrite(rw http.ResponseWriter, r *http.Request, writes []GitHubWrite, msg string, sideband bool) int {
	if w := writes[0]; w.Method == MethodPush && !w.Unparsed && len(w.Refs) > 0 {
		drainBounded(rw, r.Body)
		refs := make([]string, len(w.Refs))
		for i, u := range w.Refs {
			refs[i] = u.Ref
		}
		rw.Header().Set("Content-Type", "application/x-git-receive-pack-result")
		rw.Header().Set("Cache-Control", "no-cache")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write(ReportStatusNG(refs, msg, sideband))
		return http.StatusOK
	}
	http.Error(rw, msg, http.StatusForbidden)
	return http.StatusForbidden
}

// drainBounded 读完并丢弃 body，最多 denyDrainMax 字节、denyDrainTimeout 时长；没读完时让服务端写完响应后关闭连接。
func drainBounded(rw http.ResponseWriter, body io.Reader) {
	_ = http.NewResponseController(rw).SetReadDeadline(time.Now().Add(denyDrainTimeout))
	n, err := io.Copy(io.Discard, io.LimitReader(body, denyDrainMax+1))
	if err != nil || n > denyDrainMax {
		rw.Header().Set("Connection", "close")
	}
}

// receivePackWrite 读取推送请求开头的命令段（上限 receivePackHeadMax）并还原请求体；sideband 报告客户端是否协商了 side-band-64k。
// 带压缩编码、超限或格式不认识时 Unparsed 为真。
func receivePackWrite(r *http.Request, repo string) (w GitHubWrite, sideband bool) {
	w = GitHubWrite{Method: MethodPush, Op: "git-receive-pack", Repo: repo, Unparsed: true}
	cmds, caps, ok := readPushCommands(r)
	if !ok {
		return w, false
	}
	w.Refs, w.Unparsed = cmds, false
	return w, slices.Contains(caps, "side-band-64k")
}

// readPushCommands 读取推送请求开头的命令段（上限 receivePackHeadMax）并还原请求体。带压缩编码、超限或格式不认识时 ok 为假。
func readPushCommands(r *http.Request) (cmds []RefUpdate, caps []string, ok bool) {
	if !identityEncoding(r.Header) {
		return nil, nil, false
	}
	cmds, caps, prefix, err := ParseReceivePack(r.Body, receivePackHeadMax)
	r.Body = readCloser{io.MultiReader(bytes.NewReader(prefix), r.Body), r.Body}
	if err != nil {
		return nil, nil, false
	}
	return cmds, caps, true
}

// GitPush 是上游以 200 应答的一次 git-receive-pack（M24）：Host 是小写的 git 主机，Repo 是 NormalizeRepo 形式。
// 只看 HTTP 状态，不解析 report-status：被 ng 拒绝的 ref 也在其中，由接收方按镜像里是否出现新提交判断。
type GitPush struct {
	Host, Repo string
	Refs       []RefUpdate
}

// PushRecorder 是 Resolver 的可选能力：上游以 200 应答推送后调用（不实现即不记录）。在响应转发之前同步调用。
type PushRecorder interface{ GitPushed(p GitPush) }

// pushRefs 返回要记录的推送命令：只对 git-receive-pack 的 POST；门禁已解析过的推送复用它的结果，否则在这里读命令段。
// Resolver 不实现 PushRecorder 时不读请求体。
func (h *Handler) pushRefs(r *http.Request, t target, aud *ghAudit) []RefUpdate {
	if !t.push || r.Method != http.MethodPost {
		return nil
	}
	if _, ok := h.R.(PushRecorder); !ok {
		return nil
	}
	if aud != nil {
		for _, w := range aud.writes {
			if w.Method == MethodPush {
				return w.Refs
			}
		}
		return nil
	}
	cmds, _, _ := readPushCommands(r)
	return cmds
}

// ghRequestWrites 识别 /gh/ 上的一个非 GET 请求：REST 得到一个写操作，GraphQL mutation 每个根字段一个，GraphQL query 为空。
// ops 与 writes 一一对应，是门禁用的识别结果（只有路径级信息时取路径解析的结果，路径也解析不了时为零值）。
// 请求体读入后用 bytes.Reader 复原；上传主机的二进制附件不读，只按路径识别。rest 报告是否为 REST；
// picks 是 GraphQL mutation 响应里新建对象的位置（ParseGitHubRequest 按 AST 绑定）。
func ghRequestWrites(r *http.Request, t target) (writes []GitHubWrite, ops []GitHubOp, picks []GQLPick, rest bool) {
	method := strings.ToUpper(r.Method)
	p := strings.ToLower(strings.Trim(t.ghPath, "/"))
	rest = p != "graphql" && p != "graphql.json"
	var body []byte
	parsed := true
	if !t.ghUpload {
		if !identityEncoding(r.Header) {
			parsed = false
		} else {
			buf, err := io.ReadAll(io.LimitReader(r.Body, ghWriteBodyMax+1))
			if err == nil && len(buf) <= ghWriteBodyMax {
				r.Body = readCloser{bytes.NewReader(buf), r.Body}
				body = buf
			} else {
				r.Body = readCloser{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
				parsed = false
			}
		}
	}
	if parsed {
		if req, err := ParseGitHubRequest(method, t.ghPath, t.ghRawPath, body); err == nil {
			for _, op := range req.Ops {
				writes = append(writes, GitHubWrite{
					Method: method, Category: op.Category, Target: op.Target, Op: op.Op, Repo: op.Repo, BodySHA256: BodyHash(op.Body),
				})
			}
			return writes, req.Ops, req.Picks, rest
		}
	}
	// 只有路径级信息：门禁关闭时只审计，门禁开启时由门禁拒绝（R19「失败即拒绝」）
	w := GitHubWrite{Method: method, Op: method + " " + t.ghPath, Unparsed: true}
	var op GitHubOp
	if req, err := ParseGitHubRequest(method, t.ghPath, t.ghRawPath, nil); err == nil && len(req.Ops) == 1 {
		op = req.Ops[0]
		w.Category, w.Op, w.Repo = op.Category, op.Op, op.Repo
	}
	return []GitHubWrite{w}, []GitHubOp{op}, nil, rest
}

// identityEncoding 报告请求体没有压缩编码。
func identityEncoding(h http.Header) bool {
	e := strings.TrimSpace(h.Get("Content-Encoding"))
	return e == "" || strings.EqualFold(e, "identity")
}

// respRepo 从 REST 响应顶层的 repository_url / url 里取 owner/repo（R23：路径里取不到仓库时用，如 /repositories/{id}/…）。
func respRepo(body []byte) string {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	for _, k := range []string{"repository_url", "url"} {
		s, _ := m[k].(string)
		_, after, ok := strings.Cut(s, "/repos/")
		if !ok {
			continue
		}
		if seg := strings.SplitN(after, "/", 3); len(seg) >= 2 && seg[0] != "" && seg[1] != "" {
			return strings.ToLower(seg[0] + "/" + seg[1])
		}
	}
	return ""
}
