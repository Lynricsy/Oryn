package coord

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// ModelInfo 是 list_models 返回给协调者的可用模型摘要。
type ModelInfo struct {
	Provider        string   `json:"provider"`
	ID              string   `json:"id"`
	Name            string   `json:"name,omitempty"`
	Reasoning       bool     `json:"reasoning,omitempty"`
	Thinking        []string `json:"thinking,omitempty"`
	ThinkingDefault string   `json:"thinkingDefault,omitempty"`
	ContextWindow   int      `json:"contextWindow,omitempty"`
}

// ModelCatalog 提供中央模型目录与内置子代理定义（由 server.go 经 *modelcat.Catalog 适配）。
type ModelCatalog interface {
	Models(ctx context.Context) ([]ModelInfo, error)
	BundledAgents(ctx context.Context) ([]agentcfg.AgentSpec, error)
}

// SetModelCatalog 设置中央模型目录与内置子代理来源；须在服务对外可用之前调用。
// 未设置时 list_models 返回 coordinator_unavailable，内置子代理回退到 agentcfg.DefaultBundledTaskAgents。
func (s *Service) SetModelCatalog(c ModelCatalog) { s.models = c }

// agentSpecsProvider 是 GlobalConfig 的可选扩展（*agentcfg.Home 实现）：读取 omp-home/agents/*.md 的完整定义。
type agentSpecsProvider interface {
	AgentSpecs() ([]agentcfg.AgentSpec, []agentcfg.AgentWarning, error)
}

// spaceRoleCatalog 是 Space 协调者可见的可用 agent role（subagent 配置）与排除集合快照。
type spaceRoleCatalog struct {
	specs    []agentcfg.AgentSpec
	byName   map[string]agentcfg.AgentSpec
	disabled map[string]bool
	// modelRoles 是全部已知模型角色（agentcfg.ParseKnownRoles 的顺序：cycleOrder 在前）。它与 agent role 是两套名字，
	// 可以重名（内置就都有 task）：create_thread 里 role 指前者，modelRole 指后者。
	modelRoles []agentcfg.KnownRole
}

func (c spaceRoleCatalog) namesHint() string {
	names := make([]string, 0, len(c.specs))
	for _, s := range c.specs {
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

// globalConfigBytes 读全局 config.yml；没有配置或读取失败返回 nil（按缺省配置继续）。
func (s *Service) globalConfigBytes() []byte {
	if s.home == nil {
		return nil
	}
	b, _, err := s.home.Get(agentcfg.ConfigFile)
	if err != nil {
		return nil
	}
	return b
}

// parseModelRoles 返回 config 里的已知模型角色；YAML 不合法时按缺省配置。
func parseModelRoles(config []byte) []agentcfg.KnownRole {
	roles, err := agentcfg.ParseKnownRoles(config)
	if err != nil {
		roles, _ = agentcfg.ParseKnownRoles(nil)
	}
	return roles
}

// checkModelRole 校验 Space 协调者给出的模型角色存在（create_thread 的 modelRole、set_schedule 的 role 共用）：
// 名字须是 cycleOrder、modelRoles 的键或内置角色之一，否则报错并列出可选值。
func checkModelRole(roles []agentcfg.KnownRole, role string) error {
	if hasModelRole(roles, role) {
		return nil
	}
	names := make([]string, len(roles))
	for i, r := range roles {
		names[i] = r.Role
	}
	return errf(CodeInvalid, "unknown model role %q; choose one of: %s", cleanOneLine(role, maxRoleEcho), strings.Join(names, ", "))
}

func hasModelRole(roles []agentcfg.KnownRole, role string) bool {
	return slices.ContainsFunc(roles, func(r agentcfg.KnownRole) bool { return r.Role == role })
}

// maxRoleEcho 是错误与审计里回显角色名的上限（字符）。
const maxRoleEcho = 64

// loadSpaceRoles 汇集 Space 协调者可用的 agent role（内置 task subagents + 用户 agents/*.md）与模型角色，
// 对前者应用 config.yml 的 task.disabledAgents 与 task.agentModelOverrides。
func (s *Service) loadSpaceRoles(ctx context.Context) spaceRoleCatalog {
	cfgBytes := s.globalConfigBytes()
	cat := spaceRoleCatalog{
		byName:     make(map[string]agentcfg.AgentSpec),
		disabled:   make(map[string]bool),
		modelRoles: parseModelRoles(cfgBytes),
	}
	taskCfg := agentcfg.ParseTaskSettings(cfgBytes)
	for _, name := range taskCfg.DisabledAgents {
		if name != "" {
			cat.disabled[name] = true
		}
	}

	merged := make(map[string]agentcfg.AgentSpec)
	var bundled []agentcfg.AgentSpec
	if s.models != nil {
		if got, berr := s.models.BundledAgents(ctx); berr == nil && len(got) > 0 {
			bundled = got
		}
	}
	if len(bundled) == 0 {
		bundled = agentcfg.DefaultBundledTaskAgents()
	}
	for _, sp := range bundled {
		if sp.Name != "" {
			merged[sp.Name] = sp
		}
	}
	if prov, ok := s.home.(agentSpecsProvider); ok {
		if userSpecs, _, uerr := prov.AgentSpecs(); uerr == nil {
			for _, sp := range userSpecs {
				if sp.Name != "" {
					merged[sp.Name] = sp
				}
			}
		}
	}

	cat.specs = make([]agentcfg.AgentSpec, 0, len(merged))
	for name, sp := range merged {
		if name == "default" || cat.disabled[name] {
			continue
		}
		if ov := taskCfg.AgentModelOverrides[name]; len(ov) > 0 {
			sp.Model = slices.Clone(ov)
		}
		cat.byName[name] = sp
		cat.specs = append(cat.specs, sp)
	}
	slices.SortFunc(cat.specs, func(a, b agentcfg.AgentSpec) int { return strings.Compare(a.Name, b.Name) })
	return cat
}

// applySpaceCreateRole 把 Space 协调者 create_thread 的 role / modelRole / model / thinkingLevel 映射到 threads.CreateParams：
//   - thinkingLevel 非空时先校验合法档位；
//   - 未指定 role（或 role=="default"）→ 普通工作线程：模型按 modelRole 或 model，两者都没给时显式走 "default"；
//   - 指定了具体 subagent role（被禁用的除外）→ 以该 subagent 的提示词、工具白名单、模型与思考档位启动普通工作线程；
//   - modelRole 是模型角色（cycleOrder / modelRoles / 内置），与 model 互斥；两者都优先于 subagent 自带的模型；
//   - 思考档位：显式 thinkingLevel > subagent > 模型角色自带（后者不写进参数，由 omp 应用）。
//
// 返回生效的 agent role（没有为空）。
func (s *Service) applySpaceCreateRole(ctx context.Context, a createThreadArgs, p *threads.CreateParams) (string, error) {
	thinking := strings.TrimSpace(a.ThinkingLevel)
	if thinking != "" && !agentcfg.ValidThinkingLevel(thinking) {
		return "", errf(CodeInvalid, "invalid thinkingLevel %q (must be one of: off, minimal, low, medium, high, xhigh, max, persistent, auto)", thinking)
	}
	p.ThinkingLevel = thinking

	role, modelRole := strings.TrimSpace(a.Role), strings.TrimSpace(a.ModelRole)
	if modelRole != "" {
		if p.Model != nil {
			return "", errf(CodeInvalid, "give model or modelRole, not both")
		}
		if err := checkModelRole(parseModelRoles(s.globalConfigBytes()), modelRole); err != nil {
			return "", err
		}
	}
	if role == "" || role == "default" {
		if p.Model != nil {
			return "", nil
		}
		p.Role = cmp.Or(modelRole, "default")
		return "default", nil
	}

	cat := s.loadSpaceRoles(ctx)
	if cat.disabled[role] {
		return "", errf(CodeInvalid, "agent role %q is disabled", role)
	}
	spec, ok := cat.byName[role]
	if !ok {
		hint := ""
		if hasModelRole(cat.modelRoles, role) {
			hint = " (it is a model role: pass it as modelRole)"
		}
		return "", errf(CodeInvalid, "unknown agent role %q%s; omit role (or pass \"default\") or choose one of: %s", cleanOneLine(role, maxRoleEcho), hint, cat.namesHint())
	}

	p.AgentRole = spec.Name
	p.AppendSystemPrompt = buildRoleAppendPrompt(spec)
	if spec.Tools != nil {
		p.AllowedTools = slices.Clone(spec.Tools)
		if p.AllowedTools == nil {
			p.AllowedTools = []string{}
		}
	}
	p.Role, p.Model, p.ThinkingLevel = resolveRoleModelAndThinking(spec, modelRole, p.Model, thinking, cat.modelRoles)
	return spec.Name, nil
}

// resolveRoleModelAndThinking 结合显式覆盖与 subagent 配置确定工作线程的开场模型、模型角色与思考档位。
// 优先级：显式 model 或 modelRole（二者互斥）> agentModelOverrides / frontmatter model > "default"；
// 思考档位：显式 thinkingLevel > frontmatter thinkingLevel > model 选择器的 `:level` 后缀。
func resolveRoleModelAndThinking(spec agentcfg.AgentSpec, explicitRole string, explicitModel *apigen.ModelRef, explicitThinking string, known []agentcfg.KnownRole) (modelRole string, modelRef *apigen.ModelRef, thinking string) {
	if explicitRole != "" || explicitModel != nil {
		// subagent 模型选择器的 `:level` 后缀属于被换掉的那个模型，不沿用
		return explicitRole, explicitModel, firstValidThinking(explicitThinking, spec.ThinkingLevel)
	}
	for _, raw := range spec.Model {
		for part := range strings.SplitSeq(raw, ",") {
			sel := strings.TrimSpace(part)
			if sel == "" {
				continue
			}
			r, m, lvl, ok := parseRoleModelSelector(sel, known)
			if !ok {
				continue
			}
			return r, m, firstValidThinking(explicitThinking, spec.ThinkingLevel, lvl)
		}
	}
	return "default", nil, firstValidThinking(explicitThinking, spec.ThinkingLevel)
}

// parseRoleModelSelector 解析 subagent 的单条 model 选择器（`@role`、`pi/role`、`*`、已知 role 名或 `provider/id`，
// 均可带可选的 `:thinkingLevel` 后缀）。
func parseRoleModelSelector(sel string, known []agentcfg.KnownRole) (role string, model *apigen.ModelRef, level string, ok bool) {
	base, lvl := splitThinkingSuffix(sel)
	if base == "*" {
		return "default", nil, lvl, true
	}
	if strings.HasPrefix(base, "@") {
		if r := strings.TrimSpace(strings.TrimPrefix(base, "@")); r != "" {
			return r, nil, lvl, true
		}
		return "", nil, "", false
	}
	if strings.HasPrefix(base, "pi/") {
		if r := strings.TrimSpace(strings.TrimPrefix(base, "pi/")); r != "" {
			return r, nil, lvl, true
		}
		return "", nil, "", false
	}
	if m, valid := parseModelRef(base); valid {
		return "", m, lvl, true
	}
	if hasModelRole(known, base) {
		return base, nil, lvl, true
	}
	return "", nil, "", false
}

// splitThinkingSuffix 仅在末尾 `:suffix` 属于合法 omp 思考档位时拆分（不误拆 openrouter `:exacto` 等后缀）。
func splitThinkingSuffix(sel string) (base, level string) {
	i := strings.LastIndexByte(sel, ':')
	if i <= 0 {
		return sel, ""
	}
	suffix := strings.TrimSpace(sel[i+1:])
	if agentcfg.ValidThinkingLevel(suffix) {
		return strings.TrimSpace(sel[:i]), suffix
	}
	return sel, ""
}

func firstValidThinking(candidates ...string) string {
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c != "" && agentcfg.ValidThinkingLevel(c) {
			return c
		}
	}
	return ""
}

// buildRoleAppendPrompt 生成按 subagent 配置启动普通工作线程时追加到系统提示词末尾的段落。
func buildRoleAppendPrompt(spec agentcfg.AgentSpec) string {
	var b strings.Builder
	b.WriteString("# Agent Role: ")
	b.WriteString(spec.Name)
	if desc := cleanOneLine(spec.Description, 300); desc != "" {
		b.WriteString(" — ")
		b.WriteString(desc)
	}
	b.WriteString("\n\nYou are running as a standalone Oryn work thread configured with the \"")
	b.WriteString(spec.Name)
	b.WriteString("\" role (not as a nested subagent). Respond directly in this thread rather than calling `yield`.\n")
	if body := strings.TrimSpace(spec.SystemPrompt); body != "" {
		b.WriteString("\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	return b.String()
}

// formatSpaceRolesPrompt 构造注入到 Space 协调者系统提示词末尾的可用 agent role 与模型角色说明段。
func formatSpaceRolesPrompt(cat spaceRoleCatalog) string {
	var b strings.Builder
	b.WriteString("Agent roles for create_thread:\n")
	b.WriteString("- Most threads you dispatch should use `default` (omit `role` or pass `role: \"default\"`). Only specify a specialist agent role when the task clearly matches its specialty.\n")
	b.WriteString("- Passing an agent role starts a standalone work thread with that subagent's prompt, tool set, and default model (not as a nested subagent).\n")
	b.WriteString("- If you omit `role`, `modelRole` and `model`, the thread uses `default`. You can also pass `modelRole` (a model role, listed below) or `model` (as `provider/id`; call `list_models` to inspect available models) and/or `thinkingLevel` (`off`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`, `persistent`, `auto`) to override the role or default settings.\n")
	b.WriteString("- Available roles:\n")
	b.WriteString("  - `default`: Standard full-capability work thread (use this for most tasks).")
	for _, sp := range cat.specs {
		b.WriteString("\n  - `")
		b.WriteString(sp.Name)
		b.WriteString("`")
		if desc := cleanOneLine(sp.Description, 200); desc != "" {
			b.WriteString(": ")
			b.WriteString(desc)
		}
	}
	b.WriteString("\n\n")
	writeModelRolesPrompt(&b, cat.modelRoles)
	return b.String()
}

// writeModelRolesPrompt 列出模型角色：cycleOrder 里的与配了模型的逐个写显示名和模型，其余内置角色并成一行。
func writeModelRolesPrompt(b *strings.Builder, roles []agentcfg.KnownRole) {
	b.WriteString("Model roles (create_thread `modelRole`, set_schedule `role`):\n")
	b.WriteString("- A model role is a name the owner configured for a model; it only decides which model a thread runs on. It is not an agent role: in create_thread, `role` sets the prompt and tools and `modelRole` sets the model, and the two can be combined (`modelRole` then replaces the agent role's own model). Some names exist in both lists and mean different things.\n")
	b.WriteString("- When the owner names a model role, pass it as `modelRole`. `modelRole` and `model` exclude each other. An explicit `thinkingLevel` wins over the agent role's level, which wins over the model role's own level.\n")
	b.WriteString("- In set_schedule, `role` is a model role; agent roles are not available there.\n")
	b.WriteString("- Available model roles:")
	var rest []string
	for _, r := range roles {
		if !r.InCycle && r.Selector == "" {
			rest = append(rest, "`"+cleanOneLine(r.Role, maxRoleEcho)+"`")
			continue
		}
		b.WriteString("\n  - `" + cleanOneLine(r.Role, maxRoleEcho) + "`")
		if name := cleanOneLine(r.Name, 100); name != "" {
			b.WriteString(" (" + name + ")")
		}
		if sel := cleanOneLine(r.Selector, 200); sel != "" {
			b.WriteString(": " + sel)
		} else {
			b.WriteString(": no model configured")
		}
	}
	if len(rest) > 0 {
		b.WriteString("\n  - Built in, no model configured: " + strings.Join(rest, ", "))
	}
}

func cleanOneLine(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	return truncRunes(s, maxRunes)
}

// ---- list_models ----

type listModelsArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

const (
	defaultListModelsLimit = 50
	maxListModelsLimit     = 200
)

func (s *Service) toolListModels(ctx context.Context, c toolCtx) (any, error) {
	var a listModelsArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	if s.models == nil {
		return nil, errf(CodeCoordinatorUnavailable, "model catalog is not available")
	}
	all, err := s.models.Models(ctx)
	if err != nil {
		return nil, errf(CodeCoordinatorUnavailable, "model catalog failed: %s", err.Error())
	}
	q := strings.ToLower(strings.TrimSpace(a.Query))
	filtered := make([]ModelInfo, 0, len(all))
	for _, m := range all {
		if q != "" {
			selector := strings.ToLower(m.Provider + "/" + m.ID)
			name := strings.ToLower(m.Name)
			if !strings.Contains(selector, q) && !strings.Contains(name, q) {
				continue
			}
		}
		filtered = append(filtered, m)
	}
	limit := a.Limit
	if limit <= 0 {
		limit = defaultListModelsLimit
	}
	limit = min(limit, maxListModelsLimit)
	total := len(filtered)
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return map[string]any{"models": filtered, "total": total}, nil
}
