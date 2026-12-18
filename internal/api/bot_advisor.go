package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// GetBotAdvisor 对应 `GET bots/{id}/advisor`。
func (s *Server) GetBotAdvisor(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.BotAdvisor(r.Context(), id)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutBotAdvisor 对应 `PUT bots/{id}/advisor`：on 为 null 回到跟随全局。
func (s *Server) PutBotAdvisor(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.BotAdvisorInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.SetBotAdvisor(r.Context(), id, in.On)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
