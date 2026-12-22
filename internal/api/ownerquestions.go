package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// ListOwnerQuestions 对应 `GET /api/v1/owner-questions`。
func (s *Server) ListOwnerQuestions(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	qs, err := svc.OwnerQuestions(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.OwnerQuestionList{Questions: qs})
}

// AnswerOwnerQuestion 对应 `POST /api/v1/owner-questions/{id}/answer`：只有主人本人能回答。
func (s *Server) AnswerOwnerQuestion(w http.ResponseWriter, r *http.Request, id apigen.OwnerQuestionIDPath) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var body apigen.OwnerQuestionAnswer
	if !decodeJSON(w, r, &body) {
		return
	}
	text := ""
	if body.Text != nil {
		text = *body.Text
	}
	if err := svc.AnswerQuestion(r.Context(), body.ThreadID, id, body.Selected, text); err != nil {
		writeCoordErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DismissOwnerQuestion 对应 `POST /api/v1/owner-questions/{id}/dismiss`：只有主人本人能忽略。
func (s *Server) DismissOwnerQuestion(w http.ResponseWriter, r *http.Request, id apigen.OwnerQuestionIDPath) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var body apigen.OwnerQuestionDismiss
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := svc.DismissQuestion(r.Context(), body.ThreadID, id); err != nil {
		writeCoordErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
