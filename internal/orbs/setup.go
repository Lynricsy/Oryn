package orbs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// SetupPlan 是一次 setup.run / resume.run 的参数与随之生效的 egress 路由。
type SetupPlan struct {
	Params apigen.LinkCtlSetupRunParams
	// Egress 是随之生效的出站策略（模型路由来自 agentcfg.Rendered.Routes，git 仓库限定来自项目 repo_url）。
	Egress egress.Policy
	// ConfigHash 是与 Params 出自同一份输入（同一次读到的项目行、与密钥值一致的修改时间、这台 orb 建立时的基础镜像
	// 身份）的项目配置哈希（CP-1）；无项目或协调 orb 为空。快照发布与「已应用的配置」都只用它，不再另读当前配置。
	ConfigHash string
	// Withheld 是 runner 下发前因含形似密钥的内容被扣下、没有下发的全局 omp-home 文件（M21，见 planRunner）；orb 恒为空。
	Withheld []agentcfg.Withheld
}

// SetupSource 为 orb 生成 setup / resume 参数。
type SetupSource interface {
	Plan(ctx context.Context, orb db.Orb) (SetupPlan, error)
}

// Vault 是 DefaultSetup 需要的密钥库能力（*secrets.Vault 实现）。
type Vault interface {
	agentcfg.Resolver
	GitToken(host string) (string, bool)
	// EnvSecrets 返回 mode=env 的密钥（变量名 = 密钥名）。
	EnvSecrets() (map[string]string, error)
	// GitHosts 返回存在 git/<host>/token 密钥的全部主机。
	GitHosts() ([]string, error)
	// ProjectEnv 返回该项目的 env 条目（保密与不保密都含；M24 阶段 ④）。
	ProjectEnv(projectID string) (map[string]string, error)
	// ProjectGitHosts 返回该项目有 git/<host>/token 条目的主机（M24 阶段 ④）。
	ProjectGitHosts(projectID string) ([]string, error)
}

// Home 是 omp 文本配置存储（*agentcfg.Home 实现）。
type Home interface {
	LoadAll() (map[string][]byte, error)
	Modes() (map[string]os.FileMode, error)
}

// ProjectConfigs 是项目级 omp 配置存储（*agentcfg.ProjectHomes 实现，M12.2）。
type ProjectConfigs interface {
	Load(projectID string) (map[string][]byte, map[string]os.FileMode, error)
}

// DefaultSetup 是默认的 SetupSource：项目（仓库、分支、浅克隆、脚本）+ omp-home 下发变换 + 密钥。
type DefaultSetup struct {
	Store *store.Store
	Home  Home  // 可为 nil（不下发 omp 配置）
	Vault Vault // 可为 nil（无密钥）
	// CoordinatorEgressAddr 是协调宿主内模型代理的监听地址（127.0.0.1:<coordinator.egress_port>）；
	// 空 = agentcfg.EgressAddr。
	CoordinatorEgressAddr string
	// CoordinatorWebAllow 是全局助手联网时放行的非公网目标（M19，coordinator.web_allow_hosts，已转小写）。
	CoordinatorWebAllow []string
	// CoordinatorMCPToken 是协调宿主 /mcp/ 路由的凭据（M19 D10）：只经 agent.start 交给全局助手的 agent，出站代理逐个
	// 请求核对；空 = 协调宿主不放行 MCP。
	CoordinatorMCPToken string
	// CoordinatorResearchToken 是后台研究（M26）的 /mcp/ 凭据：只经 agent.start 交给 MCP 运行里的私有研究员，出站代理
	// 只放行主人勾选的研究可用工具；空 = 研究凭据不存在。
	CoordinatorResearchToken string
	// Projects 是项目级 omp 配置；可为 nil（不下发项目级配置）。
	Projects ProjectConfigs
	// GitHub 是 GitHub 集成（M14）；可为 nil（不下发 gh 配置，github.com 只走 PAT）。
	GitHub GitHub
	// SSH 是 SSH 主机目录（M18）；可为 nil（不下发 orb 内的 SSH 配置）。
	SSH SSH
	// KnownSecrets 是 runner 无密钥投递校验用的已知密钥（M21）；nil = 只查形似密钥的串。
	KnownSecrets KnownSecrets
	// PublicURL 是控制面的对外地址（cfg.PublicURL）：托管项目（M24 阶段 ③）的 orb 从 <PublicURL>/git/<id>.git 克隆；
	// 空 = 不给托管项目下发仓库。
	PublicURL string
	// CoordinatorSkill 返回下发给协调宿主的内置技能文件（omp-home 相对路径 → 内容，coord.SkillFiles）；nil = 不下发。
	CoordinatorSkill func() map[string][]byte
	// BotSkills 返回全部未归档 Bot 自己写的现行技能文件（M41；M44 起含专职 Bot，同上的路径 → 内容，bots.Service.SkillFiles）；
	// 各 Bot 的技能前缀不同，会话只按 agent.start 的 skills 白名单加载自己的那一份。nil = 不下发。
	BotSkills func(ctx context.Context) (map[string][]byte, error)
	// Builtins 返回控制面内置的模型 provider（M50 Antigravity 网关；没启用或没登录时为空），渲染 omp-home 时注入
	// models.yml。nil = 没有。
	Builtins func() []agentcfg.BuiltinProvider
}

// builtins 返回当前的内置 provider。
func (d *DefaultSetup) builtins() []agentcfg.BuiltinProvider {
	if d.Builtins == nil {
		return nil
	}
	return d.Builtins()
}

// SSH 给出一台 orb 的 SSH 配置（M18）；协调 orb 返回 nil（不动 orb 内的 SSH 配置），runner 只有全局主机（M21）。
type SSH interface {
	OrbConfig(ctx context.Context, orb db.Orb) (*apigen.LinkCtlSSHConfig, error)
}

// coordinatorFiles 是下发给协调宿主的 omp-home 文件：只有模型与基本设置，其余（extensions/、skills/、agents/、
// commands/、AGENTS.md…）一律不下发。mcp.json 不原样下发：M19 起由 planCoordinator 按全局配置生成只含 orynd 代理
// 地址的版本（鉴权头由出站代理注入，不进沙箱）。内置技能（CoordinatorSkill）由 addCoordinatorSkill 另行并入。
var coordinatorFiles = map[string]bool{agentcfg.ModelsFile: true, "config.yml": true}

// planCoordinator 是协调 orb 的 setup 参数：不取项目、不下发 git 身份 / GitHosts / env 模式密钥，omp-home 只有
// models.yml 与 config.yml（模型地址改写到协调宿主的代理端口），以及助手可用的 HTTP MCP（M19，有才下发）；
// 环境变量降级的模型密钥丢弃，git 出站一律拒绝；助手联网开着时放行公网正向代理（M19）。
func (d *DefaultSetup) planCoordinator(ctx context.Context, orb db.Orb) (SetupPlan, error) {
	plan := SetupPlan{
		Params: apigen.LinkCtlSetupRunParams{
			GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{},
		},
		Egress: egress.Policy{
			Routes: map[string]egress.Route{}, GitRepos: map[string][]string{}, NoGit: true,
			MCPToken: d.CoordinatorMCPToken, MCPResearchToken: d.CoordinatorResearchToken,
		},
	}
	web, disabled, err := d.assistantSettings(ctx)
	if err != nil {
		return plan, err
	}
	if web {
		plan.Egress.Web = &egress.WebPolicy{AllowHosts: d.CoordinatorWebAllow}
	}
	if d.Home == nil {
		return plan, d.addCoordinatorSkill(ctx, &plan)
	}
	files, err := d.Home.LoadAll()
	if err != nil {
		return plan, fmt.Errorf("读取 omp-home: %w", err)
	}
	modes, err := d.Home.Modes()
	if err != nil {
		return plan, fmt.Errorf("读取 omp-home 权限: %w", err)
	}
	kept := map[string][]byte{}
	for p, b := range files {
		if coordinatorFiles[p] {
			kept[p] = b
		}
	}
	var resolver agentcfg.Resolver = emptyResolver{}
	if d.Vault != nil {
		resolver = d.Vault
	}
	addr := d.CoordinatorEgressAddr
	if addr == "" {
		addr = agentcfg.EgressAddr
	}
	rendered, err := agentcfg.RenderWith(kept, resolver, agentcfg.RenderOptions{EgressAddr: addr, Builtins: d.builtins()})
	if err != nil {
		return plan, fmt.Errorf("变换 omp-home: %w", err)
	}
	if len(rendered.Env) > 0 {
		names := make([]string, 0, len(rendered.Env))
		for k := range rendered.Env {
			names = append(names, k)
		}
		sort.Strings(names)
		slog.Warn("orbs: 以环境变量降级的模型 provider 对协调 agent 不可用", "orb", orb.ID, "env", names)
	}
	paths := make([]string, 0, len(rendered.Files))
	for path := range rendered.Files {
		if coordinatorFiles[path] {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		mode := os.FileMode(0o644)
		if m, ok := modes[path]; ok {
			mode = m.Perm()
		}
		plan.Params.OmpHome = append(plan.Params.OmpHome, apigen.LinkCtlOmpHomeFile{
			Path: path, Mode: int(mode), ContentB64: base64.StdEncoding.EncodeToString(rendered.Files[path]),
		})
	}
	for k, v := range rendered.Routes {
		plan.Egress.Routes[k] = v
	}
	research, err := d.researchMCPTools(ctx)
	if err != nil {
		return plan, err
	}
	if err := d.coordinatorMCP(&plan, files[agentcfg.MCPFile], disabled, research); err != nil {
		return plan, err
	}
	return plan, d.addCoordinatorSkill(ctx, &plan)
}

// addCoordinatorSkill 把内置技能文件与主 Bot 的技能（M41）并入协调宿主的 omp-home（路径排序，权限 0644）。
func (d *DefaultSetup) addCoordinatorSkill(ctx context.Context, plan *SetupPlan) error {
	files := map[string][]byte{}
	if d.CoordinatorSkill != nil {
		maps.Copy(files, d.CoordinatorSkill())
	}
	if d.BotSkills != nil {
		bot, err := d.BotSkills(ctx)
		if err != nil {
			return fmt.Errorf("读取 Bot 技能: %w", err)
		}
		maps.Copy(files, bot)
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		plan.Params.OmpHome = append(plan.Params.OmpHome, apigen.LinkCtlOmpHomeFile{
			Path: p, Mode: 0o644, ContentB64: base64.StdEncoding.EncodeToString(files[p]),
		})
	}
	return nil
}

// assistantSettings 读全局助手的联网开关与关掉的 MCP 服务器（M19）；没有设置行时按默认（联网开、无禁用项）。
func (d *DefaultSetup) assistantSettings(ctx context.Context) (web bool, disabled map[string]bool, err error) {
	disabled = map[string]bool{}
	if d.Store == nil {
		return true, disabled, nil
	}
	row, err := d.Store.Q.GetAssistantSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return true, disabled, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("读取全局助手设置: %w", err)
	}
	var names []string
	if err := json.Unmarshal([]byte(row.DisabledMcp), &names); err != nil {
		slog.Warn("orbs: 全局助手设置里的 disabled_mcp 无法解析，按空处理", "err", err)
	}
	for _, n := range names {
		disabled[n] = true
	}
	return row.WebAccess == 1, disabled, nil
}

// researchMCPTools 读后台研究可用的 MCP 工具（M26，服务器名 → 工具名）：只在研究总开关与 MCP 检查都开着时返回；
// 没有设置行时为空表。
func (d *DefaultSetup) researchMCPTools(ctx context.Context) (map[string][]string, error) {
	tools := map[string][]string{}
	if d.Store == nil {
		return tools, nil
	}
	row, err := d.Store.Q.GetResearchSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return tools, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取后台研究设置: %w", err)
	}
	if row.Enabled != 1 || row.Mcp != 1 {
		return tools, nil
	}
	if err := json.Unmarshal([]byte(row.McpTools), &tools); err != nil {
		slog.Warn("orbs: 后台研究设置里的 mcp_tools 无法解析，按空处理", "err", err)
		return map[string][]string{}, nil
	}
	return tools, nil
}

// coordinatorMCP 把全局 mcp.json 里助手可用、未被关掉的 HTTP / SSE 服务器写进出站路由（/mcp/m<i>，带鉴权头），
// 并生成协调宿主的 mcp.json（只有类型与 orynd 代理地址，不含任何头）。research 里名单非空的服务器在路由上带
// ResearchTools（M26：研究凭据只能调这些工具），其余路由不开放给后台研究。没有可用服务器时不下发该文件；解析失败只记日志。
// 每个配置名一条路由（M42：守门人按 Name 取工具级覆盖，各名字的请求头互不覆盖）；OAuth 服务器（M43）另带 OAuthKey，
// 同一地址的几个名字共用一份令牌，MCPRouteUsers 按 OAuthKey 收集要重连的名字。OAuth 路由的键由 OAuthKey 与配置名派生
// （coordOAuthRouteKey），与列表顺序无关：运行中改了配置、出站策略已换而 agent 还没重启时，旧键不会指到另一个名字。
func (d *DefaultSetup) coordinatorMCP(plan *SetupPlan, content []byte, disabled map[string]bool, research map[string][]string) error {
	var env map[string]string
	if d.Vault != nil {
		var err error
		if env, err = d.Vault.EnvSecrets(); err != nil {
			return fmt.Errorf("读取 env 密钥: %w", err)
		}
	}
	servers, err := agentcfg.ParseMCP(content, env)
	if err != nil {
		slog.Warn("orbs: 全局 mcp.json 无法解析，全局助手不使用 MCP", "err", err)
		return nil
	}
	out := map[string]map[string]any{}
	n := 0
	for _, srv := range servers {
		if !srv.Usable || disabled[srv.Name] {
			continue
		}
		if plan.Egress.MCP == nil {
			plan.Egress.MCP = map[string]egress.MCPRoute{}
		}
		route := egress.MCPRoute{Name: srv.Name, URL: srv.URL, Headers: srv.Headers}
		var key string
		if srv.OAuth {
			// M43：令牌由出站代理按规范 URL 的路由键现取注入（与普通 orb 同一条凭据）
			key = coordOAuthRouteKey(srv.RouteKey, srv.Name)
			route.OAuthKey, route.Names = srv.RouteKey, []string{srv.Name}
		} else {
			key = fmt.Sprintf("m%d", n)
			n++
		}
		if tools := research[srv.Name]; len(tools) > 0 {
			route.ResearchTools = append(slices.Clone(route.ResearchTools), tools...)
		}
		plan.Egress.MCP[key] = route
		// 地址前缀与凭据都由环境变量给出（omp 展开 url / headers 里的 ${VAR}）：协调宿主只给全局助手的 agent 设置它们；
		// Space 协调者既不会自动连上，直接请求 /mcp/ 也因缺凭据被出站代理拒绝（D10）。
		out[srv.Name] = map[string]any{
			"type":    srv.Transport,
			"url":     "${" + agentcfg.MCPBaseEnv + "}/mcp/" + key,
			"headers": map[string]string{egress.MCPTokenHeader: "${" + agentcfg.MCPTokenEnv + "}"},
		}
	}
	if len(out) == 0 {
		return nil
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": out}, "", "  ")
	if err != nil {
		return err
	}
	plan.Params.OmpHome = append(plan.Params.OmpHome, apigen.LinkCtlOmpHomeFile{
		Path: agentcfg.MCPFile, Mode: 0o600, ContentB64: base64.StdEncoding.EncodeToString(b),
	})
	return nil
}

// coordOAuthRouteKey 是协调宿主上 OAuth 服务器名字 name 的出站路由键：`a` + sha256(oauthKey NUL name) 的前 16 个十六进制
// 字符。只由地址（经 oauthKey）与名字决定，与配置里的顺序、别的服务器是否被关掉无关。
func coordOAuthRouteKey(oauthKey, name string) string {
	sum := sha256.Sum256([]byte(oauthKey + "\x00" + name))
	return "a" + hex.EncodeToString(sum[:])[:16]
}

// RepoUnavailableMessage 用于新建线程、关联挂载和后台克隆失败时提示主人。
const RepoUnavailableMessage = "原仓库可能已转走，请在项目设置的「概览」里改地址或从 GitHub 重新选择仓库"

// RepoPause 返回已绑定仓库的暂停原因和下一步；从未绑定或可正常读取时返回空串。
func RepoPause(repoID *int64, status *string) (code, message string) {
	if repoID == nil || status == nil {
		return "", ""
	}
	switch apigen.ProjectGitHubBindStatus(*status) {
	case apigen.GitHubBindOrgRestricted:
		return "github_org_restricted", "组织限制了访问，请联系组织管理员批准 Oryn 访问仓库"
	case apigen.GitHubBindSsoRequired:
		return "github_sso_required", "仓库需要 SSO 授权，请在 GitHub 上为 Oryn 完成 SSO 授权"
	default:
		return "github_repo_unavailable", RepoUnavailableMessage
	}
}

// planStampRetries 是 Plan 读密钥值前后修改时间不一致时的重读次数上限。
const planStampRetries = 3

// Plan 实现 SetupSource。workdir 留空，由 orbd 按有无仓库取 $HOME/workspace[/repo]。
func (d *DefaultSetup) Plan(ctx context.Context, orb db.Orb) (SetupPlan, error) {
	if orb.Coordinator {
		return d.planCoordinator(ctx, orb)
	}
	if IsRunner(orb) {
		return d.planRunner(ctx, orb)
	}
	var prj *db.Project
	if orb.ProjectID != nil {
		v, err := d.Store.Q.GetProject(ctx, *orb.ProjectID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return SetupPlan{}, fmt.Errorf("读取项目: %w", err)
		default:
			if _, msg := RepoPause(v.GithubRepoID, v.GithubBindStatus); msg != "" {
				return SetupPlan{}, errors.New(msg)
			}
			prj = &v
		}
	}
	// 密钥值与配置哈希里的修改时间必须出自同一份快照：读值前后各读一次修改时间，不一致（期间有人改了密钥）就重来。
	// 项目条目只算本项目的（pid 为空 = 只有全局）。
	pid := ""
	if prj != nil {
		pid = prj.ID
	}
	for range planStampRetries {
		before, err := d.Store.Q.ListConfigSecretStamps(ctx, pid)
		if err != nil {
			return SetupPlan{}, fmt.Errorf("读取密钥修改时间: %w", err)
		}
		// 种子（项目缺省挂载的关联仓库）：同一份结果既进配置哈希、又在池 orb 的参数里下发
		var seeds []db.ListProjectLinkSeedsRow
		if prj != nil {
			rows, err := d.Store.Q.ListProjectLinkSeeds(ctx, prj.ID)
			if err != nil {
				return SetupPlan{}, fmt.Errorf("读取关联仓库种子: %w", err)
			}
			seeds = availableSeeds(rows)
		}
		plan, err := d.plan(ctx, prj, orb, seeds)
		if err != nil {
			return plan, err
		}
		after, err := d.Store.Q.ListConfigSecretStamps(ctx, pid)
		if err != nil {
			return SetupPlan{}, fmt.Errorf("读取密钥修改时间: %w", err)
		}
		if !sameStamps(before, after) {
			continue
		}
		if prj != nil {
			plan.ConfigHash = projectConfigHash(*prj, orb.BaseImageID, orb.Type, before, seeds)
		}
		return plan, nil
	}
	return SetupPlan{}, fmt.Errorf("生成 setup 参数期间密钥反复变化: %w", errPolicyChurn)
}

// plan 由给定的项目行（可为 nil）、orb、项目的种子与当前密钥生成参数。
func (d *DefaultSetup) plan(ctx context.Context, prj *db.Project, orb db.Orb, seeds []db.ListProjectLinkSeedsRow) (SetupPlan, error) {
	plan := SetupPlan{
		Params: apigen.LinkCtlSetupRunParams{
			GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{},
		},
		Egress: egress.Policy{Routes: map[string]egress.Route{}, GitRepos: map[string][]string{}},
	}
	p := &plan.Params
	var projectIdentity *apigen.GitIdentity
	var projectRepo *gitRepo
	// hostedEntries 是托管仓库的 GitHosts 条目（M24 阶段 ③；M53 起含挂载的托管关联项目）；没有托管仓库时为空。
	var hostedEntries []string
	// projectGates 只用于本次生成的出站策略；不随 setup 下发（github_prepare 在执行时向控制面现查）。
	var projectGates *apigen.GitHubGates
	if prj != nil {
		if prj.RepoUrl != nil && *prj.RepoUrl != "" {
			repo := &apigen.LinkCtlSetupRepo{URL: *prj.RepoUrl, Shallow: prj.ShallowClone}
			if prj.BaseBranch != nil && *prj.BaseBranch != "" {
				repo.Branch = prj.BaseBranch
			}
			p.Repo = repo
			if prev := prevURLs(prj.GithubPrevUrls); len(prev) > 0 {
				repo.PreviousUrls = prev
			}
			if host, path, ok := HTTPSRepo(*prj.RepoUrl); ok {
				projectRepo = &gitRepo{host: host, path: path}
			}
		}
		if prj.Hosted && d.PublicURL != "" {
			// 托管仓库（M24 阶段 ③）：不设 Branch——服务端 HEAD 指向基线；--push 失败留下的空仓库配了 --branch 会克隆失败。
			clone := HostedCloneURL(d.PublicURL, prj.ID)
			p.Repo = &apigen.LinkCtlSetupRepo{URL: clone, Shallow: prj.ShallowClone}
			if entry, route, ok := hostedGitEntry(clone, prj.ID); ok {
				// insteadOf 按字面前缀匹配：克隆地址用与条目相同的小写主机，public_url 主机带大写时也能命中。
				scheme, _, _ := strings.Cut(clone, "://")
				p.Repo.URL = strings.ToLower(scheme) + "://" + entry
				hostedEntries = append(hostedEntries, entry)
				plan.Egress.HostedGit = append(plan.Egress.HostedGit, route)
			} else {
				slog.Warn("托管仓库的克隆地址不能写进 orb 的 git 配置，orb 将直连（没有令牌，会失败）", "project", prj.ID, "url", clone)
			}
		}
		p.Scripts.Setup = nonEmpty(prj.SetupScript)
		p.Scripts.Resume = nonEmpty(prj.ResumeScript)
		projectIdentity = gitIdentity(prj.GitAuthorName, prj.GitAuthorEmail)
		projectGates = ParseGitHubGates(prj.GithubGates)
	}
	// 关联仓库（M53）：这台 orb 挂载的关联项目各下发一条克隆项，并随主仓库一起放行；不可信 orb 不挂载。
	repos := []gitRepo{}
	if projectRepo != nil {
		repos = append(repos, *projectRepo)
	}
	var linkedProjects []string
	var linkedGates map[string]*egress.GateConfig
	if prj != nil && !orb.Untrusted {
		if !seedsFor(orb) {
			seeds = nil
		}
		lk, err := d.planLinked(ctx, prj.ID, orb.ID, seeds, &plan)
		if err != nil {
			return plan, err
		}
		repos = append(repos, lk.repos...)
		hostedEntries = append(hostedEntries, lk.hostedEntries...)
		linkedProjects, linkedGates = lk.projects, lk.gates
	}
	// git 提交身份：项目覆盖（两项齐全）> 所有者默认 > 不下发（orb 现有配置不动）。
	p.GitIdentity = projectIdentity
	if p.GitIdentity == nil {
		row, err := d.Store.Q.GetOwnerGitIdentity(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return plan, fmt.Errorf("读取 git 身份: %w", err)
		}
		p.GitIdentity = gitIdentity(row.GitName, row.GitEmail)
	}
	// 不可信 orb（M38 第 3a 节）：主人凭据只给项目白名单里列出的；没有项目时什么都不给。出站策略随之带上放行集合。
	var allow []UntrustedCredential
	if orb.Untrusted {
		if prj != nil {
			allow = ParseUntrustedCredentials(prj.UntrustedCredentials)
		}
		plan.Egress.Untrusted = true
		var lookup func(string) (string, string, error)
		if d.Vault != nil {
			lookup = d.Vault.Lookup
		}
		var err error
		if plan.Egress.Allow, err = untrustedAllow(allow, lookup); err != nil {
			return plan, err
		}
	}
	undeliverable := &undeliverableError{}
	var resolver agentcfg.Resolver = emptyResolver{}
	var hosts []string
	if d.Vault != nil {
		resolver = d.Vault
		env, err := d.Vault.EnvSecrets()
		if err := undeliverable.note(err); err != nil {
			return plan, fmt.Errorf("读取 env 密钥: %w", err)
		}
		hosts, err = d.Vault.GitHosts()
		if err != nil {
			return plan, fmt.Errorf("读取 git 主机: %w", err)
		}
		// 项目级条目（M24 阶段 ④）：只给本项目的 orb；env 条目覆盖同名的全局 env 密钥，项目 git 主机并入全局主机。
		var penv map[string]string
		if prj != nil {
			penv, err = d.Vault.ProjectEnv(prj.ID)
			if err := undeliverable.note(err); err != nil {
				return plan, fmt.Errorf("读取项目环境变量: %w", err)
			}
			phosts, err := d.Vault.ProjectGitHosts(prj.ID)
			if err != nil {
				return plan, fmt.Errorf("读取项目 git 主机: %w", err)
			}
			hosts = unionHosts(hosts, phosts)
			// 已挂载的关联项目的 git 令牌主机同样并入（令牌按请求的仓库取各自项目的，见 egressResolver.GitToken）
			for _, id := range linkedProjects {
				lh, err := d.Vault.ProjectGitHosts(id)
				if err != nil {
					return plan, fmt.Errorf("读取关联项目 git 主机: %w", err)
				}
				hosts = unionHosts(hosts, lh)
			}
		}
		if orb.Untrusted {
			env, hosts = filterUntrusted(allow, UntrustedEnv, env, hosts)
			penv, _ = filterUntrusted(allow, UntrustedProjectEnv, penv, nil)
		}
		maps.Copy(p.Env, env)
		maps.Copy(p.Env, penv)
	}
	// mcp.json 里 ${VAR} 展开用的表：全局 env 密钥 + 项目环境变量（不含模型密钥的环境变量降级）。
	mcpEnv := maps.Clone(p.Env)
	// GitHub（M15）：工作 orb 只要身份槽位可用就下发 gh 登录名（含 uploads.github.com）、/gh/ 路由与整个 github.com 主机的
	// insteadOf，有没有项目、项目在哪个主机都一样；git 与 gh 都经出站代理注入 OAuth 令牌，不需要 PAT。runner（planRunner）
	// 与协调宿主不下发。agent 身份的提交作者固定为 Agent 账号，user 身份只在项目与所有者都没设时用 GitHub 账号推出的身份。
	if d.GitHub != nil {
		gs, ok, err := d.GitHub.OrbSetup(ctx, orb)
		if err != nil {
			return plan, err
		}
		if ok {
			uploads := true
			p.Gh = &apigen.LinkCtlSetupGh{Login: gs.Login, Uploads: &uploads}
			plan.Egress.GitHub = &egress.GitHubAccess{APIOrigin: gs.APIOrigin, GitOrigin: gs.GitOrigin, Gates: gateConfig(projectGates), RepoGates: linkedGates}
			if gs.Agent || p.GitIdentity == nil {
				p.GitIdentity = &gs.GitIdentity
			}
		}
	}
	p.GitHosts = gitInsteadOf(repos, hosts)
	if p.Gh != nil {
		p.GitHosts = withGitHubHost(p.GitHosts)
	}
	// 托管仓库的条目不看令牌（出站代理在本地服务，不注入令牌），放在最后，与其它主机的条目一起按字典序排列。
	if len(hostedEntries) > 0 {
		p.GitHosts = append(p.GitHosts, hostedEntries...)
		sort.Strings(p.GitHosts)
	}
	// git 出站策略（契约 §5）：有 https 项目仓库或关联仓库的 orb 只放行这些仓库（读写）；否则任意仓库只读（GitRepos 为空）。
	// 下发了 GitHub 凭据时 github.com 不受此限（egress 按 Policy.GitHub 放行），其它 PAT 主机照旧。
	for _, r := range repos {
		n := egress.NormalizeRepo(r.path)
		if !slices.Contains(plan.Egress.GitRepos[r.host], n) {
			plan.Egress.GitRepos[r.host] = append(plan.Egress.GitRepos[r.host], n)
		}
	}
	if d.Home != nil {
		// 不可信 orb 的模型访问只走出站代理（/llm/）：环境变量降级会把真实的模型密钥放进 orb，关掉
		opts := agentcfg.RenderOptions{NoEnvFallback: orb.Untrusted}
		home, rendered, _, err := d.renderHome(resolver, opts, nil)
		if err != nil {
			return plan, err
		}
		if orb.Untrusted {
			home = filterUntrustedMCP(home, allow)
		}
		p.OmpHome = home
		// 环境变量降级的模型密钥优先于同名的 env 密钥与项目环境变量（模型供应商密钥只在全局）。
		for k, v := range rendered.Env {
			p.Env[k] = v
		}
		for k, v := range rendered.Routes {
			plan.Egress.Routes[k] = v
		}
	}
	// 项目级 omp 配置（M12.2）：属于项目即下发（没有文件也给空清单，orbd 据此清空镜像）；原样下发，不经
	// agentcfg.Render（项目层没有 models.yml，也不解析 ${oryn:secret:…}）。
	if prj != nil && d.Projects != nil {
		cfg, err := ProjectConfigOf(d.Projects, prj.ID)
		if err != nil {
			return plan, err
		}
		if orb.Untrusted {
			cfg.Files = filterUntrustedMCP(cfg.Files, allow)
		}
		p.ProjectConfig = cfg
	}
	if orb.CheckOnly {
		// 检查环境只看代码、跑测试：MCP 服务器与 SSH 主机能改到主人别处的东西，都不给
		p.OmpHome = filterUntrustedMCP(p.OmpHome, nil)
		if p.ProjectConfig != nil {
			p.ProjectConfig.Files = filterUntrustedMCP(p.ProjectConfig.Files, nil)
		}
	}
	// M43：全局与项目层 mcp.json 里的 OAuth 服务器改写成经出站代理 /mcp/<key>，令牌由控制面注入，不进 orb。
	if err := rewriteOrbMCP(&plan, p.OmpHome, mcpEnv); err != nil {
		return plan, err
	}
	if p.ProjectConfig != nil {
		if err := rewriteOrbMCP(&plan, p.ProjectConfig.Files, mcpEnv); err != nil {
			return plan, err
		}
	}
	if d.SSH != nil && !orb.CheckOnly {
		cfg, err := d.SSH.OrbConfig(ctx, orb)
		if err != nil {
			return plan, fmt.Errorf("读取 SSH 主机: %w", err)
		}
		p.SSH = cfg
	}
	if undeliverable.err == nil {
		undeliverable.err = checkDeliverable(p)
	}
	return plan, undeliverable.orNil()
}

// undeliverableError 表示下发参数不完整（env 密钥解不开、两层配置合计过大）、不能下发，但出站策略已完整生成：它不需要
// 这些内容，照常使用，免得一处写错停掉这台 orb 的全部模型请求。
type undeliverableError struct{ err error }

func (e *undeliverableError) Error() string { return e.err.Error() }
func (e *undeliverableError) Unwrap() error { return e.err }

// note 记下密钥解不开（第一次）并返回 nil；其余错误原样返回。
func (e *undeliverableError) note(err error) error {
	if !errors.Is(err, secrets.ErrUnreadable) {
		return err
	}
	if e.err == nil {
		e.err = err
	}
	return nil
}

func (e *undeliverableError) orNil() error {
	if e.err == nil {
		return nil
	}
	return e
}

// rewriteOrbMCP 改写下发清单 files 里的 mcp.json（M43，agentcfg.RewriteMCP，base 为 orb 内出站代理地址）并把其中的
// OAuth 服务器写进出站策略：路由键相同（全局与项目层配了同一个服务器）时合并 Names。有 OAuth 路由时设 MCPOrbOpen。
// 文件不是合法 JSON 时原样下发、只记日志（与改写前相同，omp 自己也读不了）。
func rewriteOrbMCP(plan *SetupPlan, files []apigen.LinkCtlOmpHomeFile, env map[string]string) error {
	for i := range files {
		if files[i].Path != agentcfg.MCPFile {
			continue
		}
		content, err := base64.StdEncoding.DecodeString(files[i].ContentB64)
		if err != nil {
			return fmt.Errorf("解码 mcp.json: %w", err)
		}
		out, routes, err := agentcfg.RewriteMCP(content, env, "http://"+agentcfg.EgressAddr)
		if err != nil {
			slog.Warn("orbs: mcp.json 无法解析，原样下发", "err", err)
			continue
		}
		files[i].ContentB64 = base64.StdEncoding.EncodeToString(out)
		for _, srv := range routes {
			if plan.Egress.MCP == nil {
				plan.Egress.MCP = map[string]egress.MCPRoute{}
			}
			route, ok := plan.Egress.MCP[srv.RouteKey]
			if !ok {
				route = egress.MCPRoute{URL: srv.URL, Headers: srv.Headers, OAuthKey: srv.RouteKey}
			}
			if !slices.Contains(route.Names, srv.Name) {
				route.Names = append(route.Names, srv.Name)
			}
			plan.Egress.MCP[srv.RouteKey] = route
			plan.Egress.MCPOrbOpen = true
		}
	}
	return nil
}

// withoutBotsOnlyMCP 返回删掉了 mcp.json 里 botsOnly 服务器的文件表（agentcfg.StripBotsOnlyMCP），用于下发给工作 orb、
// runner 的全局层与项目层：这些服务器只交给协调宿主上的 Bots（coordinatorMCP 读的是未经此函数的原始全局层）。
// 有改动时返回新表，不改入参；mcp.json 解析不了而又出现了标记字段时整个文件不下发（失败关闭）。
func withoutBotsOnlyMCP(files map[string][]byte) map[string][]byte {
	raw, ok := files[agentcfg.MCPFile]
	if !ok {
		return files
	}
	out, removed, err := agentcfg.StripBotsOnlyMCP(raw)
	switch {
	case err == nil && len(removed) == 0:
		return files
	case err != nil && !bytes.Contains(raw, []byte(`"`+agentcfg.MCPBotsOnlyKey+`"`)):
		// 解析不了、也没有标记：原样下发（omp 自己也读不了）
		return files
	}
	files = maps.Clone(files)
	if err != nil {
		slog.Warn("orbs: mcp.json 无法解析且含 botsOnly 标记，不下发", "err", err)
		delete(files, agentcfg.MCPFile)
		return files
	}
	files[agentcfg.MCPFile] = out
	return files
}

// ProjectConfigOf 读项目层并生成下发清单（按路径排序，没有文件时是非 nil 的空清单）。orb 随 setup.run / omphome.apply
// 下发；runner 线程用 RunnerProjectConfigOf。
func ProjectConfigOf(projects ProjectConfigs, projectID string) (*apigen.LinkCtlProjectConfig, error) {
	files, modes, err := projects.Load(projectID)
	if err != nil {
		return nil, fmt.Errorf("读取项目 omp 配置: %w", err)
	}
	return &apigen.LinkCtlProjectConfig{Files: ompFiles(withoutBotsOnlyMCP(files), modes)}, nil
}

// RunnerProjectConfigOf 是 runner 线程随 agent.start 交付的项目层（M21）：项目层文件并入 extra（如线程项目主机合成的
// ssh.json，0600，同名覆盖），再过一遍 screen（无密钥投递校验，见 RunnerScreen），返回下发清单与扣下的文件。一个文件
// 都不剩时清单为 nil（不带项目层）。
func RunnerProjectConfigOf(projects ProjectConfigs, projectID string, extra map[string][]byte, screen func(map[string][]byte) []agentcfg.Withheld) (*apigen.LinkCtlProjectConfig, []agentcfg.Withheld, error) {
	stored, storedModes, err := projects.Load(projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("读取项目 omp 配置: %w", err)
	}
	files, modes := maps.Clone(stored), maps.Clone(storedModes)
	if files == nil {
		files = map[string][]byte{}
	}
	if modes == nil {
		modes = map[string]os.FileMode{}
	}
	for p, b := range extra {
		files[p], modes[p] = b, 0o600
	}
	files = withoutBotsOnlyMCP(files)
	withheld := screen(files)
	if len(files) == 0 {
		return nil, withheld, nil
	}
	return &apigen.LinkCtlProjectConfig{Files: ompFiles(files, modes)}, withheld, nil
}

// renderHome 读全局 omp-home 并按 opts 变换（models.yml 的密钥换成占位符、baseUrl 改写到出站代理），返回下发清单与
// 变换结果（路由、降级的环境变量）。screen 非 nil 时（runner）对变换后的文件做无密钥投递校验，扣下的文件不进清单。
func (d *DefaultSetup) renderHome(resolver agentcfg.Resolver, opts agentcfg.RenderOptions, screen func(map[string][]byte) []agentcfg.Withheld) ([]apigen.LinkCtlOmpHomeFile, agentcfg.Rendered, []agentcfg.Withheld, error) {
	files, err := d.Home.LoadAll()
	if err != nil {
		return nil, agentcfg.Rendered{}, nil, fmt.Errorf("读取 omp-home: %w", err)
	}
	delete(files, "ssh.json") // M18：orb 内的 ssh.json 由 SSH 网关生成；旧部署可能在中央配置里存过原始文件
	files = withoutBotsOnlyMCP(files)
	modes, err := d.Home.Modes()
	if err != nil {
		return nil, agentcfg.Rendered{}, nil, fmt.Errorf("读取 omp-home 权限: %w", err)
	}
	opts.Builtins = d.builtins()
	rendered, err := agentcfg.RenderWith(files, resolver, opts)
	if err != nil {
		return nil, agentcfg.Rendered{}, nil, fmt.Errorf("变换 omp-home: %w", err)
	}
	var withheld []agentcfg.Withheld
	if screen != nil {
		withheld = screen(rendered.Files)
	}
	return ompFiles(rendered.Files, modes), rendered, withheld, nil
}

// KnownSecrets 返回已知密钥的明文（名 → 值），供 runner 的无密钥投递校验（agentcfg.ScreenSecrets）使用；与分享前的
// 密钥扫描同一来源（密钥库全部值 + SSH 密码登录主机的密码）。
type KnownSecrets func(ctx context.Context) (map[string]string, error)

// RunnerScreen 返回 runner 下发前的无密钥投递校验（M21）：known 为 nil 时只查形似密钥的串。读已知密钥失败时返回错误，
// 调用方不带着未经校验的文件下发。
func RunnerScreen(ctx context.Context, known KnownSecrets) (func(map[string][]byte) []agentcfg.Withheld, error) {
	var vals map[string]string
	if known != nil {
		v, err := known(ctx)
		if err != nil {
			return nil, fmt.Errorf("读取已知密钥: %w", err)
		}
		vals = v
	}
	return func(files map[string][]byte) []agentcfg.Withheld { return agentcfg.ScreenSecrets(files, vals) }, nil
}

// planRunner 是 runner 的下发参数（M21，只经 omphome.apply 使用）：全局 omp-home（模型改写到 runner 本机常驻的出站
// 通道 agentcfg.EgressAddr，关闭环境变量降级）与 SSH 主机；不带 GitHub、git 主机、git 身份、env 密钥与脚本。出站策略
// 只有模型路由，git 一律拒绝（runner 的出站通道另由 runnerEgressHandler 只放 /llm/ 与 /memory/）。runner 是用户自己的
// 机器，下发的文件里不得有密钥明文：变换后的文件再过一遍无密钥投递校验（RunnerScreen），命中的扣下不发，记在
// SetupPlan.Withheld（applyOrb 写进 orb 事件备注）。
//
// runner 的常驻 orb 不属于任何项目（project_id 恒为空），同一台 runner 上可以同时跑多个项目的线程，而一台 runner 只有
// 一份 omp-home：项目层不在这里下发，而是按线程随 agent.start 交付（threads 的 runnerProjectConfig，含该线程项目的
// SSH 主机）；这里的 SSH 只有全局主机。
func (d *DefaultSetup) planRunner(ctx context.Context, orb db.Orb) (SetupPlan, error) {
	plan := SetupPlan{
		Params: apigen.LinkCtlSetupRunParams{
			GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{},
		},
		Egress: egress.Policy{Routes: map[string]egress.Route{}, GitRepos: map[string][]string{}, NoGit: true},
	}
	p := &plan.Params
	if d.Home != nil {
		var resolver agentcfg.Resolver = emptyResolver{}
		if d.Vault != nil {
			resolver = d.Vault
		}
		screen, err := RunnerScreen(ctx, d.KnownSecrets)
		if err != nil {
			return plan, err
		}
		home, rendered, withheld, err := d.renderHome(resolver, agentcfg.RenderOptions{NoEnvFallback: true}, screen)
		if err != nil {
			return plan, err
		}
		p.OmpHome, plan.Withheld = home, withheld
		for k, v := range rendered.Routes {
			plan.Egress.Routes[k] = v
		}
	}
	if d.SSH != nil {
		cfg, err := d.SSH.OrbConfig(ctx, orb)
		if err != nil {
			return plan, fmt.Errorf("读取 SSH 主机: %w", err)
		}
		p.SSH = cfg
	}
	if err := checkDeliverable(p); err != nil {
		return plan, err
	}
	return plan, nil
}

// ctlEnvelope 是 ctl 请求在 params 之外（id、method、换行）的开销上界。
const ctlEnvelope = 4 << 10

// checkDeliverable 在参数编码后放不进单行 ctl 消息（link.MaxCtlLineBytes）时返回说明两层大小的错误，代替 ctl 写入时
// 才报的「line too long」。写入接口已按 agentcfg.DeliveryBudget 限住两层合计，这里拦的是此前存下的超限配置；
// 两层按 EntrySize 口径粗算不超预算即放行，超了才真正编码一次参数量准确大小。
func checkDeliverable(p *apigen.LinkCtlSetupRunParams) error {
	layer := func(files []apigen.LinkCtlOmpHomeFile) int64 {
		var n int64
		for _, f := range files {
			n += int64(len(f.ContentB64)) + agentcfg.EntrySize(f.Path, 0)
		}
		return n
	}
	global := layer(p.OmpHome)
	var project int64
	if p.ProjectConfig != nil {
		project = layer(p.ProjectConfig.Files)
	}
	if global+project <= agentcfg.DeliveryBudget {
		return nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("编码 setup 参数: %w", err)
	}
	if len(b)+ctlEnvelope <= link.MaxCtlLineBytes {
		return nil
	}
	const mib = 1 << 20
	return fmt.Errorf("agent 配置编码后 %.1f MiB（全局 %.1f MiB、项目 %.1f MiB），超过单次下发上限 %d MiB：请在设置或项目的 agent 配置里删减文件",
		float64(len(b))/mib, float64(global)/mib, float64(project)/mib, link.MaxCtlLineBytes/mib)
}

// ompFiles 把配置文件按路径排序生成下发清单（权限缺省 0644，内容 base64）；没有文件时返回空切片而不是 nil。
func ompFiles(files map[string][]byte, modes map[string]os.FileMode) []apigen.LinkCtlOmpHomeFile {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	out := make([]apigen.LinkCtlOmpHomeFile, 0, len(paths))
	for _, path := range paths {
		mode := os.FileMode(0o644)
		if m, ok := modes[path]; ok {
			mode = m.Perm()
		}
		out = append(out, apigen.LinkCtlOmpHomeFile{
			Path: path, Mode: int(mode), ContentB64: base64.StdEncoding.EncodeToString(files[path]),
		})
	}
	return out
}

// gitRepo 是项目（或关联项目）的 https 仓库：主机（小写）与仓库路径（保留原大小写，去掉 .git 后缀）。
type gitRepo struct{ host, path string }

// gitInsteadOf 生成 setup 的 GitHosts 条目：有项目仓库或关联仓库时只覆盖这些仓库地址（`host/owner/repo`，且仅当该主机
// 配置了令牌），同主机其它地址照常直连公网；一个都没有时覆盖每个有令牌的主机（egress 只读放行）。结果按字典序排列。
func gitInsteadOf(repos []gitRepo, tokenHosts []string) []string {
	out := []string{}
	if len(repos) > 0 {
		for _, r := range repos {
			e := r.host + "/" + r.path
			if slices.ContainsFunc(tokenHosts, func(h string) bool { return strings.EqualFold(h, r.host) }) && !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	} else {
		out = append(out, tokenHosts...)
	}
	sort.Strings(out)
	return out
}

// unionHosts 合并全局与项目的 git 令牌主机（M24 阶段 ④）：全局在前，项目主机只在全局里没有（不分大小写）时追加。
func unionHosts(global, project []string) []string {
	out := slices.Clone(global)
	for _, h := range project {
		if !slices.ContainsFunc(out, func(g string) bool { return strings.EqualFold(g, h) }) {
			out = append(out, h)
		}
	}
	return out
}

// withGitHubHost 把 GitHosts 中 github.com 的条目（整主机或只覆盖项目仓库）换成一条整主机条目（M15：OAuth 令牌不按仓库
// 收窄，orb 内任意 github.com 仓库都经出站代理），结果按字典序排列。
func withGitHubHost(entries []string) []string {
	out := slices.DeleteFunc(entries, func(e string) bool {
		host, _, _ := strings.Cut(e, "/")
		return strings.EqualFold(host, "github.com")
	})
	out = append(out, "github.com")
	sort.Strings(out)
	return out
}

// HTTPSRepo 解析 https://host/owner/repo(.git) 形式的仓库地址（GitLab 子组等多段路径整体作为仓库路径）：
// 返回小写主机与保留原大小写、去掉 .git 的仓库路径。
// 路径段含 `.`、`..`、空段或 git 配置键不能容纳的字符时不视为可放行的仓库。
func HTTPSRepo(raw string) (host, path string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", false
	}
	p := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	segs := strings.Split(p, "/")
	if len(segs) < 2 {
		return "", "", false
	}
	for _, s := range segs {
		if !repoSegRe.MatchString(s) || s == "." || s == ".." {
			return "", "", false
		}
	}
	return strings.ToLower(u.Hostname()), p, true
}

var repoSegRe = regexp.MustCompile(`^[A-Za-z0-9_~][A-Za-z0-9._~-]*$`)

// HostedCloneURL 是 Oryn 托管仓库（M24 阶段 ③）的克隆地址：<public_url>/git/<projectID>.git。
// 放在这里而不是 internal/repos：repos 引用 orbs（HTTPSRepo），反过来会成环。
func HostedCloneURL(publicURL, projectID string) string {
	return strings.TrimSuffix(publicURL, "/") + "/git/" + projectID + ".git"
}

// hostedGitEntry 由托管仓库的克隆地址生成 GitHosts 条目（`host[:port]/<前缀>/git/<id>.git`，orbd 据此写 insteadOf 与
// `http.http://<host>/.proxy`）与出站代理的托管路由。地址不是 http(s)、带 userinfo / 查询 / 片段，或主机、路径段含
// git 配置键不接受的字符时 ok 为假（规则同 orbd 的 validGitEntry）。
func hostedGitEntry(cloneURL, projectID string) (entry string, route egress.HostedGitRoute, ok bool) {
	u, err := url.Parse(cloneURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!gitHostKeyRe.MatchString(u.Host) {
		return "", route, false
	}
	segs := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segs) < 2 {
		return "", route, false
	}
	for _, s := range segs {
		if !repoSegRe.MatchString(s) || s == "." || s == ".." {
			return "", route, false
		}
	}
	host := strings.ToLower(u.Host)
	return host + u.Path, egress.HostedGitRoute{Host: host, Repo: egress.NormalizeRepo(u.Path), ProjectID: projectID}, true
}

// gitHostKeyRe 是 GitHosts 条目里的主机（可带端口），同 orbd 的 gitHostRe。
var gitHostKeyRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)

type emptyResolver struct{}

func (emptyResolver) Lookup(string) (string, string, error) { return "", "", secrets.ErrNotFound }
func (emptyResolver) SecretByID(context.Context, string) (string, []string, error) {
	return "", nil, secrets.ErrNotFound
}

// gitIdentity 在名字与邮箱都非空时返回身份，否则 nil（半套覆盖不生效）。
func gitIdentity(name, email *string) *apigen.GitIdentity {
	if nonEmpty(name) == nil || nonEmpty(email) == nil {
		return nil
	}
	return &apigen.GitIdentity{Name: *name, Email: *email}
}

func nonEmpty(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

// prevURLs 解析项目的 github_prev_urls（JSON 字符串数组，M14）；解析失败或为空时返回 nil。
func prevURLs(raw string) []string {
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}
