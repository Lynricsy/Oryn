package api

// composer.go：M47 输入框的常用语、习惯候选与反馈、输入设置。只有主人能用（apipolicy 对助手 deny）。

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/composer"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ComposerDeps 是输入框常用语与习惯接口的依赖。
type ComposerDeps struct {
	Service *composer.Service
}

func (s *Server) composerSvc(w http.ResponseWriter) (*composer.Service, bool) {
	if s.Composer == nil || s.Composer.Service == nil {
		WriteError(w, http.StatusNotImplemented, "composer_unavailable", "输入框常用语服务未装配")
		return nil, false
	}
	return s.Composer.Service, true
}

// writeComposerErr 把常用语与习惯的领域错误映射为 {code, message}，其余按通用映射。
func writeComposerErr(w http.ResponseWriter, r *http.Request, err error) {
	var ie *composer.InvalidError
	switch {
	case errors.As(err, &ie):
		WriteError(w, http.StatusBadRequest, "invalid_request", ie.Msg)
	case errors.Is(err, composer.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, composer.ErrThreadNotFound):
		WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, composer.ErrDuplicate):
		WriteError(w, http.StatusConflict, "phrase_exists", err.Error())
	case errors.Is(err, composer.ErrTooMany):
		WriteError(w, http.StatusConflict, "phrase_limit", err.Error())
	case errors.Is(err, composer.ErrNoOwner):
		WriteError(w, http.StatusConflict, "conflict", err.Error())
	default:
		writeErr(w, r, err)
	}
}

func composerPhrase(p db.ComposerPhrase) apigen.ComposerPhrase {
	return apigen.ComposerPhrase{ID: p.ID, Text: p.Text, Position: p.Position, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

func composerPhraseList(ps []db.ComposerPhrase) apigen.ComposerPhraseList {
	out := apigen.ComposerPhraseList{Phrases: make([]apigen.ComposerPhrase, 0, len(ps))}
	for _, p := range ps {
		out.Phrases = append(out.Phrases, composerPhrase(p))
	}
	return out
}

// GetComposerSettings 对应 `GET /api/v1/composer/settings`。
func (s *Server) GetComposerSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	v, err := svc.Settings(r.Context())
	if err != nil {
		writeComposerErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ComposerSettings{Learning: v.Learning, Phrases: v.Phrases})
}

// PutComposerSettings 对应 `PUT /api/v1/composer/settings`。
func (s *Server) PutComposerSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerSettings
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := svc.PutSettings(r.Context(), composer.Settings{Learning: in.Learning, Phrases: in.Phrases}); err != nil {
		writeComposerErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, in)
}

// ListComposerPhrases 对应 `GET /api/v1/composer/phrases`。
func (s *Server) ListComposerPhrases(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	ps, err := svc.Phrases(r.Context())
	if err != nil {
		writeComposerErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, composerPhraseList(ps))
}

// CreateComposerPhrase 对应 `POST /api/v1/composer/phrases`。
func (s *Server) CreateComposerPhrase(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerPhraseInput
	if !decodeJSON(w, r, &in) {
		return
	}
	p, err := svc.CreatePhrase(r.Context(), in.Text)
	if err != nil {
		writeComposerErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, composerPhrase(p))
}

// UpdateComposerPhrase 对应 `PATCH /api/v1/composer/phrases/{id}`。
func (s *Server) UpdateComposerPhrase(w http.ResponseWriter, r *http.Request, id string) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerPhraseInput
	if !decodeJSON(w, r, &in) {
		return
	}
	p, err := svc.UpdatePhrase(r.Context(), id, in.Text)
	if err != nil {
		writeComposerErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, composerPhrase(p))
}

// DeleteComposerPhrase 对应 `DELETE /api/v1/composer/phrases/{id}`。
func (s *Server) DeleteComposerPhrase(w http.ResponseWriter, r *http.Request, id string) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	if err := svc.DeletePhrase(r.Context(), id); err != nil {
		writeComposerErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ReorderComposerPhrases 对应 `PUT /api/v1/composer/phrases/order`。
func (s *Server) ReorderComposerPhrases(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerPhraseOrder
	if !decodeJSON(w, r, &in) {
		return
	}
	ps, err := svc.ReorderPhrases(r.Context(), in.Ids)
	if err != nil {
		writeComposerErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, composerPhraseList(ps))
}

// GetComposerSuggestions 对应 `GET /api/v1/composer/suggestions?threadId=`。
func (s *Server) GetComposerSuggestions(w http.ResponseWriter, r *http.Request, params apigen.GetComposerSuggestionsParams) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var threadID string
	if params.ThreadID != nil {
		threadID = *params.ThreadID
	}
	sg, err := svc.Suggestions(r.Context(), threadID)
	if err != nil {
		writeComposerErr(w, r, err)
		return
	}
	out := apigen.ComposerSuggestions{Phrases: sg.Phrases, Habits: make([]apigen.ComposerHabit, 0, len(sg.Habits))}
	if sg.Scope != "" {
		out.Scope = &sg.Scope
	}
	for _, h := range sg.Habits {
		out.Habits = append(out.Habits, apigen.ComposerHabit{Text: h.Text, Score: h.Score})
	}
	WriteJSON(w, http.StatusOK, out)
}

// MarkComposerShown 对应 `POST /api/v1/composer/shown`。
func (s *Server) MarkComposerShown(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerShownInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.ThreadID == "" {
		writeErr(w, r, errInvalid("threadId 必填"))
		return
	}
	if err := svc.Shown(r.Context(), in.ThreadID, in.Shown); err != nil {
		writeComposerErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PostComposerFeedback 对应 `POST /api/v1/composer/feedback`。
func (s *Server) PostComposerFeedback(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerFeedbackInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.ThreadID == "" {
		writeErr(w, r, errInvalid("threadId 必填"))
		return
	}
	if err := svc.Feedback(r.Context(), in.ThreadID, in.Accepted, in.Shown); err != nil {
		writeComposerErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ClearComposerHabits 对应 `DELETE /api/v1/composer/habits`。
func (s *Server) ClearComposerHabits(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.composerSvc(w)
	if !ok {
		return
	}
	if err := svc.ClearHabits(r.Context()); err != nil {
		writeComposerErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
