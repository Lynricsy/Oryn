package api

import (
	"net/http"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func (s *Server) GetQuotaRecoverySettings(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	WriteJSON(w, http.StatusOK, apigen.QuotaRecoverySettings{Enabled: svc.AutomaticRecovery()})
}

func (s *Server) PutQuotaRecoverySettings(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Enabled == nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "enabled")
		return
	}
	if err := svc.SetAutomaticRecovery(r.Context(), *in.Enabled); err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.QuotaRecoverySettings{Enabled: *in.Enabled})
}

func (s *Server) SelectRecoveryRole(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.RecoveryRoleRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	byRole := in.Role != nil && strings.TrimSpace(*in.Role) != "" && in.Provider == nil && in.ModelID == nil
	byModel := in.Role == nil && in.Provider != nil && strings.TrimSpace(*in.Provider) != "" && in.ModelID != nil && strings.TrimSpace(*in.ModelID) != ""
	if in.ID == "" || in.Revision < 1 || !byRole && !byModel {
		WriteError(w, http.StatusBadRequest, "invalid_request", "id,revision,role|provider+modelId")
		return
	}
	if err := svc.SelectRecoveryRole(r.Context(), id, in); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) RetryThreadRecovery(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.StopThreadRecoveryRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.ID == "" || in.Revision < 1 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "id,revision")
		return
	}
	if err := svc.RetryRecovery(r.Context(), id, in); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
