package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 输入框草稿的跨设备同步：前端防抖保存当前内容，过期的保存存成冲突副本；消息发出时由 WS cmd 帧上的 orynDraft 认领清空。

// GetComposerDraft 对应 `GET /api/v1/threads/{id}/composer-draft`。
func (s *Server) GetComposerDraft(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	d, err := svc.GetComposerDraft(r.Context(), id)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, composerDraftAPI(d))
}

// PutComposerDraft 对应 `PUT /api/v1/threads/{id}/composer-draft`。
func (s *Server) PutComposerDraft(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerDraftInput
	if !decodeJSON(w, r, &in) {
		return
	}
	saved, d, err := svc.PutComposerDraft(r.Context(), id, threads.ComposerDraftInput{BaseRev: in.BaseRev, Text: in.Text, State: in.State, Device: in.Device})
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ComposerDraftSaveResult{Saved: saved, Draft: composerDraftAPI(d)})
}

// DeleteComposerConflict 对应 `DELETE /api/v1/threads/{id}/composer-draft/conflicts/{conflictId}`。
func (s *Server) DeleteComposerConflict(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, conflictID string) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if err := svc.DeleteComposerConflict(r.Context(), id, conflictID); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func composerDraftAPI(d threads.ComposerDraft) apigen.ComposerDraft {
	out := apigen.ComposerDraft{Rev: d.Rev, Text: d.Text, State: d.State, UpdatedAt: d.UpdatedAt, Conflicts: make([]apigen.ComposerConflict, len(d.Conflicts))}
	if d.Device != "" {
		out.Device = &d.Device
	}
	for i, c := range d.Conflicts {
		out.Conflicts[i] = apigen.ComposerConflict{ID: c.ID, Device: c.Device, Text: c.Text, State: c.State, BaseRev: c.BaseRev, CreatedAt: c.CreatedAt}
	}
	return out
}
