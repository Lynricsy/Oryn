// Package threads 是控制面的线程服务（计划 C4、D、H4.3、H4.5）：线程创建与 fork、
// orb 上 agent 的启动、omp 命令路由、实时缓冲与状态推导、未读、条目入库与派生写入、blob 拉取。
//
// 并发约定：
//   - 每个线程一把锁（thread.mu），保护该线程的内存状态；对 Sink 的回调都在持有该锁时发出，
//     因此同一线程的快照、条目、帧在订阅者看来严格有序。
//   - 锁顺序：thread.mu → Service.mu；持有 thread.mu 时不得调用 Orbs 的方法或 ctl.Call，
//     也不得在 store.Tx 回调里获取 thread.mu。
package threads

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// Sink 接收线程服务产生的实时事件（由 internal/realtime 的 hub 实现）。
// 回调在持有线程锁时同步调用，实现方必须只做入队，不得回调 Service。
type Sink interface {
	// IndexUpsert / IndexRemove 对应 index.patch。
	IndexUpsert(t apigen.Thread)
	IndexRemove(threadID string)
	// Entries 是新入库（或内容变化）的条目，已按 ≤200 条分批。
	Entries(threadID string, entries []Entry, leafEntryID *string, lastSeq int64)
	// Frame 是实时 omp 帧（response 以外）。
	Frame(threadID string, frame json.RawMessage)
	UIResolved(threadID, requestID string)
	// LiveReset 丢弃客户端的实时叠加层；processEnded 为真表示 agent 进程已结束（其后台任务与子 agent 随之结束），
	// 为假表示同一进程丢帧（客户端应重取 get_subagents / get_jobs）。
	LiveReset(threadID string, processEnded bool)
	// TranscriptReset 表示线程转录被重写（旧条目被删除 / 改写）：客户端须丢弃缓存并以新版本重新订阅。
	TranscriptReset(threadID string, transcriptRev int64)
	// PlanResolved 表示计划提案已被成功处理：所有客户端清除 planProposal。
	PlanResolved(threadID string)
	// Waiting 是线程里受理了、还没写给 agent 的消息（快照 agent.waiting 的增量）。
	Waiting(threadID string, waiting []apigen.WaitingMessage)
	// AgentStatus 表示线程 agent 的进程状态变了（快照 agent.status 的增量）。
	AgentStatus(threadID string, status apigen.AgentStatus)
	// Turn 表示线程当前的回合变了（快照 agent.turn 的增量）；nil 表示没有回合在跑。
	Turn(threadID string, turn *apigen.RunningTurn)
	Orb(o apigen.Orb)
	// TermOutput 是 terminal_output 帧（热路径，未持线程锁）：只发给开启了 term.watch 的连接，可丢弃。
	TermOutput(threadID string, frame json.RawMessage)
	// TermLagged 表示 orbd 丢弃过该线程的终端输出（terminal.gap）：观看终端的连接须重同步。
	TermLagged(threadID string)
	// TermResized 表示某个连接的 terminal_resize 已入队：广播给该线程全部订阅者。
	TermResized(threadID, terminalID string, cols, rows int)
}

// Config 是线程服务参数。
type Config struct {
	// DataDir 是控制面数据目录；blob 存于 <DataDir>/blobs/<前 2 位>/<sha256>。
	DataDir string
	// WakeOnFocus 对应 idle.wake_on_focus。
	WakeOnFocus bool
	// AgentStartTimeout 是 agent.start 的应答超时（默认 60s）。
	AgentStartTimeout time.Duration
	// CallTimeout 是内部 omp 命令（fork_from 等）的超时（默认 2 分钟，含唤醒时间）。
	CallTimeout time.Duration
	// ProvisionTimeout 是带附件的消息等待 orb 与 agent 就绪的上限（默认 30 分钟）。
	ProvisionTimeout time.Duration
	// PortalURLTemplate 返回线程的 portal 地址模板（短码已代入、保留 `{port}`）；返回空串或为 nil 时
	// Thread.portalUrlTemplate 省略（未配置 portal_domain）。
	PortalURLTemplate func(threadID string) string
	// Memory 决定 agent.start 是否启用内置记忆（M16）；nil = 不启用。
	Memory MemoryStarter
	// Projects 是项目级 omp 配置（M21：runner 线程的项目层随 agent.start 交付）；nil = 不交付。
	Projects orbs.ProjectConfigs
	// BoxThreadsChanged 在 box 的 orb 上建、共用 fork、删线程之后调用（M23：box 页的活动流与用量图都数线程，而在已经
	// ready 的 orb 上增删线程不产生任何 orb 事件）；nil = 不通知。
	BoxThreadsChanged func()
	// ThreadRetired 在线程归档（deleted=false）或删除（deleted=true）之后调用（M30：销毁它名下的沙箱）；nil = 不通知。
	ThreadRetired func(threadID string, deleted bool)
	// SpaceMoved 在线程加入、移出或换 Space 并提交之后调用（不持线程锁）；nil = 不通知。
	SpaceMoved func(ctx context.Context)
	// ProjectTodosChanged 在线程交付使关联的项目待办自动完成之后调用，参数是待办所属项目；nil = 不通知。
	ProjectTodosChanged func(projectID string)
	// Billing 取一台 orb 在 at 时刻（毫秒）发出的一次模型请求的计费方式；nil = 都判断不了。
	Billing func(orbID, provider, model string, at int64) billing.Mode
	// RecoveryQuota 为 nil 时不登记、不查额度、不展示恢复记录。与用户的线程定时、崩溃续跑无关。
	RecoveryQuota *quota.Service
	// Swap 是 orb 热换的安全边界（M37，orynd.yaml swap 段）。
	Swap SwapConfig
}

// DeliveredAttachment 是已投递到 orb 的附件（Path 为 orb 内绝对路径）。
type DeliveredAttachment struct {
	ID, Name, Mime, Path string
	Size                 int64
}

// Attachments 是消息附件服务（internal/attachments 实现，M3 计划 5.3）。
type Attachments interface {
	// Check 在新建线程前预检附件（存在、未绑定、数量与去重），避免白建 orb。
	Check(ctx context.Context, ids []string) error
	// BindTx 在建线程的事务里把附件绑定到新线程。
	BindTx(ctx context.Context, q *db.Queries, threadID string, ids []string) error
	// Deliver 绑定附件并确保它们都在 orb 内（orb 须已可用，不唤醒）。实现自行限定时限（随附件总字节伸缩），
	// 超时视为投递失败，避免线程永远不静止。
	Deliver(ctx context.Context, orbID, threadID string, ids []string) ([]DeliveredAttachment, error)
	// Restore 把以前投递到另一台 orb 的附件按原来的路径（dir = 所在的线程目录）放进这台；不绑定，也不看 orb 状态，已删除的跳过。
	Restore(ctx context.Context, orbID, dir, id string) error
	// Revoke 删除 orb 内的投递副本（不唤醒），附件本身不动；返回空才算都删掉了。
	Revoke(ctx context.Context, orbID, threadID string, ids []string) error
	// DeleteThread 删除线程的全部附件（线程行删除之前调用）。
	DeleteThread(ctx context.Context, threadID string) error
}

// Service 是线程服务。
type Service struct {
	heldAnswers atomic.Pointer[heldQueue]
	results     atomic.Pointer[resultWorker]
	// arrivals 记着找一次投递时读到了哪里（见 arrival.go）。
	arrivalMu sync.Mutex
	arrivals  map[string]*arrivalScan
	// resizeNotify 通知主人有新的换配置申请（SetResizeNotify）。
	resizeNotify func(ctx context.Context, threadID, body string)
	// sendOutcomes 告诉不看网页的发送方消息的结局（SetSendOutcomes）；outcomes 是等着合成一次的，由 outcomeMu 保护。
	sendOutcomes func(ctx context.Context, en bool, batch []SendOutcome)
	outcomeMu    sync.Mutex
	outcomes     []SendOutcome
	// resizing 是本进程正在执行的换配置申请（id → struct{}），巡检不重复执行。
	resizing sync.Map
	// restoring 是本进程正在恢复原配置的 orb（id → struct{}），热换要等它。
	restoring sync.Map
	// hookAgentStream 见 HookAgentStream。
	hookAgentStream atomic.Pointer[func(link uint64)]
	// rewrote 供测试在就绪流程重写完一条消息时改变外部状态；nil = 不通知。
	rewrote func(key string)
	// swapWaitsResize 供测试得知热换停下等配置调整；nil = 不通知。
	swapWaitsResize  func(orbID string)
	cfg              Config
	st               *store.Store
	orbs             Orbs
	sink             atomic.Pointer[sinkBox]
	obs              atomic.Pointer[observerList]
	recoveryWake     chan struct{}
	runtimeQuota     atomic.Pointer[quota.Service]
	recoveryOff      atomic.Bool
	recoveryCards    atomic.Bool
	recoverySettings sync.Mutex
	recoveryVersions sync.Map // threadID → 已通知的登记版本，防止每条普通消息都触发收尾
	recoveryWaits    sync.Map // threadID → 正在等环境的领取；停止、换代时及时让出唤醒名额
	// Presence 由实时连接更新，通知服务与其他在场判定共用。
	Presence Presence
	// obsMu 串行化 AddObserver。
	obsMu sync.Mutex
	// coord 是协调服务（M9，SetCoordinator 在服务对外可用之前设置；nil = 不支持协调线程）。
	coord Coordinator
	// attach 由 SetAttachments 在服务对外可用之前设置；nil = 不支持附件。
	attach Attachments
	// sessionFiles 是会话附属文件的留存（nil = 不写回）。
	sessionFiles SessionFiles
	// links 解析建线程时的关联仓库挂载（M53，SetLinks；nil = 新线程不挂关联仓库）。
	links LinkResolver
	// veil 遮检查对话里的密钥，见 veil.go。
	veil veil
	// profiles 是浏览器 Profile 服务（M8；nil = 不支持）。
	profiles Profiles
	// handOver 在热换改绑时移交 Profile 与桌面出口（M37，SetHandOver；nil = 改绑只执行线程事务）。
	handOver ProfileHandOver
	// reclaimer 是工作区回收的钩子（M39，SetReclaimer；nil = 不回收）：用户活动取消回收、线程删除后
	// 释放没人引用的归档、Orb.reclaimAt。
	reclaimer Reclaimer
	// wsa 是工作区归档服务（M39 恢复，SetWorkspaceArchives；nil = 不支持，线程无 orb 时一律 no_orb）。
	wsa WorkspaceArchives
	// lib 是全局助手文件库（M13，SetLibrary 在服务对外可用之前设置；nil = 助手对话不接受 orynFiles）。
	lib LibraryFiles
	// runnerAgent 是 runner 线程的 SSH 身份与项目层附加交付（M21，SetRunnerAgent 在服务对外可用之前设置；nil = 不支持）。
	runnerAgent RunnerAgent
	// cfgSync 是 /omfg 回写（M12.2，SetConfigSync 在服务对外可用之前设置；nil = 不回写）；cfgSyncTimeout 是一次回写的上限。
	cfgSync        ConfigSync
	cfgSyncTimeout time.Duration
	// cfgSchema 是 omp 设置 schema（M13 6.3，SetConfigSchema 在服务对外可用之前设置；nil = 未知，键变化按需重启处理）。
	cfgSchema ConfigSchema
	// gh 解析自动化线程的 GitHub 身份（M14，SetGitHub 在服务对外可用之前设置；nil = 一律 user）。
	gh GitHub
	// chatSecrets 解析消息里的 @s:<id> 并给出要向 Core 注册的对话密钥（SetChatSecrets 在服务对外可用之前设置；nil = 不注册）。
	chatSecrets ChatSecrets

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	// goMu 保护 closing：Close 开始后 go_ 不再登记新任务。否则链路协程收到帧时
	// 调 wg.Add，会与 Close 里的 wg.Wait 并发（WaitGroup 不允许计数归零后 Add 与 Wait 并发）。
	// stateRetry 是补写线程状态的间隔（stateRetryEvery；测试调短）。
	stateRetry time.Duration

	goMu    sync.Mutex
	closing bool

	loadMu  sync.Mutex // 加载线程（get）逐个进行；先于 mu 与线程锁取得
	mu      sync.Mutex
	threads map[string]*thread
	// resetOwed 是 entries.reset 没能落库、还欠着补做的会话文件（见 onReset）；按线程 id 记，线程没载入也记得下。
	resetOwed map[entryFile]bool
	orbStates map[string]orbCache
	touched   map[string]time.Time  // orb → 上次 TouchAgent（节流）
	userTouch map[string]time.Time  // orb → 上次 TouchUser（节流）
	blobs     map[string]*blobFetch // sha256 → 在途的 blob.fetch
	// blobMu 串行化 blob 文件的发布（rename + 登记）与回收（删行 + 删文件），见 blobgc.go。
	blobMu sync.Mutex
	// blobBudget 是同时接收中的 blob 字节预算。
	blobBudget *byteBudget
	// activity 是 working 线程的当前活动（最近一次工具调用的意图，见 activity.go）；只在内存中，不落库。
	activity map[string]string
	// checkedBy 是正在查某条线程的隐藏对话（被查的线程 id → 它），见 review.go。
	checkedBy map[string]string
	// reviewAnswered 收主人对审查提问的应答（见 hostui.go）。
	reviewAnswered func(ctx context.Context, threadID string, resp json.RawMessage)
	// subagents 是各线程尚未结束的子 agent（Thread.subagents，见 subagents.go）；只在内存中，不落库。
	subagents map[string][]rosterEntry
	// agentFail 是 failed 线程（agent 没能启动）的失败原因（Thread.error 的 agent_failed）；只在内存中，与 thread.failed 同生同灭。
	agentFail map[string]string
	// agentCrash 是回合被 agent 崩溃打断、没有自动续跑的线程的 Thread.error（agent_crashed）；只在内存中，与 Live.crashed 同生同灭。
	agentCrash map[string]*apigen.ThreadError
	// swapRunning 是正在推进的搬迁（swap_ops.id；runSwap 单飞）。
	swapRunning map[string]bool

	nextID atomic.Uint64
	// turnPrefix / nextTurn 编控制面自己的回合标识（旧 Core，见 runturn.go）；前缀每个进程不同，重启前的标识不会撞上。
	turnPrefix string
	nextTurn   atomic.Uint64
	// cmdIDPrefix 见 newCmdIDPrefix。
	cmdIDPrefix string
	// recallWait 见 defaultRecallWait；beforeNote 是用例的暂停点：消息通过了最后一次检查、还没落盘写出（持有 t.mu）。
	recallWait time.Duration
	// answerWait 见 defaultAnswerWait。
	answerWait time.Duration
	// sendCheck 见 defaultSendCheck。
	sendCheck time.Duration
	// startCheck 见 defaultStartCheck。
	startCheck time.Duration
	beforeNote func()

	events eventQueue

	// wakeFocus 是运行时覆盖的 idle.wake_on_focus（SetWakeOnFocus；nil = 用 cfg.WakeOnFocus）。
	wakeFocus atomic.Pointer[bool]

	// afterIngestCommit（仅测试）在条目入库事务提交后、内存状态更新前调用。
	afterIngestCommit func()
	// afterSpacePrecheck（仅测试）在 Create / Patch 的 Space 预检之后、写引用的事务之前调用（契约 C4）。
	afterSpacePrecheck func()
}

// SetWakeOnFocus 在运行时换掉 idle.wake_on_focus（控制面运维参数，见 internal/opsconf）；下一次聚焦线程时生效。
func (s *Service) SetWakeOnFocus(v bool) { s.wakeFocus.Store(&v) }

// wakeOnFocus 返回当前生效的 idle.wake_on_focus。
func (s *Service) wakeOnFocus() bool {
	if p := s.wakeFocus.Load(); p != nil {
		return *p
	}
	return s.cfg.WakeOnFocus
}

// orbCache 是 orb 状态缓存；seq 为得出该状态的 orb_events.id，用于丢弃乱序到达的过时事件（CP9）。
type orbCache struct {
	state string
	seq   int64
	// maintenance：state 为 failed 且失败发生在回收的维护唤醒里（失败事件的 detail.maintenance）
	maintenance bool
}

// blobFetch 是一次在途的 blob.fetch：只接受该 orb 为它打开的 blob 流（M5）。
type blobFetch struct {
	orbID     string
	done      chan struct{}
	closeOnce sync.Once
	claimed   bool // 已有 blob 流在接收（由 Service.mu 保护）
}

func (f *blobFetch) closeDone() { f.closeOnce.Do(func() { close(f.done) }) }

type sinkBox struct{ Sink }

// nopSink 在未设置 Sink 时丢弃事件。
type nopSink struct{}

func (nopSink) IndexUpsert(apigen.Thread)               {}
func (nopSink) IndexRemove(string)                      {}
func (nopSink) Entries(string, []Entry, *string, int64) {}
func (nopSink) Frame(string, json.RawMessage)           {}
func (nopSink) UIResolved(string, string)               {}
func (nopSink) LiveReset(string, bool)                  {}
func (nopSink) TranscriptReset(string, int64)           {}
func (nopSink) PlanResolved(string)                     {}
func (nopSink) Waiting(string, []apigen.WaitingMessage) {}
func (nopSink) AgentStatus(string, apigen.AgentStatus)  {}
func (nopSink) Turn(string, *apigen.RunningTurn)        {}
func (nopSink) Orb(apigen.Orb)                          {}
func (nopSink) TermOutput(string, json.RawMessage)      {}
func (nopSink) TermLagged(string)                       {}
func (nopSink) TermResized(string, string, int, int)    {}

// New 创建线程服务并向 orbs 注册 entries.* / agent.* 处理器、agent 与 blob 流处理器、事件订阅与空闲判定。
func New(cfg Config, st *store.Store, orbs Orbs) *Service {
	if cfg.AgentStartTimeout <= 0 {
		cfg.AgentStartTimeout = 60 * time.Second
	}
	if cfg.CallTimeout <= 0 {
		cfg.CallTimeout = 2 * time.Minute
	}
	if cfg.ProvisionTimeout <= 0 {
		cfg.ProvisionTimeout = 30 * time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		cfg: cfg, st: st, orbs: orbs, ctx: ctx, cancel: cancel,
		recoveryWake: make(chan struct{}, 1),
		turnPrefix:   "cp-" + rand.Text()[:8] + "-",
		cmdIDPrefix:  newCmdIDPrefix(),
		recallWait:   defaultRecallWait,
		sendCheck:    defaultSendCheck,
		startCheck:   defaultStartCheck,
		answerWait:   defaultAnswerWait,
		stateRetry:   stateRetryEvery,
		threads:      map[string]*thread{},
		resetOwed:    map[entryFile]bool{},
		orbStates:    map[string]orbCache{},
		touched:      map[string]time.Time{},
		userTouch:    map[string]time.Time{},
		blobs:        map[string]*blobFetch{},
		activity:     map[string]string{},
		checkedBy:    map[string]string{},
		subagents:    map[string][]rosterEntry{},
		agentFail:    map[string]string{},
		agentCrash:   map[string]*apigen.ThreadError{},
		swapRunning:  map[string]bool{},
	}
	s.blobBudget = newByteBudget(maxBlobInflightBytes)
	s.sink.Store(&sinkBox{nopSink{}})
	s.obs.Store(&observerList{})
	s.events.init()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.events.run(ctx, s.handleOrbEvent)
	}()

	orbs.HandleRequest("entries.cursors", s.onCursors)
	orbs.HandleRequest("entries.append", s.onAppend)
	orbs.HandleNotify("entries.reset", s.onReset)
	orbs.HandleNotify("entries.reset_done", s.onResetDone)
	orbs.HandleNotify("agent.status", s.onAgentStatus)
	orbs.HandleNotify(string(apigen.MethodSetupLog), s.onCoordPrepareLog)
	orbs.HandleNotify(string(apigen.MethodTerminalGap), s.onTerminalGap)
	orbs.HandleStream("agent", s.onAgentStream)
	orbs.HandleStream("blob", s.onBlobStream)
	orbs.Subscribe(func(ev OrbEvent) { s.events.push(ev) })
	// orbs 的闸门用于空闲冻结 / 停机与冻结前的 Profile 保存：空闲压缩计划在其中推迟冻结（热换直接用 TryQuiesce）。
	orbs.SetQuiescence(s.TryQuiesceIdle)
	// 控制面重启：续作未完成的 fork（快照 / 建 orb 阶段没有 orb 事件会驱动它们）
	s.go_(s.recoverForks)
	if cfg.DataDir != "" {
		s.go_(s.runBlobGC)
	}
	return s
}

// SetSink 设置实时事件接收方（realtime hub）。
func (s *Service) SetSink(k Sink) { s.sink.Store(&sinkBox{k}) }

// SetAttachments 设置附件服务；须在 orb link 接入与 API 对外服务之前调用。
func (s *Service) SetAttachments(a Attachments) { s.attach = a }

// RunnerAgent 是 runner 线程 agent.start 的附加交付与 SSH 身份（M21，由 server 组装 sshgw / orbs / 分享前密钥扫描的来源）。
type RunnerAgent interface {
	// ProjectSSH 返回线程项目层里合成的 ssh.json（该线程可用的本项目主机）；nil = 没有。
	ProjectSSH(ctx context.Context, threadID string) ([]byte, error)
	// KnownSecrets 返回无密钥投递校验用的已知密钥（名 → 明文；密钥库全部值 + SSH 密码登录主机的密码）。
	KnownSecrets(ctx context.Context) (map[string]string, error)
	// NoteWithheld 把线程项目层里被扣下的文件写进 runner orb 的事件备注（清单不变时不重复写）。
	NoteWithheld(ctx context.Context, orbID, threadID string, withheld []agentcfg.Withheld)
	// RegisterThreadKey 登记 runner 线程的 SSH 公钥（agent.start 结果的 sshPublicKey）；同一线程的旧公钥随之失效。
	RegisterThreadKey(threadID, orbID, authorizedKey string) error
	// DropThreadKey 注销线程的 SSH 公钥。
	DropThreadKey(threadID string)
	// DropOrbKeys 注销一台 runner 上全部线程的 SSH 公钥。
	DropOrbKeys(orbID string)
}

// SetRunnerAgent 设置 runner 线程的 SSH 身份与项目层附加交付（M21）；须在 orb link 接入之前调用。
func (s *Service) SetRunnerAgent(r RunnerAgent) { s.runnerAgent = r }

// SetProfiles 设置浏览器 Profile 服务（M8）；须在 API 对外服务之前调用。未设置时建线程不能指定 Profile。
func (s *Service) SetProfiles(p Profiles) { s.profiles = p }

// LinkResolver 把建线程时的关联仓库选择解析成挂载清单（M53，internal/links.Service 实现）。错误带 Coded()
// （invalid、not_found 等），Create 原样映射成线程错误。
type LinkResolver interface {
	// Resolve 按项目 id 选：sel == nil → 项目里 autoMount 且可用的关联；否则逐个须是可用的关联。
	Resolve(ctx context.Context, projectID string, sel *[]string) ([]orbs.LinkedMount, error)
	// ResolveNames 同 Resolve，按挂载名选（orb 内派线程）。
	ResolveNames(ctx context.Context, projectID string, names *[]string) ([]orbs.LinkedMount, error)
}

// SetLinks 设置项目关联服务（M53）；须在服务对外可用之前调用。未设置时新线程不挂关联仓库。
func (s *Service) SetLinks(l LinkResolver) { s.links = l }

// SetAfterSpacePrecheck 设置 Create / Patch 在 Space 预检之后、写引用的事务之前调用的钩子（仅测试：其它包的回归测试
// 在这里同步执行完整的 DeleteSpace，契约 C4）。须在服务对外可用之前调用。
func (s *Service) SetAfterSpacePrecheck(fn func()) { s.afterSpacePrecheck = fn }

// GitHub 给线程服务解析全自动线程的 GitHub 身份（M14 / M15）。
type GitHub interface {
	// ResolveAutomationSlot 返回身份槽位；note 非空时是 Agent 账号不可用、回退到我的账号的提示（Q6）。
	ResolveAutomationSlot(ctx context.Context, untrusted bool) (slot, note string, err error)
}

// SetGitHub 设置 GitHub 集成（M14）；须在服务对外可用之前调用。
func (s *Service) SetGitHub(g GitHub) { s.gh = g }

func (s *Service) out() Sink { return s.sink.Load().Sink }

// Close 停止后台任务。之后再调 go_ 的任务直接丢弃（ctx 已取消，启动了也做不了事）。
func (s *Service) Close() {
	s.goMu.Lock()
	s.closing = true
	s.goMu.Unlock()
	s.cancel()
	s.wg.Wait()
}

func (s *Service) now() int64 { return time.Now().UnixMilli() }

// go_ 在服务生命周期内启动后台任务；Close 开始后不再启动，返回 false。
func (s *Service) go_(fn func(ctx context.Context)) bool {
	s.goMu.Lock()
	defer s.goMu.Unlock()
	if s.closing {
		return false
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn(s.ctx)
	}()
	return true
}

// thread 是单个线程的内存状态。
type thread struct {
	id         string
	sessionDir string
	// kind 是线程种类（work / space / assistant，创建后不变）。
	kind string
	// main 为真表示全局助手的主线对话（threads.main，M19；创建后不变）。
	main bool
	// chatUnregister 是待写给 agent 的 oryn_unregister_secret（对话密钥已删除、当时 agent 流不在；内存里，按 t.mu）。
	chatUnregister []string
	// chatValues 是本进程给这个线程的 agent 注册过的对话密钥值（去重；内存里，按 t.mu）：主人覆盖或删除密钥之后，
	// Core 在收到下一次注册 / 注销之前仍会还原旧值，HoldsChatSecret 据此也认得旧值。
	chatValues []string
	// research 是研究员对话的角色（threads.research，M26："web" / "private"，其余为空；创建后不变）。
	research string
	// cwd 是 runner 线程的工作目录（threads.cwd，创建后不变；空 = orb 线程，由 orbd 决定）。
	cwd string
	// parent 是父线程 id（threads.parent_thread_id，创建后不变；空 = 无父线程）。父线程被删后库里置空，
	// 这里可能残留旧 id，publishParent 读不到行时不推送。
	parent string
	// originBot 是派出这条线程的 Bot（threads.origin_bot_id，M48，创建后不变；空 = 没有 Bot 来源）。
	originBot string
	// agentRole / appendSystemPrompt / allowedTools 是按 subagent 配置启动工作线程时的持久化配置（创建后不变）。
	agentRole          string
	appendSystemPrompt string
	allowedTools       []string
	// veiled 是检查对话遮密钥用的实时流状态（veil.go，创建后不变）；普通线程为 nil。
	veiled *redact.Frames
	// 检查已取消，只收用量，不再显示流式回复或保存迟到的结论。
	drainingCheck atomic.Bool

	mu sync.Mutex
	// hidden 为真表示尚未被认领的备用助手对话或隐藏研究员对话（threads.hidden；ClaimSpare 认领后置假）。
	hidden bool
	// sessionStartPending 为真表示常驻空跑（主线 / 备用 / 研究员）在就绪时延迟了 oryn_mark_session_start，
	// 避免把尚未有任何消息的空会话经 ensureOnDisk() 提前落盘；首条非只读命令下发前按 sessionStartExplicit 补发。
	sessionStartPending  bool
	sessionStartExplicit bool
	orbID                string
	live                 *Live
	agentStatus          apigen.AgentStatus
	agent                *agentConn
	queue                [][]byte
	pending              map[string]*pendingCmd
	settled              bool
	advisor              advisorTrack
	state                string
	unread               bool
	// stateUnsaved 非零表示 state（及 unread）还没写进库，值是进入该状态的时间（毫秒）；由 retrySaveState 补写。
	stateUnsaved int64
	result       resultActivity
	leaf         *string
	lastSeq      int64
	// 仅缓存上一次尾窗命中的来源序号（不留消息正文）。主文件条目或叶子变化时在锁内失效。
	trailUntil int64
	trailSeqs  []int64
	resetting  map[string]*resend
	verifying  map[string]*verification
	ignored    map[string]bool // fork_from 产物：移出前被 tail 到的文件，丢弃
	// forking > 0 时有 fork_from 在途：其间新出现的主会话文件暂存在 held，不入库（见 onAppend / endForkLocked）。
	forking  int
	held     map[string][]apigen.LinkCtlEntriesAppendParams
	starting bool
	// wakeAfterStart 表示刷新停止已完成，但须等在途的旧 start 结束后再检查队列、唤醒新一代。
	wakeAfterStart bool
	// startStopped 表示 agent 还没就绪时主人停止了（取回了排着的消息）：这次再没能就绪就不让 orbd 接着重试（stopStartRetryLocked）。
	// 就绪即清除；其后又发了消息的照常重试。
	startStopped bool
	// deleting 由 t.mu 保护：deleteThread 发 agent.stop 之前置位（删除失败时清掉）。在途的 startAgent 见它置位就不再发
	// agent.start；应答晚于置位时补发 agent.stop、不登记 SSH 公钥，失败应答也不标记 failed。
	deleting bool
	// statusSinceStart 为真表示最近一次发起 agent.start 之后收到过 starting / ready（M21）：之后到达的「监督器结束」才属于
	// 当前监督器，才注销 runner 线程的 SSH 公钥。旧监督器的 exited 由 orbd 在处理新 agent.start 之前发出，即使晚于其应答
	// 到达，也排在新监督器的 starting / ready 之前——此时它为假，不误删新登记的公钥。agent.start 的应答带回的公钥等于
	// sshKey（同一代监督器，orbd 不重报状态）时恢复发起前的值。exitSkipped / exitDropped 记下发起 agent.start 之后、
	// 处理其应答之前到达的终止结束（因它为假而跳过 / 当场注销），应答处理据此不把已结束的一代登记回去。
	statusSinceStart bool
	exitSkipped      bool
	exitDropped      bool
	sshKey           string // 最近一次 agent.start 应答的 runner 线程 SSH 公钥：每代监督器一把，用来认出同一代
	failed           bool
	model            *string
	thinking         *string
	// copyFrom 非空时，agent 首次启动前先 fs.copyTree ~/.oryn/threads/<copyFrom> → 本线程会话目录（fork copy）。
	copyFrom string
	// forkEntry 非空时，agent 就绪后向其发送 fork{entryId}（fork copy / 回退路径）。
	forkEntry string
	// forkPending 为真时 fork 已下发、应答未到：其余命令排队，等 fork 成功后再下发（见 sendForkLocked）。
	forkPending bool
	// readyWaiters 在 agent 就绪或退出时收到通知（fork share 回退检测用）。
	readyWaiters []chan apigen.AgentStatus
	// forkOp 是持久化的 fork 续作阶段（threads.fork_op），nil = 无。
	forkOp *forkOp
	// forkRunning 为真时 runForkCopy 正在推进本线程（启动时的恢复与新 fork 不会重复执行）。
	forkRunning bool
	// unsynced 为真表示运行 / 静止标志可能与 agent 实际状态不符（控制面重启时线程正忙、agent 流丢帧、agent 退出后待重启）：
	// 直到下一次 get_state 应答恢复 working / settled 之前，线程不算静止（不得冻结）。
	unsynced bool
	// began 为真表示 live.working 对应的回合真的开始了（见到 agent_start），而不只是消息刚写给 agent：没开始的由发送那一边处理，
	// 不当作被打断的回合续跑。
	began bool
	// check 见 statecheck.go。
	check stateCheck
	// wasBusy 为真表示控制面重启前线程正忙，还没见到它的 agent 进程是原来那个（ready）还是重新起的（见 turnCutLocked）。
	wasBusy bool
	// resettle 为真表示 settled 是被一条没有开始回合的 prompt 清掉的：下一次 get_state 说静止就恢复（见 resettleLocked）。
	resettle bool
	// procReady 为真表示 orbd 报过当前 agent 进程 ready，而控制面还没见到它结束（agent.status exited）。此时再收到
	// starting 说明 orbd 已拉起新进程、旧进程的结束没送到（orbd 硬重启后新监督器重新拉起）：按旧进程退出结算一次。
	procReady bool
	// rewriting 为真表示就绪流程正在重写应答丢了的消息（dispatchReadyLocked），期间排进队列的由它按序下发。
	rewriting bool
	// startAgain：这次 agent.start 还没收尾时又要求启动过；statusLink 是最近一次 agent.status 来自哪条 link；watchingStart /
	// startProbe 见 startwatch.go。
	startAgain    bool
	statusLink    statusLink
	watchingStart bool
	startProbe    *agentConn
	// gapUI 是 agent 流丢帧（onFramesLost）时实时缓冲里仍待答的请求 id（含 PlanRequestID）：gap 只是帧不连续，同一进程会在新流上重放
	// 仍待答的交互，因此不立即对它们发 InputResolved；gap 之后第一份成功的 get_state 应答到达时（重放帧必然先于它）
	// 对没有重现的发 InputResolved（reconcileGapUILocked）；实时缓冲真正丢弃（resetLiveLocked）时一并解决。
	gapUI map[string]bool
	// rxBoot / rxSeq：已处理的 agent 帧位置（orbd 进程标识与帧序号）；rxProc 是最近一条 agent 流、尚未结算的进程代
	// （endProcLocked 清空）。
	// rxBoot / rxProc 由 t.mu 保护；rxSeq 由 agent 流的读循环写，确认定时器不取锁读。
	rxBoot string
	rxProc string
	rxSeq  atomic.Uint64
	// tx 是发往当前进程代、orbd 尚未确认的命令行。
	tx cmdTx
	// streamGate 串行化 agent 流的换流过程；stream 是最近一条 agent 流（由 streamGate 保护）：换流时等它的读写循环都停下，
	// 即使 t.agent 已被别处置空（刷新停止、搬迁）。
	streamGate sync.Mutex
	stream     *agentConn
	// keys 是带幂等键的命令（WS cmd 的 key，见 keyed.go）。
	keys keyedCmds
	// sends 是正文还留在库里的消息，按受理顺序（见 outbox.go）；watchingSends 为真时有一个后台核对在跑。
	sends []*outSend
	// 归档不打断正在准备的首条任务；启动最终失败或重新加载已归档线程时才退回。
	archivedAt *int64
	// first 是还没有结果的首条消息，firstReturned 为真表示它已被取回或退回；waitingSent 是最近推给客户端的未送出消息（waiting.go）。
	first         *firstInput
	firstReturned bool
	waitingSent   []apigen.WaitingMessage
	// waitingSends 为真表示有重启前没写出过的消息还没开始续投（见 startWaitingSendsLocked）。
	waitingSends  bool
	watchingSends bool
	// asideCheck 是在等 Core 应答的那次旁问核对（checkAsidesLocked），没有时为 nil。
	asideCheck *pendingCmd
	// answered 是最近作答过的 UI 请求与作答所带的键（见 uianswers.go）；answering 是还没有结论的作答，voided 是核对时没收到、不再
	// 受理的键（见 uideliver.go）。
	answered  uiAnswers
	voided    uiAnswers
	answering map[string]*uiDelivery
	// transcriptRev 是转录版本（threads.transcript_rev）。
	transcriptRev int64
	// ingestedLeafJumps 记录已被 entries.append 离分支条目（oryn-leaf 等）推进的叶子切换：
	// 对应的 switch_leaf / navigate_tree 应答若晚于文件入库到达（哪怕期间已有新消息越过该叶子），
	// 按此记录去重，避免把已前进的 t.leaf 回退覆盖或重复递增 transcript_rev。
	ingestedLeafJumps []ingestedLeafJump
	// deliveries 是在途的附件投递数（命令在投递完成后才入队）：>0 时线程算 working、不静止。
	deliveries int
	// 主人来信正在等暂存回答或做受理检查；禁止抢先唤醒。WakeIf 持写事务，不能反向取线程锁。
	recoveryHolds atomic.Int32
	// steered 是 agent 已收下、子 agent 还没结束的插话（见 judgeSteeredLocked）。
	steered []*outSend
	// msgOrder 是已受理、尚未入队的消息命令（prompt / steer / follow_up / abort_and_prompt），按受理顺序排列：
	// 带附件的消息受理时即占位，投递完成后才可下发；其后的消息排在它后面，不得越过。非消息命令不经过这里。
	msgOrder []*msgSlot
	// crashResume 是回合中途崩溃后排定、等重启的 agent 就绪时投递的自动续跑（见 crashresume.go）；crashResumed 为真表示
	// 这段活动里已经自动续跑过一次（每段至多一次，防崩溃循环）：session_settled 或主人发消息时清零。
	crashResume  *crashResume
	crashResumed bool
	// spaceID 是线程所属 Space（空 = 无）；Space 聊天线程为其 Space。
	spaceID string
	// autoActive 为真表示当前这段活动里下发过自动化消息（宿主工具调用的 OwnerTurn = !autoActive，只用于审计）；
	// session_settled 或 agent 退出时清零。
	autoActive bool
	// source / sourceSeen / waiting 是这段活动的来源（segsource.go）：已开始执行的输入合起来的来源；这段活动里是否认过输入；
	// 已下发、还没开始执行的命令。
	source     inputSource
	sourceSeen bool
	waiting    []waitingInput
	// turnKey / stops 是中止的绑定与来源（stopturn.go）：工作线程当前回合的标识（最近一条输入的时间戳，0 = 不知道）；这段
	// 活动里中止过回合的各方。session_settled 或 agent 退出时清空。
	turnKey int64
	stops   []Stopper
	// releaseQueue 为真表示协调者刚中止了回合，还要放行停住的队列（releaseQueueLocked）；下一个 run 开始时清零。
	releaseQueue bool
	// cutIns 是该插话、为了不打断提问先排在后面的自动消息（cutin.go）；cutInBatch 是最近一次写成或提升为插话时 Live 的 batch。
	cutIns     []cutIn
	cutInBatch int
	// inputs / turnTag / groupInputs 是协调线程的回合归属（M46，见 turntag.go）：已下发、还没作为 user 输入出现在 agent 流上的
	// 消息命令；当前回合实际在执行的投递标签（空 = 主人消息、无标签或归属不明）；自上一条 assistant 消息以来出现的 user 输入数。
	inputs      []turnInput
	turnTag     string
	groupInputs int
	// titlePending 为真表示标题是用第一条消息顶上的，omp 的还没到（firsttitle.go）。
	titlePending bool
	// segMsgs 为真表示自上次 session_settled（或 agent 退出）以来已下发过消息命令；autoOnly 据此判断“静止后的第一条”。
	segMsgs bool
	// autoOnly 为真表示这段活动里下发的消息全是自动化投递（静止后的第一条取其来源，其后逐条取与）；quiet 为真表示
	// 工作线程在这段自动化活动里以 [SILENT] 收尾：离开 working 时不置未读、不排完成通知。两者只在下一条消息下发时
	// 改写，因此 working→idle 的 StateEvent 带的仍是刚结束那一段的值（M19 步骤 3.3）。
	autoOnly bool
	quiet    bool
	// holdNoted 是最近一次记过「推迟冻结」日志的空闲压缩计划（每份计划只记一次，见 noteMaintenanceHoldLocked）。
	holdNoted idlePlan
	// hostCalls 是在途的宿主工具调用：omp 的调用 id → 取消函数（协调线程）。
	hostCalls map[string]context.CancelFunc
	// serialTail 是要求按到达顺序串行执行的宿主工具（Coordinator.SerialHostTool，M41 tell_owner）里最后一个的完成信号；
	// 下一个这类调用等它关闭再执行。nil = 前面没有。
	serialTail chan struct{}
	// lastFrameAt 是本进程收到的最后一个 agent 帧的时间（毫秒；0 = 还没有）；看门狗读（M40，原子读写，不取线程锁）。
	lastFrameAt atomic.Int64
	// hostUI 是控制面发起的待答请求（RequestUI，M19 确认卡）：请求 id → extension_ui_request 帧。它们不来自 agent，
	// 主人的应答不写 agent 流而交给 Coordinator.UIAnswered；实时缓冲重置后重新放回；不挡冻结闸门。
	hostUI map[string]json.RawMessage
	// refresh 为真时，线程在静止后停掉 agent，下一条命令经唤醒路径重新启动（refreshLocked：协调线程取新的
	// AgentProfile；工作线程让需重启的 omp 配置生效）。
	refresh bool
	// stopping 从发起刷新停止到收到 agent.stop 应答为真；期间命令排队，且不得启动下一代。
	stopping bool
	// turns 是已获成功应答、等 prompt_result 的 prompt / abort_and_prompt（含无标签的，按应答顺序，至多 64 项）；
	// steers 是已获成功应答的带标签 steer（等下一个终态 agent_end）；lastYield 是最近一次 yield 的结局（契约 C1）。
	turns     []turnRef
	steers    []string
	lastYield *yieldInfo
	// said 逐次运行累计当前这一轮说完的答复；ended 是最近结算过的那一轮（supplementLocked）。
	said    transcript.AnswerTracker
	saidSum [32]byte // 最近算进 said 的那次运行（messagesSum）
	ended   endedTurn
	// spoke：离开 working 之前的这段活动里，说过不是 [SILENT] 的答复。
	spoke bool
	// cfgSyncs 是 omfg 应答已移交后台、仍在回写中央配置的条数（M12.2，omfgSaveLocked 登记、finishOmfg 撤销）：
	// 应答已离开 pending，靠它挡住冻结闸门，免得回写读 orb 时 orb 被冻结。
	cfgSyncs int
	// reloadPending 为真表示 omp 配置变化后还欠一次 reload_plugins（会话静止时下发）；restartReasons 是需重启才能
	// 生效的配置变化（M13 6.3，见 apply.go）。agent 退出时都清空。
	reloadPending  bool
	restartReasons []string
	// turn 是当前回合（runturn.go）；turnCore 为真表示在跑的 Core 自己发放并核对回合标识。stopTicket / stopTicketID 是
	// 最近签发、还没用掉的强制停止票。
	turn     activeTurn
	turnCore bool
	// draftsWait 为真表示切到的叶子还没入库，改稿的送达标记等它入库后再核对（见 draftsFollowLeafLocked）。
	draftsWait bool
	// queueSeen 是最近一次 queue_update 里排着的消息（id → 哪一路），queueRev 是收到过几次，queueLeft 是有改动在途时离开的（见 outbox.go）。
	queueSeen map[string]string
	queueRev  int
	queueLeft []queueExit
	// turnKnown 为真表示已经知道这个进程的 Core 发不发回合标识；turnGuess 见 runturn.go。
	turnKnown bool
	turnGuess *turnGuess
	// firstSha 是首条消息第一次写出时的正文，等它开始执行时认出首个回合（activeTurn.first）。
	firstSha     string
	turnFrames   int // 收到过几帧 oryn_turn，见 refreshStateLocked
	stopTicket   *stopTicket
	stopTicketID string
	// variant 是 orbd 在最近一次 agent.start 应答里报回的启动变体（M26；幂等应答时是已有监督器的那个）；variantKnown
	// 为真表示这份回报属于当前的 agent.start（发起新的 agent.start 时置假，应答到达后置真）。新的 agent.start 不清 variant：
	// 宿主工具的放行按最近一次回报判断，宁可多拦。
	variant      string
	variantKnown bool
	// startVariant 是在途的 agent.start 要用的启动变体；startVariantSet 为假表示这次启动还没取 AgentProfile。只在
	// starting 为真时有意义（RefreshAgentTo 据此不打断正在换成目标变体的启动）。
	startVariant    string
	startVariantSet bool
	// streamSeen 表示最近一次启动之后接上过 agent 流：ready 走 ctl、流另开一条，ready 可能先到。
	streamSeen bool
	// deliveryWakeAfter 限制等主线变体的投递补发唤醒的频率；接上可用的流后清零。
	deliveryWakeAfter time.Time
	// planMode 为真表示最新 get_state 处于计划模式：syncModelLocked 不将临时计划模型/思考级别写回常驻线程行，
	// 重启时 initFrames 也不传显式模型与思考级别，由 Core 从持久化会话恢复计划态与原基线。
	planMode bool
	// pendingModelSync 是全局助手主线离线或即将重启时待显式应用的模型/思考档位切换帧（如恢复默认时的
	// oryn_select_model{role:"default"} + set_thinking_level），持久化在 threads.startup_frames 中，
	// 在下次 onReadyLocked 优先于普通队列下发并在确认后清除（不进入 queue、不阻塞静止停机、不唤醒离线主线）。
	pendingModelSync []json.RawMessage
	// recallMu 让撤回逐次进行；先于 mu 取得。
	recallMu sync.Mutex
	// copyMu 让删除环境内的副本逐次进行（withheld_copies.go），先于 mu 取得；copyRun 是最近一轮后台重试的编号，由 mu 保护。
	copyMu  sync.Mutex
	copyRun int
	// recalling 为真时 agent 刚就绪、正在撤回断连期间打了码的排队消息：其余命令排队，撤回完再下发（见 recallFirstLocked）。
	recalling bool
	// swapHeld 是线程所在 orb 搬迁期间暂持的命令（按受理顺序；持久化在 startup_frames 里、带 orynHeld，见 swaphold.go）：
	// 不进 queue、不挡静止闸门，搬迁结束时经 releaseHeldLocked / returnHeldLocked 放出。
	swapHeld []*heldCmd
	// restoring 为真表示线程没有 orb、正在从工作区归档恢复（M39，workspace.go）：状态报 provisioning。
	restoring bool
}

// msgSlot 是消息顺序队列里的一个位置。ready 之前 frame 为 nil；ready 且 frame 为 nil 表示该消息已失败
// （已以合成应答结束），出队时跳过。
type msgSlot struct {
	frame []byte
	p     *pendingCmd
	ready bool
	// front 表示它是插到最前面的，order 是受理顺序里的位置（见 reserveMsgLocked）。
	front bool
	order int
}

const queueLimit = 100

// ErrNotFound 表示线程不存在。
var ErrNotFound = &Error{Code: "not_found", Message: "thread not found"}

// Error 是线程服务返回给 API / WS 的业务错误。
type Error struct {
	Code    string
	Message string
	// Body 非 nil 时 API 以它作为响应体（替代 {code, message}），如 profile_in_use 的 ProfileInUseConflict。
	Body any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, msg string) *Error { return &Error{Code: code, Message: msg} }

// get 返回线程的内存状态，必要时从库中加载。
func (s *Service) get(ctx context.Context, id string) (*thread, error) {
	s.mu.Lock()
	t := s.threads[id]
	s.mu.Unlock()
	if t != nil {
		return t, nil
	}
	// 同一个线程只加载一次：加载时会排好没送达的消息、开始核对
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	s.mu.Lock()
	t = s.threads[id]
	s.mu.Unlock()
	if t != nil {
		return t, nil
	}
	row, err := s.st.Q.GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	check, err := s.isCheck(ctx, row)
	if err != nil {
		return nil, err
	}
	startup, held := s.pendingStartup(ctx, row)
	t = newThread(row)
	if check {
		t.veiled = &redact.Frames{NeedStart: true}
	}
	// 登记之前先排好已受理的命令，保证它们先于任何其它命令下发
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.main && isModelSyncFrames(startup) {
		// 主线纯模型/档位复位帧：下次 onReadyLocked 优先下发，不唤醒离线主线
		t.pendingModelSync = startup
	} else if len(startup) > 0 {
		if err := s.queueStartupLocked(t, startup); err != nil {
			return nil, err
		}
		if t.firstReturned && t.state == StateProvisioning {
			s.recompute(ctx, t)
		}
	}
	s.loadSendsLocked(ctx, t)
	s.loadAnswersLocked(ctx, t)
	for _, f := range held {
		if key := frameKey(f); key != "" {
			t.keys.restore(key, nil)
		}
		t.swapHeld = append(t.swapHeld, &heldCmd{frame: f})
	}
	switch {
	case len(held) == 0:
	case t.orbID == "" || row.WorkspaceArchiveID != nil:
		// 没有 orb：工作区已保存、正在恢复或上次恢复失败（M39）。暂持帧等恢复改绑后放出（rebound）。
		// 回收的删盘窗口（reclaimWindow：orb 正被删除）同样保留，deleted 事件到来后启动恢复
	default:
		// 搬迁仍未结束时继续暂持，否则立即放出（搬迁在控制面停机期间已结束）
		if active, err := s.orbSwapping(ctx, t.orbID); err != nil {
			slog.Warn("threads: 读取搬迁状态失败，暂持输入保持暂持", "thread", id, "err", err)
		} else if !active {
			_ = s.releaseHeldLocked(ctx, t) // 已记日志，仍暂持
		}
	}
	s.mu.Lock()
	s.threads[id] = t
	s.mu.Unlock()
	return t, nil
}

// Progress 是助手看门狗（M40）读的回合进度。
type Progress struct {
	// Working：线程状态是 working。
	Working bool
	// CardsOnly：线程状态是 awaiting_input，且待答的只有控制面确认卡（cfm_）——agent 不在回合里（M42）。
	CardsOnly bool
	// HostCalls：在途的宿主工具调用数。
	HostCalls int
	// PendingAsync：Core 报告有未完成的异步工作（后台任务）。
	PendingAsync bool
	// LastFrameAt：本进程收到的最后一个 agent 帧（毫秒；0 = 还没有）。
	LastFrameAt int64
}

// Progress 返回线程的回合进度；线程不在内存里（本进程没碰过它）时 ok 为假。
func (s *Service) Progress(threadID string) (p Progress, ok bool) {
	s.mu.Lock()
	t := s.threads[threadID]
	s.mu.Unlock()
	if t == nil {
		return Progress{}, false
	}
	t.mu.Lock()
	p = Progress{Working: t.state == StateWorking, CardsOnly: t.cardsOnlyLocked(), HostCalls: len(t.hostCalls), PendingAsync: t.live.pendingAsync}
	t.mu.Unlock()
	p.LastFrameAt = t.lastFrameAt.Load()
	return p, true
}

// TurnOrigin 是对话当前的回合来源（与 HostToolCall 的同名字段同一口径），供不经宿主工具的调用方（M42 MCP 守门人）取用。
type TurnOrigin struct {
	// OwnerTurn 为真表示这段活动里没有下发过自动化消息（主人亲发的回合）。
	OwnerTurn bool
	// TurnTag 是当前回合实际在执行的投递标签（见 HostToolCall.TurnTag）。
	TurnTag string
	// Research 是研究员对话的角色；Variant 是在跑的 agent 的启动变体（见 HostToolCall）。
	Research, Variant string
}

// TurnOrigin 返回对话当前的回合来源；线程不在内存里（本进程没碰过它）时 ok 为假。
func (s *Service) TurnOrigin(threadID string) (o TurnOrigin, ok bool) {
	s.mu.Lock()
	t := s.threads[threadID]
	s.mu.Unlock()
	if t == nil {
		return TurnOrigin{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return TurnOrigin{OwnerTurn: !t.autoActive, TurnTag: t.turnTag, Research: t.research, Variant: t.variant}, true
}

// PendingRequests 返回本进程内存里有待答请求的线程及其请求帧（按到达顺序，帧是副本）：只看已加载的线程，不读库、
// 不加载、不唤醒（M48 跨 Bot「等你的」聚合用）。控制面重启后、orbd 重放之前的待答请求不在这里。
func (s *Service) PendingRequests() map[string][]json.RawMessage {
	s.mu.Lock()
	ts := make([]*thread, 0, len(s.threads))
	for _, t := range s.threads {
		ts = append(ts, t)
	}
	s.mu.Unlock()
	out := map[string][]json.RawMessage{}
	for _, t := range ts {
		t.mu.Lock()
		if frames := t.live.PendingUI(); len(frames) > 0 {
			cp := make([]json.RawMessage, len(frames))
			for i, f := range frames {
				cp[i] = append(json.RawMessage(nil), f...)
			}
			out[t.id] = cp
		}
		t.mu.Unlock()
	}
	return out
}

func newThread(row db.Thread) *thread {
	t := &thread{
		id: row.ID, sessionDir: row.SessionDir, kind: row.Kind, archivedAt: row.ArchivedAt,
		live: NewLive(), agentStatus: apigen.AgentStatusNone,
		pending: map[string]*pendingCmd{}, resetting: map[string]*resend{}, verifying: map[string]*verification{}, ignored: map[string]bool{}, held: map[string][]apigen.LinkCtlEntriesAppendParams{},
		settled: true, state: row.State, unread: row.Unread, leaf: row.LeafEntryID, lastSeq: row.LastSeq,
		model: row.Model, thinking: row.ThinkingLevel, hostCalls: map[string]context.CancelFunc{},
	}
	t.main = row.Main == 1
	t.hidden = row.Hidden == 1
	if row.Research != nil {
		t.research = *row.Research
	}
	if t.kind == "" {
		t.kind = KindWork
	}
	if row.SpaceID != nil {
		t.spaceID = *row.SpaceID
	}
	if row.Cwd != nil {
		t.cwd = *row.Cwd
	}
	if row.ParentThreadID != nil {
		t.parent = *row.ParentThreadID
	}
	if row.OriginBotID != nil {
		t.originBot = *row.OriginBotID
	}
	if row.OrbID != nil {
		t.orbID = *row.OrbID
	}
	if row.AgentRole != nil {
		t.agentRole = *row.AgentRole
	}
	if row.AppendSystemPrompt != nil {
		t.appendSystemPrompt = *row.AppendSystemPrompt
	}
	t.allowedTools = decodeToolsJSON(row.AllowedTools)
	if row.State != StateProvisioning {
		// 控制面重启前 agent 已就绪过
		t.live.AgentReady()
	}
	t.transcriptRev = row.TranscriptRev
	t.result.recovered = row.State == StateWorking || row.State == StateAwaitingInput
	switch row.State {
	case StateWorking:
		// 重启前回合正在进行：agent_start 已在重启前送达、不会重放。先按库里的状态保持 working，
		// 重连后的 get_state（isStreaming / isSettled）给出权威值（CP10）。
		t.live.SetWorking(true)
		t.settled, t.unsynced, t.wasBusy = false, true, true
		loseSourceLocked(t)
	case StateAwaitingInput:
		// 待答 UI 由 orbd 在新 agent 流上重放；在 get_state 之前同样不算静止
		t.settled, t.unsynced, t.wasBusy = false, true, true
		loseSourceLocked(t)
	}
	if op := parseForkOp(row.ForkOp); op != nil {
		t.forkOp = op
		switch op.Stage {
		case forkStageCopy:
			t.copyFrom, t.forkEntry = op.Src, op.ForkAt
		case forkStageFork:
			t.forkEntry = op.ForkAt
		}
	}
	return t
}

// encodeToolsJSON 把允许的工具白名单规范化（去空白、去重保序）后编码成 JSON 字符串。
// tools == nil 表示未限制（返回 nil，落库 NULL）；非 nil 空切片 []string{} 表示显式禁用全部工具（编码为 "[]"）。
func encodeToolsJSON(tools []string) *string {
	if tools == nil {
		return nil
	}
	clean := make([]string, 0, len(tools))
	seen := make(map[string]bool, len(tools))
	for _, item := range tools {
		if s := strings.TrimSpace(item); s != "" && !seen[s] {
			seen[s] = true
			clean = append(clean, s)
		}
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// decodeToolsJSON 解码 threads.allowed_tools 里的 JSON 字符串数组。
// NULL 或空串返回 nil（不限制）；"[]" 返回非 nil 空切片 []string{}（禁用全部工具）。
func decodeToolsJSON(raw *string) []string {
	if raw == nil || *raw == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(*raw), &out); err != nil {
		return nil
	}
	if out == nil {
		return []string{}
	}
	return out
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	delete(s.threads, id)
	delete(s.activity, id)
	delete(s.agentFail, id)
	delete(s.agentCrash, id)
	maps.DeleteFunc(s.resetOwed, func(f entryFile, _ bool) bool { return f.threadID == id })
	s.mu.Unlock()
}

// orbState 返回 orb 的当前状态（缓存于事件，缺失时读库）。
func (s *Service) orbState(orbID string) string { return s.orbCached(orbID).state }

// orbErrored 报告 orb 的状态是否让线程报错：failed，且不是回收的维护唤醒里的失败。维护唤醒失败由回收方记录并留下 orb，
// 线程照旧（主人下次用它时唤醒；那次再失败就报错）。
func (s *Service) orbErrored(orbID string) bool {
	c := s.orbCached(orbID)
	return c.state == orbStateFailed && !c.maintenance
}

// orbCached 返回 orb 的状态缓存，未缓存时从库里读当前行。
func (s *Service) orbCached(orbID string) orbCache {
	if orbID == "" {
		return orbCache{}
	}
	s.mu.Lock()
	c, ok := s.orbStates[orbID]
	s.mu.Unlock()
	if ok {
		return c
	}
	r, err := s.st.Q.GetOrbStateSeq(context.Background(), orbID)
	if err != nil {
		return orbCache{}
	}
	s.applyOrbState(orbID, r.State, r.Seq, r.Maintenance != 0)
	s.mu.Lock()
	c = s.orbStates[orbID]
	s.mu.Unlock()
	return c
}

// applyOrbState 以 seq 为序更新 orb 状态缓存：seq 小于已应用值的（过时）不生效，返回是否生效。maintenance 只对 failed 有意义。
func (s *Service) applyOrbState(orbID, state string, seq int64, maintenance bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.orbStates[orbID]; ok && seq < c.seq {
		return false
	}
	s.orbStates[orbID] = orbCache{state: state, seq: seq, maintenance: state == orbStateFailed && maintenance}
	return true
}

// Focused 只判断焦点（用于线程未读），不表示近期有输入；在场判断用 Presence.Watch。
func (s *Service) Focused(threadID string) bool {
	s.Presence.mu.Lock()
	defer s.Presence.mu.Unlock()
	for _, v := range s.Presence.conns {
		if threadID != "" && v.threadID == threadID {
			return true
		}
	}
	return false
}

// agentReady 报告 agent 是否可接收命令。调用方持有 t.mu。
func (t *thread) agentReady() bool {
	return t.agentStatus == apigen.AgentStatusReady && t.agent != nil
}

// status 推导线程状态：所在 orb 为 failed 时 error（Thread.error 带原因；回收维护唤醒里的失败除外，见 orbErrored），
// 其余按 C4 规则（在途投递算 working，控制面确认卡不挡 working，见 Live.Status）。调用方持有 t.mu。
func (s *Service) status(t *thread) string {
	if t.restoring && t.orbID == "" {
		return StateProvisioning
	}
	if t.failed || s.orbErrored(t.orbID) {
		return StateError
	}
	orbReady := s.orbState(t.orbID) == orbStateReady && t.agentReady()
	// 排定了崩溃续跑：重启的间隙里回合仍算在跑（不在中途闪成 idle、也不发完成通知）
	st := t.live.Status(orbReady, t.deliveries > 0 || t.crashResume != nil, t.hostUI)
	// 断线、控制面重启之后补来的可能是上一个回合的结束，缺掉的又可能是这个回合的开始：等 get_state 说清楚之前不离开 working，
	// 否则在跑的回合会当作完成报出去
	if t.unsynced && t.state == StateWorking && t.agentStatus != apigen.AgentStatusExited && !t.live.crashed && (st == StateIdle || st == StateError) {
		return StateWorking
	}
	return st
}

// cardsOnlyLocked 报告线程处于 awaiting_input 只因控制面确认卡（agent 不在回合里）。调用方持有 t.mu。
func (t *thread) cardsOnlyLocked() bool {
	return t.state == StateAwaitingInput && t.live.cardsOnly(t.hostUI)
}

// recompute 重新推导状态；变化时写库、处理未读并推送 index.patch，返回是否变化。调用方持有 t.mu。
func (s *Service) recompute(ctx context.Context, t *thread) bool {
	if t.archivedAt != nil && t.firstUnsent() && (t.first.startFailed || s.orbErrored(t.orbID)) {
		if err := s.returnArchivedFirstLocked(t); err != nil {
			slog.Error("threads: 归档后启动失败，首条任务未能退回", "thread", t.id, "err", err)
		}
	}
	s.syncWaitingLocked(t)
	st := s.status(t)
	if st == t.state {
		return false
	}
	prev := t.state
	t.state = st
	if st != StateWorking {
		s.clearActivity(t.id) // 下面的 publish 一并推送清空
	}
	focused := s.Focused(t.id)
	// 不置未读的两种情况（出错仍照常）：工作线程的自动化回合以 [SILENT] 收尾；主线（M41）——它只经 tell_owner 说话，
	// 未读由 MarkSpoke 置，离开 working 本身不算有话要说
	silent := (t.quiet || t.main) && st != StateError
	markUnread := prev == StateWorking && st != StateWorking && st != StateProvisioning && !t.unread && !focused && !silent
	if st != StateWorking {
		t.spoke = false
	}
	now := s.now()
	if markUnread {
		t.unread = true
	}
	ev := StateEvent{ThreadID: t.id, Prev: prev, State: st, Quiet: silent, Auto: t.autoOnly, CardsOnly: t.cardsOnlyLocked(),
		OriginBot: t.originBot, AdvisorWait: t.advisor.waiting}
	if r := s.results.Load(); r != nil && t.kind == KindWork && !t.hidden && !t.main {
		t.result.transition(ev, t.lastSeq, s.RecoveryEnabled())
	}
	if err := s.saveState(ctx, t, now, markUnread || t.stateUnsaved != 0); err != nil {
		slog.Warn("threads: 写入线程状态失败，稍后补写", "thread", t.id, "state", st, "err", err)
		if t.stateUnsaved == 0 {
			s.retrySaveState(t)
		}
		t.stateUnsaved = now
	} else {
		t.stateUnsaved = 0
	}
	if st == StateError {
		ev.Reason = s.errorReason(ctx, t)
		// 原因只是 prompt_result 报错：线程未失败、orb 不是 failed、agent 重启未耗尽（契约 C1）
		ev.PromptError = !t.failed && !s.orbErrored(t.orbID) && !t.live.restartExhausted
	}
	s.observer().StateChanged(ev)
	s.publish(ctx, t.id)
	// 父线程的子线程计数只按 idle 计完成数：跨越 idle 边界时补推父线程。调用方持有子线程锁，
	// 不能在这里拿父线程锁（与按 id 顺序锁多个线程的 TryQuiesce 可能反向），改在后台推送
	if t.parent != "" && (prev == StateIdle || st == StateIdle) {
		parent := t.parent
		s.go_(func(ctx context.Context) { s.publishParent(ctx, parent) })
	}
	return true
}

// saveState 把内存里的状态（自 at 起）写进库；unread 为真时连同未读标记同一事务落库：分两次写时，读库的 GET / 列表可能读到
// 「已 idle 却未记未读」的中间态。调用方持有 t.mu。
func (s *Service) saveState(ctx context.Context, t *thread, at int64, unread bool) error {
	p := db.SetThreadStateParams{State: t.state, StateChangedAt: at, ID: t.id}
	finishRecovery := s.RecoveryEnabled() && t.state == StateAwaitingInput
	if !unread && t.result.pending == nil && !finishRecovery {
		return s.st.Q.SetThreadState(ctx, p)
	}
	var changed bool
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetThreadState(ctx, p); err != nil {
			return err
		}
		if finishRecovery {
			if _, err := q.FinishAnsweredRecovery(ctx, t.id); err != nil {
				return err
			}
		}
		if unread {
			if err := q.SetThreadUnread(ctx, db.SetThreadUnreadParams{Unread: t.unread, ID: t.id}); err != nil {
				return err
			}
		}
		if t.result.pending != nil {
			var err error
			changed, err = t.result.pending(ctx, q, at)
			return err
		}
		return nil
	})
	if err == nil && t.result.pending != nil {
		t.result.pending = nil
		if changed {
			s.results.Load().invalidate(t.id)
		}
	}
	return err
}

// stateRetryEvery 是补写线程状态的间隔。
const stateRetryEvery = 5 * time.Second

// retrySaveState 在后台补写没落库的线程状态，写成（或期间已被后来的状态变化写成）即结束。界面读的是库里的行，而 recompute
// 只在状态变化时写库：不补写的话，已经跑完的线程会一直显示「运行中」，直到下一条消息。
func (s *Service) retrySaveState(t *thread) {
	s.go_(func(ctx context.Context) {
		tick := time.NewTicker(s.stateRetry)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			t.mu.Lock()
			pending := t.stateUnsaved != 0
			if pending && s.saveState(ctx, t, t.stateUnsaved, true) == nil {
				t.stateUnsaved, pending = 0, false
				slog.Info("threads: 已补写线程状态", "thread", t.id, "state", t.state)
				s.publish(ctx, t.id)
			}
			t.mu.Unlock()
			if !pending {
				s.publishParent(ctx, t.parent)
				return
			}
		}
	})
}

// MarkSpoke 记下全局助手在主线里对主人说了话（M41 tell_owner 与送达兜底）：没有客户端正在看时置未读，并推送 index.patch。
func (s *Service) MarkSpoke(ctx context.Context, threadID string) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.unread && !s.Focused(t.id) {
		t.unread = true
		if err := s.st.Q.SetThreadUnread(ctx, db.SetThreadUnreadParams{Unread: true, ID: t.id}); err != nil {
			slog.Warn("threads: 写入未读失败", "thread", t.id, "err", err)
		}
	}
	s.publish(ctx, t.id)
}

// publish 读出线程最新行并推送 index.patch；备用对话（hidden）在认领之前不推送。调用方持有 t.mu（或线程尚未对外可见）。
func (s *Service) publish(ctx context.Context, id string) {
	row, err := s.st.Reader().GetThreadIndex(ctx, id)
	if err != nil || row.Hidden != 0 {
		return
	}
	api, err := s.threadAPI(ctx, &row)
	if err != nil {
		return
	}
	s.out().IndexUpsert(api)
	if s.RecoveryEnabled() && row.Kind == KindWork {
		if value, ok := s.recoveryWaits.Load(id); ok {
			wait := value.(*recoveryWait)
			if r := api.Recovery; r == nil || r.ID != wait.id || r.Revision != wait.revision {
				wait.cancel()
			}
		}
		if r := api.Recovery; r != nil {
			version := struct {
				id  string
				rev int64
			}{r.ID, r.Revision}
			if prev, _ := s.recoveryVersions.Swap(id, version); prev == version {
				return
			}
		} else if _, known := s.recoveryVersions.LoadAndDelete(id); !known {
			return
		}
		for _, o := range *s.obs.Load() {
			if ro, ok := o.(interface{ RecoveryChanged(string) }); ok {
				ro.RecoveryChanged(id)
			}
		}
	}
}

// RecoveryEnabled 表示有恢复状态需要处理。关闭后仍可展示旧卡、收尾已发回合，不代表允许新登记。
func (s *Service) RecoveryEnabled() bool {
	return s.recoverySource() != nil && (!s.recoveryOff.Load() || s.recoveryCards.Load())
}

// publishParent 在子线程增删或跨越 idle 边界后推送父线程摘要（childCount / childDoneCount 随之更新）。
// 持父线程锁调用 publish，与父线程自身的推送串行；调用方不得持有任何线程锁。parentID 为空或父线程已删时不推送。
func (s *Service) publishParent(ctx context.Context, parentID string) {
	if parentID == "" {
		return
	}
	p, err := s.get(ctx, parentID)
	if err != nil {
		return
	}
	p.mu.Lock()
	s.publish(ctx, parentID)
	p.mu.Unlock()
}

// TryQuiesce 是静止闸门（契约 §1）：按线程 id 顺序锁住该 orb 的全部线程，确认它们都已 settled、
// 无待答 UI / 计划提案、无排队或未决命令、运行状态已同步、没有在启动 agent，然后在仍持锁时调用 commit
// （orbs 的状态 CAS）并返回其结果。命令准入（enqueueLocked）同样持线程锁，因此要么先于本闸门被看到
// （不静止，不冻结），要么晚于 commit——此时缓存已被刷新为 commit 之后的状态，新命令排队并唤醒 orb。
// 热换（swap）直接用它：Core 的空闲压缩计划不阻挡热换。
func (s *Service) TryQuiesce(orbID string, commit func() bool) bool {
	return s.tryQuiesce(orbID, commit, false)
}

// TryQuiesceIdle 是 orbs 的空闲冻结 / 停机闸门：在 TryQuiesce 之外，还要求未归档线程没有待执行或执行中的空闲压缩
// （Live.MaintenanceHeld）。计划与 session_settled 同帧到达、在同一把线程锁里生效，闸门不会先看到可冻结、后收到计划。
func (s *Service) TryQuiesceIdle(orbID string, commit func() bool) bool {
	return s.tryQuiesce(orbID, commit, true)
}

func (s *Service) tryQuiesce(orbID string, commit func() bool, idle bool) bool {
	ctx := context.Background()
	rows, err := s.st.Q.ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		return false
	}
	ts := make([]*thread, 0, len(rows))
	for _, r := range rows {
		t, err := s.get(ctx, r.ID)
		if err != nil {
			return false
		}
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].id < ts[j].id })
	for _, t := range ts {
		t.mu.Lock()
	}
	defer func() {
		for _, t := range ts {
			t.mu.Unlock()
		}
	}()
	// 列表与加锁之间新绑定到该 orb 的线程不受这些锁保护：再核对一次，有变化则放弃本轮
	again, err := s.st.Q.ListThreadsByOrb(ctx, &orbID)
	if err != nil || len(again) != len(ts) {
		return false
	}
	locked := make(map[string]bool, len(ts))
	for _, t := range ts {
		locked[t.id] = true
	}
	archived := make(map[string]bool, len(again))
	for _, r := range again {
		if !locked[r.ID] {
			return false
		}
		archived[r.ID] = r.ArchivedAt != nil
	}
	now := time.Now()
	for _, t := range ts {
		if !t.quiescentLocked() {
			slog.Debug("threads: 冻结闸门未通过", "orb", orbID, "thread", t.id,
				"settled", t.settled, "unsynced", t.unsynced, "starting", t.starting,
				"deliveries", t.deliveries, "msgOrder", len(t.msgOrder), "liveQuiescent", t.liveQuiescentLocked(),
				"queue", len(t.queue), "pending", len(t.pending), "cfgSyncs", t.cfgSyncs)
			return false
		}
		// 已归档的线程不再需要压缩：不因它的计划推迟冻结（全部归档的 orb 照常立即冻结）
		if idle && !archived[t.id] && t.live.MaintenanceHeld(now) {
			s.noteMaintenanceHoldLocked(orbID, t)
			return false
		}
	}
	if !commit() {
		return false
	}
	if r, err := s.st.Q.GetOrbStateSeq(ctx, orbID); err == nil {
		s.applyOrbState(orbID, r.State, r.Seq, r.Maintenance != 0)
	} else {
		slog.Warn("threads: 冻结后读取 orb 状态失败", "orb", orbID, "err", err)
	}
	return true
}

// holdNoteWindowMs 是 hold 日志里平均 CPU 的统计窗口。
const holdNoteWindowMs = 10 * 60_000

// noteMaintenanceHoldLocked 在空闲压缩计划推迟冻结时记一条日志（每份计划一次），带上 orb 最近 10 分钟的平均 CPU：
// 用来判断被挡住的 orb 是否在空耗 CPU，以后是否值得改成「先冻结、到点唤醒」。调用方持有 t.mu。
func (s *Service) noteMaintenanceHoldLocked(orbID string, t *thread) {
	plan := t.live.idlePlan
	if t.holdNoted == plan {
		return
	}
	t.holdNoted = plan
	threadID := t.id
	s.go_(func(ctx context.Context) {
		now := s.now()
		samples, err := s.st.Q.ListOrbSamples(ctx, db.ListOrbSamplesParams{OrbID: orbID, FromTs: now - holdNoteWindowMs, ToTs: now + 1})
		if err != nil {
			slog.Warn("threads: 读取 orb 采样失败", "orb", orbID, "err", err)
		}
		var sum float64
		for _, sample := range samples {
			sum += sample.CpuPct
		}
		var avg float64
		if len(samples) > 0 {
			avg = sum / float64(len(samples))
		}
		slog.Info("threads: 空闲压缩计划推迟冻结", "orb", orbID, "thread", threadID,
			"compactionAt", plan.CompactionAt, "compacting", plan.Compacting, "cpuPct10m", avg, "samples", len(samples))
	})
}

// quiescentLocked 报告线程是否静止（冻结 / 停机的前提）。调用方持有 t.mu。
func (t *thread) quiescentLocked() bool {
	return t.settled && !t.unsynced && !t.starting && t.deliveries == 0 && len(t.msgOrder) == 0 && t.liveQuiescentLocked() &&
		(len(t.queue) == 0 && len(t.pending) == 0 || t.startIdleLocked()) && t.cfgSyncs == 0
}

// liveQuiescentLocked 同 Live.Quiescent，但不把控制面发起的待答请求（hostUI）算作阻塞：它们的应答不经 agent，
// 冻结后照样能作答，实时缓冲重置后也会重新放回。调用方持有 t.mu。
func (t *thread) liveQuiescentLocked() bool {
	if t.live.PlanProposal != nil || t.live.working {
		return false
	}
	for id := range t.live.pendingUI {
		if _, ok := t.hostUI[id]; !ok {
			return false
		}
	}
	return true
}

// touchAgent 节流地记录 agent 活动（每 orb 至多 5s 一次）。
func (s *Service) touchAgent(orbID string) {
	if orbID == "" {
		return
	}
	s.mu.Lock()
	now := time.Now()
	if now.Sub(s.touched[orbID]) < 5*time.Second {
		s.mu.Unlock()
		return
	}
	s.touched[orbID] = now
	s.mu.Unlock()
	s.go_(func(ctx context.Context) { s.orbs.TouchAgent(ctx, orbID) })
}

// touchUser 节流地记录一次用户交互（每 orb 至多 1s 一次：终端按键每次都是一条 cmd）。
func (s *Service) touchUser(orbID string) {
	if orbID == "" {
		return
	}
	s.mu.Lock()
	now := time.Now()
	if now.Sub(s.userTouch[orbID]) < time.Second {
		s.mu.Unlock()
		return
	}
	s.userTouch[orbID] = now
	s.mu.Unlock()
	s.go_(func(ctx context.Context) { s.orbs.TouchUser(ctx, orbID) })
}

// ---- orb 事件 ----

// eventQueue 把 orbs 的事件回调转到单个 goroutine 顺序处理（回调可能发生在 orbs 的锁或事务内）。
type eventQueue struct {
	mu   sync.Mutex
	q    []queuedEvent
	wake chan struct{}
}

// queuedEvent 是队列里的一项：done 非 nil 时是屏障（barrier），不调用处理函数，轮到它时关闭 done。
type queuedEvent struct {
	ev   OrbEvent
	done chan struct{}
}

func (e *eventQueue) init() { e.wake = make(chan struct{}, 1) }

func (e *eventQueue) push(ev OrbEvent) { e.add(queuedEvent{ev: ev}) }

// barrier 返回一个通道：在它之前入队的事件全部处理完时关闭（处理 goroutine 退出时不再关闭）。
func (e *eventQueue) barrier() <-chan struct{} {
	done := make(chan struct{})
	e.add(queuedEvent{done: done})
	return done
}

func (e *eventQueue) add(it queuedEvent) {
	e.mu.Lock()
	e.q = append(e.q, it)
	e.mu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *eventQueue) run(ctx context.Context, fn func(context.Context, OrbEvent)) {
	for {
		e.mu.Lock()
		q := e.q
		e.q = nil
		e.mu.Unlock()
		for _, it := range q {
			if it.done != nil {
				close(it.done)
				continue
			}
			fn(ctx, it.ev)
		}
		if len(q) > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
		}
	}
}

// ReconcileOwnerStop 停机提交后唤醒暂存回答的等待者、刷新额度等待，不依赖随后是否有状态变化。
func (s *Service) ReconcileOwnerStop(orbID string) {
	h := s.heldAnswers.Load()
	if h == nil && !s.RecoveryEnabled() {
		return
	}
	ids, err := s.st.Reader().ListThreadIDsByOrb(s.ctx, &orbID)
	if err != nil {
		slog.Warn("threads: 读取停机环境线程失败", "orb", orbID, "err", err)
		return
	}
	for _, id := range ids {
		if h != nil {
			h.reconcile(id)
		}
		if s.RecoveryEnabled() {
			s.Publish(s.ctx, id)
		}
	}
}

func (s *Service) handleOrbEvent(ctx context.Context, ev OrbEvent) {
	if ev.Kind == OrbEventLinkedRepos {
		// 只有挂载清单或状态变化：线程状态不受影响，重推该 orb 上各线程（linkedRepos 随之更新）
		rows, err := s.st.Q.ListThreadsByOrb(ctx, &ev.OrbID)
		if err != nil {
			slog.Warn("threads: 读取 orb 线程失败", "orb", ev.OrbID, "err", err)
			return
		}
		for _, r := range rows {
			s.Publish(ctx, r.ID)
		}
		return
	}
	if ev.Kind == OrbEventSetup || ev.Kind == OrbEventServices || ev.Kind == OrbEventDesktop || ev.Kind == OrbEventPool || ev.Kind == OrbEventPressure || ev.Kind == OrbEventMissing ||
		ev.Kind == OrbEventConfigKept {
		// 只有运行记录 / 服务镜像变化：线程状态不受影响。事件里的 orb 行可能早于随后的状态变化，重读一次再推送，
		// 也不覆盖状态缓存。
		if o, err := s.st.Q.GetOrb(ctx, ev.OrbID); err == nil {
			s.out().Orb(s.orbAPI(ctx, o))
		}
		return
	}
	// 状态缓存只信两个来源：状态变化事件的目标状态，或库里的当前行。link_up / link_down 事件携带的
	// orb 快照可能早于其后的状态变化（例如 link 连上时还在 connecting，事件送达时已 failed），
	// 用它覆盖缓存会把线程推回 provisioning。
	// 状态事件按 Seq 排序：比已应用的旧的事件来自更早提交的变化，丢弃（CP9）。
	var state string
	if ev.Kind == OrbEventState && ev.To != "" {
		maintenance := false
		if ev.To == orbStateFailed {
			// 失败事件的 detail 记着它是不是回收维护唤醒里的失败（orbs.DetailMaintenance）：按这次事件读，不读当前行
			n, err := s.st.Q.GetOrbEventMaintenance(ctx, ev.Seq)
			if err != nil {
				slog.Warn("threads: 读取 orb 失败事件失败", "orb", ev.OrbID, "seq", ev.Seq, "err", err)
			}
			maintenance = n != 0
		}
		if !s.applyOrbState(ev.OrbID, ev.To, ev.Seq, maintenance) {
			if ev.To == orbs.StateStopping {
				// 状态已过时，停机事务写下的回答结局仍然有效。
				s.ReconcileOwnerStop(ev.OrbID)
			}
			slog.Debug("threads: 丢弃过时的 orb 状态事件", "orb", ev.OrbID, "to", ev.To, "seq", ev.Seq)
			return
		}
		state = ev.To
		if orbGoingDown(state) && s.runnerAgent != nil {
			// M21：runner 离线定时器到期（→ stopped）或 orb 停机 / 删除：清掉这台上全部线程的 SSH 公钥。link 断开的宽限期内
			// 状态不变、登记保留；重连后的 agent.start（幂等）回同一把公钥。
			s.runnerAgent.DropOrbKeys(ev.OrbID)
		}
	} else {
		// link 事件与启动对账的重读事件（orbEventResync）：状态取库里的当前行
		r, err := s.st.Q.GetOrbStateSeq(ctx, ev.OrbID)
		if err != nil {
			slog.Warn("threads: 读取 orb 失败", "orb", ev.OrbID, "err", err)
			return
		}
		s.applyOrbState(ev.OrbID, r.State, r.Seq, r.Maintenance != 0)
		state = s.orbState(ev.OrbID)
	}

	rows, err := s.st.Q.ListThreadsByOrb(ctx, &ev.OrbID)
	if err != nil {
		slog.Warn("threads: 读取 orb 线程失败", "orb", ev.OrbID, "err", err)
		return
	}
	// 推送给客户端的 orb 同样取库里的当前行，不用事件携带的（可能过时的）快照
	o, err := s.st.Q.GetOrb(ctx, ev.OrbID)
	if err != nil {
		return
	}
	s.out().Orb(s.orbAPI(ctx, o))
	// 进入或离开 failed 时 Thread.error 随之出现 / 消失，即使线程状态本身没变（例如原本就是 error）也要推送
	failedEdge := ev.Kind == OrbEventState && (ev.To == orbStateFailed || ev.From == orbStateFailed)
	var stopped *heldQueue
	if ev.Kind == OrbEventState && ev.To == orbs.StateStopping {
		stopped = s.heldAnswers.Load()
	}
	// M39 回收的删盘窗口里暂持了消息的线程：deleted 事件把它们与 orb 解绑后启动恢复（全部线程都解绑之后，恢复才能以
	// orb 为单位带上全部线程）
	var restore []*thread
	for _, r := range rows {
		if stopped != nil {
			stopped.reconcile(r.ID)
		}
		t, err := s.get(ctx, r.ID)
		if err != nil {
			continue
		}
		t.mu.Lock()
		if t.orbID != ev.OrbID {
			// 查库之后线程换了 orb：旧 orb 的事件与它无关；反过来，新 orb 的由 rebound 接着启动
			t.mu.Unlock()
			continue
		}
		if (state == orbStateStopped || state == orbStateFailed || state == orbStateDeleted) && !orbs.IsRunner(o) {
			// runner 离线也记作 stopped，但它的进程还在跑，重连后接着用
			s.endLostProcLocked(t, state)
		}
		if orbGoingDown(state) && state != orbStateFailed && state != orbStateDeleted {
			s.recheckResumedLocked(ctx, t)
		}
		switch {
		case state == orbStateDeleted:
			t.orbID = ""
			t.agent = nil
			t.stopping = false
			t.wakeAfterStart = false
			s.setAgentStatusLocked(t, apigen.AgentStatusNone)
			t.unsynced = false
			s.resetLiveLocked(t)
			_ = s.st.Q.SetThreadOrb(ctx, db.SetThreadOrbParams{OrbID: nil, UpdatedAt: s.now(), ID: t.id})
			s.broadcastLiveResetLocked(t, true)
			s.recheckResumedLocked(ctx, t)
			s.publish(ctx, t.id)
			if len(t.swapHeld) > 0 {
				restore = append(restore, t)
			}
		case ev.Kind == OrbEventLinkDown:
			// agent 仍在 orbd 中运行；重连后它会重新上报 ready。这条 link 的断开可能晚于新 link 上的 ready 才送达
			// （唤醒时控制面先关旧 link、orbd 随即重连），那时不能再退回 starting：ready 每条流只报一次。
			// 在 t.mu 里比较：新 link 的 ready 要拿到 t.mu 才生效，此刻没有更新的 link，它就一定在这之后
			if t.agentStatus == apigen.AgentStatusReady && s.orbs.LinkGen(ev.OrbID) <= ev.Link {
				s.setAgentStatusLocked(t, apigen.AgentStatusStarting)
			}
		}
		if orbGoingDown(state) && len(t.queue) > 0 {
			s.dropPassiveLocked(t, "orb "+state)
		}
		if state == orbStateReady {
			s.startAnswerWaitLocked(t)
		}
		if !orbSuspended(state) {
			s.flushAnswersLocked(t)
		}
		if !orbSuspended(state) && t.agentReady() {
			if len(t.queue) > 0 {
				// orb 暂停期间（或缓存滞后时）就绪的 agent 留下的排队命令：现在可以下发（先补发挂起的 reload_plugins）
				s.onReadyLocked(ctx, t)
			} else {
				// M13 6.3：冻结期间改了配置、解冻时会话本就静止，不会再有 session_settled：在这里补发
				s.reloadPluginsLocked(t)
			}
		}
		if !s.recompute(ctx, t) && failedEdge {
			s.publish(ctx, t.id)
		}
		t.mu.Unlock()
	}
	s.restoreHeldAfterDelete(ctx, restore)
	if state == orbStateReady && (ev.Kind == OrbEventLinkUp || ev.To == orbStateReady) {
		s.startOrbThreads(ctx, rows)
	}
}

// startOrbThreads 在 orb 就绪后启动它上面该启动的线程的 agent（rows 是该 orb 的全部线程）。
func (s *Service) startOrbThreads(ctx context.Context, rows []db.Thread) {
	for _, r := range rows {
		busy := r.State == StateWorking || r.State == StateAwaitingInput
		if r.Kind == KindWork {
			if t, err := s.get(ctx, r.ID); err == nil {
				s.scheduleWorkStart(t, busy)
			}
			continue
		}
		if r.ArchivedAt != nil && !busy {
			continue
		}
		// 协调对话按需启动（每个都是一个上百 MB 的 omp）：只启动重启前正忙、尚未启动过、或有排队命令的；
		// 其余在收到命令（Command / Deliver）或被唤醒（Wake）时才起 agent。主线例外：它常驻，随时能立即回复。
		if r.Main == 0 && !busy && r.State != StateProvisioning && !s.hasQueued(ctx, r.ID) {
			continue
		}
		s.scheduleStart(r.ID)
	}
}
