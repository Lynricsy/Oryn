package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
)

func (s *Server) checksSvc(w http.ResponseWriter) (*crosscheck.Service, bool) {
	if s.Checks == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "check service not configured")
		return nil, false
	}
	return s.Checks, true
}

// writeCheckErr 写出换人查的错误：参数不对 → 400，现在不能查 → 409，其余按线程错误映射。
func writeCheckErr(w http.ResponseWriter, err error) {
	if e, ok := errors.AsType[*crosscheck.Error](err); ok {
		status := http.StatusConflict
		if e.Code == "invalid" {
			status = http.StatusBadRequest
		}
		WriteError(w, status, e.Code, e.Message)
		return
	}
	writeThreadErr(w, err)
}

// ListThreadChecks 对应 `GET threads/{id}/checks`。
func (s *Server) ListThreadChecks(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.checksSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), id)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ThreadCheckList{Checks: list})
}

// StartThreadCheck 对应 `POST threads/{id}/checks`。
func (s *Server) StartThreadCheck(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.checksSvc(w)
	if !ok {
		return
	}
	var body apigen.StartThreadCheckRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	p := crosscheck.StartParams{Model: body.Model}
	for _, f := range []struct {
		dst *string
		src *string
	}{{&p.Role, body.Role}, {&p.ThinkingLevel, body.ThinkingLevel}, {&p.Focus, body.Focus}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	c, err := svc.Start(r.Context(), id, p)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, c)
}

// CancelThreadCheck 对应 `POST threads/{id}/checks/{checkId}/cancel`。
func (s *Server) CancelThreadCheck(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, checkID string) {
	svc, ok := s.checksSvc(w)
	if !ok {
		return
	}
	c, err := svc.Cancel(r.Context(), id, checkID)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, c)
}
