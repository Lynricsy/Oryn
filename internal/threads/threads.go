package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fault"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// CreateParams 是新建线程的参数（对应 `POST threads` 请求体）。
type CreateParams struct {
	ProjectID string
	Prompt    string
	Images    []apigen.ImageContent
	// HomeDraft 非空时，在写入首批命令的同一事务里认领首页草稿。
	HomeDraft *apigen.ComposerDraftClaim
	// OrbID 非空时挂到已有 orb；否则新建 orb（Provider / Type 为空时由 orbs 取默认）。
	OrbID          string
	Provider, Type string
	Model          *apigen.ModelRef
	ThinkingLevel  string
	Title          string
	// TitleProvisional 为真时 Title 只是占位标题（agent 派出线程时给的标题）：写入时 title_source 仍为 auto、不发
	// set_session_name，omp 按标题规则自动命名后照常取代它，与主人新建的普通线程命名一致。
	TitleProvisional bool
	Labels           []string
	// Attachments 是已上传附件的 id：建线程时绑定，首条提示词在 orb 与 agent 就绪、附件投递之后才下发。
	Attachments []string
	// BrowserProfileID 是新 orb 选用的浏览器 Profile（M8）：nil = 项目默认；空串 = 不用；否则为 bpf_…。
	// 只对新建 orb 有效；挂到已有 orb 时给非空值 → invalid。
	BrowserProfileID *string
	// ProfileMode 是选用方式（空 = exclusive）。
	ProfileMode apigen.BrowserProfileMode
	// SpaceID 非空时新线程加入该 Space（M9；须存在）。
	SpaceID string
	// ParentThreadID 是发起它的线程（协调对话或 orb 内 agent，M9）。
	ParentThreadID string
	// ScheduleID / ScheduleRun 记录创建它的「新建线程」定时与运行序号（M9）。
	ScheduleID  string
	ScheduleRun int64
	// Tag 非空时跟踪首条提示词的终态：恰好得到一次 Observer.TurnEnded（契约 C1）；空 = 不跟踪。
	Tag string
	// RunnerID 非空时线程跑在该 runner 上（M11b，与 OrbID / Provider / Type 互斥）：Dir 是工作目录（须在 runner 声明的
	// 目录之内）；Worktree 非空时先在 Dir 旁边建同名 worktree，线程的工作目录取它；ShareDir 为真时允许与其它线程共用 Dir。
	RunnerID, Dir string
	Worktree      string
	ShareDir      bool
	// Role 非空时新线程以该 omp 模型 role 开场：首批命令在 prompt 之前先发 oryn_select_model{role, startup:true}（写入模型
	// 来源记录，回合头据此显示 role 身份）；给了 ThinkingLevel 时放进同一帧的 thinkingLevel，用户选的思考档位压过 role
	// 自带的档位。会话已被 plan.defaultOnStartup 带进计划模式时 Core 把它记作进入前基线，退出计划模式时切到它。
	// 只作用于首条提示词：之后 agent 重启时不再重选（会话里已有模型来源记录）。
	Role string
	// StartMode 非空时在开场 role 之后设置模式。plan / vibe / precise 等 Core 确认开启后才下发首条 prompt；
	// goal / guided-goal / loop 由 Core 直接提交首轮，不另发 prompt。guided-goal 允许不带初始目标；
	// loop 的 Prompt 是 `/loop` 参数原文；带 --while / --until 条件而 Core 太旧时按开场被拒处理（见 checkLoopConditionLocked）。
	// 被拒绝时首条任务不发（见 queueStartGateLocked）。
	StartMode string
	// Automation 为真表示由全自动入口创建——GitHub 触发、项目级定时、发布哨兵（M14 / M15）：新 orb 的 GitHub 身份由
	// GitHub.ResolveAutomationSlot 决定（R6），回退到我的账号时把回退提示追加到首条提示词末尾（Q6）。
	Automation bool
	// Untrusted 与 Automation 同用：入口由不可信输入驱动（「任何人」档规则、外部 PR 评审、没有写权限的人触发，M15 Q6）。身份只用 Agent 账号，
	// Agent 槽位不可用时 Create 原样返回 GitHub.ResolveAutomationSlot 的错误，不回退、不建线程。
	Untrusted bool
	// InitTx 非 nil 时在写线程行与首批命令的同一事务里执行（SetThreadStartupFrames 之后），threadID 是新线程的 id：
	// 调用方据此写入与线程同生共死的初始化（如 GitHub 任务的 review_only，M15）。返回错误时整个 Create 失败，
	// 按建线程失败清理（删本次新建的 orb、worktree），不下发任何帧。
	InitTx func(ctx context.Context, q *db.Queries, threadID string) error
	// Cwd 是线程的工作目录（M23）：只能与 OrbID 同用，且那台 orb 必须是 box；由 API 层从 executor.kind = box
	// 经 boxes.ThreadTarget 解析得出（`~` 或 `~/apps/<app>/current[/<root>]`），从不来自客户端。
	Cwd string
	// AgentRole / AppendSystemPrompt / AllowedTools 是按 subagent 配置启动普通工作线程时的设置：
	// 持久化在 threads 表里，唤醒与重启沿用；AgentRole 记录所用的 subagent 角色名，AppendSystemPrompt 经
	// --append-system-prompt 追加到工作线程系统提示词，AllowedTools 为允许的内置工具白名单（空 = 不限制）。
	AgentRole          string
	AppendSystemPrompt string
	AllowedTools       []string
	// OriginBotID 是派出这条线程的 Bot（M48，写 threads.origin_bot_id；主 Bot 为 bots.PrimaryID）；空 = 没有 Bot 来源
	// （主人手动建的、Space 协调者派出的、不交给助手的自动来料）。注意与 bot_id 的 NULL = 主 Bot 相反。
	OriginBotID string
	// AutoPrompt 为真表示首条提示词不是主人写的，又不带 Tag（别的线程派出的、发版哨兵的）：没送达退回时只能复制或丢弃，不能以主人
	// 身份再发。不改消息的来源（它还决定完成时通不通知主人）。
	AutoPrompt bool
	// BotOnly 为真时新线程是 Bot 线程（threads.bot_only）：只在 OriginBotID 那个 Bot 的界面出现、不进线程侧栏，其余与普通
	// 工作线程相同。只能用于有 Bot 来源、无项目、无 Space 的线程（项目与 Space 里的线程一律显示）。
	BotOnly bool
	// Muted 为真时新线程静音（threads.muted）：不发通知。主人之后可以用 Patch 开关。
	Muted bool
	// Hidden 为真时新线程不进线程列表、搜索与推送（threads.hidden）：换人查的检查对话。
	Hidden bool
	// LinkedProjects / LinkedNames 是新 orb 上要挂载的关联仓库（M53；至多一个非 nil）：前者按项目 id（REST），后者按
	// 挂载名（orb 内派线程）。nil = 取项目里 autoMount 的关联；指向空切片 = 不挂。只对新开 orb 的工作线程有效：
	// Runner、box、挂到已有 orb 时给非空列表 → invalid；不可信线程给非空列表 → invalid，省略时不挂。
	LinkedProjects *[]string
	LinkedNames    *[]string
}

// maxRoleLen 是新建线程时 role 名的长度上限（字节），与 role 头像接口的校验一致。
const maxRoleLen = 128

// githubIdentity 决定新 orb 的 GitHub 身份槽位（M14 / M15 R6）：不可信线程只用 Agent 账号（含不可信父线程派生的子线程，
// M38；Create 已确认 s.gh 非 nil）；其余 orb 内派生的子线程沿用父线程 orb 的身份；全自动入口按
// GitHub.ResolveAutomationSlot；其余一律 user。note 非空时是要写进线程的回退提示。
func (s *Service) githubIdentity(ctx context.Context, p CreateParams) (slot, note string, err error) {
	if p.Untrusted {
		return s.gh.ResolveAutomationSlot(ctx, true)
	}
	if p.ParentThreadID != "" {
		parent, err := s.st.Q.GetThread(ctx, p.ParentThreadID)
		if err == nil && parent.OrbID != nil {
			if o, err := s.st.Q.GetOrb(ctx, *parent.OrbID); err == nil && o.GithubIdentity != "" {
				return o.GithubIdentity, "", nil
			}
		}
		return "user", "", nil
	}
	if p.Automation && s.gh != nil {
		return s.gh.ResolveAutomationSlot(ctx, false)
	}
	return "user", "", nil
}

// CodeGithubAgentRequired 是不可信线程要求 Agent GitHub 账号、而它不可用时的错误码（M38，HTTP 409；与 github 包同名码一致）。
const CodeGithubAgentRequired = "github_agent_required"

// restrictUntrusted 落实不可信线程的规则（M38 第 3 节，全部在建 orb 之前）：父线程或它的 orb 不可信时子线程继承（Untrusted 且
// Automation；旧的 fork 只有 orb 带着标记）；不可信线程必须全自动、只能新建 orb、不用浏览器 Profile（nil 改成空串，不走项目默认，D6），GitHub
// 未接入时失败关闭（不回落到我的账号）。
func (s *Service) restrictUntrusted(ctx context.Context, p *CreateParams) error {
	if p.ParentThreadID != "" && !p.Untrusted {
		parent, err := s.st.Q.GetThread(ctx, p.ParentThreadID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		tainted := err == nil && parent.Untrusted
		if err == nil && !tainted && parent.OrbID != nil {
			o, err := s.st.Q.GetOrb(ctx, *parent.OrbID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			tainted = err == nil && o.Untrusted
		}
		if tainted {
			p.Untrusted, p.Automation = true, true
		}
	}
	if !p.Untrusted {
		return nil
	}
	switch {
	case !p.Automation:
		return errf("invalid", "untrusted threads must be automation threads")
	case p.OrbID != "" || p.RunnerID != "" || p.Cwd != "":
		return errf("invalid", "untrusted threads can only run on a new orb")
	case p.BrowserProfileID != nil && *p.BrowserProfileID != "":
		return errf("invalid", "untrusted threads cannot use a browser profile")
	case s.gh == nil:
		return errf(CodeGithubAgentRequired, "untrusted threads need the Agent GitHub account, and GitHub is not configured")
	}
	p.BrowserProfileID = new("")
	return nil
}

// orbAutomation 决定新 orb 是否标为全自动（M18 D3）：orb 内派生的子线程沿用父线程 orb 的标记，其余取 p.Automation。
// 子线程本身带了 Automation 时同样标为全自动（只会更严）。
func (s *Service) orbAutomation(ctx context.Context, p CreateParams) bool {
	if p.ParentThreadID != "" {
		parent, err := s.st.Q.GetThread(ctx, p.ParentThreadID)
		if err == nil && parent.OrbID != nil {
			if o, err := s.st.Q.GetOrb(ctx, *parent.OrbID); err == nil && o.Automation {
				return true
			}
		}
	}
	return p.Automation
}

// orbCreateErr 是建不成环境的错误。数据库忙、磁盘满不是这次请求的问题，原样上抛（接口回 503 / 507），不说成请求有误。
func orbCreateErr(prefix string, err error) error {
	if _, code, _ := fault.Public(err); code != fault.CodeInternal {
		return err
	}
	return errf("orb_create_failed", prefix+err.Error())
}

// Create 按 H4.3 新建线程：建线程（provisioning）→ 需要时建 orb 并入队 spawn → orb ready 后 agent.start → 首条 prompt。
func (s *Service) Create(ctx context.Context, p CreateParams) (apigen.Thread, error) {
	if p.StartMode != StartModeGuidedGoal && strings.TrimSpace(p.Prompt) == "" && len(p.Images) == 0 && len(p.Attachments) == 0 {
		return apigen.Thread{}, errf("invalid", "prompt, images or attachments required")
	}
	switch p.StartMode {
	case "", StartModePlan, StartModeVibe, StartModePrecise:
	case StartModeGoal, StartModeGuidedGoal, StartModeLoop:
		// 这些命令没有独立的 prompt 帧来携带图片、附件或自动化投递标签。
		if len(p.Images) > 0 || len(p.Attachments) > 0 || p.Tag != "" {
			return apigen.Thread{}, errf("invalid", p.StartMode+" start mode takes no images, attachments or delivery tag")
		}
	default:
		return apigen.Thread{}, errf("invalid", "startMode must be plan, vibe, precise, goal, guided-goal or loop")
	}
	// 首条提示词直接落库、不经 Command 的路由：同样拦下会换会话文件的内置斜杠命令；runner 线程的 SSH 判定要等解析出 orb
	if err := checkStartupPrompt(p.Prompt, p.RunnerID == ""); err != nil {
		return apigen.Thread{}, err
	}
	role := strings.TrimSpace(p.Role)
	if len(role) > maxRoleLen || strings.ContainsFunc(role, unicode.IsControl) {
		return apigen.Thread{}, errf("invalid", "invalid role")
	}
	if len(p.Attachments) > 0 {
		if s.attach == nil {
			return apigen.Thread{}, errf("invalid", "attachments are not supported")
		}
		// 预检在建 orb 之前：附件不存在或属于别的线程时不白建 orb
		if err := s.attach.Check(ctx, p.Attachments); err != nil {
			return apigen.Thread{}, asThreadErr(err)
		}
	}
	if err := CheckWithheld(ctx, s.st.Q, "", imageRefs(p.Images)); err != nil {
		return apigen.Thread{}, err
	}
	if p.BotOnly && (p.OriginBotID == "" || p.ProjectID != "" || p.SpaceID != "") {
		return apigen.Thread{}, errf("invalid", "a bot-only thread needs an origin bot and no project or space")
	}
	if p.ProjectID != "" {
		prj, err := s.st.Q.GetProject(ctx, p.ProjectID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return apigen.Thread{}, errf("not_found", "project not found")
			}
			return apigen.Thread{}, err
		}
		if code, msg := orbs.RepoPause(prj.GithubRepoID, prj.GithubBindStatus); code != "" {
			return apigen.Thread{}, errf(code, msg)
		}
	}
	if p.Provider == orbs.HostProviderName {
		return apigen.Thread{}, errf(CodeCoordinatorRestricted, "provider "+orbs.HostProviderName+" is reserved for coordinator conversations")
	}
	if p.SpaceID != "" {
		// 预检在建 orb 之前（不白建 orb）；写引用的事务里再复核一次（契约 C4，见 insertThread）
		if _, err := s.st.Q.GetSpace(ctx, p.SpaceID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return apigen.Thread{}, errf("space_not_found", "space not found")
			}
			return apigen.Thread{}, err
		}
	}
	if err := s.restrictUntrusted(ctx, &p); err != nil {
		return apigen.Thread{}, err
	}
	title := cleanTitle(p.Title)
	standIn := title == ""
	if standIn {
		title, p.TitleProvisional = s.standInTitle(ctx, p.Prompt, len(p.Images), p.Attachments), true
	}
	if p.LinkedProjects != nil && p.LinkedNames != nil {
		return apigen.Thread{}, errf("invalid", "linked projects and linked names are mutually exclusive")
	}
	explicitLinked := (p.LinkedProjects != nil && len(*p.LinkedProjects) > 0) || (p.LinkedNames != nil && len(*p.LinkedNames) > 0)
	if explicitLinked && (p.RunnerID != "" || p.OrbID != "") {
		return apigen.Thread{}, errf("invalid", "linked repositories need a new orb")
	}
	explicitProfile := p.BrowserProfileID != nil && *p.BrowserProfileID != ""
	if p.OrbID != "" && explicitProfile {
		return apigen.Thread{}, errf("invalid", "browserProfileId cannot be set when attaching to an existing orb")
	}
	if p.RunnerID != "" && (p.OrbID != "" || p.Provider != "" || p.Type != "") {
		return apigen.Thread{}, errf("invalid", "a runner thread cannot also name an orb, provider or type")
	}
	if p.Cwd != "" && p.OrbID == "" {
		return apigen.Thread{}, errf("invalid", "cwd is only valid for threads on a box")
	}
	var orb db.Orb
	newOrb := false
	var rt *runnerTarget
	switch {
	case p.RunnerID != "":
		// worktree.add 在建线程行之前：失败时不留下线程
		t, err := s.prepareRunner(ctx, p)
		if err != nil {
			return apigen.Thread{}, err
		}
		rt, orb = t, t.orb
		if err := checkStartupPrompt(p.Prompt, !s.orbSSHSelfManaged(ctx, orb.ID)); err != nil {
			if rt.worktree != nil {
				s.dropWorktree(context.WithoutCancel(ctx), orb.ID, rt.worktree)
			}
			return apigen.Thread{}, err
		}
	case p.OrbID != "":
		o, err := s.st.Q.GetOrb(ctx, p.OrbID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (o.DeletedAt != nil || o.State == orbStateDeleted || o.State == "deleting")) {
			return apigen.Thread{}, errf("not_found", "orb not found")
		}
		if err != nil {
			return apigen.Thread{}, err
		}
		orb = o
		if orbs.IsRunner(o) {
			// runner 线程的工作目录只能经 runner executor 给出（校验目录、在线与 dir_in_use）；不替它猜默认目录
			return apigen.Thread{}, errf(CodeRunnerUnsupported, "use executor kind=runner with a directory to start a thread on a runner")
		}
		if o.Coordinator {
			return apigen.Thread{}, errf(CodeCoordinatorRestricted, "threads cannot be attached to the coordinator orb")
		}
		if o.PoolState != nil {
			// 池 orb 只能经认领进入线程（认领会刷新仓库并让它离开池）；直接挂上去会与对账回收竞争
			return apigen.Thread{}, errf(CodeOrbIsPooled, "orb belongs to the warm pool")
		}
		if o.Computer == 1 {
			return apigen.Thread{}, errf(CodeOrbIsComputer, "orb is the assistant's computer; threads cannot run on it")
		}
		if orbs.IsSandbox(o) {
			return apigen.Thread{}, errf("invalid", "orb is a sandbox; threads cannot run on it")
		}
		// box 的线程只能经 executor.kind = box 建（ThreadTarget 判定停机与目录）；cwd 也只对 box 有意义
		if o.Box == 1 && p.Cwd == "" {
			return apigen.Thread{}, errf(CodeOrbIsBox, "this orb is a box; start the thread with executor.kind = box")
		}
		if o.Box != 1 && p.Cwd != "" {
			return apigen.Thread{}, errf("invalid", "cwd is only valid for threads on a box")
		}
	default:
		mounts, err := s.resolveLinked(ctx, p, explicitLinked)
		if err != nil {
			return apigen.Thread{}, err
		}
		var profileID string
		switch {
		case s.profiles != nil:
			id, err := s.profiles.ResolveForNewOrb(ctx, p.BrowserProfileID, p.ProjectID, p.ProfileMode)
			if err != nil {
				return apigen.Thread{}, asThreadErr(err)
			}
			profileID = id
		case explicitProfile:
			return apigen.Thread{}, errf("invalid", "browser profiles are not supported")
		}
		slot, note, err := s.githubIdentity(ctx, p)
		if err != nil {
			return apigen.Thread{}, err
		}
		if note != "" {
			p.Prompt += "\n\n" + note
		}
		req := OrbCreate{
			Provider: p.Provider, Type: p.Type, ProjectID: p.ProjectID, BrowserProfileID: profileID, ProfileMode: string(p.ProfileMode),
			GithubIdentity: slot, Automation: s.orbAutomation(ctx, p), Untrusted: p.Untrusted,
		}
		// 预热池（M11a）：只给有项目、不选浏览器 Profile 的线程认领（Profile 须在 ready 之前装载，池 orb 早已过了那一步）；
		// 不可信线程不认领（orbs.ClaimPool 对 Untrusted 恒返回 false，M38）
		var claimed bool
		if profileID == "" && p.ProjectID != "" {
			orb, claimed = s.orbs.ClaimPool(ctx, req)
		}
		if !claimed {
			o, err := s.orbs.Create(ctx, req)
			if err != nil {
				return apigen.Thread{}, orbCreateErr("", err)
			}
			orb = o
		}
		newOrb = true
		if len(mounts) > 0 {
			// 挂载行先于线程行写入：orb 的 setup 计划在 ready 之前读到它们；失败时按建 orb 失败处理并回收这台 orb
			if err := s.orbs.MountLinked(ctx, orb.ID, mounts); err != nil {
				if derr := s.orbs.Delete(context.WithoutCancel(ctx), orb.ID); derr != nil {
					slog.Warn("threads: 删除挂载关联仓库失败后的 orb 失败", "orb", orb.ID, "err", derr)
				}
				return apigen.Thread{}, orbCreateErr("mount linked repositories: ", err)
			}
		}
	}

	id := ids.Thread()
	row := db.CreateThreadParams{
		Kind: KindWork, ID: id, OrbID: &orb.ID, TitleSource: "auto", State: StateProvisioning, SessionDir: sessionDirOf(id),
		Model: modelString(p.Model), ShortCode: shortCode(id), Untrusted: p.Untrusted,
	}
	if rt != nil {
		// 项目只作归类，不触发 clone
		row.Cwd, row.Worktree = &rt.cwd, worktreeJSON(rt.worktree)
	} else if p.Cwd != "" {
		row.Cwd = &p.Cwd
	}
	if p.SpaceID != "" {
		row.SpaceID = &p.SpaceID
	}
	if p.ParentThreadID != "" {
		row.ParentThreadID = &p.ParentThreadID
	}
	if p.ScheduleID != "" {
		row.ScheduleID, row.ScheduleRun = &p.ScheduleID, &p.ScheduleRun
	}
	if p.OriginBotID != "" {
		row.OriginBotID = &p.OriginBotID
	}
	if p.BotOnly {
		row.BotOnly = new(int64(1))
	}
	if p.Muted {
		row.Muted = new(int64(1))
	}
	if p.Hidden {
		row.Hidden = new(int64(1))
	}
	if p.ProjectID != "" {
		row.ProjectID = &p.ProjectID
	}
	if title != "" {
		row.Title = title
		if !p.TitleProvisional {
			row.TitleSource = "user"
		}
	}
	if p.ThinkingLevel != "" {
		row.ThinkingLevel = &p.ThinkingLevel
	}
	if ar := strings.TrimSpace(p.AgentRole); ar != "" {
		row.AgentRole = &ar
	}
	if ap := strings.TrimSpace(p.AppendSystemPrompt); ap != "" {
		row.AppendSystemPrompt = &ap
	}
	if toolsJSON := encodeToolsJSON(p.AllowedTools); toolsJSON != nil {
		row.AllowedTools = toolsJSON
	}
	var frames [][]byte
	if role != "" {
		// startup:true 表示这是新线程的开场 role：会话若已被 plan.defaultOnStartup 带进计划模式，Core 只把它记作进入前基线、
		// 不覆盖计划模型；思考档位放在同一帧里，避免单独的 set_thinking_level 改掉计划思考级别。
		sel := map[string]any{"type": "oryn_select_model", "role": role, "startup": true}
		if p.ThinkingLevel != "" {
			sel["thinkingLevel"] = p.ThinkingLevel
		}
		f, _ := json.Marshal(sel)
		frames = append(frames, f)
	}
	// 主会话消息入库前控制面若重启，重放仍携带同一个幂等键，Core 不会执行两次。
	startKey := ids.New("start")
	switch p.StartMode {
	case StartModeGoal:
		f, _ := json.Marshal(map[string]any{"type": startModeFrame[p.StartMode], "objective": strings.TrimSpace(p.Prompt), orynKeyField: startKey})
		frames = append(frames, f)
	case StartModeGuidedGoal:
		cmd := map[string]string{"type": startModeFrame[p.StartMode], orynKeyField: startKey}
		if initial := strings.TrimSpace(p.Prompt); initial != "" {
			cmd["initial"] = initial
		}
		f, _ := json.Marshal(cmd)
		frames = append(frames, f)
	case StartModeLoop:
		f, _ := json.Marshal(map[string]any{"type": startModeFrame[p.StartMode], "enabled": true, "args": strings.TrimSpace(p.Prompt), orynKeyField: startKey})
		frames = append(frames, f)
	default:
		if p.StartMode != "" {
			f, _ := json.Marshal(map[string]any{"type": startModeFrame[p.StartMode], "enabled": true})
			frames = append(frames, f)
		}
		frames = append(frames, p.startupPrompt(startKey))
	}
	if title != "" && !p.TitleProvisional {
		f, _ := json.Marshal(map[string]string{"type": "set_session_name", "name": title})
		frames = append(frames, f)
	}
	// 未要求 worktree、未给 shareDir 的 runner 线程独占工作目录：检查与写线程行同一事务（BEGIN IMMEDIATE 串行），
	// 并发的同目录请求恰好一条成功
	var check func(q *db.Queries) error
	if rt != nil && rt.worktree == nil && !p.ShareDir {
		check = func(q *db.Queries) error { return checkDirFreeTx(ctx, q, orb.ID, rt.cwd) }
	}
	if s.afterSpacePrecheck != nil {
		s.afterSpacePrecheck()
	}
	// 首批命令与线程行同一事务落库，应答 201 之前即已持久：重启不会丢掉已受理的提示词（CP5）
	startup := startupFrames(frames...)
	var mark *composerMark
	if err := s.insertThread(ctx, row, p.Labels, check, func(q *db.Queries) error {
		var err error
		mark, err = s.claimHomeDraftTx(ctx, q, p.HomeDraft)
		if err != nil {
			return err
		}
		if err := q.SetThreadStartupFrames(ctx, db.SetThreadStartupFramesParams{StartupFrames: startup, ID: id}); err != nil {
			return err
		}
		if len(p.Attachments) > 0 {
			if err := s.attach.BindTx(ctx, q, id, p.Attachments); err != nil {
				return err
			}
		}
		if p.InitTx != nil {
			return p.InitTx(ctx, q, id)
		}
		return nil
	}); err != nil {
		if newOrb {
			// 线程没能写入（例如 Space 在预检之后被删）：删掉本次新建的 orb，不留孤儿
			if derr := s.orbs.Delete(context.WithoutCancel(ctx), orb.ID); derr != nil {
				slog.Warn("threads: 删除建线程失败后的 orb 失败", "orb", orb.ID, "err", derr)
			}
		}
		if rt != nil && rt.worktree != nil {
			s.dropWorktree(context.WithoutCancel(ctx), orb.ID, rt.worktree)
		}
		return apigen.Thread{}, asThreadErr(err)
	}
	s.notifyHomeDraft(mark)
	// 加载线程时按 startup_frames 排队（见 get / queueStartupLocked）
	t, err := s.get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	t.mu.Lock()
	// orb 先于线程行创建：在此之前到达的 orb 事件（例如 clone 立刻失败 → failed）找不到本线程，
	// 绑定后补算一次状态。事件处理先写 orb 状态缓存再列线程，两种先后顺序都不会漏。
	s.recompute(ctx, t)
	t.mu.Unlock()
	out, err := s.Get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	if !p.Hidden {
		s.out().IndexUpsert(out)
	}
	s.publishParent(ctx, p.ParentThreadID)
	if orb.Box == 1 {
		s.boxThreadsChanged()
	}
	// 不变式：wake / scheduleStart（首条提示词因此可能开始执行）只在上面的事务提交之后发生，InitTx 写入的行此时
	// 必已可读——出站代理按线程任务现查的门禁（review_only 等）没有「线程已在跑、任务还没写」的窗口
	if standIn && title != "" {
		if t, err := s.get(ctx, id); err == nil {
			t.mu.Lock()
			t.titlePending = true
			t.mu.Unlock()
		}
	}
	if p.OrbID != "" || rt != nil {
		s.wake(id, orb.ID)
	} else if s.orbState(orb.ID) == orbStateReady {
		s.scheduleWorkStart(t, false)
	}
	return out, nil
}

func (p *CreateParams) startupPrompt(key string) []byte {
	prompt := map[string]any{"type": "prompt", "message": p.Prompt, orynKeyField: key}
	if len(p.Images) > 0 {
		prompt["images"] = p.Images
	}
	if len(p.Attachments) > 0 {
		// 随首批命令持久化：重启后仍按「投递后再下发」续作（见 queueStartupFrameLocked）
		prompt[orynAttachmentsKey] = p.Attachments
	}
	if p.Tag != "" {
		// 投递标签随首批命令持久化，下发前由 queueStartupFrameLocked 取出（契约 C1 规则 1）
		prompt[orynTagKey] = p.Tag
	}
	if p.AutoPrompt {
		prompt[orynKeptKey] = keptCopy{Auto: true}
	}
	frame, _ := json.Marshal(prompt)
	return frame
}

// resolveLinked 解析新 orb 要挂载的关联仓库（M53）。不可信线程不挂，显式给了非空列表则拒绝；没有项目或未接入关联服务时
// 省略即不挂、显式非空则拒绝；其余按 LinkedProjects / LinkedNames 经 LinkResolver 解析（nil = 项目的缺省挂载）。
func (s *Service) resolveLinked(ctx context.Context, p CreateParams, explicit bool) ([]orbs.LinkedMount, error) {
	switch {
	case p.Untrusted:
		if explicit {
			return nil, errf("invalid", "untrusted threads cannot mount linked repositories")
		}
		return nil, nil
	case p.ProjectID == "":
		if explicit {
			return nil, errf("invalid", "linked repositories need a project")
		}
		return nil, nil
	case s.links == nil:
		if explicit {
			return nil, errf("invalid", "linked repositories are not supported")
		}
		return nil, nil
	}
	var (
		mounts []orbs.LinkedMount
		err    error
	)
	if p.LinkedNames != nil {
		mounts, err = s.links.ResolveNames(ctx, p.ProjectID, p.LinkedNames)
	} else {
		mounts, err = s.links.Resolve(ctx, p.ProjectID, p.LinkedProjects)
	}
	if err != nil {
		return nil, asThreadErr(err)
	}
	return mounts, nil
}

// boxThreadsChanged 通知 box 页线程数变了（M23；Config.BoxThreadsChanged 为 nil 时无操作）。
func (s *Service) boxThreadsChanged() {
	if s.cfg.BoxThreadsChanged != nil {
		s.cfg.BoxThreadsChanged()
	}
}

// threadRetired 通知线程已归档或删除（M30：销毁它名下的沙箱；Config.ThreadRetired 为 nil 时无操作）。
func (s *Service) threadRetired(id string, deleted bool) {
	s.recoveryVersions.Delete(id)
	if v, ok := s.recoveryWaits.Load(id); ok {
		v.(*recoveryWait).cancel()
	}
	if h := s.heldAnswers.Load(); h != nil {
		h.reconcile(id)
	}
	if s.cfg.ThreadRetired != nil {
		s.cfg.ThreadRetired(id, deleted)
	}
}

// todosChanged 在线程交付使关联的项目待办自动完成之后，按项目去重通知（Config.ProjectTodosChanged 为 nil 时无操作）。
func (s *Service) todosChanged(projectIDs []string) {
	if s.cfg.ProjectTodosChanged == nil {
		return
	}
	seen := make(map[string]bool, len(projectIDs))
	for _, id := range projectIDs {
		if !seen[id] {
			seen[id] = true
			s.cfg.ProjectTodosChanged(id)
		}
	}
}

// insertThread 在一个事务里写入线程行、标签与 extra（持久化的续作）。工作线程带 Space 时，事务的第一条语句复核
// Space 仍存在（契约 C4：存储是单连接 + BEGIN IMMEDIATE，事务彼此串行，复核与写引用之间不会插入删除）。
// 线程挂在 runner 上时同样复核 runner 仍在用（删除 runner 先提交 → 建线程失败；后提交 → 其 deleted 事件必能列到本线程）。
// check 非 nil 时在写线程行之前执行（同一事务）。
func (s *Service) insertThread(ctx context.Context, row db.CreateThreadParams, labels []string, check, extra func(q *db.Queries) error) error {
	now := s.now()
	row.StateChangedAt, row.CreatedAt, row.UpdatedAt = now, now, now
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if row.Kind == KindWork && row.SpaceID != nil {
			if err := checkSpaceTx(ctx, q, *row.SpaceID); err != nil {
				return err
			}
		}
		if row.OrbID != nil {
			if err := checkOrbTx(ctx, q, *row.OrbID); err != nil {
				return err
			}
		}
		if check != nil {
			if err := check(q); err != nil {
				return err
			}
		}
		if err := q.CreateThread(ctx, row); err != nil {
			return err
		}
		if row.ForkedFromEntryID != nil && row.ParentThreadID != nil { // 副本带着同一段对话：来源不再进记忆的，副本也不进
			if err := q.CopyThreadExclusion(ctx, db.CopyThreadExclusionParams{Source: *row.ParentThreadID, Fork: row.ID}); err != nil {
				return err
			}
			if err := q.InheritOwnerMemoryBoundary(ctx, db.InheritOwnerMemoryBoundaryParams{
				Source: *row.ParentThreadID, Fork: row.ID, Now: row.CreatedAt,
			}); err != nil {
				return err
			}
		}
		if extra != nil {
			if err := extra(q); err != nil {
				return err
			}
		}
		for _, l := range labels {
			if l = strings.TrimSpace(l); l != "" {
				if err := q.AddThreadLabel(ctx, db.AddThreadLabelParams{ThreadID: row.ID, Label: l}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Get 返回线程的 API 形态。
func (s *Service) Get(ctx context.Context, id string) (apigen.Thread, error) {
	row, err := s.st.Reader().GetThreadIndex(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.Thread{}, ErrNotFound
	}
	if err != nil {
		return apigen.Thread{}, err
	}
	return s.threadAPI(ctx, &row)
}

// ListFilter 对应 `GET threads` 的查询参数。
type ListFilter struct {
	State   string
	Project string // "none" = 只要无项目线程
	// Archived 为 nil 时只返回未归档线程。
	Archived *bool
	Q        string
	// Kind 为空时只列工作线程；"all" = 全部种类；否则只列该种类（M9）。
	Kind string
	// Space 非空时只列属于该 Space 的线程（M9）。
	Space string
	// OriginBot 非空时只列 origin_bot_id 等于它的线程（M48）。
	OriginBot string
	// LinkedProject 非空时只列 orb（或已保存工作区的来源 orb）挂载了该项目的线程（M53）。
	LinkedProject string
}

// List 返回线程列表（置顶优先、最近活动优先）。
func (s *Service) List(ctx context.Context, f ListFilter) ([]apigen.Thread, error) {
	return s.list(ctx, f, false)
}

func (s *Service) list(ctx context.Context, f ListFilter, includeBothArchived bool) ([]apigen.Thread, error) {
	rq := s.st.Reader()
	kind := f.Kind
	if kind == "" {
		kind = KindWork
	}
	var archived *bool
	if !includeBothArchived {
		archived = new(deref(f.Archived))
	}
	all, err := rq.ListThreadSummaries(ctx, db.ListThreadSummariesParams{
		State: f.State, Kind: kind, Space: f.Space, Origin: f.OriginBot, Project: f.Project, Archived: archived,
	})
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return []apigen.Thread{}, nil
	}
	ids := make([]string, len(all))
	for i := range all {
		ids[i] = all[i].ID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	threadIDs := string(raw)
	labelRows, err := rq.ListLabelsForThreads(ctx, threadIDs)
	if err != nil {
		return nil, err
	}
	labels := map[string][]string{}
	for _, l := range labelRows {
		labels[l.ThreadID] = append(labels[l.ThreadID], l.Label)
	}
	// 保留 Go 的 Unicode 大小写和字面子串匹配；SQLite LIKE 的通配符和大小写规则不同。
	if q := strings.ToLower(f.Q); q != "" {
		n := 0
		for i := range all {
			t := &all[i]
			if strings.Contains(strings.ToLower(t.Title), q) || anyContains(labels[t.ID], q) {
				if n != i {
					all[n] = *t
				}
				n++
			}
		}
		all = all[:n]
		if len(all) == 0 {
			return []apigen.Thread{}, nil
		}
	}
	// 标签查询已编码线程 ID，复用底层切片收集归档与挂载来源。
	archiveIDs := ids[:0]
	for i := range all {
		t := &all[i]
		if t.WorkspaceArchiveID != nil && deref(t.OrbID) == "" {
			archiveIDs = append(archiveIDs, *t.WorkspaceArchiveID)
		}
	}
	archives, err := listThreadArchives(ctx, rq, archiveIDs)
	if err != nil {
		return nil, err
	}
	orbIDs := ids[:0]
	for i := range all {
		if id := archives.forThread(&all[i]).source; id != "" {
			orbIDs = append(orbIDs, id)
		}
	}
	orbRepos, err := listThreadRepos(ctx, rq, orbIDs)
	if err != nil {
		return nil, err
	}
	if f.LinkedProject != "" {
		n := 0
		for i := range all {
			if mountsProject(orbRepos[archives.forThread(&all[i]).source], f.LinkedProject) {
				if n != i {
					all[n] = all[i]
				}
				n++
			}
		}
		all = all[:n]
		if len(all) == 0 {
			return []apigen.Thread{}, nil
		}
	}
	// 搜索和挂载过滤缩小了结果时，工作状态只查剩下的线程。
	if len(all) != len(ids) {
		ids = ids[:len(all)]
		for i := range all {
			ids[i] = all[i].ID
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		threadIDs = string(raw)
	}
	shareRows, err := rq.ListActiveThreadShareCounts(ctx)
	if err != nil {
		return nil, err
	}
	shares := make(map[string]int, len(shareRows))
	for _, r := range shareRows {
		shares[r.ThreadID] = int(r.N)
	}
	schedRows, err := rq.ListScheduleSummaries(ctx)
	if err != nil {
		return nil, err
	}
	schedules := make(map[string]*apigen.ThreadScheduleSummary, len(schedRows))
	scheduleNow := s.now()
	for _, r := range schedRows {
		schedules[r.ThreadID] = scheduleSummary(r.Enabled, r.NextRunAt, ScheduleWait(r.QuotaPending, r.QuotaResumeAt, r.QuotaReason, scheduleNow))
	}
	pullRows, err := rq.ListThreadPullSummaries(ctx)
	if err != nil {
		return nil, err
	}
	pulls := map[string][]apigen.ThreadPull{}
	for _, r := range pullRows {
		pulls[r.ThreadID] = append(pulls[r.ThreadID], threadPullAPI(db.ListThreadPullsRow(r)))
	}
	taskRows, err := rq.ListThreadTaskSummaries(ctx)
	if err != nil {
		return nil, err
	}
	relRows, err := rq.ListThreadReleaseSummaries(ctx)
	if err != nil {
		return nil, err
	}
	// 同 threadTask：每线程按时间升序，留下最新的一条；issue 任务优先，发布哨兵只补没有 issue 任务的线程。
	tasks := make(map[string]*apigen.GitHubThreadTask, len(taskRows)+len(relRows))
	for _, r := range relRows {
		tasks[r.ThreadID] = releaseTaskAPI(r)
	}
	for _, r := range taskRows {
		tasks[r.ThreadID] = issueTaskAPI(r)
	}
	workRows, err := rq.ListThreadWorkStates(ctx, threadIDs)
	if err != nil {
		return nil, err
	}
	// 键是 workKey(线程 id, 项目 id)：主仓库一行，关联仓库各一行
	works := make(map[workKey]db.ListThreadWorkStatesRow, len(workRows))
	for _, w := range workRows {
		works[workKey{w.ThreadID, w.ProjectID}] = w
	}
	reviewRows, err := rq.ListThreadReviews(ctx)
	if err != nil {
		return nil, err
	}
	reviews := make(map[string]*apigen.ThreadReview, len(reviewRows))
	for _, r := range reviewRows {
		reviews[r.ThreadID] = s.reviewAPI(r)
	}
	var recoveries map[string]*apigen.ThreadRecovery
	if s.showRecovery(ctx) {
		rows, err := rq.ListThreadRecoveries(ctx, threadIDs)
		if err != nil {
			return nil, err
		}
		recoveries = make(map[string]*apigen.ThreadRecovery, len(rows))
		for _, row := range rows {
			recoveries[row.ThreadID] = recoverySummary(row)
		}
	}
	// 批量查询成功时也缓存未失败的 orb；查询失败仍由 orbError 按需读。
	reasons := map[string]*apigen.ThreadError{}
	for i := range all {
		if t := &all[i]; t.State == StateError && t.OrbID != nil {
			reasons[*t.OrbID] = nil
		}
	}
	if len(reasons) != 0 {
		if failedRows, err := rq.ListFailedThreadOrbs(ctx); err == nil {
			for _, fr := range failedRows {
				if _, ok := reasons[fr.OrbID]; ok {
					reasons[fr.OrbID] = newThreadError(apigen.OrbFailed, orbs.ParseFailureDetail(fr.Detail))
				}
			}
		} else {
			clear(reasons)
		}
	}
	out := make([]apigen.Thread, 0, len(all))
	for i := range all {
		t := &all[i]
		archive := archives.forThread(t)
		repos := orbRepos[archive.source]
		api := threadSummary(t, labels[t.ID])
		api.PortalURLTemplate = s.portalTemplate(t.ID)
		api.Error = s.threadError(ctx, t.ID, t.State, t.OrbID, reasons)
		api.Workspace = archive.workspace
		api.Activity = s.activityPtr(t.ID)
		api.Subagents = s.subagentsAPI(t.ID)
		if n := shares[t.ID]; n > 0 {
			api.PublicShares = &n
		}
		if t.Main == 0 {
			// 主线有多条提醒，单数的 schedule 摘要不适用
			api.Schedule = schedules[t.ID]
		}
		api.Pulls = pulls[t.ID]
		api.Review = reviews[t.ID]
		if r := recoveries[t.ID]; r != nil && (t.State != StateWorking || r.Reason == "owner_took_over") {
			api.Recovery = r
		}
		api.GithubTask = tasks[t.ID]
		if w, ok := works[workKey{t.ID, deref(t.ProjectID)}]; ok {
			api.WorkState = workStateAPI(w)
		}
		api.LinkedRepos = linkedReposAPI(t.ID, repos, works)
		out = append(out, api)
	}
	return out, nil
}

func anyContains(ls []string, q string) bool {
	for _, l := range ls {
		if strings.Contains(strings.ToLower(l), q) {
			return true
		}
	}
	return false
}

// Index 返回 WS `index` 的线程摘要（全部未归档与已归档线程；TH2-12：单遍查询避免双倍全表扫描）。
func (s *Service) Index(ctx context.Context) ([]apigen.Thread, error) {
	return s.list(ctx, ListFilter{Kind: "all"}, true)
}

// Patch 对应 `PATCH threads/{id}`：只改出现的字段；color 传空串清除，snoozedUntil 传 0 清除。
func (s *Service) Patch(ctx context.Context, id string, p apigen.ThreadPatch) (apigen.Thread, error) {
	return s.patch(ctx, id, p, false)
}

// SetMainArchived 归档或取消归档一条主线（M44：只供专职 Bot 归档与取消归档时连带主线；主线不能经 Patch 归档）。
// id 不是主线 → invalid。
func (s *Service) SetMainArchived(ctx context.Context, id string, archived bool) (apigen.Thread, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	if !t.main {
		return apigen.Thread{}, errf("invalid", "not a main conversation")
	}
	return s.patch(ctx, id, apigen.ThreadPatch{Archived: &archived}, true)
}

// patch 是 Patch 的实现；mainArchive 为真时允许归档主线（SetMainArchived）。
func (s *Service) patch(ctx context.Context, id string, p apigen.ThreadPatch, mainArchive bool) (apigen.Thread, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	if t.main && !mainArchive && ((p.Archived != nil && *p.Archived) || (p.Shipped != nil && *p.Shipped)) {
		return apigen.Thread{}, errf(CodeMainConversation, "the main conversation cannot be archived")
	}
	if t.research != "" && ((p.Archived != nil && *p.Archived) || (p.Shipped != nil && *p.Shipped)) {
		return apigen.Thread{}, errf(CodeCoordinatorRestricted, "researcher conversations cannot be archived")
	}
	if p.Muted != nil && t.kind != KindWork {
		return apigen.Thread{}, errf(CodeCoordinatorRestricted, "only work threads can be muted")
	}
	var newSpace *string // p.SpaceID 给出时的新值（nil = 移出）
	if p.SpaceID != nil {
		if t.kind != KindWork {
			return apigen.Thread{}, errf(CodeCoordinatorRestricted, "only work threads can join a Space")
		}
		if *p.SpaceID != "" {
			if _, err := s.st.Q.GetSpace(ctx, *p.SpaceID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return apigen.Thread{}, errf("space_not_found", "space not found")
				}
				return apigen.Thread{}, err
			}
			newSpace = p.SpaceID
		}
	}
	if s.afterSpacePrecheck != nil {
		s.afterSpacePrecheck()
	}
	t.mu.Lock()
	row, err := s.st.Q.GetThread(ctx, id)
	if err != nil {
		t.mu.Unlock()
		return apigen.Thread{}, err
	}
	now := s.now()
	m := db.UpdateThreadMetaParams{
		ID: id, Title: row.Title, TitleSource: row.TitleSource, Color: row.Color, Pinned: row.Pinned,
		SnoozedUntil: row.SnoozedUntil, ArchivedAt: row.ArchivedAt, Unread: row.Unread, Muted: row.Muted, UpdatedAt: now,
	}
	renamed := ""
	if p.Title != nil {
		// 清洗后为空视为没给（C9.4）
		if title := cleanTitle(*p.Title); title != "" && title != store.DisplayTitle(row.Title) {
			m.Title, m.TitleSource = title, "user"
			renamed = title
		}
	}
	if p.Color != nil {
		m.Color = nil
		if *p.Color != "" {
			m.Color = p.Color
		}
	}
	if p.Pinned != nil {
		m.Pinned = *p.Pinned
	}
	if p.Muted != nil {
		m.Muted = 0
		if *p.Muted {
			m.Muted = 1
		}
	}
	if p.SnoozedUntil != nil {
		m.SnoozedUntil = nil
		if *p.SnoozedUntil != 0 {
			m.SnoozedUntil = p.SnoozedUntil
		}
	}
	if p.Archived != nil {
		switch {
		case *p.Archived && row.ArchivedAt == nil:
			m.ArchivedAt = &now
		case !*p.Archived:
			m.ArchivedAt = nil
		}
	}
	shipped := row.ShippedAt
	if p.Shipped != nil {
		if *p.Shipped {
			shipped = &now
			if m.ArchivedAt == nil {
				// 标记为已交付即同时归档
				m.ArchivedAt = &now
			}
		} else {
			shipped = nil
		}
	}
	if p.Unread != nil {
		m.Unread = *p.Unread
	}
	var todoProjects []string // 交付使其待办自动完成的项目
	var back archivedFirstReturn
	var retireAt *int64
	if t.firstUnsent() {
		if t.first.retiring {
			retireAt = t.archivedAt
		} else if t.first.startFailed || s.orbErrored(t.orbID) {
			retireAt = m.ArchivedAt
		}
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if m.ArchivedAt != nil && row.ArchivedAt == nil && s.RecoveryEnabled() {
			if err := q.ForgetThreadRecovery(ctx, id); err != nil {
				return err
			}
		}
		if m.ArchivedAt != nil && row.ArchivedAt == nil && s.heldAnswers.Load() != nil {
			if _, err := q.StopHeldAnswers(ctx, db.StopHeldAnswersParams{ThreadID: id, SettledAt: &now}); err != nil {
				return err
			}
		}
		if _, err := q.UpdateThreadMeta(ctx, m); err != nil {
			return err
		}
		if retireAt != nil {
			if err := s.archiveFirstTx(ctx, q, t, *retireAt, &back); err != nil {
				return err
			}
		}
		if p.SpaceID != nil {
			if newSpace != nil {
				// 预检之后 Space 可能已被删：在写引用的事务里复核（契约 C4），不存在则整个事务回滚
				if err := checkSpaceTx(ctx, q, *newSpace); err != nil {
					return err
				}
			}
			if _, err := q.SetThreadSpace(ctx, db.SetThreadSpaceParams{SpaceID: newSpace, UpdatedAt: now, ID: id}); err != nil {
				return err
			}
		}
		if p.Shipped != nil {
			if err := q.SetThreadShipped(ctx, db.SetThreadShippedParams{ShippedAt: shipped, UpdatedAt: now, ID: id}); err != nil {
				return err
			}
			if *p.Shipped {
				// 关联本线程的未完成项目待办随交付自动完成；取消交付不重新打开
				ps, err := q.CompleteProjectTodosByThread(ctx, db.CompleteProjectTodosByThreadParams{ThreadID: &id, DoneAt: &now})
				if err != nil {
					return err
				}
				todoProjects = ps
			}
		}
		if p.Labels != nil {
			if err := q.ClearThreadLabels(ctx, id); err != nil {
				return err
			}
			for _, l := range p.Labels {
				if l = strings.TrimSpace(l); l != "" {
					if err := q.AddThreadLabel(ctx, db.AddThreadLabelParams{ThreadID: id, Label: l}); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	// M21：归档（含已交付顺带归档）即注销 runner 线程的 SSH 公钥，网关关闭经它认证的连接（Core 的 ssh master 不能在归档
	// 后继续开通道）；取消归档时 agent 若仍在运行，以幂等的 agent.start 取回同一把公钥重新登记
	archived := err == nil && row.ArchivedAt == nil && m.ArchivedAt != nil
	unarchived := err == nil && row.ArchivedAt != nil && m.ArchivedAt == nil && t.agentStatus == apigen.AgentStatusReady
	orbID := t.orbID
	if err == nil {
		t.unread = m.Unread
		t.archivedAt = m.ArchivedAt
		if p.Unread != nil && !*p.Unread {
			s.observer().Seen(id)
		}
		if back.item.first != nil {
			s.finishArchivedFirstLocked(t, &back)
			s.syncWaitingLocked(t)
		}
		if p.SpaceID != nil {
			t.spaceID = ""
			if newSpace != nil {
				t.spaceID = *newSpace
			}
		}
		s.publish(ctx, id)
	}
	t.mu.Unlock()
	if err != nil {
		return apigen.Thread{}, err
	}
	s.todosChanged(todoProjects)
	if p.SpaceID != nil && s.cfg.SpaceMoved != nil {
		s.cfg.SpaceMoved(context.WithoutCancel(ctx))
	}
	if archived {
		s.dropThreadKey(id)
		s.threadRetired(id, false)
	} else if unarchived && s.runnerAgent != nil {
		if kind, _ := s.orbs.Features(orbID); kind == orbs.KindRunner {
			s.scheduleStart(id)
		}
	}
	if renamed != "" {
		s.renameSession(t, renamed)
	}
	return s.Get(ctx, id)
}

// MarkShipped 把线程标为已交付（at 为毫秒时间戳），不归档；已有 shipped_at 时不改动（M14：关联 PR 合并）。
// 关联本线程的未完成项目待办在同一事务里自动完成。
func (s *Service) MarkShipped(ctx context.Context, id string, at int64) error {
	row, err := s.st.Q.GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if row.ShippedAt != nil {
		return nil
	}
	var todoProjects []string
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetThreadShipped(ctx, db.SetThreadShippedParams{ShippedAt: &at, UpdatedAt: s.now(), ID: id}); err != nil {
			return err
		}
		ps, err := q.CompleteProjectTodosByThread(ctx, db.CompleteProjectTodosByThreadParams{ThreadID: &id, DoneAt: &at})
		todoProjects = ps
		return err
	})
	if err != nil {
		return err
	}
	s.todosChanged(todoProjects)
	s.Publish(ctx, id)
	return nil
}

// Delete 删除线程（条目随之删除；没有别的线程再用它的 orb 时 orb 一并删除）。agent 若在运行则先停止。
// Space 的聊天线程不能直接删除（删 Space）。
func (s *Service) Delete(ctx context.Context, id string) error {
	t, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	switch {
	case t.kind == KindSpace:
		return errf("space_thread", "delete the Space instead of its chat thread")
	case t.main:
		return errf(CodeMainConversation, "the main conversation cannot be deleted")
	case t.research != "":
		return errf(CodeCoordinatorRestricted, "researcher conversations cannot be deleted")
	}
	return s.deleteThread(ctx, t, nil)
}

// ResearchThread 返回角色 role（"web" / "private"）的研究员对话 id（M26）；不存在时 ok 为假。
func (s *Service) ResearchThread(ctx context.Context, role string) (id string, ok bool, err error) {
	row, err := s.st.Q.GetResearchThread(ctx, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return row.ID, true, nil
}

// DeleteSpaceThread 删除 Space 的聊天线程（只供 internal/coord 删除 Space 时调用）。inTx 非 nil 时在删线程行的同一事务里
// 先执行（清 Space 的引用、删 spaces 行；契约 C4）；耗时的 agent.stop 在事务之前。
func (s *Service) DeleteSpaceThread(ctx context.Context, id string, inTx func(q *db.Queries) error) error {
	t, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	return s.deleteThread(ctx, t, inTx)
}

func (s *Service) deleteThread(ctx context.Context, t *thread, inTx func(q *db.Queries) error) error {
	id := t.id
	t.mu.Lock()
	// 停 agent 和分批清条目都可能超过撤回窗口，不能等最后的级联删除。
	if h := s.heldAnswers.Load(); h != nil {
		if err := h.stop(ctx, id); err != nil {
			t.mu.Unlock()
			return err
		}
	}
	orbID := t.orbID
	if t.agent != nil {
		t.agent.close()
		t.agent = nil
	}
	s.failPendingLocked(t, "thread deleted", true)
	// 仍在跟踪的带标签投递不会再有终态（规则 8）
	s.endAllTurnsLocked(t, TurnError, "thread_deleted")
	cancelHostCallsLocked(t)
	t.queue = nil
	// 在途的 startAgent 据此不再发 agent.start，迟到的成功应答补发 agent.stop（见 thread.deleting）
	t.deleting = true
	t.trailSeqs = nil
	t.mu.Unlock()
	s.dropThreadKey(id) // M21：runner 线程的 SSH 公钥随线程删除失效
	if ctl, ok := s.orbs.Ctl(orbID); ok && orbID != "" {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := ctl.Call(cctx, "agent.stop", apigen.LinkCtlAgentStopParams{ThreadID: id, GraceSeconds: 5}, nil); err != nil {
			slog.Debug("threads: agent.stop 失败", "thread", id, "err", err)
		}
		cancel()
	}
	if s.attach != nil {
		// 先删附件文件与 orb 内副本（行随线程级联删除）；失败时孤儿文件由附件服务的清理回收
		if err := s.attach.DeleteThread(ctx, id); err != nil {
			slog.Warn("threads: 删除线程附件失败", "thread", id, "err", err)
		}
	}
	// F13-03：t.deleting 已置位（不再摄入新条目），分批删除长线程的历史 entries，
	// 避免单个 DeleteThread 级联删除数万行 BLOB 独占写连接数秒。
	resetDeleting := func() {
		t.mu.Lock()
		t.deleting = false
		t.mu.Unlock()
	}
	const deleteEntriesBatch int64 = 500
	for {
		if err := ctx.Err(); err != nil {
			resetDeleting()
			return err
		}
		delN, err := s.st.Q.DeleteThreadEntriesBatch(ctx, db.DeleteThreadEntriesBatchParams{ThreadID: id, Lim: deleteEntriesBatch})
		if err != nil {
			slog.Warn("threads: 分批删除线程条目失败，保留线程等待下次重试", "thread", id, "err", err)
			resetDeleting()
			return err
		}
		if delN < deleteEntriesBatch {
			break
		}
	}
	var n int64
	parent := "" // 删除提交后推送父线程计数；行里的父 id 须在删除前取出
	// M39：线程挂着的工作区归档，删除提交后没人引用就释放
	var archiveID *string
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		// 一个事务里：读线程行 → 把它当前的项目 / Space 写进三张事实表（删除后 thread_id 经外键置空，事实行冻结，
		// 按项目 / Space 的历史不丢）→ inTx（它可能清 Space 引用，所以排在归属快照之后）→ 删线程行
		row, err := q.GetThread(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			if err := tombstoneFacts(ctx, q, id, row.ProjectID, row.SpaceID); err != nil {
				return err
			}
			if row.ParentThreadID != nil {
				parent = *row.ParentThreadID
			}
			// 回收以删除时行里的 orb 为准：fork copy 的后台绑定与删除争同一行，绑定先提交则这里回收，
			// 删除先提交则绑定落空（0 行）、由后台回收（runForkCopy）
			orbID = ""
			if row.OrbID != nil {
				orbID = *row.OrbID
			}
			archiveID = row.WorkspaceArchiveID
		}
		if inTx != nil {
			if err := inTx(q); err != nil {
				return err
			}
		}
		n, err = q.DeleteThread(ctx, id)
		return err
	})
	if err != nil {
		resetDeleting()
		return err
	}
	s.forget(id)
	if n == 0 {
		return ErrNotFound
	}
	s.threadRetired(id, true)
	t.mu.Lock()
	s.out().IndexRemove(id)
	t.mu.Unlock()
	s.publishParent(ctx, parent)
	if orbID != "" {
		if o, err := s.st.Q.GetOrb(ctx, orbID); err == nil && o.Box == 1 {
			s.boxThreadsChanged()
		}
	}
	s.releaseOrb(ctx, orbID)
	s.releaseArchive(ctx, archiveID)
	return nil
}

// releaseOrb 在线程删除后回收它的 orb：orb 的生命周期跟随线程，最后一个引用它的线程（含已归档的）删除时 orb 随之删除，
// 用户不需要手动清理。失败只记录：线程已经删掉了。
func (s *Service) releaseOrb(ctx context.Context, orbID string) {
	if orbID == "" {
		return
	}
	if _, err := s.orbs.DeleteUnused(ctx, orbID, ""); err != nil {
		slog.Warn("threads: 回收线程的 orb 失败", "orb", orbID, "err", err)
	}
}

// checkSpaceTx 在事务里确认 Space 存在；不存在 → space_not_found。
func checkSpaceTx(ctx context.Context, q *db.Queries, spaceID string) error {
	if _, err := q.GetSpace(ctx, spaceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errf("space_not_found", "space not found")
		}
		return err
	}
	return nil
}

// maxTitleRunes 是线程标题的上限（C9.4）。
const maxTitleRunes = 200

// cleanTitle 清洗线程标题（C9.4）：控制字符与 U+2028 / U+2029 换成空格、连续空白折叠、去首尾空白、截到 200 字符。
// 标题可能来自 agent（session_info_update、会话文件的标题槽、协调者的 create_thread），进其它 agent 的上下文前先清洗。
func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		if r == '\u2060' { // 只由顶替标题使用（store.StandInMark）
			return -1
		}
		return r
	}, s)
	return truncText(strings.Join(strings.Fields(s), " "), maxTitleRunes)
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// EntryPage 是条目分页结果（REST `GET threads/{id}/entries`）。
type EntryPage struct {
	Entries     []Entry `json:"entries"`
	HasMore     bool    `json:"hasMore"`
	LastSeq     int64   `json:"lastSeq"`
	LeafEntryID *string `json:"leafEntryId,omitempty"`
}

// Entries 返回 seq > after 的条目，至多 limit 条（1–500，默认 200）。
func (s *Service) Entries(ctx context.Context, id string, after int64, limit int) (EntryPage, error) {
	return s.entryPage(ctx, id, after, limit, false)
}

// EntriesBefore 返回 seq < before 的最近至多 limit 条（1–500，默认 200），按 seq 升序；
// HasMore 表示还有更早的条目（M19 向前翻页）。
func (s *Service) EntriesBefore(ctx context.Context, id string, before int64, limit int) (EntryPage, error) {
	return s.entryPage(ctx, id, before, limit, true)
}

func (s *Service) entryPage(ctx context.Context, id string, seq int64, limit int, before bool) (EntryPage, error) {
	if limit <= 0 {
		limit = entriesBatch
	}
	limit = min(limit, 500)
	rq := s.st.Reader()
	row, err := rq.GetThreadEntryCursor(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return EntryPage{}, ErrNotFound
	}
	if err != nil {
		return EntryPage{}, err
	}
	page := EntryPage{LastSeq: row.LastSeq, LeafEntryID: row.LeafEntryID}
	if before {
		rows, err := rq.ListEntriesBefore(ctx, db.ListEntriesBeforeParams{ThreadID: id, BeforeSeq: seq, Limit: int64(limit)})
		if err != nil {
			return EntryPage{}, err
		}
		page.HasMore = len(rows) > 0 && rows[0].HasMore
		page.Entries = make([]Entry, len(rows))
		for i := range rows {
			page.Entries[len(rows)-1-i] = entryFromDB((*db.ListEntryPageAfterRow)(&rows[i]))
		}
	} else {
		rows, err := rq.ListEntryPageAfter(ctx, db.ListEntryPageAfterParams{ThreadID: id, AfterSeq: seq, Limit: int64(limit)})
		if err != nil {
			return EntryPage{}, err
		}
		page.HasMore = len(rows) > 0 && rows[0].HasMore
		page.Entries = make([]Entry, len(rows))
		for i := range rows {
			page.Entries[i] = entryFromDB(&rows[i])
		}
	}
	if err := s.withEmbeds(ctx, rq, id, page.Entries); err != nil {
		return EntryPage{}, err
	}
	return page, nil
}

// activeBranchPage 是 ActiveBranch 逐页读条目的页大小。
const activeBranchPage = 500

// ActiveBranch 分批读取当前活动分支的全部主会话条目，按分支顺序返回。
// 线程不存在 → ErrNotFound。
func (s *Service) ActiveBranch(ctx context.Context, id string) ([]transcript.Entry, error) {
	b, err := s.MessageBranch(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(b.links) == 0 {
		return nil, nil
	}
	// 链路已独占且只用一次，用原切片承接正文。逐批复序，避免额外的全历史映射。
	out := b.links[:0]
	seqs := make([]int64, 0, min(len(b.links), activeBranchPage))
	for i := 0; i < len(b.links); i += activeBranchPage {
		end := min(i+activeBranchPage, len(b.links))
		seqs = seqs[:0]
		for _, e := range b.links[i:end] {
			seqs = append(seqs, e.Seq)
		}
		rows, err := b.load(ctx, seqs)
		if err != nil {
			return nil, err
		}
		for _, e := range rows {
			out = append(out, transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: e.Payload})
		}
	}
	return out, nil
}

// TurnAhead 报告此刻投递的自动消息是否会排在别的回合后面：agent 正在跑一轮，或前面的消息正等它启动。与线程状态
// working / awaiting_input 不同：只剩后台任务或确认卡时新消息立即开始一轮，不算；agent 不会自己起来时也不算，要靠
// 新消息唤醒（控制面重启后 link 还没连回来的不在此列：agent 可能仍在跑）。线程不存在 → ErrNotFound。
func (s *Service) TurnAhead(ctx context.Context, id string) (bool, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.deliveries > 0 || t.crashResume != nil {
		return true, nil
	}
	if st := s.orbState(t.orbID); s.agentWontStart(t, st) {
		if _, up := s.orbs.Ctl(t.orbID); up || st != orbStateReady || t.agentStatus == apigen.AgentStatusExited {
			return false, nil
		}
	}
	first := t.state == StateProvisioning && !t.startIdleLocked()
	return t.live.working || t.unsynced && t.state == StateWorking || first || len(t.msgOrder) > 0 || queuedMessage(t.queue), nil
}

// TurnSettled 报告线程的回合是否已静止，且没有已受理、尚未下发或尚未应答的消息（M38 对外状态）：补上「消息已排队、
// orb 还在唤醒、状态仍是 idle」的窗口。线程不存在 → ErrNotFound。
func (s *Service) TurnSettled(ctx context.Context, id string) (bool, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.pending {
		if !p.refreshesState { // 自己刷新状态的 get_state 不是消息
			return false, nil
		}
	}
	return t.settled && t.deliveries == 0 && len(t.msgOrder) == 0 && len(t.queue) == 0, nil
}

// TailStart 返回最后 n 条条目里最小的 seq 减一（订阅窗口起点）；不足 n 条返回 0。
// 只查库、不取线程锁（hub 在 Subscribe 的回调里调用它）。
func (s *Service) TailStart(ctx context.Context, id string, n int) (int64, error) {
	return s.st.Reader().GetTailStartSeq(ctx, db.GetTailStartSeqParams{ThreadID: id, N: int64(n)})
}

// windowTrailLocked 取窗口前活动分支上的来源轨迹，作为首个可见回合的角色判定初值（M9.6）。
// 持有 t.mu。每次都从稀疏索引读原始来源；同一窗口重复打开可跳过完整父链读取与回溯。
func (s *Service) windowTrailLocked(ctx context.Context, t *thread, until int64) ([]Entry, error) {
	srcs, err := s.st.Reader().ListModelSourceEntries(ctx, db.ListModelSourceEntriesParams{ThreadID: t.id, UntilSeq: until})
	if err != nil || len(srcs) == 0 {
		return nil, err
	}
	bySeq := make(map[int64]*db.ListModelSourceEntriesRow, len(srcs))
	for i := range srcs {
		bySeq[srcs[i].Seq] = &srcs[i]
	}
	seqs := t.trailSeqs
	if seqs == nil || t.trailUntil != until {
		// 叶子可能在窗口里，先沿完整父链走，再仅保留窗口前的来源。
		heads, err := s.st.MainBranchLinks(ctx, t.id, math.MaxInt64)
		if err != nil {
			return nil, err
		}
		seqs = transcript.BranchSeqs(heads, t.leaf, func(e *transcript.Entry) bool {
			return (e.Type == "model_change" || e.Type == "custom") && bySeq[e.Seq] != nil
		})
		// 每线程最多保留 2 KiB 序号；删除期间历史可能在锁外分批缩短，不得回填。
		if !t.deleting && len(seqs) <= 256 {
			t.trailUntil, t.trailSeqs = until, seqs
		}
	}
	var out []Entry
	for _, seq := range seqs {
		r := bySeq[seq]
		e := transcript.Entry{Seq: seq, File: r.File, EntryID: r.EntryID, ParentID: r.ParentID, Type: r.Type, Payload: r.Payload}
		if e.Type == "custom" {
			if _, ok := transcript.ParseModelSource(e); !ok {
				continue
			}
		}
		out = append(out, Entry{Seq: seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, Payload: e.Payload})
	}
	return out, nil
}

// EntriesRange 返回 after < seq ≤ upTo 的条目（WS 订阅补发用），消息条目带上登记的快照。
func (s *Service) EntriesRange(ctx context.Context, id string, after, upTo int64, limit int) ([]Entry, error) {
	rq := s.st.Reader()
	rows, err := rq.ListEntriesRange(ctx, db.ListEntriesRangeParams{ThreadID: id, AfterSeq: after, UpTo: upTo, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Entry, len(rows))
	for i := range rows {
		e := &rows[i]
		out[i] = Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: transcript.WithoutTrace(e.Payload)}
	}
	if err := s.withEmbeds(ctx, rq, id, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Snapshot 是 WS `thread.snapshot` 消息。
type Snapshot struct {
	Type     string        `json:"type"`
	ThreadID string        `json:"threadId"`
	Thread   apigen.Thread `json:"thread"`
	Orb      *apigen.Orb   `json:"orb,omitempty"`
	// KeptOrbs 是这个线程换走时机器不见了、保留到主人删除的旧 orb（见 renew.go）；没有时省略。
	KeptOrbs    []apigen.Orb  `json:"keptOrbs,omitempty"`
	Agent       AgentSnapshot `json:"agent"`
	LeafEntryID *string       `json:"leafEntryId,omitempty"`
	LastSeq     int64         `json:"lastSeq"`
	// TranscriptRev 是当前转录版本；FullReplay 由 hub 按客户端的版本决定（见 realtime.subscribe）。
	TranscriptRev int64 `json:"transcriptRev"`
	FullReplay    bool  `json:"fullReplay"`
	// WindowStart 是带 tail 订阅时的补发窗口起点（M19）：只补发 seq > WindowStart 的条目；0 = 没有开窗。
	WindowStart int64 `json:"windowStart,omitempty"`
	// WindowTrail 是开窗时窗口之前活动分支上的来源轨迹条目；没有开窗或没有这类条目时省略。
	WindowTrail []Entry `json:"windowTrail,omitempty"`
	// Asides 是这个线程的旁问（asides.go）；没有时省略。
	Asides []apigen.ThreadAside `json:"asides,omitempty"`
}

// AgentSnapshot 对应规格 AgentLiveState（帧保持原始字节）。
type AgentSnapshot struct {
	Status apigen.AgentStatus `json:"status"`
	// Turn 是当前回合，或排好即将自动开始的下一轮；没有时省略。
	Turn    *apigen.RunningTurn `json:"turn,omitempty"`
	Working bool                `json:"working"`
	// Waiting 是受理了、还没写给 agent 的消息；没有时省略。
	Waiting   []apigen.WaitingMessage `json:"waiting,omitempty"`
	State     json.RawMessage         `json:"state,omitempty"`
	Queue     json.RawMessage         `json:"queue,omitempty"`
	PendingUI []json.RawMessage       `json:"pendingUi"`
	// AnsweredUI 是最近被受理的作答：重连、刷新后的客户端据此确认自己的作答有没有送达。
	AnsweredUI   []UIAnswer        `json:"answeredUi,omitempty"`
	DisplayUI    []json.RawMessage `json:"displayUi"`
	PlanProposal json.RawMessage   `json:"planProposal,omitempty"`
	// ComposerPrediction 为空时省略（规格：没有预测）。
	ComposerPrediction []string          `json:"composerPrediction,omitempty"`
	Subagents          []json.RawMessage `json:"subagents"`
	Live               []json.RawMessage `json:"live"`
}

// Subscribe 在持有线程锁时构造快照并交给 fn（fn 必须在返回前完成订阅登记，
// 此后该线程的全部事件都晚于快照到达 Sink）。
// TH2-13：将相对较重的只读 DB 元数据加载（线程摘要与 orb 详情）移出 t.mu.Lock()，
// 仅在锁内截取内存态实时字段并调用 fn，大幅缩短流式输出期间的线程锁争用。
func (s *Service) Subscribe(ctx context.Context, id string, fn func(Snapshot)) error {
	return s.subscribe(ctx, id, func(snap Snapshot, _ *thread) error {
		fn(snap)
		return nil
	})
}

// SubscribeWindow 在快照锁内确定私有订阅的回放范围。fn 的第二个参数是实际补发游标。
func (s *Service) SubscribeWindow(ctx context.Context, id string, after int64, rev *int64, tail int, fn func(Snapshot, int64)) error {
	return s.subscribe(ctx, id, func(snap Snapshot, t *thread) error {
		if (rev != nil && *rev != snap.TranscriptRev) || (rev == nil && after > 0 && snap.TranscriptRev > 0) {
			snap.FullReplay, after = true, 0
		}
		if tail > 0 && after > 0 && snap.LastSeq-after > int64(tail) {
			// 删除会留下空洞，跨度过大时按最新第 tail+1 条判断实际缺口。
			start, err := s.TailStart(ctx, id, tail+1)
			if err != nil {
				return err
			}
			if start >= after {
				snap.FullReplay, after = true, 0
			}
		}
		if tail > 0 && after == 0 && snap.LastSeq > int64(tail) {
			start, err := s.TailStart(ctx, id, tail)
			if err != nil {
				return err
			}
			snap.WindowStart, after = start, start
			if start > 0 {
				snap.WindowTrail, err = s.windowTrailLocked(ctx, t, start)
				if err != nil {
					return err
				}
			}
		}
		fn(snap, after)
		return nil
	})
}

func (s *Service) subscribe(ctx context.Context, id string, fn func(Snapshot, *thread) error) error {
	t, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	rq := s.st.Reader()
	row, err := rq.GetThreadIndex(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	api, err := s.threadAPI(ctx, &row)
	if err != nil {
		return err
	}
	var orbSnap *apigen.Orb
	var loadedOrbID string
	if row.OrbID != nil && *row.OrbID != "" {
		loadedOrbID = *row.OrbID
		if o, err := rq.GetOrb(ctx, loadedOrbID); err == nil {
			a := s.orbAPI(ctx, o)
			orbSnap = &a
		}
	}

	kept, err := s.keptOrbsOf(ctx, id)
	if err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	asides, err := rq.ListThreadAsides(ctx, id)
	if err != nil {
		return err
	}
	if t.orbID != loadedOrbID {
		orbSnap = nil
		if t.orbID != "" {
			if o, err := rq.GetOrb(ctx, t.orbID); err == nil {
				a := s.orbAPI(ctx, o)
				orbSnap = &a
			}
		}
	}
	s.syncWaitingLocked(t) // 快照里给出的排队消息算推过：之后写出、清空时才会再推
	snap := Snapshot{Type: "thread.snapshot", ThreadID: id, Thread: api, Orb: orbSnap, KeptOrbs: kept, LeafEntryID: t.leaf, LastSeq: t.lastSeq, TranscriptRev: t.transcriptRev}
	l := t.live
	state := l.State
	if t.stateRefreshPendingLocked() {
		// 缓存的 state 已知过时、刷新应答又不推送：省略 state，客户端见快照不带 state 即自行补拉 get_state
		state = nil
	}
	snap.Asides = t.asidesLocked(asides)
	snap.Agent = AgentSnapshot{
		Status: t.agentStatus, Turn: t.runningTurn(), Waiting: t.waitingLocked(), Working: l.working, State: state, Queue: l.Queue, PlanProposal: l.PlanProposal,
		ComposerPrediction: l.ComposerPrediction,
		PendingUI:          nonNilFrames(l.PendingUI()), AnsweredUI: slices.Clone(t.answered), DisplayUI: nonNilFrames(l.DisplayUI()),
		Subagents: nonNilFrames(l.Subagents()), Live: nonNilFrames(l.LiveFrames()),
	}
	return fn(snap, t)
}

func nonNilFrames(f []json.RawMessage) []json.RawMessage {
	if f == nil {
		return []json.RawMessage{}
	}
	return f
}

// ---- fork ----

// Fork 对应 `POST threads/{id}/fork`（H4.5）。env = "share" 共用 orb；"copy" 快照出副本 orb。
func (s *Service) Fork(ctx context.Context, srcID string, entryID *string, env string) (apigen.Thread, error) {
	src, err := s.get(ctx, srcID)
	if err != nil {
		return apigen.Thread{}, err
	}
	if src.kind != KindWork {
		return apigen.Thread{}, errf(CodeCoordinatorRestricted, "coordinator conversations cannot be forked")
	}
	row, err := s.st.Q.GetThread(ctx, srcID)
	if err != nil {
		return apigen.Thread{}, err
	}
	src.mu.Lock()
	orbID := src.orbID
	entry := ""
	if entryID != nil && *entryID != "" {
		entry = *entryID
	} else if src.leaf != nil {
		entry = *src.leaf
	}
	src.mu.Unlock()
	if orbID == "" {
		return apigen.Thread{}, s.noOrbErr(ctx, src.id)
	}
	// 搬迁（M37）期间不 fork：share 会给来源 orb 多挂一个线程，copy 会以它为源拍快照（forkCopy 在事务里复核）
	if swapping, err := s.orbSwapping(ctx, orbID); err != nil {
		return apigen.Thread{}, err
	} else if swapping {
		return apigen.Thread{}, errf(CodeOrbSwapping, "this orb is being swapped; fork again once the swap finishes or is cancelled")
	}
	if entry == "" {
		return apigen.Thread{}, errf("invalid", "source thread has no entries to fork from")
	}
	newID := ids.Thread()
	child := db.CreateThreadParams{
		Kind: "work", ID: newID, ProjectID: row.ProjectID, Title: row.Title, TitleSource: "auto", State: StateProvisioning,
		ParentThreadID: &row.ID, ForkedFromEntryID: &entry, SessionDir: sessionDirOf(newID),
		Model: row.Model, ThinkingLevel: row.ThinkingLevel, Color: row.Color, ShortCode: shortCode(newID),
		// runner 线程（M11b）：子线程在同一工作目录里继续，worktree 仍归源线程（不继承）
		Cwd: row.Cwd,
		// 按 subagent 配置启动的线程：fork 后沿用角色配置
		AgentRole: row.AgentRole, AppendSystemPrompt: row.AppendSystemPrompt, AllowedTools: row.AllowedTools,
		// M48：fork 继承源线程的 Bot 来源；Bot 线程的 fork 仍是 Bot 线程。静音不继承：fork 是主人开的，没有派出方收回报
		OriginBotID: row.OriginBotID,
		// 不可信的副本仍不可信：否则它派生的子线程会按可信建
		Untrusted: row.Untrusted,
	}
	if row.BotOnly == 1 {
		child.BotOnly = new(int64(1))
	}
	child.ImageScope = row.ImageScope
	if child.ImageScope == nil {
		child.ImageScope = &row.ID
	}
	// 源 orb 读一次（读不到时按普通 orb 处理）：runner 与 box 的线程只能共用 fork
	o, oerr := s.st.Q.GetOrb(ctx, orbID)
	switch env {
	case "share":
		return s.forkShare(ctx, src, child, orbID, entry, oerr == nil && o.Box == 1)
	case "copy":
		if oerr == nil && orbs.IsRunner(o) {
			return apigen.Thread{}, errf(CodeRunnerUnsupported, "a runner thread can only be forked with env=share")
		}
		if oerr == nil && o.Box == 1 {
			return apigen.Thread{}, errf(CodeBoxUnsupported, "threads on a box cannot be forked with a copied environment; fork with env=share")
		}
		// 给了 entryId 时在副本上 fork 到该条目；否则整条会话 fork。两种都让副本换上新的 omp 会话 id（见 forkAtWhole）
		forkAt := forkAtWhole
		if entryID != nil && *entryID != "" {
			forkAt = *entryID
		}
		return s.forkCopy(ctx, src, child, orbID, forkAt)
	}
	return apigen.Thread{}, errf("invalid", "env must be copy or share")
}

// forkShare：源 agent fork_from 写出新会话文件 → fs.move 到新线程会话目录 → agent.start。
// 回退（计划 Assumptions）：fs.move 失败，或新 agent 未能打开该文件就退出时，
// 改为以源会话目录的副本启动（fs.copyTree）再发 fork{entryId}。
// box 为真表示源 orb 是 box（由 Fork 读出）：建成后通知 BoxThreadsChanged。
func (s *Service) forkShare(ctx context.Context, src *thread, child db.CreateThreadParams, orbID, entry string, box bool) (apigen.Thread, error) {
	frame, _ := json.Marshal(map[string]string{"type": "fork_from", "entryId": entry})
	// fork_from 把新会话文件写进源会话目录：在途期间暂存新出现的主文件，免得产物被当成源线程的新会话入库
	src.mu.Lock()
	src.forking++
	src.mu.Unlock()
	_, data, err := s.call(ctx, src, frame)
	var res struct {
		SessionPath string `json:"sessionPath"`
	}
	if err == nil && (json.Unmarshal(data, &res) != nil || res.SessionPath == "") {
		err = errf("agent_error", "fork_from returned no sessionPath")
	}
	product := ""
	if err == nil {
		product = path.Base(res.SessionPath)
	}
	src.mu.Lock()
	s.endForkLocked(ctx, src, product)
	src.mu.Unlock()
	if err != nil {
		return apigen.Thread{}, err
	}
	ctl, ok := s.orbs.Ctl(orbID)
	if !ok {
		return apigen.Thread{}, errf("orb_unavailable", "orb link is not connected")
	}
	base := product
	child.OrbID = &orbID
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	// 换上新的会话 id：源 agent 还占着原来那个（见 LinkCtlFsMoveParams.sessionId）
	sessionID := strings.TrimPrefix(child.ID, "T-")
	moveErr := ctl.Call(cctx, "fs.move", apigen.LinkCtlFsMoveParams{From: res.SessionPath, To: child.SessionDir + "/" + base, SessionID: &sessionID}, nil)
	cancel()
	if moveErr != nil {
		slog.Warn("threads: fork share 移动会话文件失败，改用目录副本", "thread", src.id, "err", moveErr)
	}
	extra := func(q *db.Queries) error {
		if err := inheritImages(ctx, q, src.id, child.ID, entry, false); err != nil || moveErr == nil {
			return err
		}
		// 回退：以源会话目录副本启动再 fork；阶段随线程行落库，重启后照样续作（加载时恢复 copyFrom / forkEntry）
		op := forkOp{Stage: forkStageCopy, Src: src.id, SrcOrb: orbID, ForkAt: entry}
		return q.SetThreadForkOp(ctx, db.SetThreadForkOpParams{ForkOp: op.bytes(), ID: child.ID})
	}
	if err := s.insertThread(ctx, child, nil, nil, extra); err != nil {
		return apigen.Thread{}, err
	}
	t, err := s.get(ctx, child.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	t.mu.Lock()
	waiter := make(chan apigen.AgentStatus, 1)
	t.readyWaiters = append(t.readyWaiters, waiter)
	t.mu.Unlock()
	out, err := s.Get(ctx, child.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	s.out().IndexUpsert(out)
	s.publishParent(ctx, src.id)
	if box {
		s.boxThreadsChanged()
	}
	s.go_(func(ctx context.Context) {
		s.startAgent(ctx, child.ID)
		if moveErr != nil {
			return
		}
		select {
		case st := <-waiter:
			if st == apigen.AgentStatusReady {
				return
			}
		case <-time.After(s.cfg.AgentStartTimeout):
			return
		case <-ctx.Done():
			return
		}
		s.forkShareFallback(ctx, t, src.id, orbID, base, entry)
	})
	return out, nil
}

// forkShareFallback：新 agent 打不开移入的会话文件 → 停掉它、移走该文件、清掉已入库条目，
// 再以源会话目录副本启动并发 fork{entryId}。
func (s *Service) forkShareFallback(ctx context.Context, t *thread, srcID, orbID, base, entry string) {
	slog.Warn("threads: fork share 的新 agent 未能就绪，改用目录副本", "thread", t.id)
	ctl, ok := s.orbs.Ctl(orbID)
	if !ok {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_ = ctl.Call(cctx, "agent.stop", apigen.LinkCtlAgentStopParams{ThreadID: t.id, GraceSeconds: 5}, nil)
	trash := fmt.Sprintf("~/.oryn/trash/%s-%s", t.id, base)
	if err := ctl.Call(cctx, "fs.move", apigen.LinkCtlFsMoveParams{From: t.sessionDir + "/" + base, To: trash}, nil); err != nil {
		var ce *link.CtlError
		if !errors.As(err, &ce) {
			return
		}
	}
	s.dropFile(ctx, t, base)
	t.mu.Lock()
	t.copyFrom, t.forkEntry = srcID, entry
	s.clearFailedLocked(t)
	_ = s.setForkOpLocked(ctx, t, &forkOp{Stage: forkStageCopy, Src: srcID, SrcOrb: orbID, ForkAt: entry})
	s.resetLiveLocked(t)
	t.mu.Unlock()
	s.startAgent(ctx, t.id)
}

// forkCopy：源 orb 快照 → 以快照新建 orb → 新 orb 就绪后 fs.copyTree 源会话目录 → agent.start →
// 向新 agent 发 fork（给了 entryId 时 fork{entryId}，否则整条会话 fork），副本换上新的会话 id。快照与建 orb 在后台进行，
// 接口立即返回新线程。
func (s *Service) forkCopy(ctx context.Context, src *thread, child db.CreateThreadParams, orbID, entry string) (apigen.Thread, error) {
	srcOrb, err := s.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return apigen.Thread{}, err
	}
	// 快照 id 随线程行一起落库，再由后台入队快照任务（B4：重启续作复用这个 id）
	op := forkOp{Stage: forkStageSnapshot, Src: src.id, SrcOrb: orbID, ForkAt: entry, Type: srcOrb.Type, SnapshotID: ids.Snapshot()}
	if srcOrb.ProjectID != nil {
		op.ProjectID = *srcOrb.ProjectID
	}
	// 后台阶段先落库再应答：重启后由 recoverForks 从快照阶段续作（CP5）
	if err := s.insertThread(ctx, child, nil, nil, func(q *db.Queries) error {
		// 与搬迁受理同一把写锁：受理看得到这条 fork_op（swap_fork_pending），这里看得到已受理的搬迁
		if err := swapActiveTx(ctx, q, orbID); err != nil {
			return err
		}
		if err := inheritImages(ctx, q, src.id, child.ID, *child.ForkedFromEntryID, entry == forkAtWhole); err != nil {
			return err
		}
		return q.SetThreadForkOp(ctx, db.SetThreadForkOpParams{ForkOp: op.bytes(), ID: child.ID})
	}); err != nil {
		return apigen.Thread{}, err
	}
	t, err := s.get(ctx, child.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	out, err := s.Get(ctx, child.ID)
	if err != nil {
		return apigen.Thread{}, err
	}
	s.out().IndexUpsert(out)
	s.publishParent(ctx, src.id)
	s.go_(func(ctx context.Context) { s.runForkCopy(ctx, t, op) })
	return out, nil
}
