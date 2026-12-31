package orbs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

// EgressSecrets 是 egress 代理需要的密钥查询（*secrets.Vault 实现）。
type EgressSecrets interface {
	SecretByID(ctx context.Context, id string) (value string, hosts []string, err error)
	GitToken(host string) (string, bool)
	// ProjectGitToken 返回项目的 git/<host>/token（M24 阶段 ④）：不存在为 found=false；读库或解密失败返回 err（调用方拒绝）。
	ProjectGitToken(projectID, host string) (tok string, found bool, err error)
}

// egressServer 是一台 orb 的出站代理服务。
type egressServer struct {
	l   *link.StreamListener
	srv *http.Server
	h   *egress.Handler
	// streams 是这台 orb 在用的 egress 流（含已接管为 CONNECT 隧道的）。
	streams egressBudget
	// rejected / rejectLogAt 用于把拒绝日志合并成每 egressRejectLogEvery 一条。
	rejected    atomic.Int64
	rejectLogAt atomic.Int64
}

// egress 流的准入额度。每条流在 orynd 里占一个 HTTP 连接与若干 goroutine，慢请求体、长响应或不结束的转发都会一直占着；
// link 的 AcceptBacklog 只限制待接收的队列，接收之后没有上限，一台 orb 的出站并发就能耗尽 orynd 的连接与内存。
// 所以接收流时先非阻塞地占每 orb 与全局两份额度，占不到立即回 503；额度一直持有到连接真正关闭（含 CONNECT 隧道结束），
// 不按时长回收：正常的 SSE、长轮询只要连接还在就照常工作。
var (
	egressStreamsPerOrb int64 = 256
	egressStreamsGlobal       = &egressBudget{max: 4096}
)

const egressRejectLogEvery = 10 * time.Second

// egressBudget 是非阻塞的计数额度；max 为零时取 egressStreamsPerOrb。
type egressBudget struct {
	n   atomic.Int64
	max int64
}

func (b *egressBudget) take() bool {
	max := b.max
	if max == 0 {
		max = egressStreamsPerOrb
	}
	if b.n.Add(1) > max {
		b.n.Add(-1)
		return false
	}
	return true
}

func (b *egressBudget) give() { b.n.Add(-1) }

// admittedConn 是占着额度的 egress 流：第一次 Close 时归还额度（http.Server 结束连接、隧道关闭或监听已关都会走到这里）。
// drain 是它所在 link 的流记录（link 退役时据此等它跑完；测试直接交流时为 nil）。
type admittedConn struct {
	net.Conn
	once    sync.Once
	release func()
	drain   *linkDrain
}

func (c *admittedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// egressBusyReply 是额度已满时直接写回的应答：不读请求，客户端（模型 SDK、git、curl）看到 503 后自行退避重试。
const egressBusyReply = "HTTP/1.1 503 Service Unavailable\r\nRetry-After: 1\r\nContent-Type: text/plain; charset=utf-8\r\n" +
	"Connection: close\r\nContent-Length: 41\r\n\r\noryn egress: too many concurrent requests"

// rejectEgress 写回 503 并关闭流（写有 1 秒期限，不让拒绝路径卡住 link 的接收循环）。
func (es *egressServer) rejectEgress(orbID string, st net.Conn) {
	_ = st.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = io.WriteString(st, egressBusyReply)
	_ = st.Close()
	n := es.rejected.Add(1)
	now := time.Now().UnixNano()
	last := es.rejectLogAt.Load()
	if now-last >= int64(egressRejectLogEvery) && es.rejectLogAt.CompareAndSwap(last, now) {
		slog.Warn("egress 流额度已满，拒绝", "orb", orbID, "rejected", n,
			"orb_streams", es.streams.n.Load(), "global_streams", egressStreamsGlobal.n.Load())
	}
}

// egressResolver 组合该 orb 的路由缓存与密钥库。
type egressResolver struct {
	s     *Service
	orbID string
}

func (r egressResolver) Policy() (egress.Policy, error) { return r.s.policyFor(r.orbID) }

func (r egressResolver) SecretByID(ctx context.Context, id string) (string, []string, error) {
	if r.s.secrets == nil {
		return "", nil, secrets.ErrNotFound
	}
	return r.s.secrets.SecretByID(ctx, id)
}

// MCPAuth 是控制面的 MCP OAuth 令牌（M43，*mcpauth.Service 实现）。
type MCPAuth interface {
	AccessToken(ctx context.Context, key string) (string, error)
	TokenRejected(ctx context.Context, key, tok string) (newTok string, ok bool)
}

// SetMCPAuth 设置 MCP OAuth（M43）；须在服务对外可用之前调用。未设置时 OAuth 路由一律回 401。同时作为 MCP 工具缓存
// （M42 守门人的注解与设置页的工具表）探测 OAuth 服务器时的令牌来源。
func (s *Service) SetMCPAuth(a MCPAuth) {
	s.mcpAuth = a
	if a != nil {
		s.mcpTools.SetAuth(a.AccessToken)
	}
}

// MCPAccessToken 实现 egress.MCPAuthLookup：取 OAuth 路由的当前令牌（快过期时由 mcpauth 先刷新）。拿不到时 reason 是
// 给 agent 看的说明，带设置页地址，不含任何凭据。
func (r egressResolver) MCPAccessToken(key string) (string, bool, string) {
	settings := "Settings → MCP servers"
	if r.s.cfg.PublicURL != "" {
		settings = strings.TrimRight(r.s.cfg.PublicURL, "/") + "/settings/mcp"
	}
	if r.s.mcpAuth == nil {
		return "", false, "MCP OAuth is not configured on this Oryn server"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok, err := r.s.mcpAuth.AccessToken(ctx, key)
	if err != nil {
		slog.Info("MCP OAuth 令牌不可用", "orb", r.orbID, "key", key, "err", err)
		return "", false, "this MCP server needs to be authorized in Oryn: " + settings
	}
	return tok, true, ""
}

// MCPTokenRejected 实现 egress.MCPAuthLookup：上游对注入的令牌回 401 时强制刷新一次。
func (r egressResolver) MCPTokenRejected(key, tok string) (string, bool) {
	if r.s.mcpAuth == nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return r.s.mcpAuth.TokenRejected(ctx, key, tok)
}

// MCPRouteUsers 返回出站策略里引用了 OAuth 路由 key 的 orb 及其 mcp.json 服务器名（M43：授权完成后让这些 orb 里的
// agent 重连）。按 OAuthKey 收集：普通 orb 以 key 为路由键、几个名字合并在一条路由的 Names 里；协调宿主每个名字一条
// m<i> 路由（M42）。只看已缓存的策略：运行中的 orb 在 setup / resume / 热下发时都写过缓存。
func (s *Service) MCPRouteUsers(key string) map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]string{}
	for orbID, pol := range s.policies {
		for _, rt := range pol.MCP {
			if rt.OAuthKey != key || key == "" {
				continue
			}
			for _, n := range rt.Names {
				if !slices.Contains(out[orbID], n) {
					out[orbID] = append(out[orbID], n)
				}
			}
		}
		slices.Sort(out[orbID])
	}
	return out
}

// GitToken 返回 git 主机的令牌：github.com 且这台 orb 由 GitHub 集成下发凭据时用身份槽位的 OAuth 令牌（拿不到即失败，
// 不回落到 PAT）；否则先用请求仓库所属项目（tokenProject）的 git/<host>/token，项目没有该条目才用全局的（M24 阶段 ④、
// M53）。读 orb 行、挂载或项目令牌失败时拒绝，不回落到可能更宽的全局令牌。
func (r egressResolver) GitToken(host, repo string) (string, bool) {
	if strings.EqualFold(host, "github.com") && r.s.github != nil {
		tok, st := r.githubToken()
		switch st {
		case GitHubTokenOK:
			return tok, true
		case GitHubTokenUnavailable:
			return "", false
		}
	}
	if r.s.secrets == nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pid, err := r.s.orbProjectID(ctx, r.orbID)
	if err != nil {
		slog.Warn("读取 orb 项目失败，拒绝 git 令牌", "orb", r.orbID, "host", host, "err", err)
		return "", false
	}
	if pid != "" {
		if pid, err = r.s.tokenProject(ctx, r.orbID, pid, host, repo); err != nil {
			slog.Warn("读取 orb 挂载的关联仓库失败，拒绝 git 令牌", "orb", r.orbID, "host", host, "err", err)
			return "", false
		}
		tok, found, err := r.s.secrets.ProjectGitToken(pid, host)
		if err != nil {
			slog.Warn("读取项目 git 令牌失败，拒绝", "orb", r.orbID, "project", pid, "host", host, "err", err)
			return "", false
		}
		if found {
			return tok, true
		}
	}
	return r.s.secrets.GitToken(host)
}

// orbProjectID 返回 orb 所属项目 id；orb 不存在或不属于项目时为空串；读库失败返回错误。
func (s *Service) orbProjectID(ctx context.Context, orbID string) (string, error) {
	orb, err := s.st.Reader().GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("读取 orb %s：%w", orbID, err)
	}
	if orb.ProjectID == nil {
		return "", nil
	}
	return *orb.ProjectID, nil
}

// tokenProject 按请求的仓库选 git 令牌所属的项目（M53）：与主项目 pid 的仓库相同 → 主项目；与这台 orb 挂载的某个关联
// 项目的仓库相同 → 该项目；否则（含 repo 为空）主项目。只有挂载的仓库命中时才读主项目行。
func (s *Service) tokenProject(ctx context.Context, orbID, pid, host, repo string) (string, error) {
	if repo == "" {
		return pid, nil
	}
	rows, err := s.st.Reader().ListOrbRepos(ctx, orbID)
	if err != nil || len(rows) == 0 {
		return pid, err
	}
	host, repo = strings.ToLower(host), egress.NormalizeRepo(repo)
	same := func(u *string) bool {
		if u == nil {
			return false
		}
		h, p, ok := HTTPSRepo(*u)
		return ok && h == host && egress.NormalizeRepo(p) == repo
	}
	for _, row := range rows {
		if row.ProjectID == pid || !same(row.RepoUrl) {
			continue
		}
		prj, err := s.st.Reader().GetProject(ctx, pid)
		if err != nil {
			return "", err
		}
		if same(prj.RepoUrl) {
			return pid, nil
		}
		return row.ProjectID, nil
	}
	return pid, nil
}

// GitHubToken 返回 GitHub API 令牌（M15：线程身份槽位的 OAuth 令牌）：只有这台 orb 由 GitHub 集成下发凭据且槽位可用时可用。
func (r egressResolver) GitHubToken() (string, bool) {
	if r.s.github == nil {
		return "", false
	}
	tok, st := r.githubToken()
	return tok, st == GitHubTokenOK
}

func (r egressResolver) githubToken() (string, GitHubTokenState) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return r.s.github.OrbToken(ctx, r.orbID)
}

// GitHubTokenRejected 把出站代理注入后被上游回 401 的令牌交给 GitHub 集成（R2：可刷新时轮换恢复，否则标为 reauth）。
func (r egressResolver) GitHubTokenRejected(token string) {
	if r.s.github == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r.s.github.GitHubTokenRejected(ctx, r.orbID, token)
}

// GitHubWriteBegin 把出站代理观察到的 GitHub 写操作交给 GitHub 集成预登记（M15）；返回非空 = 拒绝原因。
func (r egressResolver) GitHubWriteBegin(w egress.GitHubWrite) string {
	if r.s.github == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return r.s.github.GitHubWriteBegin(ctx, r.orbID, w)
}

// GitHubWriteEnd 把写操作的结果交给 GitHub 集成记补充键与审计（M15）。
func (r egressResolver) GitHubWriteEnd(w egress.GitHubWrite, status int, respKeys []string) {
	if r.s.github == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r.s.github.GitHubWriteEnd(ctx, r.orbID, w, status, respKeys)
}

// GitHubCIRead 实现 egress.CIReadRecorder：把 agent 经出站代理读到的 CI 交给 GitHub 集成（排队异步处理，不阻塞响应）。
func (r egressResolver) GitHubCIRead(ci egress.CIRead) {
	if r.s.github == nil {
		return
	}
	r.s.github.GitHubCIRead(r.orbID, ci)
}

// SetMemory 设置记忆网关（M16）；须在服务对外可用之前调用。
func (s *Service) SetMemory(g *memory.Gateway) { s.memory = g }

// SetWebConsent 设置全局助手联网的同意判定；须在服务对外可用之前调用。nil = 正向代理一律拒绝公网目标。
func (s *Service) SetWebConsent(c aiconsent.Checker) { s.webConsent = c }

// WebConsent 实现 egress.ConsentLookup：协调宿主的正向代理拨公网目标之前现查主人的同意。
func (r egressResolver) WebConsent() error { return r.s.webConsent.Check(context.Background()) }

// Antigravity 是 M50 内置模型网关（agy.Service 实现）。
type Antigravity interface {
	// Handler 是 /llm/antigravity/… 去掉前缀后的处理器。
	Handler() http.Handler
	// ForgetOrb 在 orb 删除后清掉它名下的会话、会话库与账本。
	ForgetOrb(orbID string)
}

// SetAntigravity 设置内置模型网关（M50）；须在服务对外可用之前调用。
func (s *Service) SetAntigravity(a Antigravity) { s.antigravity = a }

// SetProviderHandler 设置托管登录的模型网关查询函数，须在服务对外可用之前调用。
func (s *Service) SetProviderHandler(f func(string) http.Handler) { s.providerHandler = f }

// SetBuiltinBilling 设置内置网关的计费方式查询，须在服务对外可用之前调用。
func (s *Service) SetBuiltinBilling(f func(key string) billing.Mode) { s.builtinBilling = f }

// ModelBilling 取一台 orb 在 at 时刻（毫秒）发出的一次模型请求的计费方式；判断不了时是 billing.Unknown。
func (s *Service) ModelBilling(orbID, provider, model string, at int64) billing.Mode {
	return s.billing.At(orbID, provider, model, at)
}

// BuiltinBilling 实现 egress.BillingRecorder。
func (r egressResolver) BuiltinBilling(key string) billing.Mode {
	if r.s.builtinBilling == nil {
		return billing.Unknown
	}
	return r.s.builtinBilling(key)
}

// SetQuotaObserver 设置模型响应头里订阅额度的接收者，须在服务对外可用之前调用。
func (s *Service) SetQuotaObserver(f func(provider string, header http.Header)) { s.quotaObserver = f }

// ModelResponse 实现 egress.QuotaObserver。
func (r egressResolver) ModelResponse(provider string, header http.Header) {
	if r.s.quotaObserver != nil {
		r.s.quotaObserver(provider, header)
	}
}

// ModelRequest 实现 egress.BillingRecorder。
func (r egressResolver) ModelRequest(provider string, mode billing.Mode) func() {
	return r.s.billing.Begin(r.orbID, provider, mode)
}

// ProviderHandler 实现 egress.ProviderLookup。
func (r egressResolver) ProviderHandler(key string) http.Handler {
	return r.s.providerHandler.ProviderHandler(key)
}

// forgetAntigravity 在 orb（含 Runner 的 orb）删除后通知网关清掉它名下的会话；没有网关时不做事。
func (s *Service) forgetAntigravity(orbID string) {
	if s.antigravity != nil {
		s.antigravity.ForgetOrb(orbID)
	}
}

// Antigravity 实现 egress.AntigravityLookup。
func (r egressResolver) Antigravity() http.Handler {
	if r.s.antigravity == nil {
		return nil
	}
	return r.s.antigravity.Handler()
}

// Memory 实现 egress.MemoryLookup：返回记忆网关；没有设置时为 nil（/memory/ 一律 403）。
func (r egressResolver) Memory() http.Handler {
	if r.s.memory == nil {
		return nil
	}
	return r.s.memory
}

// MCPAnnotations 返回本 orb 出站策略里 MCP 路由 key（`/mcp/<key>/…`）上工具 tool 自报的注解（M42 守门人）；路由不存在、
// 清单取不到或没有这个工具时 ok 为假（按缺注解处理）。经 Service.MCPTools 的缓存。
func (r egressResolver) MCPAnnotations(ctx context.Context, key, tool string) (*mcpprobe.Annotations, bool) {
	pol, err := r.s.policyFor(r.orbID)
	rt, ok := pol.MCP[key]
	if err != nil || !ok || r.s.mcpTools == nil {
		return nil, false
	}
	return r.s.mcpTools.Annotations(ctx, rt, tool)
}

// Caller 实现 egress.MemoryLookup：按路径里的线程号解析记忆请求的调用方身份。
func (r egressResolver) Caller(threadID string) (memory.Caller, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return r.s.memoryCaller(ctx, r.orbID, threadID)
}

// memoryCaller 校验 threads.orb_id 等于这台 orb（否则 egress.ErrForeignThread），再确定项目：
// 普通 orb 取 orb 的项目，runner 按线程区分项目，取 threads.project_id。已删除的 orb 与全局助手不接入记忆。
// 读库失败返回其它错误（出站代理回 503）。
func (s *Service) memoryCaller(ctx context.Context, orbID, threadID string) (memory.Caller, error) {
	th, err := s.st.Reader().GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return memory.Caller{}, egress.ErrForeignThread
	}
	if err != nil {
		return memory.Caller{}, fmt.Errorf("读取线程 %s：%w", threadID, err)
	}
	if th.OrbID == nil || *th.OrbID != orbID {
		return memory.Caller{}, egress.ErrForeignThread
	}
	orb, err := s.st.Reader().GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return memory.Caller{}, egress.ErrForeignThread
	}
	if err != nil {
		return memory.Caller{}, fmt.Errorf("读取 orb %s：%w", orbID, err)
	}
	if orb.DeletedAt != nil || orb.Coordinator || orb.CheckOnly {
		return memory.Caller{}, egress.ErrForeignThread
	}
	c := memory.Caller{OrbID: orbID, ThreadID: threadID, Runner: IsRunner(orb), ProjectID: orb.ProjectID}
	if c.Runner {
		c.ProjectID = th.ProjectID
	}
	return c, nil
}

// errNoGitHub 是 GitHub 集成未启用时门禁现查的错误（门禁据此拒绝）。
var errNoGitHub = errors.New("orbs: GitHub 集成未启用")

// gateCtx 是门禁现查的超时（HeadSHA / DefaultBranch 会访问 GitHub）。
func gateCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

// ThreadGates 实现 egress.GateLookup：每次写请求现查本 orb 线程任务的限制（线程任务可能在 orb 完成 setup 之后才写入）。
func (r egressResolver) ThreadGates() (egress.ThreadGates, error) {
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.threadGates(ctx, r.orbID)
}

// threadGates 读 orb 线程任务的限制：thread_issues.review_only，以及建立任务的规则（rule_id，缺省取 trigger_id）的
// impl_auth / comment_only_reviews。orb 没有唯一的未归档工作线程、线程没有任务或规则已删除时为零值；读库失败返回错误
// （出站代理按最严处理）。
func (s *Service) threadGates(ctx context.Context, orbID string) (egress.ThreadGates, error) {
	var tg egress.ThreadGates
	orb, err := s.st.Reader().GetOrb(ctx, orbID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return tg, fmt.Errorf("读取 orb %s：%w", orbID, err)
	}
	if orb.CheckOnly {
		tg.CheckOnly = true
		return tg, nil
	}
	tid, err := s.workThread(ctx, orbID)
	if err != nil || tid == "" {
		return tg, err
	}
	ti, err := s.st.Reader().GetThreadIssueByThread(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		return tg, nil
	}
	if err != nil {
		return tg, fmt.Errorf("读取线程任务: %w", err)
	}
	tg.ReviewOnly = ti.ReviewOnly
	rule := ti.RuleID
	if rule == nil {
		rule = ti.TriggerID
	}
	if rule == nil {
		return tg, nil
	}
	trig, err := s.st.Reader().GetGithubTrigger(ctx, *rule)
	if errors.Is(err, sql.ErrNoRows) {
		return tg, nil
	}
	if err != nil {
		return tg, fmt.Errorf("读取触发规则: %w", err)
	}
	tg.ImplAuth, tg.CommentOnlyReviews = trig.ImplAuth, trig.CommentOnlyReviews
	return tg, nil
}

// workThread 返回 orb 唯一的未归档（或归档时那一轮还没结束的）工作线程；没有或不止一个时为空串，读库失败返回错误。
func (s *Service) workThread(ctx context.Context, orbID string) (string, error) {
	ths, err := s.st.Reader().ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		return "", fmt.Errorf("读取 orb 的线程: %w", err)
	}
	var tid string
	for _, th := range ths {
		if th.Kind != threadKindWork || store.ArchivedAndDone(th) {
			continue
		}
		if tid != "" {
			return "", nil
		}
		tid = th.ID
	}
	return tid, nil
}

// PushSink 接收出站代理观察到的成功推送（M24 阶段 ②；*repos.Service 实现）。
type PushSink interface {
	GitPushed(ctx context.Context, p PushedRefs)
}

// PushedRefs 是一次上游以 200 应答的 git 推送，归属到被推仓库所属的项目（主项目或已挂载的关联项目，M53）与 orb 唯一的
// 工作线程。Host 小写，Repo 是 egress.NormalizeRepo 形式。
type PushedRefs struct {
	OrbID, ProjectID, ThreadID, Host, Repo string
	Refs                                   []egress.RefUpdate
}

// SetPushSink 设置推送记录的接收方；须在服务对外可用之前调用。nil = 不记录。
func (s *Service) SetPushSink(p PushSink) { s.pushes = p }

// GitPushed 实现 egress.PushRecorder：orb 属于项目且有唯一工作线程时把推送交给 PushSink；否则不记。项目按被推的仓库定
// （同 git 令牌，见 tokenProject）：与主项目仓库相同 → 主项目；与某个已挂载项目的仓库相同 → 该项目；否则主项目（PushSink
// 再丢弃与项目仓库不符的推送）。失败只记日志。
func (r egressResolver) GitPushed(p egress.GitPush) {
	if r.s.pushes == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	orb, err := r.s.st.Reader().GetOrb(ctx, r.orbID)
	if err != nil {
		slog.Warn("记录推送：读取 orb", "orb", r.orbID, "err", err)
		return
	}
	if orb.ProjectID == nil {
		return
	}
	tid, err := r.s.workThread(ctx, r.orbID)
	if err != nil {
		slog.Warn("记录推送：读取工作线程", "orb", r.orbID, "err", err)
		return
	}
	if tid == "" {
		return
	}
	pid, err := r.s.tokenProject(ctx, r.orbID, *orb.ProjectID, p.Host, p.Repo)
	if err != nil {
		slog.Warn("记录推送：读取挂载的关联仓库", "orb", r.orbID, "err", err)
		return
	}
	r.s.pushes.GitPushed(ctx, PushedRefs{
		OrbID: r.orbID, ProjectID: pid, ThreadID: tid, Host: p.Host, Repo: p.Repo, Refs: p.Refs,
	})
}

// SetHostedGit 设置托管仓库的本地服务方（M24 阶段 ③，*repos.Service）；须在服务对外可用之前调用。nil = 没有通道。
func (s *Service) SetHostedGit(h egress.HostedGitServer) { s.hostedGit = h }

// HostedGit 实现 egress.HostedGitLookup：返回托管仓库的本地服务方，以及这台 orb 与它唯一的未归档工作线程（没有时为空，
// 推送照常，只是不关联线程）。读线程失败返回错误（出站代理回 503）。
func (r egressResolver) HostedGit() (egress.HostedGitServer, egress.HostedPusher, error) {
	if r.s.hostedGit == nil {
		return nil, egress.HostedPusher{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tid, err := r.s.workThread(ctx, r.orbID)
	if err != nil {
		return nil, egress.HostedPusher{}, err
	}
	return r.s.hostedGit, egress.HostedPusher{OrbID: r.orbID, ThreadID: tid}, nil
}

// Prepared 实现 egress.GateLookup：sha 在 level 上本 orb 的 github_prepare 通过记录（须与 repo 所属项目当前门禁配置相符）。
func (r egressResolver) Prepared(repo, sha, level string) egress.PrepareState {
	if r.s.github == nil {
		return egress.PrepareNone
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.Prepared(ctx, r.orbID, repo, sha, level)
}

// RepoName 实现 egress.GateLookup：以本 orb 的槽位把数值 id / node id 换成 owner/repo（出站代理缓存）。
func (r egressResolver) RepoName(repo string) (string, error) {
	if r.s.github == nil {
		return "", errNoGitHub
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.RepoName(ctx, r.orbID, repo)
}

// ImplAuthorized 实现 egress.GateLookup：本 orb 线程的任务是否已获实现授权（每次现查，分类会在线程期间变化）。
func (r egressResolver) ImplAuthorized() bool {
	if r.s.github == nil {
		return false
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.ImplAuthorized(ctx, r.orbID)
}

// HeadSHA 实现 egress.GateLookup：以本 orb 的槽位查询分支指向的提交。
func (r egressResolver) HeadSHA(repo, ref string) (string, error) {
	if r.s.github == nil {
		return "", errNoGitHub
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.HeadSHA(ctx, r.orbID, repo, ref)
}

// DefaultBranch 实现 egress.GateLookup：以本 orb 的槽位查询仓库默认分支（出站代理缓存）。
func (r egressResolver) DefaultBranch(repo string) (string, error) {
	if r.s.github == nil {
		return "", errNoGitHub
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.DefaultBranch(ctx, r.orbID, repo)
}

// IsOrynHook 实现 egress.GateLookup：id 是否是 Oryn 管理的仓库 hook；集成未启用时按是处理（只多拒绝）。
func (r egressResolver) IsOrynHook(repo string, id int64) bool {
	if r.s.github == nil {
		return true
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.IsOrynHook(ctx, repo, id)
}

// ReleaseThread 实现 egress.GateLookup：本 orb 的线程是否为进行中的发布任务。
func (r egressResolver) ReleaseThread() bool {
	if r.s.github == nil {
		return false
	}
	ctx, cancel := gateCtx()
	defer cancel()
	return r.s.github.ReleaseThread(ctx, r.orbID)
}

// policyRebuildRetries 是 policyFor 重建期间撞上门禁作废时的重建次数上限；用尽后本次请求拿 errPolicyChurn、
// 不写缓存：每次读到的配置都可能已被之后提交的改动取代，不能拿它放行（下一次请求重新重建）。
const policyRebuildRetries = 3

// denyPolicy 是策略拿不到（orb 不存在、生成失败）时用的失败关闭策略：没有模型路由、没有 GitHub 访问，
// 且关闭 git 路由。零值 Policy 不够：git 路由在没有项目仓库时仍放行只读，并会注入主机令牌。
var denyPolicy = egress.Policy{NoGit: true}

// errPolicyChurn 表示重建策略期间配置一直在变；和读库失败一样，下一次请求会重新重建。
var errPolicyChurn = errors.New("orbs: 重建出站策略期间配置反复变化")

// policyFor 返回 orb 的出站策略；缓存缺失（如 orynd 重启、门禁作废后）时按当前配置重新生成。
// 重建读配置之前记下策略代际，写缓存时代际已变（期间有 InvalidateProjectPolicies）就丢弃重来：否则读到的旧门禁
// 会在作废之后写回缓存、一直留到下一次作废。
//
// 返回错误时策略是 denyPolicy、不写缓存：暂时读不到、配置反复变化等，由出站代理按错误回应（egress.Resolver.Policy）。
// 单个模型 provider 写错不在此列，它只让自己的路由带上 Route.Err。
func (s *Service) policyFor(orbID string) (egress.Policy, error) {
	s.mu.Lock()
	pol, ok := s.policies[orbID]
	s.mu.Unlock()
	if ok {
		return pol, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range policyRebuildRetries {
		gen := s.policyGeneration()
		orb, err := s.st.Reader().GetOrb(ctx, orbID)
		if errors.Is(err, sql.ErrNoRows) || s.setup == nil {
			return denyPolicy, nil
		}
		if err != nil {
			return denyPolicy, fmt.Errorf("读取 orb %s: %w", orbID, err)
		}
		plan, err := s.setup.Plan(ctx, orb)
		var undeliverable *undeliverableError
		if err != nil && !errors.As(err, &undeliverable) {
			slog.Warn("重建 egress 策略失败", "orb", orbID, "err", err)
			return denyPolicy, err
		}
		if s.hookPolicyRebuilt != nil {
			s.hookPolicyRebuilt(orbID)
		}
		pol = plan.Egress
		if s.setPolicy(orbID, pol, gen) {
			return pol, nil
		}
	}
	return denyPolicy, errPolicyChurn
}

// invalidatePolicies 作废全部 orb 缓存的出站策略，并把代际加一，使正在用旧配置生成的策略不再写回。
func (s *Service) invalidatePolicies() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policyGen++
	clear(s.policies)
}

// policyGeneration 返回出站策略的当前代际：生成策略的一方在读配置之前取一次，交给 setPolicy。
func (s *Service) policyGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policyGen
}

// setPolicy 缓存 orb 的出站策略；gen 是生成它之前取的代际。代际已变（期间项目门禁被改、缓存已作废）时不写缓存，
// 并删掉这台 orb 现有的缓存（它与这份策略谁更新说不清），返回 false：这份策略可能读自改动之前，由下一个出站请求
// 经 policyFor 按当前配置重建。
func (s *Service) setPolicy(orbID string, pol egress.Policy, gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.policyGen {
		delete(s.policies, orbID)
		return false
	}
	s.policies[orbID] = pol
	return true
}

// serveEgress 把一条 egress 流交给该 orb 的代理服务（按需创建）。runner 为真时只放行模型中转 `/llm/…` 与记忆网关
// `/memory/…`（runnerEgressHandler），其余路径一律 403：git、GitHub 与 MCP 的凭据不对 runner 开放（M21 D3）。
// 先占这台 orb 与全局的流额度，占不到回 503（见 egressStreamsPerOrb）。drain 是流所在 link 的流记录（nil = 不登记）：
// link 已退役时直接关闭这条流。
func (s *Service) serveEgress(orbID string, st net.Conn, runner bool, drain *linkDrain) {
	s.mu.Lock()
	es := s.egress[orbID]
	if es == nil {
		eh := egress.NewHandler(orbID, egressResolver{s: s, orbID: orbID})
		var h http.Handler = eh
		if runner {
			h = runnerEgressHandler(h)
		}
		es = &egressServer{l: link.NewStreamListener("oryn-egress"), h: eh}
		es.srv = &http.Server{
			Handler:           egressAdmission(h),
			ReadHeaderTimeout: 30 * time.Second,
			IdleTimeout:       5 * time.Minute,
			ConnContext: func(ctx context.Context, c net.Conn) context.Context {
				if ac, ok := c.(*admittedConn); ok {
					return context.WithValue(ctx, admittedConnKey{}, ac)
				}
				return ctx
			},
			// link 退役后，连接上在途的请求应答完、回到空闲即关闭（见 linkDrain.connState）
			ConnState: func(c net.Conn, st http.ConnState) {
				if ac, ok := c.(*admittedConn); ok && ac.drain != nil {
					ac.drain.connState(ac, st)
				}
			},
		}
		s.egress[orbID] = es
		go func() {
			if err := es.srv.Serve(es.l); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
				slog.Warn("egress 服务退出", "orb", orbID, "err", err)
			}
		}()
	}
	s.mu.Unlock()
	if !es.streams.take() {
		es.rejectEgress(orbID, st)
		return
	}
	if !egressStreamsGlobal.take() {
		es.streams.give()
		es.rejectEgress(orbID, st)
		return
	}
	ac := &admittedConn{Conn: st, drain: drain}
	ac.release = func() {
		es.streams.give()
		egressStreamsGlobal.give()
		if drain != nil {
			drain.doneEgress(ac)
		}
	}
	if drain != nil && !drain.addEgress(ac) {
		// link 已退役：orbd 应在新 link 上发起这个连接
		_ = ac.Close()
		return
	}
	es.l.Push(ac)
}

// admittedConnKey 是请求 ctx 里所在 egress 连接（*admittedConn）的键（http.Server.ConnContext 写入）。
type admittedConnKey struct{}

// egressLinkRetiredReply 是请求到达时所在 link 已退役的应答正文（503 + Retry-After，见 egressAdmission）。
const egressLinkRetiredReply = "oryn egress: this link is being replaced; retry the request"

// egressAdmission 在请求进入实际 Handler 之前、与 link 退役同锁准入它（linkDrain.admit）：link 已退役时回 503 +
// Connection: close + Retry-After，不转发上游；客户端重试时 orbd 已在新 link 上转发。
func egressAdmission(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ac, _ := r.Context().Value(admittedConnKey{}).(*admittedConn); ac != nil && ac.drain != nil && !ac.drain.admit(ac) {
			w.Header().Set("Connection", "close")
			w.Header().Set("Retry-After", "1")
			http.Error(w, egressLinkRetiredReply, http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// runnerEgressHandler 只把 origin-form 的 `/llm/` 与 `/memory/` 路径交给 next，其余（`/git/`、`/gh/`、`/mcp/`、
// CONNECT 与 absolute-form）回 403。absolute-form（代理形式，如 `GET http://github.com/memory/x/info/refs`）一律拒绝：
// 出站代理把这类请求只交给 git 路由，只看路径前缀会让 runner 借 owner=llm / memory 的代理形式请求进 git 路由。
func runnerEgressHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "" || (!strings.HasPrefix(r.URL.Path, "/llm/") && !strings.HasPrefix(r.URL.Path, "/memory/")) {
			memory.WriteError(w, http.StatusForbidden, "runner_forbidden", "oryn egress: runner 只开放模型中转与记忆通道")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// closeEgress 关闭 orb 的代理服务（orb 删除时）。
func (s *Service) closeEgress(orbID string) {
	s.mu.Lock()
	es := s.egress[orbID]
	delete(s.egress, orbID)
	delete(s.policies, orbID)
	s.mu.Unlock()
	if es != nil {
		_ = es.srv.Close()
		_ = es.l.Close()
		// 已接管为 CONNECT 隧道的连接不归 http.Server 管，单独回收（随之归还流额度）
		es.h.Close()
	}
}
