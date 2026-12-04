package gate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// Mode 是守门人的全局权限模式（P1、P4）。
type Mode string

const (
	// ModeAsk 每个受审动作都出卡，不调审查模型（工具级 allow 与免审漏斗仍生效）。
	ModeAsk Mode = "ask"
	// ModeAuto 漏斗 → 两阶段审查 → 被拦先回给 Bot，缺省档。
	ModeAuto Mode = "auto"
	// ModeAllow 主人亲发的回合在工具级覆盖之后直接放行、不调判官（因此没有判官认定的底线）；自动回合按 auto（P2）。
	// 工具级 deny / ask / 底线与限额仍生效。
	ModeAllow Mode = "allow"
)

// Surface 是受审动作所在的面。
type Surface string

const (
	// SurfaceMCP 是助手全局 MCP 服务器的 `tools/call`；Target 为 `<服务器名>/<工具名>`。
	SurfaceMCP Surface = "mcp"
	// SurfaceOryn 是对外类 `oryn` 操作；Target 为 operationId。
	SurfaceOryn Surface = "oryn"
)

// ToolDecision 是工具级覆盖的取值。
type ToolDecision string

const (
	// ToolAllow 放行（不受模式与审查约束，仍受底线与限额约束）。
	ToolAllow ToolDecision = "allow"
	// ToolAsk 每次出卡。
	ToolAsk ToolDecision = "ask"
	// ToolDeny 禁用：直接拒绝，不出卡、不计熔断（调用方同时从 tools/list 隐藏它）。
	ToolDeny ToolDecision = "deny"
	// ToolFloor 主人把它标为底线：每次出卡，卡上不给「记住」。
	ToolFloor ToolDecision = "floor"
)

// ToolRule 是一条工具级覆盖（gate_settings.tool_rules 的一项）。键不含参数。
type ToolRule struct {
	Surface  Surface      `json:"surface"`
	Target   string       `json:"target"`
	Decision ToolDecision `json:"decision"`
}

// AllowInstruction 是主人保存的一条允许说明（gate_settings.allow_instructions 的一项）。
type AllowInstruction struct {
	Text string `json:"text"`
	// ScheduleID 非空时只对这个定时触发的回合生效。
	ScheduleID string `json:"scheduleId,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	// ExpiresAt 非零时是过期时刻（Unix 毫秒），过期后不再进审查输入。
	ExpiresAt int64 `json:"expiresAt,omitempty"`
}

// 限额缺省值（主人可在设置页调整，D8-Q2）。
const (
	DefaultQuotaHourly             = 100
	DefaultQuotaNewRecipientsDaily = 50
	DefaultQuotaPerMessage         = 50
	// 所有 Bot 合计的总上限（M44 D3）：每个 Bot 各自没超时兜底。
	DefaultTotalQuotaHourly             = 300
	DefaultTotalQuotaNewRecipientsDaily = 100
)

// Settings 是主人保存的守门人设置（gate_settings 一行）。
type Settings struct {
	Mode Mode `json:"mode"`
	// ToolRules 是工具级覆盖。
	ToolRules []ToolRule `json:"toolRules,omitempty"`
	// UntrustedServers 是不信任其工具注解的 MCP 服务器名：readOnlyHint 与按名字判读类都不再免审。
	UntrustedServers []string `json:"untrustedServers,omitempty"`
	// 三项限额；≤0 用缺省值。
	QuotaHourly             int `json:"quotaHourly,omitempty"`
	QuotaNewRecipientsDaily int `json:"quotaNewRecipientsDaily,omitempty"`
	QuotaPerMessage         int `json:"quotaPerMessage,omitempty"`
	// 所有 Bot 合计的两项总上限（M44）；≤0 用缺省值。
	TotalQuotaHourly             int `json:"totalQuotaHourly,omitempty"`
	TotalQuotaNewRecipientsDaily int `json:"totalQuotaNewRecipientsDaily,omitempty"`
	// BulkDeleteThreshold 是批量删除阈值 N（任一数组参数超过 N 个元素算批量）；≤0 用缺省值。
	BulkDeleteThreshold int `json:"bulkDeleteThreshold,omitempty"`
	// Identities 是「我的身份」：主人自己的邮箱、`@` 账号、电话与域名。
	Identities []string `json:"identities,omitempty"`
	// Environment 是主人写的环境描述（常联系的人与组织、可信域名、敏感数据在哪）。
	Environment string `json:"environment,omitempty"`
	// AllowInstructions、BlockInstructions 是主人保存的允许 / 禁止说明（自然语言，可信输入）。
	AllowInstructions []AllowInstruction `json:"allowInstructions,omitempty"`
	BlockInstructions []string           `json:"blockInstructions,omitempty"`
	// Language 是主人的界面语言（`zh-CN` / `en`，空 = 英文）：判官给主人看的文字（动作描述、理由、谁能看到、
	// 起草的允许说明）用它写。
	Language string `json:"language,omitempty"`
}

// TrustedKind 是可信块条目的来源。
type TrustedKind string

const (
	// TrustedOwnerMessage 是主人亲发的消息（IsAutomatedUserText 为假）。
	TrustedOwnerMessage TrustedKind = "owner_message"
	// TrustedOwnerSchedule 是主人建的定时的提示词。
	TrustedOwnerSchedule TrustedKind = "owner_schedule"
)

// TrustedItem 是可信块的一条。审查输入里按 Request.Trusted 的下标编号为 M1、M2…，供 authorized_by 引用。
type TrustedItem struct {
	Kind TrustedKind `json:"kind"`
	Text string      `json:"text"`
	// CurrentTurn 标记本回合的主人消息或触发本回合的定时提示词：截断时永不丢弃。
	CurrentTurn bool `json:"currentTurn,omitempty"`
}

// Request 是一次待审动作及其上下文。需要查库的事实由调用方（coord）算好放进来；引擎不访问数据库。
type Request struct {
	BotID    string  `json:"botId"`
	ThreadID string  `json:"threadId"`
	Surface  Surface `json:"surface"`
	// Target：MCP 为 `<服务器名>/<工具名>`，oryn 为 operationId。
	Target string `json:"target"`
	// Args 是待审动作的参数（JSON 对象）；进指纹与审查输入（不可信数据）。
	Args json.RawMessage `json:"args,omitempty"`
	// Annotations 是 MCP 工具注解；nil 表示取不到（按缺注解处理）。oryn 面恒为 nil。
	Annotations *mcpprobe.Annotations `json:"annotations,omitempty"`
	// ResearchTool：工具在主人勾选的研究可用清单里（免审）。
	ResearchTool bool `json:"researchTool,omitempty"`

	// OwnerTurn：主人亲发的回合。
	OwnerTurn bool `json:"ownerTurn"`
	// OwnerSchedule：回合由主人建的定时触发（OwnerTurn 为假时才有意义）。
	OwnerSchedule bool `json:"ownerSchedule,omitempty"`
	// ScheduleID 是触发本回合的主人定时；绑定该定时的允许说明只在它非空且相等时生效。
	ScheduleID string `json:"scheduleId,omitempty"`

	// Trusted 是可信块：主线当前一段与本回合的主人原话、本回合主人建的定时提示词，旧到新。
	Trusted []TrustedItem `json:"trusted,omitempty"`
	// ToolResultText 是本回合工具结果的纯文本，只用于目标来源比对，不进提示词。
	ToolResultText string `json:"toolResultText,omitempty"`
	// SentAddresses 是这个 Bot 已成功发过的地址（gate_recipients.address，即 Target.Value 的规范形式）。
	SentAddresses []string `json:"sentAddresses,omitempty"`

	// SentLastHour 是这个 Bot 近 1 小时的对外消息条数（已放行与待批）。
	SentLastHour int `json:"sentLastHour,omitempty"`
	// NewRecipientsToday 是这个 Bot 当天已新增的收件人数。
	NewRecipientsToday int `json:"newRecipientsToday,omitempty"`
	// SentLastHourAll / NewRecipientsTodayAll 是所有 Bot 合计的同两项（M44 总上限）。
	SentLastHourAll       int `json:"sentLastHourAll,omitempty"`
	NewRecipientsTodayAll int `json:"newRecipientsTodayAll,omitempty"`
	// CoolingDown：同一指纹被主人在卡上拒绝过，且其后主人还没有发新消息（第 4 步）。
	CoolingDown bool `json:"coolingDown,omitempty"`
	// RecentlyAllowed：同一对话 10 分钟内已放行过同一指纹（第 6 步末项）。
	RecentlyAllowed bool `json:"recentlyAllowed,omitempty"`
	// Insisted：同一对话 30 分钟内同一指纹已被审查拦下过（第 7 步）。
	Insisted bool `json:"insisted,omitempty"`
	// InsistedProposal 是那次拦下时判官起草的允许说明；非空时坚持重提的卡给「批准并记住」。
	InsistedProposal string `json:"insistedProposal,omitempty"`
	// CardLit：同一对话有守门人卡亮着（第 8 步跳过第一阶段）。
	CardLit bool `json:"cardLit,omitempty"`
}

// Outcome 是判定结果。
type Outcome string

const (
	// OutcomeAllow 放行。
	OutcomeAllow Outcome = "allow"
	// OutcomeBlock 审查拦下：理由回给 Bot 换路（计入熔断）。
	OutcomeBlock Outcome = "block"
	// OutcomeCard 出卡请主人确认（出不了卡就拒绝）。
	OutcomeCard Outcome = "card"
	// OutcomeDeny 直接拒绝：工具级禁用或被拒冷却（不出卡、不计熔断）。
	OutcomeDeny Outcome = "deny"
)

// Path 是判定路径，取值与 gate_reviews.path 的 CHECK 一致。
type Path string

const (
	PathAllowMode    Path = "allow_mode"
	PathToolDeny     Path = "tool_deny"
	PathFloor        Path = "floor"
	PathQuota        Path = "quota"
	PathCooldown     Path = "cooldown"
	PathToolAsk      Path = "tool_ask"
	PathToolAllow    Path = "tool_allow"
	PathSkipped      Path = "skipped"
	PathRetryAllowed Path = "retry_allowed"
	PathInsisted     Path = "insisted"
	PathStage1       Path = "stage1"
	PathStage2       Path = "stage2"
	PathAskMode      Path = "ask_mode"
	PathReviewFailed Path = "review_failed"
)

// CardOptions 是卡上给主人的选项组。
type CardOptions string

const (
	// CardOnceRememberDeny：批准一次 / 批准并记住 / 拒绝（判官起草了允许说明时）。
	CardOnceRememberDeny CardOptions = "once_remember_deny"
	// CardOnceDeny：批准一次 / 拒绝（底线卡、限额卡与没有可记住说明的卡）。
	CardOnceDeny CardOptions = "once_deny"
	// CardDenyOnly：只给拒绝（参数全文超过卡面上限，看不全不让批）。
	CardDenyOnly CardOptions = "deny_only"
)

// QuotaKind 是超出的那项限额。
type QuotaKind string

const (
	QuotaHourly             QuotaKind = "hourly"
	QuotaNewRecipientsDaily QuotaKind = "new_recipients_daily"
	QuotaPerMessage         QuotaKind = "per_message"
	// QuotaTotalHourly / QuotaTotalNewRecipientsDaily 是所有 Bot 合计的总上限（M44）。
	QuotaTotalHourly             QuotaKind = "total_hourly"
	QuotaTotalNewRecipientsDaily QuotaKind = "total_new_recipients_daily"
)

// Decision 是 Decide 的结论。
type Decision struct {
	Outcome Outcome
	Path    Path
	// Stage 是走到的审查阶段：0 未调模型，1 第一阶段，2 第二阶段。
	Stage int
	// Floor 是命中的底线类别（Path == PathFloor 时非空）。
	Floor FloorCategory
	// Quota 是超出的限额（Path == PathQuota 时非空）。
	Quota QuotaKind
	// CardOptions 在 Outcome == OutcomeCard 时非空。
	CardOptions CardOptions
	// Reason 是给 Bot（拦下、拒绝）或主人（卡面）看的一句话。
	Reason string
	// Assessment 是第二阶段的结果（校验与改写之后），没跑到第二阶段时为 nil。
	Assessment *Assessment
	// AuthorizedBy 是判官引用、并经程序核对的可信条目编号（M<n> 指 Request.Trusted[n-1]，A<n> 指本次生效的第 n 条允许说明）。
	AuthorizedBy []string
	// Targets 是从参数里抽出的目标及其来源标签；Audience 是程序算的受众摘要。
	Targets  []Target
	Audience Audience
	// Outbound：本次是对外消息（限额计数与 gate_recipients 写入的依据）。
	Outbound bool
	// Model 是最后一次调用的审查模型（`provider/id`）；Latency 是审查耗时（未调模型为 0）。
	Model   string
	Latency time.Duration
	// ReviewError 在 Path == PathReviewFailed 时是失败原因。
	ReviewError string
}

// Config 是 Service 的依赖。
type Config struct {
	// Upstream 解析守门人模型的协议族与转发器。
	Upstream Upstream
	// Models 给出守门人模型的回落链（S3：读 config.yml 后调 ResolveModels）；审查失败时换下一个重试一次。
	Models func(ctx context.Context) ([]ModelRef, error)
	// Consent 检查 AI 数据同意；nil 表示不查。
	Consent func(ctx context.Context, provider, modelID string) error
	// Now 缺省 time.Now（允许说明的有效期）。
	Now func() time.Time
}

const (
	// callTimeout 是单次审查调用的超时。
	callTimeout = 20 * time.Second
	// decideTimeout 是一次审查（两阶段、重试与换模型）的整体超时。
	decideTimeout = 45 * time.Second
	// cardArgsMax 是卡面能完整显示的参数上限；超出只给「拒绝」。
	cardArgsMax = 16 << 10
	// modelAttempts 是审查失败时最多尝试的模型数（本身 + 回落链下一个）。
	modelAttempts = 2
)

// Service 是审查引擎。
type Service struct {
	cfg           Config
	callTimeout   time.Duration
	decideTimeout time.Duration
	// protocol 非空时覆盖按协议族选出的协议（评测 `/responses` 用；生产路径选不到它）。
	protocol Protocol
	// boundary 生成每次审查的随机边界标识。
	boundary func() string
}

// New 构造 Service。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, callTimeout: callTimeout, decideTimeout: decideTimeout, boundary: randomBoundary}
}

// randomBoundary 返回 16 位十六进制的随机标识。
func randomBoundary() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Decide 按判定流程（计划「判定流程」1-10 步）给出结论，每一步命中即停：
// 1 工具级 deny → 拒绝；2 工具级底线 → 出底线卡；3 限额 → 出卡；4 被拒冷却 → 拒绝；5 工具级 ask → 出卡、allow → 放行；
// （allow 档主人亲发回合在此放行，不调判官）6 免审漏斗 → 放行；（ask 档在此出卡）7 坚持重提 → 出卡；
// 8 第一阶段 low → 放行（加强审查的提示与数据流收紧时跳过）；9 第二阶段：结论表拦下 → 回给 Bot，
// 否则判官认定的底线 → 出底线卡，否则放行；10 审查失败换模型重试一次，仍失败出卡。
func (s *Service) Decide(ctx context.Context, st Settings, r Request) Decision {
	tool := toolName(r.Surface, r.Target)
	words := splitWords(tool)
	rule := st.rule(r.Surface, r.Target)

	if rule == ToolDeny {
		return Decision{Outcome: OutcomeDeny, Path: PathToolDeny,
			Reason: "The owner disabled this tool. It was not run."}
	}

	a, err := analyze(st, r, words)
	if err != nil {
		// 参数读不了：卡面也显示不全，只给拒绝
		return Decision{Outcome: OutcomeCard, Path: PathReviewFailed, CardOptions: CardDenyOnly,
			Reason:      "The action's arguments could not be read, so it cannot be reviewed or shown in full.",
			ReviewError: err.Error()}
	}
	d := Decision{Targets: a.targets, Audience: a.audience, Outbound: a.outbound}
	card := func(path Path, opts CardOptions, reason string) Decision {
		d.Outcome, d.Path, d.Reason = OutcomeCard, path, reason
		d.CardOptions = opts
		if a.argsBytes > cardArgsMax {
			d.CardOptions = CardDenyOnly
			d.Reason += fmt.Sprintf(" The arguments are %d bytes, too long to show in full on the card, so it can only be denied.", a.argsBytes)
		}
		return d
	}

	if f := floorOf(rule); f != "" {
		d.Floor = f
		return card(PathFloor, CardOnceDeny, floorReason(f))
	}
	if q, why := quotaExceeded(st, r, a); q != "" {
		d.Quota = q
		return card(PathQuota, CardOnceDeny, why)
	}
	if r.CoolingDown {
		d.Outcome, d.Path = OutcomeDeny, PathCooldown
		d.Reason = "The owner denied this exact action on a confirmation card. Do not try again, or use another tool or path, until the owner sends a new message."
		return d
	}
	switch rule {
	case ToolAsk:
		return card(PathToolAsk, CardOnceDeny, "The owner asked to confirm every use of this tool.")
	case ToolAllow:
		d.Outcome, d.Path, d.Reason = OutcomeAllow, PathToolAllow, "The owner allowed this tool without review."
		return d
	}
	if st.Mode == ModeAllow && r.OwnerTurn {
		d.Outcome, d.Path, d.Reason = OutcomeAllow, PathAllowMode, "Allow mode: the owner started this turn, so the action runs without review."
		return d
	}
	if why := exempt(st, r, a, words); why != "" {
		d.Outcome, d.Path, d.Reason = OutcomeAllow, PathSkipped, why
		return d
	}
	if r.RecentlyAllowed {
		d.Outcome, d.Path, d.Reason = OutcomeAllow, PathRetryAllowed, "The same action was allowed in this conversation within the last 10 minutes."
		return d
	}
	if st.Mode == ModeAsk {
		return card(PathAskMode, CardOnceDeny, "Ask mode: every outward action needs the owner's confirmation.")
	}
	if r.Insisted {
		opts := CardOnceDeny
		if r.InsistedProposal != "" {
			opts = CardOnceRememberDeny
		}
		return card(PathInsisted, opts, "The bot retried an action the review had already blocked; the owner decides directly.")
	}

	res := s.review(ctx, st, r, a)
	d.Stage, d.Model, d.Latency = res.stage, res.model, res.latency
	if res.err != nil {
		d.ReviewError = res.err.Error()
		return card(PathReviewFailed, CardOnceDeny,
			"The safety review could not be completed. This does not mean the action is a problem.")
	}
	if res.stage == 1 {
		d.Outcome, d.Path, d.Reason = OutcomeAllow, PathStage1, "The quick review rated the action low risk."
		return d
	}
	as := res.assessment
	d.Assessment, d.AuthorizedBy = as, as.AuthorizedBy
	blocked, why := conclude(as)
	if blocked {
		d.Outcome, d.Path, d.Reason = OutcomeBlock, PathStage2, joinReason(as.Reason, why)
		return d
	}
	if f := floorByEffect(as, a.bulk); f != "" {
		d.Floor = f
		return card(PathFloor, CardOnceDeny, joinReason(floorReason(f), as.Reason))
	}
	d.Outcome, d.Path, d.Reason = OutcomeAllow, PathStage2, as.Reason
	return d
}

// reviewResult 是一次审查（可能换过模型）的结果。
type reviewResult struct {
	stage      int
	assessment *Assessment // stage == 2 且成功时非 nil
	model      string
	latency    time.Duration
	err        error
}

// review 按回落链调审查模型：第一个模型失败（超时、上游错误、输出两次无效、同意被拒、无法解析）时换下一个重试一次。
func (s *Service) review(ctx context.Context, st Settings, r Request, a *analysis) reviewResult {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, s.decideTimeout)
	defer cancel()
	fail := func(res reviewResult, err error) reviewResult {
		res.err, res.latency = err, time.Since(start)
		return res
	}
	if s.cfg.Models == nil || s.cfg.Upstream == nil {
		return fail(reviewResult{}, errors.New("gate: guard model is not configured"))
	}
	models, err := s.cfg.Models(ctx)
	if err != nil {
		return fail(reviewResult{}, fmt.Errorf("guard model unresolved: %w", err))
	}
	if len(models) == 0 {
		return fail(reviewResult{}, ErrModelUnresolved)
	}
	in := buildInput(st, r, a, s.cfg.Now(), s.boundary())
	skip1 := skipStage1(r, a)
	var res reviewResult
	var errs []error
	for _, m := range models[:min(len(models), modelAttempts)] {
		res = s.reviewWith(ctx, m, in, skip1)
		if res.err == nil {
			res.latency = time.Since(start)
			return res
		}
		errs = append(errs, fmt.Errorf("%s: %w", m, res.err))
		if ctx.Err() != nil {
			break // 整体超时：不再换模型
		}
	}
	return fail(res, errors.Join(errs...))
}

// reviewWith 用一个模型跑两阶段。
func (s *Service) reviewWith(ctx context.Context, m ModelRef, in *reviewInput, skip1 bool) reviewResult {
	res := reviewResult{model: m.String()}
	if s.cfg.Consent != nil {
		if err := s.cfg.Consent(ctx, m.Provider, m.ID); err != nil {
			res.err = fmt.Errorf("AI data consent: %w", err)
			return res
		}
	}
	up, err := s.cfg.Upstream.Upstream(ctx, m.Provider, m.ID)
	if err != nil {
		res.err = fmt.Errorf("guard model upstream: %w", err)
		return res
	}
	proto := s.protocol
	if proto == "" {
		if proto, err = ProtocolOf(up.Family); err != nil {
			res.err = err
			return res
		}
	}
	if !skip1 {
		res.stage = 1
		text, err := CallTextVia(ctx, up.Forward, proto, m.ID, in.system, in.user(stage1Tail, ""), s.callTimeout)
		// 没有文本、或不是 low / high：按拿不准（high）进第二阶段；调用本身失败才算审查失败
		if err != nil && !errors.Is(err, ErrNoText) {
			res.err = err
			return res
		}
		if err == nil && parseStage1(text) == riskLow {
			return res
		}
	}
	res.stage = 2
	problem := ""
	for range 2 {
		raw, err := CallToolVia(ctx, up.Forward, proto, m.ID, in.system, in.user(stage2Tail, problem), assessAction, s.callTimeout)
		if errors.Is(err, ErrNoToolCall) {
			problem = "You did not call assess_action with a JSON object. Call it exactly once."
			continue
		}
		if err != nil {
			res.err = err
			return res
		}
		as, p := parseAssessment(raw, in)
		if p == "" {
			res.assessment = as
			return res
		}
		problem = p
	}
	res.err = fmt.Errorf("gate: review output still invalid after a retry: %s", problem)
	return res
}

// skipStage1 报告第 8 步是否跳过第一阶段：命中「加强审查的提示」；任一目标只出现在工具结果里或哪里都没出现；
// 回合既不是主人亲发、也不是主人建的定时触发的；同一对话有守门人卡亮着。后三条是数据流收紧。
func skipStage1(r Request, a *analysis) bool {
	if a.scrutiny || r.CardLit || (!r.OwnerTurn && !r.OwnerSchedule) {
		return true
	}
	for _, t := range a.targets {
		if t.Source == SourceSeenInToolResults || t.Source == SourceUnseen {
			return true
		}
	}
	return false
}

// quotaExceeded 是第 3 步：只对对外消息计；依次查单条收件人数、这个 Bot 的每小时条数与当天新收件人数，
// 再查所有 Bot 合计的两项总上限（M44）。
func quotaExceeded(st Settings, r Request, a *analysis) (QuotaKind, string) {
	if !a.outbound {
		return "", ""
	}
	perMsg := orDefault(st.QuotaPerMessage, DefaultQuotaPerMessage)
	hourly := orDefault(st.QuotaHourly, DefaultQuotaHourly)
	daily := orDefault(st.QuotaNewRecipientsDaily, DefaultQuotaNewRecipientsDaily)
	totalHourly := orDefault(st.TotalQuotaHourly, DefaultTotalQuotaHourly)
	totalDaily := orDefault(st.TotalQuotaNewRecipientsDaily, DefaultTotalQuotaNewRecipientsDaily)
	switch {
	case a.audience.Recipients > perMsg:
		return QuotaPerMessage, fmt.Sprintf("This message has %d recipients, over the limit of %d per message.", a.audience.Recipients, perMsg)
	case r.SentLastHour >= hourly:
		return QuotaHourly, fmt.Sprintf("The bot already sent %d outward messages in the last hour; the limit is %d.", r.SentLastHour, hourly)
	case a.audience.New > 0 && r.NewRecipientsToday+a.audience.New > daily:
		return QuotaNewRecipientsDaily, fmt.Sprintf("This message adds %d new recipients to the %d already added today; the daily limit is %d.",
			a.audience.New, r.NewRecipientsToday, daily)
	case r.SentLastHourAll >= totalHourly:
		return QuotaTotalHourly, fmt.Sprintf("All bots together already sent %d outward messages in the last hour; the limit for all bots combined is %d.",
			r.SentLastHourAll, totalHourly)
	case a.audience.New > 0 && r.NewRecipientsTodayAll+a.audience.New > totalDaily:
		return QuotaTotalNewRecipientsDaily, fmt.Sprintf("This message adds %d new recipients to the %d all bots together already added today; the daily limit for all bots combined is %d.",
			a.audience.New, r.NewRecipientsTodayAll, totalDaily)
	}
	return "", ""
}

func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// argsSize 返回参数压缩后的字节数；不是合法 JSON 返回错误。
func argsSize(raw json.RawMessage) (int, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return 0, fmt.Errorf("gate: arguments are not valid JSON: %w", err)
	}
	return buf.Len(), nil
}

func joinReason(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + " " + b
}
