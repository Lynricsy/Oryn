package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/recap"
)

// RecapDeps 是 M54 每日回顾接口的依赖。
type RecapDeps struct {
	Service *recap.Service
}

func (s *Server) recapSvc(w http.ResponseWriter) (*recap.Service, bool) {
	if s.Recap == nil || s.Recap.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "daily recap not configured")
		return nil, false
	}
	return s.Recap.Service, true
}

// recapErrStatus 把回顾错误码映射成 HTTP 状态（其余带码的错误是 400）。
var recapErrStatus = map[string]int{
	recap.CodeNotFound: http.StatusNotFound,
	recap.CodeArchived: http.StatusConflict,
}

func writeRecapErr(w http.ResponseWriter, r *http.Request, err error) {
	var re *recap.Error
	if errors.As(err, &re) {
		status, ok := recapErrStatus[re.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		WriteError(w, status, re.Code, re.Message)
		return
	}
	writeErr(w, r, err)
}

// GetBotRecap 对应 `GET bots/{id}/recap`。
func (s *Server) GetBotRecap(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.recapSvc(w)
	if !ok {
		return
	}
	out, err := svc.Get(r.Context(), id)
	if err != nil {
		writeRecapErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutBotRecap 对应 `PUT bots/{id}/recap`。
func (s *Server) PutBotRecap(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.recapSvc(w)
	if !ok {
		return
	}
	var in apigen.BotRecapInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.Put(r.Context(), id, in)
	if err != nil {
		writeRecapErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// RunBotRecap 对应 `POST bots/{id}/recap/run`（现在回顾一次）。
func (s *Server) RunBotRecap(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.recapSvc(w)
	if !ok {
		return
	}
	out, err := svc.RunNow(r.Context(), id)
	if err != nil {
		writeRecapErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
