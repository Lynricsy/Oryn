package api

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/repos"
)

// ReposDeps 是项目仓库镜像接口（M24）的依赖。
type ReposDeps struct {
	Service *repos.Service
}

func (s *Server) reposSvc(w http.ResponseWriter) (*repos.Service, bool) {
	if s.Repos == nil || s.Repos.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "repos service not configured")
		return nil, false
	}
	return s.Repos.Service, true
}

// writeRepoErr 写出仓库服务的错误：*repos.Error 按其 Status / Code 原样输出，其余按通用映射。
func writeRepoErr(w http.ResponseWriter, r *http.Request, err error) {
	var re *repos.Error
	if errors.As(err, &re) {
		WriteError(w, re.Status, re.Code, re.Message)
		return
	}
	writeErr(w, r, err)
}

// GetProjectRepo 返回项目仓库镜像状态；未归档项目按需在后台克隆或拉取。
func (s *Server) GetProjectRepo(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	st, err := svc.Status(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

// SyncProjectRepo 立即在后台克隆或拉取项目仓库镜像（已归档项目也可以）。
func (s *Server) SyncProjectRepo(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	st, err := svc.Sync(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, st)
}

// ListProjectRepoRefs 列出项目仓库镜像的分支或标签。
func (s *Server) ListProjectRepoRefs(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.ListProjectRepoRefsParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Refs(r.Context(), id, params.Kind, deref(params.Cursor), params.Limit)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListProjectRepoCommits 列出项目仓库镜像上 ref 的提交。
func (s *Server) ListProjectRepoCommits(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.ListProjectRepoCommitsParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Commits(r.Context(), id, repos.CommitsQuery{
		Ref: deref(params.Ref), Path: deref(params.Path), Cursor: deref(params.Cursor), Limit: params.Limit,
		FirstParent: deref(params.FirstParent), Merge: deref(params.Merge), Q: deref(params.Q), Who: deref(params.Who), Stats: deref(params.Stats),
	})
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoCommit 返回项目仓库镜像里一个提交的详情。
func (s *Server) GetProjectRepoCommit(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, sha apigen.RepoShaPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Commit(r.Context(), id, sha)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoCommitAvatars 返回提交作者与共同作者对上的 GitHub 账号与头像（查不到时为空列表）。
func (s *Server) GetProjectRepoCommitAvatars(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, sha apigen.RepoShaPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.CommitAvatars(r.Context(), id, sha)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoCommitDiff 返回提交里一个文件的 diff。
func (s *Server) GetProjectRepoCommitDiff(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, sha apigen.RepoShaPath, params apigen.GetProjectRepoCommitDiffParams) {
	if !validGitDiffContext(w, params.Context) {
		return
	}
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	lines := 3
	if params.Context != nil {
		lines = *params.Context
	}
	out, err := svc.CommitDiff(r.Context(), id, sha, params.Path, deref(params.OldPath), lines)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoActivity 按天汇总项目仓库主线上的合入。
func (s *Server) GetProjectRepoActivity(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.GetProjectRepoActivityParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	loc, err := time.LoadLocation(params.Tz)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_timezone", "时区无效")
		return
	}
	out, err := svc.Activity(r.Context(), id, deref(params.Ref), deref(params.Who), loc)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoAnalysis 返回项目仓库主线上每次合入改了哪些文件。
func (s *Server) GetProjectRepoAnalysis(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Analysis(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoDelivery 返回项目仓库合入的 PR 各花了多久与检查的情况。
func (s *Server) GetProjectRepoDelivery(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.GetProjectRepoDeliveryParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Delivery(r.Context(), id, deref(params.Retry))
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoCounts 返回项目仓库的提交、分支与标签数。
func (s *Server) GetProjectRepoCounts(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Counts(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListProjectRepoBranches 列出项目仓库的分支与各自的状态。
func (s *Server) ListProjectRepoBranches(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.ListProjectRepoBranchesParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Branches(r.Context(), id, deref(params.Retry))
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoCleanup 现查能清理的分支。
func (s *Server) GetProjectRepoCleanup(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Cleanup(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// StartProjectRepoCleanup 在后台从 GitHub 上删掉主人选中的分支。
func (s *Server) StartProjectRepoCleanup(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	var in apigen.StartProjectRepoCleanupJSONRequestBody
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.StartCleanup(r.Context(), id, in)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, out)
}

// GetProjectRepoCleanupLog 列出清理过的分支与进行中的进度。
func (s *Server) GetProjectRepoCleanupLog(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.CleanupLog(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// RestoreProjectRepoBranch 重建一个清理掉的分支。
func (s *Server) RestoreProjectRepoBranch(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, itemID int64) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.RestoreBranch(r.Context(), id, itemID)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListProjectRepoTags 列出项目仓库的版本。
func (s *Server) ListProjectRepoTags(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Tags(r.Context(), id)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoReleaseNotes 返回一个标签的发布说明。
func (s *Server) GetProjectRepoReleaseNotes(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.GetProjectRepoReleaseNotesParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.ReleaseNotes(r.Context(), id, params.Tag, deref(params.Retry))
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// CompareProjectRepo 返回两个版本之间的合入与文件差异。
func (s *Server) CompareProjectRepo(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.CompareProjectRepoParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Compare(r.Context(), id, deref(params.From), deref(params.To))
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListProjectRepoPaths 列出项目仓库镜像在 ref 下全部文件的路径。
func (s *Server) ListProjectRepoPaths(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.ListProjectRepoPathsParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	out, err := svc.Paths(r.Context(), id, deref(params.Ref))
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoTree 返回项目仓库镜像在 ref 下的目录或文件。
func (s *Server) GetProjectRepoTree(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.GetProjectRepoTreeParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	lastCommits := params.LastCommits == nil || *params.LastCommits
	out, err := svc.Tree(r.Context(), id, deref(params.Ref), deref(params.Path), lastCommits)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetProjectRepoBlob 返回项目仓库镜像里一个文件的内容：ETag 是 blob oid；安全的栅格图片内联（download 时除外），其余附件下载。
// Git LFS 对象是本地文件时经 http.ServeContent（支持 Range），其余流式输出。
func (s *Server) GetProjectRepoBlob(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.GetProjectRepoBlobParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	b, err := svc.Blob(r.Context(), id, deref(params.Ref), params.Path, deref(params.IfNoneMatch), deref(params.Download))
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	h := w.Header()
	h.Set("ETag", `"`+b.OID+`"`)
	if b.Immutable {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "private, no-cache")
	}
	if b.NotModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if b.File != nil {
		defer b.File.Close()
	} else {
		defer b.Body.Close()
	}
	disp := "attachment"
	if b.Inline {
		disp = "inline"
	} else if v := mime.FormatMediaType("attachment", map[string]string{"filename": b.Name}); v != "" {
		disp = v
	}
	h.Set("Content-Type", b.ContentType)
	h.Set("Content-Disposition", disp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	if b.File != nil {
		http.ServeContent(w, r, "", time.Time{}, b.File)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(b.Size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, b.Body); err != nil {
		// 头已发出：中止连接，让客户端把这次下载当作失败而不是收到半截内容
		slog.Warn("输出项目仓库文件", "project", id, "path", params.Path, "err", err)
		panic(http.ErrAbortHandler)
	}
}
