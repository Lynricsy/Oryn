package api

import (
	"errors"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/github"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// GitHubDeps 是 GitHub 集成接口（M14）的依赖。
type GitHubDeps struct {
	Service *github.Service
}

func (s *Server) githubSvc(w http.ResponseWriter) (*github.Service, bool) {
	if s.GitHub == nil || s.GitHub.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "github service not configured")
		return nil, false
	}
	return s.GitHub.Service, true
}

// githubStatus 把 *github.Error 映射为 HTTP 状态；不是 *github.Error 时返回 0。
func githubStatus(err error) (int, string, string) {
	var ge *github.Error
	if !errors.As(err, &ge) {
		return 0, "", ""
	}
	if ge.Status != 0 {
		return ge.Status, ge.Code, ge.Message
	}
	switch ge.Code {
	case "conflict", "github_identity_required", "github_agent_required", "github_not_configured", "github_not_bound":
		return http.StatusConflict, ge.Code, ge.Message
	case "invalid_request", "state_invalid":
		return http.StatusBadRequest, ge.Code, ge.Message
	case "not_found":
		return http.StatusNotFound, ge.Code, ge.Message
	}
	return http.StatusBadGateway, "github_upstream", ge.Error()
}

// writeGitHubErr 写出 GitHub 服务的错误：领域错误按码映射，上游故障回 502 github_upstream，其余按通用映射。
func writeGitHubErr(w http.ResponseWriter, r *http.Request, err error) {
	if status, code, msg := githubStatus(err); status != 0 {
		WriteError(w, status, code, msg)
		return
	}
	if github.IsUpstream(err) {
		WriteError(w, http.StatusBadGateway, "github_upstream", err.Error())
		return
	}
	writeErr(w, r, err)
}

// githubErrCode 是公开回调重定向时带回设置页的错误码。
func githubErrCode(err error) string {
	var ge *github.Error
	switch {
	case errors.As(err, &ge):
		return ge.Code
	case github.IsUpstream(err):
		return "github_upstream"
	}
	return "internal"
}

// GetGitHubStatus 对应 `GET /api/v1/github`。
func (s *Server) GetGitHubStatus(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	st, err := svc.Status(r.Context())
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

// writeGitHubStatus 在变更成功后回当前状态。
func (s *Server) writeGitHubStatus(w http.ResponseWriter, r *http.Request, svc *github.Service) {
	st, err := svc.Status(r.Context())
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

// SetGitHubOAuthApp 对应 `PUT /api/v1/github/oauth-app`。
func (s *Server) SetGitHubOAuthApp(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	var req apigen.GitHubOAuthAppInput
	if !decodeJSON(w, r, &req) {
		return
	}
	var secret, base string
	if req.ClientSecret != nil {
		secret = *req.ClientSecret
	}
	if req.WebhookBase != nil {
		base = *req.WebhookBase
	}
	if err := svc.SetOAuthApp(r.Context(), req.ClientID, secret, base); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	s.writeGitHubStatus(w, r, svc)
}

// DeleteGitHubOAuthApp 对应 `DELETE /api/v1/github/oauth-app`。
func (s *Server) DeleteGitHubOAuthApp(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	if err := svc.DeleteOAuthApp(r.Context()); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListGitHubHooks 对应 `GET /api/v1/github/hooks`：Oryn 管理的仓库 hook 及其状态。
func (s *Server) ListGitHubHooks(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	hooks, err := svc.Hooks(r.Context())
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.GitHubHookList{Hooks: hooks})
}

// ListGitHubAudit 对应 `GET /api/v1/github/audit`：写操作审计，按线程 / 仓库过滤，以 id 游标 `before` 分页。
func (s *Server) ListGitHubAudit(w http.ResponseWriter, r *http.Request, params apigen.ListGitHubAuditParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	var q github.AuditQuery
	if params.Thread != nil {
		q.ThreadID = *params.Thread
	}
	if params.Repo != nil {
		q.Repo = *params.Repo
	}
	if params.Before != nil {
		if *params.Before < 1 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "before must be positive")
			return
		}
		q.Before = *params.Before
	}
	if params.Limit != nil {
		if *params.Limit < 1 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 200")
			return
		}
		q.Limit = *params.Limit
	}
	list, err := svc.Audit(r.Context(), q)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, list)
}

// ReplayGitHubDelivery 对应 `POST /api/v1/github/deliveries/{guid}/replay`：重放 7 天内已结束的投递。
func (s *Server) ReplayGitHubDelivery(w http.ResponseWriter, r *http.Request, guid string) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	if err := svc.ReplayDelivery(r.Context(), guid); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// ListGitHubPresets 对应 `GET /api/v1/github/presets`：robomp 的三个触发规则预设（随版本固定）。
func (s *Server) ListGitHubPresets(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.githubSvc(w); !ok {
		return
	}
	WriteJSON(w, http.StatusOK, apigen.GitHubPresetList{Presets: github.Presets()})
}

// AuthorizeGitHubIdentity 对应 `POST /api/v1/github/identities/{slot}/authorize`。
func (s *Server) AuthorizeGitHubIdentity(w http.ResponseWriter, r *http.Request, slot apigen.GitHubIdentitySlotPath) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	u, err := svc.BeginAuthorize(r.Context(), string(slot))
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.GitHubRedirect{URL: u})
}

// DeleteGitHubIdentity 对应 `DELETE /api/v1/github/identities/{slot}`。
func (s *Server) DeleteGitHubIdentity(w http.ResponseWriter, r *http.Request, slot apigen.GitHubIdentitySlotPath) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	if err := svc.Disconnect(r.Context(), string(slot)); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PutGitHubSettings 对应 `PUT /api/v1/github/settings`。
func (s *Server) PutGitHubSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	var req apigen.GitHubSettings
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := svc.SetAutomationIdentity(r.Context(), string(req.AutomationIdentity)); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	s.writeGitHubStatus(w, r, svc)
}

// ListGitHubRepos 对应 `GET /api/v1/github/repos`：「我的账号」可访问的仓库。
func (s *Server) ListGitHubRepos(w http.ResponseWriter, r *http.Request, params apigen.ListGitHubReposParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	q := ""
	if params.Q != nil {
		q = *params.Q
	}
	if utf8.RuneCountInString(q) > 100 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "q 不得超过 100 个字符")
		return
	}
	repos, err := svc.ListRepos(r.Context(), q)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.GitHubRepoList{Repos: repos})
}

// ListGitHubRefs 对应 `GET /api/v1/projects/{id}/github/refs`：输入框 `#` 引用的 issue / PR 候选。
func (s *Server) ListGitHubRefs(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath, params apigen.ListGitHubRefsParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	q := ""
	if params.Q != nil {
		q = *params.Q
	}
	if utf8.RuneCountInString(q) > 100 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "q 不得超过 100 个字符")
		return
	}
	refs, err := svc.ListRefs(r.Context(), id, q)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.GitHubRefList{Refs: refs})
}

// GetThreadPullDetail 对应 `GET /api/v1/threads/{id}/github/pulls/{number}`：关联 PR 的头提交、失败的检查与未解决的评审意见。
func (s *Server) GetThreadPullDetail(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, number apigen.GitHubNumberPath, params apigen.GetThreadPullDetailParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	d, err := svc.PullDetail(r.Context(), id, deref(params.Repo), int64(number))
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

// GetThreadPullJobLog 对应 `GET /api/v1/threads/{id}/github/pulls/{number}/jobs/{jobId}/log`：头提交上一个 Actions job 的日志末尾。
func (s *Server) GetThreadPullJobLog(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, number apigen.GitHubNumberPath, jobID int64, params apigen.GetThreadPullJobLogParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	l, err := svc.PullJobLog(r.Context(), id, deref(params.Repo), int64(number), jobID)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, l)
}

// PutThreadPull 对应 `PUT /api/v1/threads/{id}/github/pulls/{number}`：暂停或恢复关联 PR 的事件回流（可选 `repo` 指明仓库）。
func (s *Server) PutThreadPull(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, number apigen.GitHubNumberPath, params apigen.PutThreadPullParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	th, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var req apigen.ThreadPullPatch
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := svc.SetPullListening(r.Context(), id, deref(params.Repo), int64(number), req.Listening); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	s.writeThread(w, r, th, id)
}

// DeleteThreadPull 对应 `DELETE /api/v1/threads/{id}/github/pulls/{number}`：取消线程与 PR 的关联（可选 `repo` 指明仓库）。
func (s *Server) DeleteThreadPull(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, number apigen.GitHubNumberPath, params apigen.DeleteThreadPullParams) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	th, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if err := svc.UnlinkPull(r.Context(), id, deref(params.Repo), int64(number)); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	s.writeThread(w, r, th, id)
}

// writeThread 回线程的当前 API 形态。
func (s *Server) writeThread(w http.ResponseWriter, r *http.Request, th *threads.Service, id string) {
	t, err := th.Get(r.Context(), id)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, t)
}

// githubSettingsRedirect 302 回设置页的 GitHub 分区，query 为 key=value。
func (s *Server) githubSettingsRedirect(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, s.Config.PublicURL+"/settings/git?"+url.Values{key: {value}}.Encode(), http.StatusFound)
}

// FinishGitHubOAuth 对应公开的 `GET /api/v1/public/github/oauth/callback`。
func (s *Server) FinishGitHubOAuth(w http.ResponseWriter, r *http.Request, params apigen.FinishGitHubOAuthParams) {
	if !s.rateLimit(w, r, auth.LimitLogin) {
		return
	}
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	if params.Error != nil && *params.Error != "" {
		s.githubSettingsRedirect(w, r, "error", "access_denied")
		return
	}
	code, state := "", ""
	if params.Code != nil {
		code = *params.Code
	}
	if params.State != nil {
		state = *params.State
	}
	slot, err := svc.FinishAuthorize(r.Context(), code, state)
	if err != nil {
		s.githubSettingsRedirect(w, r, "error", githubErrCode(err))
		return
	}
	s.githubSettingsRedirect(w, r, "connected", slot)
}

// ReceiveGitHubWebhook 对应公开的 `POST /api/v1/public/github/webhook`：校验签名后受理投递，无响应体。
// 匿名入口必须先读体才能验签，所以读体之前依次：按声明长度拒绝超限、只凭请求头排除不存在的 hook、占用全局在途
// 字节与并发预算（满了立即 503，不读体；漏掉的投递由 hook 投递日志轮询补回），并给读体设期限。
func (s *Server) ReceiveGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	if r.ContentLength > github.WebhookMaxBody {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	target, code := svc.LookupWebhook(r.Context(), r.Header)
	if target == nil {
		w.WriteHeader(code)
		return
	}
	limit := r.ContentLength
	if limit < 0 {
		limit = github.WebhookMaxBody // 未声明长度（分块传输）按上限预占
	}
	release, ok := svc.ReserveWebhookBody(limit)
	if !ok {
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer release()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(github.WebhookReadTimeout))
	body, err := readBody(r, limit)
	if err != nil {
		if errors.Is(err, agentcfg.ErrTooLarge) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	w.WriteHeader(svc.AcceptWebhook(r.Context(), target, r.Header, body))
}

// ListGitHubTriggers 对应 `GET /api/v1/projects/{id}/github/triggers`。
func (s *Server) ListGitHubTriggers(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	list, err := svc.ListTriggers(r.Context(), id)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.GitHubTriggerList{Triggers: list})
}

// CreateGitHubTrigger 对应 `POST /api/v1/projects/{id}/github/triggers`。
func (s *Server) CreateGitHubTrigger(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	var req apigen.GitHubTriggerInput
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := svc.CreateTrigger(r.Context(), id, req)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, t)
}

// UpdateGitHubTrigger 对应 `PATCH /api/v1/github/triggers/{id}`。
func (s *Server) UpdateGitHubTrigger(w http.ResponseWriter, r *http.Request, id apigen.GitHubTriggerIDPath) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	var req apigen.GitHubTriggerPatch
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := svc.UpdateTrigger(r.Context(), id, req)
	if err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, t)
}

// DeleteGitHubTrigger 对应 `DELETE /api/v1/github/triggers/{id}`。
func (s *Server) DeleteGitHubTrigger(w http.ResponseWriter, r *http.Request, id apigen.GitHubTriggerIDPath) {
	svc, ok := s.githubSvc(w)
	if !ok {
		return
	}
	if err := svc.DeleteTrigger(r.Context(), id); err != nil {
		writeGitHubErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
