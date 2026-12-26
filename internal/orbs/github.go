package orbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// GitHubTokenState 是一台 orb 取 GitHub 令牌的结果（M14）。
type GitHubTokenState int

const (
	GitHubTokenUnmanaged GitHubTokenState = iota // 这台 orb 不由 GitHub 集成下发凭据（runner、协调宿主，或 user 槽位不可用）：调用方可回落到 PAT
	GitHubTokenOK
	GitHubTokenUnavailable // 归 GitHub 集成管但拿不到令牌（agent 槽位不可用）：调用方不得回落
)

// GitHubSetup 是一台 orb 的 GitHub 下发参数。
type GitHubSetup struct {
	Login                string
	GitIdentity          apigen.GitIdentity
	Agent                bool // 身份为 agent：GitIdentity 覆盖项目与所有者设置
	APIOrigin, GitOrigin string
}

// GitHub 是 GitHub 集成给 setup 计划、出站代理与 orb 内 GitHub 工具提供的能力（M14 / M15）；nil = 未启用。
type GitHub interface {
	// OrbSetup 返回工作 orb 的 GitHub 下发参数（M15：与项目无关，只看 orb 种类与身份槽位）；不归管或槽位不可用时 ok 为假。
	OrbSetup(ctx context.Context, orb db.Orb) (GitHubSetup, bool, error)
	OrbToken(ctx context.Context, orbID string) (string, GitHubTokenState)
	// Call 执行 orb 内 agent 的 GitHub 工具（ctl github.call，M15）；调用方线程已由 orbs 校验。
	Call(ctx context.Context, orbID, threadID string, p apigen.LinkCtlGithubCallParams) (apigen.LinkCtlGithubCallResult, error)
	// PrepareReport 登记 github_prepare 的通过记录（ctl github.prepare.report，M15）；调用方线程已由 orbs 校验。
	PrepareReport(ctx context.Context, orbID string, p apigen.LinkCtlGithubPrepareReportParams) error
	// GitHubWriteBegin / GitHubWriteEnd 承接出站代理的同名回调（egress.Resolver，M15 防回流与审计）：
	// Begin 预登记并返回门禁结论（非空 = 拒绝原因），End 记补充键与审计。
	GitHubWriteBegin(ctx context.Context, orbID string, w egress.GitHubWrite) (gate string)
	GitHubWriteEnd(ctx context.Context, orbID string, w egress.GitHubWrite, status int, respKeys []string)
	// GitHubCIRead 承接出站代理截取的 CI 读取（egress.CIReadRecorder）：排队异步核对，能证明完整覆盖的检查运行记入线程的
	// 已知集合。必须立即返回。
	GitHubCIRead(orbID string, r egress.CIRead)
	// GitHubTokenRejected 承接出站代理的同名回调（egress.Resolver，R2）：注入的令牌被上游回 401，按令牌找到槽位置为 reauth。
	GitHubTokenRejected(ctx context.Context, orbID, token string)
	// 以下承接出站代理门禁的现查（egress.GateLookup，M15 步骤 5.4），都以 orb 自己的线程与身份槽位为准；查询失败返回不放行的结果。
	// Prepared 只认绑定了 repo 所属项目（已挂载的关联项目或 orb 的项目，M53）当前门禁配置哈希（GitHubGatesHash）的通过记录。
	Prepared(ctx context.Context, orbID, repo, sha, level string) egress.PrepareState
	// RepoName 把数值仓库 id 或 node id 换成 owner/repo（门禁按仓库所属项目选，M53）。
	RepoName(ctx context.Context, orbID, repo string) (string, error)
	ImplAuthorized(ctx context.Context, orbID string) bool
	HeadSHA(ctx context.Context, orbID, repo, ref string) (string, error)
	DefaultBranch(ctx context.Context, orbID, repo string) (string, error)
	IsOrynHook(ctx context.Context, repo string, id int64) bool
	ReleaseThread(ctx context.Context, orbID string) bool
}

// CtlCoded 由带错误码的领域错误实现（如 github.Error）：ctl 请求按其错误码与文案回给 orbd。
type CtlCoded interface {
	CtlError() *link.CtlError
}

// threadKindWork 是工作线程的种类（同 threads.KindWork；orbs 不导入 threads）。
const threadKindWork = "work"

// CodeGitHubDisabled 是 GitHub 集成未启用时 github.* ctl 请求回的错误码。
const CodeGitHubDisabled = "github_disabled"

// onGithubCall 处理 orbd 转来的 github.call（M15）。
func (s *Service) onGithubCall(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlGithubCallParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &link.CtlError{Code: "invalid_params", Message: err.Error()}
	}
	if err := s.githubCaller(ctx, orbID, p.ThreadID); err != nil {
		return nil, err
	}
	res, err := s.github.Call(ctx, orbID, p.ThreadID, p)
	if err != nil {
		return nil, githubCtlErr(err)
	}
	return res, nil
}

// onGithubPrepareReport 处理 orbd 上报的 github.prepare.report（M15）。
func (s *Service) onGithubPrepareReport(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlGithubPrepareReportParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &link.CtlError{Code: "invalid_params", Message: err.Error()}
	}
	if err := s.githubCaller(ctx, orbID, p.ThreadID); err != nil {
		return nil, err
	}
	if err := s.github.PrepareReport(ctx, orbID, p); err != nil {
		return nil, githubCtlErr(err)
	}
	return apigen.LinkCtlOkResult{Ok: true}, nil
}

// githubCaller 校验 github.* 的调用方线程：集成已启用；线程存在、见 store.OrbCallerDenied
// （同 artifact.call；否则 forbidden）。
func (s *Service) githubCaller(ctx context.Context, orbID, threadID string) error {
	if s.github == nil {
		return &link.CtlError{Code: CodeGitHubDisabled, Message: "GitHub 集成未启用。"}
	}
	forbidden := &link.CtlError{Code: "forbidden", Message: "调用方线程不存在、已归档，或不属于这台 orb。"}
	if threadID == "" {
		return forbidden
	}
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return forbidden
	}
	if err != nil {
		return err
	}
	if why := store.OrbCallerDenied(t, orbID); why != "" {
		return &link.CtlError{Code: "forbidden", Message: why}
	}
	return nil
}

// githubCtlErr 把 GitHub 集成返回的错误转成 ctl 错误：带错误码的原样透传，其余按内部错误处理。
func githubCtlErr(err error) error {
	var ce *link.CtlError
	if errors.As(err, &ce) {
		return ce
	}
	var cc CtlCoded
	if errors.As(err, &cc) {
		return cc.CtlError()
	}
	return err
}
