package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/coord"
)

// 全局助手的设置与 MCP 列表（M19）。

// GetAssistantSettings 对应 `GET settings/assistant`。
func (s *Server) GetAssistantSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.Settings(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutAssistantSettings 对应 `PUT settings/assistant`：整体替换，保存后立即刷新协调宿主的出站策略。
func (s *Server) PutAssistantSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.AssistantSettings
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.PutSettings(r.Context(), in)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PatchAssistantSettings 对应 `PATCH settings/assistant`：只改出现的字段。
func (s *Server) PatchAssistantSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	edit, ok := decodeSettingsPatch[apigen.AssistantSettings](w, r, "model", "thinkingLevel", "systemPrompt")
	if !ok {
		return
	}
	out, err := svc.EditSettings(r.Context(), edit)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListAssistantMcpServers 对应 `GET assistant/mcp-servers`。
func (s *Server) ListAssistantMcpServers(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	servers, err := svc.MCPServers(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	raw, err := s.rawGlobalMCP()
	if err != nil {
		writeErr(w, r, err)
		return
	}
	for i := range servers {
		if mcpManaged(raw, servers[i].Name) {
			servers[i].WorkersLocked = new(true)
		}
	}
	WriteJSON(w, http.StatusOK, apigen.AssistantMcpServerList{Servers: servers})
}

// ListAssistantMcpServerTools 对应 `GET assistant/mcp-servers/{name}/tools`（M26）：以 Streamable HTTP 连上该服务器列出工具，
// 给「研究可用工具」白名单用。
func (s *Server) ListAssistantMcpServerTools(w http.ResponseWriter, r *http.Request, name string) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	tools, err := svc.MCPServerTools(r.Context(), name)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AssistantMcpToolList{Tools: tools})
}

// GetAssistantNotes 对应 `GET assistant/main/notes`：主线备忘（M19）。
func (s *Server) GetAssistantNotes(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.Notes(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutAssistantNotes 对应 `PUT assistant/main/notes`：整体改写，上限 1500 字（超出 400 `invalid_request`）。
func (s *Server) PutAssistantNotes(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.AssistantNotes
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.PutNotes(r.Context(), in.Text)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// 助手的电脑（M19 第二层；M44 按 Bot，`assistant/computer*` 是主 Bot 的别名）。

// GetAssistantComputer 对应 `GET assistant/computer`：主 Bot 的电脑，还没有时 orbId 省略。
func (s *Server) GetAssistantComputer(w http.ResponseWriter, r *http.Request) {
	s.botComputer(w, r, bots.PrimaryID, (*coord.Service).ComputerStatus)
}

// WakeAssistantComputer 对应 `POST assistant/computer/wake`：没有则创建，等到就绪（超时 409 computer_starting）。
func (s *Server) WakeAssistantComputer(w http.ResponseWriter, r *http.Request) {
	s.botComputer(w, r, bots.PrimaryID, (*coord.Service).WakeComputer)
}

// PauseAssistantComputer 对应 `POST assistant/computer/pause`：冻结（没有 → 404）。
func (s *Server) PauseAssistantComputer(w http.ResponseWriter, r *http.Request) {
	s.botComputer(w, r, bots.PrimaryID, (*coord.Service).PauseComputer)
}

// ResetAssistantComputer 对应 `POST assistant/computer/reset`：删除，下次用到时重新创建（没有时幂等）。
func (s *Server) ResetAssistantComputer(w http.ResponseWriter, r *http.Request) {
	s.botComputer(w, r, bots.PrimaryID, (*coord.Service).ResetComputer)
}

// GetBotComputer 对应 `GET bots/{id}/computer`：Bot 的电脑与绑定。
func (s *Server) GetBotComputer(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.botComputer(w, r, id, (*coord.Service).ComputerStatus)
}

// GetBotReach 对应 `GET bots/{id}/reach`（M48）：这个 Bot 能碰到什么（只读汇总，不含凭据值）。
func (s *Server) GetBotReach(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.Reach(r.Context(), id)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// WakeBotComputer 对应 `POST bots/{id}/computer/wake`：绑定的电脑不可用 → 409 computer_unavailable。
func (s *Server) WakeBotComputer(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.botComputer(w, r, id, (*coord.Service).WakeComputer)
}

// PauseBotComputer 对应 `POST bots/{id}/computer/pause`。
func (s *Server) PauseBotComputer(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.botComputer(w, r, id, (*coord.Service).PauseComputer)
}

// ResetBotComputer 对应 `POST bots/{id}/computer/reset`：共享电脑删除；独立电脑删除后建新的并改绑。
func (s *Server) ResetBotComputer(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.botComputer(w, r, id, (*coord.Service).ResetComputer)
}

// PutBotComputerBinding 对应 `PUT bots/{id}/computer/binding`：shared | none | own。
func (s *Server) PutBotComputerBinding(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	var in apigen.BotComputerBindingInput
	if !decodeJSON(w, r, &in) {
		return
	}
	s.botComputer(w, r, id, func(c *coord.Service, ctx context.Context, botID string) (apigen.AssistantComputer, error) {
		return c.SetComputerBinding(ctx, botID, string(in.Binding))
	})
}

// PutBotComputerProfile 对应 `PUT bots/{id}/computer/profile`（M45）：给 Bot 的屏借用浏览器 Profile。
func (s *Server) PutBotComputerProfile(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	var in apigen.BotComputerProfileInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.ProfileID == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "profileId is required (DELETE returns the profile)")
		return
	}
	s.botComputerProfile(w, r, id, in.ProfileID, in.Mode)
}

// DeleteBotComputerProfile 对应 `DELETE bots/{id}/computer/profile`（M45）：归还 Bot 的屏借用的 Profile。
func (s *Server) DeleteBotComputerProfile(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.botComputerProfile(w, r, id, "", "")
}

// botComputerProfile 切换 Bot 的屏的 Profile：协调层的错误按码映射，桌面服务的错误（profile_in_use 的体为
// ProfileInUseConflict）按 writeDesktopErr。
func (s *Server) botComputerProfile(w http.ResponseWriter, r *http.Request, botID, profileID string, mode apigen.BrowserProfileAccess) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.SetComputerProfile(r.Context(), botID, profileID, mode)
	if err != nil {
		if ce := (*coord.Error)(nil); errors.As(err, &ce) {
			writeCoordErr(w, r, err)
		} else {
			writeDesktopErr(w, r, err)
		}
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

func (s *Server) botComputer(w http.ResponseWriter, r *http.Request, botID string,
	op func(*coord.Service, context.Context, string) (apigen.AssistantComputer, error)) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := op(svc, r.Context(), botID)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
