package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/cfgkeep"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// configCopies 取留底服务与线程；线程不存在时已写出 404。
func (s *Server) configCopies(w http.ResponseWriter, r *http.Request, id string) (*cfgkeep.Service, db.Thread, bool) {
	if s.ConfigCopies == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "config copies are not configured")
		return nil, db.Thread{}, false
	}
	th, err := s.Store.Reader().GetThread(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return nil, th, false
	}
	if err != nil {
		writeErr(w, r, err)
		return nil, th, false
	}
	return s.ConfigCopies, th, true
}

func writeConfigCopyErr(w http.ResponseWriter, r *http.Request, err error) {
	var he *cfgkeep.HiddenError
	switch {
	case errors.Is(err, cfgkeep.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "config copy not found")
	case errors.Is(err, cfgkeep.ErrSecretsUnavailable):
		WriteError(w, http.StatusServiceUnavailable, "secrets_unavailable", "stored secrets could not be loaded, so the content cannot be masked; try again later")
	case errors.Is(err, cfgkeep.ErrCopyUnreadable):
		WriteError(w, http.StatusConflict, "copy_unreadable", "this copy cannot be decrypted: the server's master key was lost or replaced")
	case errors.Is(err, secrets.ErrUnreadable):
		WriteError(w, http.StatusConflict, "secret_unreadable", "a stored secret cannot be decrypted, so the content cannot be masked; re-enter or delete that secret")
	case errors.Is(err, cfgkeep.ErrNoProject):
		WriteError(w, http.StatusConflict, "no_project", "this thread does not belong to a project")
	case errors.Is(err, cfgkeep.ErrChanged):
		WriteError(w, http.StatusConflict, "config_changed", "the target changed after the preview; nothing was written")
	case errors.Is(err, cfgkeep.ErrChangedSince):
		WriteError(w, http.StatusConflict, "config_changed_since", "the file was changed after it was applied; nothing was undone")
	case errors.Is(err, cfgkeep.ErrHasSecret):
		WriteError(w, http.StatusConflict, "config_has_secret", "the selected change contains a secret or something that looks like one; nothing was written")
	case errors.Is(err, cfgkeep.ErrBadChoice):
		WriteError(w, http.StatusBadRequest, "invalid_request", "the selection does not match the preview")
	case errors.As(err, &he):
		WriteError(w, http.StatusConflict, "copy_not_maskable", "the content cannot be masked: "+he.Reason)
	default:
		writeErr(w, r, err)
	}
}

// ListThreadConfigCopies 实现 GET /api/v1/threads/{id}/config-copies。
func (s *Server) ListThreadConfigCopies(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	out, err := svc.List(r.Context(), th)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// MarkThreadConfigCopiesSeen 实现 POST /api/v1/threads/{id}/config-copies/seen。
func (s *Server) MarkThreadConfigCopiesSeen(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	if err := svc.MarkSeen(r.Context(), th.ID); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetThreadConfigCopy 实现 GET /api/v1/threads/{id}/config-copies/{copyId}。
func (s *Server) GetThreadConfigCopy(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	out, err := svc.Content(r.Context(), th.ID, copyID)
	if err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusOK, out)
}

// DeleteThreadConfigCopy 实现 DELETE /api/v1/threads/{id}/config-copies/{copyId}。
func (s *Server) DeleteThreadConfigCopy(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), th.ID, copyID); err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DownloadThreadConfigCopy 实现 GET /api/v1/threads/{id}/config-copies/{copyId}/download。
func (s *Server) DownloadThreadConfigCopy(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath, params apigen.DownloadThreadConfigCopyParams) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	name, data, err := svc.File(r.Context(), th.ID, copyID, params.Original != nil && *params.Original)
	if err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", attachments.Disposition(attachments.SafeName(name)))
	h.Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// PreviewThreadConfigCopyApply 实现 GET /api/v1/threads/{id}/config-copies/{copyId}/apply。
func (s *Server) PreviewThreadConfigCopyApply(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath, params apigen.PreviewThreadConfigCopyApplyParams) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	out, err := svc.Preview(r.Context(), th, copyID, params.Target)
	if err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusOK, out)
}

// ApplyThreadConfigCopy 实现 POST /api/v1/threads/{id}/config-copies/{copyId}/apply。
func (s *Server) ApplyThreadConfigCopy(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath) {
	var req apigen.ConfigApplyRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	out, projectID, err := svc.Apply(r.Context(), th, copyID, req)
	if err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	s.ompConfigChanged(projectID)
	WriteJSON(w, http.StatusOK, out)
}

// PreviewUndoThreadConfigCopyApply 实现 GET /api/v1/threads/{id}/config-copies/{copyId}/apply/{applyId}。
func (s *Server) PreviewUndoThreadConfigCopyApply(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath, applyID string) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	out, err := svc.PreviewUndo(r.Context(), th.ID, copyID, applyID)
	if err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusOK, out)
}

// UndoThreadConfigCopyApply 实现 DELETE /api/v1/threads/{id}/config-copies/{copyId}/apply/{applyId}。
func (s *Server) UndoThreadConfigCopyApply(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath, applyID string) {
	s.undoConfigApply(w, r, id, copyID, applyID, nil)
}

// UndoThreadConfigCopyApplyPartly 实现 POST /api/v1/threads/{id}/config-copies/{copyId}/apply/{applyId}。
func (s *Server) UndoThreadConfigCopyApplyPartly(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, copyID apigen.ConfigCopyIDPath, applyID string) {
	var req apigen.ConfigUndoRequest
	if decodeJSON(w, r, &req) {
		s.undoConfigApply(w, r, id, copyID, applyID, &req)
	}
}

func (s *Server) undoConfigApply(w http.ResponseWriter, r *http.Request, id, copyID, applyID string, req *apigen.ConfigUndoRequest) {
	svc, th, ok := s.configCopies(w, r, id)
	if !ok {
		return
	}
	projectID, err := svc.Undo(r.Context(), th.ID, copyID, applyID, req)
	if err != nil {
		writeConfigCopyErr(w, r, err)
		return
	}
	s.ompConfigChanged(projectID)
	w.WriteHeader(http.StatusNoContent)
}
