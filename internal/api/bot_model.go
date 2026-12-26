package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// GetBotModel 对应 `GET bots/{id}/model`。
func (s *Server) GetBotModel(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.BotModel(r.Context(), id)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutBotModel 对应 `PUT bots/{id}/model`：model 为 null 回到跟随通用设置。
func (s *Server) PutBotModel(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.BotModelInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.SetBotModel(r.Context(), id, in.Model)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
