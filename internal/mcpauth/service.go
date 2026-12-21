// Package mcpauth 是控制面统一的 MCP OAuth（M43）：按规范化的服务器 URL 发现授权服务器、注册客户端、完成授权码 + PKCE
// 流程，并保管、刷新与吊销令牌。令牌与主人登记的 client secret 以 secrets.Box 加密存在 mcp_oauth_credentials，
// 只在控制面使用（出站代理按路由键现取 access token 注入），从不进 orb。
package mcpauth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// CallbackPath 是授权回调的公开路径（拼在 public_url 之后）。
const CallbackPath = "/api/v1/public/mcp/oauth/callback"

// 手动回调（loopback）：授权服务器把主人的浏览器带到 http://127.0.0.1:<LoopbackPort><LoopbackPathPrefix><路由键>，
// 那里通常没有服务，主人把地址栏的链接粘贴回 Oryn。端口固定，便于要求回调完全一致的授权服务器预先登记；
// 路径按路由键区分，不同服务器（授权服务器）不共用回调地址。
const (
	LoopbackPort       = 47823
	LoopbackPathPrefix = "/oryn/mcp/oauth/callback/"
)

// 回调方式（凭据的 callback_mode，主人的选择）。
const (
	ModeAuto   = "auto"   // 有公网回调用公网；没有 public_url、或动态注册拒绝公网回调时退到 loopback
	ModeManual = "manual" // 一律 loopback，主人粘贴回调链接
)

// LoopbackCallbackURL 是路由键 key 的手动回调地址。
func LoopbackCallbackURL(key string) string {
	return "http://127.0.0.1:" + strconv.Itoa(LoopbackPort) + LoopbackPathPrefix + key
}

const (
	stateTTL           = 10 * time.Minute  // 授权 state 有效期，一次性消费
	refreshSkew        = 120 * time.Second // access token 距过期不足此值时先刷新（R5）
	refreshTimeout     = 20 * time.Second  // 脱离调用方取消的刷新超时，确保已轮换的 refresh token 完整落盘
	stateSweepInterval = time.Hour         // 清理过期 state 的周期
)

// Config 是 Service 的依赖。
type Config struct {
	Store *store.Store
	Box   *secrets.Box
	// PublicURL 是实例对外地址：公网回调 = strings.TrimRight(PublicURL, "/") + CallbackPath；空时一律用 loopback 回调。
	PublicURL string
	// HTTP 是发现、注册、换令牌、刷新与吊销用的客户端；nil 时用默认客户端（20s 超时、不跟随跨主机重定向、R9 拨号守卫）。
	HTTP *http.Client
	// Now 是时钟；nil 时为 time.Now。
	Now func() time.Time
}

// ServerSpec 描述一次授权的目标服务器。URL 是规范 URL；ClientID 是 mcp.json 里 oauth.clientId 的字面值（可空）；
// Scope 是 mcp.json 里的 oauth.scope（可空）。结构里没有 secret：client secret 只能经 SetOwnerClient 登记。
type ServerSpec struct{ URL, ClientID, Scope string }

// Error 是带 HTTP 状态与错误码的业务错误（REST 层原样映射）。
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

func errf(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// Credential 是一份凭据的对外视图：不含任何令牌或 secret 的值。
type Credential struct {
	Key, ServerURL, Status   string // Status: "unauthorized" | "ok" | "reauth"（库里 pending → unauthorized）
	Scope, Issuer, LastError string
	ExpiresAt, ConnectedAt   *int64
	ClientSource, ClientID   string // ClientSource: "" | "owner" | "config" | "dcr"
	HasSecret                bool
	CallbackMode             string // ModeAuto | ModeManual（主人的选择）
}

// Service 是 MCP OAuth 的控制面服务。
type Service struct {
	cfg  Config
	st   *store.Store
	http *http.Client
	now  func() time.Time

	mu    sync.Mutex
	hooks []func(key string)
	// calls 是按凭据 id 的在途刷新（单飞）；lastConnectedAt 保证同进程内授权代际严格递增；
	// rotated 记录每份凭据当前代际里已被刷新换掉的旧 access token（哈希），供 TokenRejected 判定同代际；
	// scopes 是按 state 哈希暂存的请求 scope（AS 省略 scope 时表示与请求一致）。
	calls           map[string]*refreshCall
	lastConnectedAt map[string]int64
	rotated         map[string]*rotation
	scopes          map[string]pendingScope
}

type pendingScope struct {
	scope     string
	expiresAt int64
}

// New 构造服务。
func New(cfg Config) *Service {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		cfg: cfg, st: cfg.Store, http: httpClient(cfg.HTTP), now: now,
		calls: map[string]*refreshCall{}, lastConnectedAt: map[string]int64{},
		rotated: map[string]*rotation{}, scopes: map[string]pendingScope{},
	}
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

// PublicCallbackURL 是公网授权回调地址；未配置 public_url 时为空。
func (s *Service) PublicCallbackURL() string {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.PublicURL), "/")
	if base == "" {
		return ""
	}
	return base + CallbackPath
}

// OnAuthorized 登记授权成功后的回调（FinishAuthorize 成功后按登记顺序逐个调用，不持锁）。
func (s *Service) OnAuthorized(fn func(key string)) {
	s.mu.Lock()
	s.hooks = append(s.hooks, fn)
	s.mu.Unlock()
}

func (s *Service) authorized(key string) {
	s.mu.Lock()
	hooks := slices.Clone(s.hooks)
	s.mu.Unlock()
	for _, fn := range hooks {
		fn(key)
	}
}

// Run 每小时清理过期的授权 state，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	sweep := func() {
		if err := s.st.Q.DeleteExpiredMcpOAuthStates(ctx, s.nowMs()); err != nil && ctx.Err() == nil {
			slog.Warn("mcpauth: 清理过期的授权 state 失败", "err", err)
		}
		now := s.nowMs()
		s.mu.Lock()
		for h, p := range s.scopes {
			if p.expiresAt < now {
				delete(s.scopes, h)
			}
		}
		s.mu.Unlock()
	}
	sweep()
	t := time.NewTicker(stateSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

// Get 按路由键返回凭据视图；不存在时 ok 为假。
func (s *Service) Get(ctx context.Context, key string) (Credential, bool, error) {
	row, err := s.st.Q.GetMcpOAuthCredentialByKey(ctx, key)
	if isNoRows(err) {
		return Credential{}, false, nil
	}
	if err != nil {
		return Credential{}, false, err
	}
	return credentialOf(row), true, nil
}

// List 返回全部凭据视图（按服务器 URL 排序）。
func (s *Service) List(ctx context.Context) ([]Credential, error) {
	rows, err := s.st.Q.ListMcpOAuthCredentials(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Credential, 0, len(rows))
	for _, r := range rows {
		out = append(out, credentialOf(r))
	}
	return out, nil
}

func credentialOf(r db.McpOauthCredential) Credential {
	status := r.Status
	if status == "pending" {
		status = "unauthorized"
	}
	return Credential{
		Key: r.RouteKey, ServerURL: r.ServerUrl, Status: status,
		Scope: r.Scope, Issuer: deref(r.Issuer), LastError: deref(r.LastError),
		ExpiresAt: copyInt(r.ExpiresAt), ConnectedAt: copyInt(r.ConnectedAt),
		ClientSource: deref(r.ClientSource), ClientID: deref(r.ClientID), HasSecret: len(r.ClientSecretEnc) > 0,
		CallbackMode: r.CallbackMode,
	}
}

// canonical 把调用方给的服务器地址规范化；不合法时回 400 invalid_request。
func canonical(raw string) (string, error) {
	u, err := agentcfg.MCPCanonical(raw)
	if err != nil {
		return "", errf(http.StatusBadRequest, "invalid_request", err.Error())
	}
	return u, nil
}

// ensureCredential 按规范 URL 懒建凭据行（已存在则原样返回）。
func (s *Service) ensureCredential(ctx context.Context, serverURL string) (db.McpOauthCredential, error) {
	if err := s.st.Q.InsertMcpOAuthCredential(ctx, db.InsertMcpOAuthCredentialParams{
		ID: ids.New("mcc"), ServerUrl: serverURL, RouteKey: agentcfg.MCPRouteKey(serverURL), Now: s.nowMs(),
	}); err != nil {
		return db.McpOauthCredential{}, err
	}
	return s.st.Q.GetMcpOAuthCredentialByURL(ctx, serverURL)
}

// 加密附加数据：密文绑定凭据 id 与用途，不能在记录间或用途间挪用。
func aadAccess(id string) string       { return "mcp-oauth/" + id + "/access" }
func aadRefresh(id string) string      { return "mcp-oauth/" + id + "/refresh" }
func aadClientSecret(id string) string { return "mcp-oauth/" + id + "/client_secret" }
func aadVerifier(stateHash string) string {
	return "mcp-oauth/state/" + stateHash + "/verifier"
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func strPtr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func copyInt(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
