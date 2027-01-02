package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/stats"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// ListOrbs 实现 GET /api/v1/orbs。
func (s *Server) ListOrbs(w http.ResponseWriter, r *http.Request, params apigen.ListOrbsParams) {
	ctx := r.Context()
	rows, err := s.Store.Reader().ListOrbs(ctx, params.IncludeDeleted)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	if params.State != nil {
		rows = slices.DeleteFunc(rows, func(o db.Orb) bool { return o.State != string(*params.State) })
	}
	ids := make([]string, len(rows))
	for i, o := range rows {
		ids[i] = o.ID
	}
	swaps, err := s.orbSwapStates(r, ids...)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	views, err := orbs.Views(ctx, s.Store.Reader(), rows)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	for i := range views {
		s.decorateOrb(r, &views[i], swaps)
	}
	WriteJSON(w, http.StatusOK, apigen.OrbList{Orbs: views})
}

// GetOrb 实现 GET /api/v1/orbs/{id}。
func (s *Server) GetOrb(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	s.writeOrb(w, r, id, http.StatusOK)
}

func (s *Server) writeOrb(w http.ResponseWriter, r *http.Request, id string, status int) {
	svc, ok := s.orbsSvc(w)
	if !ok {
		return
	}
	o, err := svc.Get(r.Context(), id)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	swaps, err := s.orbSwapStates(r, o.ID)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	v, err := orbs.View(r.Context(), s.Store.Reader(), o)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	s.decorateOrb(r, &v, swaps)
	WriteJSON(w, status, v)
}

// orbSwapStates 批量读取 orb 的 M37 搬迁状态（Orb.swap / Orb.rollback）；未配置线程服务时为空。
func (s *Server) orbSwapStates(r *http.Request, ids ...string) (map[string]threads.OrbSwapState, error) {
	if s.Threads == nil || s.Threads.Service == nil {
		return nil, nil
	}
	return s.Threads.Service.SwapStates(r.Context(), ids...)
}

// decorateOrb 用活动 link 的特性覆盖库中记录，并补上搬迁状态与预计回收时刻。
func (s *Server) decorateOrb(r *http.Request, v *apigen.Orb, swaps map[string]threads.OrbSwapState) {
	if s.Orbs != nil && s.Orbs.Service != nil {
		if f, ok := s.Orbs.Service.LiveFeatures(v.ID); ok {
			v.Features = f
		}
		v.Pressure = s.Orbs.Service.Pressure(v.ID)
		s.Orbs.Service.ApplyLink(v)
		v.Terminals = s.Orbs.Service.Terminals(v.ID)
	}
	threads.ApplySwapState(v, swaps[v.ID])
	if a := s.wsArchives(); a != nil {
		a.ApplyReclaim(r.Context(), v)
	}
}

// rejectManagedOrb 在 id 是有专属归属的 orb 时回 409 并返回 true：box 的 orb 回 orb_is_box（M23：启停与删除只经
// /api/v1/boxes）；沙箱回 orb_is_sandbox（M30：由创建它的线程或 /api/v1/sandboxes 管理）。
func rejectManagedOrb(w http.ResponseWriter, r *http.Request, svc *orbs.Service, id string) bool {
	o, err := svc.Get(r.Context(), id)
	switch {
	case err != nil:
		return false
	case o.Box == 1:
		WriteError(w, http.StatusConflict, "orb_is_box", "this orb is a box; use /api/v1/boxes")
		return true
	case orbs.IsSandbox(o):
		WriteError(w, http.StatusConflict, "orb_is_sandbox", "this orb is a sandbox; it is managed by the thread that created it")
		return true
	}
	return false
}

// PauseOrb 实现 POST /api/v1/orbs/{id}/pause。
func (s *Server) PauseOrb(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.orbsSvc(w)
	if !ok {
		return
	}
	if rejectManagedOrb(w, r, svc, id) {
		return
	}
	var req apigen.OrbPauseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Mode != apigen.Freeze && req.Mode != apigen.Stop {
		WriteError(w, http.StatusBadRequest, "invalid_request", "mode 必须是 freeze 或 stop")
		return
	}
	if err := svc.PauseByOwner(r.Context(), id, string(req.Mode)); err != nil {
		writeOrbErr(w, err)
		return
	}
	if req.Mode == apigen.Stop && s.Threads != nil && s.Threads.Service != nil {
		s.Threads.Service.ReconcileOwnerStop(id)
	}
	s.writeOrb(w, r, id, http.StatusAccepted)
}

// ResumeOrb 实现 POST /api/v1/orbs/{id}/resume。
func (s *Server) ResumeOrb(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.orbsSvc(w)
	if !ok {
		return
	}
	if rejectManagedOrb(w, r, svc, id) {
		return
	}
	if o, err := svc.Get(r.Context(), id); err == nil && orbs.IsRunner(o) {
		// runner 只能自己接入，没有可唤醒的环境
		writeOrbErr(w, orbs.ErrRunnerUnsupported)
		return
	}
	svc.TouchUser(r.Context(), id)
	if err := svc.Recheck(r.Context(), id); err != nil {
		writeOrbErr(w, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusAccepted)
}

// DeleteOrb 实现 DELETE /api/v1/orbs/{id}。
func (s *Server) DeleteOrb(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.orbsSvc(w)
	if !ok {
		return
	}
	if rejectManagedOrb(w, r, svc, id) {
		return
	}
	if err := svc.Delete(r.Context(), id); err != nil {
		writeOrbErr(w, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusAccepted)
}

// GetOrbMetrics 实现 GET /api/v1/orbs/{id}/metrics。
func (s *Server) GetOrbMetrics(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.GetOrbMetricsParams) {
	ctx := r.Context()
	if _, err := s.Store.Q.GetOrb(ctx, id); err != nil {
		writeOrbErr(w, orbs.ErrNotFound)
		return
	}
	step := 0
	if params.Step != nil {
		if *params.Step < 0 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "step 不能为负")
			return
		}
		step = *params.Step
	}
	from, to := stats.Window(params.From, params.To, time.Now())
	m, err := stats.Metrics(ctx, s.Store.Reader(), id, from, to, step)
	if err != nil {
		writeOrbErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, m)
}

// ProviderHello 实现 POST /provider/v1/hello（provider 自有 Bearer opv_…，由 jobs 校验）。
func (s *Server) ProviderHello(w http.ResponseWriter, r *http.Request) {
	if svc, ok := s.orbsSvc(w); ok {
		svc.Jobs().Hello(w, r)
	}
}

// ProviderClaimJob 实现 POST /provider/v1/jobs/claim。
func (s *Server) ProviderClaimJob(w http.ResponseWriter, r *http.Request) {
	if svc, ok := s.orbsSvc(w); ok {
		svc.Jobs().ClaimHTTP(w, r)
	}
}

// ProviderCompleteJob 实现 POST /provider/v1/jobs/{id}/complete。
func (s *Server) ProviderCompleteJob(w http.ResponseWriter, r *http.Request, id apigen.JobID) {
	if svc, ok := s.orbsSvc(w); ok {
		svc.Jobs().CompleteHTTP(w, r, id)
	}
}

// ProviderBye 实现 POST /provider/v1/bye。
func (s *Server) ProviderBye(w http.ResponseWriter, r *http.Request) {
	if svc, ok := s.orbsSvc(w); ok {
		svc.Jobs().Bye(w, r)
	}
}

// ProviderClaimFs 实现 POST /provider/v1/fs/claim。
func (s *Server) ProviderClaimFs(w http.ResponseWriter, r *http.Request) {
	if svc, ok := s.orbsSvc(w); ok {
		svc.Jobs().ClaimFsHTTP(w, r)
	}
}

// ProviderReplyFs 实现 POST /provider/v1/fs/{id}/reply。
func (s *Server) ProviderReplyFs(w http.ResponseWriter, r *http.Request, id string, params apigen.ProviderReplyFsParams) {
	if svc, ok := s.orbsSvc(w); ok {
		svc.Jobs().ReplyFsHTTP(w, r, id, params.XOrynStatus)
	}
}
