package githubtest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strconv"
)

// mergedPulls 按 MergedPullPages 逐页回答已经合入的 PR。调用方持锁。
func (s *Server) mergedPulls(w http.ResponseWriter, vars map[string]any) {
	after, _ := vars["after"].(string)
	page, _ := strconv.Atoi(after)
	nodes := json.RawMessage("[]")
	if page < len(s.MergedPullPages) {
		nodes = json.RawMessage(s.MergedPullPages[page])
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequests": map[string]any{
		"pageInfo": map[string]any{"hasNextPage": page+1 < len(s.MergedPullPages), "endCursor": strconv.Itoa(page + 1)},
		"nodes":    nodes,
	}}}})
}

// rawRuns 在设了 RunPages 时按页回答，返回是否已经回答。调用方持锁。
func (s *Server) rawRuns(w http.ResponseWriter, r *http.Request) bool {
	if s.RunPages == nil {
		return false
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	runs := json.RawMessage("[]")
	if page >= 1 && page <= len(s.RunPages) {
		runs = json.RawMessage(s.RunPages[page-1])
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflow_runs": runs})
	return true
}

// rawJobs 在设了 RunJobs 时回答一次运行的各项检查，返回是否已经回答。调用方持锁。
func (s *Server) rawJobs(w http.ResponseWriter, r *http.Request) bool {
	if s.RunJobs == nil {
		return false
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": json.RawMessage(cmp.Or(s.RunJobs[r.PathValue("id")], "[]"))})
	return true
}
