package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/refs"
)

// RefsDeps 是 M51 控制面引用解析（resolveThreadRefs）的依赖。
type RefsDeps struct {
	Service *refs.Service
}

// ResolveThreadRefs 对应 `POST threads/{id}/refs/resolve`：按该线程的可见性批量解析 agent 回复里的 `oryn://` 引用，
// 结果与请求按位置一一对应；不合法、不存在与无权的一律 unavailable（refs.Service.Resolve）。只给主人（全局助手按 read
// 经同一处理器）。超过 refs.MaxResolve 个、或单个超过 refs.MaxRefBytes 字节 → 400 invalid_request；线程不存在 → 404。
func (s *Server) ResolveThreadRefs(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if s.Refs == nil || s.Refs.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "refs service not configured")
		return
	}
	var body apigen.ThreadRefsResolveRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.Refs) > refs.MaxResolve {
		WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("at most %d refs per request", refs.MaxResolve))
		return
	}
	for i, ref := range body.Refs {
		if len(ref) > refs.MaxRefBytes {
			WriteError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("refs[%d] is longer than %d bytes", i, refs.MaxRefBytes))
			return
		}
	}
	out, err := s.Refs.Service.Resolve(r.Context(), id, body.Refs)
	if errors.Is(err, refs.ErrThreadNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ThreadRefsResolveResult{Refs: out})
}
