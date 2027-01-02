// Package orbs 管理 orb 生命周期（计划 E 节）：状态机与 orb_events、spawn / pause / snapshot / delete 任务、
// 30s 空闲评估（冻结 / 停机）、唤醒、connecting 超时；以及 /orb/v1/link 处理器（hello → setup / resume、
// metrics.sample、setup.log / setup.result 与 orb_setup_runs、project.scripts.*、egress 流）、
// M4 的服务镜像（services.state → orb_services）、portal.configure 与 portal 流拨号。Threads 经本包导出的 Service API 与 View 与 orb 交互。
package orbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orb 状态（与 apigen.OrbState 取值一致）。
const (
	StateRequested  = "requested"
	StateSpawning   = "spawning"
	StateConnecting = "connecting"
	StateSettingUp  = "setting_up"
	StateResuming   = "resuming"
	StateReady      = "ready"
	StateFreezing   = "freezing"
	StateFrozen     = "frozen"
	StateStopping   = "stopping"
	StateStopped    = "stopped"
	StateWaking     = "waking"
	StateDeleting   = "deleting"
	StateDeleted    = "deleted"
	StateFailed     = "failed"
)

// 暂停方式。
const (
	PauseFreeze = "freeze"
	PauseStop   = "stop"
)

// Event 种类。
const (
	// EventState 表示状态变化（From → To）。
	EventState = "state"
	// EventLinkUp 表示 orbd link 已连上并收到 hello（From == To == 当前状态）。
	EventLinkUp = "link_up"
	// EventLinkDown 表示 link 断开。
	EventLinkDown = "link_down"
	// EventSetup 表示 orb 新增了一条 setup / resume 运行记录（From == To == 当前状态）。
	EventSetup = "setup"
)

var (
	// ErrNotFound 表示 orb 不存在。
	ErrNotFound = errors.New("orbs: not found")
	// ErrInvalidState 表示当前状态不允许该操作。
	ErrInvalidState = errors.New("orbs: operation not allowed in current state")
	// ErrNoProvider 表示无法确定 provider。
	ErrNoProvider = errors.New("orbs: no provider")
	// ErrBadType 表示 orb 类型无效。
	ErrBadType = errors.New("orbs: invalid orb type")
	// ErrBoxStopped 表示这台 box 被主人或时段停下（M23 闸门），Wake 不唤醒它。
	ErrBoxStopped = errors.New("orbs: box is stopped")
	// ErrSwapping 表示 orb 正在搬迁（M37 热换，作为来源或目标）：手动暂停与删除要等搬迁结束或取消（API 409 orb_swapping）。
	ErrSwapping = errors.New("orbs: orb is being swapped")
)

// DetailMaintenance 是 → failed 事件 detail 里的布尔键：失败发生在回收（M39）的维护唤醒里，不是用户在用时的失败。
const DetailMaintenance = "maintenance"

// Event 是 orb 状态或 link 变化通知。
//
// Seq 是事件的提交序号：状态事件 = 该次状态变化写入的 orb_events.id（单调递增）；非状态事件（link_up / link_down /
// setup）= 发出时该 orb 已提交的最大 orb_events.id。事件在事务提交之后发出，不同 goroutine 发出的事件可能乱序到达，
// 消费方须丢弃 Seq 小于已应用值的状态事件。
type Event struct {
	OrbID string
	Kind  string
	From  string
	To    string
	Orb   db.Orb
	Seq   int64
	// Link：link_up / link_down 说的是哪条 link（LinkGen 的代号）。断开事件可能晚于新 link 就绪才送达。
	Link uint64
	// Screen：EventDesktop 时是镜像变化的那块屏（M45；空 = 不限于一块屏，例如一次上报涉及多块屏或绑定变化）。
	Screen string
}

// Config 是生命周期参数。
type Config struct {
	Idle     config.Idle
	Defaults config.OrbDefaults
	// OrbdDist 是控制面自带的 orbd，用来保存旧镜像建的 orb（keeper.go）；nil = 没有，这样的 orb 不回收。
	OrbdDist OrbdDist
	// PublicURL 作为 spawn 任务的 ORYN_URL（provider 会用自己的 orb_url 覆盖）。
	PublicURL string
	// TokenKey 是 orb 令牌派生密钥（LoadOrCreateTokenKey）；为空时用进程内随机密钥（仅测试）。
	TokenKey []byte
	// EvalInterval 是空闲评估周期（默认 30s）。
	EvalInterval time.Duration
	// ConnectTimeout 是 connecting 状态等待 hello 的时长（默认 120s）。
	ConnectTimeout time.Duration
	// ShutdownGrace 是 shutdown 时给 orbd 的宽限秒数（默认 20）。
	ShutdownGrace int
	// SetupTimeout 是 setup.run 的应答超时（默认 25 分钟；orbd 侧合计 20 分钟）。
	SetupTimeout time.Duration
	// PortalURLTemplate 是下发给 orbd 的 portal 地址模板（portalhost.Base.Template()，如
	// `https://t-{code}-p{port}.orb.example.com/`）；空串 = 未配置 portal_domain。
	PortalURLTemplate string
	// Snapshots 是项目快照配置（M11a）；零值 = 关闭。
	Snapshots config.Snapshots
	// Pool 是预热池配置（M11a）；MaxTotal 为 0 = 关闭。
	Pool config.Pool
	// OrbCAPEM 是 orb link TLS 监听的自签 CA 证书（PEM）；非空时随 spawn 参数 orbCaPem 下发，orbd 只信任这张 CA。
	// 空 = 未开启 orb TLS 监听（旧的明文 link）。
	OrbCAPEM string
}

// CreateParams 是新建 orb 的参数。空 Provider / Type 按 C3 规则取默认。
type CreateParams struct {
	// Provider 是 provider 的名字（请求与配置里填的）。
	Provider string
	// ProviderID 是 provider 的 id（库里的行记着的，如恢复与跨 provider 热换的目标）；非空时只用它，不看 Provider 与默认值。
	ProviderID string
	Type       string
	ProjectID  string
	// SnapshotOf 是源 orb id（仅记录，并在未给 Provider 时沿用其 provider）。
	SnapshotOf string
	// SnapshotID 是用作镜像的快照。
	SnapshotID string
	// BrowserProfileID 非空时新 orb 选用该浏览器 Profile（M8；与 orb 同一事务写入 orb_desktops，进入 ready 之前装载）。
	BrowserProfileID string
	// ProfileMode 是选用方式（apigen.BrowserProfileMode：exclusive / readonly / takeover；空 = exclusive）。
	ProfileMode string
	// Coordinator 为真时建协调 orb（M9）：provider 固定为内置的 @host、类型 host，忽略其余字段。
	Coordinator bool
	// Pool 为真时建预热池 orb（M11a）：pool_state = warming；须有项目，且与 SnapshotID、BrowserProfileID 互斥。
	Pool bool
	// Prebuild 为真时建后台预构建的构建 orb（M35）：pool_state = prebuild，不可认领；须有项目，与 Pool、SnapshotID、
	// BrowserProfileID 互斥。
	Prebuild bool
	// FromBase 只与 Prebuild 一起用：从基础镜像全新构建，不选用（也不因选用而退役）项目快照。
	FromBase bool
	// PrebuildTarget 只与 Prebuild 一起用：开建时的目标基线提交（读不到基线时为空），与 orb 同一事务登记进 project_prebuilds。
	PrebuildTarget string
	// Computer 为真时建共享的助手电脑（M19）：无项目、不进预热池、不参与项目快照；全库至多一台未删除的。Bot 的独立电脑
	// 用 CreateComputerForBot（M44）。
	Computer bool
	// GithubIdentity 是 orb 的 GitHub 身份槽位（M14：user / agent）；空串等同 user。
	GithubIdentity string
	// Automation 为真时新 orb 标为全自动（M18 D3）：SSH 网关只放行允许全自动线程使用的主机。
	Automation bool
	// Box 为真时建 box 的常驻 orb（M23）：无项目、不进预热池、不来自快照、不冻结、不随线程回收。
	Box bool
	// SandboxNetwork 非空时建 agent 沙箱的 orb（M30）：取值 SandboxNetNone / SandboxNetEgress（创建时的网络模式）；
	// 须显式指定 Provider，与项目、快照、预热池、Profile、box、电脑、协调 orb 互斥；不冻结、不随线程回收。
	SandboxNetwork string
	// SwapOp 非空时这台 orb 是该搬迁（M37 swap_ops.id）的目标：与 orb 同一事务写入 swap_ops.to_orb_id，崩溃不会留下
	// 没人跟踪的目标 orb；搬迁已结束（0 行）时不建。
	SwapOp string
	// Untrusted 为真时新 orb 不可信（M38 第 3a 节）：setup 与出站代理只给项目显式允许的主人凭据；不认领预热池、不选用
	// 也不发布项目快照，不能是池 orb 或构建 orb。SnapshotOf 的来源 orb 不可信时一律置真（快照派生沿用来源的标记）。
	Untrusted bool
	// CheckOnly 为真时建「换人查」的检查环境：只放主人改动的一份副本，连不到主人的其他东西（见 check.go）。不进预热池。
	CheckOnly bool
	// EgressOverride 非 nil 时与 orb 同一事务写入 orb_desktops.proxy_override（M36 桌面出口临时覆盖；'' = 直连，
	// bpx_… = 该代理）。M39 恢复工作区时原样还原来源 orb 的覆盖（跨计划契约 8），其余路径不置位。
	EgressOverride *string
}

// agent 沙箱 orb 的网络模式（M30，与 orbs.sandbox_network 取值一致）。
const (
	SandboxNetNone   = "none"
	SandboxNetEgress = "egress"
)

// CodeSandboxUnsupported 是沙箱的 link 发来 ctl 请求时回的错误码（M30：沙箱 link 默认拒绝一切控制面能力）。
const CodeSandboxUnsupported = "sandbox_unsupported"

// IsSandbox 报告 orb 是否是 agent 沙箱（M30）。
func IsSandbox(o db.Orb) bool { return o.SandboxNetwork != nil }

// 内置协调宿主 provider（M9 协调宿主分册 H6）。名称 `@host` 不满足 API 的 provider 名称正则，用户建不出同名行。
const (
	HostProviderName = "@host"
	HostType         = "host"
	// HostDriver 是 @host 行的 driver 列。
	HostDriver = "host"
	// FeatureCoordinator 是协调宿主（orynd coordinator-host）在 hello 里上报的特性。
	FeatureCoordinator = "coordinator"
)

type (
	// RequestFunc 处理 orbd→orynd 的 ctl 请求。
	RequestFunc func(ctx context.Context, orbID string, params json.RawMessage) (any, error)
	// NotifyFunc 处理 orbd→orynd 的 ctl 通知（在 ctl 读循环中同步调用，须尽快返回）。
	NotifyFunc func(ctx context.Context, orbID string, params json.RawMessage)
	// StreamFunc 处理 orbd 发起的流（独立 goroutine，返回时流被关闭）。
	StreamFunc func(ctx context.Context, orbID string, h link.StreamHeader, st *link.Stream)
)

// Service 是 orb 生命周期服务。
type Service struct {
	cfg     Config
	st      *store.Store
	jobs    *jobs.Queue
	setup   SetupSource
	secrets EgressSecrets
	// github 是 GitHub 集成（M14，SetGitHub 在服务对外可用之前设置；nil = 未启用）。
	github GitHub
	// memory 是记忆网关（M16，SetMemory 在服务对外可用之前设置；nil = 没有记忆通道）。
	memory *memory.Gateway
	// pushes 接收出站代理观察到的成功推送（M24，SetPushSink 在服务对外可用之前设置；nil = 不记录）。
	pushes PushSink
	// hostedGit 在本地服务 orb 所属项目的托管仓库（M24 阶段 ③，SetHostedGit 在服务对外可用之前设置；nil = 没有通道，
	// 托管路由一律 403）。
	hostedGit egress.HostedGitServer
	// webConsent 是全局助手联网的同意判定（SetWebConsent 在服务对外可用之前设置；nil = 正向代理一律拒绝公网目标）。
	webConsent aiconsent.Checker
	// antigravity 是 M50 内置模型网关（SetAntigravity 在服务对外可用之前设置；nil = 内置路由一律 404）。
	antigravity Antigravity
	// providerHandler 按托管登录 provider 选择网关，启动时设置。
	providerHandler egress.ProviderHandlerFunc
	// billing 记住每台 orb 的模型请求走的是哪种凭据，入库时由线程服务取回（ModelBilling）；builtinBilling 是内置网关的
	// 计费方式（SetBuiltinBilling 在服务对外可用之前设置；nil = 判断不了）。
	billing        billing.Tracker
	builtinBilling func(key string) billing.Mode
	// quotaObserver 接收模型响应头（SetQuotaObserver；nil = 不看）。
	quotaObserver func(provider string, header http.Header)
	// mcpTools 是 MCP 服务器的工具清单与注解缓存（M42，mcptools.go）。
	mcpTools *MCPToolCache
	// mcpGate 是 MCP 守门人（M42，SetMCPGate 在服务对外可用之前设置；nil = 助手的 tools/call 一律不执行）。
	mcpGate MCPGate
	// mcpAuth 是 M43 的 MCP OAuth 令牌（SetMCPAuth 在服务对外可用之前设置；nil = OAuth 路由一律 401）。
	mcpAuth MCPAuth
	now     func() time.Time
	// cancelReclaim 取消 orb 正在进行的闲置回收（SetReclaimCanceler；nil = 不回收）。
	cancelReclaim func(ctx context.Context, orbID string)
	// roomMu 让腾名额（makeRoom）一次只判断一个：几个 spawn 同时没有名额时只停一台。
	roomMu sync.Mutex
	// gates 是各 orb 的写入口（writegate.go）；没有在途写入、也没有关上的不占条目。
	gateMu sync.Mutex
	gates  map[string]*writeGate

	// idle / snaps 是运行时覆盖的空闲策略与快照配置（SetOps；nil = 用 cfg 里构造时的初值）。
	idle  atomic.Pointer[config.Idle]
	snaps atomic.Pointer[config.Snapshots]

	// deviceRunnerMu 串行化 EnsureDeviceRunner / DeleteDeviceRunner（同一设备的「查找 → 新建 / 换令牌」不并发）。
	deviceRunnerMu sync.Mutex

	mu      sync.Mutex
	links   map[string]*orbLink
	linkGen uint64
	// linkUps 是各 orb 最近一条发布的 link 的代（linkGen）；无 link 巡检据此发现两轮之间连上又断开过（见 unlinked.go）。
	// orb 删除时清掉。
	linkUps map[string]uint64
	// linkDown 是各 orb 上一条 link 断开的时刻（连上时清掉）；startedAt 是本进程能接受 link 的时刻（Run 开始时记），本进程里还没连上过的 orb 从它起算。
	linkDown  map[string]time.Time
	startedAt time.Time
	// linkGrace 见 defaultLinkGrace；revives 是排定的检查（见 reviveSoon）；prepRevived 是准备途中掉线、已自动重来过一次的 orb，
	// 就绪或失败时清掉。
	linkGrace   time.Duration
	revives     map[string]*time.Timer
	prepRevived map[string]bool
	// respawning 是因断线重新拉起、新机器还没连上过的 orb（见 respawn），连上时清掉。
	respawning map[string]bool
	// draining 是已退役、还在等在途出站请求结束的 link（见 retireLink；按需创建）：Kick 一并关闭它们。
	draining map[*orbLink]struct{}
	timers   map[string]*time.Timer
	// timerSeq 是各 orb 已应用到 connect 计时器的最大事件 Seq（乱序到达的旧状态不再改动计时器）。
	timerSeq  map[string]int64
	wakeAfter map[string]bool
	// advancing 是各 orb 正在推进状态的流程数（hello 处理、setup / resume、runner 配置下发与等待重试）；pausing 是正在跑的
	// 「shutdown → 入队 pause / delete」，键为「orb/操作」。周期对账据此只处理没有流程在管的 orb（见 reconcile）。
	advancing map[string]int
	// awaiting 是已跑完 setup、等着导入工作区的 orb（hold.go）。
	awaiting map[string]bool
	pausing  map[string]bool
	egress   map[string]*egressServer
	policies map[string]egress.Policy
	// policyGen 是出站策略的代际：InvalidateProjectPolicies 每次加一，读配置之前取的代际已变的策略不写入 policies
	// （见 egress.go setPolicy）。
	policyGen uint64
	// setupLogs 是各 orb 尚未写入运行记录的 setup.log 输出（见 setuprun.go）。
	setupLogs map[string]*setupLogs
	// httpTr 是经 fs 流访问 orbd 本机 API 的共享 Transport（见 orbhttp.go）。
	httpOnce sync.Once
	httpTr   *http.Transport
	// userTouched 是各 orb 经 TouchUserCoalesced 的写库状态：已成功写库的时间与在途写入（见 orbhttp.go）。
	userTouched map[string]*userTouch
	// linkedSync 是各 orb 的关联仓库同步锁（orbID → *sync.Mutex，见 linked.go SyncLinked）。
	linkedSync sync.Map

	hmu       sync.RWMutex
	reqs      map[string]RequestFunc
	notifies  map[string]NotifyFunc
	streams   map[string]StreamFunc
	subs      []func(Event)
	quiescent QuiesceFunc
	// boxGate 是 box 闸门（M23，SetBoxGate）：返回 false 时 Wake 不唤醒这台 box 的 orb；nil = 不设闸门。
	boxGate func(orbID string) bool
	// deskHooks 是 Profile 生命周期钩子（M8，见 desktop.go）。
	deskHooks DesktopHooks
	// deskProxyResolver 计算 orb 桌面 Chromium 的有效出口（M36，SetDesktopProxyResolver，见 desktopproxy.go）；nil = 直连。
	deskProxyResolver DesktopProxyResolver

	bg sync.WaitGroup // 在 mu 下确认未关闭并登记，Close 置 closed 后才等

	// 测试钩子（生产为 nil）：hookWakeDeferred 在 Wake 读到 freezing / stopping 之后、登记延迟唤醒之前调用；
	// hookLinkDown 见 HookLinkDown。
	hookLinkDown atomic.Pointer[func(orbID string)]
	// hookLinkPublished 在新 link 发布到 links 之后、开始处理其 ctl 消息之前调用；hookHelloStart 在 onHello
	// 开头（portal.configure 之前）调用；hookAwaitPrepared 在 runPhase 发现 link 尚未准备完成、开始等待时调用；
	// hookTouchWrite 在 TouchUserCoalesced 登记在途写入之后、写库之前调用；hookTouchWait 在调用方开始等
	// 在途写入时调用。
	hookWakeDeferred  func()
	hookLinkPublished func(orbID string)
	hookHelloStart    func(orbID string)
	hookAwaitPrepared func(orbID string)
	hookTouchWrite    func(ctx context.Context, orbID string)
	hookTouchWait     func(orbID string)
	// hookSnapshotBuilding（仅测试）在项目快照登记为 building 之后、入队 snapshot 任务之前调用。
	hookSnapshotBuilding func(orbID, snapID string)
	// hookRotateToken（仅测试）在快照后轮换令牌的事务里最先调用，返回错误即让该事务失败。
	hookRotateToken func(orbID string) error
	// hookRotateBegin（仅测试）在 rotateToken 开头、轮换事务之前调用。
	hookRotateBegin func(orbID string)
	// hookAfterFunc（仅测试）替换 runner 离线定时器的 time.AfterFunc（见 runner.go afterFunc）。
	hookAfterFunc func(d time.Duration, fn func()) func() bool
	// hookPolicyRebuilt（仅测试）在 policyFor 重建出策略之后、写缓存之前调用。
	hookPolicyRebuilt func(orbID string)
	// runnerOffline 是各 runner orb 的离线定时器（受 mu 保护，见 runner.go）。
	runnerOffline map[string]*runnerTimer
	// runnerWithheld 是最近一次写进事件备注的「被扣下的文件」摘要，键为「runner orb/线程」（全局层线程为空；M21，受 mu
	// 保护，见 NoteRunnerWithheld）。
	runnerWithheld map[string]string
	// closed 在 Close 之后为真（受 mu 保护）。
	closed bool

	// poolKick 是容量 1 的对账触发通道（PoolKick）；poolBackoff 是各项目池 orb setup 失败后的退避截止时间（受 mu 保护）。
	poolKick    chan struct{}
	poolBackoff map[string]time.Time

	// baseline 读项目基线（M35，SetBaseline 在服务对外可用之前设置；nil = 不按基线预构建）。
	baseline Baseline
	// prebuildKick 是容量 1 的预构建对账触发通道（PrebuildKick）；prebuildSynced 是各项目最近一次因预构建踢镜像同步
	// 的时间（只在 Run 的循环里读写）。
	prebuildKick   chan struct{}
	prebuildSynced map[string]time.Time
	// unlinkedSince 是各 ready orb 首次被观察到没有 link 的时刻与当时的 link 代（只在 Run 的循环里读写，见 unlinked.go）。
	unlinkedSince map[string]unlinked
	// missingSeen 是上一轮看到的「查不到机器」的原因（watchMissing）。
	missingSeen map[string]string

	// omp 是 omp 配置立即下发（M13，见 apply.go；受 mu 保护，nil = 未开启）。
	omp *ompApplier
	// 订阅方可能比下发器先初始化，受 mu 保护，只追加。
	ompSubs []func(ApplyReport)
}

// QuiesceFunc 是冻结 / 停机闸门（Threads 提供）：持有该 orb 全部线程的锁，确认全部 settled、无待发命令、
// 无待答 UI、无计划提案后调用 commit 并返回其结果；不满足时不调用 commit、返回 false。
// commit 只在一个数据库事务里做状态的比较并交换（及其任务入队），不回调 Threads、不长时间阻塞；
// 这次状态变化的事件在 QuiesceFunc 返回之后才发出。
type QuiesceFunc func(orbID string, commit func() bool) bool

// New 创建服务，并把任务回调注册到 q。setup / secrets 可为 nil。
func New(cfg Config, st *store.Store, q *jobs.Queue, setup SetupSource, secrets EgressSecrets) *Service {
	if cfg.EvalInterval <= 0 {
		cfg.EvalInterval = 30 * time.Second
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 120 * time.Second
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = 20
	}
	if cfg.SetupTimeout <= 0 {
		cfg.SetupTimeout = 25 * time.Minute
	}
	if len(cfg.TokenKey) == 0 {
		slog.Warn("orbs: 未配置 TokenKey，使用进程内随机密钥（重启后无法为已有 orb 重算令牌）")
		cfg.TokenKey = []byte(ids.Token("key"))
	}
	s := &Service{
		gates: map[string]*writeGate{},
		cfg:   cfg, st: st, jobs: q, setup: setup, secrets: secrets, now: time.Now, mcpTools: NewMCPToolCache(),
		links: map[string]*orbLink{}, linkUps: map[string]uint64{}, timers: map[string]*time.Timer{}, timerSeq: map[string]int64{},
		wakeAfter: map[string]bool{}, advancing: map[string]int{}, awaiting: map[string]bool{}, pausing: map[string]bool{}, egress: map[string]*egressServer{}, policies: map[string]egress.Policy{},
		setupLogs: map[string]*setupLogs{},
		reqs:      map[string]RequestFunc{}, notifies: map[string]NotifyFunc{}, streams: map[string]StreamFunc{},
		userTouched: map[string]*userTouch{},
		poolKick:    make(chan struct{}, 1), poolBackoff: map[string]time.Time{},
		prebuildKick: make(chan struct{}, 1), prebuildSynced: map[string]time.Time{}, unlinkedSince: map[string]unlinked{},
		linkDown: map[string]time.Time{}, startedAt: time.Now(), linkGrace: defaultLinkGrace, revives: map[string]*time.Timer{}, prepRevived: map[string]bool{}, respawning: map[string]bool{},
		runnerOffline: map[string]*runnerTimer{}, runnerWithheld: map[string]string{},
	}
	s.reqs[string(apigen.MethodProjectScriptsGet)] = s.onProjectScriptsGet
	s.reqs[string(apigen.MethodProjectScriptsSet)] = s.onProjectScriptsSet
	// M15：orb 内 GitHub 工具与 github_prepare 的通过上报（runner 的 link 不放行，见 runnerRequests）
	s.reqs[string(apigen.MethodGithubCall)] = s.onGithubCall
	s.reqs[string(apigen.MethodGithubPrepareReport)] = s.onGithubPrepareReport
	q.SetHooks(jobs.Hooks{OnClaimed: s.onJobClaimed, OnFinished: s.onJobFinished, OnPutOff: s.onJobPutOff, MakeRoom: s.makeRoom})
	return s
}

// Jobs 返回任务队列（REST 层转发 /provider/v1/* 用）。
func (s *Service) Jobs() *jobs.Queue { return s.jobs }

// MCPTools 返回 MCP 服务器的工具清单与注解缓存（M42：出站代理的守门人挂钩与设置页的工具列表共用）。
func (s *Service) MCPTools() *MCPToolCache { return s.mcpTools }

// Config 返回生效的配置。
func (s *Service) Config() Config { return s.cfg }

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

// Subscribe 注册事件回调（同步调用，不得阻塞）。
func (s *Service) Subscribe(fn func(Event)) {
	s.hmu.Lock()
	s.subs = append(s.subs, fn)
	s.hmu.Unlock()
}

// SetQuiescence 设置冻结 / 停机闸门（见 QuiesceFunc）。未设置时视为始终静止。
func (s *Service) SetQuiescence(fn QuiesceFunc) {
	s.hmu.Lock()
	s.quiescent = fn
	s.hmu.Unlock()
}

// SetGitHub 设置 GitHub 集成（M14）；须在服务对外可用之前调用。
func (s *Service) SetGitHub(g GitHub) { s.github = g }

// tryQuiesce 经闸门执行 commit；未设置闸门时直接执行。
func (s *Service) tryQuiesce(orbID string, commit func() bool) bool {
	s.hmu.RLock()
	fn := s.quiescent
	s.hmu.RUnlock()
	if fn == nil {
		return commit()
	}
	return fn(orbID, commit)
}

func (s *Service) emit(ev Event) {
	s.hmu.RLock()
	subs := append([]func(Event){}, s.subs...)
	s.hmu.RUnlock()
	for _, fn := range subs {
		fn(ev)
	}
}

// emitInfo 发出非状态事件（link_up / link_down / setup），Seq 取该 orb 当前已提交的最大事件序号。
func (s *Service) emitInfo(ctx context.Context, kind string, orb db.Orb) {
	s.emitLink(ctx, kind, orb, 0)
}

// HookLinkDown 仅供测试：fn 在 link 已从 links 撤下、发出 EventLinkDown 之前调用，可以在里面等新连接先接上；nil = 不用。
func (s *Service) HookLinkDown(fn func(orbID string)) {
	if fn == nil {
		s.hookLinkDown.Store(nil)
		return
	}
	s.hookLinkDown.Store(&fn)
}

func (s *Service) emitLink(ctx context.Context, kind string, orb db.Orb, link uint64) {
	seq, err := s.st.Q.MaxOrbEventID(ctx, orb.ID)
	if err != nil {
		slog.Warn("读取 orb 事件序号失败", "orb", orb.ID, "err", err)
	}
	s.emit(Event{OrbID: orb.ID, Kind: kind, From: orb.State, To: orb.State, Orb: orb, Seq: seq, Link: link})
}

// Get 返回 orb。
func (s *Service) Get(ctx context.Context, orbID string) (db.Orb, error) {
	orb, err := s.st.Q.GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return orb, ErrNotFound
	}
	return orb, err
}

// txn 是一次状态变化事务内的上下文：then 回调用它在同一事务里入队任务 / 轮换令牌。
type txn struct {
	ctx context.Context
	q   *db.Queries
	now int64
	// orb 是状态变化之后（事务内）的行。
	orb db.Orb
	// signal 表示入队了任务（提交后唤醒 provider 长轮询）；kick 表示令牌已轮换（提交后关闭旧 link）。
	signal, kick bool
	// job 是最近一次 enqueueIn 入队的任务 id。
	job string
}

// change 是已提交、待发布的状态变化。
type change struct {
	orb      db.Orb
	from, to string
	seq      int64
	detail   string
	signal   bool
	kick     bool
}

// transitionOpts 是 transitionTx 的可选项。
type transitionOpts struct {
	// guard 在事务内对变化前的行求值；返回 false 时不做变化。
	guard func(db.Orb) bool
	// check 在事务内、状态变化之前求值，可读其它表（如引用 orb 的线程）；返回 false 时不做变化。
	check func(q *db.Queries) (bool, error)
	// then 在状态变化成功后于同一事务内执行（入队任务等）；返回错误则整个事务回滚。
	then func(t *txn) error
	// spawnJob 为真时把 then 入队的任务 id 记进这次 orb_events 的 detail.spawnJob：之后结束的任务据此认出
	// 自己是不是这次变化入队的（stopSpawn），不靠时间先后。
	spawnJob bool
	// lost 非空表示进入 failed 是因为机器已经不在（`<原因>: <说明>`）：同一事务记进 orbs.lost_at / lost_reason。
	lost string
}

// transitionTx 在一个事务里以比较并交换的方式把 orb 从 from 移到 to、写 orb_events，并执行 opts.then；
// 只提交不发布：调用方在合适的时机（例如闸门释放线程锁之后）调用 publish。
func (s *Service) transitionTx(ctx context.Context, orbID, from, to string, detail map[string]any, opts transitionOpts) (*change, error) {
	if detail == nil {
		detail = map[string]any{}
	}
	now := s.nowMs()
	var ch *change
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if opts.guard != nil {
			cur, err := q.GetOrb(ctx, orbID)
			if err != nil {
				return err
			}
			if cur.State != from || !opts.guard(cur) {
				return nil
			}
		}
		if opts.check != nil {
			ok, err := opts.check(q)
			if err != nil || !ok {
				return err
			}
		}
		n, err := q.TransitionOrbState(ctx, db.TransitionOrbStateParams{ToState: to, StateChangedAt: now, ID: orbID, FromState: from})
		if err != nil || n == 0 {
			return err
		}
		if to == StateDeleted {
			if err := q.MarkOrbDeleted(ctx, db.MarkOrbDeletedParams{DeletedAt: now, ID: orbID}); err != nil {
				return err
			}
		}
		if opts.lost != "" {
			if err := q.MarkOrbLost(ctx, db.MarkOrbLostParams{LostAt: &now, LostReason: &opts.lost, ID: orbID}); err != nil {
				return err
			}
		} else if to == StateFailed {
			// 为保存工作区而唤醒的期间失败（闲置回收、跨 provider 更换的来源）：记进失败事件，线程服务据此不把线程标成出错。
			// 发起保存的一方自己记失败、让 orb 留在原处；之后用户唤醒再失败时保存已结束，照常报错。
			held, err := q.OrbWorkspaceHold(ctx, orbID)
			if err != nil {
				return err
			}
			if held == holdSource {
				detail[DetailMaintenance] = true
			}
		}
		t := &txn{ctx: ctx, q: q, now: now}
		if opts.then != nil {
			if t.orb, err = q.GetOrb(ctx, orbID); err != nil {
				return err
			}
			if err := opts.then(t); err != nil {
				return err
			}
		}
		if opts.spawnJob && t.job != "" {
			detail["spawnJob"] = t.job
		}
		raw, _ := json.Marshal(detail)
		seq, err := q.InsertOrbEventSeq(ctx, db.InsertOrbEventSeqParams{OrbID: orbID, Ts: now, FromState: from, ToState: to, Detail: string(raw)})
		if err != nil {
			return err
		}
		orb, err := q.GetOrb(ctx, orbID)
		if err != nil {
			return err
		}
		ch = &change{orb: orb, from: from, to: to, seq: seq, detail: string(raw), signal: t.signal, kick: t.kick}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ch, nil
}

// publish 发布已提交的状态变化：唤醒 provider、关闭持旧令牌的 link、更新 connect 计时器、发出事件。nil 时无操作。
func (s *Service) publish(ch *change) {
	if ch == nil {
		return
	}
	slog.Info("orb 状态变化", "orb", ch.orb.ID, "from", ch.from, "to", ch.to, "seq", ch.seq, "detail", ch.detail)
	// 先关闭持旧令牌的 link，再唤醒 provider：spawn 送达新令牌时旧连接已不在。
	if ch.kick {
		s.Kick(ch.orb.ID, "orb token rotated")
	}
	if ch.signal {
		s.jobs.Signal(ch.orb.ProviderID)
	}
	if !IsRunner(ch.orb) {
		// runner 的 connecting 不计 hello 超时：它没有 provider 去重试，断开由离线定时器处理
		s.armConnectTimer(ch.orb.ID, ch.to, ch.seq)
	}
	s.emit(Event{OrbID: ch.orb.ID, Kind: EventState, From: ch.from, To: ch.to, Orb: ch.orb, Seq: ch.seq})
}

// transition 以比较并交换的方式把 orb 从 from 移到 to，写 orb_events 并发布。返回是否发生了变化。
func (s *Service) transition(ctx context.Context, orbID, from, to string, detail map[string]any) (db.Orb, bool, error) {
	return s.transitionThen(ctx, orbID, from, to, detail, nil)
}

// transitionThen 同 transition，then 在同一事务内执行（入队状态变化所需的任务）。
func (s *Service) transitionThen(ctx context.Context, orbID, from, to string, detail map[string]any, then func(t *txn) error) (db.Orb, bool, error) {
	ch, err := s.transitionTx(ctx, orbID, from, to, detail, transitionOpts{then: then})
	if err != nil || ch == nil {
		return db.Orb{}, false, err
	}
	s.publish(ch)
	return ch.orb, true, nil
}

// settle 是没有调用方可报错时的 transition（任务完成回调、准备流程的收尾）：写库失败记日志并返回错误，orb 停在原状态，
// 由周期对账按任务结果或 link 重新推进。
func (s *Service) settle(ctx context.Context, orbID, from, to string, detail map[string]any) (bool, error) {
	_, moved, err := s.transition(ctx, orbID, from, to, detail)
	if err != nil {
		slog.Warn("orb 状态更新失败，由周期对账重来", "orb", orbID, "from", from, "to", to, "err", err)
	}
	return moved, err
}

// goAdvance 在后台跑一条推进 orbID 的流程，启动之前先登记进 advancing。
func (s *Service) goAdvance(orbID string, fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.advancing[orbID]++
	s.bg.Go(func() {
		defer s.endAdvance(orbID)
		fn()
	})
}

func (s *Service) endAdvance(orbID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.advancing[orbID]--; s.advancing[orbID] <= 0 {
		delete(s.advancing, orbID)
	}
}

// enqueueIn 在事务内为 t.orb 入队任务。
func (s *Service) enqueueIn(t *txn, op string, params any) error {
	j, err := s.jobs.EnqueueTx(t.ctx, t.q, t.now, t.orb.ProviderID, t.orb.ID, op, params)
	if err != nil {
		return err
	}
	t.signal, t.job = true, j.ID
	return nil
}

// rotateIn 在事务内轮换 orb 令牌（token_gen+1，比较并交换），返回新令牌；旧令牌随即不能再建立 link。
func (s *Service) rotateIn(t *txn) (string, error) {
	gen := t.orb.TokenGen + 1
	token := orbToken(s.cfg.TokenKey, t.orb.ID, gen)
	n, err := t.q.RotateOrbToken(t.ctx, db.RotateOrbTokenParams{TokenHash: ids.Hash(token), ID: t.orb.ID, TokenGen: t.orb.TokenGen})
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", fmt.Errorf("orbs: orb %s 的令牌代数已变化", t.orb.ID)
	}
	t.orb.TokenGen = gen
	return token, nil
}

// spawnIn 在事务内轮换 orb 令牌（token_gen+1）并入队携带新令牌的 spawn 任务。
func (s *Service) spawnIn(t *txn) error {
	token, err := s.rotateIn(t)
	if err != nil {
		return err
	}
	t.kick = true
	p := apigen.JobSpawnParams{
		Image: "", Type: t.orb.Type,
		Env: apigen.JobSpawnEnv{OrynURL: s.cfg.PublicURL, OrynOrbID: t.orb.ID, OrynOrbToken: token},
	}
	if s.cfg.OrbCAPEM != "" {
		p.OrbCaPem = new(s.cfg.OrbCAPEM)
	}
	if t.orb.SnapshotOf != nil && *t.orb.SnapshotOf != "" {
		p.SnapshotID = t.orb.SnapshotOf
		// 项目快照可以缺失（provider 上被清理）：退回基础镜像、照常 setup；fork 快照是用户数据，必须存在。
		if s.isProjectSnapshot(t.ctx, t.q, *t.orb.SnapshotOf) {
			p.SnapshotOptional = new(true)
		}
	}
	if t.orb.SandboxNetwork != nil {
		p.Sandbox = &apigen.JobSpawnSandbox{Network: apigen.SandboxNetwork(*t.orb.SandboxNetwork)}
	}
	return s.enqueueIn(t, jobs.OpSpawn, p)
}

// tokenDeliverable 报告该状态下能否经 spawn 送达轮换后的令牌：机器在跑（或正被拉起）。这些状态下该 orb 排在前面的
// 任务只可能是 spawn / snapshot（pause 只在 freezing / stopping 入队），送达用的 spawn 不会把已冻结、停机的机器
// 又拉起来；provider 对已在运行的机器只写令牌文件并 SIGHUP orbd，orbd 随即用新令牌重拨。
func tokenDeliverable(state string) bool {
	switch state {
	case StateRequested, StateSpawning, StateWaking, StateConnecting, StateSettingUp, StateResuming, StateReady:
		return true
	}
	return false
}

// rotateToken 在 orb 被拍快照之后轮换它的令牌（S1 纵深防御）：快照（项目快照或 fork 快照）里残留的令牌随即作废，
// 从快照派生的机器即使从磁盘里恢复出旧令牌，也连不上源 orb 的 link。
//
// 机器在跑时复用 spawnIn（与认领 ready 池 orb 同一条路径，状态不变）：同一事务入队携带新令牌的 spawn，提交后让
// 令牌代数旧于新代数的当前 link 退役（orbLink.tokenGen；包括轮换进行中用旧令牌刚建立、已通过复核的 link；不误关 orbd
// 用新令牌重拨的 link。提交之后才发布的旧令牌 link 复核时令牌已失效，自行关闭），再唤醒 provider。退役（retireLink）
// 立即关掉 ctl、不再接受新流，只让轮换前已在途的出站请求跑完再关会话：fork 一个正在跑的线程时，源 orb 的模型请求
// 不因换令牌而中断，旧代 link 也不能再做任何新的事。冻结、停机等状态只轮换：
// 下次唤醒的 spawn 会再轮换并送达。freezing 期间轮换、冻结又失败回到 ready 的 orb，现有 link 不受影响，但 link 断开后
// 要等下一次 spawn（如手动停机再唤醒）才能重连。协调 orb（link 不经令牌鉴权）与 runner（令牌归用户保管）不轮换。
//
// 返回错误表示令牌没能轮换（快照里那一代令牌仍有效）：调用方必须放弃并回收该快照，不得发布或交付。
func (s *Service) rotateToken(ctx context.Context, orbID string) error {
	if s.hookRotateBegin != nil {
		s.hookRotateBegin(orbID)
	}
	var orb db.Orb
	rotated, delivered := false, false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if s.hookRotateToken != nil {
			if err := s.hookRotateToken(orbID); err != nil {
				return err
			}
		}
		cur, err := q.GetOrb(ctx, orbID)
		if err != nil {
			return err
		}
		if cur.Coordinator || IsRunner(cur) || cur.State == StateDeleting || cur.State == StateDeleted {
			return nil
		}
		t := &txn{ctx: ctx, q: q, now: s.nowMs(), orb: cur}
		if tokenDeliverable(cur.State) {
			err = s.spawnIn(t)
		} else {
			_, err = s.rotateIn(t)
		}
		if err != nil {
			return err
		}
		orb, rotated, delivered = t.orb, true, t.signal
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %v", errTokenRotate, err)
	}
	if !rotated {
		return nil
	}
	slog.Info("快照后已轮换 orb 令牌", "orb", orbID, "state", orb.State, "gen", orb.TokenGen, "delivered", delivered)
	if delivered {
		s.mu.Lock()
		cur := s.links[orbID]
		s.mu.Unlock()
		if cur != nil && cur.tokenGen < orb.TokenGen {
			s.retireLink(cur, "orb token rotated")
		}
		s.jobs.Signal(orb.ProviderID)
	}
	return nil
}

// errTokenRotate 表示快照已拍成、但随后轮换源 orb 令牌失败：快照里的令牌仍可用，快照必须作废。
var errTokenRotate = errors.New("orbs: 快照后轮换 orb 令牌失败")

// needsJob 报告 orb 是否仍处于 state、且进入该状态之后还没有入队过 op（pause 按 mode 区分）。
func needsJob(ctx context.Context, q *db.Queries, orbID, state, op string, mode *string) (db.Orb, bool, error) {
	orb, err := q.GetOrb(ctx, orbID)
	if err != nil || orb.State != state {
		return orb, false, err
	}
	_, err = q.LatestOrbJob(ctx, db.LatestOrbJobParams{OrbID: &orbID, Op: op, Since: orb.StateChangedAt, Mode: mode})
	if errors.Is(err, sql.ErrNoRows) {
		return orb, true, nil
	}
	return orb, false, err
}

// enqueueIfState 在 orb 仍处于 state、且本状态期间没有入队过 op 时（同一事务内判断）入队任务；返回是否入队。
func (s *Service) enqueueIfState(ctx context.Context, orbID, state, op string, mode *string, params any) (bool, error) {
	var orb db.Orb
	queued := false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var need bool
		var err error
		if orb, need, err = needsJob(ctx, q, orbID, state, op, mode); err != nil || !need {
			return err
		}
		if _, err := s.jobs.EnqueueTx(ctx, q, s.nowMs(), orb.ProviderID, orbID, op, params); err != nil {
			return err
		}
		queued = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if queued {
		s.jobs.Signal(orb.ProviderID)
	}
	return queued, nil
}

// armConnectTimer 在进入 connecting 时启动 hello 超时；离开时取消。seq 小于已应用值的（乱序到达的旧）状态被忽略。
func (s *Service) armConnectTimer(orbID, state string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq < s.timerSeq[orbID] {
		return
	}
	s.timerSeq[orbID] = seq
	if t := s.timers[orbID]; t != nil {
		t.Stop()
		delete(s.timers, orbID)
	}
	switch state {
	case StateReady, StateFailed:
		delete(s.prepRevived, orbID)
	case StateDeleted:
		delete(s.timerSeq, orbID)
		delete(s.linkUps, orbID)
		delete(s.linkDown, orbID)
		delete(s.prepRevived, orbID)
		delete(s.respawning, orbID)
	}
	if state != StateConnecting {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(s.cfg.ConnectTimeout, func() {
		ctx := context.Background()
		var moved bool
		var err error
		if l, _ := s.managed(orbID); l != nil {
			// 已经连上、停在 connecting 的是正在保存工作区的 orb（hold.go）：不算没连上
			var h string
			if h, err = s.hold(ctx, orbID); h == holdSource {
				return
			}
		}
		if err == nil {
			moved, err = s.settle(ctx, orbID, StateConnecting, StateFailed, map[string]any{"reason": "no hello within connect timeout"})
		}
		if err != nil {
			// 摘掉已到期的计时器：周期对账看到 connecting 却没有计时器，会重新计时
			s.mu.Lock()
			if s.timers[orbID] == t {
				delete(s.timers, orbID)
			}
			s.mu.Unlock()
		} else if moved {
			slog.Warn("orb 在超时时间内没有连上", "orb", orbID, "timeout", s.cfg.ConnectTimeout)
		}
	})
	s.timers[orbID] = t
}

// Defaults 返回配置的 orb_defaults（客户端据此预先显示新 orb 的落点，解析顺序见 resolveTarget）。
func (s *Service) Defaults() config.OrbDefaults { return s.cfg.Defaults }

// resolveProvider 按「显式 → 源 orb → 项目默认 → orb_defaults → 唯一 provider」确定 provider。
// 源 orb 先于默认值：快照只在源 provider 上，副本只能在那里起。
// 内置的 @host 只给协调 orb 用：显式指定它一律拒绝，「唯一 provider」回退也不计入它。
func (s *Service) resolveProvider(ctx context.Context, cp CreateParams, prj *db.Project, src *db.Orb) (db.Provider, error) {
	if cp.ProviderID != "" {
		p, err := s.st.Q.GetProvider(ctx, cp.ProviderID)
		return creatableProvider(p, err, cp.ProviderID)
	}
	name := cp.Provider
	if name == "" && src != nil {
		p, err := s.st.Q.GetProvider(ctx, src.ProviderID)
		if err == nil && p.Driver == HostDriver {
			return db.Provider{}, fmt.Errorf("%w: provider %q is reserved", ErrNoProvider, HostProviderName)
		}
		if err == nil && p.Driver == DriverRunner {
			return db.Provider{}, fmt.Errorf("%w: %w", ErrNoProvider, ErrRunnerUnsupported)
		}
		return p, err
	}
	if name == "" && prj != nil && prj.DefaultProvider != nil {
		name = *prj.DefaultProvider
	}
	if name == "" {
		name = s.cfg.Defaults.Provider
	}
	if name == HostProviderName {
		return db.Provider{}, fmt.Errorf("%w: provider %q is reserved", ErrNoProvider, HostProviderName)
	}
	if name != "" {
		p, err := s.st.Q.GetProviderByName(ctx, name)
		return creatableProvider(p, err, name)
	}
	all, err := s.st.Q.ListProviders(ctx)
	if err != nil {
		return db.Provider{}, err
	}
	var live []db.Provider
	for _, p := range all {
		if p.DisabledAt == nil && p.Driver != HostDriver && p.Driver != DriverRunner {
			live = append(live, p)
		}
	}
	if len(live) == 1 {
		return live[0], nil
	}
	return db.Provider{}, fmt.Errorf("%w: 未指定 provider 且无法确定默认值（共 %d 个可用）", ErrNoProvider, len(live))
}

// creatableProvider 核对按 ref（名字或 id）指定、读到 p / err 的 provider 能否新建 orb。
func creatableProvider(p db.Provider, err error, ref string) (db.Provider, error) {
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (p.Driver == DriverRunner || p.Driver == HostDriver)) {
		// runner 与 @host 的 provider 行不经 provider 进程、不能新建 orb：对外与不存在相同
		return db.Provider{}, fmt.Errorf("%w: provider %q 不存在", ErrNoProvider, ref)
	}
	if err == nil && p.DisabledAt != nil {
		return p, fmt.Errorf("%w: provider %q 已停用", ErrNoProvider, p.Name)
	}
	return p, err
}

// target 是新 orb 的落点：项目、provider、类型与规格（Create 与 ClaimPool 共用）。
type target struct {
	prj  *db.Project
	prov db.Provider
	typ  string
	spec *apigen.OrbType
}

// resolveTarget 按「项目 → provider → 类型 → 规格」解析新 orb 的落点。
func (s *Service) resolveTarget(ctx context.Context, p CreateParams) (target, error) {
	var t target
	if p.ProjectID != "" {
		v, err := s.st.Q.GetProject(ctx, p.ProjectID)
		if err != nil {
			return t, fmt.Errorf("读取项目 %s: %w", p.ProjectID, err)
		}
		t.prj = &v
	}
	var src *db.Orb
	if p.SnapshotOf != "" {
		if v, err := s.st.Q.GetOrb(ctx, p.SnapshotOf); err == nil {
			src = &v
		}
	}
	prov, err := s.resolveProvider(ctx, p, t.prj, src)
	if err != nil {
		return t, err
	}
	t.prov = prov
	typ := p.Type
	if typ == "" && src != nil && p.Provider == "" {
		typ = src.Type
	}
	if typ == "" && t.prj != nil && t.prj.DefaultOrbType != nil {
		typ = *t.prj.DefaultOrbType
	}
	if typ == "" {
		typ = s.cfg.Defaults.Type
	}
	if typ == "" {
		typ = prov.DefaultType
	}
	if typ == "" {
		return t, fmt.Errorf("%w: 无法确定 orb 类型（provider %q 尚未上线？）", ErrBadType, prov.Name)
	}
	t.typ = typ
	types := ProviderTypes(prov)
	for i := range types {
		if types[i].Name == typ {
			t.spec = &types[i]
		}
	}
	if t.spec == nil && len(types) > 0 {
		return t, fmt.Errorf("%w: provider %q 没有类型 %q", ErrBadType, prov.Name, typ)
	}
	return t, nil
}

// ProviderTypes 解析 provider 上报的类型表（threads 受理热换时据此校验目标类型：驱动对未知类型会静默回落到默认类型）。
func ProviderTypes(prov db.Provider) []apigen.OrbType {
	var types []apigen.OrbType
	_ = json.Unmarshal([]byte(prov.OrbTypes), &types)
	return types
}

// Create 新建 orb（requested）并入队 spawn 任务。有项目时按 M11a 2.2 选用该项目的就绪快照。
func (s *Service) Create(ctx context.Context, p CreateParams) (db.Orb, error) {
	return s.create(ctx, p, "")
}

// CreateComputerForBot 建 botID 的独立电脑（M44，orbs.computer_bot_id）：p 同 Create 的电脑参数（Computer 视为真），
// 每个 Bot 至多一台未删除的。botID 为空时等同建共享的助手电脑。
func (s *Service) CreateComputerForBot(ctx context.Context, botID string, p CreateParams) (db.Orb, error) {
	p.Computer = true
	return s.create(ctx, p, botID)
}

// create 是 Create 的实现；computerBot 非空时（只与 p.Computer 一起）建该 Bot 的独立电脑。
func (s *Service) create(ctx context.Context, p CreateParams, computerBot string) (_ db.Orb, err error) {
	if p.SandboxNetwork != "" && (p.SandboxNetwork != SandboxNetNone && p.SandboxNetwork != SandboxNetEgress ||
		p.Coordinator || p.Pool || p.Box || p.Computer || p.ProjectID != "" || p.SnapshotID != "" || p.SnapshotOf != "" ||
		p.BrowserProfileID != "" || p.Provider == "") {
		return db.Orb{}, fmt.Errorf("%w: 沙箱 orb 须指定 provider 与网络模式，不属于项目，不能来自快照、预热池或 Profile", ErrInvalidState)
	}
	if p.Coordinator {
		prov, err := s.st.Q.GetProviderByName(ctx, HostProviderName)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && prov.DisabledAt != nil) {
			return db.Orb{}, fmt.Errorf("%w: 内置 provider %q 尚未注册", ErrNoProvider, HostProviderName)
		}
		if err != nil {
			return db.Orb{}, err
		}
		return s.insertOrb(ctx, CreateParams{Coordinator: true}, target{prov: prov, typ: HostType}, snapPick{}, "")
	}
	if p.Pool && (p.ProjectID == "" || p.SnapshotID != "" || p.BrowserProfileID != "") {
		return db.Orb{}, fmt.Errorf("%w: 预热池 orb 须属于项目，且不能指定快照或浏览器 Profile", ErrInvalidState)
	}
	if p.Prebuild && (p.ProjectID == "" || p.Pool || p.SnapshotID != "" || p.SnapshotOf != "" || p.BrowserProfileID != "") {
		return db.Orb{}, fmt.Errorf("%w: 预构建 orb 须属于项目，且不能进预热池、指定快照或浏览器 Profile", ErrInvalidState)
	}
	if (p.FromBase || p.PrebuildTarget != "") && !p.Prebuild {
		return db.Orb{}, fmt.Errorf("%w: FromBase / PrebuildTarget 只用于预构建 orb", ErrInvalidState)
	}
	if p.Computer && (p.Pool || p.ProjectID != "" || p.SnapshotID != "" || p.SnapshotOf != "") {
		return db.Orb{}, fmt.Errorf("%w: 助手的电脑不属于项目，不能来自快照或预热池", ErrInvalidState)
	}
	if p.Box && (p.Pool || p.ProjectID != "" || p.SnapshotID != "" || p.SnapshotOf != "") {
		return db.Orb{}, fmt.Errorf("%w: box 的 orb 不属于项目，不能来自快照或预热池", ErrInvalidState)
	}
	if p.SnapshotOf != "" {
		src, err := s.st.Q.GetOrb(ctx, p.SnapshotOf)
		switch {
		case err == nil && IsRunner(src):
			// runner 的目录是用户机器上的，没有可拍的环境
			return db.Orb{}, ErrRunnerUnsupported
		case err == nil:
			// M38：快照派生（fork copy、M37 热换、M39 恢复）沿用来源的不可信标记——来源磁盘可能带着不可信 setup 的产物
			p.Untrusted = p.Untrusted || src.Untrusted
		case !errors.Is(err, sql.ErrNoRows):
			// 读不到来源就判断不了信任级：失败关闭，不按可信建出来
			return db.Orb{}, fmt.Errorf("读取来源 orb: %w", err)
		}
	}
	if p.Untrusted && (p.Pool || p.Prebuild) {
		return db.Orb{}, fmt.Errorf("%w: 不可信 orb 不能进预热池或做预构建", ErrInvalidState)
	}
	if p.SnapshotID != "" && p.SnapshotOf != "" {
		// 快照是专为这次创建拍的：创建失败时没有 orb 会用它，交给源 orb 的 provider 回收。
		defer func() {
			if err != nil {
				bg := context.WithoutCancel(ctx)
				if src, gerr := s.st.Q.GetOrb(bg, p.SnapshotOf); gerr == nil {
					s.releaseSnapshot(bg, src.ProviderID, src.ID, p.SnapshotID)
				}
			}
		}()
	}
	t, err := s.resolveTarget(ctx, p)
	if err != nil {
		return db.Orb{}, err
	}
	return s.insertOrb(ctx, p, t, s.pickProjectSnapshot(ctx, p, t), computerBot)
}

// insertOrb 写入 orb 行（requested）、requested 事件与首个 spawn 任务（同一事务），然后发布。
// pick.snapID 非空时在同一事务里登记一次项目快照的使用；快照已被退役（0 行）则照常从基础镜像起。
// computerBot 非空时（只与 p.Computer 一起）这台电脑是该 Bot 的独立电脑。
func (s *Service) insertOrb(ctx context.Context, p CreateParams, t target, pick snapPick, computerBot string) (db.Orb, error) {
	orbID := ids.Orb()
	now := s.nowMs()
	// 第 0 代令牌从不下发：入队 spawn 时立即轮换到第 1 代。
	base := db.CreateOrbParams{
		ID: orbID, ProviderID: t.prov.ID, Type: t.typ, Image: p.SnapshotID,
		State: StateRequested, StateChangedAt: now, TokenHash: ids.Hash(orbToken(s.cfg.TokenKey, orbID, 0)), CreatedAt: now,
		Coordinator: p.Coordinator, BaseImageID: t.prov.BaseImageID,
	}
	if t.spec != nil {
		// 0 = 不限；0.5 核这类小于 1 的配额至少记 1 核，免得取整后被当成不限
		if t.spec.Cpus > 0 {
			base.Cpus = max(1, int64(math.Round(float64(t.spec.Cpus))))
		}
		base.MemoryMb = int64(t.spec.MemoryMB)
	}
	if t.prj != nil {
		base.ProjectID = &t.prj.ID
	}
	if p.SnapshotID != "" {
		base.SnapshotOf = &p.SnapshotID
	}
	if pick.hash != "" {
		base.ConfigHash = &pick.hash
	}
	if p.Pool {
		base.PoolState = new(PoolWarming)
	}
	if p.Prebuild {
		base.PoolState = new(PoolPrebuild)
	}
	if p.GithubIdentity != "" {
		base.GithubIdentity = &p.GithubIdentity
	}
	if p.Automation {
		base.Automation = new(true)
	}
	if p.Untrusted {
		base.Untrusted = new(true)
	}
	if p.CheckOnly {
		base.CheckOnly = new(true)
	}
	if p.Computer {
		base.Computer = new(int64(1))
		if computerBot != "" {
			base.ComputerBotID = &computerBot
		}
	}
	if p.Box {
		base.Box = new(int64(1))
	}
	if p.SandboxNetwork != "" {
		base.SandboxNetwork = &p.SandboxNetwork
	}
	// orb、requested 事件与首个 spawn 任务同一事务提交：不存在「有 orb 没任务」的中间状态。
	var ch *change
	var params db.CreateOrbParams
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		params = base
		detail := map[string]any{"provider": t.prov.Name, "type": t.typ}
		if p.SnapshotOf != "" {
			detail["sourceOrb"] = p.SnapshotOf
		}
		if p.Pool {
			detail["pool"] = true
		}
		if p.Prebuild {
			detail["prebuild"] = true
		}
		if p.SandboxNetwork != "" {
			detail["sandbox"] = true
		}
		if pick.snapID != "" {
			n, err := q.TouchProjectSnapshotUse(ctx, db.TouchProjectSnapshotUseParams{LastUsedAt: now, ID: pick.snapID})
			if err != nil {
				return err
			}
			if n == 1 {
				params.Image, params.SnapshotOf = pick.snapID, &pick.snapID
				detail["projectSnapshot"] = pick.snapID
			}
		}
		raw, _ := json.Marshal(detail)
		if p.Computer {
			// 共享电脑全库至多一台、每个 Bot 至多一台独立电脑（M19 R23、M44）：与插入同一事务复核；删除中的旧电脑不占名额
			var cur db.Orb
			var err error
			if computerBot == "" {
				cur, err = q.GetComputerOrb(ctx)
			} else {
				cur, err = q.GetComputerOrbForBot(ctx, computerBot)
			}
			if err == nil && cur.State != StateDeleting && cur.State != StateDeleted {
				return fmt.Errorf("%w: 助手的电脑已存在（%s）", ErrInvalidState, cur.ID)
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if err := q.CreateOrb(ctx, params); err != nil {
			return err
		}
		if p.Prebuild {
			// M35：构建记录与 orb、spawn 任务同一事务，崩溃或登记失败不会留下没人跟踪、却占着并发名额的构建 orb
			if err := q.StartProjectPrebuild(ctx, db.StartProjectPrebuildParams{
				ProjectID: t.prj.ID, ProviderID: t.prov.ID, Type: t.typ, StartedAt: now, StartedSha: &p.PrebuildTarget, OrbID: &orbID,
			}); err != nil {
				return err
			}
		}
		if p.SwapOp != "" {
			// M37：目标 orb 与搬迁记录同一事务，崩溃不会留下没人跟踪的目标 orb；搬迁已结束（取消 / 失败）则不建
			n, err := q.SetSwapOpToOrb(ctx, db.SetSwapOpToOrbParams{ToOrbID: orbID, Now: now, ID: p.SwapOp})
			if err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("%w: 搬迁 %s 已结束", ErrInvalidState, p.SwapOp)
			}
		}
		seq, err := q.InsertOrbEventSeq(ctx, db.InsertOrbEventSeqParams{OrbID: orbID, Ts: now, FromState: "", ToState: StateRequested, Detail: string(raw)})
		if err != nil {
			return err
		}
		tx := &txn{ctx: ctx, q: q, now: now}
		if tx.orb, err = q.GetOrb(ctx, orbID); err != nil {
			return err
		}
		if err := s.spawnIn(tx); err != nil {
			return err
		}
		if p.BrowserProfileID != "" {
			if err := bindProfileIn(ctx, q, orbID, p.BrowserProfileID, p.ProfileMode, now); err != nil {
				return err
			}
		}
		if p.EgressOverride != nil {
			if err := q.SetOrbDesktopProxyOverride(ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: orbID, ProxyOverride: p.EgressOverride, Now: now, Screen: MainScreen}); err != nil {
				return err
			}
		}
		orb, err := q.GetOrb(ctx, orbID)
		ch = &change{orb: orb, from: "", to: StateRequested, seq: seq, detail: string(raw), signal: true}
		return err
	})
	if err != nil {
		return db.Orb{}, fmt.Errorf("创建 orb: %w", err)
	}
	slog.Info("orb 已创建", "orb", orbID, "provider", t.prov.Name, "type", t.typ, "snapshot", params.Image, "pool", p.Pool)
	s.publish(ch)
	return ch.orb, nil
}

// enqueueSpawn 在 orb 仍处于 state 时轮换令牌并入队 spawn（不改变状态）；返回是否入队。
func (s *Service) enqueueSpawn(ctx context.Context, orbID, state string) (bool, error) {
	var orb db.Orb
	kicked := false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetOrb(ctx, orbID)
		if err != nil || cur.State != state {
			return err
		}
		t := &txn{ctx: ctx, q: q, now: s.nowMs(), orb: cur}
		if err := s.spawnIn(t); err != nil {
			return err
		}
		orb, kicked = t.orb, true
		return nil
	})
	if err != nil || !kicked {
		return false, err
	}
	s.Kick(orbID, "orb token rotated")
	s.jobs.Signal(orb.ProviderID)
	return true, nil
}

// Wake 唤醒 orb：frozen / stopped / failed → waking 并（同一事务）入队 spawn；正在冻结 / 停机时在其完成后再唤醒；
// 正在启动时无操作；ready 却断了线的，过了 linkGrace 仍没连上就重新拉起（见 reviveSoon）。
func (s *Service) Wake(ctx context.Context, orbID string) error { return s.wake(ctx, orbID, nil) }

// WakeIf 同 Wake，但在改状态的那个事务里先问 check，它返回错误就不唤醒并原样返回；q 是那个事务的查询。正在冻结 / 停机时不登记延迟
// 唤醒、返回 nil，由调用方等暂停结束后再来。
func (s *Service) WakeIf(ctx context.Context, orbID string, check func(q *db.Queries) error) error {
	return s.wake(ctx, orbID, func(t *txn) error { return check(t.q) })
}

// wake 同 Wake；admit 非空时，只在这次调用确实引起唤醒的那一刻调用一次（在状态变化的事务里），返回错误则不唤醒。并发的
// 唤醒里只有真正改了状态的那个会调它。正在冻结 / 停机时暂停可能失败、orb 回到 ready，还说不上唤醒：带 admit 的调用
// 不登记延迟唤醒，由调用方等暂停结束后再来（见 wakeUntilUsable）。
func (s *Service) wake(ctx context.Context, orbID string, admit func(t *txn) error) error {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if IsSandbox(orb) {
		// 沙箱的生命周期归 sandboxes 服务：停机即销毁，不唤醒
		return fmt.Errorf("%w: orb %s 是沙箱", ErrInvalidState, orbID)
	}
	if orb.Box != 0 && !s.boxAllowed(orbID) {
		return ErrBoxStopped
	}
	if IsRunner(orb) {
		// runner 只能自己接入：stopped = 离线，其余状态无事可做
		switch orb.State {
		case StateStopped:
			return ErrRunnerOffline
		case StateDeleting, StateDeleted:
			return fmt.Errorf("%w: orb %s 已删除", ErrInvalidState, orbID)
		}
		return nil
	}
	switch orb.State {
	case StateFrozen, StateStopped, StateFailed:
		if orb.LostAt != nil {
			return fmt.Errorf("%w: orb %s", ErrOrbLost, orbID)
		}
		_, moved, err := s.transitionThen(ctx, orbID, orb.State, StateWaking, nil, func(t *txn) error {
			if err := s.spawnIn(t); err != nil || admit == nil {
				return err
			}
			return admit(t)
		})
		if err != nil {
			return err
		}
		if !moved {
			return s.wake(ctx, orbID, admit)
		}
		return nil
	case StateFreezing, StateStopping:
		if s.hookWakeDeferred != nil {
			s.hookWakeDeferred()
		}
		if admit != nil {
			return nil
		}
		s.mu.Lock()
		s.wakeAfter[orbID] = true
		s.mu.Unlock()
		// 暂停任务的完成回调先改状态、再消费标记：登记之后重读状态，若已离开 freezing / stopping，
		// 回调可能在登记之前就消费过（不存在的）标记——收回标记并按新状态重试（重复唤醒由比较并交换去重）。
		cur, err := s.Get(ctx, orbID)
		if err != nil {
			return err
		}
		if cur.State == StateFreezing || cur.State == StateStopping {
			return nil
		}
		s.mu.Lock()
		delete(s.wakeAfter, orbID)
		s.mu.Unlock()
		return s.Wake(ctx, orbID)
	case StateDeleting, StateDeleted:
		return fmt.Errorf("%w: orb %s 已删除", ErrInvalidState, orbID)
	case StateReady:
		if !s.Connected(orbID) {
			s.reviveSoon(orbID)
		}
	}
	return nil
}

// PauseByOwner 是主人要求的冻结或停机：事件里的 reason 为 manual，控制面重启后不会为了还没送达的消息又把它叫醒。
func (s *Service) PauseByOwner(ctx context.Context, orbID, mode string) error {
	return s.pause(ctx, orbID, mode, "manual")
}

// Pause 冻结或停机，由系统发起（回收、GitHub 任务结束等）。
func (s *Service) Pause(ctx context.Context, orbID, mode string) error {
	return s.pause(ctx, orbID, mode, "system")
}

func (s *Service) pause(ctx context.Context, orbID, mode, reason string) error {
	if mode != PauseFreeze && mode != PauseStop {
		return fmt.Errorf("%w: 暂停方式 %q", ErrInvalidState, mode)
	}
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if err := s.notSwapping(ctx, orbID); err != nil {
		return err
	}
	if IsRunner(orb) {
		return ErrRunnerUnsupported
	}
	if IsSandbox(orb) {
		return fmt.Errorf("%w: orb %s 是沙箱，不能暂停", ErrInvalidState, orbID)
	}
	switch {
	case mode == PauseFreeze && orb.State == StateFrozen, mode == PauseStop && orb.State == StateStopped:
		// 闲置停机后主人又明确点了停机，也不能在额度恢复时唤醒。
		if reason == "manual" && mode == PauseStop {
			return s.st.Q.CancelOrbRecoveries(ctx, &orbID)
		}
		return nil
	case mode == PauseFreeze && orb.State == StateReady:
		// 冻结前的 Profile 活体保存必须先于 freezeTx（它与 pause 任务同一事务提交）。
		s.preFreeze(ctx, orbID)
		ch, err := s.freezeTx(ctx, orbID, reason, nil)
		s.publish(ch)
		return err
	case mode == PauseStop && (orb.State == StateReady || orb.State == StateFrozen):
		ch, err := s.stopTx(ctx, orb.ID, orb.State, reason, nil)
		s.afterStop(ch)
		return err
	}
	return fmt.Errorf("%w: orb %s 处于 %s，不能 %s", ErrInvalidState, orbID, orb.State, mode)
}

// freezeTx 提交 ready → freezing 与 pause{freeze} 任务（guard 在事务内对变化前的行复核）；不发布。
func (s *Service) freezeTx(ctx context.Context, orbID, reason string, guard func(db.Orb) bool) (*change, error) {
	return s.transitionTx(ctx, orbID, StateReady, StateFreezing, map[string]any{"reason": reason}, transitionOpts{
		guard: guard,
		then:  func(t *txn) error { return s.enqueueIn(t, jobs.OpPause, apigen.JobPauseParams{Mode: apigen.Freeze}) },
	})
}

// stopTx 提交 from → stopping（不发布）。ready → stopping 之后由 afterStop 先 shutdown 再入队 pause{stop}；
// frozen → stopping 在同一事务里入队 spawn 解冻，link 恢复后再 shutdown 与 pause{stop}（见 onJobFinished）。
func (s *Service) stopTx(ctx context.Context, orbID, from, reason string, guard func(db.Orb) bool) (*change, error) {
	opts := transitionOpts{guard: guard, spawnJob: from == StateFrozen}
	if reason == "manual" || opts.spawnJob {
		opts.then = func(t *txn) error {
			if reason == "manual" {
				if err := t.q.CancelOrbRecoveries(t.ctx, &orbID); err != nil {
					return err
				}
				if err := t.q.StopOrbHeldAnswers(t.ctx, db.StopOrbHeldAnswersParams{OrbID: &orbID, SettledAt: &t.now}); err != nil {
					return err
				}
			}
			if from == StateFrozen {
				return s.spawnIn(t)
			}
			return nil
		}
	}
	return s.transitionTx(ctx, orbID, from, StateStopping, map[string]any{"reason": reason}, opts)
}

// afterStop 发布 stopTx 的结果，并为 ready / connecting → stopping 启动 shutdown → pause{stop}。
func (s *Service) afterStop(ch *change) {
	if ch == nil {
		return
	}
	s.publish(ch)
	if ch.from == StateReady || ch.from == StateConnecting {
		s.shutdownThenPauseStop(ch.orb.ID, 0)
	}
}

// stopSpawn 报告 spawn 任务是否就是这次停机要等的那一次：orb 最近一次状态变化是 frozen → stopping，且这次变化在同一事务里
// 入队、记进 detail.spawnJob 的就是这个任务。之前入队、在 stopping 期间才结束的 spawn（如快照后送达新令牌的那次），
// 以及 ready → stopping（根本不入队 spawn）期间结束的 spawn 都不算：它成功会再发一遍 shutdown 与 pause{stop}，失败会把
// 正常停机误判为 failed。按任务标识认，不比较时间：两个事务可以落在同一毫秒。
func (s *Service) stopSpawn(ctx context.Context, job db.Job, orb db.Orb) (bool, error) {
	id, err := s.stopSpawnJob(ctx, orb)
	return id != "" && id == job.ID, err
}

// stopSpawnJob 返回这次停机要等的 spawn 任务 id（frozen → stopping 的状态事件里记下的 spawnJob）；不是从冻结停机时为空。
func (s *Service) stopSpawnJob(ctx context.Context, orb db.Orb) (string, error) {
	ev, err := s.st.Q.GetLatestOrbStateChange(ctx, orb.ID)
	if err != nil {
		return "", fmt.Errorf("读取 orb 最近一次状态变化: %w", err)
	}
	if ev.FromState != StateFrozen || ev.ToState != StateStopping {
		return "", nil
	}
	var detail struct {
		SpawnJob string `json:"spawnJob"`
	}
	if json.Unmarshal([]byte(ev.Detail), &detail) != nil {
		return "", nil
	}
	return detail.SpawnJob, nil
}

// shutdownThenPauseStop 在后台等待 link（至多 wait）后发 shutdown，再在 orb 仍处于 stopping 时入队 pause{stop}。
func (s *Service) shutdownThenPauseStop(orbID string, wait time.Duration) bool {
	return s.shutdownThenEnqueue(orbID, wait, StateStopping, jobs.OpPause, new(PauseStop), apigen.JobPauseParams{Mode: apigen.Stop})
}

// shutdownThenEnqueue 在后台向 orbd 发 shutdown（无 link 时至多等待 wait），再在 orb 仍处于 state 时入队 op。同一台 orb 的
// 同一操作不并发；本状态期间已入队过的不再重来——迟到的 shutdown 会落到之后又被唤醒的机器上。读写库失败只记日志，由周期对账
// 重来。返回是否启动（false = 已经在跑或服务已关闭）。
func (s *Service) shutdownThenEnqueue(orbID string, wait time.Duration, state, op string, mode *string, params any) bool {
	key := orbID + "/" + op
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.pausing[key] {
		return false
	}
	s.pausing[key] = true
	s.bg.Go(func() {
		defer func() {
			s.mu.Lock()
			delete(s.pausing, key)
			s.mu.Unlock()
		}()
		ctx := context.Background()
		_, need, err := needsJob(ctx, s.st.Q, orbID, state, op, mode)
		if err == nil && need {
			s.shutdownOrbd(ctx, orbID, wait)
			_, err = s.enqueueIfState(ctx, orbID, state, op, mode, params)
		}
		if err != nil {
			slog.Warn("停机 / 删除任务没能入队，由周期对账重来", "orb", orbID, "op", op, "err", err)
		}
	})
	return true
}

// shutdownOrbd 向 orbd 发 shutdown（无 link 时至多等待 wait）。失败只记录。
func (s *Service) shutdownOrbd(ctx context.Context, orbID string, wait time.Duration) {
	l := s.waitLink(ctx, orbID, wait)
	if l == nil {
		return
	}
	if h := s.desktopHooksFor(l); h != nil {
		h.BeforeShutdown(ctx, orbID)
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.ShutdownGrace+10)*time.Second)
	defer cancel()
	var res apigen.LinkCtlOkResult
	if err := l.ctl.Call(cctx, string(apigen.MethodShutdown), apigen.LinkCtlShutdownParams{GraceSeconds: s.cfg.ShutdownGrace}, &res); err != nil {
		slog.Warn("orbd shutdown 失败（继续）", "orb", orbID, "err", err)
	}
}

// Delete 删除 orb：→ deleting，向 orbd 发 shutdown（可达时），再入队 delete；冻结中的 orb 无法应答 shutdown，
// 与状态变化同一事务直接入队 delete。
// 正在搬迁（M37）的 orb 不能手动删除（ErrSwapping）：改绑会落空。搬迁自己回收目标 orb 走 DeleteUnused。
func (s *Service) Delete(ctx context.Context, orbID string) error {
	if err := s.notSwapping(ctx, orbID); err != nil {
		return err
	}
	_, err := s.deleteIf(ctx, orbID, nil)
	return err
}

// notSwapping 在 orb 有未结束的搬迁（作为来源或目标）时返回 ErrSwapping。
func (s *Service) notSwapping(ctx context.Context, orbID string) error {
	_, err := s.st.Q.GetActiveSwapOpByOrb(ctx, orbID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	return fmt.Errorf("%w: orb %s", ErrSwapping, orbID)
}

// DeleteUnused 在除 except 之外没有任何线程（含已归档的）引用 orb 时删除它，返回是否删除；except 为空 = 不能有任何线程。
// orb 的生命周期跟随线程：最后一个线程删除后由线程服务调用（except 为空）；定时的 keepLast 归档旧运行后调用（except =
// 那个运行线程，只回收它独占的 orb，别的线程——哪怕已归档——还在用就保留）。except 只在它此刻仍是归档状态时才排除：
// 归档与这里分两次提交，其间被取消归档的运行线程照常算作引用，orb 保留。「无引用」与 → deleting 在同一事务里判定，
// 写线程行的事务又复核 orb 未进入删除（threads.checkOrbTx），并发挂上来的线程与回收串行。runner、协调 orb、助手的电脑
// 与 box 各有归属，从不在这里删除。
func (s *Service) DeleteUnused(ctx context.Context, orbID, except string) (bool, error) {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return false, err
	}
	if IsRunner(orb) || orb.Coordinator || orb.Computer != 0 || orb.Box != 0 || IsSandbox(orb) {
		return false, nil
	}
	return s.deleteIf(ctx, orbID, func(q *db.Queries) (bool, error) {
		n, err := q.CountOtherThreadsByOrb(ctx, db.CountOtherThreadsByOrbParams{OrbID: orbID, ExceptID: except})
		return n == 0, err
	})
}

// DeleteIf 删除 orb，前提是 check 在 orb 进入 deleting 的同一事务里返回 true；返回是否删除。M39 回收的删盘提交用它：
// 线程挂上归档、归档转为 ready 与 orb 进入 deleting 一起提交，check 里复核期间没有人用过这台 orb。
// 正在搬迁的 orb（ErrSwapping）与有专属归属的 orb（runner、协调 orb、助手的电脑、box、沙箱）不删。
func (s *Service) DeleteIf(ctx context.Context, orbID string, check func(q *db.Queries) (bool, error)) (bool, error) {
	if check == nil {
		return false, errors.New("orbs: DeleteIf needs a check")
	}
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return false, err
	}
	if IsRunner(orb) || orb.Coordinator || orb.Computer != 0 || orb.Box != 0 || IsSandbox(orb) {
		return false, nil
	}
	if err := s.notSwapping(ctx, orbID); err != nil {
		return false, err
	}
	return s.deleteIf(ctx, orbID, check)
}

// deleteIf 是 Delete、DeleteUnused 与 DeleteIf 的共同实现：check 非 nil 时在状态变化的事务里求值，返回 false 则不删除。
func (s *Service) deleteIf(ctx context.Context, orbID string, check func(q *db.Queries) (bool, error)) (bool, error) {
	for {
		orb, err := s.Get(ctx, orbID)
		if err != nil {
			return false, err
		}
		if orb.State == StateDeleted || orb.State == StateDeleting {
			return false, nil
		}
		if IsRunner(orb) {
			// runner 的 orb 随 runner 一起删除（DeleteRunner）
			return false, ErrRunnerUnsupported
		}
		frozen := orb.State == StateFrozen || orb.State == StateFreezing
		opts := transitionOpts{then: func(t *txn) error {
			// 还没交给 provider 的 spawn 作废：机器查不到时它会一直排在删除任务前面
			if err := t.q.CancelQueuedSpawns(t.ctx, db.CancelQueuedSpawnsParams{Reason: "the orb was deleted", FinishedAt: &t.now, OrbID: &orbID}); err != nil {
				return err
			}
			if !frozen {
				return nil
			}
			return s.enqueueIn(t, jobs.OpDelete, nil)
		}}
		declined := false
		if check != nil {
			opts.check = func(q *db.Queries) (bool, error) {
				ok, err := check(q)
				declined = err == nil && !ok
				return ok, err
			}
		}
		ch, err := s.transitionTx(ctx, orbID, orb.State, StateDeleting, nil, opts)
		if err != nil {
			return false, err
		}
		if ch == nil {
			if declined {
				return false, nil
			}
			continue
		}
		s.publish(ch)
		s.mu.Lock()
		delete(s.wakeAfter, orbID)
		s.mu.Unlock()
		if !frozen {
			s.shutdownThenDelete(orbID, 0)
		}
		return true, nil
	}
}

// shutdownThenDelete 在后台向 orbd 发 shutdown（无 link 时至多等待 wait），再在 orb 仍处于 deleting 时入队 delete。
func (s *Service) shutdownThenDelete(orbID string, wait time.Duration) bool {
	return s.shutdownThenEnqueue(orbID, wait, StateDeleting, jobs.OpDelete, nil, nil)
}

// releaseSnapshot 在没有未删除的 orb 使用快照 snap 时入队 delete_snapshot（使用它的容器删除后镜像才可删除）。
// 项目快照不走这里：它们由 sweepSnapshots 按退役与引用回收。
func (s *Service) releaseSnapshot(ctx context.Context, providerID, orbID, snap string) {
	if s.isProjectSnapshot(ctx, s.st.Q, snap) {
		return
	}
	n, err := s.st.Q.CountLiveOrbsBySnapshot(ctx, &snap)
	if err != nil {
		slog.Warn("查询快照引用失败", "snapshot", snap, "err", err)
		return
	}
	if n > 0 {
		return
	}
	if _, err := s.jobs.Enqueue(ctx, providerID, orbID, jobs.OpDeleteSnapshot, apigen.JobDeleteSnapshotParams{SnapshotID: snap}); err != nil {
		slog.Warn("入队快照删除失败", "snapshot", snap, "err", err)
		return
	}
	slog.Info("快照已无引用，入队删除", "snapshot", snap)
}

// Snapshot 以调用方给定的快照 id（Docker 镜像名）为 orb 拍快照并等待完成。按 (orb, 快照 id) 幂等：该 id 已有
// snapshot 任务时加入它（在途则等待、已终态则直接取结果），不再入队第二份。调用方应先持久化 snapID 再调用，
// 控制面重启后用同一个 id 续作，provider 上就不会留下无人引用的旧快照（B4）。
func (s *Service) Snapshot(ctx context.Context, orbID, snapID string) error {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if IsRunner(orb) {
		return ErrRunnerUnsupported
	}
	if IsSandbox(orb) {
		return fmt.Errorf("%w: orb %s 是沙箱，不能拍快照", ErrInvalidState, orbID)
	}
	if job, err := s.snapshotAs(ctx, orb, snapID); err != nil {
		if errors.Is(err, errTokenRotate) || job.State == jobs.StateFailed {
			// 快照可能已在 provider 上，却没人会用：带着仍有效的令牌，或任务失败后 docker commit 仍在后台做完。入队删除
			if _, derr := s.jobs.Enqueue(context.WithoutCancel(ctx), orb.ProviderID, orb.ID, jobs.OpDeleteSnapshot, apigen.JobDeleteSnapshotParams{SnapshotID: snapID}); derr != nil {
				slog.Warn("入队快照删除失败", "snapshot", snapID, "err", derr)
			}
		}
		return err
	}
	return nil
}

// snapshotAs 为 orb 拍以 snap 为名的快照并等待完成，返回终态任务（其 result 带 snapshotBytes）。同名的 snapshot 任务
// 已存在时加入它（查找与入队在同一事务里，不会并发入队两份）。成功后轮换 orb 令牌（见 rotateToken）：快照里那一代令牌
// 在快照交给任何人使用之前就已作废——加入的是重启前已成功的任务时也再轮换一次（不知道上次是否轮换成功，多轮换一次
// 只是让 orbd 重连）；轮换失败时返回 errTokenRotate，调用方负责回收快照（Snapshot 入队删除；项目快照经 discardBuild
// 退役 building 行并删除镜像）。
func (s *Service) snapshotAs(ctx context.Context, orb db.Orb, snap string) (db.Job, error) {
	if orb.State == StateDeleting || orb.State == StateDeleted {
		return db.Job{}, fmt.Errorf("%w: orb %s 已删除", ErrInvalidState, orb.ID)
	}
	var job db.Job
	enqueued := false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		j, err := q.FindSnapshotJob(ctx, db.FindSnapshotJobParams{OrbID: &orb.ID, SnapshotID: snap})
		if err == nil {
			job = j
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		job, err = s.jobs.EnqueueTx(ctx, q, s.nowMs(), orb.ProviderID, orb.ID, jobs.OpSnapshot, apigen.JobSnapshotParams{SnapshotID: snap})
		enqueued = err == nil
		return err
	})
	if err != nil {
		return db.Job{}, err
	}
	if enqueued {
		s.jobs.Signal(orb.ProviderID)
	} else {
		slog.Info("加入已有的快照任务", "orb", orb.ID, "snapshot", snap, "job", job.ID, "jobState", job.State)
	}
	done, err := s.jobs.Wait(ctx, job.ID)
	if err != nil {
		return db.Job{}, err
	}
	if done.State != jobs.StateSucceeded {
		msg := "snapshot failed"
		if done.Error != nil {
			msg = *done.Error
		}
		return done, fmt.Errorf("快照 orb %s: %s", orb.ID, msg)
	}
	if err := s.rotateToken(context.WithoutCancel(ctx), orb.ID); err != nil {
		return done, err
	}
	return done, nil
}

// SetSandboxNetwork 为沙箱 orb 入队 set_network 任务并等待完成（M30）。任务失败时返回的错误文本就是任务的错误原文
// （provider 以 `network_unavailable:` 开头表示创建时没有网卡、不能开网），调用方据此映射错误码。
func (s *Service) SetSandboxNetwork(ctx context.Context, orbID, network string) error {
	if network != SandboxNetNone && network != SandboxNetEgress {
		return fmt.Errorf("%w: 网络模式 %q", ErrInvalidState, network)
	}
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if !IsSandbox(orb) {
		return fmt.Errorf("%w: orb %s 不是沙箱", ErrInvalidState, orbID)
	}
	if orb.State == StateDeleting || orb.State == StateDeleted {
		return fmt.Errorf("%w: orb %s 已删除", ErrInvalidState, orbID)
	}
	job, err := s.jobs.Enqueue(ctx, orb.ProviderID, orb.ID, jobs.OpSetNetwork, apigen.JobNetworkParams{Network: apigen.SandboxNetwork(network)})
	if err != nil {
		return err
	}
	done, err := s.jobs.Wait(ctx, job.ID)
	if err != nil {
		return err
	}
	if done.State != jobs.StateSucceeded {
		msg := "set_network failed"
		if done.Error != nil {
			msg = *done.Error
		}
		return errors.New(msg)
	}
	return nil
}

// TouchUser 记录一次用户交互。
func (s *Service) TouchUser(ctx context.Context, orbID string) {
	_ = s.touchUser(ctx, orbID, s.now())
}

// touchUser 把 at 写为 orb 最近一次用户交互的时间；失败记日志并返回错误。
func (s *Service) touchUser(ctx context.Context, orbID string, at time.Time) error {
	ts := at.UnixMilli()
	err := s.st.Q.TouchOrbUserInteraction(ctx, db.TouchOrbUserInteractionParams{Ts: &ts, ID: orbID})
	if err != nil {
		slog.Warn("记录用户交互失败", "orb", orbID, "err", err)
	}
	return err
}

// TouchAgent 记录一次 agent 活动。
func (s *Service) TouchAgent(ctx context.Context, orbID string) {
	ts := s.nowMs()
	if err := s.st.Q.TouchOrbAgentActivity(ctx, db.TouchOrbAgentActivityParams{Ts: &ts, ID: orbID}); err != nil {
		slog.Warn("记录 agent 活动失败", "orb", orbID, "err", err)
	}
}

func jobPauseMode(job db.Job) string {
	var p apigen.JobPauseParams
	_ = json.Unmarshal([]byte(job.Params), &p)
	return string(p.Mode)
}

func (s *Service) onJobClaimed(ctx context.Context, job db.Job) {
	if job.OrbID == nil || job.Op != jobs.OpSpawn {
		return
	}
	if _, _, err := s.transition(ctx, *job.OrbID, StateRequested, StateSpawning, map[string]any{"job": job.ID, "attempt": job.Attempt}); err != nil {
		slog.Warn("spawn 认领状态更新失败", "orb", *job.OrbID, "err", err)
	}
}

// onJobFinished 按任务结果推进 orb 状态。所有推进都是基于当前状态的比较并交换，重复调用（reconcile 重放同一个终态任务）
// 不会重复生效；写库失败时 orb 停在原状态，由 reconcile 重放。
func (s *Service) onJobFinished(ctx context.Context, job db.Job, ok bool) {
	if job.Op == jobs.OpDeleteSnapshot {
		if ok {
			s.onSnapshotDeleted(ctx, job)
		}
		return
	}
	if job.OrbID == nil {
		return
	}
	orbID := *job.OrbID
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		slog.Warn("任务已结束，读取 orb 失败", "orb", orbID, "job", job.ID, "op", job.Op, "err", err)
		return
	}
	detail := map[string]any{"job": job.ID}
	if job.Error != nil {
		detail["error"] = *job.Error
	}
	switch job.Op {
	case jobs.OpSpawn:
		switch orb.State {
		case StateSpawning, StateWaking, StateRequested:
			to := StateConnecting
			if !ok {
				to = StateFailed
			}
			// S-P1-1：是否真的从项目快照起来以 provider 的 snapshotUsed 为准。只看这台 orb 第一次成功的 spawn（F4：不看
			// 当前是否 waking——首次 spawn 失败、Wake 重试的那次成功才第一次确认来源；此后的 spawn 复用已确认的机器）。
			// 只有明确 true 才保留 snapshot_of（同一事务清除，runPhase 看到的已是新值）：
			//   - false：退回了基础镜像，快照退役 image_missing，这台 orb 可以开新血统；
			//   - 缺省（如 dispatch 脚本没打标记）：来源未知，镜像未被证明缺失，快照不退役；
			//     在 orb 事件里记下来源未知，afterSetupSnapshot 据此禁止它发布任何新快照。
			var fellBack string
			var opts transitionOpts
			if ok {
				opts.then = foundIn(jobs.ResultOf(job).Rescue)
			} else {
				opts.lost = lostReason(job)
			}
			if r := jobs.ResultOf(job); ok && (r.SnapshotUsed == nil || !*r.SnapshotUsed) &&
				orb.SnapshotOf != nil && *orb.SnapshotOf != "" && s.isProjectSnapshot(ctx, s.st.Q, *orb.SnapshotOf) &&
				s.firstSpawn(ctx, orbID) {
				src := *orb.SnapshotOf
				if r.SnapshotUsed == nil {
					detail[detailSnapshotUnknown] = src
				} else {
					fellBack = src
					detail["snapshotUsed"] = false
				}
				found := opts.then
				opts.then = func(t *txn) error {
					if err := found(t); err != nil {
						return err
					}
					_, err := t.q.ClearOrbSnapshot(t.ctx, db.ClearOrbSnapshotParams{ID: orbID, SnapshotOf: src})
					return err
				}
			}
			ch, err := s.transitionTx(ctx, orbID, orb.State, to, detail, opts)
			if err != nil {
				slog.Warn("spawn 已结束，orb 状态更新失败，由周期对账重来", "orb", orbID, "job", job.ID, "err", err)
			}
			s.publish(ch)
			if ch != nil && ok {
				if fellBack != "" {
					s.retireSnapshot(ctx, fellBack, RetireImageMissing)
				}
				s.advance(orbID)
			}
		case StateStopping:
			mine, err := s.stopSpawn(ctx, job, orb)
			if err != nil {
				slog.Warn("spawn 已结束，无法判断是否属于这次停机，由周期对账重来", "orb", orbID, "job", job.ID, "err", err)
				return
			}
			if !mine {
				slog.Info("忽略不属于这次停机的 spawn", "orb", orbID, "job", job.ID)
				return
			}
			if ok {
				s.shutdownThenPauseStop(orbID, s.cfg.ConnectTimeout/2)
			} else if strings.HasPrefix(derefStr(job.Error), jobs.CapacityPrefix) {
				// 冻结的机器早已不在运行（宿主重启过），重新启动又没有名额：不用解冻，直接停机
				s.shutdownThenPauseStop(orbID, 0)
			} else {
				ch, err := s.transitionTx(ctx, orbID, StateStopping, StateFailed, detail, transitionOpts{lost: lostReason(job)})
				if err != nil {
					slog.Warn("spawn 已失败，orb 状态更新失败，由周期对账重来", "orb", orbID, "job", job.ID, "err", err)
				}
				s.publish(ch)
			}
		case StateFailed:
			// 主人已经改用新环境（GiveUp）之后才找到的：停下它，等主人要求重新查找时再启动
			if ok && orb.LostAt != nil {
				if _, err := s.jobs.Enqueue(ctx, orb.ProviderID, orbID, jobs.OpPause, apigen.JobPauseParams{Mode: apigen.Stop}); err != nil {
					slog.Warn("停下迟到的旧环境失败", "orb", orbID, "err", err)
				}
			}
		}
	case jobs.OpPause:
		var err error
		if jobPauseMode(job) == PauseFreeze {
			if ok {
				_, err = s.settle(ctx, orbID, StateFreezing, StateFrozen, detail)
			} else {
				// 冻结失败回到 ready；冻结期间被认领的池 orb（CP-3）改走与认领 ready 相同的刷新路径，不能直接 ready
				var refreshed bool
				if refreshed, err = s.refreshClaimed(ctx, orbID, StateFreezing, detail); err == nil && !refreshed {
					_, err = s.settle(ctx, orbID, StateFreezing, StateReady, detail)
				}
			}
		} else {
			to := StateStopped
			if !ok {
				to = StateFailed
			}
			_, err = s.settle(ctx, orbID, StateStopping, to, detail)
		}
		if err != nil {
			return // 延迟唤醒的登记留到对账重放这个任务时
		}
		s.wakeDeferred(ctx, orbID)
	case jobs.OpDelete:
		if !ok {
			_, _ = s.settle(ctx, orbID, StateDeleting, StateFailed, detail)
			return
		}
		if moved, _ := s.settle(ctx, orbID, StateDeleting, StateDeleted, detail); moved {
			s.Kick(orbID, "orb deleted")
			s.closeEgress(orbID)
			s.forgetAntigravity(orbID)
			s.dropSetupLogs(orbID)
			s.dropPortalState(ctx, orbID)
			if err := s.st.Q.DeleteOrbDesktop(ctx, orbID); err != nil {
				slog.Warn("清理 orb 桌面镜像失败", "orb", orbID, "err", err)
			}
			if orb.SnapshotOf != nil && *orb.SnapshotOf != "" {
				s.releaseSnapshot(ctx, orb.ProviderID, orbID, *orb.SnapshotOf)
			}
		}
	case jobs.OpResize:
		if ok {
			if err := s.resized(ctx, orbID, job); err != nil {
				slog.Warn("换配置已生效，但 orb 规格没有更新", "orb", orbID, "job", job.ID, "err", err)
			}
		}
	case jobs.OpSetNetwork:
		// 沙箱网络按任务结算写回，不依赖发起请求的一方还在等待（调用方取消只移除等待者，任务照常执行）。
		if !ok {
			return
		}
		var p apigen.JobNetworkParams
		if err := json.Unmarshal([]byte(job.Params), &p); err != nil {
			slog.Warn("set_network 任务参数无法解析", "orb", orbID, "job", job.ID, "err", err)
			return
		}
		if err := s.st.Q.SetSandboxNetwork(ctx, db.SetSandboxNetworkParams{Network: string(p.Network), OrbID: orbID}); err != nil {
			slog.Warn("写回沙箱网络失败", "orb", orbID, "job", job.ID, "err", err)
		}
	}
}

// wakeDeferred 执行 Wake 在 freezing / stopping 期间登记的延迟唤醒。读写库失败时保留登记，由周期对账再试。
func (s *Service) wakeDeferred(ctx context.Context, orbID string) {
	s.mu.Lock()
	again := s.wakeAfter[orbID]
	delete(s.wakeAfter, orbID)
	s.mu.Unlock()
	if !again {
		return
	}
	err := s.Wake(ctx, orbID)
	if err == nil {
		return
	}
	slog.Warn("延迟唤醒失败", "orb", orbID, "err", err)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalidState) || errors.Is(err, ErrBoxStopped) || errors.Is(err, ErrOrbLost) {
		return
	}
	s.mu.Lock()
	s.wakeAfter[orbID] = true
	s.mu.Unlock()
}

// Run 恢复中间状态并运行空闲评估，直到 ctx 结束。任务队列的租约巡检（jobs.Queue.Run）由调用方另行运行。
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.startedAt = s.now() // 构造之后可能还要十几秒才开始监听，不算在断线时长里
	s.mu.Unlock()
	s.recover(ctx)
	t := time.NewTicker(s.cfg.EvalInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reconcileStuck(ctx)
			s.EvaluateIdle(ctx)
			s.reviveUnlinked(ctx)
			s.sweepSnapshots(ctx)
			s.poolReconcile(ctx)
			s.prebuildReconcile(ctx)
		case <-s.poolKick:
			s.poolReconcile(ctx)
		case <-s.prebuildKick:
			s.prebuildReconcile(ctx)
		}
	}
}

// recover 在 orynd 启动时把每个处于中间状态的 orb 与任务表对账（见 reconcile），并补做被打断的池操作。
func (s *Service) recover(ctx context.Context) {
	orbs, err := s.st.Reader().ListLiveOrbs(ctx)
	if err != nil {
		slog.Warn("恢复 orb 状态失败", "err", err)
		return
	}
	for _, orb := range orbs {
		var err error
		if IsRunner(orb) {
			// runner 的 link 在重启后必然断了：在线状态回到 stopped，等它重连（不计 connect 超时、没有任务可对账）
			if orb.State == StateReady || orb.State == StateConnecting {
				_, _, err = s.transition(ctx, orb.ID, orb.State, StateStopped, map[string]any{"reason": "control plane restarted"})
			}
		} else if orb.State == StateFailed {
			err = s.retryDelete(ctx, orb)
		} else {
			switch orb.State {
			case StateReady:
				if s.inUse(ctx, orb.ID) {
					s.reviveSoon(orb.ID)
				}
			case StateConnecting, StateSettingUp, StateResuming:
				s.reviveSoon(orb.ID)
			}
			err = s.reconcile(ctx, orb, "control plane restarted")
		}
		if err != nil {
			slog.Warn("orb 对账失败", "orb", orb.ID, "state", orb.State, "err", err)
		}
	}
	s.recoverPool(ctx)
}

// reconcileStuck 是运行期间的对账：状态推进写库失败（数据库繁忙）之后没有别的事件会再来，由它接着走完。正常推进中的 orb
// 不受影响（见 reconcile）。只在 Run 的循环里调用，每轮读一次未删除的 orb，另对处于中间状态的各查一行任务。
func (s *Service) reconcileStuck(ctx context.Context) {
	orbs, err := s.st.Reader().ListLiveOrbs(ctx)
	if err != nil {
		slog.Warn("orb 对账读取失败", "err", err)
		return
	}
	for _, orb := range orbs {
		if IsRunner(orb) {
			s.reconcileRunner(ctx, orb)
		} else if err := s.reconcile(ctx, orb, "interrupted"); err != nil {
			slog.Warn("orb 对账失败", "orb", orb.ID, "state", orb.State, "err", err)
		}
	}
	s.watchMissing(ctx, orbs)
	s.mu.Lock()
	wake := slices.Collect(maps.Keys(s.wakeAfter))
	s.mu.Unlock()
	for _, id := range wake {
		s.wakeDeferred(ctx, id)
	}
}

// managed 返回 orb 已完成 hello 的当前 link（没有为 nil），以及是否有流程正在推进它。
func (s *Service) managed(orbID string) (l *orbLink, advancing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l = s.links[orbID]; l != nil && !l.helloSeen() {
		l = nil
	}
	return l, s.advancing[orbID] > 0
}

// reconcileRunner 补做 runner 上线 / 离线时没写成的状态。
func (s *Service) reconcileRunner(ctx context.Context, orb db.Orb) {
	s.mu.Lock()
	_, linked := s.links[orb.ID]
	timing := s.runnerOffline[orb.ID] != nil
	s.mu.Unlock()
	if !linked {
		if !timing && (orb.State == StateReady || orb.State == StateConnecting) {
			s.startRunnerOffline(orb.ID)
		}
		return
	}
	if l, advancing := s.managed(orb.ID); l == nil || advancing {
		return
	}
	switch orb.State {
	case StateStopped:
		s.runnerConnecting(ctx, orb.ID)
		s.advance(orb.ID)
	case StateConnecting:
		s.advance(orb.ID)
	}
}

// reconcile 把一台处于中间状态的 orb 与 link、任务表对账（幂等：可重复执行；启动与运行期间共用，orb 是调用方刚读到的行）。
//
// 状态变化与它所需的任务（spawn / pause{freeze} / 冻结时的 delete）同一事务提交；不能同事务的后续动作
// （ready → stopping / deleting 之后的 shutdown 与入队、任务终态之后的状态推进）可能因重启或写库失败丢失，这里补做：
//   - setting_up / resuming 却没有流程在跑 → connecting，已有 link 则立即重来，否则等待重新 hello。
//   - connecting：已有完成 hello 的 link 却没有流程在跑则重新开始；没在计时的重新计时。
//   - 任务仍在 queued / claimed：什么也不做，完成回调会推进。
//   - 本状态对应的任务已终态：重放 onJobFinished（基于当前状态比较并交换，已生效的重放无操作）。
//   - 本状态对应的任务不存在：补入队（requested / spawning / waking → spawn；freezing → pause{freeze}；
//     stopping → shutdown 后 pause{stop}；deleting → shutdown 后 delete）。
func (s *Service) reconcile(ctx context.Context, orb db.Orb, reason string) error {
	rq := s.st.Reader()
	switch orb.State {
	case StateSettingUp, StateResuming:
		// 流程先登记、后改状态：读到这一行之后仍没有登记，就是进入本状态的那条流程已经结束却没写成结果。
		// 行在此期间又变过的（state_changed_at 不同）不动。
		if _, advancing := s.managed(orb.ID); advancing {
			return nil
		}
		ch, err := s.transitionTx(ctx, orb.ID, orb.State, StateConnecting, map[string]any{"reason": reason}, transitionOpts{
			guard: func(cur db.Orb) bool { return cur.StateChangedAt == orb.StateChangedAt },
		})
		if err != nil || ch == nil {
			return err
		}
		s.publish(ch)
		s.advance(orb.ID)
		return nil
	case StateConnecting:
		l, advancing := s.managed(orb.ID)
		if advancing {
			return nil
		}
		if l != nil {
			s.advance(orb.ID)
			return nil
		}
		s.mu.Lock()
		timing := s.timers[orb.ID] != nil
		s.mu.Unlock()
		if timing {
			return nil
		}
		seq, err := rq.MaxOrbEventID(ctx, orb.ID)
		if err != nil {
			return err
		}
		s.armConnectTimer(orb.ID, StateConnecting, seq)
		return nil
	case StateRequested, StateSpawning, StateWaking, StateFreezing, StateStopping, StateDeleting:
	default:
		return nil
	}
	// 只取本状态期间（created_at ≥ state_changed_at；spawning 例外，它在认领 spawn 时才进入）入队的、该操作最新的
	// 一条任务：按 (orb, op, created_at) 索引取一行，不读整台 orb 的历史与输出。
	latest := func(sinceState bool, op string, mode *string) (*db.Job, error) {
		var since int64
		if sinceState {
			since = orb.StateChangedAt
		}
		j, err := rq.LatestOrbJob(ctx, db.LatestOrbJobParams{OrbID: &orb.ID, Op: op, Since: since, Mode: mode})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &j, nil
	}
	var j *db.Job
	var err error
	switch orb.State {
	case StateRequested, StateWaking:
		j, err = latest(true, jobs.OpSpawn, nil)
	case StateSpawning:
		j, err = latest(false, jobs.OpSpawn, nil)
	case StateFreezing:
		j, err = latest(true, jobs.OpPause, new(PauseFreeze))
	case StateStopping:
		// 不属于这次停机的 spawn（stopSpawn）不算：否则会把它的终态当作停机进度重放，而不是补发 shutdown → pause{stop}
		j, err = latest(true, jobs.OpPause, new(PauseStop))
		if err != nil {
			return err
		}
		id, err := s.stopSpawnJob(ctx, orb)
		if err != nil {
			return err
		}
		if id != "" {
			sp, err := rq.GetJob(ctx, id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && sp.OrbID != nil && *sp.OrbID == orb.ID && sp.CreatedAt >= orb.StateChangedAt &&
				(j == nil || sp.CreatedAt > j.CreatedAt || (sp.CreatedAt == j.CreatedAt && sp.ID > j.ID)) {
				j = &sp
			}
		}
	case StateDeleting:
		j, err = latest(true, jobs.OpDelete, nil)
	}
	if err != nil {
		return err
	}
	if j != nil {
		if j.State == jobs.StateQueued || j.State == jobs.StateClaimed {
			return nil
		}
		slog.Info("对账：重放任务终态", "orb", orb.ID, "state", orb.State, "job", j.ID, "op", j.Op, "jobState", j.State)
		s.onJobFinished(ctx, *j, j.State == jobs.StateSucceeded)
		return nil
	}
	queued := false
	switch orb.State {
	case StateRequested, StateSpawning, StateWaking:
		queued, err = s.enqueueSpawn(ctx, orb.ID, orb.State)
	case StateFreezing:
		queued, err = s.enqueueIfState(ctx, orb.ID, StateFreezing, jobs.OpPause, new(PauseFreeze), apigen.JobPauseParams{Mode: apigen.Freeze})
	case StateStopping:
		queued = s.shutdownThenPauseStop(orb.ID, s.cfg.ConnectTimeout/2)
	case StateDeleting:
		queued = s.shutdownThenDelete(orb.ID, s.cfg.ConnectTimeout/2)
	}
	if queued {
		slog.Info("对账：补入队缺失的任务", "orb", orb.ID, "state", orb.State)
	}
	return err
}

// EvaluateIdle 执行一次空闲评估：ready 且空闲超时、或线程已全部归档 → 冻结；frozen 超过 stop_after_frozen → 停机。
// 两者都经冻结闸门（tryQuiesce）提交，空闲条件在提交事务内对最新的行复核（归档触发的冻结只由闸门确认静止）。
func (s *Service) EvaluateIdle(ctx context.Context) {
	swapping, err := s.busyOrbIDs(ctx)
	if err != nil {
		slog.Warn("空闲评估失败", "err", err)
		return
	}
	rq := s.st.Reader()
	for _, state := range []string{StateReady, StateFrozen} {
		candidates, err := rq.ListIdleOrbCandidates(ctx, state)
		if err != nil {
			slog.Warn("空闲评估失败", "err", err)
			return
		}
		for _, c := range candidates {
			if swapping[c.ID] {
				continue
			}
			orb := db.Orb{ID: c.ID, StateChangedAt: c.StateChangedAt, LastAgentActivityAt: c.LastAgentActivityAt, LastUserInteractionAt: c.LastUserInteractionAt}
			idle := s.idleFrozenTooLong
			reason := "idle"
			if state == StateReady {
				idle = s.idleReady
				// 前面的机器可能已耗时很久；只对可能全部归档的候选再按最新线程状态确认。
				if c.Retired && !idle(orb) && s.retired(ctx, orb) {
					// 线程全部归档：不等空闲计时，交给闸门确认静止后立即冻结（与 Amp 归档即暂停一致）
					idle, reason = nil, "archived"
				}
			}
			if idle != nil && !idle(orb) {
				continue
			}
			if state == StateReady {
				// 冻结前的 Profile 活体保存（只在静止且有东西可存时）；之后 freezeTx 仍在事务内复核空闲条件。
				s.preFreeze(ctx, orb.ID)
			}
			var ch *change
			var cerr error
			s.tryQuiesce(orb.ID, func() bool {
				if state == StateReady {
					ch, cerr = s.freezeTx(ctx, orb.ID, reason, idle)
				} else {
					ch, cerr = s.stopTx(ctx, orb.ID, StateFrozen, "frozen too long", idle)
				}
				return cerr == nil && ch != nil
			})
			if cerr != nil {
				slog.Warn("空闲冻结 / 停机失败", "orb", orb.ID, "state", state, "err", cerr)
			}
			// 事件在闸门释放线程锁之后才发布。
			if state == StateReady {
				s.publish(ch)
			} else {
				s.afterStop(ch)
			}
		}
	}
}

// busyOrbIDs 返回生命周期由别的编排方暂管的 orb，空闲评估与无 link 巡检都不碰它们：
//   - M37 在途搬迁的来源与目标（来源在等静止 / 拍快照，目标还没有线程，冻结会让搬迁卡住）；
//   - M39 有进行中（exporting / verifying）归档的 orb（回收的维护唤醒、跨 provider 热换的导出），由归档的编排方在结束时决定去留。
func (s *Service) busyOrbIDs(ctx context.Context) (map[string]bool, error) {
	rq := s.st.Reader()
	active, err := rq.ListSwapOrbIDsActive(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取在途搬迁: %w", err)
	}
	maintained, err := rq.ListMaintainedOrbIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取进行中的工作区归档: %w", err)
	}
	busy := make(map[string]bool, len(active)+len(maintained))
	for _, id := range active {
		busy[id] = true
	}
	for _, id := range maintained {
		busy[id] = true
	}
	return busy, nil
}

// SetOps 在运行时换掉空闲策略与快照配置（控制面运维参数，见 internal/opsconf）。空闲三项在下一个评估周期生效；
// 快照上限在下一次建快照时生效，调小不会退役已有快照。
func (s *Service) SetOps(idle config.Idle, snaps config.Snapshots) {
	s.idle.Store(&idle)
	s.snaps.Store(&snaps)
}

// idleCfg 返回当前生效的空闲策略。
func (s *Service) idleCfg() config.Idle {
	if p := s.idle.Load(); p != nil {
		return *p
	}
	return s.cfg.Idle
}

// snapCfg 返回当前生效的快照配置。
func (s *Service) snapCfg() config.Snapshots {
	if p := s.snaps.Load(); p != nil {
		return *p
	}
	return s.cfg.Snapshots
}

// idleReady 判断 ready 的 orb 是否已超过 agent 与用户空闲时长。
func (s *Service) idleReady(orb db.Orb) bool {
	now := s.nowMs()
	agent := max(orb.StateChangedAt, deref64(orb.LastAgentActivityAt))
	user := max(orb.StateChangedAt, deref64(orb.LastUserInteractionAt))
	idle := s.idleCfg()
	return now-agent >= idle.AgentIdle.D().Milliseconds() && now-user >= idle.UserIdle.D().Milliseconds()
}

// retired 判断 orb 是否只剩已归档的线程（至少有一个线程，且都已归档）。协调 orb 与助手的电脑不属于线程，不在此列；
// 预热池里尚未认领的 orb 没有线程，同样不算。
func (s *Service) retired(ctx context.Context, orb db.Orb) bool {
	if orb.Coordinator || orb.Computer != 0 || orb.Box != 0 || IsSandbox(orb) {
		return false
	}
	n, err := s.st.Q.OrbThreadCounts(ctx, orb.ID)
	if err != nil {
		slog.Warn("统计 orb 的线程失败", "orb", orb.ID, "err", err)
		return false
	}
	return n.Total > 0 && n.Unarchived == 0
}

// idleFrozenTooLong 判断 frozen 的 orb 是否已冻结超过 stop_after_frozen。
func (s *Service) idleFrozenTooLong(orb db.Orb) bool {
	return s.nowMs()-orb.StateChangedAt >= s.idleCfg().StopAfterFrozen.D().Milliseconds()
}

// Close 关闭全部 link 与 egress 服务，并等待后台流程结束（最多 ShutdownGrace+15 秒）。
func (s *Service) Close() {
	s.mu.Lock()
	links := make([]*orbLink, 0, len(s.links))
	for _, l := range s.links {
		links = append(links, l)
	}
	orbIDs := make([]string, 0, len(s.egress))
	for id := range s.egress {
		orbIDs = append(orbIDs, id)
	}
	for _, t := range s.timers {
		t.Stop()
	}
	s.timers = map[string]*time.Timer{}
	// runner 的离线定时器：关闭之后断开的 link 也不再起新的（见 armRunnerOffline）
	s.closed = true
	for _, t := range s.runnerOffline {
		t.stop()
	}
	s.runnerOffline = map[string]*runnerTimer{}
	for _, t := range s.revives {
		t.Stop()
	}
	s.mu.Unlock()
	for _, l := range links {
		_ = l.sess.Close()
	}
	for _, id := range orbIDs {
		s.closeEgress(id)
	}
	done := make(chan struct{})
	go func() { s.bg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Duration(s.cfg.ShutdownGrace+15) * time.Second):
	}
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
