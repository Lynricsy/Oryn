package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/links"
)

// LinksDeps 是项目关联接口的依赖（M53）。
type LinksDeps struct {
	Service *links.Service
}

func (s *Server) linksSvc(w http.ResponseWriter) (*links.Service, bool) {
	if s.Links == nil || s.Links.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "project links not configured")
		return nil, false
	}
	return s.Links.Service, true
}

// linkErrStatus 把关联错误码映射成 HTTP 状态。
var linkErrStatus = map[string]int{
	links.CodeNotFound:          http.StatusNotFound,
	links.CodeInvalid:           http.StatusBadRequest,
	links.CodeMountNameConflict: http.StatusConflict,
	links.CodeLimit:             http.StatusConflict,
}

func writeLinkErr(w http.ResponseWriter, r *http.Request, err error) {
	var le *links.Error
	if errors.As(err, &le) {
		status, ok := linkErrStatus[le.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		WriteError(w, status, le.Code, le.Message)
		return
	}
	writeErr(w, r, err)
}

// ListProjectLinks 对应 `GET projects/{id}/links`。
func (s *Server) ListProjectLinks(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.linksSvc(w)
	if !ok {
		return
	}
	list, by, err := svc.List(r.Context(), id)
	if err != nil {
		writeLinkErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ProjectLinkList{Links: list, LinkedBy: by})
}

// PutProjectLink 对应 `PUT projects/{id}/links/{linkedProjectId}`。
func (s *Server) PutProjectLink(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, linkedID apigen.ProjectID) {
	svc, ok := s.linksSvc(w)
	if !ok {
		return
	}
	var body apigen.PutProjectLinkRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	link, err := svc.Put(r.Context(), id, linkedID, body)
	if err != nil {
		writeLinkErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, link)
}

// DeleteProjectLink 对应 `DELETE projects/{id}/links/{linkedProjectId}`：只删这一个方向。
func (s *Server) DeleteProjectLink(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, linkedID apigen.ProjectID) {
	svc, ok := s.linksSvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id, linkedID); err != nil {
		writeLinkErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
