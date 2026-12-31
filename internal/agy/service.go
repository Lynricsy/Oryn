// Package agy 是 M50 Antigravity 订阅模型供应商的网关（docs/plan-m50.md 第 3、4 节）：把有状态的 `agy acp` 包成无状态的
// OpenAI Chat Completions 端点，挂在出站代理的 /llm/antigravity 路由下。它做四件事：工具调用在 MCP 处挂起、按账本对账、
// 对不上就在新会话里重放、agy 进程与凭据只在控制面（host 子包负责沙箱）。Service 同时实现控制面 API 的 agyapi.Service。
package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/host"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Config 是 New 的参数。
type Config struct {
	// Antigravity 是已解析好的配置块（Dir 已是绝对路径）。
	Antigravity config.Antigravity
	Store       *store.Store
	// Version 是 orynd 的版本，如实填进 ACP 的 clientInfo。
	Version string
	// Apply 在注入的内置 provider 变化（启用、停用、登录、登出、名单或账号状态变化）时调用，重新下发 omp-home。
	Apply func()
	// HostOptions 传给 host.New（测试注入替身与时钟）。
	HostOptions host.Options
	// Now 是时钟；nil = time.Now。
	Now func() time.Time
}

// Service 是 Antigravity 网关。
type Service struct {
	cfg  Config
	now  func() time.Time
	log  *slog.Logger
	host *host.Host // nil 时本机不能运行 agy（unavailable 说明原因）
	eng  *engine
	gw   *gateway

	unavailable string // host 建不起来的原因

	// acctOp 串行化改凭据的操作（完成登录、登出）：一个的清理不会与另一个的提交交错。
	acctOp sync.Mutex

	mu sync.Mutex
	st settingsState
	// learned 是本进程在当前账号下看到过的各模型配置（不落库），发现只成功一部分时用来补齐。
	learned   map[string]conv.Discovered
	gen       uint64 // 账号代次：登出、熔断、开始提交一次登录时加一；请求、回合与登录都只在自己那一代里生效
	avail     string // 空 = 本机可用；否则是不可用的原因
	cloaker   *conv.Cloaker
	login     *host.Login
	install   *agyapi.InstallJob
	rejectAt  int64
	lastError string
	fp        string // 上一次注入内容的指纹
	// afterProbe 是测试钩子：完成登录时探测之后、提交之前调用。
	afterProbe func()

	builtins atomic.Pointer[[]agentcfg.BuiltinProvider]
	// planTried 是上一次为判断计费方式去查额度的时刻（毫秒），见 Billing。
	planTried atomic.Int64

	closeOnce sync.Once
}

// settingsState 是 antigravity_settings 那一行在内存里的样子。
type settingsState struct {
	enabled    bool
	riskAckAt  int64
	cloak      bool
	placement  string
	rules      []agyapi.CloakRule
	account    agyapi.Account
	roster     []agyapi.Model
	rosterAt   int64
	agyVersion string
}

var _ agyapi.Service = (*Service)(nil)

// New 建网关。本机不能运行 agy（非 Linux、沙箱不满足、目录建不出）时仍然成功：Status 如实报告原因，网关回明确的错误。
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("antigravity: 缺少 Store")
	}
	s := &Service{cfg: cfg, now: cfg.Now, log: cfg.HostOptions.Log}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	ho := cfg.HostOptions
	if ho.Now == nil {
		ho.Now = s.now
	}
	ctx := context.Background()
	if err := cfg.Store.Q.EnsureAntigravitySettings(ctx, s.nowMs()); err != nil {
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	row, err := cfg.Store.Q.GetAntigravitySettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	s.st = parseSettings(row)
	if s.cloaker, err = s.buildCloaker(s.st); err != nil {
		// 库里的规则在内置规则变化后可能不再合法：只用内置规则，主人在设置页修正
		s.log.Warn("antigravity: 追加的改写规则不合法，暂只用内置规则", "err", err)
		s.cloaker, _ = conv.NewCloaker(nil)
	}
	h, err := host.New(cfg.Antigravity, ho)
	if err != nil {
		s.unavailable = err.Error()
		s.log.Warn("antigravity: 本机不能运行 agy", "err", err)
	} else {
		s.host = h
		e, err := newEngine(s, h, cfg.Antigravity, cfg.Version)
		if err != nil {
			_ = h.Close()
			return nil, err
		}
		s.eng = e
	}
	s.gw = &gateway{svc: s}
	s.mu.Lock()
	s.avail = s.checkAvailability()
	s.refreshLocked()
	s.mu.Unlock()
	return s, nil
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

func parseSettings(row db.AntigravitySetting) settingsState {
	st := settingsState{
		enabled:   row.Enabled == 1,
		cloak:     row.Cloak == 1,
		placement: row.SystemPlacement,
		account:   agyapi.Account{State: agyapi.AccountState(row.AccountState)},
	}
	if row.RiskAckAt != nil {
		st.riskAckAt = *row.RiskAckAt
	}
	if row.AccountEmail != nil {
		st.account.Email = *row.AccountEmail
	}
	if row.AccountDetail != nil {
		st.account.Detail = *row.AccountDetail
	}
	if row.RosterAt != nil {
		st.rosterAt = *row.RosterAt
	}
	if row.AgyVersion != nil {
		st.agyVersion = *row.AgyVersion
	}
	_ = json.Unmarshal([]byte(row.CloakRules), &st.rules)
	_ = json.Unmarshal([]byte(row.Roster), &st.roster)
	return st
}

func (s *Service) buildCloaker(st settingsState) (*conv.Cloaker, error) {
	if !st.cloak {
		return nil, nil
	}
	return conv.NewCloaker(st.rules)
}

// checkAvailability 返回本机不能运行 agy 的原因；可用时为空串。
func (s *Service) checkAvailability() string {
	if s.host == nil {
		return s.unavailable
	}
	if !s.cfg.HostOptions.SkipSandbox {
		if err := s.host.Usable(); err != nil {
			if e, ok := agyapi.AsError(err); ok {
				return e.Message
			}
			return err.Error()
		}
	}
	b, err := s.host.Binary()
	switch {
	case err != nil:
		return err.Error()
	case b.Path == "":
		return "还没有安装 agy"
	case !host.Supported(b.Version):
		return fmt.Sprintf("agy 版本 %q 低于最低支持的 %s，请更新", b.Version, host.MinVersion)
	}
	return ""
}

// activeLocked 报告内置 provider 是否注入：本机可用、已启用且确认过风险、账号可用、名单非空。
func (s *Service) activeLocked() bool {
	return s.avail == "" && s.st.enabled && s.st.riskAckAt > 0 && s.st.account.State == agyapi.AccountOK && len(s.st.roster) > 0
}

// refreshLocked 重算注入的 provider；内容变了返回真（调用方解锁后调 Apply）。
func (s *Service) refreshLocked() bool {
	var list []agentcfg.BuiltinProvider
	fp := ""
	if s.activeLocked() {
		list = []agentcfg.BuiltinProvider{{Key: egress.BuiltinAntigravity, Node: providerNode(s.st.roster)}}
		raw, _ := json.Marshal(s.st.roster)
		fp = string(raw)
	}
	s.builtins.Store(&list)
	changed := fp != s.fp
	s.fp = fp
	return changed
}

// apply 在注入内容变化后重新下发。
func (s *Service) apply(changed bool) {
	if changed && s.cfg.Apply != nil {
		s.cfg.Apply()
	}
}

// providerNode 是注入 models.yml 的 provider（计划第 5 节）；baseUrl 由渲染写入。
func providerNode(roster []agyapi.Model) map[string]any {
	models := make([]any, 0, len(roster))
	for _, m := range roster {
		node := map[string]any{
			"id":            m.ID,
			"name":          m.Name,
			"reasoning":     len(m.Efforts) > 0,
			"input":         slices.Clone(m.Input),
			"contextWindow": m.ContextWindow,
			"maxTokens":     m.MaxTokens,
			"cost":          map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
		}
		if len(m.Efforts) > 0 {
			node["thinking"] = map[string]any{"mode": "effort", "efforts": slices.Clone(m.Efforts), "defaultLevel": m.DefaultEffort}
		}
		models = append(models, node)
	}
	return map[string]any{
		"api":  "openai-completions",
		"auth": "none",
		"compat": map[string]any{
			"sessionHeader":            sessionHeader,
			"thinkingFormat":           "openai",
			"supportsUsageInStreaming": true,
			"supportsStore":            false,
			"supportsDeveloperRole":    false,
			"supportsToolChoice":       true,
		},
		"models": models,
	}
}

// Builtins 返回要注入 models.yml 的内置 provider；没启用、没确认风险、账号不可用或名单为空时为 nil。
// 热路径（每次渲染都调用）：返回缓存，调用方不得修改。
func (s *Service) Builtins() []agentcfg.BuiltinProvider {
	if p := s.builtins.Load(); p != nil {
		return *p
	}
	return nil
}

// Active 报告内置 provider 是否正被注入（与 Builtins 非空同义）。
func (s *Service) Active() bool { return len(s.Builtins()) > 0 }

// Handler 返回 OpenAI 兼容端点（出站代理去掉 /llm/antigravity 前缀、放好调用方后交给它）。
func (s *Service) Handler() http.Handler { return s.gw }

// ForgetOrb 清掉一台 orb 名下的全部会话、会话库、账本与工作目录（orb 删除时调用）。
func (s *Service) ForgetOrb(orbID string) {
	if s.eng != nil && orbID != "" {
		s.eng.forgetOrb(orbID)
	}
}

// Close 停掉网关与 agy 进程。
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		l := s.login
		s.login = nil
		s.mu.Unlock()
		if l != nil {
			l.Cancel()
		}
		if s.eng != nil {
			s.eng.close()
		}
		if s.host != nil {
			_ = s.host.Close()
		}
	})
}

// gate 是 HTTP 入口的准入：网关不能接请求时返回错误（不写账号状态：这些错误不是 agy 报的），否则返回当前的账号代次。
func (s *Service) gate() (uint64, *conv.Classified) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen, s.gateLocked()
}

// admit 是排队出列、建 worker 之前的复核：除了 gate 的条件，账号代次还得是请求进来时那一代（期间没有登出、熔断或
// 重新登录），旧请求不会在新状态下起会话。
func (s *Service) admit(gen uint64) *conv.Classified {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.gateLocked(); c != nil {
		return c
	}
	if gen != s.gen {
		c := conv.NewError(conv.KindUpstream, "Antigravity 账号状态在排队期间变了，请重试")
		return &c
	}
	return nil
}

func (s *Service) gateLocked() *conv.Classified {
	var c conv.Classified
	switch {
	case s.eng == nil || s.avail != "":
		c = conv.NewError(conv.KindLogin, "本机不能运行 agy："+s.avail)
	case !s.st.enabled || s.st.riskAckAt == 0:
		c = conv.NewError(conv.KindLogin, "Antigravity 没有启用")
	case s.st.account.State == agyapi.AccountSuspended:
		c = conv.NewError(conv.KindSuspended, s.st.account.Detail)
	case s.st.account.State == agyapi.AccountVerification:
		c = conv.NewError(conv.KindVerification, "")
		c.Link = s.st.account.Detail
	case s.st.account.State != agyapi.AccountOK:
		c = conv.NewError(conv.KindLogin, "")
	case len(s.st.roster) == 0:
		c = conv.NewError(conv.KindLogin, "还没有模型名单")
	default:
		return nil
	}
	c.Account = ""
	return &c
}

// modelMeta 返回名单里的模型元数据；名单之外的按元数据表。
func (s *Service) modelMeta(id string) (agyapi.Model, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.st.roster {
		if m.ID == id {
			return m, true
		}
	}
	return conv.ModelMeta(id, nil), len(s.st.roster) == 0
}

// roster 返回当前名单。
func (s *Service) roster() []agyapi.Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.st.roster)
}

// promptSettings 返回改写器与系统提示词的放置方式。
func (s *Service) promptSettings() (*conv.Cloaker, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cloaker, s.st.placement
}

// noteError 记最近一次错误（诊断用）。
func (s *Service) noteError(c conv.Classified) {
	s.mu.Lock()
	s.lastError = c.Message
	if c.Kind == conv.KindPromptRejected {
		s.rejectAt = s.nowMs()
	}
	s.mu.Unlock()
}

// accountError 按 agy 报的账号类错误改账号状态（调用方已确认来源可信、停用已独立确认）。gen 是开回合时的账号代次：
// 那之后登出、熔断或重新登录过的，迟到的错误不再算数；已停用时只有新一代的成功登录能解除，别的错误改不动它。
// 停用先在内存里关上准入（代次加一、状态置停用），再落库、关掉全部会话；落库失败也保持熔断，只上报。
func (s *Service) accountError(c conv.Classified, gen uint64) {
	if c.Account == "" {
		return
	}
	detail := c.Detail
	if c.Kind == conv.KindVerification {
		detail = c.Link
	}
	s.mu.Lock()
	acct := agyapi.Account{State: c.Account, Email: s.st.account.Email, Detail: detail}
	if gen != s.gen || s.st.account.State == agyapi.AccountSuspended || s.st.account == acct {
		s.mu.Unlock()
		return
	}
	suspended := c.Kind == conv.KindSuspended
	if suspended {
		s.gen++
	}
	err := s.closeAccountLocked(acct)
	if err != nil {
		s.lastError = "写账号状态失败：" + err.Error()
	}
	changed := s.refreshLocked()
	s.mu.Unlock()
	if err != nil {
		s.log.Warn("antigravity: 写账号状态失败（内存里已生效）", "err", err)
	}
	s.apply(changed)
	if suspended && s.eng != nil {
		go s.eng.closeAll()
	}
}

// closeAccountLocked 把账号置成不可用的状态（登出、熔断、要求重新登录或验证）：先改内存（准入立即关上），再落库。
func (s *Service) closeAccountLocked(a agyapi.Account) error {
	s.st.account = a
	return s.storeAccountLocked(a)
}

// writeAccountLocked 把账号置成可用：先落库，成功了才改内存（落库失败时不放开准入）。
func (s *Service) writeAccountLocked(a agyapi.Account) error {
	err := s.storeAccountLocked(a)
	if err == nil {
		s.st.account = a
	}
	return err
}

func (s *Service) storeAccountLocked(a agyapi.Account) error {
	return s.cfg.Store.Q.SetAntigravityAccount(context.Background(), db.SetAntigravityAccountParams{
		AccountState: string(a.State), AccountEmail: nilIfEmpty(a.Email), AccountDetail: nilIfEmpty(a.Detail), UpdatedAt: s.nowMs(),
	})
}

func (s *Service) writeRosterLocked(r []agyapi.Model) error {
	if r == nil {
		r = []agyapi.Model{}
	}
	raw, _ := json.Marshal(r)
	var at *int64
	if len(r) > 0 {
		at = new(s.nowMs())
	}
	err := s.cfg.Store.Q.SetAntigravityRoster(context.Background(), db.SetAntigravityRosterParams{Roster: string(raw), RosterAt: at, UpdatedAt: s.nowMs()})
	if err == nil {
		s.st.roster = r
		s.st.rosterAt = 0
		if at != nil {
			s.st.rosterAt = *at
		}
	}
	return err
}

// signedIn 返回当前的账号代次；网关没启用或账号不可用时 ok 为假（与 gate 不同：名单为空时照样可以去发现）。
func (s *Service) signedIn() (gen uint64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen, s.avail == "" && s.st.enabled && s.st.riskAckAt > 0 && s.st.account.State == agyapi.AccountOK
}

// rosterSeen 记下父进程重启后第一次 session/new 看到的名单（只知道当前模型的档位，其余随后由 discoverSoon 补）。
func (s *Service) rosterSeen(v sighting) {
	v.caps = s.eng.capabilities()
	s.mu.Lock()
	gen := s.gen
	s.mu.Unlock()
	s.updateRoster(gen, v)
}

// mergeRosterLocked 把看到的配置并进 learned，返回合并后的名单。
func (s *Service) mergeRosterLocked(v sighting) []agyapi.Model {
	if s.learned == nil {
		s.learned = map[string]conv.Discovered{}
	}
	for id, d := range v.found {
		s.learned[id] = fillDiscovered(d, s.learned[id])
	}
	return v.roster(s.learned, s.st.roster)
}

// updateRoster 用看到的名单更新目录；变了就落库并重新下发。gen 是开始看时的账号代次，之后登出或重新登录过的不算数。
func (s *Service) updateRoster(gen uint64, v sighting) {
	s.mu.Lock()
	if gen != s.gen {
		s.mu.Unlock()
		return
	}
	r := s.mergeRosterLocked(v)
	if len(r) == 0 {
		s.mu.Unlock()
		return
	}
	same := rosterEqual(s.st.roster, r)
	var err error
	if !same {
		err = s.writeRosterLocked(r)
	}
	changed := s.refreshLocked()
	s.mu.Unlock()
	if err != nil {
		s.log.Warn("antigravity: 写模型名单失败", "err", err)
	}
	s.apply(changed)
}

func rosterEqual(a, b []agyapi.Model) bool {
	ra, _ := json.Marshal(a)
	rb, _ := json.Marshal(b)
	return string(ra) == string(rb)
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ---- agyapi.Service ----

// Status 汇总状态。
func (s *Service) Status(ctx context.Context) (agyapi.Status, error) {
	s.mu.Lock()
	avail := s.checkAvailability()
	changed := false
	if avail != s.avail {
		s.avail = avail
		changed = s.refreshLocked()
	}
	st := agyapi.Status{
		Available:         avail == "",
		UnavailableReason: avail,
		Enabled:           s.st.enabled,
		RiskAckAt:         s.st.riskAckAt,
		Account:           s.st.account,
		Models:            slices.Clone(s.st.roster),
		RosterAt:          s.st.rosterAt,
		Settings: agyapi.Settings{
			Cloak: s.st.cloak, SystemPlacement: s.st.placement,
			CloakRules: slices.Clone(s.st.rules), BuiltinRules: conv.BuiltinRules(),
		},
		MaxSessions: s.cfg.Antigravity.MaxSessions,
		Diagnostics: agyapi.Diagnostics{LastPromptRejectedAt: s.rejectAt, LastError: s.lastError, DeniedHosts: []agyapi.DeniedHost{}},
	}
	if st.Models == nil {
		st.Models = []agyapi.Model{}
	}
	if st.Settings.CloakRules == nil {
		st.Settings.CloakRules = []agyapi.CloakRule{}
	}
	if s.install != nil {
		job := *s.install
		st.Binary.Install = &job
	}
	if s.login != nil {
		st.LoginID = s.login.ID
	}
	s.mu.Unlock()
	s.apply(changed)
	st.Binary.MinVersion = host.MinVersion
	if s.host != nil {
		b, err := s.host.Binary()
		if err == nil {
			b.Install = st.Binary.Install
			st.Binary = b
		}
		st.Sandbox = s.host.Check()
		if q, ok := s.host.CachedQuota(); ok {
			st.Quota = &q
		}
		if d := s.host.Proxy().Denied(); d != nil {
			st.Diagnostics.DeniedHosts = d
		}
		st.Diagnostics.LogTail = s.host.LogTail()
	} else {
		st.Sandbox.Notes = []string{s.unavailable}
	}
	if s.eng != nil {
		st.ActiveSessions = s.eng.liveSessions()
	}
	return st, nil
}

// UpdateSettings 应用补丁。
func (s *Service) UpdateSettings(ctx context.Context, p agyapi.SettingsPatch) (agyapi.Status, error) {
	s.mu.Lock()
	next := s.st
	if p.AcknowledgeRisk != nil {
		if *p.AcknowledgeRisk {
			next.riskAckAt = s.nowMs()
		} else {
			next.riskAckAt, next.enabled = 0, false
		}
	}
	if p.Enabled != nil {
		if *p.Enabled && next.riskAckAt == 0 {
			s.mu.Unlock()
			return agyapi.Status{}, agyapi.ErrRiskAckRequired
		}
		next.enabled = *p.Enabled
	}
	if p.Cloak != nil {
		next.cloak = *p.Cloak
	}
	if p.SystemPlacement != nil {
		if v := *p.SystemPlacement; v != agyapi.PlacementUser && v != agyapi.PlacementAppend {
			s.mu.Unlock()
			return agyapi.Status{}, agyapi.Errorf(http.StatusBadRequest, "invalid_placement", "系统提示词的放置方式只能是 %s 或 %s", agyapi.PlacementUser, agyapi.PlacementAppend)
		}
		next.placement = *p.SystemPlacement
	}
	if p.CloakRules != nil {
		if err := conv.ValidateRules(*p.CloakRules); err != nil {
			s.mu.Unlock()
			return agyapi.Status{}, err
		}
		next.rules = slices.Clone(*p.CloakRules)
	}
	cloaker, err := s.buildCloaker(next)
	if err != nil {
		s.mu.Unlock()
		return agyapi.Status{}, err
	}
	rules := next.rules
	if rules == nil {
		rules = []agyapi.CloakRule{}
	}
	raw, _ := json.Marshal(rules)
	var ack *int64
	if next.riskAckAt > 0 {
		ack = new(next.riskAckAt)
	}
	err = s.cfg.Store.Q.UpdateAntigravitySettings(ctx, db.UpdateAntigravitySettingsParams{
		Enabled: boolInt(next.enabled), RiskAckAt: ack, Cloak: boolInt(next.cloak),
		SystemPlacement: next.placement, CloakRules: string(raw), UpdatedAt: s.nowMs(),
	})
	if err != nil {
		s.mu.Unlock()
		return agyapi.Status{}, fmt.Errorf("antigravity: %w", err)
	}
	s.st = next
	s.cloaker = cloaker
	changed := s.refreshLocked()
	s.mu.Unlock()
	s.apply(changed)
	return s.Status(ctx)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// InstallBinary 开始后台安装。
func (s *Service) InstallBinary(ctx context.Context) (agyapi.Status, error) {
	if s.host == nil {
		return agyapi.Status{}, agyapi.ErrUnavailable
	}
	s.mu.Lock()
	if s.install != nil && s.install.State == "running" {
		s.mu.Unlock()
		return agyapi.Status{}, agyapi.ErrInstallBusy
	}
	job := &agyapi.InstallJob{State: "running", StartedAt: s.nowMs()}
	s.install = job
	s.mu.Unlock()
	go s.runInstall(job)
	return s.Status(ctx)
}

func (s *Service) runInstall(job *agyapi.InstallJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	v, err := s.host.Install(ctx, func(done, total int64) {
		s.mu.Lock()
		job.Downloaded, job.Total = done, total
		s.mu.Unlock()
	})
	if err == nil {
		err = s.cfg.Store.Q.SetAntigravityAgyVersion(ctx, db.SetAntigravityAgyVersionParams{AgyVersion: &v, UpdatedAt: s.nowMs()})
	}
	s.mu.Lock()
	job.FinishedAt = s.nowMs()
	if err != nil {
		job.State, job.Error = "failed", err.Error()
	} else {
		job.State, job.Version = "done", v
		s.st.agyVersion = v
	}
	s.avail = s.checkAvailability()
	changed := s.refreshLocked()
	s.mu.Unlock()
	if err == nil && s.eng != nil {
		s.eng.restart()
	}
	s.apply(changed)
}

// BeginLogin 起 `agy acp --login`。
func (s *Service) BeginLogin(ctx context.Context) (agyapi.LoginStart, error) {
	s.mu.Lock()
	avail := s.checkAvailability()
	s.mu.Unlock()
	if s.host == nil || avail != "" {
		return agyapi.LoginStart{}, &agyapi.Error{Status: agyapi.ErrUnavailable.Status, Code: agyapi.ErrUnavailable.Code, Message: "本机不能运行 agy：" + avail}
	}
	l, err := s.host.BeginLogin(ctx)
	if err != nil {
		return agyapi.LoginStart{}, err
	}
	s.mu.Lock()
	s.login = l
	s.mu.Unlock()
	return agyapi.LoginStart{LoginID: l.ID, URL: l.URL, ExpiresAt: l.ExpiresAt.UnixMilli()}, nil
}

func (s *Service) takeLogin(id string) (*host.Login, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.login
	if l == nil || l.ID != id || s.host.ActiveLogin() != l {
		return nil, agyapi.ErrLoginNotFound
	}
	return l, nil
}

// FinishLogin 提交授权码，成功后重启 agy、探一次会话取模型名单。提交从开新的一代起算：之前准入的请求、开的回合
// 都不再能改账号状态；探测期间要是熔断过（代次又变了），这次登录不提交。与登出串行。
func (s *Service) FinishLogin(ctx context.Context, loginID, code string) (agyapi.Status, error) {
	s.acctOp.Lock()
	defer s.acctOp.Unlock()
	l, err := s.takeLogin(loginID)
	if err != nil {
		return agyapi.Status{}, err
	}
	if err := l.Submit(ctx, code); err != nil {
		return agyapi.Status{}, err
	}
	s.mu.Lock()
	if s.login == l {
		s.login = nil
	}
	s.gen++
	gen := s.gen
	s.mu.Unlock()
	// 新凭据只对新进程生效
	s.eng.restart()
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*rpcTimeout)
	seen, perr := s.eng.probe(pctx, true, s.eng.acquireSlot)
	cancel()
	if s.afterProbe != nil {
		s.afterProbe()
	}
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return agyapi.Status{}, agyapi.Errorf(http.StatusConflict, "login_superseded", "登录期间账号状态变了（登出或停用），这次登录没有生效，请重新登录")
	}
	if perr != nil {
		c := classify(perr)
		s.lastError = c.Message
		var werr error
		if c.Account != "" {
			werr = s.closeAccountLocked(agyapi.Account{State: c.Account, Email: l.Email()})
		}
		changed := s.refreshLocked()
		s.mu.Unlock()
		if werr != nil {
			s.log.Warn("antigravity: 写账号状态失败（内存里已生效）", "err", werr)
		}
		s.apply(changed)
		return agyapi.Status{}, agyapi.Errorf(http.StatusBadGateway, "login_failed", "登录成功，但探测会话失败：%s", c.Message)
	}
	s.learned = nil // 换了账号或重新登录：之前看到的不再作数
	roster := s.mergeRosterLocked(seen)
	werr := errors.Join(s.writeAccountLocked(agyapi.Account{State: agyapi.AccountOK, Email: l.Email()}), s.writeRosterLocked(roster))
	changed := s.refreshLocked()
	s.mu.Unlock()
	if werr != nil {
		return agyapi.Status{}, fmt.Errorf("antigravity: %w", werr)
	}
	s.apply(changed)
	return s.Status(ctx)
}

// CancelLogin 取消进行中的登录。
func (s *Service) CancelLogin(ctx context.Context, loginID string) error {
	l, err := s.takeLogin(loginID)
	if err != nil {
		return err
	}
	l.Cancel()
	s.mu.Lock()
	if s.login == l {
		s.login = nil
	}
	s.mu.Unlock()
	return nil
}

// SignOut 关全部会话，删凭据、会话库与账本。先在内存里关上准入（代次加一、状态置登出），再清理：已排队的请求出列时
// 过不了准入，旧回合迟到的错误也改不动状态。与完成登录串行。
func (s *Service) SignOut(ctx context.Context) (agyapi.Status, error) {
	if s.host == nil {
		return agyapi.Status{}, agyapi.ErrUnavailable
	}
	s.acctOp.Lock()
	defer s.acctOp.Unlock()
	s.mu.Lock()
	s.gen++
	err := s.closeAccountLocked(agyapi.Account{State: agyapi.AccountSignedOut})
	changed := s.refreshLocked()
	s.mu.Unlock()
	s.apply(changed)
	s.eng.closeAll()
	s.eng.restart()
	err = errors.Join(err, s.host.SignOut(), s.eng.clearLedgers())
	s.mu.Lock()
	s.learned = nil
	err = errors.Join(err, s.writeRosterLocked(nil))
	changed = s.refreshLocked()
	s.mu.Unlock()
	s.apply(changed)
	if err != nil {
		return agyapi.Status{}, fmt.Errorf("antigravity: 登出：%w", err)
	}
	return s.Status(ctx)
}

// RefreshQuota 立即查一次额度，同时重新发现模型名单；名单逾期没做完时先返回，后台做完再下发。
func (s *Service) RefreshQuota(ctx context.Context) (agyapi.Status, error) {
	if s.host == nil {
		return agyapi.Status{}, agyapi.ErrUnavailable
	}
	found := s.eng.discover(s.eng.acquireSlot)
	late := time.NewTimer(refreshWait)
	defer late.Stop()
	_, _ = s.host.RefreshQuota(ctx) // 失败写在 Quota.Error 里，照常返回状态
	select {
	case <-found:
	case <-late.C:
	case <-ctx.Done():
	}
	return s.Status(ctx)
}

// quotaHasRoom 立即刷新额度并报告是否还有余量（判定「提示词被拒」用）。
func (s *Service) quotaHasRoom(ctx context.Context) bool {
	q, err := s.host.RefreshQuota(ctx)
	if err != nil && len(q.Groups) == 0 {
		return false
	}
	for _, g := range q.Groups {
		for _, b := range g.Buckets {
			if !b.Disabled && b.RemainingFraction > 0 {
				return true
			}
		}
	}
	return false
}
