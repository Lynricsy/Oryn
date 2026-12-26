package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// GetAssistantAttention 对应 `GET assistant/attention`（M48）：跨 Bot 的「等你的」与「接下来」（只读聚合）。
func (s *Server) GetAssistantAttention(w http.ResponseWriter, r *http.Request, params apigen.GetAssistantAttentionParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	botID := ""
	if params.BotID != nil {
		botID = *params.BotID
	}
	out, err := svc.Attention(r.Context(), botID)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	if botID == "" && s.DiskLow != nil {
		out.DiskLow = s.DiskLow()
	}
	WriteJSON(w, http.StatusOK, out)
}
