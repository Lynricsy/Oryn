// Package coord 是协调层（M9）：Space 与全局助手的协调对话、宿主工具、线程回报、orb 内 agent 间协作的 ctl 方法，
// 以及协调动作的审计记录。协调对话本身是 threads 表里的线程（kind = space | assistant），跑在内置 provider @host
// 的协调 orb 上（控制面宿主上受沙箱约束的 orynd coordinator-host）。
//
// 主人的决定：全局助手可以动任意工作线程；Space 协调者只能动本 Space 与 Space 所属项目的线程（spacescope.go）。
// 范围之内不设闸门，靠不可信内容包裹、来源头行与审计记录兜底；宿主工具的目标必须是工作线程（协调对话之间不能
// 互相操作，防止成环；Space 协调者之间只能经 send_message 的 space / replyTo 发消息，见 spacemsg.go），限速只作失控保护。orb 内 agent 不在这一决定之内：只能联系 thread.pull 范围内的线程（亲属、同项目、同 Space、挂载的关联项目；全自动 orb 上的只与亲属互通），
// 只能改自己线程的定时。
package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/boxes"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
	"github.com/Lynricsy/Oryn/internal/github"
	"github.com/Lynricsy/Oryn/internal/health"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/refs"
	"github.com/Lynricsy/Oryn/internal/rules"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/search"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// HostChecker 报告协调宿主是否可用（*coordhost.Host 实现）；不可用时返回带原因的错误。
type HostChecker interface {
	Check(ctx context.Context) error
}

// Config 是协调服务参数。
type Config struct {
	// Now 默认 time.Now（限速、回报、审计与进度图用）。
	Now func() time.Time
	// Watching 复用通知服务的在场判定；未接入时视为无人观看。
	Watching func(threadID string) bool
	// OpenInApp 向主人最近活跃的连接投递站内引用，返回是否已入队。
	OpenInApp func(ref, id string) bool
	// SpaceNotesChanged 在 Space 的任一份笔记写入后调用（推送 space_notes.changed）；可为 nil。
	SpaceNotesChanged func(spaceID string)
	// PostSystem 给主人发一条不属于任何线程的通知（notify.PostSystem）；可为 nil。
	PostSystem func(ctx context.Context, kind, title, body, link string) error
	// Model 是协调对话的默认模型（coordinator.model，"provider/id"；空 = omp 配置的默认模型）。
	Model string
	// PublicURL 用于线程链接（<public_url>/t/<id>）。
	PublicURL string
	// AfterFunc 默认 time.AfterFunc（M19 主线的静止定时器）；测试注入以手动触发。
	AfterFunc func(d time.Duration, f func()) (stop func())
	// MCPToken 是协调宿主 /mcp/ 路由的凭据（M19 D10，与 orbs.DefaultSetup.CoordinatorMCPToken 相同）：只放进全局助手的
	// AgentProfile；空 = 全局助手也用不了 MCP。
	MCPToken string
	// ResearchMCPToken 是后台研究的 /mcp/ 凭据（M26，与 orbs.DefaultSetup.CoordinatorResearchToken 相同）：只放进 MCP 运行
	// 里私有研究员的 AgentProfile；出站代理按它只放行研究可用的工具。
	ResearchMCPToken string
	// KeepWarm 是全局助手常驻检查的间隔（见 keepWarmLoop）；0 = 不做（测试默认，免得每套环境都建主线、起 agent）。
	KeepWarm time.Duration
}

// Scheduler 是定时服务（*schedule.Service 实现）。
type Scheduler interface {
	// Put：id 空 = 新建。
	Put(ctx context.Context, id string, in schedule.Input, createdBy string) (apigen.Schedule, error)
	PutForThread(ctx context.Context, threadID string, in schedule.Input, createdBy string) (apigen.Schedule, error)
	Get(ctx context.Context, id string) (apigen.Schedule, error)
	GetByThread(ctx context.Context, threadID string) (apigen.Schedule, error)
	Delete(ctx context.Context, id string) error
	SetEnabled(ctx context.Context, id string, enabled bool) (apigen.Schedule, error)
	List(ctx context.Context, f schedule.Filter) ([]apigen.Schedule, error)
	// BotArchived / BotUnarchived 暂停与恢复 Bot 的定时与它主线上的提醒（M44 D2；mainThreadID 空 = 没有主线）。
	BotArchived(ctx context.Context, botID, mainThreadID string) error
	BotUnarchived(ctx context.Context, botID, mainThreadID string) error
	// ScopeChanged 在线程或 Space 的归属变化后暂停 Space 协调者设在范围外线程上的定时。
	ScopeChanged(ctx context.Context)
	// CoordinatorSpaceOf 返回定义线程内定时的协调者所属的 Space（"" = 不是协调者设的）。
	CoordinatorSpaceOf(ctx context.Context, id string) (string, error)
}

// 错误码（REST 与宿主工具共用；工具结果的文本以错误码开头）。
const (
	CodeCoordinatorUnavailable = "coordinator_unavailable"
	CodeSpaceNotFound          = "space_not_found"
	CodeSpaceNameTaken         = "space_name_taken"
	CodeInvalid                = "invalid_request"
	CodeNotFound               = "not_found"
	CodeInvalidTarget          = "invalid_target"
	CodeRateLimited            = "rate_limited"
	CodeForbidden              = "forbidden"
	CodeInvalidSchedule        = "invalid_schedule"
	CodeThreadArchived         = "thread_archived"
	CodeTooLarge               = "too_large"
	// oryn 工具：没有这个操作 / 操作对助手关闭 / 结果是二进制
	CodeUnknownOp    = "unknown_op"
	CodeNotAvailable = "not_available"
	CodeBinaryResult = "binary_result"
)

// Error 是协调层的业务错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Coded 让 threads 把它映射成同码的线程错误（协调线程自愈时）。
func (e *Error) Coded() (code, message string) { return e.Code, e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Service 是协调服务。
type Service struct {
	cfg Config
	st  *store.Store
	// search 是对话全文搜索（search_history）
	search *search.Service
	th     *threads.Service
	orbs   *orbs.Service
	host   HostChecker
	sched  Scheduler
	lim    *limiter
	// lib / libHost 是全局助手文件库（M13，SetLibrary 设置）；nil 时文件工具与 orb 内 library.put 不可用。
	lib     *library.Service
	libHost LibraryHost
	// artifacts 是 M14 的 artifact 服务（SetArtifacts 设置）；nil 时 artifact 工具不可用。
	artifacts *artifacts.Service
	// mem / eng 是 M17 主人记忆与 M16 工程记忆（SetOwnerMemory 设置）；mem 为 nil 时全局助手不注入记忆段、没有记忆工具。
	mem OwnerMemory
	eng EngineeringMemory
	// home / envSecrets 是全局 omp 配置与 env 模式密钥（M19，SetAgentConfig 设置）。
	home       GlobalConfig
	envSecrets EnvSecrets
	// mcpAuth / mcpProjects 是 M43 的 MCP OAuth 凭据与项目配置根（SetMCPAuth 设置）；nil 时 OAuth 服务器按未授权、
	// 授权卡片不可用。
	mcpAuth     MCPAuth
	mcpProjects ProjectConfigHomes
	// wallet 取 Link spend request 的虚拟卡（SetWallet 设置）；nil 时 wallet_card 不可用。walletCards 是各对话取到过的
	// 卡号，用来拒绝把它带进别的工具（wallet.go）。
	wallet      Wallet
	walletCards walletGuard
	// patrol 收 Bot 自己提的建议（SetPatrol 设置，suggest.go）；nil 时 suggest_action 不可用。
	patrol Suggester
	// alipay 提供当前启用的支付宝客户端；停用时 alipay 组不出现（alipay.go）。
	alipay func() Alipay
	// models 是中央模型目录与内置子代理来源（SetModelCatalog 设置）；nil 时 list_models 返回 coordinator_unavailable。
	models ModelCatalog
	// refreshPolicy 以当前设置刷新协调宿主的出站策略（M19；orbs 为 nil 时为 nil，测试可替换）。
	refreshPolicy func(ctx context.Context, orbID string) error
	// machines 是 orb 与 Runner 的操作入口（M19，SetMachines 设置）；nil 时依赖它的助手工具回 coordinator_unavailable。
	machines Machines
	// comp 是助手的电脑的单飞锁与在途调用（M19 第二层）。
	comp computerState
	// screens 是助手电脑上按屏的桌面操作（M45，SetScreens 设置）；nil 时 Profile 借用不可用、Bot 归档不 park 屏。
	screens ComputerScreens
	// boxes 是 M23 的 box 入口（SetBoxes 设置）；nil 时 create_thread 的 box 参数回 coordinator_unavailable。
	boxes Boxes
	// research / topics 是 M26 的后台研究（SetResearch 设置）；nil 时研究员没有工具、orb 内 follow.add 不可用。
	research Research
	topics   Topics
	// todos 是项目待办（SetTodos 设置）；nil 时 orb 内 todo.* 与协调者的待办工具不可用。
	todos Todos
	// rules 是项目规矩（SetRules 设置）；nil 时 orb 内 rules.get 不可用。
	rules *rules.Service
	// todoDone 记各协调对话本回合完成的待办条数（spacetodos.go）。
	todoDone turnTodoDone
	// bots 是 M41 的 Bot 服务（SetBots 设置）；nil 时自管理工具不可用。
	bots *bots.Service
	// items 是 M49 的事项服务（缺省只读写库、不通知；server 用 SetWorkItems 换成接好了 WS 通知的那份）。
	items *workitems.Service
	// health 是主人的健康数据（M57，health.go）。
	health *health.Service
	// maker、characters 是制作角色与角色库（charactertools.go）；nil = 没有这组工具。
	maker      *charmaker.Maker
	characters *characters.Service
	// refs 是 M51 控制面引用的发现（SetRefs 设置）；nil 时 refs.list 回 coordinator_unavailable。
	refs *refs.Service
	// itemMailMu 保护事项通知的投递（item_mail.go）：同一时刻只有一个 flushItemMail，与应答落库互斥。
	itemMailMu sync.Mutex
	itemMail   itemMailState
	// ownerBlocked 让 Run 合并等待主线换代的提问和事项通知，只有被挡住时才安排短重查。
	ownerBlocked chan struct{}
	// mainPush 推送一条主线消息（M41 D3，SetMainPush 设置）；nil = 不推送。
	mainPush func(ctx context.Context, threadID, text string)
	// quotaMu 串行主动推送的配额计数与记账（M55）。
	quotaMu sync.Mutex
	// mains 是 Bot id → 主线状态（M44，mains.go；mu 保护）；mainBots 是主线 id → Bot id（Observer 回调据此识别主线，不读库）。
	mains    map[string]*botMain
	mainBots map[string]string
	// views 是全局助手视图的在途阻塞作答（M33，views.go）。
	views viewWaits
	// toolGroupLocks 是线程 id → *sync.Mutex：串行化同一对话的 load_tools（读、合并、存库与 set_host_tools 应答整条链路，
	// toolgroups.go）。Core 的宿主工具可并发，同一回合两次 load_tools 各自从旧值算整张表会互相覆盖。
	toolGroupLocks sync.Map
	// bootID / bootedAt 标识本次 orynd 进程（M40）：意图日志按 bootID 区分上次运行留下的 pending；回报按 bootedAt
	// 识别重启前已投出、没等到应答的登记。
	bootID   string
	bootedAt int64
	// redact 是意图摘要的脱敏函数（SetRedact 设置；nil 时只截断）。
	redact func(ctx context.Context, text string) (string, int)
	// readChat / readVault 是 Space 协调者读线程内容时按值脱敏的取值来源（SetReadSecrets 设置，redaction.go）。
	readChat  ThreadSecretSource
	readVault VaultSource
	// questionsChanged 广播某个对话的提问卡变了（questions.go，SetQuestionsChanged 设置）；nil = 不通知。
	questionsChanged func(threadID string)
	// ownerNotices 是提问卡与主动通知的去处（questions.go，SetOwnerNotices 设置）；nil = 不通知。
	ownerNotices OwnerNotices
	// attn 是 M48 现场聚合的变化通知（attention.go）。
	attn attentionState
	// titles 是主线回合标题的模型入口与在跑的生成者（turntitle.go）。
	titles turnTitleState

	ensureMu sync.Mutex
	// spareMu 串行化备用助手对话的认领与补充（spare.go）；spareKick 让常驻检查在认领后立即补一个新的。
	spareMu   sync.Mutex
	spareKick chan struct{}
	// spareStale 为真表示备用对话的 agent 起来之后模型配置又变了：不再认领，换一个新的。
	spareStale atomic.Bool
	// createMu 串行化 orb 内 thread.create 的「计数 + Create」（契约 C6.1）：并发请求不能都通过额度检查。
	createMu sync.Mutex
	// repMu 让「登记 + 投递」与回报处理互斥（契约 C3）；锁顺序 repMu → 线程锁。Observer 回调只取 mu。
	repMu sync.Mutex

	// mu 保护回报事件队列、事件序号、登记状态与待答问题摘要（Observer 回调持线程锁调用，只入队）。
	mu     sync.Mutex
	events []repEvent
	seq    uint64
	// armed 是本进程内写下的登记：代号 → 登记前的事件序号（序号不大于它的状态事件属于登记之前）；登记被消费或替换时删除。
	armed map[string]uint64
	// reported 是最近送出的终态回报（线程、对象、代号），回报之后的补充据此转达（repMu 保护）。
	reported []db.ThreadReport
	// recheck 是有非 tagged 登记、上次 RecoveredOutcomeMatch 为 !ok 的线程：条目入库后重查（契约 C1.7）。
	recheck map[string]bool
	// held 是做完了、等换人查结束再报的终态（登记代号 → 结局）；重启后没有，改从会话记录里找。
	held map[string]*heldTurn
	// reviews 是换人查（SetReviews 设置）。
	reviews Reviews
	// spaceMailDue 为真时可能有给 Space 协调对话的消息可投（spacemsg.go）；启动时与每分钟也置真。spaceSending 是对话 → 已投出、
	// 回合还没结束的那条，由 repMu 保护。
	spaceMailDue atomic.Bool
	spaceSending map[string]string
	// unread 是有回报等着读的协调对话，catching 是正在等会话记录追平的（reportphase.go）。
	unread, catching map[string]bool
	questions        map[string]string
	// recoverWait 是等下一次进入 working 时投恢复提示的助手对话（M40 recovery.go，mu 保护）。
	recoverWait map[string]bool
	// wdg 是看门狗的处置记录（M40 watchdog.go，mu 保护）。
	wdg  watchdogState
	wake chan struct{}
	// confirmers 是确认卡动作 → 主人批准后的执行函数（onConfirm 在 New 里登记，之后只读）。守门人卡（gate_review）不在这里：
	// 作答、挂出与过期由 gate.go 处理。
	confirmers map[string]confirmExec
	// confirmDue 是待答确认卡里最早的批准截止时刻（UTC 毫秒，0 = 没有带截止的卡）；每分钟的检查只在到点后才扫库。
	confirmDue atomic.Int64
	// keeper 是 M42 守门人的引擎、执行器、熔断计数与卡片队列锁（gate.go）。
	keeper gateKeeper
	// room 是 M46 群聊房间的调度引擎（SetRooms 设置；rooms.go）。
	room roomState
	// api 是进程内的 REST 调用入口（SetAPI 设置；oryn 工具用）。
	api API
	// mcpTools 是 MCP 工具清单与注解缓存（M42，SetMCPTools 设置为出站代理共用的那份；缺省是 New 里建的独立缓存）。
	mcpTools *orbs.MCPToolCache
	// sentConfirm（仅测试）在一条确认结果投递成功之后调用。
	sentConfirm func(threadID, text string)

	// afterReport（仅测试）在一次回报处理完之后调用。
	afterReport func(threadID string)
	// afterStartup（仅测试）在 Run 的启动步骤（过期、恢复确认卡与排队、意图中断、补投等）全部做完之后调用。
	afterStartup func()
	// afterEpisode（仅测试）在主线一段结束、调用 RefreshAgent 之前调用（reason 为 idle / turns）。
	afterEpisode func(threadID, reason string)
	// lateNoticed 表示已提醒过主人有迟到的收件（只由 retryInbox 读写，见 noticeLate）。
	lateNoticed bool
	// sentInbox（仅测试）在一条合并的收件消息投递成功、标记已投递之后调用。
	sentInbox func(mainID, text string)
	// sentItemMail（仅测试）在一条事项通知被主线接受、记为已投递之后调用。
	sentItemMail func(mainID, text string)
	// afterSend（仅测试）在 send_message 的 Deliver 成功返回之后、释放 repMu 之前调用。
	afterSend func()
	// sentReport（仅测试）在一条回报投递成功之后（持 repMu）或一条回话投递成功之后（不持锁）调用。
	sentReport func(reportTo, text string)
	// autoDeliver（仅测试）替换回报与恢复提示的投递入口（模拟 queue_full 与应答）；nil = threads.Service.Deliver。
	autoDeliver func(ctx context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error)
	// progress（仅测试）替换看门狗读的回合进度；nil = threads.Service.Progress。
	progress func(threadID string) (threads.Progress, bool)
	// afterQuotaCheck（仅测试）在 thread.create 的三项计数之后、Create 之前调用（仍持 createMu）。
	afterQuotaCheck func()
	// xferMax（仅测试）覆盖整文件传输的单文件上限；0 = transferMaxBytes。
	xferMax int64
}

// New 创建协调服务，并向 orbs 注册 orb 内的八个 ctl 方法。orbs 为 nil 时不注册（单测）。
func New(cfg Config, st *store.Store, th *threads.Service, o *orbs.Service, host HostChecker, sched Scheduler) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	s := &Service{
		cfg: cfg, st: st, search: search.New(st), th: th, orbs: o, host: host, sched: sched,
		lim: newLimiter(), questions: map[string]string{}, armed: map[string]uint64{}, spaceSending: map[string]string{}, recheck: map[string]bool{}, held: map[string]*heldTurn{},
		unread: map[string]bool{}, catching: map[string]bool{},
		wake: make(chan struct{}, 1), confirmers: map[string]confirmExec{}, spareKick: make(chan struct{}, 1),
		ownerBlocked: make(chan struct{}, 1),
		bootID:       ids.New("boot"), bootedAt: cfg.Now().UnixMilli(), mcpTools: orbs.NewMCPToolCache(),
		// 缺省的 Bot 服务只读写库、不通知；server 用 SetBots 换成接好了通知的那份
		bots:   bots.New(bots.Config{Now: cfg.Now}, st),
		items:  workitems.New(workitems.Config{Now: cfg.Now}, st),
		health: health.New(st, cfg.Now),
	}
	// 确认卡的执行函数（M19）：助手自己的定时删除，以及 oryn 的 confirm 类 REST 操作
	s.onConfirm(string(apigen.ActionDeleteSchedule), s.confirmDeleteSchedule)
	s.onConfirm(actionAPICall, s.confirmAPICall)
	// M41：自动回合里改自己的身份与技能；M44：自动回合里建、归档 Bot
	s.onConfirm(ToolUpdateProfile, s.confirmUpdateProfile)
	s.onConfirm(ToolWriteSkill, s.confirmWriteSkill)
	s.onConfirm(ToolCreateBot, s.confirmCreateBot)
	s.onConfirm(ToolArchiveBot, s.confirmArchiveBot)
	// M42：非主人回合里新建或修改定时
	s.onConfirm(string(apigen.ActionSetSchedule), s.confirmSetSchedule)
	s.initGateOryn()
	// M43：MCP 授权卡片（主人点「我已完成」时核对凭据已授权）
	s.onConfirm(ToolRequestMCPAuthorization, s.confirmMCPAuthorization)
	// M46：Bot 建房间、改成员（R2：不论回合来源一律出卡）
	s.onConfirm(ToolCreateRoom, s.confirmCreateRoom)
	s.onConfirm(ToolSetRoomMembers, s.confirmSetRoomMembers)
	// 支付宝付款（主人确认后才提交）
	s.onConfirm(ToolAlipayPay, s.confirmAlipayPay)
	// M49：自动回合里 force 关闭、取消主人建的事项、重开主人取消的事项
	s.onConfirm(actionUpdateItem, s.confirmUpdateItem)
	if o != nil {
		s.registerOrbMethods(o.HandleRequest)
		s.refreshPolicy = func(ctx context.Context, orbID string) error {
			_, err := o.CoordinatorSetup(ctx, orbID)
			return err
		}
	}
	// 主线 id 在构造时读出：Observer 回调（主线分段）不读库
	s.loadMainIDs(context.Background())
	return s
}

func (s *Service) nowMs() int64 { return s.cfg.Now().UnixMilli() }

// Host 返回可用性检查（API 的 GET coordinator 用）。
func (s *Service) Host() HostChecker { return s.host }

// Run 处理线程回报，并每天裁剪一次 90 天前的审计记录、每小时让超过 24 小时未答的确认卡过期、每分钟让过了批准截止的
// 确认卡过期，直到 ctx 结束。
// 启动时先把仍待答的确认卡放回各自的对话（线程服务的待答请求只在内存里）；配置了 KeepWarm 时另起常驻检查。
func (s *Service) Run(ctx context.Context) {
	if s.cfg.KeepWarm > 0 {
		go s.keepWarmLoop(ctx)
	}
	s.expireConfirmations(ctx)
	s.dropExpiredSealed(ctx)
	s.restoreConfirmations(ctx)
	s.restoreGateQueue(ctx)
	s.interruptIntents(ctx)
	s.requeueCutInbox(ctx)
	s.noticeRecovery(ctx)
	s.trimActions(ctx)
	s.trimIntents(ctx)
	s.trimReplyGrants(ctx)
	s.retryReports(ctx)
	s.resumeSpaceMessages(ctx)
	s.questionTick(ctx)
	s.restoreQuestionNotices(ctx)
	s.flushItemMail(ctx)
	s.resumeRooms(ctx)
	if s.afterStartup != nil {
		s.afterStartup()
	}
	trim := time.NewTicker(24 * time.Hour)
	defer trim.Stop()
	sweep := time.NewTicker(confirmSweepEvery)
	defer sweep.Stop()
	inbox := time.NewTicker(inboxRetryEvery)
	defer inbox.Stop()
	var retryOwner <-chan time.Time
	for {
		s.processReports(ctx)
		s.flushSpaceMessages(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			s.questionTick(ctx)
		case <-s.ownerBlocked:
			if retryOwner == nil {
				retryOwner = time.After(time.Second)
			}
		case <-retryOwner:
			retryOwner = nil
			s.questionTick(ctx)
			s.flushItemMail(ctx)
		case <-trim.C:
			s.trimActions(ctx)
			s.trimIntents(ctx)
			s.trimReplyGrants(ctx)
		case <-sweep.C:
			s.expireConfirmations(ctx)
			s.dropExpiredSealed(ctx)
		case <-inbox.C:
			s.expireDueConfirmations(ctx)
			s.retryInbox(ctx)
			s.retryReports(ctx)
			s.settleRestedReports(ctx)
			s.settleInterruptedSpaceMessages(ctx)
			s.spaceMailDue.Store(true)
			s.questionTick(ctx)
			s.flushItemMail(ctx)
			s.watchdog(ctx)
			s.roomSweep(ctx)
		}
	}
}

// KeepWarmEvery 是 orynd 用的常驻检查间隔：协调宿主子进程意外退出、被停下后最迟这么久拉回来。
const KeepWarmEvery = 30 * time.Second

// hostLiveness 由 *coordhost.Host 实现：启动时残留的协调 orb 处理完之前不唤醒（会撞上 recover 的停机）；
// 宿主在崩溃退避里（短时间内连续崩溃、它自己也不再拉起）时暂不唤醒。
type hostLiveness interface {
	Recovered() <-chan struct{}
	CrashLooping() bool
}

// keepWarmLoop 让全局助手常驻：协调宿主处理完启动残留后立即检查一次，之后每 cfg.KeepWarm 检查一次。
func (s *Service) keepWarmLoop(ctx context.Context) {
	if r, ok := s.host.(hostLiveness); ok {
		select {
		case <-ctx.Done():
			return
		case <-r.Recovered():
		}
	}
	t := time.NewTicker(s.cfg.KeepWarm)
	defer t.Stop()
	for {
		s.keepWarm(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.spareKick:
		}
	}
}

// keepWarm 在协调宿主可用时确保主 Bot 的主线存在、协调 orb 在运行、主线的 agent 已就绪（已就绪时什么也不做），并备好一个
// 备用助手对话（见 spare.go）。主线常驻后，助手的协调宿主子进程一直在；新对话认领备用对话，连自己的 agent 启动也省掉。
// 专职 Bot 的主线不常驻（M44：每个多一个 omp 进程），收到来料或主人打开时才启动，空闲按分段规则停下。
func (s *Service) keepWarm(ctx context.Context) {
	if s.checkHost(ctx) != nil {
		return
	}
	if r, ok := s.host.(hostLiveness); ok && r.CrashLooping() {
		return
	}
	main, err := s.EnsureMain(ctx, bots.PrimaryID)
	if err != nil {
		slog.Debug("coord: 常驻检查拿不到主线", "err", err)
		return
	}
	if err := s.th.KeepWarm(ctx, main.ID); err != nil && ctx.Err() == nil {
		slog.Debug("coord: 常驻检查唤醒主线失败", "thread", main.ID, "err", err)
	}
	s.ensureSpare(ctx)
}

// actionRetention 是 coord_actions 的保留期。
const actionRetention = 90 * 24 * time.Hour

func (s *Service) trimActions(ctx context.Context) {
	if err := s.st.Q.TrimCoordActions(ctx, s.cfg.Now().Add(-actionRetention).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("coord: 裁剪操作记录失败", "err", err)
	}
}

// EnsureOrb 返回协调 orb（单飞）：已有则直接返回，否则先确认协调宿主可用再创建。实现 threads.Coordinator。
func (s *Service) EnsureOrb(ctx context.Context) (string, error) {
	s.ensureMu.Lock()
	defer s.ensureMu.Unlock()
	o, err := s.st.Q.GetCoordinatorOrb(ctx)
	if err == nil {
		return o.ID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err := s.checkHost(ctx); err != nil {
		return "", err
	}
	if s.orbs == nil {
		return "", errf(CodeCoordinatorUnavailable, "orb service is not configured")
	}
	created, err := s.orbs.Create(ctx, orbs.CreateParams{Coordinator: true})
	if err != nil {
		if errors.Is(err, orbs.ErrNoProvider) {
			return "", errf(CodeCoordinatorUnavailable, "%s", err.Error())
		}
		return "", err
	}
	slog.Info("coord: 已创建协调 orb", "orb", created.ID)
	return created.ID, nil
}

// checkHost 调用 HostChecker；不可用时返回 coordinator_unavailable（message 是具体原因）。
func (s *Service) checkHost(ctx context.Context) error {
	if s.host == nil {
		return errf(CodeCoordinatorUnavailable, "coordinator host is not configured")
	}
	if err := s.host.Check(ctx); err != nil {
		msg := strings.TrimPrefix(err.Error(), CodeCoordinatorUnavailable+": ")
		return errf(CodeCoordinatorUnavailable, "%s", msg)
	}
	return nil
}

// ---- 审计 ----

// audit 写一行协调动作记录（无论成败）。summary 截到 500 字符；err 为 nil 表示成功。
func (s *Service) audit(ctx context.Context, actorKind, actorThread string, owner bool, action, target, scheduleID, summary string, err error) {
	origin := string(apigen.OriginAuto)
	if owner {
		origin = string(apigen.OriginOwner)
	}
	row := db.InsertCoordActionParams{
		ID: ids.New("cac"), Ts: s.nowMs(), ActorKind: actorKind, Origin: origin, Action: action,
		Summary: truncRunes(summary, 500), Ok: err == nil,
	}
	if actorThread != "" {
		row.ActorThreadID = &actorThread
	}
	if target != "" {
		row.TargetThreadID = &target
	}
	if scheduleID != "" {
		row.ScheduleID = &scheduleID
	}
	if err != nil {
		code := errCode(err)
		row.Error = &code
	}
	if e := s.st.Q.InsertCoordAction(context.WithoutCancel(ctx), row); e != nil {
		slog.Warn("coord: 写入操作记录失败", "action", action, "err", e)
	}
}

// Actions 返回操作记录（新的在前）；threadID 非空时只要它作为发起方或目标的记录。limit 1–200，缺省 50。
func (s *Service) Actions(ctx context.Context, threadID string, limit int) ([]apigen.AutomationAction, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	p := db.ListCoordActionsParams{Limit: int64(limit)}
	if threadID != "" {
		p.ThreadID = &threadID
	}
	rows, err := s.st.Q.ListCoordActions(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.AutomationAction, 0, len(rows))
	for _, r := range rows {
		out = append(out, apigen.AutomationAction{
			ID: r.ID, TS: r.Ts, ActorKind: apigen.AutomationActionActorKind(r.ActorKind), ActorThreadID: r.ActorThreadID,
			Origin: apigen.AutomationActionOrigin(r.Origin), Action: apigen.AutomationActionAction(r.Action),
			TargetThreadID: r.TargetThreadID, ScheduleID: r.ScheduleID, Summary: r.Summary, Ok: r.Ok, Error: r.Error,
		})
	}
	return out, nil
}

// errCode 取错误码：本包、threads、schedule 的业务错误取其 Code，其余为 internal_error。
func errCode(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	var te *threads.Error
	if errors.As(err, &te) {
		return te.Code
	}
	var se *schedule.Error
	if errors.As(err, &se) {
		return se.Code
	}
	var le *link.CtlError
	if errors.As(err, &le) {
		return le.Code
	}
	var ge *github.Error
	if errors.As(err, &ge) {
		return ge.Code
	}
	var be *boxes.Error
	if errors.As(err, &be) {
		return be.Code
	}
	if oe, ok := artifacts.AsOpError(err); ok {
		return oe.Code
	}
	if code := orbErrCode(err); code != "" {
		return code
	}
	return "internal_error"
}

// orbErrCode 把 orbs 的哨兵错误与 fs.ErrNotExist 映射成工具错误码；不认识的返回空串。
func orbErrCode(err error) string {
	switch {
	case errors.Is(err, orbs.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return CodeNotFound
	case errors.Is(err, orbs.ErrInvalidState):
		return "invalid_state"
	case errors.Is(err, orbs.ErrRunnerOffline):
		return "runner_offline"
	case errors.Is(err, orbs.ErrBoxStopped):
		return threads.CodeBoxStopped
	case errors.Is(err, orbs.ErrOrbLost):
		return threads.CodeOrbLost
	case errors.Is(err, orbs.ErrRunnerUnsupported):
		return threads.CodeRunnerUnsupported
	case errors.Is(err, orbs.ErrOrbNotReady):
		return "orb_not_ready"
	case errors.Is(err, orbs.ErrOrbGone):
		return "orb_gone"
	case errors.Is(err, orbs.ErrOrbdOutdated):
		return "orbd_outdated"
	}
	return ""
}

// errMessage 是错误的人类可读部分（去掉与码重复的前缀）。
func errMessage(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Message
	}
	var te *threads.Error
	if errors.As(err, &te) {
		return te.Message
	}
	var se *schedule.Error
	if errors.As(err, &se) {
		return se.Message
	}
	var le *link.CtlError
	if errors.As(err, &le) {
		return le.Message
	}
	var ge *github.Error
	if errors.As(err, &ge) {
		return ge.Message
	}
	var be *boxes.Error
	if errors.As(err, &be) {
		return be.Message
	}
	if oe, ok := artifacts.AsOpError(err); ok {
		return oe.Message
	}
	if orbErrCode(err) != "" {
		// orbs 的错误文本带 "orbs: " 前缀
		return strings.TrimPrefix(err.Error(), "orbs: ")
	}
	return err.Error()
}

// truncRunes 把 s 截到至多 n 个字符。
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// threadURL 是线程在 Web 上的地址。
func (s *Service) threadURL(id string) string {
	return strings.TrimSuffix(s.cfg.PublicURL, "/") + "/t/" + id
}

// jsonText 把 v 编成紧凑 JSON 文本。
func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
