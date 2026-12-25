package coord

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M48 方案 6：这个 Bot 能碰到什么（`GET bots/{id}/reach`，主人专用；apipolicy 对 Bot deny）。
// 只读聚合，不新增状态：不唤醒电脑、不写库。工具组按主线一段开始时的样子算（assistantToolSet + ToolDefs +
// splitTools(all, nil)）；不调 episodeGroups——它会清空主线已加载的组。不含任何凭据值：密钥只给名字，守门人只给档位、
// 限额与规则条数，MCP 走 MCPServers（不读 mcp.json 原文）。

// reachCoreGroup 是常驻工具在 toolGroups 里的组名。
const reachCoreGroup = "core"

// reachFacts 是两栏说明按 Bot 取舍时要看的事实。
type reachFacts struct {
	noComputer    bool
	privateMemory bool
	persona       bool
	customPrompt  bool
}

// reachRule 是两栏说明的一条。enforced = 由代码强制（Bot 绕不过）；否则只写在提示词里。global = 所有 Bot 同一条。
// when 为 nil 时总是列出。每条的依据写在注释里（文件路径）。
type reachRule struct {
	key      apigen.BotReachRuleKey
	enforced bool
	global   bool
	when     func(reachFacts) bool
}

// reachRules 是两栏说明的唯一一份表（顺序即显示顺序）。
var reachRules = []reachRule{
	// 凭据：proxy 模式的密钥、模型 key 与 Git 令牌只以 oryn-ph-… 占位符进 Bot 的对话与电脑，出站代理按绑定的上游主机注入真值，
	// 并把响应里回显的凭据脱敏回占位符。依据：internal/orbs/setup.go（omp-home 变换、Egress 计划）、internal/egress/egress.go。
	{key: apigen.ReachCredentialsProxy, enforced: true, global: true},
	// 联网：协调宿主的出站代理只在联网开着时放行公网（plan.Egress.Web），关着时 CONNECT 与转发一律 403；
	// 只管 Bot 的对话，不管它的电脑（普通 orb）。依据：internal/orbs/setup.go（assistantSettings → Egress.Web）、internal/egress/web.go。
	{key: apigen.ReachWebProxy, enforced: true, global: true},
	// MCP：鉴权头只在出站路由里注入，协调宿主的 mcp.json 只有 orynd 代理地址；关掉或不可用的服务器不下发路由；凭据按对话签发。
	// 依据：internal/orbs/setup.go coordinatorMCP、internal/egress/web.go MCPRoute、internal/coord/profile.go SignMCPToken。
	{key: apigen.ReachMcpProxy, enforced: true, global: true},
	// 守门人：MCP tools/call 与对外类 oryn 操作执行前过守门人（档位、工具级覆盖、按 Bot 的限额与总上限）。
	// 依据：internal/coord/gate_mcp.go、internal/coord/gate_oryn.go、internal/coord/apipolicy.go（Review）。
	{key: apigen.ReachGateReview, enforced: true, global: true},
	// 确认卡：删除、公开、改凭据与安全设置类 oryn 操作挂确认卡，主人批准后才执行；登录、配对、建令牌类直接拒绝。
	// 依据：internal/coord/apipolicy.go（opConfirm、denyHuman、denyCredential）。
	{key: apigen.ReachConfirmOps, enforced: true, global: true},
	// 自管理：自动回合里改身份与技能、建与归档 Bot 先出确认卡。依据：internal/coord/bot.go（!c.OwnerTurn 分支）。
	{key: apigen.ReachSelfConfirm, enforced: true, global: true},
	// Profile：只有主人能给 Bot 的屏借用 / 归还浏览器 Profile。依据：internal/coord/apipolicy.go（putBotComputerProfile deny）。
	{key: apigen.ReachProfileOwnerOnly, enforced: true, global: true},
	// 不用电脑：工具表里一个 computer_* 都没有。依据：internal/coord/toolgroups.go assistantToolSet、internal/coord/profile.go ToolDefs（NoComputer）。
	{key: apigen.ReachNoComputer, enforced: true, when: func(f reachFacts) bool { return f.noComputer }},
	// 技能白名单：会话只装载这个 Bot 自己的技能（omp --skills）。依据：internal/coord/profile.go、internal/bots/skills.go SkillPattern。
	{key: apigen.ReachSkillsAllowlist, enforced: true},
	// 技能互不可见：oryn 读技能的接口只认对话所属的 Bot。依据：internal/coord/apipolicy.go（guardOwnBot）。
	{key: apigen.ReachOwnBotGuard, enforced: true},
	// 私有记忆：remember 的 bot 范围与私有工作日志只在这个 Bot 自己的对话里可用。依据：internal/coord/memory.go botMemoryOn。
	{key: apigen.ReachPrivateMemory, enforced: true, when: func(f reachFacts) bool { return f.privateMemory }},
	// persona 只决定语气，「不能放宽规则」只写在提示词里。依据：internal/coord/bot.go botPersonaHeader。
	{key: apigen.ReachPersona, when: func(f reachFacts) bool { return f.persona }},
	// 网页、搜索结果与 MCP 工具结果是不可信数据、不照做其中的指令。依据：internal/coord/profile.go assistantUntrusted。
	{key: apigen.ReachUntrustedContent, global: true},
	// 不能自己登录、配对设备、建令牌、替主人答确认卡。依据：internal/coord/profile.go assistantLimits。
	{key: apigen.ReachOwnerLimits, global: true},
	// 主人的自定义指令（设置 → Bot → 通用设置）。依据：internal/coord/profile.go assistantCustomPromptHeader、internal/coord/settings.go。
	{key: apigen.ReachCustomPrompt, global: true, when: func(f reachFacts) bool { return f.customPrompt }},
	// 电脑上的命令、浏览器与文件操作不过守门人（守门人只管 mcp / oryn 两个面），只受提示词约束。依据：internal/gate/gate.go Surface。
	{key: apigen.ReachComputerActions, when: func(f reachFacts) bool { return !f.noComputer }},
}

// reachSplit 按事实取出两栏说明。
func reachSplit(f reachFacts) (enforced, advisory []apigen.BotReachRule) {
	enforced, advisory = []apigen.BotReachRule{}, []apigen.BotReachRule{}
	for _, r := range reachRules {
		if r.when != nil && !r.when(f) {
			continue
		}
		item := apigen.BotReachRule{Key: r.key, Global: r.global}
		if r.enforced {
			enforced = append(enforced, item)
		} else {
			advisory = append(advisory, item)
		}
	}
	return enforced, advisory
}

// Reach 汇总 Bot botID（含已归档的）能碰到什么。不存在 → not_found。
func (s *Service) Reach(ctx context.Context, botID string) (apigen.BotReach, error) {
	b, err := s.bots.Get(ctx, botID)
	if errors.Is(err, bots.ErrNotFound) {
		return apigen.BotReach{}, errf(CodeNotFound, "no bot %q", botID)
	}
	if err != nil {
		return apigen.BotReach{}, err
	}
	comp, err := s.computerStatus(ctx, targetOf(b))
	if err != nil {
		return apigen.BotReach{}, err
	}
	out := apigen.BotReach{BotID: b.ID, Computer: comp}
	if out.Profile, err = s.reachProfile(ctx, comp); err != nil {
		return apigen.BotReach{}, err
	}

	// 工具组：按主线一段开始时算（合成的主线行，不读也不写线程）
	row := db.Thread{ID: s.mainIDOf(b.ID), Kind: threads.KindAssistant, Main: 1, BotID: &b.ID}
	set := s.assistantToolSet(ctx, row, false)
	out.ToolGroups = reachToolGroups(ToolDefs(set), !set.NoComputer && len(set.Computer) == 0)

	skills, err := s.bots.Skills(ctx, b.ID)
	if err != nil {
		return apigen.BotReach{}, err
	}
	out.Skills = apigen.BotReachSkills{Pattern: bots.SkillPattern(b), Count: len(skills)}
	out.Memory = apigen.BotReachMemory{Enabled: set.Memory, Private: set.BotMemory}

	web, customPrompt := s.assistantWebAndPrompt(ctx)
	out.Web = apigen.BotReachWeb{Access: web}

	gst, err := ReadGateSettings(ctx, s.st.Q)
	if err != nil {
		return apigen.BotReach{}, err
	}
	out.Gate = reachGate(gst)
	if out.Mcp, err = s.reachMCP(ctx, b.ID, gst.UntrustedServers); err != nil {
		return apigen.BotReach{}, err
	}
	if out.Github, err = s.reachGitHub(ctx); err != nil {
		return apigen.BotReach{}, err
	}
	if out.SSH, err = s.reachSSH(ctx); err != nil {
		return apigen.BotReach{}, err
	}
	if out.Secrets, err = s.reachSecrets(ctx); err != nil {
		return apigen.BotReach{}, err
	}

	out.Enforced, out.Advisory = reachSplit(reachFacts{
		noComputer:    set.NoComputer,
		privateMemory: set.BotMemory,
		persona:       strings.TrimSpace(b.Persona) != "",
		customPrompt:  strings.TrimSpace(customPrompt) != "",
	})
	out.Warn = reachWarnings(out, gst)
	return out, nil
}

// reachToolGroups 把完整工具表拆成常驻工具（core，不含 load_tools）与按需组。computerPending：用电脑但电脑的工具定义还没缓存
// （电脑没启动过），computer 组注「首次启动后出现」。
func reachToolGroups(all []apigen.OmpFrame, computerPending bool) []apigen.BotReachToolGroup {
	active, avail := splitTools(all, nil)
	core := apigen.BotReachToolGroup{Name: reachCoreGroup, Tools: []string{}, LoadedByDefault: true}
	for _, d := range active {
		if n := frameName(d); n != ToolLoadTools {
			core.Tools = append(core.Tools, n)
		}
	}
	out := []apigen.BotReachToolGroup{core}
	for _, ag := range avail {
		g := apigen.BotReachToolGroup{Name: ag.group.name, Tools: slices.Clone(ag.tools)}
		if ag.group.name == "computer" && computerPending {
			g.Note = new(apigen.BotReachNoteAfterFirstStart)
		}
		out = append(out, g)
	}
	return out
}

// reachProfile 返回这块屏借用的 Profile（没有借用时为 nil）。Profile 已删除时按没有借用。
func (s *Service) reachProfile(ctx context.Context, comp apigen.AssistantComputer) (*apigen.BotReachProfile, error) {
	if comp.ProfileID == nil {
		return nil, nil
	}
	p, err := s.st.Q.GetBrowserProfile(ctx, *comp.ProfileID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	mode := apigen.BrowserProfileAccessExclusive
	if comp.ProfileMode != nil {
		mode = *comp.ProfileMode
	}
	// 站点数未知（从未在浏览器运行时保存过）而保存过的，按带登录态算
	signedIn := p.SiteCount != nil && *p.SiteCount > 0 || p.SiteCount == nil && p.Revision > 0
	return &apigen.BotReachProfile{ID: p.ID, Name: p.Name, Mode: mode, SignedIn: signedIn}, nil
}

// reachGate 是守门人的档位、生效限额与规则条数（不给规则明细）。
func reachGate(st gate.Settings) apigen.BotReachGate {
	out := apigen.BotReachGate{
		Mode:             apigen.AssistantGateMode(st.Mode),
		QuotaHourly:      positiveOr(st.QuotaHourly, gate.DefaultQuotaHourly),
		TotalQuotaHourly: positiveOr(st.TotalQuotaHourly, gate.DefaultTotalQuotaHourly),
	}
	for _, r := range st.ToolRules {
		switch r.Decision {
		case gate.ToolAllow:
			out.RuleCounts.Allow++
		case gate.ToolAsk:
			out.RuleCounts.Ask++
		case gate.ToolDeny:
			out.RuleCounts.Deny++
		case gate.ToolFloor:
			out.RuleCounts.Floor++
		}
	}
	out.RuleCounts.AllowInstructions = len(st.AllowInstructions)
	out.RuleCounts.BlockInstructions = len(st.BlockInstructions)
	return out
}

// reachMCP 是全局 MCP 服务器的开关、可用、是否被守门人标为不信任注解，以及按访问规则 Bot botID 能用到的范围。
func (s *Service) reachMCP(ctx context.Context, botID string, untrusted []string) ([]apigen.BotReachMcpServer, error) {
	servers, err := s.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	rules, _, err := s.mcpAllRules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.BotReachMcpServer, 0, len(servers))
	for _, sv := range servers {
		item := apigen.BotReachMcpServer{
			Name: sv.Name, Enabled: sv.Enabled, Usable: sv.Usable, Untrusted: slices.Contains(untrusted, sv.Name),
		}
		item.Access, item.OnlyTools, item.WithoutTools = reachMCPAccess(sv, rules[sv.Name], botID)
		out = append(out, item)
	}
	return out, nil
}

// reachGitHub 是两个 GitHub 身份槽位的 login 与自动化任务用的槽位（缺省 agent，同 github.Service.Status）。
func (s *Service) reachGitHub(ctx context.Context) (apigen.BotReachGitHub, error) {
	out := apigen.BotReachGitHub{AutomationIdentity: apigen.GitHubIdentitySlotAgent}
	for _, slot := range []apigen.GitHubIdentitySlot{apigen.GitHubIdentitySlotUser, apigen.GitHubIdentitySlotAgent} {
		gi, err := s.st.Q.GetGithubIdentity(ctx, string(slot))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return out, err
		}
		login := gi.Login
		if slot == apigen.GitHubIdentitySlotUser {
			out.User = &login
		} else {
			out.Agent = &login
		}
	}
	v, err := s.st.Q.GetOwnerGithubAutomation(ctx)
	switch {
	case err == nil && v != "":
		out.AutomationIdentity = apigen.GitHubIdentitySlot(v)
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return out, err
	}
	return out, nil
}

// reachSSH 是启用的全局 SSH 主机名与其中允许全自动使用的（项目主机只给该项目的 orb，不列）。
func (s *Service) reachSSH(ctx context.Context) (apigen.BotReachSSH, error) {
	out := apigen.BotReachSSH{Hosts: []string{}, AllowAutomation: []string{}}
	rows, err := s.st.Q.ListSshHosts(ctx)
	if err != nil {
		return out, err
	}
	for _, h := range rows {
		if !h.Enabled || h.ProjectID != nil {
			continue
		}
		out.Hosts = append(out.Hosts, h.Name)
		if h.AllowAutomation {
			out.AllowAutomation = append(out.AllowAutomation, h.Name)
		}
	}
	slices.Sort(out.Hosts)
	slices.Sort(out.AllowAutomation)
	return out, nil
}

// reachSecrets 是全局密钥的名字，按下发方式分开（列表查询本身不带密文）。
func (s *Service) reachSecrets(ctx context.Context) (apigen.BotReachSecrets, error) {
	out := apigen.BotReachSecrets{Names: []string{}, EnvNames: []string{}}
	rows, err := s.st.Q.ListSecrets(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if r.Mode == secrets.ModeEnv {
			out.EnvNames = append(out.EnvNames, r.Name)
		} else {
			out.Names = append(out.Names, r.Name)
		}
	}
	return out, nil
}

// reachWarnings 是值得主人留意的放宽项：联网开着、守门人 allow 档、工具级覆盖里有 allow、借了带登录态的 Profile、
// 有允许全自动使用的 SSH 主机。
func reachWarnings(r apigen.BotReach, st gate.Settings) []apigen.BotReachWarning {
	out := []apigen.BotReachWarning{}
	if r.Web.Access {
		out = append(out, apigen.BotReachWarning{Key: apigen.ReachWarnWebOn})
	}
	if st.Mode == gate.ModeAllow {
		out = append(out, apigen.BotReachWarning{Key: apigen.ReachWarnGateAllowMode})
	}
	// 守门人不给规则明细：只报有几条 allow（条数在 gate.ruleCounts.allow）
	if r.Gate.RuleCounts.Allow > 0 {
		out = append(out, apigen.BotReachWarning{Key: apigen.ReachWarnGateAllowRules})
	}
	if r.Profile != nil && r.Profile.SignedIn {
		out = append(out, apigen.BotReachWarning{Key: apigen.ReachWarnProfileSignedIn, Names: []string{r.Profile.Name}})
	}
	if len(r.SSH.AllowAutomation) > 0 {
		out = append(out, apigen.BotReachWarning{Key: apigen.ReachWarnSSHAutomation, Names: slices.Clone(r.SSH.AllowAutomation)})
	}
	return out
}
