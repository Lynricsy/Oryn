package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// MountThreadLinkedRepo 对应 `POST threads/{id}/linked-repos`（M53）：主人在信息面板给线程的 orb 中途挂载主项目的一个关联仓库。
// 写入挂载（pending）后立即回 202，克隆在后台进行；该项目已挂载时回 200 与现有的挂载。
func (s *Server) MountThreadLinkedRepo(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var body apigen.MountLinkedRepoRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.ProjectID == "" {
		WriteError(w, http.StatusBadRequest, "invalid", "projectId is required")
		return
	}
	repo, added, err := svc.MountLinkedRepo(r.Context(), id, threads.LinkedMountRequest{ProjectID: body.ProjectID})
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	status := http.StatusOK
	if added {
		status = http.StatusAccepted
	}
	WriteJSON(w, status, repo)
}
