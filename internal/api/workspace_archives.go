package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// WorkspaceArchivesDeps 是工作区归档（M39，docs/plan-m39.md 第 9 节）的依赖。
type WorkspaceArchivesDeps struct {
	Service *wsarchive.Service
}

// wsArchives 返回归档服务；未配置时为 nil。
func (s *Server) wsArchives() *wsarchive.Service {
	if s.WorkspaceArchives == nil {
		return nil
	}
	return s.WorkspaceArchives.Service
}

// GetWorkspaceArchiveUsage 实现 GET /api/v1/workspace-archives/usage：归档的个数与字节、总量上限、等待回收的 orb 数与
// 最近的失败（含回收在写归档之前的跳过，它们没有 archiveId）。
func (s *Server) GetWorkspaceArchiveUsage(w http.ResponseWriter, r *http.Request) {
	svc := s.wsArchives()
	if svc == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "workspace archives not configured")
		return
	}
	u, err := svc.Usage(r.Context())
	if err != nil {
		writeInternalErr(w, "读取工作区归档用量失败", err)
		return
	}
	WriteJSON(w, http.StatusOK, workspaceArchiveUsage(u))
}

// workspaceArchiveUsage 把 wsarchive.Usage 转成 API 形态（空的 archiveId / error 省略）。
func workspaceArchiveUsage(u wsarchive.Usage) apigen.WorkspaceArchiveUsage {
	out := apigen.WorkspaceArchiveUsage{
		Count: int(u.Count), TotalBytes: u.TotalBytes, LimitBytes: u.LimitBytes, Reclaimable: u.Reclaimable,
		LastFailures: make([]apigen.WorkspaceArchiveFailure, 0, len(u.LastFailures)),
	}
	for _, f := range u.LastFailures {
		v := apigen.WorkspaceArchiveFailure{
			OrbID: f.OrbID, Purpose: apigen.WorkspaceArchivePurpose(f.Purpose), ErrorCode: f.Code, At: f.At,
		}
		if f.ArchiveID != "" {
			v.ArchiveID = &f.ArchiveID
		}
		if f.Error != "" {
			v.Error = &f.Error
		}
		if f.ThreadID != "" {
			v.ThreadID, v.ThreadTitle = &f.ThreadID, new(store.DisplayTitle(f.ThreadTitle))
		}
		if r := f.Report; r != nil {
			v.Issues, v.IssueCount, v.Bytes = r.Issues, &r.IssueCount, &r.Bytes
		}
		out.LastFailures = append(out.LastFailures, v)
	}
	return out
}
