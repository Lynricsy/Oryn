package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// DecideOrbResize 实现 POST /api/v1/orbs/{id}/resize/{resizeId}/decision：主人批准或拒绝 agent 换配置的申请。
func (s *Server) DecideOrbResize(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, resizeID apigen.OrbResizeID) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var req apigen.OrbResizeDecisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Decision != apigen.OrbResizeApprove && req.Decision != apigen.OrbResizeDecline {
		WriteError(w, http.StatusBadRequest, "invalid", "decision must be approve or decline")
		return
	}
	v, err := svc.DecideResize(r.Context(), id, resizeID, req.Decision == apigen.OrbResizeApprove)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, v)
}

// RestoreOrbResize 实现 POST /api/v1/orbs/{id}/resize/{resizeId}/restore：不等 orb 空闲，现在就恢复原来的配置。
func (s *Server) RestoreOrbResize(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, resizeID apigen.OrbResizeID) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	v, err := svc.RestoreResize(r.Context(), id, resizeID)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, v)
}
