package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M37 orb 热换：POST / DELETE /api/v1/orbs/{id}/swap 与 POST /api/v1/orbs/{id}/swap/rollback（docs/plan-m37.md 第 5 节）。
// 状态机在 threads.Service（swap.go）；这里只解码、按调用方定 requestedBy 并转换响应，错误码经 threadErrStatus 映射。

// swapRequester 返回搬迁的发起方：全局助手经 oryn 工具调用时为 assistant，其余为 owner。
func swapRequester(r *http.Request) string {
	if p, ok := auth.FromContext(r.Context()); ok && p.Kind == auth.KindAssistant {
		return "assistant"
	}
	return "owner"
}

// SwapOrb 实现 POST /api/v1/orbs/{id}/swap：受理一次热换，搬迁在后台推进（202）。
func (s *Server) SwapOrb(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var req apigen.OrbSwapRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	in := threads.SwapRequest{OrbID: id, Type: req.Type, RequestedBy: swapRequester(r)}
	if req.Provider != nil {
		in.Provider = *req.Provider
	}
	v, err := svc.SwapOrb(r.Context(), in)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, threads.SwapToAPI(v))
}

// CancelOrbSwap 实现 DELETE /api/v1/orbs/{id}/swap：只在等待静止阶段可取消。
func (s *Server) CancelOrbSwap(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	v, err := svc.CancelSwap(r.Context(), id)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, threads.SwapToAPI(v))
}

// RollbackOrbSwap 实现 POST /api/v1/orbs/{id}/swap/rollback：把线程搬回保留的旧 orb（202）。
func (s *Server) RollbackOrbSwap(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	v, err := svc.RollbackSwap(r.Context(), id, swapRequester(r))
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, threads.SwapToAPI(v))
}

// RenewOrb 实现 POST /api/v1/orbs/{id}/renew：原来的机器不见了，在新环境继续（202）。
func (s *Server) RenewOrb(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	v, err := svc.RenewOrb(r.Context(), id, swapRequester(r))
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, threads.SwapToAPI(v))
}

// RestoreThreadWorkspace 实现 POST /api/v1/threads/{id}/workspace/restore（M39）：线程的 orb 已被回收时立即恢复工作区，
// 或重试失败的恢复；已有未结束的恢复时返回那一次（202）。线程有 orb → 409 conflict，没有可恢复的备份 → 409 no_orb。
func (s *Server) RestoreThreadWorkspace(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	v, err := svc.RestoreWorkspace(r.Context(), id, swapRequester(r))
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, threads.SwapToAPI(v))
}
