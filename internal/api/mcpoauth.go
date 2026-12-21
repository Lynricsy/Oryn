package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"regexp"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/mcpauth"
)

// M43：控制面统一的 MCP OAuth。列表与授权参数由协调层汇总全局与各项目 mcp.json（coord.MCPOAuthServers / MCPOAuthSpec），
// 授权、回调、断开与主人登记的客户端交给 mcpauth；新增服务器写进对应层的 mcp.json 后与编辑配置文件一样防抖下发。

// MCPOAuthDeps 是 MCP OAuth 接口的依赖。
type MCPOAuthDeps struct {
	Service *mcpauth.Service
}

func (s *Server) mcpAuthSvc(w http.ResponseWriter) (*mcpauth.Service, bool) {
	if s.MCPOAuth == nil || s.MCPOAuth.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "MCP OAuth is not configured")
		return nil, false
	}
	return s.MCPOAuth.Service, true
}

// writeMCPAuthErr 写出 mcpauth 的错误（按其状态码与错误码），其余按通用映射。
func writeMCPAuthErr(w http.ResponseWriter, r *http.Request, err error) {
	var me *mcpauth.Error
	if errors.As(err, &me) {
		status := me.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		WriteError(w, status, me.Code, me.Message)
		return
	}
	writeErr(w, r, err)
}

func isOwnerClient(p auth.Principal) bool {
	return (p.Kind == auth.KindWeb && !p.Recovery) || p.Kind == auth.KindDevice
}

// requireOwnerClient 要求主人的网页会话或设备（不含恢复会话与助手）：取授权地址、登记 client secret 只能由主人在自己的
// 客户端上做。
func requireOwnerClient(w http.ResponseWriter, r *http.Request) bool {
	p, ok := principal(w, r)
	if !ok {
		return false
	}
	if isOwnerClient(p) {
		return true
	}
	WriteError(w, http.StatusForbidden, "forbidden", "只能由主人在自己的客户端上操作")
	return false
}

// ListMcpOAuthServers 对应 `GET /api/v1/mcp/oauth`。
func (s *Server) ListMcpOAuthServers(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	servers, err := svc.MCPOAuthServers(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.McpOAuthServerList{Servers: servers})
}

// AuthorizeMcpOAuthServer 对应 `POST /api/v1/mcp/oauth/{key}/authorize`：返回授权地址，由主人的客户端打开。
func (s *Server) AuthorizeMcpOAuthServer(w http.ResponseWriter, r *http.Request, key string) {
	if !requireOwnerClient(w, r) {
		return
	}
	cs, ok := s.coordSvc(w)
	if !ok {
		return
	}
	ms, ok := s.mcpAuthSvc(w)
	if !ok {
		return
	}
	spec, found, err := cs.MCPOAuthSpec(r.Context(), key)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	if !found {
		WriteError(w, http.StatusNotFound, "not_found", "没有这个 OAuth MCP 服务器")
		return
	}
	a, err := ms.BeginAuthorize(r.Context(), spec)
	if err != nil {
		writeMCPAuthErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.McpOAuthAuthorizeResult{AuthorizeURL: a.URL, RedirectURI: a.RedirectURI, Manual: a.Manual})
}

// FinishMcpOAuthManual 对应 `POST /api/v1/mcp/oauth/{key}/callback`：主人粘贴 loopback 回调链接完成授权。
func (s *Server) FinishMcpOAuthManual(w http.ResponseWriter, r *http.Request, key string) {
	if !requireOwnerClient(w, r) {
		return
	}
	cs, ok := s.coordSvc(w)
	if !ok {
		return
	}
	ms, ok := s.mcpAuthSvc(w)
	if !ok {
		return
	}
	var in apigen.McpOAuthCallbackInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if _, err := ms.FinishManual(r.Context(), key, in.CallbackURL); err != nil {
		writeMCPAuthErr(w, r, err)
		return
	}
	s.writeMcpOAuthServer(w, r, cs, key)
}

// DisconnectMcpOAuthServer 对应 `DELETE /api/v1/mcp/oauth/{key}`。
func (s *Server) DisconnectMcpOAuthServer(w http.ResponseWriter, r *http.Request, key string) {
	ms, ok := s.mcpAuthSvc(w)
	if !ok {
		return
	}
	if err := ms.Disconnect(r.Context(), key); err != nil {
		writeMCPAuthErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PutMcpOAuthClient 对应 `PUT /api/v1/mcp/oauth/{key}/client`：client secret 只经这里写进凭据表的专属密文列。
func (s *Server) PutMcpOAuthClient(w http.ResponseWriter, r *http.Request, key string) {
	if !requireOwnerClient(w, r) {
		return
	}
	cs, ok := s.coordSvc(w)
	if !ok {
		return
	}
	ms, ok := s.mcpAuthSvc(w)
	if !ok {
		return
	}
	var in apigen.McpOAuthClientInput
	if !decodeJSON(w, r, &in) {
		return
	}
	spec, found, err := cs.MCPOAuthSpec(r.Context(), key)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	if !found {
		WriteError(w, http.StatusNotFound, "not_found", "没有这个 OAuth MCP 服务器")
		return
	}
	if err := ms.SetOwnerClient(r.Context(), spec.URL, in.ClientID, in.ClientSecret); err != nil {
		writeMCPAuthErr(w, r, err)
		return
	}
	if in.CallbackMode != nil {
		if err := ms.SetCallbackMode(r.Context(), spec.URL, string(*in.CallbackMode)); err != nil {
			writeMCPAuthErr(w, r, err)
			return
		}
	}
	s.writeMcpOAuthServer(w, r, cs, key)
}

// writeMcpOAuthServer 回写 key 对应的服务器列表项；不在列表里时 404。
func (s *Server) writeMcpOAuthServer(w http.ResponseWriter, r *http.Request, cs *coord.Service, key string) {
	servers, err := cs.MCPOAuthServers(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	for _, srv := range servers {
		if srv.Key == key {
			WriteJSON(w, http.StatusOK, srv)
			return
		}
	}
	WriteError(w, http.StatusNotFound, "not_found", "没有这个 OAuth MCP 服务器")
}

// mcpSettingsRedirect 302 回设置页的 MCP 授权分区。
func (s *Server) mcpSettingsRedirect(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, s.Config.PublicURL+"/settings/mcp?"+url.Values{key: {value}}.Encode(), http.StatusFound)
}

// FinishMcpOAuth 对应公开的 `GET /api/v1/public/mcp/oauth/callback`。
func (s *Server) FinishMcpOAuth(w http.ResponseWriter, r *http.Request, params apigen.FinishMcpOAuthParams) {
	if !s.rateLimit(w, r, auth.LimitLogin) {
		return
	}
	ms, ok := s.mcpAuthSvc(w)
	if !ok {
		return
	}
	if params.Error != nil && *params.Error != "" {
		s.mcpSettingsRedirect(w, r, "error", "access_denied")
		return
	}
	code, state := "", ""
	if params.Code != nil {
		code = *params.Code
	}
	if params.State != nil {
		state = *params.State
	}
	iss := ""
	if params.Iss != nil {
		iss = *params.Iss
	}
	key, err := ms.FinishAuthorize(r.Context(), code, state, iss)
	if err != nil {
		var me *mcpauth.Error
		if errors.As(err, &me) {
			s.mcpSettingsRedirect(w, r, "error", me.Code)
			return
		}
		s.mcpSettingsRedirect(w, r, "error", "internal")
		return
	}
	s.mcpSettingsRedirect(w, r, "authorized", key)
}

// mcpServerNameRe 是 putMcpServer 接受的服务器名。
var mcpServerNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// PutMcpServer 对应 `PUT /api/v1/mcp/servers/{name}`：在全局或某个项目的 mcp.json 里新增一个 HTTP / SSE 服务器（只新增，
// 不覆盖；不接受请求头）。写入后与编辑配置文件一样防抖下发（全局层同时让助手对话在静止后重新下发）。
func (s *Server) PutMcpServer(w http.ResponseWriter, r *http.Request, name string) {
	if !mcpServerNameRe.MatchString(name) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "服务器名须为 1–64 个字母、数字、_ 或 -")
		return
	}
	var in apigen.McpServerInput
	if !decodeJSON(w, r, &in) {
		return
	}
	canonical, err := agentcfg.MCPCanonical(in.URL)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	oauth := in.Oauth != nil && *in.Oauth
	if !oauth && (deref(in.ClientID) != "" || deref(in.Scope) != "") {
		WriteError(w, http.StatusBadRequest, "invalid_request", "clientId 与 scope 只能用在 oauth 条目上")
		return
	}
	transport := "http"
	if in.Transport != nil {
		transport = string(*in.Transport)
	}
	var (
		home      *agentcfg.Home
		projectID string
	)
	switch in.Layer {
	case apigen.McpServerInputLayerGlobal:
		if s.Auth == nil || s.Auth.Home == nil {
			WriteError(w, http.StatusInternalServerError, "internal", "全局配置存储未初始化")
			return
		}
		home = s.Auth.Home
	case apigen.McpServerInputLayerProject:
		projectID = deref(in.ProjectID)
		if projectID == "" {
			WriteError(w, http.StatusBadRequest, "invalid_request", "layer 为 project 时须给 projectId")
			return
		}
		h, ok := s.projectHome(w, r, projectID)
		if !ok {
			return
		}
		home = h
	default:
		WriteError(w, http.StatusBadRequest, "invalid_request", "layer 须为 global 或 project")
		return
	}
	entry := map[string]any{"type": transport, "url": in.URL}
	if oauth {
		o := map[string]string{}
		if v := deref(in.ClientID); v != "" {
			o["clientId"] = v
		}
		if v := deref(in.Scope); v != "" {
			o["scope"] = v
		}
		entry["oauth"] = o
	}
	content, err := addMCPServer(home, name, entry)
	if errors.Is(err, errMCPServerExists) {
		WriteError(w, http.StatusConflict, "already_exists", "这一层的 mcp.json 里已有同名服务器")
		return
	}
	if errors.Is(err, errMCPUnparsable) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "这一层的 mcp.json 不是合法 JSON，先修正它")
		return
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	var vault = s.Auth.Vault
	if projectID != "" {
		vault = nil
	}
	if _, err := home.Put(r.Context(), agentcfg.MCPFile, content, 0, vault); err != nil {
		writeErr(w, r, err)
		return
	}
	s.ompConfigChanged(projectID)
	out := apigen.McpServerWriteResult{Layer: apigen.McpServerWriteResultLayer(in.Layer), Name: name}
	if projectID != "" {
		out.ProjectID = &projectID
	}
	if oauth {
		k := agentcfg.MCPRouteKey(canonical)
		out.Key = &k
	}
	WriteJSON(w, http.StatusOK, out)
}

var (
	errMCPServerExists = errors.New("mcp server exists")
	errMCPUnparsable   = errors.New("mcp.json unparsable")
)

// addMCPServer 读出 home 的 mcp.json（不存在按空），在 mcpServers 里加入 name，返回整文件的新内容。顶层其余键与
// 其它条目原样保留（条目值不重新编码）。
func addMCPServer(home *agentcfg.Home, name string, entry map[string]any) ([]byte, error) {
	doc := map[string]json.RawMessage{}
	content, _, err := home.Get(agentcfg.MCPFile)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	case len(content) > 0:
		if err := json.Unmarshal(content, &doc); err != nil {
			return nil, errMCPUnparsable
		}
	}
	servers := map[string]json.RawMessage{}
	if raw, ok := doc["mcpServers"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, errMCPUnparsable
		}
	}
	if _, ok := servers[name]; ok {
		return nil, errMCPServerExists
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	servers[name] = b
	if doc["mcpServers"], err = json.Marshal(servers); err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
