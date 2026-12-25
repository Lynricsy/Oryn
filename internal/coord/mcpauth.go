package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/mcpauth"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M43：控制面统一的 MCP OAuth 在协调层的部分——汇总全局与各项目 mcp.json 里标了 OAuth 的服务器（设置页与授权卡片共用），
// 以及全局助手的 request_mcp_authorization：在对话里挂一张「MCP 授权」卡片，主人在自己的客户端打开授权页；授权在控制面
// 完成后卡片自动收起并把结果投递回对话。助手全程拿不到授权地址以外的任何凭据（授权地址也只由主人的客户端去取）。

// ToolRequestMCPAuthorization 是授权卡片的工具名（oryn 技能原生操作，域 settings），也是确认卡的 action。
const ToolRequestMCPAuthorization = "request_mcp_authorization"

// MCP 授权卡片的错误码。
const (
	// CodeNotOAuth：找到的服务器没有标 OAuth（静态头或无鉴权），不需要也不能走控制面授权。
	CodeNotOAuth = "not_oauth"
	// CodeNotAuthorized：主人点了「我已完成」，但控制面里这个服务器仍未授权。
	CodeNotAuthorized = "not_authorized"
)

// MCPAuth 是控制面的 MCP OAuth 凭据（*mcpauth.Service 实现）。
type MCPAuth interface {
	Get(ctx context.Context, key string) (mcpauth.Credential, bool, error)
	List(ctx context.Context) ([]mcpauth.Credential, error)
	AccessToken(ctx context.Context, key string) (string, error)
	PublicCallbackURL() string
}

// ProjectConfigHomes 是各项目的 omp 配置根（*agentcfg.ProjectHomes 实现）。
type ProjectConfigHomes interface {
	For(projectID string) (*agentcfg.Home, error)
}

// SetMCPAuth 设置 MCP OAuth 凭据与项目配置根；须在服务对外可用之前调用。未设置时 OAuth 服务器一律按未授权，
// 授权卡片回 coordinator_unavailable，汇总只看全局层。也是本服务自带工具缓存探测 OAuth 服务器的令牌来源（server 换成
// 出站代理共用的缓存时由 orbs.SetMCPAuth 设置）。
func (s *Service) SetMCPAuth(a MCPAuth, projects ProjectConfigHomes) {
	s.mcpAuth, s.mcpProjects = a, projects
	if a != nil {
		s.mcpTools.SetAuth(a.AccessToken)
	}
}

// MCPOAuthEntry 是按规范 URL 合并后的一个 OAuth 服务器。
type MCPOAuthEntry struct {
	Key, ServerURL string
	Refs           []apigen.McpServerRef
	// Spec 是授权用的参数：clientId / scope 取第一个写了它的引用（全局层在前，项目按名字排序）。
	Spec                mcpauth.ServerSpec
	ClientSecretIgnored bool
}

// mcpLayer 是一层配置里解析出的全部服务器。
type mcpLayer struct {
	projectID, projectName string // 全局层为空
	servers                []agentcfg.MCPServer
}

// mcpLayers 读取全局层与每个项目层的 mcp.json（头里的变量用 env 密钥展开；项目层不另展开项目变量，汇总只用
// OAuth 字段）。读不到或解析失败的层跳过并记日志。
func (s *Service) mcpLayers(ctx context.Context) ([]mcpLayer, error) {
	var out []mcpLayer
	global, err := s.globalMCP()
	switch {
	case errors.Is(err, errMCPUnparsable):
		slog.Warn("coord: 全局 mcp.json 无法解析", "err", err)
	case err != nil:
		return nil, err
	default:
		out = append(out, mcpLayer{servers: global})
	}
	if s.mcpProjects == nil {
		return out, nil
	}
	var env map[string]string
	if s.envSecrets != nil {
		if env, err = s.envSecrets.EnvSecrets(); err != nil {
			return nil, err
		}
	}
	projects, err := s.st.Q.ListProjects(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		h, err := s.mcpProjects.For(p.ID)
		if err != nil {
			slog.Warn("coord: 打开项目配置失败", "project", p.ID, "err", err)
			continue
		}
		content, _, err := h.Get(agentcfg.MCPFile)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			slog.Warn("coord: 读取项目 mcp.json 失败", "project", p.ID, "err", err)
			continue
		}
		servers, err := agentcfg.ParseMCP(content, env)
		if err != nil {
			slog.Warn("coord: 项目 mcp.json 无法解析", "project", p.ID, "err", err)
			continue
		}
		out = append(out, mcpLayer{projectID: p.ID, projectName: p.Name, servers: servers})
	}
	return out, nil
}

// MCPOAuthCatalog 汇总全局与各项目 mcp.json 里的 OAuth 服务器，按规范 URL 合并，按 ServerURL 排序。
func (s *Service) MCPOAuthCatalog(ctx context.Context) ([]MCPOAuthEntry, error) {
	layers, err := s.mcpLayers(ctx)
	if err != nil {
		return nil, err
	}
	return mcpOAuthCatalog(layers), nil
}

func mcpOAuthCatalog(layers []mcpLayer) []MCPOAuthEntry {
	byKey := map[string]*MCPOAuthEntry{}
	var keys []string
	for _, l := range layers {
		for _, srv := range l.servers {
			if !srv.OAuth || srv.RouteKey == "" {
				continue
			}
			e := byKey[srv.RouteKey]
			if e == nil {
				e = &MCPOAuthEntry{Key: srv.RouteKey, ServerURL: srv.ServerURL, Spec: mcpauth.ServerSpec{URL: srv.ServerURL}}
				byKey[srv.RouteKey] = e
				keys = append(keys, srv.RouteKey)
			}
			ref := apigen.McpServerRef{Layer: apigen.McpLayerGlobal, Name: srv.Name}
			if l.projectID != "" {
				pid := l.projectID
				ref.Layer, ref.ProjectID = apigen.McpLayerProject, &pid
			}
			e.Refs = append(e.Refs, ref)
			if e.Spec.ClientID == "" {
				e.Spec.ClientID = srv.ClientID
			}
			if e.Spec.Scope == "" {
				e.Spec.Scope = srv.Scope
			}
			e.ClientSecretIgnored = e.ClientSecretIgnored || srv.ClientSecretIgnored
		}
	}
	out := make([]MCPOAuthEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, *byKey[k])
	}
	slices.SortFunc(out, func(a, b MCPOAuthEntry) int { return strings.Compare(a.ServerURL, b.ServerURL) })
	return out
}

// MCPOAuthSpec 返回 key 对应服务器的授权参数：配置里引用了它的用汇总结果；只剩凭据行（配置已删）的用凭据的 URL。
func (s *Service) MCPOAuthSpec(ctx context.Context, key string) (mcpauth.ServerSpec, bool, error) {
	cat, err := s.MCPOAuthCatalog(ctx)
	if err != nil {
		return mcpauth.ServerSpec{}, false, err
	}
	if i := slices.IndexFunc(cat, func(e MCPOAuthEntry) bool { return e.Key == key }); i >= 0 {
		return cat[i].Spec, true, nil
	}
	if s.mcpAuth == nil {
		return mcpauth.ServerSpec{}, false, nil
	}
	c, ok, err := s.mcpAuth.Get(ctx, key)
	if err != nil || !ok {
		return mcpauth.ServerSpec{}, false, err
	}
	return mcpauth.ServerSpec{URL: c.ServerURL}, true, nil
}

// MCPOAuthServers 是设置页的列表（listMcpOAuthServers）：配置里的 OAuth 服务器并上控制面的凭据状态；配置已删、
// 只剩凭据行的也列出（refs 为空），主人可以断开。按 serverUrl 排序。
func (s *Service) MCPOAuthServers(ctx context.Context) ([]apigen.McpOAuthServer, error) {
	cat, err := s.MCPOAuthCatalog(ctx)
	if err != nil {
		return nil, err
	}
	creds := map[string]mcpauth.Credential{}
	if s.mcpAuth != nil {
		list, err := s.mcpAuth.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range list {
			creds[c.Key] = c
		}
	}
	public := ""
	if s.mcpAuth != nil {
		public = s.mcpAuth.PublicCallbackURL()
	}
	out := make([]apigen.McpOAuthServer, 0, len(cat)+len(creds))
	seen := map[string]bool{}
	for _, e := range cat {
		seen[e.Key] = true
		item := apigen.McpOAuthServer{
			Key: e.Key, ServerURL: e.ServerURL, Refs: e.Refs, Status: apigen.McpOAuthUnauthorized, ClientSecretIgnored: e.ClientSecretIgnored,
			Callback: mcpOAuthCallback(e.Key, public, mcpauth.ModeAuto),
		}
		if c, ok := creds[e.Key]; ok {
			fillMCPOAuthServer(&item, c, public)
		}
		if item.Client == nil && e.Spec.ClientID != "" {
			item.Client = &apigen.McpOAuthClient{Source: apigen.McpClientConfig, ClientID: e.Spec.ClientID}
		}
		out = append(out, item)
	}
	for _, c := range creds {
		if seen[c.Key] {
			continue
		}
		item := apigen.McpOAuthServer{Key: c.Key, ServerURL: c.ServerURL, Refs: []apigen.McpServerRef{}, Status: apigen.McpOAuthUnauthorized}
		fillMCPOAuthServer(&item, c, public)
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b apigen.McpOAuthServer) int { return strings.Compare(a.ServerURL, b.ServerURL) })
	return out, nil
}

// mcpOAuthCallback 是列表项的回调方式与回调地址；public 为空（没配 public_url）时不给公网回调。
func mcpOAuthCallback(key, public, mode string) apigen.McpOAuthCallback {
	cb := apigen.McpOAuthCallback{Mode: apigen.McpOAuthCallbackMode(mode), LoopbackRedirectURI: mcpauth.LoopbackCallbackURL(key)}
	if public != "" {
		cb.PublicRedirectURI = &public
	}
	return cb
}

// fillMCPOAuthServer 把凭据状态填进列表项（不含任何令牌或 secret）。
func fillMCPOAuthServer(item *apigen.McpOAuthServer, c mcpauth.Credential, public string) {
	item.Status = apigen.McpOAuthStatus(c.Status)
	item.Callback = mcpOAuthCallback(c.Key, public, c.CallbackMode)
	item.ExpiresAt, item.ConnectedAt = c.ExpiresAt, c.ConnectedAt
	if c.Scope != "" {
		item.Scope = &c.Scope
	}
	if c.Issuer != "" {
		item.Issuer = &c.Issuer
	}
	if c.LastError != "" {
		item.LastError = &c.LastError
	}
	if c.ClientSource != "" && c.ClientID != "" {
		item.Client = &apigen.McpOAuthClient{Source: apigen.McpOAuthClientSource(c.ClientSource), ClientID: c.ClientID, HasSecret: c.HasSecret}
	}
}

// mcpAuthStatus 返回 key 的凭据状态；没有凭据行或没装配时为 unauthorized。
func (s *Service) mcpAuthStatus(ctx context.Context, key string) apigen.McpOAuthStatus {
	if s.mcpAuth == nil {
		return apigen.McpOAuthUnauthorized
	}
	c, ok, err := s.mcpAuth.Get(ctx, key)
	if err != nil {
		slog.Warn("coord: 读取 MCP 凭据失败", "key", key, "err", err)
		return apigen.McpOAuthUnauthorized
	}
	if !ok {
		return apigen.McpOAuthUnauthorized
	}
	return apigen.McpOAuthStatus(c.Status)
}

// mcpToolDefs 是 MCP 授权卡片的定义（oryn 技能原生操作）。
func mcpToolDefs() []apigen.OmpFrame {
	return []apigen.OmpFrame{
		tool(ToolRequestMCPAuthorization, "Ask the owner to authorize an OAuth MCP server: shows an authorization card in this conversation; "+
			"the owner signs in on their own device and you never see any credential. Returns authorized at once when it already is. "+
			"The result arrives as an automatic message; do not call it again meanwhile. Only servers marked with \"oauth\" in mcp.json "+
			"(add one with putMcpServer and oauth: true) can be authorized this way.", obj{
			"server":  str("Server name in mcp.json, or its URL."),
			"project": str("Project name or id whose mcp.json declares the server (default: look in the global config and every project)."),
		}, "server"),
	}
}

// mcpCardArgs 是授权卡片确认的执行参数。
type mcpCardArgs struct {
	Key string `json:"key"`
}

// toolRequestMCPAuthorization 找到服务器并挂授权卡片；已授权时直接返回。
func (s *Service) toolRequestMCPAuthorization(ctx context.Context, c toolCtx) (any, error) {
	if c.Kind != threads.KindAssistant {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	if s.mcpAuth == nil {
		return nil, errf(CodeCoordinatorUnavailable, "MCP authorization is not available")
	}
	var a struct {
		Server  string `json:"server"`
		Project string `json:"project"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	a.Server, a.Project = strings.TrimSpace(a.Server), strings.TrimSpace(a.Project)
	if a.Server == "" {
		return nil, errf(CodeInvalid, "server is required")
	}
	layers, err := s.mcpLayers(ctx)
	if err != nil {
		return nil, err
	}
	srv, err := findMCPServer(layers, a.Server, a.Project)
	if err != nil {
		return nil, err
	}
	if s.mcpAuthStatus(ctx, srv.RouteKey) == apigen.McpOAuthOk {
		return map[string]any{"status": "authorized", "server": srv.Name, "serverUrl": srv.ServerURL}, nil
	}
	title := fmt.Sprintf("授权 MCP 服务器「%s」", srv.Name)
	summary := fmt.Sprintf("助手请你授权 MCP 服务器 %s（%s）。打开授权页登录即可；令牌留在 Oryn，由出口代理注入，不会交给任何 agent。", srv.Name, srv.ServerURL)
	if s.st.OwnerEnglish(ctx) {
		title = fmt.Sprintf("Authorize MCP server %q", srv.Name)
		summary = fmt.Sprintf("The assistant asks you to authorize the MCP server %s (%s). Open the authorization page and sign in; "+
			"the token stays in Oryn and is injected by the egress proxy, never handed to any agent.", srv.Name, srv.ServerURL)
	}
	return s.requestConfirm(ctx, c, confirmReq{
		Action: ToolRequestMCPAuthorization, Target: srv.RouteKey, TargetLabel: srv.Name,
		Title: title, Summary: summary,
		Args:  mcpCardArgs{Key: srv.RouteKey},
		Extra: map[string]string{"mcpKey": srv.RouteKey, "serverUrl": srv.ServerURL},
	})
}

// findMCPServer 在各层里按名字或 URL 找服务器：project 非空时只看该项目（名字或 id）；否则全局层优先，其次各项目。
// 同一名字在不同层指向不同的服务器时要求给 project 或 URL；找到的不是 OAuth 服务器回 not_oauth。
func findMCPServer(layers []mcpLayer, server, project string) (agentcfg.MCPServer, error) {
	byURL := strings.Contains(server, "://")
	want := server
	if byURL {
		c, err := agentcfg.MCPCanonical(server)
		if err != nil {
			return agentcfg.MCPServer{}, errf(CodeInvalid, "%s", err.Error())
		}
		want = c
	}
	var hits []agentcfg.MCPServer
	projectSeen := project == ""
	for _, l := range layers {
		if project != "" {
			if l.projectID == "" || (l.projectID != project && l.projectName != project) {
				continue
			}
			projectSeen = true
		}
		for _, srv := range l.servers {
			if (byURL && srv.ServerURL == want) || (!byURL && srv.Name == want) {
				hits = append(hits, srv)
			}
		}
	}
	if !projectSeen {
		return agentcfg.MCPServer{}, errf(CodeNotFound, "no project %q with an mcp.json", project)
	}
	if len(hits) == 0 {
		return agentcfg.MCPServer{}, errf(CodeNotFound, "no MCP server %q in mcp.json", server)
	}
	var oauth []agentcfg.MCPServer
	for _, h := range hits {
		if h.OAuth && h.RouteKey != "" {
			oauth = append(oauth, h)
		}
	}
	if len(oauth) == 0 {
		return agentcfg.MCPServer{}, errf(CodeNotOAuth, "MCP server %q is not marked for OAuth in mcp.json (add \"oauth\": {} to its entry)", server)
	}
	for _, o := range oauth[1:] {
		if o.RouteKey != oauth[0].RouteKey {
			return agentcfg.MCPServer{}, errf(CodeInvalid, "MCP server name %q points at different servers in different configs; pass project or the URL", server)
		}
	}
	return oauth[0], nil
}

// confirmMCPAuthorization 是主人点「我已完成」时的执行函数：凭据已授权即成功，否则 not_authorized。
func (s *Service) confirmMCPAuthorization(ctx context.Context, row db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	var a mcpCardArgs
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	if s.mcpAuthStatus(ctx, a.Key) != apigen.McpOAuthOk {
		return "", errf(CodeNotAuthorized, "the MCP server is not authorized yet")
	}
	return "", nil
}

// MCPAuthorized 在控制面完成一个服务器的授权后调用（mcpauth.OnAuthorized）：把该服务器所有待答的授权卡片 CAS 成
// approved，撤回卡片并把结果投递回各自的对话。
func (s *Service) MCPAuthorized(ctx context.Context, key string) {
	rows, err := s.st.Q.ListPendingAssistantConfirmations(ctx)
	if err != nil {
		slog.Warn("coord: 读取待答确认卡失败", "err", err)
		return
	}
	for _, row := range rows {
		if row.Action != ToolRequestMCPAuthorization || row.Target != key {
			continue
		}
		now := s.nowMs()
		n, err := s.st.Q.DecideAssistantConfirmation(ctx, db.DecideAssistantConfirmationParams{State: confirmApproved, DecidedAt: &now, ID: row.ID})
		if err != nil || n == 0 {
			continue
		}
		s.th.WithdrawUI(ctx, row.ThreadID, row.ID)
		s.audit(ctx, threads.KindAssistant, row.ThreadID, true, row.Action, "", "", row.Summary, nil)
		s.deliverConfirm(ctx, row, "authorized by the owner.", "")
	}
}
