package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
)

// GetAssistantMain 对应 `GET assistant/main`：返回主 Bot 的主线对话，没有则创建（M19；M44 起是 getBotMain 的别名）。
func (s *Server) GetAssistantMain(w http.ResponseWriter, r *http.Request) {
	s.writeMain(w, r, bots.PrimaryID)
}

// GetBotMain 对应 `GET bots/{id}/main`：返回 Bot 的主线对话，没有则创建（M44）。
func (s *Server) GetBotMain(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.writeMain(w, r, id)
}

func (s *Server) writeMain(w http.ResponseWriter, r *http.Request, botID string) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	t, err := svc.EnsureMain(r.Context(), botID)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ThreadEnvelope{Thread: t})
}
