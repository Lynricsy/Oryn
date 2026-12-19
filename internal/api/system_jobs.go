package api

import (
	"context"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// ListSystemJobs 对应 `GET automation/jobs`：系统后台作业总览（M55），按 研究 → 巡视 → 回顾 → 主人记忆 拼接。
// 只读；没装配的服务跳过它那一段。
func (s *Server) ListSystemJobs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var sources []func(context.Context) ([]apigen.SystemJob, error)
	if s.Research != nil && s.Research.Service != nil {
		sources = append(sources, s.Research.Service.Jobs)
	}
	if s.Patrol != nil && s.Patrol.Service != nil {
		sources = append(sources, s.Patrol.Service.Jobs)
	}
	if s.Recap != nil && s.Recap.Service != nil {
		sources = append(sources, s.Recap.Service.Jobs)
	}
	if s.OwnerMemory != nil && s.OwnerMemory.Service != nil {
		sources = append(sources, s.OwnerMemory.Service.Jobs)
	}
	out := apigen.SystemJobList{Jobs: []apigen.SystemJob{}}
	for _, jobs := range sources {
		js, err := jobs(ctx)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		out.Jobs = append(out.Jobs, js...)
	}
	WriteJSON(w, http.StatusOK, out)
}
