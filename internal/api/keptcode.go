package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/keep"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func writeKeptCodeErr(w http.ResponseWriter, r *http.Request, err error) {
	var oe *orbs.OrbdError
	switch {
	case errors.Is(err, keep.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "no such copy")
	case errors.Is(err, keep.ErrNotRestorable):
		WriteError(w, http.StatusConflict, "not_restorable", "there is nothing to put back: this copy comes from the environment the thread is using, or its files were not kept")
	case errors.Is(err, keep.ErrBusy):
		WriteError(w, http.StatusConflict, "agent_working", "an agent is working in this environment; try again when it is done")
	case errors.Is(err, keep.ErrMissing):
		WriteError(w, http.StatusGone, "kept_content_missing", "this copy was saved, but its content is missing on the server")
	case errors.Is(err, orbs.ErrOrbdOutdated):
		WriteError(w, http.StatusConflict, "orbd_outdated", "the environment image is too old to put code back")
	case errors.Is(err, orbs.ErrOrbNotReady):
		WriteError(w, http.StatusServiceUnavailable, "orb_unavailable", "the environment is not connected")
	case errors.As(err, &oe) && oe.Status < 500:
		WriteError(w, oe.Status, oe.Code, oe.Message)
	case errors.As(err, &oe):
		WriteError(w, http.StatusBadGateway, "restore_failed", oe.Message)
	default:
		writeErr(w, r, err)
	}
}

// GetThreadKeptCode 实现 GET /api/v1/threads/{id}/kept-code。
func (s *Server) GetThreadKeptCode(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.sessionFiles(w, r, id)
	if !ok {
		return
	}
	th, err := s.Store.Reader().GetThread(r.Context(), id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out, err := svc.Code(r.Context(), th)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// DeleteThreadKeptCode 实现 DELETE /api/v1/threads/{id}/kept-code/{keptId}。
func (s *Server) DeleteThreadKeptCode(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, keptID apigen.KeptIDPath) {
	svc, ok := s.sessionFiles(w, r, id)
	if !ok {
		return
	}
	if err := svc.DeleteCode(r.Context(), id, keptID); err != nil {
		writeKeptCodeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RestoreThreadKeptCode 实现 POST /api/v1/threads/{id}/kept-code/{keptId}/restore。
func (s *Server) RestoreThreadKeptCode(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, keptID apigen.KeptIDPath) {
	svc, ok := s.sessionFiles(w, r, id)
	if !ok {
		return
	}
	var req apigen.RestoreThreadKeptCodeJSONBody
	if !decodeJSON(w, r, &req) {
		return
	}
	if !req.Mode.Valid() {
		WriteError(w, http.StatusBadRequest, "bad_request", "mode must be auto, in_place, branch or compare")
		return
	}
	th, err := s.Store.Reader().GetThread(r.Context(), id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	res, note, err := svc.RestoreCode(r.Context(), th, keptID, req.Mode)
	if err != nil {
		writeKeptCodeErr(w, r, err)
		return
	}
	if note != "" && s.Threads != nil {
		// 代码已经放回；说明没送到不影响结果，页面上同样写着放回了什么
		if _, err := s.Threads.Service.Deliver(r.Context(), id, threads.AutoMessage{Text: "[Oryn] " + note, Steer: true}, nil); err != nil {
			slog.Warn("api: 没能告诉 agent 代码已放回", "thread", id, "err", err)
		}
	}
	WriteJSON(w, http.StatusOK, res)
}

// projectKept 确认项目存在并取留存服务。
func (s *Server) projectKept(w http.ResponseWriter, r *http.Request, id string) (*keep.Service, bool) {
	if s.SessionFiles == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "kept code is not configured")
		return nil, false
	}
	if _, err := s.Store.Reader().GetProject(r.Context(), id); err != nil {
		writeErr(w, r, err)
		return nil, false
	}
	return s.SessionFiles, true
}

// GetProjectKeptCode 实现 GET /api/v1/projects/{id}/kept-code。
func (s *Server) GetProjectKeptCode(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.projectKept(w, r, id)
	if !ok {
		return
	}
	n, bytes, err := svc.ProjectCode(r.Context(), id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.KeptCodeUsage{Repos: n, Bytes: bytes})
}

// ListProjectKeptCode 实现 GET /api/v1/projects/{id}/kept-code/list。
func (s *Server) ListProjectKeptCode(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.projectKept(w, r, id)
	if !ok {
		return
	}
	out, err := svc.ProjectCodeList(r.Context(), id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// DeleteProjectKeptCode 实现 DELETE /api/v1/projects/{id}/kept-code。
func (s *Server) DeleteProjectKeptCode(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.projectKept(w, r, id)
	if !ok {
		return
	}
	if err := svc.DeleteProjectCode(r.Context(), id); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
