package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/todos"
)

// threadErrStatus 把线程服务的错误码映射为 HTTP 状态。
var threadErrStatus = map[string]int{
	threads.CodeRecoveryChanged:   http.StatusConflict,
	threads.CodeModelUnavailable:  http.StatusConflict,
	threads.CodeModelSwitchFailed: http.StatusBadGateway,
	threads.CodeModelStartFailed:  http.StatusBadGateway,
	threads.CodeRecoveryReplaced:  http.StatusConflict,
	threads.CodeRecoverySent:      http.StatusConflict,
	threads.CodeRecoveryGone:      http.StatusConflict,
	threads.CodeQuotaWaiting:      http.StatusConflict,
	"not_found":                   http.StatusNotFound,
	"attachment_not_found":        http.StatusNotFound,
	"invalid":                     http.StatusBadRequest,
	"invalid_frame":               http.StatusBadRequest,
	"orb_create_failed":           http.StatusBadRequest,
	"github_repo_unavailable":     http.StatusConflict,
	"github_org_restricted":       http.StatusConflict,
	"github_sso_required":         http.StatusConflict,
	"no_orb":                      http.StatusConflict,
	"orb_unavailable":             http.StatusConflict,
	"profile_not_found":           http.StatusNotFound,
	"profile_in_use":              http.StatusConflict,
	"queue_full":                  http.StatusTooManyRequests,
	"agent_error":                 http.StatusBadGateway,
	"timeout":                     http.StatusGatewayTimeout,
	// M9
	threads.CodeCoordinatorRestricted: http.StatusBadRequest,
	"coordinator_unavailable":         http.StatusConflict,
	"space_not_found":                 http.StatusNotFound,
	"space_thread":                    http.StatusConflict,
	"archived":                        http.StatusConflict,
	// M11a：把线程挂到预热池里的 orb 上
	threads.CodeOrbIsPooled: http.StatusConflict,
	// M11b：runner
	threads.CodeRunnerOffline:     http.StatusConflict,
	threads.CodeRunnerUnsupported: http.StatusConflict,
	threads.CodeDirNotServed:      http.StatusBadRequest,
	threads.CodeDirInUse:          http.StatusConflict,
	threads.CodeWorktreeFailed:    http.StatusBadRequest,
	threads.CodeWorktreeDirty:     http.StatusConflict,
	"conflict":                    http.StatusConflict,
	// M19：主线对话不能归档、标记已交付或删除
	threads.CodeMainConversation: http.StatusConflict,
	// M19：把线程挂到助手的电脑上
	threads.CodeOrbIsComputer: http.StatusConflict,
	// M23：box
	threads.CodeBoxStopped:     http.StatusConflict,
	threads.CodeBoxUnsupported: http.StatusConflict,
	threads.CodeOrbIsBox:       http.StatusConflict,
	threads.CodeOrbLost:        http.StatusConflict,
	// M37：orb 热换（swapOrb / cancelOrbSwap / rollbackOrbSwap 与搬迁期间的互斥）
	threads.CodeOrbSwapping:       http.StatusConflict,
	threads.CodeSwapUnsupported:   http.StatusBadRequest,
	threads.CodeNotMissing:        http.StatusConflict,
	threads.CodeSwapCrossProvider: http.StatusBadRequest,
	threads.CodeSwapSameType:      http.StatusBadRequest,
	threads.CodeSwapForkPending:   http.StatusConflict,
	// agent 换配置的申请
	threads.CodeResizePending:      http.StatusConflict,
	threads.CodeResizeNotPending:   http.StatusConflict,
	threads.CodeResizeOrbReplaced:  http.StatusConflict,
	threads.CodeResizeNotApplied:   http.StatusConflict,
	threads.CodeResizeBusy:         http.StatusConflict,
	threads.CodeSwapNotCancellable: http.StatusConflict,
	threads.CodeSwapNoRollback:     http.StatusConflict,
	// 写作块改稿
	"draft_not_found": http.StatusNotFound,
	"entry_not_found": http.StatusNotFound,
	// 输入框草稿同步
	threads.CodeDraftAlreadySent:         http.StatusConflict,
	threads.CodeDraftSendUnconfirmed:     http.StatusConflict,
	threads.CodeAttachmentWithheld:       http.StatusConflict,
	threads.CodeSteerNotFound:            http.StatusNotFound,
	threads.CodeSteerRead:                http.StatusConflict,
	threads.CodeSteerPending:             http.StatusConflict,
	threads.CodeWithheldChanged:          http.StatusConflict,
	threads.CodeInvalidComposerDraft:     http.StatusBadRequest,
	threads.CodeComposerConflictNotFound: http.StatusNotFound,
	threads.CodeRecallNotFound:           http.StatusNotFound,
	// M38：不可信线程要求 Agent GitHub 账号
	threads.CodeGithubAgentRequired: http.StatusConflict,
	// M39：工作区保存与恢复
	threads.CodeWorkspaceRestoring: http.StatusConflict,
	threads.CodeWorkspaceSaved:     http.StatusConflict,
	// M53：中途挂载关联仓库
	threads.CodeMountLimit:     http.StatusConflict,
	threads.CodeMountNameTaken: http.StatusConflict,
}

func writeThreadErr(w http.ResponseWriter, err error) {
	var te *threads.Error
	if errors.As(err, &te) {
		status, ok := threadErrStatus[te.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		if te.Body != nil {
			WriteJSON(w, status, te.Body)
			return
		}
		WriteError(w, status, te.Code, te.Message)
		return
	}
	writeInternalErr(w, "线程请求失败", err)
}

func (s *Server) threadsSvc(w http.ResponseWriter) (*threads.Service, bool) {
	if s.Threads == nil || s.Threads.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "threads service not configured")
		return nil, false
	}
	return s.Threads.Service, true
}

// ListThreads 对应 `GET threads?state=&project=&archived=&q=`。
func (s *Server) ListThreads(w http.ResponseWriter, r *http.Request, params apigen.ListThreadsParams) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	f := threads.ListFilter{Archived: params.Archived}
	if params.State != nil {
		f.State = string(*params.State)
	}
	if params.Project != nil {
		f.Project = *params.Project
	}
	if params.Q != nil {
		f.Q = *params.Q
	}
	if params.Kind != nil {
		if !params.Kind.Valid() {
			WriteError(w, http.StatusBadRequest, "invalid_request", "kind 须为 work / space / assistant / all")
			return
		}
		f.Kind = string(*params.Kind)
	}
	if params.Space != nil {
		f.Space = *params.Space
	}
	if params.OriginBot != nil {
		f.OriginBot = *params.OriginBot
	}
	if params.LinkedProject != nil {
		f.LinkedProject = *params.LinkedProject
	}
	list, err := svc.List(r.Context(), f)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ThreadList{Threads: list})
}

// CreateThread 对应 `POST threads`。
func (s *Server) CreateThread(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	// guided-goal 的空串表示从零开始访谈，须与缺少必填字段或 null 区分。
	var req struct {
		apigen.CreateThreadRequest
		Prompt *string `json:"prompt"`
	}
	if !decodeThreadBody(w, r, &req) {
		return
	}
	p := threads.CreateParams{
		Images: req.Images, Model: req.Model, Labels: req.Labels, Attachments: req.Attachments,
		BrowserProfileID: req.BrowserProfileID,
		HomeDraft:        req.HomeDraft,
	}
	if req.ProfileMode != nil {
		if !req.ProfileMode.Valid() {
			WriteError(w, http.StatusBadRequest, "invalid_request", "profileMode 须为 exclusive / readonly / takeover")
			return
		}
		p.ProfileMode = *req.ProfileMode
	}
	if req.ProjectID != nil {
		p.ProjectID = *req.ProjectID
	}
	// 省略（nil）= 项目的缺省挂载；`[]` = 不挂
	p.LinkedProjects = req.LinkedProjects
	if req.ThinkingLevel != nil {
		p.ThinkingLevel = *req.ThinkingLevel
	}
	if req.Role != nil {
		p.Role = *req.Role
	}
	if req.StartMode != nil {
		if !req.StartMode.Valid() {
			WriteError(w, http.StatusBadRequest, "invalid", "invalid startMode")
			return
		}
		p.StartMode = string(*req.StartMode)
	}
	if req.Prompt != nil {
		p.Prompt = *req.Prompt
	} else if p.StartMode == threads.StartModeGuidedGoal {
		WriteError(w, http.StatusBadRequest, "invalid_request", "prompt required; use an empty string to start without an initial goal")
		return
	}
	if req.Title != nil {
		p.Title = *req.Title
	}
	if req.SpaceID != nil && *req.SpaceID != "" {
		p.SpaceID = *req.SpaceID
		// 未给项目时取 Space 的项目
		if p.ProjectID == "" {
			sp, err := s.Store.Q.GetSpace(r.Context(), p.SpaceID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					WriteError(w, http.StatusNotFound, "space_not_found", "space not found")
					return
				}
				writeThreadErr(w, err)
				return
			}
			if sp.ProjectID != nil {
				p.ProjectID = *sp.ProjectID
			}
		}
	}
	if kind, _ := req.Executor.Discriminator(); kind != "" {
		v, err := req.Executor.ValueByDiscriminator()
		if err != nil {
			WriteError(w, http.StatusBadRequest, "invalid_request", "executor: "+err.Error())
			return
		}
		switch e := v.(type) {
		case apigen.ThreadExecutorNewOrb:
			if e.Provider != nil {
				if *e.Provider == orbs.HostProviderName {
					WriteError(w, http.StatusBadRequest, threads.CodeCoordinatorRestricted, "provider "+orbs.HostProviderName+" is reserved for coordinator conversations")
					return
				}
				p.Provider = *e.Provider
			}
			if e.Type != nil {
				p.Type = *e.Type
			}
		case apigen.ThreadExecutorOrb:
			if e.OrbID == "" {
				WriteError(w, http.StatusBadRequest, "invalid_request", "executor.orbId required")
				return
			}
			p.OrbID = e.OrbID
		case apigen.ThreadExecutorRunner:
			if e.RunnerID == "" || e.Dir == "" {
				WriteError(w, http.StatusBadRequest, "invalid_request", "executor.runnerId and executor.dir required")
				return
			}
			p.RunnerID, p.Dir = e.RunnerID, e.Dir
			if e.Worktree != nil {
				if e.Worktree.Name == "" {
					WriteError(w, http.StatusBadRequest, "invalid_request", "executor.worktree.name required")
					return
				}
				p.Worktree = e.Worktree.Name
			}
			p.ShareDir = e.ShareDir != nil && *e.ShareDir
		case apigen.ThreadExecutorBox:
			// M23：box 的 orb 与工作目录由服务端解析（停机、app 是否部署），客户端不给路径
			if e.BoxID == "" {
				WriteError(w, http.StatusBadRequest, "invalid_request", "executor.boxId required")
				return
			}
			bx, ok := s.boxesSvc(w)
			if !ok {
				return
			}
			app := ""
			if e.App != nil {
				app = *e.App
			}
			orbID, cwd, err := bx.ThreadTarget(r.Context(), e.BoxID, app)
			if err != nil {
				writeBoxErr(w, r, err)
				return
			}
			p.OrbID, p.Cwd = orbID, cwd
		}
	}
	// 从项目待办派发：先预检（不白建 orb），再在建线程的同一事务里把待办挂到新线程
	var td *todos.Service
	if req.TodoID != nil {
		if td, ok = s.todosSvc(w); !ok {
			return
		}
		if p.ProjectID == "" {
			WriteError(w, http.StatusBadRequest, "invalid_request", "todoId requires projectId")
			return
		}
		if err := td.CheckLinkable(r.Context(), p.ProjectID, *req.TodoID); err != nil {
			writeTodoErr(w, r, err)
			return
		}
		projectID, todoID := p.ProjectID, *req.TodoID
		p.InitTx = func(ctx context.Context, q *db.Queries, threadID string) error {
			return td.LinkTx(ctx, q, projectID, todoID, threadID)
		}
	}
	var checks *crosscheck.Service
	if req.Review != nil {
		if checks, ok = s.checksSvc(w); !ok {
			return
		}
		link := p.InitTx
		p.InitTx = func(ctx context.Context, q *db.Queries, threadID string) error {
			if link != nil {
				if err := link(ctx, q, threadID); err != nil {
					return err
				}
			}
			return checks.ReviewTx(ctx, q, threadID, *req.Review)
		}
	}
	t, err := svc.Create(r.Context(), p)
	if err != nil {
		writeCheckErr(w, err)
		return
	}
	if checks != nil {
		checks.Created(r.Context(), t.ID)
	}
	if td != nil {
		td.Notify(p.ProjectID)
	}
	WriteJSON(w, http.StatusCreated, apigen.ThreadEnvelope{Thread: t})
}

// maxThreadBody 是带内联图片的新建线程请求体上限。
const maxThreadBody = 16 << 20

func decodeThreadBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxThreadBody)).Decode(v); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "请求体不是有效 JSON: "+err.Error())
		return false
	}
	return true
}

// GetThread 对应 `GET threads/{id}`。
func (s *Server) GetThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	t, err := svc.Get(r.Context(), id)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, t)
}

// UpdateThread 对应 `PATCH threads/{id}`；改名同时向 agent 发 set_session_name。
func (s *Server) UpdateThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var p apigen.ThreadPatch
	if !decodeJSON(w, r, &p) {
		return
	}
	t, err := svc.Patch(r.Context(), id, p)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, t)
}

// ListLoginRecoveries 只向主人列出本次授权后待选择的任务。
func (s *Server) ListLoginRecoveries(w http.ResponseWriter, r *http.Request, params apigen.ListLoginRecoveriesParams) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if strings.TrimSpace(params.Provider) == "" {
		WriteError(w, 400, "invalid_request", "provider")
		return
	}
	out, err := svc.ListLoginRecoveries(r.Context(), params.Provider)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, 200, out)
}

func (s *Server) DecideLoginRecoveries(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var in apigen.LoginRecoveryDecision
	if !decodeJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Provider) == "" || !in.Action.Valid() || len(in.Items) == 0 {
		WriteError(w, 400, "invalid_request", "provider, action, items")
		return
	}
	seen := make(map[string]bool, len(in.Items))
	for _, item := range in.Items {
		if item.ThreadID == "" || item.ID == "" || item.Revision < 1 || seen[item.ThreadID] {
			WriteError(w, 400, "invalid_request", "items")
			return
		}
		seen[item.ThreadID] = true
	}
	out, err := svc.DecideLoginRecoveries(r.Context(), in)
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, 200, out)
}

// StopThreadRecovery 只撤销未发出的额度等待。
func (s *Server) StopThreadRecovery(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var p apigen.StopThreadRecoveryRequest
	if !decodeJSON(w, r, &p) {
		return
	}
	if p.ID == "" || p.Revision < 1 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "缺少有效的等待标识或版本")
		return
	}
	if err := svc.StopWaitingRecovery(r.Context(), id, p); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteThread 对应 `DELETE threads/{id}`。
func (s *Server) DeleteThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListThreadEntries 对应 `GET threads/{id}/entries?after=&before=&limit=`；after 与 before 互斥。
func (s *Server) ListThreadEntries(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.ListThreadEntriesParams) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if params.After != nil && params.Before != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "after and before are mutually exclusive")
		return
	}
	limit := 0
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 500 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit must be 1..500")
			return
		}
		limit = *params.Limit
	}
	var page threads.EntryPage
	var err error
	if params.Before != nil {
		page, err = svc.EntriesBefore(r.Context(), id, *params.Before, limit)
	} else {
		var after int64
		if params.After != nil {
			after = *params.After
		}
		page, err = svc.Entries(r.Context(), id, after, limit)
	}
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, page)
}

// ForkThread 对应 `POST threads/{id}/fork {entryId?, env}`。
func (s *Server) ForkThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	var req apigen.ForkThreadRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := svc.Fork(r.Context(), id, req.EntryID, string(req.Env))
	if err != nil {
		writeThreadErr(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apigen.ThreadEnvelope{Thread: t})
}

// WakeThread 对应 `POST threads/{id}/wake`（异步）。
func (s *Server) WakeThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	if err := svc.Wake(r.Context(), id); err != nil {
		writeThreadErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
