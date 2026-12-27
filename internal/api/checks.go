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

// GetThreadReview 对应 `GET threads/{id}/review`。
func (s *Server) GetThreadReview(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.checksSvc(w)
	if !ok {
		return
	}
	out, err := svc.Review(r.Context(), id)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutThreadReview 对应 `PUT threads/{id}/review`。
func (s *Server) PutThreadReview(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.checksSvc(w)
	if !ok {
		return
	}
	var body apigen.ThreadReviewSettings
	if !decodeJSON(w, r, &body) {
		return
	}
	out, err := svc.SetReview(r.Context(), id, body)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ActOnThreadReview 对应 `POST threads/{id}/review/action`。
func (s *Server) ActOnThreadReview(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.checksSvc(w)
	if !ok {
		return
	}
	var body apigen.ThreadReviewActionRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	out, err := svc.Act(r.Context(), id, body)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
