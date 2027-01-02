// Package schedule 是 M9 定时：一张表、一个调度器、两种触发动作——
//   - thread：到点向一个已有线程追加提示词（threads.Deliver，自动化身份）；
//   - new_thread：每次运行用固定提示词新建一个线程（threads.Create），并按 keepLast 自动归档旧线程。
//
// 并发约定：定义的增删改、到点触发、手动触发与事件处理（ack、线程状态变化、回合终态、投递超时）全部在 loopMu 下串行执行，
// 「同一定时的未结束运行数」由此做到先查后插而不需要唯一索引。Observer 回调与 ack 在线程服务持锁时同步调用，
// 只入队（mu），由 Run 的循环或下一次 Tick 处理。锁顺序 loopMu → mu。测试用注入的时钟与定时器驱动，不 sleep。
//
// 运行的终态（契约 C1.5 / C1.6）：本进程投递的运行带标签（运行 id），只按 threads 的 TurnEnded 结算，线程的
// idle 只是候选；重启后恢复的运行没有标签，按已入库转录推断（Threads.RecoveredOutcomeMatch）。
package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// Config 是调度器参数。
type Config struct {
	// Now 默认 time.Now。
	Now func() time.Time
	// AfterFunc 默认 time.AfterFunc；测试注入以手动触发。
	AfterFunc func(d time.Duration, f func()) (stop func())
	// DeliverTimeout 是线程内定时等 omp 应答的上限（默认 10m）。
	DeliverTimeout time.Duration
	// MaxFailures 是连续失败多少次后自动暂停（默认 3）。
	MaxFailures int
	// Changed 在某个定时的定义或运行记录变化后调用（契约 C7.2，调用时不持 mu）；nil = 不推送。
	Changed func(scheduleID string)
	// HandOff 在开着“交给助手”的 new_thread 运行结束（完成、出错、被中断；投递失败除外）时调用（M19 步骤 3.3，
	// 调用时不持 mu）；nil = 不交接。安静结束（[SILENT]）的完成不交接。
	HandOff func(ctx context.Context, h HandOff)
	// SSHGate / LocalGate 执行运行前闸门（经 SSH 网关 / 在控制面本机沙箱里）；nil = 对应执行位置不可用：不能保存
	// 这类闸门，已有的按执行失败处理（照常运行）。
	SSHGate   SSHGate
	LocalGate LocalGate
	// Go 在后台执行闸门（默认 `go f()`）；测试注入同步执行。
	Go func(f func())
	// PublicURL 是控制面的对外地址，用来拼入站 Webhook 的调用地址（M31）。
	PublicURL string
	// Box 封存入站 Webhook 的签名密钥（M31）；nil = 不能设置签名密钥，已有签名密钥的 Webhook 调用一律失败。
	Box *secrets.Box
}

// HandOffTextRunes 是 HandOff.Text 的上限。
const HandOffTextRunes = 4000

// OutcomeSupplement 是对已经交出的结果的补充：Text 只有补充的部分，不是又运行了一次。
const OutcomeSupplement = "supplement"

// HandOff 是一次交给助手的运行结果（定时与 GitHub 触发规则共用，由 coord.PostToMain 收进主线）。
type HandOff struct {
	// Kind 是 schedule 或 trigger；SourceID / SourceName 是定时或触发规则的 id 与名字。
	Kind, SourceID, SourceName string
	// ThreadID 是运行线程；Outcome 是 completed / failed / aborted，或 OutcomeSupplement；Text 是该回合的最终回复（可空，收件时补取）。
	ThreadID, Outcome, Text, Error string
	// Restricted 为真表示运行由不可信的外部输入驱动（入站 Webhook，M31；不可信的 GitHub 触发线程）：结果只交给受限的主线一轮。
	Restricted bool
	// BotID 是结果交给哪个 Bot 的主线（M44：定时 / 触发规则的 bot_id；入站 Webhook 的运行跟随它所属的定时）；"" = 主 Bot。
	BotID string
}

// Threads 是调度器需要的线程能力（*threads.Service 实现）。
type Threads interface {
	Get(ctx context.Context, id string) (apigen.Thread, error)
	Deliver(ctx context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error)
	Publish(ctx context.Context, threadID string)
	Create(ctx context.Context, p threads.CreateParams) (apigen.Thread, error)
	Archive(ctx context.Context, id string) error
	// RecoveredOutcomeMatch 从已入库的转录推断一次重启前已下发的投递的终态（补充契约 C1.6）：
	// 锚点是 ts >= since、match(正文) 为真的第一条 user 消息。
	RecoveredOutcomeMatch(ctx context.Context, threadID, tag string, match func(text string) bool, since int64) (threads.TurnEvent, bool, error)
	// EntriesCurrent 报告线程的会话记录有没有追平：再等也不会有新条目。
	EntriesCurrent(ctx context.Context, threadID string) (bool, error)
}

// Orbs 是保留策略回收独占 orb 用的能力（*orbs.Service 实现）。
type Orbs interface {
	// DeleteUnused 在除 except 之外没有任何线程（含已归档的）引用 orb 时删除它，判定与删除同一事务。
	DeleteUnused(ctx context.Context, orbID, except string) (bool, error)
}

// Notifier 补发线程状态机看不到的失败（*notify.Service 实现）；threadID 可为空。
type Notifier interface {
	Post(ctx context.Context, threadID, title, body string) error
}

// Input 是定时的定义（REST、协调者与 orb 内方法共用）；字符串空值 = 未给出。
type Input struct {
	Name, Kind, Cron, Every, Timezone, Prompt string
	At, EndsAt                                *int64
	Enabled                                   *bool
	Mode, ThreadID                            string
	// 以下仅 new_thread。
	ProjectID, SpaceID, ThinkingLevel, Provider, OrbType, Overlap string
	// Role 是新线程开场的 omp 模型 role（与 Model 互斥）。
	Role     string
	Model    *apigen.ModelRef
	KeepLast *int
	// HandToAssistant 仅 new_thread：运行结果交给助手的主线；更新时 nil = 沿用现值。
	HandToAssistant *bool
	// Gate 是运行前闸门；nil = 不设（整份替换：更新时 nil 即去掉）。agent 定义时不能给，agent 改写时沿用现值。
	Gate *apigen.ScheduleGate
	// IfRev 非 nil 时只在定时当前 rev 等于它时才替换（契约 C7.1，仅 REST 的两个 PUT 使用）；nil = 不做版本检查。
	IfRev *int64
	// BotID 是定时的归属 Bot（M44）：交给助手时投给它的主线，Bot 归档时随之暂停。nil = 未给出（新建取主 Bot，
	// 更新沿用现值）；"" = 主 Bot。主线上的提醒固定归该主线的 Bot（给出时须一致，没给时自动取）。
	BotID *string
	// SelfInitiated 仅本对话（thread 模式）且由 agent 定义：助手自己决定盯的提醒（主人没有要求，M55）。
	// nil = 新建时为假、更新时沿用现值；主人改写时恒清零。
	SelfInitiated *bool
	// ShowInThreadList 仅 new_thread：Bot 建的无项目、无 Space 定时开出的线程照普通线程进线程侧栏（缺省是 Bot 线程，
	// 见 botOnlyRuns）。nil = 新建时为假、更新时沿用现值。
	ShowInThreadList *bool
	// CoordinatorSpaceID 仅 thread 模式且由 agent 定义：定义它的 Space 协调者所属的 Space。目标线程离开该 Space 的范围时
	// 定时自动暂停（ScopeChanged）。别的 agent 或主人改写后清空。
	CoordinatorSpaceID string
}

// botOnlyRuns 是定时开出的线程是否为 Bot 线程（threads.bot_only）：Bot 用 set_schedule 建的 new_thread 定时（created_by
// = agent、没有 space_id，与 loop.go 记 Bot 来源的谓词同一支）没有项目、没有要求进线程列表时为真。主人建的或改过的
// （created_by = user）一律显示，交给助手的主人定时也是。
func botOnlyRuns(r db.Schedule) bool {
	return r.Mode == ModeNewThread && r.CreatedBy == createdByAgent && r.SpaceID == nil && r.ProjectID == nil &&
		r.ShowInThreadList == 0
}

// Filter 是 List 的过滤条件；空串 = 不限。NoProject 只列没有项目的 new_thread 定时。
type Filter struct {
	Mode, ProjectID, SpaceID, ThreadID string
	NoProject                          bool
}

// 错误码。
const (
	CodeInvalidSchedule  = "invalid_schedule"
	CodeScheduleNotFound = "schedule_not_found"
	CodeScheduleBusy     = "schedule_busy"
	CodeThreadArchived   = "thread_archived"
	CodeNameTaken        = "schedule_name_taken"
	CodeScheduleLimit    = "schedule_limit"
	CodeScheduleConflict = "schedule_conflict"
	CodeNotFound         = "not_found"
	CodeConflict         = "conflict"
	// 入站 Webhook（M31）的调用方错误。
	CodeBadSignature    = "bad_signature"
	CodeSchedulePaused  = "schedule_paused"
	CodeProjectArchived = "project_archived"
	CodeInvalidRequest  = "invalid_request"
	CodeUnavailable     = "unavailable"
	createdByUser       = "user"
	createdByAgent      = "agent"
	maxEnabledSchedules = 200
	// maxAgentEnabledSchedules 是 agent 定义的启用中定时上限（契约 C6.2）。
	maxAgentEnabledSchedules = 20
	// maxMainSchedules 是主线上线程内定时（提醒）的条数上限；其余线程至多一条。
	maxMainSchedules = 50
	// minAgentNewThreadGap 是 agent 定义的 new_thread 定时相邻两次触发的最小间隔（契约 C6.2）。
	minAgentNewThreadGap = 15 * time.Minute
	// agentCronSamples 是校验 agent 定义的 cron 间隔时取的触发次数。
	agentCronSamples = 7
	// recoverSettleTimeout 是恢复运行从第一次「线程已静止但转录里还推断不出终态」起等可验证终态的上限，
	// 超时记 outcome_unknown（不计连续失败；补充契约 C1.6）。
	recoverSettleTimeout = 10 * time.Minute
	// recoverRetryDelay 是到了 recoverSettleTimeout 却没查成会话记录时，隔多久再查。
	recoverRetryDelay     = time.Minute
	keepRuns              = 200
	defaultDeliverTimeout = 10 * time.Minute
	defaultMaxFailures    = 3
	// overlapCap 是 overlap = allow 时同一定时并存的未结束运行上限。
	overlapCap = 3
	// lateAfter 之后才到点处理的运行记为 catchup。
	lateAfter = 60 * time.Second
	// staleAfter 之前开始、至今未结束的运行在恢复时记为 stale。
	staleAfter = 24 * time.Hour
	// requeueWithin 内（按计划时刻算）重启前没投出的线程内运行在恢复时重投一次（M40 D1），更早的记 interrupted。
	requeueWithin = time.Hour
	// maxArm 是定时器的最长延迟（防时钟跳变）。
	maxArm = time.Hour
	// maxRunError 是运行记录里错误文本的上限（字符）。
	maxRunError = 500
)

// 运行状态与触发方式（与 apigen 同值）。
const (
	runPending    = "pending"
	runRunning    = "running"
	runNeedsInput = "needs_input"
	runCompleted  = "completed"
	runFailed     = "failed"
	runSkipped    = "skipped"

	triggerSchedule = "schedule"
	triggerCatchup  = "catchup"
	triggerManual   = "manual"
	triggerWebhook  = "webhook"

	pausedUser     = "user"
	pausedFailures = "failures"
	pausedArchived = "archived"
	// pausedOutOfScope：Space 协调者设的线程内定时，目标线程已离开该 Space 的范围（PauseSchedulesOutOfScope）
	pausedOutOfScope = "out_of_scope"
	pausedDone       = "done"
)

// Error 是定时的业务错误；API 层按 Code 映射 HTTP 状态。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

var errScheduleNotFound = &Error{Code: CodeScheduleNotFound, Message: "schedule not found"}

// Service 是调度器。
type Service struct {
	cfg  Config
	st   *store.Store
	th   Threads
	orbs Orbs
	n    Notifier

	// loopMu 串行化定义的增删改、触发与事件处理；读最早触发时间并替换定时器也只在持有它时进行（契约 C8）。
	loopMu sync.Mutex

	mu sync.Mutex
	// open 是线程 → 该线程上未结束的运行（按登记顺序；主线可有多条提醒同时未结束。启动时由 ListOpenScheduleRuns 重建）。
	open map[string][]string
	// pending 是等 omp 应答的线程内投递（运行 id → 投递）。
	pending map[string]*delivery
	// tagged 是本进程带标签投递的运行（运行 id → 定时 id）：终态只由 TurnEnded 结算（契约 C1.5）。
	tagged map[string]string
	// recovered 是重启后重新登记的运行（运行 id → 恢复信息）：终态由 RecoveredOutcomeMatch 推断（契约 C1.6 / C1.7）。
	recovered map[string]*recoveredRun
	// creating 是进行中的 new_thread 建线程数：期间的状态事件一律入队（新线程还没登记进 open）。
	creating int
	queue    []event
	tickDue  bool
	stopArm  func()
	wake     chan struct{}

	// 以下只在持 loopMu 时读写：到期事务持续失败时不热转、不挡其余定时。
	// fireFails 是触发事务连续失败的定时（id → 失败次数与隔离到期时刻）：隔离期内 tick 跳过它。
	fireFails map[string]fireFail
	// quotaNotices 仅用于对比一次性定时已发布的待补信息。是否应补跑始终由库中的记录决定。
	quotaNotices map[string]quotaNotice
	// listStall 是读到期列表 / 最早触发时间连续失败时的退避时长（成功即清零）。
	listStall time.Duration
	// holdUntil 非 0 表示上一轮 tick 之后剩下的已到期定时都暂不处理（在隔离期，或读库失败退避中）：
	// 定时器不早于此时（毫秒）为它们醒来，更早到期的其他定时照常。
	holdUntil int64

	// localGates / sshGates 限制同时执行与排队的运行前闸门（本机沙箱 / 经 SSH 网关）。
	localGates, sshGates *gateLimiter
	// life 是服务生命期的 ctx：闸门不随触发它的请求结束，但随 Run 的 ctx（服务停机）取消。
	life     context.Context
	stopLife context.CancelFunc

	// 测试钩子（nil = 不调用）。
	// afterMinNext 在 armLocked 读到最早触发时间之后、取 mu 之前调用（契约 C8）。
	afterMinNext func()
	// afterCheckTarget 在 createLocked / updateLocked 的目标预检之后、写库事务之前调用（契约 C4）。
	afterCheckTarget func()
	// afterWebhookAuth 在 TriggerWebhook 通过凭据校验之后、插入运行之前调用（M31：撤销与调用的串行）。
	afterWebhookAuth func()
}

type delivery struct {
	runID, scheduleID, threadID string
	cancel                      func() bool
	stop                        func()
}

// recoveredRun 是一次恢复运行的推断参数。
type recoveredRun struct {
	scheduleID, threadID string
	// match 认出该运行投递的头行（runAnchor）；since 是运行开始时刻（毫秒）。
	match func(text string) bool
	since int64
	// waiting 为真表示线程已静止过、但转录里还推断不出终态：之后每批条目入库都重查一次（契约 C1.7）。
	waiting bool
	// stop 撤掉兜底超时（waiting 首次置真时上）。
	stop func()
}

type evKind int

const (
	evState evKind = iota
	evAck
	evTimeout
	// evTurn 是带标签投递的终态（TurnEnded）。
	evTurn
	// evRecheck 是恢复运行所在线程有新条目入库（EntriesAppended）。
	evRecheck
	// evRecovery 是工作线程的额度恢复登记发生变化。
	evRecovery
	// evSettleTimeout 是恢复运行等可验证终态超时。
	evSettleTimeout
	// evGate 是一次运行前闸门执行完毕。
	evGate
	// evSupplement 是运行结算之后 agent 又补充了一段。
	evSupplement
)

type event struct {
	kind            evKind
	threadID, state string
	promptError     bool
	runID           string
	err             error
	turn            threads.TurnEvent
	// gate 是 evGate 的闸门结果。
	gate *gateDone
}

// New 创建调度器；Run 之前不触发任何定时。
func New(cfg Config, st *store.Store, th Threads, orbs Orbs, n Notifier) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	if cfg.DeliverTimeout <= 0 {
		cfg.DeliverTimeout = defaultDeliverTimeout
	}
	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = defaultMaxFailures
	}
	if cfg.Go == nil {
		cfg.Go = func(f func()) { go f() }
	}
	life, stopLife := context.WithCancel(context.Background())
	return &Service{
		cfg: cfg, st: st, th: th, orbs: orbs, n: n,
		open:         map[string][]string{},
		pending:      map[string]*delivery{},
		tagged:       map[string]string{},
		recovered:    map[string]*recoveredRun{},
		wake:         make(chan struct{}, 1),
		fireFails:    map[string]fireFail{},
		quotaNotices: map[string]quotaNotice{},
		localGates:   newGateLimiter(localGateWorkers, localGateQueue),
		sshGates:     newGateLimiter(sshGateWorkers, sshGateQueue),
		life:         life,
		stopLife:     stopLife,
	}
}

// InputFromAPI 把请求体转换成 Input。
func InputFromAPI(in apigen.ScheduleInput) Input {
	out := Input{
		Name: deref(in.Name), Kind: string(in.Kind), Cron: deref(in.Cron), Every: deref(in.Every), Timezone: deref(in.Timezone),
		Prompt: in.Prompt, At: in.At, EndsAt: in.EndsAt, Enabled: in.Enabled, ThreadID: deref(in.ThreadID),
		ProjectID: deref(in.ProjectID), SpaceID: deref(in.SpaceID), Role: deref(in.Role), ThinkingLevel: deref(in.ThinkingLevel),
		Provider: deref(in.Provider), OrbType: deref(in.OrbType), Model: in.Model, KeepLast: in.KeepLast,
		IfRev: in.IfRev, HandToAssistant: in.HandToAssistant, Gate: in.Gate, BotID: in.BotID,
	}
	if in.Mode != nil {
		out.Mode = string(*in.Mode)
	}
	if in.Overlap != nil {
		out.Overlap = string(*in.Overlap)
	}
	return out
}

// ---- 定义 ----

// Put 新建（id 为空，须给 Mode）或替换定时。替换时目标（mode / threadId / projectId）不可改，保留 id 与
// run_count，清零 failures 与 paused_reason，重算 next_run_at。新建时忽略 IfRev。
func (s *Service) Put(ctx context.Context, id string, in Input, createdBy string) (apigen.Schedule, error) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	if id == "" {
		switch in.Mode {
		case "":
			return apigen.Schedule{}, invalid("mode is required")
		case ModeThread:
			if in.ThreadID == "" {
				return apigen.Schedule{}, invalid("threadId is required for mode thread")
			}
		}
		in.IfRev = nil
		return s.createLocked(ctx, in, createdBy)
	}
	return s.updateLocked(ctx, id, in, createdBy)
}

// PutForThread 设置线程的线程内定时（至多一个）：已有则替换，否则新建。主线可有多条提醒，回 conflict（改用 /schedules）。
// IfRev（契约 C7.1）：0 = 只在线程没有定时时新建；非 0 = 只在现有定时的 rev 等于它时替换（没有定时同样冲突）。
func (s *Service) PutForThread(ctx context.Context, threadID string, in Input, createdBy string) (apigen.Schedule, error) {
	if in.Mode != "" && in.Mode != ModeThread {
		return apigen.Schedule{}, invalid("a thread schedule has mode thread")
	}
	if in.ThreadID != "" && in.ThreadID != threadID {
		return apigen.Schedule{}, invalid("threadId does not match the thread")
	}
	in.Mode, in.ThreadID = ModeThread, threadID
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	if err := s.rejectMain(ctx, threadID); err != nil {
		return apigen.Schedule{}, err
	}
	cur, err := s.st.Q.GetScheduleByThread(ctx, threadID)
	switch {
	case err == nil:
		if in.IfRev != nil && *in.IfRev == 0 {
			return apigen.Schedule{}, errf(CodeScheduleConflict, "the thread already has a schedule")
		}
		return s.updateLocked(ctx, cur.ID, in, createdBy)
	case errors.Is(err, sql.ErrNoRows):
		if in.IfRev != nil && *in.IfRev != 0 {
			return apigen.Schedule{}, errf(CodeScheduleConflict, "the schedule no longer exists")
		}
		in.IfRev = nil
		return s.createLocked(ctx, in, createdBy)
	default:
		return apigen.Schedule{}, err
	}
}

func (s *Service) createLocked(ctx context.Context, in Input, createdBy string) (apigen.Schedule, error) {
	if createdBy != createdByAgent {
		createdBy = createdByUser
	}
	if createdBy == createdByAgent && in.Mode == ModeNewThread && in.Overlap != "" && in.Overlap != OverlapSkip {
		return apigen.Schedule{}, invalid("agent-defined new_thread schedules cannot overlap (overlap must be skip)")
	}
	if createdBy == createdByAgent && in.Gate != nil {
		return apigen.Schedule{}, invalid("agents cannot set a pre-run gate")
	}
	now := s.cfg.Now()
	norm, loc, err := Validate(in, now)
	if err != nil {
		return apigen.Schedule{}, err
	}
	if createdBy == createdByAgent && norm.Mode == ModeNewThread {
		if err := checkAgentGap(norm, loc, now); err != nil {
			return apigen.Schedule{}, err
		}
	}
	if err := s.checkTarget(ctx, norm); err != nil {
		return apigen.Schedule{}, err
	}
	if err := s.checkGate(ctx, norm, ""); err != nil {
		return apigen.Schedule{}, err
	}
	if s.afterCheckTarget != nil {
		s.afterCheckTarget()
	}
	enabled := norm.Enabled == nil || *norm.Enabled
	var next *int64
	var paused *string
	if enabled {
		if next = firstRun(norm, loc, now); next == nil && norm.Kind != KindManual {
			return apigen.Schedule{}, invalid("the schedule would not fire before endsAt")
		}
	} else {
		paused = new(pausedUser)
	}
	nowMs := now.UnixMilli()
	p := db.InsertScheduleParams{
		ID: ids.New("sch"), Mode: norm.Mode, Name: norm.Name, Kind: norm.Kind, Spec: norm.spec(), Timezone: norm.Timezone,
		EndsAt: norm.EndsAt, Prompt: norm.Prompt, Enabled: enabled, PausedReason: paused, NextRunAt: next,
		CreatedBy: createdBy, CreatedAt: nowMs, UpdatedAt: nowMs, Overlap: OverlapSkip, KeepLast: defaultKeepLast,
	}
	if norm.Kind == KindOnce {
		p.RunAt = norm.At
	}
	if createdBy == createdByAgent && norm.Mode == ModeThread && norm.SelfInitiated != nil && *norm.SelfInitiated {
		p.SelfInitiated = 1
	}
	setGate(&p.GateHost, &p.GateCommand, &p.GateTimeout, norm.Gate)
	if norm.Mode == ModeThread {
		p.ThreadID = new(norm.ThreadID)
		if createdBy == createdByAgent {
			p.CoordinatorSpaceID = optStr(norm.CoordinatorSpaceID)
		}
	} else {
		p.ProjectID, p.SpaceID = optStr(norm.ProjectID), optStr(norm.SpaceID)
		p.Role, p.Model, p.ThinkingLevel = optStr(norm.Role), modelStr(norm.Model), optStr(norm.ThinkingLevel)
		p.Provider, p.OrbType = optStr(norm.Provider), optStr(norm.OrbType)
		p.Overlap, p.KeepLast = norm.Overlap, int64(*norm.KeepLast)
		if norm.HandToAssistant != nil && *norm.HandToAssistant {
			p.HandToAssistant = 1
		}
		if norm.ShowInThreadList != nil && *norm.ShowInThreadList {
			p.ShowInThreadList = 1
		}
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		// Space 的存在性在写引用的事务里复核：与删除 Space 的事务串行，不留悬空引用（契约 C4）
		if err := checkSpaceTx(ctx, q, norm.SpaceID); err != nil {
			return err
		}
		// Bot 同样在事务里校验（不存在 / 已归档拒绝）；归档与本事务都在 loopMu 下，BotArchived 必在其前或其后
		bot, err := resolveBotTx(ctx, q, norm, nil)
		if err != nil {
			return err
		}
		p.BotID = bot
		if enabled {
			if err := checkLimit(ctx, q, createdBy); err != nil {
				return err
			}
		}
		if norm.Mode == ModeThread {
			// 库里的索引不唯一：每线程一条（主线按名字多条）由这里判定，定义的写入都在 loopMu 下，不会并发
			main, err := isMainThread(ctx, q, norm.ThreadID)
			if err != nil {
				return err
			}
			if main {
				if err := checkMainSchedule(ctx, q, norm.ThreadID, norm.Name, ""); err != nil {
					return err
				}
			} else if _, err := q.GetScheduleByThread(ctx, norm.ThreadID); err == nil {
				return errf(CodeConflict, "the thread already has a schedule")
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		} else if err := checkName(ctx, q, norm.Name, p.ProjectID, ""); err != nil {
			return err
		}
		return q.InsertSchedule(ctx, p)
	})
	if err != nil {
		return apigen.Schedule{}, err
	}
	s.changed(ctx, p.ID, norm.ThreadID)
	return s.Get(ctx, p.ID)
}

// updateLocked 整份替换定义；created_by 记最后一次定义它的一方（用户在界面里改回来也记 user）。
// in.IfRev 非 nil 时在读到现值之后比较（持 loopMu，定时行的写入都在 loopMu 下，比较即原子）。
func (s *Service) updateLocked(ctx context.Context, id string, in Input, createdBy string) (apigen.Schedule, error) {
	if createdBy != createdByAgent {
		createdBy = createdByUser
	}
	cur, err := s.getRow(ctx, id)
	if err != nil {
		if in.IfRev != nil && errors.Is(err, errScheduleNotFound) {
			return apigen.Schedule{}, errf(CodeScheduleConflict, "the schedule no longer exists")
		}
		return apigen.Schedule{}, err
	}
	if in.IfRev != nil && *in.IfRev != cur.Rev {
		return apigen.Schedule{}, errf(CodeScheduleConflict, "the schedule changed since it was loaded (rev %d)", cur.Rev)
	}
	if in.Mode != "" && in.Mode != cur.Mode {
		return apigen.Schedule{}, invalid("mode cannot be changed")
	}
	if in.ThreadID != "" && in.ThreadID != deref(cur.ThreadID) {
		return apigen.Schedule{}, invalid("threadId cannot be changed")
	}
	if in.ProjectID != "" && in.ProjectID != deref(cur.ProjectID) {
		return apigen.Schedule{}, invalid("projectId cannot be changed")
	}
	in.Mode = cur.Mode
	if cur.Mode == ModeThread {
		in.ThreadID = deref(cur.ThreadID)
	} else {
		// 项目已在库里，不再复核其存在性与归档状态（项目被归档时触发会记 project_archived）
		in.ProjectID = ""
	}
	agentNew := createdBy == createdByAgent && cur.Mode == ModeNewThread
	if agentNew {
		if err := keepAgentPolicy(&in, cur); err != nil {
			return apigen.Schedule{}, err
		}
	}
	if createdBy == createdByAgent {
		// 闸门只由主人设置：agent 改写时沿用现值
		in.Gate = gateOf(cur)
	}
	now := s.cfg.Now()
	norm, loc, err := Validate(in, now)
	if err != nil {
		return apigen.Schedule{}, err
	}
	if agentNew {
		if err := checkAgentGap(norm, loc, now); err != nil {
			return apigen.Schedule{}, err
		}
	}
	if err := s.checkTarget(ctx, norm); err != nil {
		return apigen.Schedule{}, err
	}
	if createdBy != createdByAgent {
		if err := s.checkGate(ctx, norm, deref(cur.ProjectID)); err != nil {
			return apigen.Schedule{}, err
		}
	}
	if s.afterCheckTarget != nil {
		s.afterCheckTarget()
	}
	enabled := norm.Enabled == nil || *norm.Enabled
	var next *int64
	var paused *string
	if enabled {
		if next = firstRun(norm, loc, now); next == nil && norm.Kind != KindManual {
			return apigen.Schedule{}, invalid("the schedule would not fire before endsAt")
		}
	} else {
		paused = new(pausedUser)
	}
	p := db.UpdateScheduleDefParams{
		ID: id, Name: norm.Name, Kind: norm.Kind, Spec: norm.spec(), Timezone: norm.Timezone, EndsAt: norm.EndsAt,
		Prompt: norm.Prompt, Enabled: enabled, PausedReason: paused, NextRunAt: next, UpdatedAt: now.UnixMilli(),
		Overlap: OverlapSkip, KeepLast: defaultKeepLast, CreatedBy: createdBy,
	}
	// 来源声明：主人在界面里改过就算主人的；agent 改写时沿用现值，显式给出时覆盖
	if createdBy == createdByAgent {
		p.SelfInitiated = cur.SelfInitiated
		if norm.SelfInitiated != nil {
			p.SelfInitiated = 0
			if *norm.SelfInitiated {
				p.SelfInitiated = 1
			}
		}
		if cur.Mode == ModeThread {
			p.CoordinatorSpaceID = optStr(norm.CoordinatorSpaceID)
		}
	}
	if norm.Kind == KindOnce {
		p.RunAt = norm.At
	}
	setGate(&p.GateHost, &p.GateCommand, &p.GateTimeout, norm.Gate)
	if cur.Mode == ModeNewThread {
		p.SpaceID, p.Role, p.Model = optStr(norm.SpaceID), optStr(norm.Role), modelStr(norm.Model)
		p.ThinkingLevel = optStr(norm.ThinkingLevel)
		p.Provider, p.OrbType = optStr(norm.Provider), optStr(norm.OrbType)
		p.Overlap, p.KeepLast = norm.Overlap, int64(*norm.KeepLast)
		// 交给助手：nil = 沿用现值
		p.HandToAssistant = cur.HandToAssistant
		if norm.HandToAssistant != nil {
			p.HandToAssistant = 0
			if *norm.HandToAssistant {
				p.HandToAssistant = 1
			}
		}
		// 进线程列表：nil = 沿用现值
		p.ShowInThreadList = cur.ShowInThreadList
		if norm.ShowInThreadList != nil {
			p.ShowInThreadList = 0
			if *norm.ShowInThreadList {
				p.ShowInThreadList = 1
			}
		}
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := checkSpaceTx(ctx, q, norm.SpaceID); err != nil {
			return err
		}
		// UpdateScheduleDef 整行替换：未给 BotID 时沿用现值
		bot, err := resolveBotTx(ctx, q, norm, cur.BotID)
		if err != nil {
			return err
		}
		p.BotID = bot
		switch {
		case enabled && !cur.Enabled:
			if err := checkLimit(ctx, q, createdBy); err != nil {
				return err
			}
		case enabled && createdBy == createdByAgent && cur.CreatedBy != createdByAgent:
			// 主人的启用中定时被 agent 改写后计入 agent 的上限（全局数不变）
			if err := checkAgentLimit(ctx, q); err != nil {
				return err
			}
		}
		if cur.Mode == ModeNewThread {
			if err := checkName(ctx, q, norm.Name, cur.ProjectID, id); err != nil {
				return err
			}
		} else if main, err := isMainThread(ctx, q, norm.ThreadID); err != nil {
			return err
		} else if main {
			if err := checkMainSchedule(ctx, q, norm.ThreadID, norm.Name, id); err != nil {
				return err
			}
		}
		n, err := q.UpdateScheduleDef(ctx, p)
		if err == nil && n == 0 {
			return errScheduleNotFound
		}
		return err
	})
	if err != nil {
		return apigen.Schedule{}, err
	}
	s.changed(ctx, id, deref(cur.ThreadID))
	return s.Get(ctx, id)
}

// keepAgentPolicy 是 agent 改写 new_thread 定时时的沿用规则（契约 C6.2）：overlap 空 = 沿用现值、给出则须等于现值；
// keepLast 空 = 沿用现值、给出则不得小于现值。
func keepAgentPolicy(in *Input, cur db.Schedule) error {
	switch {
	case in.Overlap == "":
		in.Overlap = cur.Overlap
	case in.Overlap != cur.Overlap:
		return invalid("agents cannot change overlap of a new_thread schedule (currently %s)", cur.Overlap)
	}
	if in.KeepLast == nil {
		in.KeepLast = new(int(cur.KeepLast))
	} else if int64(*in.KeepLast) < cur.KeepLast {
		return invalid("agents cannot lower keepLast (currently %d)", cur.KeepLast)
	}
	return nil
}

// checkAgentGap 要求 agent 定义的 new_thread 定时相邻两次触发至少隔 minAgentNewThreadGap：every 直接比较；
// cron 取从 now 起的 agentCronSamples 次触发，比较相邻间隔的最小值。
func checkAgentGap(norm Input, loc *time.Location, now time.Time) error {
	switch norm.Kind {
	case KindEvery:
		d, err := time.ParseDuration(norm.Every)
		if err != nil || d < minAgentNewThreadGap {
			return invalid("agent-defined new_thread schedules run at most every %s", "15m")
		}
	case KindCron:
		prev, ok := NextAfter(KindCron, norm.Cron, loc, now)
		for i := 1; ok && i < agentCronSamples; i++ {
			next, more := NextAfter(KindCron, norm.Cron, loc, prev)
			if !more {
				break
			}
			if next.Sub(prev) < minAgentNewThreadGap {
				return invalid("agent-defined new_thread schedules run at most every %s (the cron fires more often)", "15m")
			}
			prev = next
		}
	}
	return nil
}

// checkTarget 核对目标：线程内定时的线程须存在且未归档；new_thread 的项目须存在且未归档、Space 须存在。
// 这是事务前的预检（不白跑后续步骤）；Space 另在写库事务里复核（checkSpaceTx）。
func (s *Service) checkTarget(ctx context.Context, in Input) error {
	if in.Mode == ModeThread {
		t, err := s.st.Q.GetThread(ctx, in.ThreadID)
		if errors.Is(err, sql.ErrNoRows) {
			return errf(CodeNotFound, "thread not found")
		}
		if err != nil {
			return err
		}
		if t.ArchivedAt != nil {
			return errf(CodeThreadArchived, "archived threads cannot have schedules")
		}
		return nil
	}
	if in.ProjectID != "" {
		pr, err := s.st.Q.GetProject(ctx, in.ProjectID)
		if errors.Is(err, sql.ErrNoRows) {
			return invalid("project not found")
		}
		if err != nil {
			return err
		}
		if pr.ArchivedAt != nil {
			return invalid("project is archived")
		}
	}
	return checkSpaceTx(ctx, s.st.Q, in.SpaceID)
}

// gateScope 返回闸门解析主机的范围：new_thread 取定时的项目（有项目即全自动，同建出的线程）；thread 取目标线程的项目
// （主人的线程，不算全自动）。
func gateScope(ctx context.Context, q *db.Queries, mode, threadID, projectID string) (string, bool, error) {
	if mode == ModeNewThread {
		return projectID, projectID != "", nil
	}
	t, err := q.GetThread(ctx, threadID)
	if err != nil {
		return "", false, err
	}
	return deref(t.ProjectID), false, nil
}

// checkGate 是保存带闸门的定义时的预检：本机闸门要求本机沙箱可用；SSH 闸门的主机须对该定时的范围可用。
// projectID 是更新时库里的项目（新建时取 in）。
func (s *Service) checkGate(ctx context.Context, in Input, projectID string) error {
	if in.Gate == nil {
		return nil
	}
	if in.Gate.Host == nil {
		if s.cfg.LocalGate == nil {
			return invalid("local pre-run gates are unavailable")
		}
		if err := s.cfg.LocalGate.Available(); err != nil {
			return invalid("local pre-run gates are unavailable: %v", err)
		}
		return nil
	}
	if s.cfg.SSHGate == nil {
		return invalid("SSH pre-run gates are unavailable (no SSH gateway)")
	}
	if projectID == "" {
		projectID = in.ProjectID
	}
	pid, auto, err := gateScope(ctx, s.st.Q, in.Mode, in.ThreadID, projectID)
	if err != nil {
		return err
	}
	if err := s.cfg.SSHGate.CheckGateHost(ctx, pid, auto, *in.Gate.Host); err != nil {
		return invalid("gate.host: %v", err)
	}
	return nil
}

// setGate 把闸门写进库的三列：g 为 nil 时三列都为 NULL；本机闸门的 host 为 NULL。
func setGate(host, command **string, timeout **int64, g *apigen.ScheduleGate) {
	if g == nil {
		*host, *command, *timeout = nil, nil, nil
		return
	}
	*host, *command = g.Host, new(g.Command)
	t := int64(defaultGateTimeout)
	if g.TimeoutSeconds != nil {
		t = int64(*g.TimeoutSeconds)
	}
	*timeout = &t
}

// gateOf 读出库里的闸门：gate_command 为 NULL = 没有闸门；gate_host 为 NULL = 在本机沙箱里执行。
func gateOf(r db.Schedule) *apigen.ScheduleGate {
	if r.GateCommand == nil {
		return nil
	}
	sec := defaultGateTimeout
	if r.GateTimeout != nil {
		sec = int(*r.GateTimeout)
	}
	return &apigen.ScheduleGate{Host: r.GateHost, Command: *r.GateCommand, TimeoutSeconds: &sec}
}

// checkSpaceTx 检查 Space 存在（spaceID 为空时不查）。
func checkSpaceTx(ctx context.Context, q *db.Queries, spaceID string) error {
	if spaceID == "" {
		return nil
	}
	if _, err := q.GetSpace(ctx, spaceID); errors.Is(err, sql.ErrNoRows) {
		return invalid("space not found")
	} else if err != nil {
		return err
	}
	return nil
}

// checkLimit 检查启用上限：全局 maxEnabledSchedules，agent 定义的另有 maxAgentEnabledSchedules（契约 C6.2）。
func checkLimit(ctx context.Context, q *db.Queries, createdBy string) error {
	n, err := q.CountEnabledSchedules(ctx)
	if err != nil {
		return err
	}
	if n >= maxEnabledSchedules {
		return errf(CodeScheduleLimit, "at most %d schedules can be enabled", maxEnabledSchedules)
	}
	if createdBy == createdByAgent {
		return checkAgentLimit(ctx, q)
	}
	return nil
}

func checkAgentLimit(ctx context.Context, q *db.Queries) error {
	n, err := q.CountEnabledSchedulesBy(ctx, createdByAgent)
	if err != nil {
		return err
	}
	if n >= maxAgentEnabledSchedules {
		return errf(CodeScheduleLimit, "agents can have at most %d enabled schedules", maxAgentEnabledSchedules)
	}
	return nil
}

// checkName 检查同项目（或同为无项目）下 new_thread 定时的名字唯一；self 是正在更新的定时。
func checkName(ctx context.Context, q *db.Queries, name string, projectID *string, self string) error {
	other, err := q.GetScheduleByProjectName(ctx, db.GetScheduleByProjectNameParams{Name: name, ProjectID: projectID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if other.ID != self {
		return errf(CodeNameTaken, "a schedule named %q already exists in this project", name)
	}
	return nil
}

// isMainThread 报告线程是否是主线（线程不存在按否处理，由调用方各自报 not_found）。
func isMainThread(ctx context.Context, q *db.Queries, threadID string) (bool, error) {
	t, err := q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return t.Main == 1, nil
}

// checkMainSchedule 检查主线上的提醒：名字必填且在主线内唯一，新建时条数不超过 maxMainSchedules；self 是正在更新的定时。
func checkMainSchedule(ctx context.Context, q *db.Queries, threadID, name, self string) error {
	if name == "" {
		return invalid("reminders on the main conversation need a name")
	}
	rows, err := q.ListSchedules(ctx, db.ListSchedulesParams{ThreadID: &threadID})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.ID != self && r.Name == name {
			return errf(CodeNameTaken, "a reminder named %q already exists on the main conversation", name)
		}
	}
	if self == "" && len(rows) >= maxMainSchedules {
		return errf(CodeScheduleLimit, "the main conversation can have at most %d reminders", maxMainSchedules)
	}
	return nil
}

// rejectMain 让按线程取单条定时的接口拒绝主线：主线有多条提醒，须按定时 id 经 /schedules 管理。
func (s *Service) rejectMain(ctx context.Context, threadID string) error {
	main, err := isMainThread(ctx, s.st.Q, threadID)
	if err != nil {
		return err
	}
	if main {
		return errf(CodeConflict, "the main conversation can have several reminders; manage them by id through /schedules")
	}
	return nil
}

// Get 返回定时。
func (s *Service) Get(ctx context.Context, id string) (apigen.Schedule, error) {
	row, err := s.getRow(ctx, id)
	if err != nil {
		return apigen.Schedule{}, err
	}
	return s.toAPI(ctx, row)
}

// GetByThread 返回线程的线程内定时（主线回 conflict）。
func (s *Service) GetByThread(ctx context.Context, threadID string) (apigen.Schedule, error) {
	if err := s.rejectMain(ctx, threadID); err != nil {
		return apigen.Schedule{}, err
	}
	row, err := s.st.Q.GetScheduleByThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.Schedule{}, errScheduleNotFound
	}
	if err != nil {
		return apigen.Schedule{}, err
	}
	return s.toAPI(ctx, row)
}

func (s *Service) getRow(ctx context.Context, id string) (db.Schedule, error) {
	row, err := s.st.Q.GetSchedule(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Schedule{}, errScheduleNotFound
	}
	return row, err
}

// Delete 删除定时及其运行记录。
func (s *Service) Delete(ctx context.Context, id string) error {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	row, err := s.getRow(ctx, id)
	if err != nil {
		return err
	}
	n, err := s.st.Q.DeleteSchedule(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return errScheduleNotFound
	}
	s.forgetRuns(id)
	s.changed(ctx, id, deref(row.ThreadID))
	return nil
}

// DeleteByThread 删除线程的线程内定时（主线回 conflict）。
func (s *Service) DeleteByThread(ctx context.Context, threadID string) error {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	if err := s.rejectMain(ctx, threadID); err != nil {
		return err
	}
	row, err := s.st.Q.GetScheduleByThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return errScheduleNotFound
	}
	if err != nil {
		return err
	}
	if _, err := s.st.Q.DeleteScheduleByThread(ctx, threadID); err != nil {
		return err
	}
	s.forgetRuns(row.ID)
	s.changed(ctx, row.ID, threadID)
	return nil
}

// forgetRuns 丢掉已删除定时在内存里的运行（运行记录随定时级联删除）。
func (s *Service) forgetRuns(scheduleID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for runID, d := range s.pending {
		if d.scheduleID == scheduleID {
			if d.stop != nil {
				d.stop()
			}
			delete(s.pending, runID)
			s.dropOpenLocked(d.threadID, runID)
		}
	}
	for runID, sid := range s.tagged {
		if sid == scheduleID {
			delete(s.tagged, runID)
		}
	}
	for runID, rr := range s.recovered {
		if rr.scheduleID == scheduleID {
			if rr.stop != nil {
				rr.stop()
			}
			delete(s.recovered, runID)
			s.dropOpenLocked(rr.threadID, runID)
		}
	}
}

// SetEnabled 暂停或恢复。恢复时从当前时刻重算 next_run_at（不补跑暂停期间错过的）并清零失败次数；
// 已结束的一次性定时（或已越过截止时间）须先改时间。
func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool) (apigen.Schedule, error) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	row, err := s.getRow(ctx, id)
	if err != nil {
		return apigen.Schedule{}, err
	}
	now := s.cfg.Now()
	p := db.SetScheduleEnabledParams{ID: id, Enabled: enabled, Failures: row.Failures, UpdatedAt: now.UnixMilli()}
	if !enabled {
		p.PausedReason = new(pausedUser)
	} else {
		if row.Mode == ModeThread {
			t, err := s.st.Q.GetThread(ctx, deref(row.ThreadID))
			if err != nil {
				return apigen.Schedule{}, err
			}
			if t.ArchivedAt != nil {
				return apigen.Schedule{}, errf(CodeThreadArchived, "archived threads cannot have schedules")
			}
		}
		if _, archived, err := lookupBot(ctx, s.st.Q, deref(row.BotID)); err != nil {
			return apigen.Schedule{}, err
		} else if archived {
			return apigen.Schedule{}, invalid("bot is archived; unarchive it or pick another bot")
		}
		next, ok := s.resumeNext(row, now)
		if !ok {
			return apigen.Schedule{}, invalid("the schedule has finished; change its time first")
		}
		p.NextRunAt, p.Failures = next, 0
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if enabled && !row.Enabled {
			if err := checkLimit(ctx, q, row.CreatedBy); err != nil {
				return err
			}
		}
		if err := q.SetScheduleEnabled(ctx, p); err != nil || !enabled {
			return err
		}
		// 目标已不在协调者的范围内：协调者走不到这里，是主人决定继续跑，从此算主人的，不再自动暂停
		return q.ReleaseOutOfScopeSchedule(ctx, id)
	})
	if err != nil {
		return apigen.Schedule{}, err
	}
	s.changed(ctx, id, deref(row.ThreadID))
	return s.Get(ctx, id)
}

// ProjectUnarchived 在项目取消归档后让因项目归档而停用的定时（new_thread、paused_reason = archived）重新生效：从当前时刻
// 重算 next_run_at（不补跑归档期间错过的），保留失败计数。用户暂停、失败暂停与已结束的定时不动；已结束（一次性已过期、
// 越过截止时间）或超出启用上限的保持停用并记日志。
func (s *Service) ProjectUnarchived(ctx context.Context, projectID string) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	rows, err := s.st.Q.ListSchedules(ctx, db.ListSchedulesParams{Mode: optStr(ModeNewThread), ProjectID: optStr(projectID)})
	if err != nil {
		slog.Warn("schedule: 读取项目定时失败", "project", projectID, "err", err)
		return
	}
	now := s.cfg.Now()
	var resumed []string
	for _, row := range rows {
		if row.Enabled || deref(row.PausedReason) != pausedArchived {
			continue
		}
		next, ok := s.resumeNext(row, now)
		if !ok {
			slog.Info("schedule: 项目取消归档，定时已结束，保持停用", "schedule", row.ID)
			continue
		}
		err := s.st.Tx(ctx, func(q *db.Queries) error {
			if err := checkLimit(ctx, q, row.CreatedBy); err != nil {
				return err
			}
			return q.SetScheduleEnabled(ctx, db.SetScheduleEnabledParams{
				ID: row.ID, Enabled: true, NextRunAt: next, Failures: row.Failures, UpdatedAt: now.UnixMilli(),
			})
		})
		if err != nil {
			slog.Warn("schedule: 项目取消归档，恢复定时失败", "schedule", row.ID, "err", err)
			continue
		}
		resumed = append(resumed, row.ID)
	}
	if len(resumed) == 0 {
		return
	}
	s.armLocked(ctx)
	for _, id := range resumed {
		s.notifyChanged(id)
	}
}

// resumeNext 返回恢复时的 next_run_at（manual 为 nil）；一次性已触发或下一次越过截止时间时为 false。
func (s *Service) resumeNext(row db.Schedule, now time.Time) (*int64, bool) {
	if row.Kind == KindManual {
		return nil, true
	}
	if row.EndsAt != nil && *row.EndsAt <= now.UnixMilli() {
		return nil, false
	}
	if row.Kind == KindOnce {
		if row.RunAt == nil || (row.PausedReason != nil && *row.PausedReason == pausedDone) || row.RunCount > 0 ||
			*row.RunAt < now.Add(-onceGrace).UnixMilli() {
			return nil, false
		}
		return row.RunAt, true
	}
	t, ok := NextAfter(row.Kind, row.Spec, loadLoc(row.Timezone), now)
	if !ok || (row.EndsAt != nil && t.UnixMilli() > *row.EndsAt) {
		return nil, false
	}
	return new(t.UnixMilli()), true
}

// List 列出定时（按创建时间）。
func (s *Service) List(ctx context.Context, f Filter) ([]apigen.Schedule, error) {
	rows, err := s.st.Q.ListSchedules(ctx, db.ListSchedulesParams{
		Mode: optStr(f.Mode), ProjectID: optStr(f.ProjectID), SpaceID: optStr(f.SpaceID), ThreadID: optStr(f.ThreadID), NoProject: f.NoProject,
	})
	if err != nil {
		return nil, err
	}
	out := make([]apigen.Schedule, 0, len(rows))
	for _, r := range rows {
		a, err := s.toAPI(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// Runs 返回定时最近的运行（新的在前）。
func (s *Service) Runs(ctx context.Context, id string, limit int) ([]apigen.ScheduleRun, error) {
	if _, err := s.getRow(ctx, id); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.st.Q.ListScheduleRuns(ctx, db.ListScheduleRunsParams{ScheduleID: id, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]apigen.ScheduleRun, len(rows))
	for i, r := range rows {
		out[i] = runAPI(r)
	}
	return out, nil
}

// Preview 只校验时间字段，返回接下来至多 5 次触发（毫秒）。
func (s *Service) Preview(in Input) ([]int64, error) {
	now := s.cfg.Now()
	norm, loc, err := validateTime(in, now)
	if err != nil {
		return nil, err
	}
	out := []int64{}
	switch norm.Kind {
	case KindManual:
		return out, nil
	case KindOnce:
		if norm.EndsAt == nil || *norm.At <= *norm.EndsAt {
			out = append(out, *norm.At)
		}
		return out, nil
	}
	t := now
	for len(out) < previewCount {
		next, ok := NextAfter(norm.Kind, norm.spec(), loc, t)
		if !ok || (norm.EndsAt != nil && next.UnixMilli() > *norm.EndsAt) {
			break
		}
		out = append(out, next.UnixMilli())
		t = next
	}
	return out, nil
}

// changed 在定义变化后刷新线程摘要（线程内定时）、重新上定时器并推送失效通知。调用方持有 loopMu、不持 mu。
func (s *Service) changed(ctx context.Context, scheduleID, threadID string) {
	if threadID != "" {
		s.th.Publish(ctx, threadID)
	}
	s.armLocked(ctx)
	s.notifyChanged(scheduleID)
}

// notifyChanged 推送「某个定时的定义或运行记录变了」（契约 C7.2）。不得持 mu 调用。
func (s *Service) notifyChanged(scheduleID string) {
	if s.cfg.Changed != nil && scheduleID != "" {
		s.cfg.Changed(scheduleID)
	}
}

// ---- 转换 ----

func (s *Service) toAPI(ctx context.Context, r db.Schedule) (apigen.Schedule, error) {
	open, err := s.st.Q.CountOpenScheduleRuns(ctx, db.CountOpenScheduleRunsParams{ScheduleID: r.ID, IncludeNeedsInput: true})
	if err != nil {
		return apigen.Schedule{}, err
	}
	out := apigen.Schedule{
		ID: r.ID, Mode: apigen.ScheduleMode(r.Mode), Name: r.Name, Kind: apigen.ScheduleKind(r.Kind), Timezone: r.Timezone,
		EndsAt: r.EndsAt, Prompt: r.Prompt, Enabled: r.Enabled, NextRunAt: r.NextRunAt, LastRunAt: r.LastRunAt,
		RunCount: r.RunCount, Failures: int(r.Failures), CreatedBy: apigen.ScheduleCreatedBy(r.CreatedBy),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Overlap: apigen.ScheduleOverlap(r.Overlap), KeepLast: int(r.KeepLast),
		OpenRuns: int(open), Rev: r.Rev, ThreadID: r.ThreadID, ProjectID: r.ProjectID, SpaceID: r.SpaceID,
		Role: r.Role, ThinkingLevel: r.ThinkingLevel, Provider: r.Provider, OrbType: r.OrbType, Model: parseModel(r.Model),
		HandToAssistant: r.HandToAssistant != 0, Gate: gateOf(r), BotID: botOrPrimary(r.BotID),
	}
	if r.SelfInitiated != 0 {
		out.SelfInitiated = new(true)
	}
	if botOnlyRuns(r) {
		out.BotOnly = new(true)
	}
	switch hook, err := s.st.Q.GetScheduleWebhook(ctx, r.ID); {
	case err == nil:
		out.Webhook = webhookAPI(hook)
	case !errors.Is(err, sql.ErrNoRows):
		return apigen.Schedule{}, err
	}
	switch r.Kind {
	case KindCron:
		out.Cron = new(r.Spec)
	case KindEvery:
		out.Every = new(r.Spec)
	case KindOnce:
		out.At = r.RunAt
		if r.Mode == ModeThread && r.Enabled && r.NextRunAt != nil && r.RunAt != nil && *r.NextRunAt > *r.RunAt {
			summary, err := s.st.Reader().GetScheduleSummary(ctx, deref(r.ThreadID))
			if err != nil {
				return apigen.Schedule{}, err
			}
			if summary.ID == r.ID && summary.QuotaPending {
				out.NextRunAt = nil
				out.QuotaWait = threads.ScheduleWait(true, summary.QuotaResumeAt, summary.QuotaReason, s.cfg.Now().UnixMilli())
			}
		}
	}
	if r.PausedReason != nil {
		out.PausedReason = new(apigen.SchedulePausedReason(*r.PausedReason))
	}
	last, err := s.st.Q.ListScheduleRuns(ctx, db.ListScheduleRunsParams{ScheduleID: r.ID, Limit: 1})
	if err != nil {
		return apigen.Schedule{}, err
	}
	if len(last) > 0 {
		out.LastRun = new(runAPI(last[0]))
	}
	return out, nil
}

func runAPI(r db.ScheduleRun) apigen.ScheduleRun {
	out := apigen.ScheduleRun{
		ID: r.ID, ScheduleID: r.ScheduleID, ThreadID: r.ThreadID, Trigger: apigen.ScheduleRunTrigger(r.Trigger),
		ScheduledFor: r.ScheduledFor, Missed: int(r.Missed), StartedAt: r.StartedAt, DeliveredAt: r.DeliveredAt,
		FinishedAt: r.FinishedAt, Status: apigen.ScheduleRunStatus(r.Status), Error: r.Error,
	}
	if r.Payload != nil {
		var p apigen.ScheduleWebhookPayload
		if err := json.Unmarshal([]byte(*r.Payload), &p); err == nil {
			out.Payload = &p
		}
	}
	return out
}

// modelStr 把模型写成库里的 "provider/id"。
func modelStr(m *apigen.ModelRef) *string {
	if m == nil {
		return nil
	}
	return new(strings.TrimSpace(m.Provider) + "/" + strings.TrimSpace(m.ID))
}

// parseModel 解析 "provider/id"（id 里可以再有斜杠）。
func parseModel(s *string) *apigen.ModelRef {
	if s == nil {
		return nil
	}
	p, id, ok := strings.Cut(*s, "/")
	if !ok {
		return nil
	}
	return &apigen.ModelRef{Provider: p, ID: id}
}

func loadLoc(tz string) *time.Location {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		slog.Warn("schedule: 时区无效，按 UTC 处理", "timezone", tz, "err", err)
		return time.UTC
	}
	return loc
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
