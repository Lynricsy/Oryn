package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M49 事项的 REST（主人专用；Bot 走 item_* 工具，见 coord/apipolicy.go）。视图、关闭守卫与给 Bot 的通知都在 coord。

// ListWorkItems 对应 `GET work-items`。
func (s *Server) ListWorkItems(w http.ResponseWriter, r *http.Request, params apigen.ListWorkItemsParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var (
		botID, status string
		limit         int
		cursor        int64
	)
	if params.BotID != nil {
		botID = *params.BotID
	}
	if params.Status != nil {
		status = string(*params.Status)
	}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 100 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit 须在 1–100 之间")
			return
		}
		limit = *params.Limit
	}
	if params.Cursor != nil {
		cursor = *params.Cursor
	}
	out, err := svc.ListWorkItems(r.Context(), botID, status, limit, cursor)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// CreateWorkItem 对应 `POST work-items`。
func (s *Server) CreateWorkItem(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var body apigen.WorkItemCreate
	if !decodeJSON(w, r, &body) {
		return
	}
	out, err := svc.CreateWorkItem(r.Context(), body)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, out)
}

// GetWorkItem 对应 `GET work-items/{ref}`。
func (s *Server) GetWorkItem(w http.ResponseWriter, r *http.Request, ref apigen.WorkItemRefPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.GetWorkItem(r.Context(), ref)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// UpdateWorkItem 对应 `PATCH work-items/{ref}`。
func (s *Server) UpdateWorkItem(w http.ResponseWriter, r *http.Request, ref apigen.WorkItemRefPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var body apigen.WorkItemPatch
	if !decodeJSON(w, r, &body) {
		return
	}
	out, err := svc.UpdateWorkItem(r.Context(), ref, body)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListWorkItemEvents 对应 `GET work-items/{ref}/events`。
func (s *Server) ListWorkItemEvents(w http.ResponseWriter, r *http.Request, ref apigen.WorkItemRefPath, params apigen.ListWorkItemEventsParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var (
		after int64
		limit int
	)
	if params.After != nil {
		after = *params.After
	}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 200 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit 须在 1–200 之间")
			return
		}
		limit = *params.Limit
	}
	out, err := svc.WorkItemEvents(r.Context(), ref, after, limit)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// CommentWorkItem 对应 `POST work-items/{ref}/comments`。
func (s *Server) CommentWorkItem(w http.ResponseWriter, r *http.Request, ref apigen.WorkItemRefPath) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var body apigen.WorkItemComment
	if !decodeJSON(w, r, &body) {
		return
	}
	out, err := svc.CommentWorkItem(r.Context(), ref, body.Text)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, out)
}
