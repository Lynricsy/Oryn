package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 输入框草稿的跨设备同步：前端防抖保存当前内容，过期的保存存成冲突副本；消息发出时由 WS cmd 帧上的 orynDraft 认领清空。

// GetComposerDraft 对应 `GET /api/v1/threads/{id}/composer-draft`。
func (s *Server) GetComposerDraft(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if validDraftThread(w, id) {
		s.getComposerDraft(w, r, id)
	}
}

// ListSubagentSteers 对应 `GET threads/{id}/subagents/{subagentId}/steers`。
func (s *Server) ListSubagentSteers(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, subagentID string) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	list, err := svc.SubagentSteers(r.Context(), id, subagentID)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.SubagentSteerList{Steers: list})
}

// CloseSubagentSteer 对应 `DELETE threads/{id}/subagents/{subagentId}/steers/{key}?restore=`。
func (s *Server) CloseSubagentSteer(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, subagentID, key string, params apigen.CloseSubagentSteerParams) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if err := svc.CloseSubagentSteer(r.Context(), id, subagentID, key, params.Restore); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetHomeComposerDraft 读取首页草稿。
func (s *Server) GetHomeComposerDraft(w http.ResponseWriter, r *http.Request) {
	s.getComposerDraft(w, r, threads.HomeComposerID)
}

// 首页只能通过独立入口访问，不能把保留键当成线程 ID。
func validDraftThread(w http.ResponseWriter, id string) bool {
	if id == threads.HomeComposerID {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return false
	}
	return true
}

func (s *Server) getComposerDraft(w http.ResponseWriter, r *http.Request, id string) {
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
	if validDraftThread(w, id) {
		s.putComposerDraft(w, r, id)
	}
}

// PutHomeComposerDraft 保存首页草稿。
func (s *Server) PutHomeComposerDraft(w http.ResponseWriter, r *http.Request) {
	s.putComposerDraft(w, r, threads.HomeComposerID)
}

func (s *Server) putComposerDraft(w http.ResponseWriter, r *http.Request, id string) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerDraftInput
	if !decodeJSON(w, r, &in) {
		return
	}
	input := threads.ComposerDraftInput{BaseRev: in.BaseRev, Text: in.Text, State: in.State, Device: in.Device}
	if in.Replaces != nil {
		input.Replaces = *in.Replaces
	}
	res, err := svc.PutComposerDraft(r.Context(), id, input)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	out := apigen.ComposerDraftSaveResult{Saved: res.Saved, Draft: composerDraftAPI(res.Draft)}
	if res.ConflictID != "" {
		out.ConflictID = &res.ConflictID
	}
	WriteJSON(w, http.StatusOK, out)
}

// DeleteComposerConflict 对应 `DELETE /api/v1/threads/{id}/composer-draft/conflicts/{conflictId}`。
func (s *Server) DeleteComposerConflict(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, conflictID string) {
	if validDraftThread(w, id) {
		s.deleteComposerConflict(w, r, id, conflictID)
	}
}

// DismissWithheldRecall 对应 `DELETE /api/v1/threads/{id}/composer-draft/recalls/{recallKey}`。
func (s *Server) DismissWithheldRecall(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, recallKey string) {
	if !validDraftThread(w, id) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if err := svc.DismissRecall(r.Context(), id, recallKey); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteHomeComposerConflict 删除一份首页草稿冲突副本。
func (s *Server) DeleteHomeComposerConflict(w http.ResponseWriter, r *http.Request, conflictID string) {
	s.deleteComposerConflict(w, r, threads.HomeComposerID, conflictID)
}

func (s *Server) deleteComposerConflict(w http.ResponseWriter, r *http.Request, id, conflictID string) {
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
	out := apigen.ComposerDraft{Rev: d.Rev, Text: d.Text, State: d.State, UpdatedAt: d.UpdatedAt, Withheld: d.Withheld, Conflicts: []apigen.ComposerConflict{}}
	if d.Device != "" {
		out.Device = &d.Device
	}
	if d.SentDevice != "" {
		out.SentRev, out.SentDevice = &d.SentRev, &d.SentDevice
	}
	for _, c := range d.Conflicts {
		v := apigen.ComposerConflict{ID: c.ID, Device: c.Device, Text: c.Text, State: c.State, BaseRev: c.BaseRev, CreatedAt: c.CreatedAt}
		if c.Auto() {
			out.AutoCopies = append(out.AutoCopies, v)
		} else {
			out.Conflicts = append(out.Conflicts, v)
		}
	}
	return out
}

// WithholdComposerAttachments 对应 `POST /api/v1/threads/{id}/composer-draft/withheld`。
func (s *Server) WithholdComposerAttachments(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if validDraftThread(w, id) {
		s.setWithheld(w, r, id, false)
	}
}

// ReleaseComposerAttachments 对应 `POST /api/v1/threads/{id}/composer-draft/withheld/release`。
func (s *Server) ReleaseComposerAttachments(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if validDraftThread(w, id) {
		s.setWithheld(w, r, id, true)
	}
}

// WithholdHomeComposerAttachments 是首页输入框的登记。
func (s *Server) WithholdHomeComposerAttachments(w http.ResponseWriter, r *http.Request) {
	s.setWithheld(w, r, threads.HomeComposerID, false)
}

// ReleaseHomeComposerAttachments 是首页输入框的恢复。
func (s *Server) ReleaseHomeComposerAttachments(w http.ResponseWriter, r *http.Request) {
	s.setWithheld(w, r, threads.HomeComposerID, true)
}

func (s *Server) setWithheld(w http.ResponseWriter, r *http.Request, id string, release bool) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.WithheldAttachmentsInput
	if !decodeThreadBody(w, r, &in) {
		return
	}
	req := threads.WithheldInput{Refs: in.Refs, Marks: in.Marks, Device: in.Device, Release: release, Withdraw: release && in.Withdraw != nil && *in.Withdraw}
	if release && !req.Withdraw {
		if in.SeenRev == nil {
			WriteError(w, http.StatusBadRequest, threads.CodeInvalidComposerDraft, "seenRev is required to confirm an image")
			return
		}
		req.SeenRev = *in.SeenRev
	}
	out, err := svc.SetWithheld(r.Context(), id, req)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// RecordComposerDerivation 对应 `POST /api/v1/threads/{id}/composer-draft/derivations`。
func (s *Server) RecordComposerDerivation(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if validDraftThread(w, id) {
		s.recordDerivation(w, r, id)
	}
}

// RecordHomeComposerDerivation 是首页输入框的来源登记。
func (s *Server) RecordHomeComposerDerivation(w http.ResponseWriter, r *http.Request) {
	s.recordDerivation(w, r, threads.HomeComposerID)
}

func (s *Server) recordDerivation(w http.ResponseWriter, r *http.Request, id string) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.ComposerDerivationInput
	if !decodeThreadBody(w, r, &in) {
		return
	}
	req := threads.DerivationInput{
		Marks: in.Marks, Near: in.Near,
		Child: in.Child, Parents: in.Parents, Redacted: in.Redacted, Name: in.Name, SeenRev: in.SeenRev, Device: in.Device,
	}
	if in.Image != nil {
		req.Image = *in.Image
	}
	out, err := svc.RecordDerivation(r.Context(), id, req)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetComposerImageHistory 对应 `GET /api/v1/threads/{id}/composer-draft/image-history`。
func (s *Server) GetComposerImageHistory(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.GetComposerImageHistoryParams) {
	if validDraftThread(w, id) {
		s.imageHistory(w, r, id, params)
	}
}

// GetHomeComposerImageHistory 是首页输入框里的图。
func (s *Server) GetHomeComposerImageHistory(w http.ResponseWriter, r *http.Request, params apigen.GetHomeComposerImageHistoryParams) {
	s.imageHistory(w, r, threads.HomeComposerID, apigen.GetComposerImageHistoryParams(params))
}

func (s *Server) imageHistory(w http.ResponseWriter, r *http.Request, id string, params apigen.GetComposerImageHistoryParams) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	in := threads.ImageHistoryInput{Refs: params.Ref, Masked: params.Masked != nil && *params.Masked}
	if params.Image != nil {
		in.Image = *params.Image
	}
	out, err := svc.ImageHistory(r.Context(), id, in)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
