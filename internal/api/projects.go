package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// projectJSON 把项目行转成 API 视图；hook 是项目所绑仓库的 github_hooks 行，wh 是托管项目的推送后 Webhook 行
// （没有为 nil）。
func (s *Server) projectJSON(p db.Project, hook *db.GithubHook, wh *db.ProjectWebhook) apigen.Project {
	out := apigen.Project{
		ID: p.ID, Name: p.Name, Description: p.Description, RepoURL: p.RepoUrl, BaseBranch: p.BaseBranch,
		DefaultProvider: p.DefaultProvider, DefaultOrbType: p.DefaultOrbType,
		SetupScript: p.SetupScript, ResumeScript: p.ResumeScript, ShallowClone: p.ShallowClone,
		Color: p.Color, Icon: p.Icon, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, ArchivedAt: p.ArchivedAt,
		DefaultBrowserProfileID: p.DefaultBrowserProfileID, Snapshots: p.Snapshots, KeepUnpushed: p.KeepUnpushed, WarmOrbs: int(p.WarmOrbs),
		UntrustedCredentials: untrustedCredentialsJSON(p.UntrustedCredentials), AgentAutoResume: p.AgentAutoResume,
	}
	if id := gitIdentityJSON(p.GitAuthorName, p.GitAuthorEmail); id != nil {
		out.GitAuthorName, out.GitAuthorEmail = &id.Name, &id.Email
	}
	out.Github = github.ProjectGitHubAPI(p, hook)
	out.GithubGates = orbs.ParseGitHubGates(p.GithubGates)
	if p.Hosted {
		out.Hosted = new(true)
		out.CloneURL = new(orbs.HostedCloneURL(s.Config.PublicURL, p.ID))
		if wh != nil {
			out.Webhook = webhookJSON(*wh)
		}
	}
	return out
}

// untrustedCredentialsJSON 把 projects.untrusted_credentials 转成 API 视图（解析失败按空白名单，同 setup）；恒为非 nil。
func untrustedCredentialsJSON(raw string) []apigen.UntrustedCredential {
	list := orbs.ParseUntrustedCredentials(raw)
	out := make([]apigen.UntrustedCredential, 0, len(list))
	for _, c := range list {
		out = append(out, apigen.UntrustedCredential{Kind: apigen.UntrustedCredentialKind(c.Kind), Name: c.Name})
	}
	return out
}

// encodeUntrustedCredentials 校验并规整 ProjectPatch.untrustedCredentials（M38），返回要存的 JSON。
func encodeUntrustedCredentials(in []apigen.UntrustedCredential) (string, error) {
	list := make([]orbs.UntrustedCredential, 0, len(in))
	for _, c := range in {
		list = append(list, orbs.UntrustedCredential{Kind: string(c.Kind), Name: c.Name})
	}
	raw, err := orbs.EncodeUntrustedCredentials(list)
	if err != nil {
		return "", errInvalid(err.Error())
	}
	return raw, nil
}

// writeProject 以 status 写出单个项目的 API 视图。
func (s *Server) writeProject(w http.ResponseWriter, r *http.Request, status int, p db.Project) {
	v, err := s.projectView(r.Context(), p)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, status, v)
}

// projectView 是单个项目的 API 视图：已绑定时至多查一次所绑仓库的 hook 行，托管项目再查一次 Webhook 行。
func (s *Server) projectView(ctx context.Context, p db.Project) (apigen.Project, error) {
	var hook *db.GithubHook
	if p.GithubRepoID != nil {
		h, err := s.Store.Q.GetGithubHook(ctx, *p.GithubRepoID)
		if err == nil {
			hook = &h
		} else if !errors.Is(err, sql.ErrNoRows) {
			return apigen.Project{}, err
		}
	}
	var wh *db.ProjectWebhook
	if p.Hosted {
		h, err := s.Store.Q.GetProjectWebhook(ctx, p.ID)
		if err == nil {
			wh = &h
		} else if !errors.Is(err, sql.ErrNoRows) {
			return apigen.Project{}, err
		}
	}
	return s.projectJSON(p, hook, wh), nil
}

func sameOptStr(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func validProjectName(name string) bool {
	n := utf8.RuneCountInString(name)
	return n >= 1 && n <= 100
}

// projectIcon 校验项目图标：nil 或空串 → nil（未设置 / 清除）；否则须是单个字形且不超过 16 字节。
func projectIcon(v *string) (*string, error) {
	icon, ok := glyph.ParseIcon(v)
	if !ok {
		return nil, errInvalid("icon 须是单个字形（≤16 字节）")
	}
	return icon, nil
}

// projectDescription 校验项目描述：nil 或空白 → nil（未设置 / 清除）；否则 trim 后至多 200 个字符。
// 服务端没有挂请求校验中间件，maxLength 只能在这里检查。
func projectDescription(v *string) (*string, error) {
	d := optStr(v)
	if d != nil && utf8.RuneCountInString(*d) > 200 {
		return nil, errInvalid("description 至多 200 个字符")
	}
	return d, nil
}

// checkBrowserProfile 校验 defaultBrowserProfileId：nil 或空串 → nil（不设 / 清除）；否则须是已存在的 Profile
// （404 profile_not_found）。
func (s *Server) checkBrowserProfile(ctx context.Context, id *string) (*string, error) {
	v := optStr(id)
	if v == nil {
		return nil, nil
	}
	if _, err := s.Store.Q.GetBrowserProfile(ctx, *v); errors.Is(err, sql.ErrNoRows) {
		return nil, &statusError{http.StatusNotFound, "profile_not_found", "浏览器 Profile 不存在"}
	} else if err != nil {
		return nil, err
	}
	return v, nil
}

// checkProviderName 校验 defaultProvider 指向已存在的 provider。
func (s *Server) checkProviderName(ctx context.Context, name *string) error {
	if name == nil {
		return nil
	}
	if *name == orbs.HostProviderName {
		return errInvalid("provider " + *name + " 是协调宿主保留的内置 provider")
	}
	// runner 的 provider 行（M11b）不能新建 orb，不能作项目默认
	if p, err := s.Store.Q.GetProviderByName(ctx, *name); errors.Is(err, sql.ErrNoRows) || (err == nil && p.Driver == orbs.DriverRunner) {
		return errInvalid("provider " + *name + " 不存在")
	} else if err != nil {
		return err
	}
	return nil
}

// ListProjects 列出项目；缺省只返回未归档。
func (s *Server) ListProjects(w http.ResponseWriter, r *http.Request, params apigen.ListProjectsParams) {
	archived := false
	if params.Archived != nil {
		archived = *params.Archived
	}
	rows, err := s.Store.Q.ListProjects(r.Context(), &archived)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	// hook 行一次读全再按仓库 id 查，不逐项目查询
	var hooks map[int64]db.GithubHook
	if slices.ContainsFunc(rows, func(p db.Project) bool { return p.GithubRepoID != nil }) {
		all, err := s.Store.Q.ListGithubHooks(r.Context())
		if err != nil {
			writeErr(w, r, err)
			return
		}
		hooks = make(map[int64]db.GithubHook, len(all))
		for _, h := range all {
			hooks[h.RepoID] = h
		}
	}
	// 推送后 Webhook 行同样一次读全（只有托管项目才有）
	var webhooks map[string]db.ProjectWebhook
	if slices.ContainsFunc(rows, func(p db.Project) bool { return p.Hosted }) {
		all, err := s.Store.Q.ListProjectWebhooks(r.Context())
		if err != nil {
			writeErr(w, r, err)
			return
		}
		webhooks = make(map[string]db.ProjectWebhook, len(all))
		for _, h := range all {
			webhooks[h.ProjectID] = h
		}
	}
	out := apigen.ProjectList{Projects: make([]apigen.Project, 0, len(rows))}
	for _, p := range rows {
		var hook *db.GithubHook
		if p.GithubRepoID != nil {
			if h, ok := hooks[*p.GithubRepoID]; ok {
				hook = &h
			}
		}
		var wh *db.ProjectWebhook
		if h, ok := webhooks[p.ID]; ok {
			wh = &h
		}
		out.Projects = append(out.Projects, s.projectJSON(p, hook, wh))
	}
	WriteJSON(w, http.StatusOK, out)
}

// CreateProject 新建项目。
func (s *Server) CreateProject(w http.ResponseWriter, r *http.Request) {
	var req apigen.ProjectCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	row, err := s.createProject(r.Context(), req)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	s.writeProject(w, r, http.StatusCreated, row)
}

// createProject 校验并新建项目，绑定其 GitHub 仓库（托管项目则建托管仓库）、按需触发预热池对账；REST 与全局助手（ProjectOps）共用。
func (s *Server) createProject(ctx context.Context, req apigen.ProjectCreate) (db.Project, error) {
	name := strings.TrimSpace(req.Name)
	if !validProjectName(name) {
		return db.Project{}, errInvalid("项目名长度须为 1–100")
	}
	warm, err := checkWarmOrbs(req.WarmOrbs)
	if err != nil {
		return db.Project{}, err
	}
	gitName, gitEmail, _, err := projectGitIdentity(req.GitAuthorName, req.GitAuthorEmail)
	if err != nil {
		return db.Project{}, err
	}
	icon, err := projectIcon(req.Icon)
	if err != nil {
		return db.Project{}, err
	}
	desc, err := projectDescription(req.Description)
	if err != nil {
		return db.Project{}, err
	}
	if err := s.checkProviderName(ctx, optStr(req.DefaultProvider)); err != nil {
		return db.Project{}, err
	}
	profileID, err := s.checkBrowserProfile(ctx, req.DefaultBrowserProfileID)
	if err != nil {
		return db.Project{}, err
	}
	baseBranch, hosted, err := s.createRepoSource(req)
	if err != nil {
		return db.Project{}, err
	}
	now := time.Now().UnixMilli()
	p := db.CreateProjectParams{
		ID: ids.New("prj"), Name: name, RepoUrl: optStr(req.RepoURL), BaseBranch: baseBranch,
		DefaultProvider: optStr(req.DefaultProvider), DefaultOrbType: optStr(req.DefaultOrbType),
		SetupScript: optStr(req.SetupScript), ResumeScript: optStr(req.ResumeScript),
		ShallowClone: req.ShallowClone != nil && *req.ShallowClone, Color: optStr(req.Color), Icon: icon,
		GitAuthorName: gitName, GitAuthorEmail: gitEmail, CreatedAt: now, UpdatedAt: now, DefaultBrowserProfileID: profileID,
		Snapshots: req.Snapshots, WarmOrbs: warm, Description: desc, Hosted: hosted, AgentAutoResume: req.AgentAutoResume,
	}
	if err := s.Store.Q.CreateProject(ctx, p); isUniqueViolation(err) {
		return db.Project{}, errConflict("已有同名项目")
	} else if err != nil {
		return db.Project{}, err
	}
	if hosted {
		// 建仓与写 project_repos 行都在事务外；失败时撤掉项目行，不留「有行没仓库」的托管项目
		if _, err := s.initHostedRepo(ctx, p.ID, *baseBranch, req.EmptyRepo == nil || !*req.EmptyRepo); err != nil {
			if _, derr := s.Store.Q.DeleteProject(context.WithoutCancel(ctx), p.ID); derr != nil {
				slog.Error("撤销建仓失败的托管项目", "project", p.ID, "err", derr)
			}
			return db.Project{}, err
		}
	} else if s.GitHub != nil && s.GitHub.Service != nil {
		if err := s.GitHub.Service.BindProject(ctx, p.ID); err != nil {
			slog.Warn("绑定项目的 GitHub 仓库失败", "project", p.ID, "err", err)
		}
	}
	row, err := s.Store.Q.GetProject(ctx, p.ID)
	if err != nil {
		return db.Project{}, err
	}
	if row.WarmOrbs > 0 {
		s.poolKick(row.ID)
	}
	return row, nil
}

// GetProject 返回项目详情。
func (s *Server) GetProject(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	p, err := s.Store.Q.GetProject(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "项目不存在")
		return
	} else if err != nil {
		writeErr(w, r, err)
		return
	}
	s.writeProject(w, r, http.StatusOK, p)
}

// UpdateProject 只修改出现的字段；可选字符串传空串清除。githubGates 整体替换（null 同省略），规整后什么都没配置时存 NULL。
// untrustedCredentials（M38）放宽不可信线程的凭据边界：只接受完整网页会话或全局助手（经确认卡，见 apipolicy）。
// agentAutoResume（issue #9）：省略 = 不改，null = 改回继承全局。
// ifUpdatedAt 给出且与当前不同（别处改过）→ 409 project_changed，不写入。
func (s *Server) UpdateProject(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	var req struct {
		apigen.ProjectPatch
		// GithubGates 保留原始 JSON：契约要求 push / pr 必填，生成类型的布尔零值分不出「未给出」
		GithubGates json.RawMessage `json:"githubGates"`
		// AgentAutoResume 保留原始 JSON：生成类型分不出「省略」与 null
		AgentAutoResume json.RawMessage `json:"agentAutoResume"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ConfirmRepoID != nil {
		p, ok := principal(w, r)
		if !ok {
			return
		}
		if !ownerSession(p, false) {
			WriteError(w, http.StatusForbidden, "forbidden", "请在已登录的网页上确认仓库")
			return
		}
		if s.GitHub == nil || s.GitHub.Service == nil {
			WriteError(w, http.StatusConflict, "github_repo_unavailable", orbs.RepoUnavailableMessage)
			return
		}
		match, err := s.GitHub.Service.CheckRepoSelection(r.Context(), *req.ConfirmRepoID, req.RepoURL)
		if err != nil {
			writeGitHubErr(w, r, err)
			return
		}
		if !match {
			WriteError(w, http.StatusConflict, "github_repo_unavailable", orbs.RepoUnavailableMessage)
			return
		}
	}
	if req.UntrustedCredentials != nil && !requireUntrustedCredentialsEditor(w, r) {
		return
	}
	out, err := s.updateProject(r.Context(), id, req.ProjectPatch, req.GithubGates, req.AgentAutoResume)
	if err != nil {
		writeRepoErr(w, r, err)
		return
	}
	s.writeProject(w, r, http.StatusOK, out)
}

// updateProject 修改项目（req.GithubGates / req.AgentAutoResume 不用，取 gatesRaw / autoResumeRaw 的原始 JSON；
// 门禁空或 null = 不改，自动续跑空 = 不改、null = 继承），随后处理仓库重新绑定、hook 释放、出站策略作废与预热池对账；
// REST 与全局助手（ProjectOps）共用。
func (s *Server) updateProject(ctx context.Context, id string, req apigen.ProjectPatch, gatesRaw, autoResumeRaw json.RawMessage) (db.Project, error) {
	gatesSet := len(gatesRaw) > 0 && !bytes.Equal(gatesRaw, []byte("null"))
	var gates *string
	if gatesSet {
		var err error
		if gates, err = orbs.EncodeGitHubGates(gatesRaw); err != nil {
			return db.Project{}, errInvalid(err.Error())
		}
	}
	gitName, gitEmail, gitSet, err := projectGitIdentity(req.GitAuthorName, req.GitAuthorEmail)
	if err != nil {
		return db.Project{}, err
	}
	icon, err := projectIcon(req.Icon)
	if err != nil {
		return db.Project{}, err
	}
	desc, err := projectDescription(req.Description)
	if err != nil {
		return db.Project{}, err
	}
	if req.DefaultProvider != nil {
		if err := s.checkProviderName(ctx, optStr(req.DefaultProvider)); err != nil {
			return db.Project{}, err
		}
	}
	profileID, err := s.checkBrowserProfile(ctx, req.DefaultBrowserProfileID)
	if err != nil {
		return db.Project{}, err
	}
	warm, err := checkWarmOrbs(req.WarmOrbs)
	if err != nil {
		return db.Project{}, err
	}
	// untrustedCredentials：nil = 未给出；空数组 = 清空白名单
	var untrusted *string
	if req.UntrustedCredentials != nil {
		raw, err := encodeUntrustedCredentials(req.UntrustedCredentials)
		if err != nil {
			return db.Project{}, err
		}
		untrusted = &raw
	}
	autoResume, autoResumeSet, err := projectAutoResumePatch(autoResumeRaw)
	if err != nil {
		return db.Project{}, err
	}
	var out db.Project
	var oldRepoID *int64 // 改仓库、归档后可能不再有项目绑定的 GitHub 仓库
	repoChanged := false
	hostedBaseChanged := false // 托管项目的基线分支变了：事务提交之后再改 HEAD 与 project_repos 行
	unarchived := false        // 取消归档：事务提交之后让因归档停用的定时重新生效
	err = s.Store.Tx(ctx, func(q *db.Queries) error {
		p, err := q.GetProject(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound("项目不存在")
		} else if err != nil {
			return err
		}
		if req.IfUpdatedAt != nil && *req.IfUpdatedAt != p.UpdatedAt {
			return &statusError{http.StatusConflict, "project_changed", "项目刚在别处改过，请重新载入后再保存"}
		}
		if err := checkHostedPatch(p, req); err != nil {
			return err
		}
		u := db.UpdateProjectParams{
			Name: p.Name, RepoUrl: p.RepoUrl, BaseBranch: p.BaseBranch, DefaultProvider: p.DefaultProvider,
			DefaultOrbType: p.DefaultOrbType, SetupScript: p.SetupScript, ResumeScript: p.ResumeScript,
			ShallowClone: p.ShallowClone, Color: p.Color, Icon: p.Icon, GitAuthorName: p.GitAuthorName,
			GitAuthorEmail: p.GitAuthorEmail, ArchivedAt: p.ArchivedAt, ID: id,
			// 每次修改都比上一次大：同一毫秒内的两次修改也能被 ifUpdatedAt 分辨
			UpdatedAt:               max(time.Now().UnixMilli(), p.UpdatedAt+1),
			DefaultBrowserProfileID: p.DefaultBrowserProfileID, Description: p.Description,
		}
		if req.DefaultBrowserProfileID != nil {
			// 未给出该字段时保留旧值；空串清除
			u.DefaultBrowserProfileID = profileID
		}
		if gitSet {
			u.GitAuthorName, u.GitAuthorEmail = gitName, gitEmail
		}
		if req.Icon != nil {
			u.Icon = icon
		}
		if req.Description != nil {
			u.Description = desc
		}
		if req.Name != nil {
			u.Name = strings.TrimSpace(*req.Name)
			if !validProjectName(u.Name) {
				return errInvalid("项目名长度须为 1–100")
			}
		}
		patchStr := func(dst **string, v *string) {
			if v != nil {
				*dst = optStr(v)
			}
		}
		patchStr(&u.RepoUrl, req.RepoURL)
		patchStr(&u.BaseBranch, req.BaseBranch)
		patchStr(&u.DefaultProvider, req.DefaultProvider)
		patchStr(&u.DefaultOrbType, req.DefaultOrbType)
		patchStr(&u.SetupScript, req.SetupScript)
		patchStr(&u.ResumeScript, req.ResumeScript)
		patchStr(&u.Color, req.Color)
		if req.ShallowClone != nil {
			u.ShallowClone = *req.ShallowClone
		}
		u.Snapshots, u.WarmOrbs = req.Snapshots, warm
		if req.Archived != nil {
			switch {
			case *req.Archived && p.ArchivedAt == nil:
				u.ArchivedAt = new(u.UpdatedAt)
			case !*req.Archived:
				u.ArchivedAt = nil
			}
		}
		if _, err := q.UpdateProject(ctx, u); isUniqueViolation(err) {
			return errConflict("已有同名项目")
		} else if err != nil {
			return err
		}
		if autoResumeSet {
			if err := q.SetProjectAgentAutoResume(ctx, db.SetProjectAgentAutoResumeParams{
				AgentAutoResume: autoResume, UpdatedAt: u.UpdatedAt, ID: id,
			}); err != nil {
				return err
			}
		}
		if req.KeepUnpushed != nil {
			if err := q.SetProjectKeepUnpushed(ctx, db.SetProjectKeepUnpushedParams{KeepUnpushed: *req.KeepUnpushed, UpdatedAt: u.UpdatedAt, ID: id}); err != nil {
				return err
			}
		}
		repoChanged = !sameOptStr(p.RepoUrl, u.RepoUrl)
		if req.ConfirmRepoID != nil {
			if p.GithubRepoID == nil || p.GithubBindStatus == nil {
				return &statusError{http.StatusConflict, "github_repo_unavailable", orbs.RepoUnavailableMessage}
			}
			repoChanged = true
		} else if repoChanged && p.GithubRepoID != nil {
			// 改大小写、补 .git 不是换仓确认，仍须按原编号同步。
			old, ok := orbs.GitHubRepoName(p.RepoUrl)
			next, valid := orbs.GitHubRepoName(u.RepoUrl)
			repoChanged = !ok || !valid || old != next
		}
		hostedBaseChanged = p.Hosted && !sameOptStr(p.BaseBranch, u.BaseBranch)
		unarchived = p.ArchivedAt != nil && u.ArchivedAt == nil
		if repoChanged || (u.ArchivedAt != nil && p.ArchivedAt == nil) {
			oldRepoID = p.GithubRepoID
		}
		if repoChanged {
			// 同址确认直接写入核对过的编号，不能先清空再按名字猜一次。
			if err := q.SetProjectGithub(ctx, db.SetProjectGithubParams{ID: id, GithubRepoID: req.ConfirmRepoID}); err != nil {
				return err
			}
		}
		if req.GithubListen != nil {
			if err := q.SetProjectGithubListen(ctx, db.SetProjectGithubListenParams{
				GithubListenReviews: req.GithubListen.Reviews, GithubListenComments: req.GithubListen.Comments,
				GithubListenCi: req.GithubListen.Ci, UpdatedAt: u.UpdatedAt, ID: id,
			}); err != nil {
				return err
			}
		}
		if gatesSet {
			// 未绑定 GitHub 的项目同样保存：绑定后即生效
			if err := q.SetProjectGithubGates(ctx, db.SetProjectGithubGatesParams{GithubGates: gates, UpdatedAt: u.UpdatedAt, ID: id}); err != nil {
				return err
			}
		}
		if untrusted != nil {
			if err := q.SetProjectUntrustedCredentials(ctx, db.SetProjectUntrustedCredentialsParams{UntrustedCredentials: *untrusted, UpdatedAt: u.UpdatedAt, ID: id}); err != nil {
				return err
			}
		}
		if req.Snapshots != nil && !*req.Snapshots && p.Snapshots {
			// 关闭项目快照（S-P2-2）：就绪的退役，在建的同时作废（构建者发布时看到作废会自行清理镜像）
			if err := q.RetireProjectSnapshotsByProject(ctx, db.RetireProjectSnapshotsByProjectParams{
				RetiredAt: u.UpdatedAt, RetireReason: orbs.RetireManual, ProjectID: id,
			}); err != nil {
				return err
			}
		}
		out, err = q.GetProject(ctx, id)
		return err
	})
	if err != nil {
		return db.Project{}, err
	}
	if repoChanged && s.GitHub != nil && s.GitHub.Service != nil {
		if err := s.GitHub.Service.BindProject(ctx, id); err != nil {
			slog.Warn("绑定项目的 GitHub 仓库失败", "project", id, "err", err)
		}
		if out, err = s.Store.Q.GetProject(ctx, id); err != nil {
			return db.Project{}, err
		}
	}
	// 仓库地址变了：指向别的仓库时删除旧镜像（GitHub 改名跟随除外）；放在绑定之后，按新的 github_repo_id 判定
	if repoChanged && s.Repos != nil && s.Repos.Service != nil {
		s.Repos.Service.ProjectChanged(ctx, id)
	}
	if hostedBaseChanged {
		s.moveHostedHead(ctx, id, *out.BaseBranch)
	}
	if oldRepoID != nil && s.GitHub != nil && s.GitHub.Service != nil {
		if err := s.GitHub.Service.ReleaseHook(ctx, *oldRepoID); err != nil {
			slog.Warn("删除 GitHub 仓库 hook 失败", "project", id, "err", err)
		}
	}
	// 门禁与不可信凭据白名单（M38）都是出站代理强制的安全边界：作废该项目各 orb 缓存的出站策略，下一个出站请求按新配置重建
	if (gatesSet || untrusted != nil) && s.Orbs != nil && s.Orbs.Service != nil {
		s.Orbs.Service.InvalidateProjectPolicies(ctx, id)
	}
	if unarchived && s.Schedules != nil && s.Schedules.Service != nil {
		s.Schedules.Service.ProjectUnarchived(ctx, id)
	}
	// 预热台数、快照开关、setup 脚本、仓库、分支、默认 provider / 类型或归档变化都会改变预热池的目标或配置哈希
	if req.WarmOrbs != nil || req.Snapshots != nil || req.SetupScript != nil || req.RepoURL != nil || req.BaseBranch != nil ||
		req.ShallowClone != nil || req.DefaultProvider != nil || req.DefaultOrbType != nil || req.Archived != nil {
		s.poolKick(id)
	}
	return out, nil
}

// DeleteProject 删除项目（线程保留，project_id 置空）。
func (s *Server) DeleteProject(w http.ResponseWriter, r *http.Request, id apigen.ProjectIDPath) {
	if err := s.deleteProject(r.Context(), id); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteProject 删除项目并清理其仓库 hook、项目级 omp 配置、记忆、预热池与项目 SSH 主机上的连接；不存在 → not_found。REST 与全局助手共用。
func (s *Server) deleteProject(ctx context.Context, id string) error {
	var n int64
	var repoID *int64
	var sshHosts []string
	err := s.Store.Tx(ctx, func(q *db.Queries) error {
		if p, err := q.GetProject(ctx, id); err == nil {
			repoID = p.GithubRepoID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// 先退役项目快照（行随项目删除只把 project_id 置空，镜像交给回收器在无引用后删除）
		if err := q.RetireProjectSnapshotsByProject(ctx, db.RetireProjectSnapshotsByProjectParams{
			RetiredAt: time.Now().UnixMilli(), RetireReason: orbs.RetireProjectDeleted, ProjectID: id,
		}); err != nil {
			return err
		}
		// 项目的 SSH 主机随项目经外键级联删除：先记下 id，提交后断开经过它们的连接
		var err error
		if sshHosts, err = q.ListSshHostIDsByProject(ctx, &id); err != nil {
			return err
		}
		// 绑定它的 Space 随之变成无项目：协调者对项目密钥的引用一并删掉，免得日后绑定别的项目时落到同名密钥上
		spaces, err := q.ListSpaces(ctx, true)
		if err != nil {
			return err
		}
		for _, sp := range spaces {
			if sp.ProjectID != nil && *sp.ProjectID == id {
				if err := q.DropSpaceProjectSecretRefs(ctx, db.DropSpaceProjectSecretRefsParams{SpaceID: sp.ID}); err != nil {
					return err
				}
			}
		}
		if n, err = q.DeleteProject(ctx, id); err != nil || n == 0 {
			return err
		}
		if s.Memory != nil && s.Memory.Service != nil {
			return s.Memory.Service.MarkProjectDeleted(ctx, q, id)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound("项目不存在")
	}
	// 项目的线程可能因此离开某个 Space 协调者的范围
	if s.Schedules != nil && s.Schedules.Service != nil {
		s.Schedules.Service.ScopeChanged(context.WithoutCancel(ctx))
	}
	if s.SSH != nil && s.SSH.Service != nil {
		s.SSH.Service.ForgetHosts(sshHosts)
	}
	// 最后一个绑定该仓库的项目删除后，删除 Oryn 的仓库 hook
	if repoID != nil && s.GitHub != nil && s.GitHub.Service != nil {
		if err := s.GitHub.Service.ReleaseHook(ctx, *repoID); err != nil {
			slog.Warn("删除 GitHub 仓库 hook 失败", "project", id, "err", err)
		}
	}
	// 项目级 omp 配置随项目删除（归档不删）；失败只记日志，目录留着无害
	if s.Auth != nil && s.Auth.ProjectHomes != nil {
		if err := s.Auth.ProjectHomes.Remove(id); err != nil {
			slog.Warn("删除项目 omp 配置失败", "project", id, "err", err)
		}
	}
	// 项目仓库镜像随项目删除（行由外键级联）；失败只记日志
	if s.Repos != nil && s.Repos.Service != nil {
		s.Repos.Service.Remove(id)
	}
	// M16：级联删除项目在 Hindsight 里的记忆（R23）。失败的进入重试队列；记忆未配置或 Hindsight 不可用都不阻塞删除
	if s.Memory != nil && s.Memory.Service != nil {
		if err := s.Memory.Service.PurgeProject(context.WithoutCancel(ctx), id); err != nil {
			slog.Warn("登记项目记忆的级联删除失败", "project", id, "err", err)
		}
	}
	// M47：项目的输入框习惯随项目删除
	if s.Composer != nil && s.Composer.Service != nil {
		s.Composer.Service.ForgetProject(context.WithoutCancel(ctx), id)
	}
	// 该项目的预热池 orb 由对账回收
	s.poolKick(id)
	return nil
}

// poolKick 在影响预热池的项目设置变化后立即触发一次对账（未注入 orb 服务时无操作）。
func (s *Server) poolKick(projectID string) {
	if s.Orbs != nil && s.Orbs.Service != nil {
		s.Orbs.Service.PoolKick(projectID)
	}
}

// checkWarmOrbs 校验 warmOrbs 在 0–3 之间（nil = 未给出）。
func checkWarmOrbs(v *int) (*int64, error) {
	if v == nil {
		return nil, nil
	}
	if *v < 0 || *v > 3 {
		return nil, errInvalid("warmOrbs 须为 0–3")
	}
	return new(int64(*v)), nil
}
