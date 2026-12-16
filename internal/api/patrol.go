package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/patrol"
)

// PatrolDeps 是 M49 巡视与建议接口的依赖。
type PatrolDeps struct {
	Service *patrol.Service
}

func (s *Server) patrolSvc(w http.ResponseWriter) (*patrol.Service, bool) {
	if s.Patrol == nil || s.Patrol.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "patrol not configured")
		return nil, false
	}
	return s.Patrol.Service, true
}

// patrolErrStatus 把巡视错误码映射成 HTTP 状态。
var patrolErrStatus = map[string]int{
	patrol.CodeNotFound: http.StatusNotFound,
	patrol.CodeResolved: http.StatusConflict,
	patrol.CodeOff:      http.StatusConflict,
	patrol.CodeArchived: http.StatusConflict,
}

func writePatrolErr(w http.ResponseWriter, r *http.Request, err error) {
	var pe *patrol.Error
	if errors.As(err, &pe) {
		status, ok := patrolErrStatus[pe.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		WriteError(w, status, pe.Code, pe.Message)
		return
	}
	writeErr(w, r, err)
}

// GetBotPatrol 对应 `GET bots/{id}/patrol`。
func (s *Server) GetBotPatrol(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.patrolSvc(w)
	if !ok {
		return
	}
	out, err := svc.Get(r.Context(), id)
	if err != nil {
		writePatrolErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutBotPatrol 对应 `PUT bots/{id}/patrol`：on 为 null 回到默认。
func (s *Server) PutBotPatrol(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.patrolSvc(w)
	if !ok {
		return
	}
	var in apigen.BotPatrolInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.Set(r.Context(), id, in.On)
	if err != nil {
		writePatrolErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutBotSuggestLimit 对应 `PUT bots/{id}/patrol/suggest-limit`：daily 为 null 回到默认。
func (s *Server) PutBotSuggestLimit(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.patrolSvc(w)
	if !ok {
		return
	}
	var in apigen.BotSuggestLimitInput
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.SetSuggestDaily(r.Context(), id, in.Daily)
	if err != nil {
		writePatrolErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// RunBotPatrol 对应 `POST bots/{id}/patrol/run`（现在看一眼）。
func (s *Server) RunBotPatrol(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.patrolSvc(w)
	if !ok {
		return
	}
	out, err := svc.RunNow(r.Context(), id)
	if err != nil {
		writePatrolErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// StartBotSuggestion 对应 `POST bots/{id}/suggestions/{sid}/start`。
func (s *Server) StartBotSuggestion(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, sid apigen.BotSuggestionIDPath) {
	s.resolveSuggestion(w, r, id, sid, (*patrol.Service).Start)
}

// DismissBotSuggestion 对应 `POST bots/{id}/suggestions/{sid}/dismiss`。
func (s *Server) DismissBotSuggestion(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, sid apigen.BotSuggestionIDPath) {
	s.resolveSuggestion(w, r, id, sid, (*patrol.Service).Dismiss)
}

func (s *Server) resolveSuggestion(w http.ResponseWriter, r *http.Request, id, sid string,
	fn func(*patrol.Service, context.Context, string, string) (apigen.BotSuggestion, error)) {
	svc, ok := s.patrolSvc(w)
	if !ok {
		return
	}
	out, err := fn(svc, r.Context(), id, sid)
	if err != nil {
		writePatrolErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
