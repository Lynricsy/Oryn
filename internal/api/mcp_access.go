package api

import (
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

// rawGlobalMCP 读全局 mcp.json 的原件（不含 Oryn 托管、只在下发时补进的服务器）；没有文件时为空。
func (s *Server) rawGlobalMCP() ([]byte, error) {
	if s.Auth == nil || s.Auth.Home == nil {
		return nil, errors.New("全局配置存储未初始化")
	}
	content, _, err := s.Auth.Home.Get(agentcfg.MCPFile)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return content, err
}

// mcpManaged 报告服务器 name 是 Oryn 托管的：协调服务读到的视图里有、原件里没有（如 Link 钱包），workers 不能改。
func mcpManaged(raw []byte, name string) bool {
	has, err := agentcfg.MCPHasServer(raw, name)
	return err == nil && !has
}

// GetMcpServerAccess 对应 `GET assistant/mcp-servers/{name}/access`。
func (s *Server) GetMcpServerAccess(w http.ResponseWriter, r *http.Request, name string) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.MCPServerAccess(r.Context(), name)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	raw, err := s.rawGlobalMCP()
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if mcpManaged(raw, name) {
		out.WorkersLocked = new(true)
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutMcpServerAccess 对应 `PUT assistant/mcp-servers/{name}/access`：先写 Bot 规则（校验在前），workers 变了再改写全局
// mcp.json 原件里同名条目的 botsOnly 并与编辑配置文件一样热下发。托管的服务器改 workers → 409 managed。
func (s *Server) PutMcpServerAccess(w http.ResponseWriter, r *http.Request, name string) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.McpServerAccessInput
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	cur, err := svc.MCPServerAccess(ctx, name)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	raw, err := s.rawGlobalMCP()
	if err != nil {
		writeErr(w, r, err)
		return
	}
	var content []byte
	if in.Workers != nil && *in.Workers != cur.Workers {
		content, err = agentcfg.SetMCPBotsOnly(raw, name, !*in.Workers)
		if errors.Is(err, agentcfg.ErrMCPServerNotFound) {
			WriteError(w, http.StatusConflict, "managed", "这个服务器由 Oryn 托管，固定只给 Bots")
			return
		}
		if err != nil {
			WriteError(w, http.StatusBadRequest, "invalid_request", "全局 mcp.json 不是合法 JSON，先修正它")
			return
		}
	}
	if err := svc.PutMCPServerAccess(ctx, name, in); err != nil {
		writeCoordErr(w, r, err)
		return
	}
	if content != nil {
		if _, err := s.Auth.Home.Put(ctx, agentcfg.MCPFile, content, 0, s.Auth.Vault); err != nil {
			slog.Warn("api: 改写 mcp.json 的 botsOnly 失败", "server", name, "err", err)
			writeErr(w, r, err)
			return
		}
		s.ompConfigChanged("")
	}
	out, err := svc.MCPServerAccess(ctx, name)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	if mcpManaged(raw, name) {
		out.WorkersLocked = new(true)
	}
	WriteJSON(w, http.StatusOK, out)
}
