package api

import (
	"context"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/contentsearch"
)

// SearchOrbFiles 只搜索已就绪的工作区，不接受客户端覆盖后台语义。
func (s *Server) SearchOrbFiles(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, _ apigen.SearchOrbFilesParams) {
	s.proxyOrb(w, r, id, "/fs/search", orbProxyOpt{bg: true})
}

// SearchProjectFiles 搜索控制面已有的项目镜像，不连接 orb。
func (s *Server) SearchProjectFiles(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.SearchProjectFilesParams) {
	svc, ok := s.reposSvc(w)
	if !ok {
		return
	}
	opt, err := contentsearch.Parse(r.URL.Query())
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), contentsearch.Timeout)
	defer cancel()
	result, err := svc.Search(ctx, id, params.Commit, opt)
	switch {
	case ctx.Err() == context.Canceled:
		return
	case ctx.Err() == context.DeadlineExceeded:
		WriteError(w, http.StatusServiceUnavailable, "search_timeout", "搜索超时，请缩小搜索范围")
	case err != nil:
		writeRepoErr(w, r, err)
	default:
		w.Header().Set("Cache-Control", "no-store")
		WriteJSON(w, http.StatusOK, result)
	}
}
