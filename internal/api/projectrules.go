package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/rules"
)

func (s *Server) rulesSvc(w http.ResponseWriter) (*rules.Service, bool) {
	if s.Rules == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "project rules not configured")
		return nil, false
	}
	return s.Rules, true
}

// ruleErrStatus 把规矩错误码映射成 HTTP 状态。
var ruleErrStatus = map[string]int{
	rules.CodeNotFound:        http.StatusNotFound,
	rules.CodeInvalid:         http.StatusBadRequest,
	rules.CodeProjectArchived: http.StatusConflict,
	rules.CodeConflict:        http.StatusConflict,
	rules.CodeFull:            http.StatusConflict,
	rules.CodeLimit:           http.StatusConflict,
}

func writeRuleErr(w http.ResponseWriter, r *http.Request, err error) {
	var re *rules.Error
	if errors.As(err, &re) {
		WriteError(w, ruleErrStatus[re.Code], re.Code, re.Message)
		return
	}
	writeErr(w, r, err)
}

// ListProjectRules 对应 `GET projects/{id}/rules`。
func (s *Server) ListProjectRules(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.rulesSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), id)
	if err != nil {
		writeRuleErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, list)
}

// CreateProjectRule 对应 `POST projects/{id}/rules`。
func (s *Server) CreateProjectRule(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.rulesSvc(w)
	if !ok {
		return
	}
	var body apigen.ProjectRuleCreate
	if !decodeJSON(w, r, &body) {
		return
	}
	rule, err := svc.Create(r.Context(), id, body)
	if err != nil {
		writeRuleErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, rule)
}

// UpdateProjectRule 对应 `PATCH projects/{id}/rules/{ruleId}`。
func (s *Server) UpdateProjectRule(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, ruleID apigen.ProjectRuleIDPath) {
	svc, ok := s.rulesSvc(w)
	if !ok {
		return
	}
	var body apigen.ProjectRulePatch
	if !decodeJSON(w, r, &body) {
		return
	}
	rule, err := svc.Patch(r.Context(), id, ruleID, body)
	if err != nil {
		writeRuleErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, rule)
}

// DeleteProjectRule 对应 `DELETE projects/{id}/rules/{ruleId}`。
func (s *Server) DeleteProjectRule(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, ruleID apigen.ProjectRuleIDPath) {
	svc, ok := s.rulesSvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id, ruleID); err != nil {
		writeRuleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
