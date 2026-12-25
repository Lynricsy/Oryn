package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orb 热换（M37 同 provider 快照热换、M39 跨 provider 热换）、回滚与工作区恢复（M39）的持久化状态机（docs/plan-m37.md
// 第 2、3 节，docs/plan-m39.md 第 7、8 节）。一行 swap_ops = 一次搬迁，阶段先落库再做下一步；控制面关闭时保留阶段返回，
// 重启由 recoverSwaps 续作。
//
//	snapshot：quiesce → snapshot → create_orb → probe → rebind → done
//	rollback：quiesce → create_orb（唤醒保留的旧 orb，不新建）→ probe → rebind → done
//	transfer：quiesce → export → create_orb → import → probe → rebind → done（目标在另一个 provider）
//	restore： create_orb → import → probe → rebind → done（来源 orb 已被回收删除，线程挂在工作区归档上）
//	renew：   create_orb → import → probe → rebind → done（来源 orb 的机器不见了，从记录写回会话，见 renew.go）
//
// 任何一步失败（failSwap）：删掉新建的目标 orb（回滚则把旧 orb 重新冻结），线程留在来源 orb，暂持的输入放回；来源 orb
// 任何时候都不删。改绑（rebind）在一个事务里：线程 CAS、公开分享复制、阶段写 done，并经 ProfileHandOver 移交 Profile 租约
// 与桌面出口覆盖（跨计划契约 8）。跨 provider 热换另见 workspace.go（导出、建目标、导入；失败时同时删中转归档）；恢复的
// 失败与改绑同样在 workspace.go（归档保留、线程进 error、暂持的消息留到下次恢复）。

// 搬迁种类与阶段（共享契约：本版本遇到未知值只告警跳过）。
const (
	SwapKindSnapshot = "snapshot"
	SwapKindRollback = "rollback"
	SwapKindTransfer = "transfer"
	SwapKindRestore  = "restore"
	SwapKindRenew    = "renew"

	SwapStageQuiesce   = "quiesce"
	SwapStageSnapshot  = "snapshot"
	SwapStageExport    = "export"
	SwapStageCreateOrb = "create_orb"
	SwapStageImport    = "import"
	SwapStageProbe     = "probe"
	SwapStageRebind    = "rebind"
	SwapStageDone      = "done"
	SwapStageFailed    = "failed"
	SwapStageCancelled = "cancelled"
)

// 受理与取消 / 回滚的错误码（HTTP 状态见 docs/plan-m37.md 第 5 节；orb_swapping 是 CodeOrbSwapping）。
const (
	// CodeSwapUnsupported：来源是 runner / box / 电脑 / 协调 orb / 沙箱 / 池 orb、状态不对、没有线程或有非工作线程（400）。
	CodeSwapUnsupported = "swap_unsupported"
	// CodeSwapCrossProvider：请求的 provider 与来源不同，而控制面没有装配工作区归档服务（400）。
	CodeSwapCrossProvider = "swap_cross_provider"
	// CodeSwapSameType：目标类型就是当前类型（400）。
	CodeSwapSameType = "swap_same_type"
	// CodeSwapForkPending：有以这台 orb 为源、尚未建出副本的 fork copy，或线程的 fork 还没完成（409）。
	CodeSwapForkPending = "swap_fork_pending"
	// CodeSwapNotCancellable：没有未结束的搬迁，或已过等待静止阶段（409）。
	CodeSwapNotCancellable = "swap_not_cancellable"
	// CodeSwapNoRollback：这台 orb 不是一次保留期内热换的目标（或旧 orb 已不在）（409）。
	CodeSwapNoRollback = "swap_no_rollback"
)

// 搬迁失败时写进 swap_ops.error_code 的原因。
const (
	SwapFailQuiesceTimeout = "quiesce_timeout"
	SwapFailSnapshot       = "snapshot_failed"
	SwapFailCreate         = "create_failed"
	SwapFailProbe          = "probe_failed"
	SwapFailThreadsChanged = "threads_changed"
	SwapFailRebind         = "rebind_failed"
	// M39：导出 / 导入工作区失败、备份总量超限、不可信备份记着浏览器 Profile（恢复硬拒绝）。
	SwapFailExport           = "export_failed"
	SwapFailImport           = "import_failed"
	SwapFailQuota            = "quota_exceeded"
	SwapFailDiskFull         = "disk_full"      // 控制面的数据盘放不下
	SwapFailHostDiskFull     = "host_disk_full" // 新 orb 所在的机器放不下
	SwapFailHostInodesFull   = "host_inodes_full"
	SwapFailIncomplete       = "incomplete"    // 来源有内容不能完整保存，或保存期间又有变化
	SwapFailOrbdOutdated     = "orbd_outdated" // 来源 orb 的 orbd 太旧，也没能由控制面自带的代为保存
	SwapFailUntrustedProfile = "untrusted_profile"
	// SwapFailFound：主人选择在新环境继续时，原来的环境恰好回来了，线程留在那里。
	SwapFailFound = "found"
	// SwapFailNoProvider：目标 provider 已停用或删除，恢复时也没有可用的默认 provider。
	SwapFailNoProvider = "no_provider"
)

// 轮询间隔；变量仅为测试可调小。
var (
	// swapQuiescePoll 是等静止时调 TryQuiesce 的间隔。
	swapQuiescePoll = 2 * time.Second
	// swapPoll 是等目标 orb 就绪的复查间隔。
	swapPoll = time.Second
	// swapMissingWait 是目标 orb 一直「暂时查不到」时搬迁等多久：够 Docker 重启或磁盘停顿过去；再久就结束搬迁，把暂持的
	// 输入还给原来的 orb。
	swapMissingWait = 5 * time.Minute
	// swapRetainInterval 是 retainSweep 的周期。
	swapRetainInterval = 30 * time.Second
)

// SwapConfig 对应 orynd.yaml 的 swap 段（config.Swap）。
type SwapConfig struct {
	// RetainOld 是完成后旧 orb 保留多久供回滚；0 = 完成即回收。
	RetainOld time.Duration
	// QuiesceTimeout 是等待全部线程静止的上限；0 = 不限。
	QuiesceTimeout time.Duration
	// ProbeTimeout 是 swap.probe 的总时限；不为正时取 orbs.DefaultSwapProbeTimeout。
	ProbeTimeout time.Duration
}

// SwapRequest 是一次热换请求。
type SwapRequest struct {
	OrbID string
	// Type 是目标类型（必填，须在目标 provider 的类型表里；同 provider 时不能是当前类型）。
	Type string
	// Provider 可选（名字或 id）：空或来源 provider = 快照热换；其它 provider = 跨 provider 热换（kind = transfer，M39）。
	Provider string
	// RequestedBy 是 owner 或 assistant（空 = owner）。
	RequestedBy string
	// decide 在受理的同一事务里、登记热换之前执行，返回错误则不受理（批准换配置的申请转为热换）。
	decide func(q *db.Queries) error
}

// OrbSwap 是一次搬迁的对外视图（S7 转成 apigen.OrbSwap）。可选字段：ToOrbID / ErrorCode / Error / ArchiveID 为空串表示没有。
type OrbSwap struct {
	ID             string
	Kind           string
	Stage          string
	FromOrbID      string
	ToOrbID        string
	TargetProvider string
	TargetType     string
	RequestedBy    string
	ThreadIDs      []string
	// Cancellable 为真表示还能取消（stage = quiesce 且未结束）。
	Cancellable bool
	ErrorCode   string
	Error       string
	CreatedAt   int64
	UpdatedAt   int64
	FinishedAt  *int64
	RetainUntil *int64
	// ArchiveID 是 transfer 的中转归档（导出开始后）或 restore 被恢复的归档（M39）。
	ArchiveID string
}

// OrbRollback 表示 orb 是一次已完成热换的目标、旧 orb 仍保留到 Until（毫秒）可回滚（Orb.rollback 的数据源）。
type OrbRollback struct {
	FromOrbID string
	Until     int64
}

// SetHandOver 设置热换改绑时的 Profile / 桌面出口移交（internal/desktop.Service；nil = 未配置桌面，改绑只执行线程事务）。
// 须在服务对外可用之前调用。
func (s *Service) SetHandOver(h ProfileHandOver) { s.handOver = h }

// StartSwaps 先做启动对账（unbindDeletedOrbs：线程与重启前已删、但 deleted 事件丢失的 orb 解绑），再续作控制面重启前
// 未结束的搬迁（recoverSwaps），并开始周期性回收保留期已过的旧 orb（retainSweep）。
// 须在 SetHandOver、SetWorkspaceArchives、SetReclaimer 之后、服务对外可用之前调用一次：续作可能直接走到改绑，改绑要用到
// Profile 移交；对账可能为删盘窗口里暂持了消息的线程启动恢复，要用到归档服务。
//
// 未结束的搬迁只读一次，关写入口与续作用同一批：分两次读时，关写入口那次失败、续作那次成功，已拍过快照的搬迁会在来源仍可写时
// 继续，之后保存成功的内容就丢了。读不到时什么都不启动并返回错误，由调用方中止启动。
func (s *Service) StartSwaps() error {
	rows, err := s.st.Q.ListUnfinishedSwapOps(s.ctx)
	if err != nil {
		return fmt.Errorf("threads: 读取未完成的搬迁: %w", err)
	}
	// 同步做：服务开始受理请求之前，过了静止闸门的搬迁的来源就不能再写
	s.holdSwapWrites(rows)
	s.go_(func(ctx context.Context) {
		// 对账先于续作：恢复的改绑（RebindArchivedThreadsCAS）要求归档上的全部线程都已解绑（orb_id IS NULL），仍指着
		// 已删 orb 的线程会让续作的恢复以 threads_changed 失败；而已删的 orb 是终态，不会有搬迁需要线程继续指着它。
		s.unbindDeletedOrbs(ctx)
		s.recoverSwaps(rows)
	})
	s.go_(s.retainLoop)
	s.go_(s.resizeLoop)
	return nil
}

// holdSwapWrites 在启动时关上已过静止闸门、还没结束的搬迁的来源 orb 的写入口（重启前由 swapQuiesce 关上，只在内存里）。
func (s *Service) holdSwapWrites(rows []db.SwapOp) {
	for _, op := range rows {
		if from := deref(op.FromOrbID); from != "" && op.Kind != SwapKindRestore && op.Stage != SwapStageQuiesce {
			s.orbs.CloseWrites(from)
		}
	}
}

// unbindDeletedOrbs 是启动对账：orb 的 deleted 已提交（orbs.transitionTx）、事件还没送到线程服务时控制面重启，那台 orb 上
// 的线程仍指着它（orbs 启动只扫活着的 orb，不会补发事件）。这样的线程永远不会解绑：挂着归档的恢复回 conflict、删盘窗口
// 里暂持的消息永远不放出。为每台这样的 orb 排入一个重读事件（orbEventResync），与 deleted 事件走同一条路径
// （handleOrbEvent：解绑、推送、为暂持了消息的线程启动恢复），等它们处理完才返回。
// 经事件队列处理，与之后到达的真实事件串行；解绑后 ListThreadsByOrb 再查不到这些线程，重复的 deleted 事件不再动它们。
func (s *Service) unbindDeletedOrbs(ctx context.Context) {
	orbIDs, err := s.st.Q.ListDeletedOrbsWithThreads(ctx)
	if err != nil {
		slog.Warn("threads: 读取仍有线程指着的已删 orb 失败", "err", err)
		return
	}
	if len(orbIDs) == 0 {
		return
	}
	for _, id := range orbIDs {
		slog.Info("threads: 启动对账：线程仍指着已删的 orb，补做解绑", "orb", id)
		s.events.push(OrbEvent{OrbID: id, Kind: orbEventResync})
	}
	select {
	case <-s.events.barrier():
	case <-ctx.Done():
	}
}

// swapFailure 是让搬迁以 failed 结束的阶段错误。
type swapFailure struct {
	code string
	err  error
}

func (f *swapFailure) Error() string { return f.code + ": " + f.err.Error() }

func swapFail(code string, format string, a ...any) error {
	return &swapFailure{code: code, err: fmt.Errorf(format, a...)}
}

// errSwapStop 让 runSwap 安静地返回（控制面关闭、搬迁已被别处结束或推进）。
var errSwapStop = errors.New("threads: swap stopped")

// errThreadsChanged 是改绑事务发现来源 orb 上多出了受理时没有的线程。
var errThreadsChanged = errors.New("threads: threads on the source orb changed since the swap was accepted")

// errSwapMoved 是改绑事务里阶段条件更新落空（搬迁已被别处结束）。
var errSwapMoved = errors.New("threads: swap moved on")

// swapStages 是各 kind 认识的未结束阶段（恢复循环只处理这些）。
var swapStages = map[string][]string{
	SwapKindSnapshot: {SwapStageQuiesce, SwapStageSnapshot, SwapStageCreateOrb, SwapStageProbe, SwapStageRebind},
	SwapKindRollback: {SwapStageQuiesce, SwapStageCreateOrb, SwapStageProbe, SwapStageRebind},
	SwapKindTransfer: {SwapStageQuiesce, SwapStageExport, SwapStageCreateOrb, SwapStageImport, SwapStageProbe, SwapStageRebind},
	SwapKindRestore:  {SwapStageCreateOrb, SwapStageImport, SwapStageProbe, SwapStageRebind},
	SwapKindRenew:    {SwapStageCreateOrb, SwapStageImport, SwapStageProbe, SwapStageRebind},
}

// importsWorkspace 报告这种搬迁的目标是否要在 setup 之后、resume 之前停下来等导入（同 OrbWorkspaceHold 的 target）。
func importsWorkspace(kind string) bool {
	return kind == SwapKindTransfer || kind == SwapKindRestore || kind == SwapKindRenew
}

func knownSwap(kind, stage string) bool { return slices.Contains(swapStages[kind], stage) }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// swapView 把 swap_ops 行转成对外视图。
func (s *Service) swapView(ctx context.Context, op db.SwapOp) (OrbSwap, error) {
	tids, err := s.st.Reader().ListSwapOpThreads(ctx, op.ID)
	if err != nil {
		return OrbSwap{}, err
	}
	if tids == nil {
		tids = []string{}
	}
	return OrbSwap{
		ID: op.ID, Kind: op.Kind, Stage: op.Stage, FromOrbID: deref(op.FromOrbID), ToOrbID: deref(op.ToOrbID),
		TargetProvider: op.TargetProvider, TargetType: op.TargetType, RequestedBy: op.RequestedBy, ThreadIDs: tids,
		Cancellable: op.FinishedAt == nil && op.Stage == SwapStageQuiesce,
		ErrorCode:   deref(op.ErrorCode), Error: deref(op.Error),
		CreatedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt, FinishedAt: op.FinishedAt, RetainUntil: op.RetainUntil,
		ArchiveID: deref(op.ArchiveID),
	}, nil
}

func (s *Service) swapViewByID(ctx context.Context, id string) (OrbSwap, error) {
	op, err := s.st.Q.GetSwapOp(ctx, id)
	if err != nil {
		return OrbSwap{}, err
	}
	return s.swapView(ctx, op)
}

// swapFailedVisible 是失败的搬迁留在来源 orb 的 Orb.swap 上的时长（之后没有更新的搬迁时），让发起方看得到失败原因。
const swapFailedVisible = time.Hour

// OrbSwapState 是一台 orb 的 Orb.swap 与 Orb.rollback 数据源（都可能为 nil）。
type OrbSwapState struct {
	Swap     *OrbSwap
	Rollback *OrbRollback
	// Resize 是 agent 换配置的申请（见 resize.go）
	Resize *apigen.OrbResize
	// Kept 非空表示它是换走时机器不见了的旧 orb，保留到主人删除（见 renew.go）
	Kept *apigen.OrbKept
}

// SwapStates 批量返回 orbIDs 的 Orb.swap / Orb.rollback 数据源；两者都没有的 orb 不在结果里。
//   - Orb.swap：该 orb 作为来源或目标的未结束搬迁；没有时，取该 orb 参与的最近一次搬迁，它以该 orb 为来源、
//     stage = failed、在 swapFailedVisible 内结束时给出（之后有更新的搬迁就不再给出）。
//   - Orb.rollback：同 RollbackOf。
//
// 只读两个小集合（ListRecentSwapOps、ListRetainedSwapOps），再只对给出的搬迁读线程列表、只对回滚候选读旧 orb，
// 列表接口不逐台查询。
func (s *Service) SwapStates(ctx context.Context, orbIDs ...string) (map[string]OrbSwapState, error) {
	out := map[string]OrbSwapState{}
	if len(orbIDs) == 0 {
		return out, nil
	}
	want := make(map[string]bool, len(orbIDs))
	for _, id := range orbIDs {
		want[id] = true
	}
	since := s.now() - swapFailedVisible.Milliseconds()
	recent, err := s.st.Reader().ListRecentSwapOps(ctx, since)
	if err != nil {
		return nil, err
	}
	// 按 created_at、id 升序：latest 留下每台 orb 最近一次参与的搬迁
	active, latest := map[string]db.SwapOp{}, map[string]db.SwapOp{}
	for _, op := range recent {
		for _, id := range []string{deref(op.FromOrbID), deref(op.ToOrbID)} {
			if !want[id] {
				continue
			}
			latest[id] = op
			if op.FinishedAt == nil {
				active[id] = op
			}
		}
	}
	views := map[string]*OrbSwap{}
	for id := range want {
		op, ok := active[id]
		if !ok {
			op, ok = latest[id]
			ok = ok && deref(op.FromOrbID) == id && op.Stage == SwapStageFailed && op.FinishedAt != nil && *op.FinishedAt >= since
		}
		if !ok {
			continue
		}
		v := views[op.ID]
		if v == nil {
			sv, err := s.swapView(ctx, op)
			if err != nil {
				return nil, err
			}
			v = &sv
			views[op.ID] = v
		}
		out[id] = OrbSwapState{Swap: v}
	}
	retained, err := s.st.Reader().ListRetainedSwapOps(ctx)
	if err != nil {
		return nil, err
	}
	// 按 finished_at 升序：留下每个目标最近完成的一次（同 GetRetainedSwapOpByTarget）
	last := map[string]db.SwapOp{}
	for _, op := range retained {
		if want[*op.ToOrbID] {
			last[*op.ToOrbID] = op
		}
		if from := *op.FromOrbID; want[from] && deref(op.RetainUntil) == keptUntilDeleted {
			kept, err := s.keptView(ctx, op)
			if err != nil {
				return nil, err
			}
			st := out[from]
			st.Kept = kept
			out[from] = st
		}
	}
	for to, op := range last {
		ok, err := s.rollbackOK(ctx, op)
		if err != nil {
			return nil, err
		}
		if ok {
			st := out[to]
			st.Rollback = &OrbRollback{FromOrbID: *op.FromOrbID, Until: *op.RetainUntil}
			out[to] = st
		}
	}
	if err := s.resizeStates(ctx, want, out); err != nil {
		return nil, err
	}
	return out, nil
}

// SwapOf 返回 orb 的 Orb.swap（规则见 SwapStates）；没有时为 nil。
func (s *Service) SwapOf(ctx context.Context, orbID string) (*OrbSwap, error) {
	st, err := s.SwapStates(ctx, orbID)
	if err != nil {
		return nil, err
	}
	return st[orbID].Swap, nil
}

// RollbackOf 返回 orb 的回滚窗口（Orb.rollback 的数据源）：它是一次已完成热换的目标、旧 orb 仍在保留期内且未删除；
// 没有时为 nil。
func (s *Service) RollbackOf(ctx context.Context, orbID string) (*OrbRollback, error) {
	op, ok, err := s.rollbackCandidate(ctx, orbID)
	if err != nil || !ok {
		return nil, err
	}
	return &OrbRollback{FromOrbID: *op.FromOrbID, Until: *op.RetainUntil}, nil
}

// rollbackCandidate 返回以 orbID 为目标、旧 orb 仍保留且未删除的已完成热换。
func (s *Service) rollbackCandidate(ctx context.Context, orbID string) (db.SwapOp, bool, error) {
	op, err := s.st.Q.GetRetainedSwapOpByTarget(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return op, false, nil
	}
	if err != nil {
		return op, false, err
	}
	ok, err := s.rollbackOK(ctx, op)
	return op, ok, err
}

// rollbackOK 报告目标最近一次完成的搬迁 op（from_released_at 为空）能否回滚：是快照热换或跨 provider 热换、仍在保留期内、
// 旧 orb 未删除。
func (s *Service) rollbackOK(ctx context.Context, op db.SwapOp) (bool, error) {
	if (op.Kind != SwapKindSnapshot && op.Kind != SwapKindTransfer) || op.RetainUntil == nil || *op.RetainUntil <= s.now() || *op.RetainUntil == keptUntilDeleted {
		return false, nil
	}
	old, err := s.st.Reader().GetOrb(ctx, *op.FromOrbID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (old.DeletedAt != nil || old.State == orbs.StateDeleting || old.State == orbStateDeleted)) {
		return false, nil
	}
	return err == nil, err
}

// SwapToAPI 把搬迁视图转成 apigen.OrbSwap：空串的可选字段省略，RequestedBy 不对外。
func SwapToAPI(v OrbSwap) apigen.OrbSwap {
	out := apigen.OrbSwap{ID: v.ID, Kind: apigen.OrbSwapKind(v.Kind), Stage: apigen.OrbSwapStage(v.Stage), FromOrbID: v.FromOrbID,
		TargetProvider: v.TargetProvider, TargetType: v.TargetType, ThreadIds: v.ThreadIDs, Cancellable: v.Cancellable,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, FinishedAt: v.FinishedAt, RetainUntil: v.RetainUntil}
	if out.ThreadIds == nil {
		out.ThreadIds = []string{}
	}
	if v.ToOrbID != "" {
		out.ToOrbID = &v.ToOrbID
	}
	if v.ErrorCode != "" {
		out.ErrorCode = &v.ErrorCode
	}
	if v.Error != "" {
		out.Error = &v.Error
	}
	// transfer 的中转归档在 export 阶段完成后才给出（契约：openapi OrbSwap.archiveId）
	if v.ArchiveID != "" && !(v.Kind == SwapKindTransfer && v.Stage == SwapStageExport) {
		out.ArchiveID = &v.ArchiveID
	}
	return out
}

// ApplySwapState 把 SwapStates 的一项填进 Orb 视图的 swap、rollback 与 resize。
func ApplySwapState(v *apigen.Orb, st OrbSwapState) {
	v.Swap, v.Rollback, v.Resize, v.Kept = nil, nil, st.Resize, st.Kept
	if st.Swap != nil {
		sw := SwapToAPI(*st.Swap)
		v.Swap = &sw
	}
	if st.Rollback != nil {
		v.Rollback = &apigen.OrbRollback{FromOrbID: st.Rollback.FromOrbID, Until: st.Rollback.Until}
	}
}

// swapActiveTx 在事务里复核 orb 没有未结束的搬迁。
func swapActiveTx(ctx context.Context, q *db.Queries, orbID string) error {
	_, err := q.GetActiveSwapOpByOrb(ctx, orbID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	return errf(CodeOrbSwapping, "this orb is being swapped; try again once the swap finishes or is cancelled")
}

// forkPendingTx 报告是否有 fork copy 正以 orbID 为源拍快照 / 建副本，或 threads（这台 orb 上的线程）的 fork 尚未完成。
func forkPendingTx(ctx context.Context, q *db.Queries, orbID string, threads []db.Thread) (bool, error) {
	for _, r := range threads {
		if parseForkOp(r.ForkOp) != nil {
			return true, nil
		}
	}
	rows, err := q.ListThreadsWithForkOp(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if op := parseForkOp(r.ForkOp); op != nil && op.SrcOrb == orbID && (op.Stage == forkStageSnapshot || op.Stage == forkStageCreateOrb) {
			return true, nil
		}
	}
	return false, nil
}

// swapThreadsTx 列出 orb 上的线程并按受理规则检查：至少一个、全部是工作线程、没有未完成的 fork。
func swapThreadsTx(ctx context.Context, q *db.Queries, orbID string, none string) ([]db.Thread, error) {
	rows, err := q.ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errf(none, "this orb has no threads to move")
	}
	for _, r := range rows {
		if r.Kind != KindWork {
			return nil, errf(CodeSwapUnsupported, "only orbs whose threads are all work threads can be swapped")
		}
	}
	pending, err := forkPendingTx(ctx, q, orbID, rows)
	if err != nil {
		return nil, err
	}
	if pending {
		return nil, errf(CodeSwapForkPending, "a fork copy of a thread on this orb is still being prepared; try again once it finishes")
	}
	return rows, nil
}

func normRequestedBy(by string) (string, error) {
	switch by {
	case "":
		return "owner", nil
	case "owner", "assistant":
		return by, nil
	}
	return "", errf("invalid", "requestedBy must be owner or assistant")
}

// swapSourceOK 报告 orb 能否作为热换的来源（普通、已建出、未删除；docs/plan-m37.md 第 2 节）。
func swapSourceOK(o db.Orb) bool {
	if orbs.IsRunner(o) || o.Box != 0 || o.Computer != 0 || o.Coordinator || orbs.IsSandbox(o) || o.PoolState != nil || o.DeletedAt != nil {
		return false
	}
	switch o.State {
	case orbs.StateDeleting, orbStateDeleted, orbs.StateRequested:
		return false
	}
	return true
}

// SwapOrb 受理一次热换：校验后在一个事务里写 swap_ops（quiesce）与 swap_op_threads，然后在后台推进（runSwap）。
func (s *Service) SwapOrb(ctx context.Context, r SwapRequest) (OrbSwap, error) {
	by, err := normRequestedBy(r.RequestedBy)
	if err != nil {
		return OrbSwap{}, err
	}
	o, err := s.st.Q.GetOrb(ctx, r.OrbID)
	if errors.Is(err, sql.ErrNoRows) {
		return OrbSwap{}, errf("not_found", "orb not found")
	}
	if err != nil {
		return OrbSwap{}, err
	}
	if !swapSourceOK(o) {
		return OrbSwap{}, errf(CodeSwapUnsupported, "runners, boxes, the assistant's computer and orbs, sandboxes, warm-pool orbs and orbs being created or deleted cannot be swapped")
	}
	prov, err := s.st.Q.GetProvider(ctx, o.ProviderID)
	if err != nil {
		return OrbSwap{}, err
	}
	kind, target := SwapKindSnapshot, prov
	if r.Provider != "" && r.Provider != prov.Name && r.Provider != prov.ID {
		if s.wsa == nil {
			return OrbSwap{}, errf(CodeSwapCrossProvider, "this control plane cannot move an orb to another provider")
		}
		if target, err = s.transferProvider(ctx, r.Provider); err != nil {
			return OrbSwap{}, err
		}
		kind = SwapKindTransfer
	}
	switch {
	case r.Type == "":
		return OrbSwap{}, errf("invalid", "type is required")
	case kind == SwapKindSnapshot && r.Type == o.Type:
		return OrbSwap{}, errf(CodeSwapSameType, "the orb already has type "+r.Type)
	case !slices.ContainsFunc(orbs.ProviderTypes(target), func(t apigen.OrbType) bool { return t.Name == r.Type }):
		// 驱动对未知类型会静默回落到默认类型（S1 记录）：这里必须自己拒绝
		return OrbSwap{}, errf("invalid", fmt.Sprintf("provider %s has no orb type %q", target.Name, r.Type))
	}
	id := ids.New("swp")
	var snap *string
	if kind == SwapKindSnapshot {
		snap = new(ids.Snapshot())
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetOrb(ctx, o.ID)
		if err != nil {
			return err
		}
		if !swapSourceOK(cur) {
			return errf(CodeSwapUnsupported, "the orb is being deleted")
		}
		if err := swapActiveTx(ctx, q, o.ID); err != nil {
			return err
		}
		if err := archiveActiveTx(ctx, q, o.ID); err != nil {
			return err
		}
		rows, err := swapThreadsTx(ctx, q, o.ID, CodeSwapUnsupported)
		if err != nil {
			return err
		}
		if r.decide != nil {
			if err := r.decide(q); err != nil {
				return err
			}
		}
		if err := q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: id, Kind: kind, Stage: SwapStageQuiesce, FromOrbID: &o.ID,
			SnapshotID: snap, TargetProvider: target.ID, TargetType: r.Type, RequestedBy: by, Now: s.now()}); err != nil {
			return err
		}
		for _, t := range rows {
			if err := q.AddSwapOpThread(ctx, db.AddSwapOpThreadParams{OpID: id, ThreadID: t.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return OrbSwap{}, asThreadErr(err)
	}
	slog.Info("threads: 受理 orb 热换", "op", id, "kind", kind, "orb", o.ID, "from", o.Type, "to", r.Type, "provider", target.Name, "by", by)
	s.publishOrbs(ctx, o.ID)
	s.go_(func(ctx context.Context) { s.runSwap(ctx, id) })
	return s.swapViewByID(ctx, id)
}

// RollbackSwap 把 orbID（一次保留期内热换的目标）上的线程搬回保留的旧 orb：新建 kind = rollback 的搬迁，
// quiesce → create_orb（唤醒旧 orb）→ probe（换来之后有过新消息即失败）→ rebind。
// 换来的 orb 随后立即回收（retain_until = 完成时刻）。
func (s *Service) RollbackSwap(ctx context.Context, orbID, by string) (OrbSwap, error) {
	by, err := normRequestedBy(by)
	if err != nil {
		return OrbSwap{}, err
	}
	if _, err := s.st.Q.GetOrb(ctx, orbID); errors.Is(err, sql.ErrNoRows) {
		return OrbSwap{}, errf("not_found", "orb not found")
	} else if err != nil {
		return OrbSwap{}, err
	}
	orig, ok, err := s.rollbackCandidate(ctx, orbID)
	if err != nil {
		return OrbSwap{}, err
	}
	if !ok {
		return OrbSwap{}, errf(CodeSwapNoRollback, "this orb has no retained previous orb to roll back to")
	}
	old := *orig.FromOrbID
	id := ids.New("swp")
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		prev, err := q.GetOrb(ctx, old)
		if err != nil {
			return err
		}
		if prev.DeletedAt != nil || prev.State == orbs.StateDeleting || prev.State == orbStateDeleted {
			return errf(CodeSwapNoRollback, "the previous orb has been deleted")
		}
		if err := swapActiveTx(ctx, q, orbID); err != nil {
			return err
		}
		if err := swapActiveTx(ctx, q, old); err != nil {
			return err
		}
		rows, err := swapThreadsTx(ctx, q, orbID, CodeSwapNoRollback)
		if err != nil {
			return err
		}
		if err := q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: id, Kind: SwapKindRollback, Stage: SwapStageQuiesce, FromOrbID: &orbID,
			ToOrbID: &old, TargetProvider: prev.ProviderID, TargetType: prev.Type, RequestedBy: by, Now: s.now()}); err != nil {
			return err
		}
		for _, t := range rows {
			if err := q.AddSwapOpThread(ctx, db.AddSwapOpThreadParams{OpID: id, ThreadID: t.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return OrbSwap{}, asThreadErr(err)
	}
	slog.Info("threads: 受理 orb 回滚", "op", id, "orb", orbID, "to", old, "by", by)
	s.publishOrbs(ctx, orbID, old)
	s.go_(func(ctx context.Context) { s.runSwap(ctx, id) })
	return s.swapViewByID(ctx, id)
}

// CancelSwap 取消 orb 的未结束搬迁：只在等待静止阶段接受（之后已经拍快照或建了新 orb），否则 swap_not_cancellable。
// 暂持的输入放回原 orb。
func (s *Service) CancelSwap(ctx context.Context, orbID string) (OrbSwap, error) {
	op, err := s.st.Q.GetActiveSwapOpByOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return OrbSwap{}, errf(CodeSwapNotCancellable, "this orb has no swap in progress")
	}
	if err != nil {
		return OrbSwap{}, err
	}
	n, err := s.st.Q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: op.ID, FromStage: SwapStageQuiesce, Stage: SwapStageCancelled, Now: s.now()})
	if err != nil {
		return OrbSwap{}, err
	}
	if n == 0 {
		return OrbSwap{}, errf(CodeSwapNotCancellable, "the swap is past waiting for threads to settle and can no longer be cancelled")
	}
	slog.Info("threads: 取消 orb 搬迁", "op", op.ID, "orb", orbID)
	s.swapEnded(ctx, op.ID, "")
	s.publishOrbs(ctx, deref(op.FromOrbID), deref(op.ToOrbID))
	return s.swapViewByID(ctx, op.ID)
}

// recoverSwaps 在启动时续作未结束的搬迁；不认识的 kind / stage（更新的版本写的）只告警、不改动。
func (s *Service) recoverSwaps(rows []db.SwapOp) {
	for _, op := range rows {
		if !knownSwap(op.Kind, op.Stage) {
			slog.Warn("threads: 跳过不认识的搬迁", "op", op.ID, "kind", op.Kind, "stage", op.Stage)
			continue
		}
		id := op.ID
		s.go_(func(ctx context.Context) { s.runSwap(ctx, id) })
	}
}

// retainLoop 周期性地回收保留期已过的旧 orb。
func (s *Service) retainLoop(ctx context.Context) {
	tick := time.NewTicker(swapRetainInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.retainSweep(ctx)
		}
	}
}

// retainSweep 把保留期已过的旧 orb 交给 DeleteUnused（仍有线程引用的不删），然后记 from_released_at。正在参与另一次
// 搬迁（例如被回滚唤醒）的旧 orb 跳过。
func (s *Service) retainSweep(ctx context.Context) {
	rows, err := s.st.Q.ListExpiredRetainedOrbs(ctx, s.now())
	if err != nil {
		slog.Warn("threads: 读取到期的旧 orb 失败", "err", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	active, err := s.st.Q.ListSwapOrbIDsActive(ctx)
	if err != nil {
		slog.Warn("threads: 读取在途搬迁失败", "err", err)
		return
	}
	for _, op := range rows {
		from := *op.FromOrbID
		if slices.Contains(active, from) {
			continue
		}
		// 换过去的 orb 不见了：旧 orb 可能是最后一份，等主人决定（重新查找或在新环境继续）
		if to, err := s.st.Q.GetOrb(ctx, deref(op.ToOrbID)); err != nil {
			slog.Warn("threads: 读取换过去的 orb 失败，暂不回收旧 orb", "op", op.ID, "orb", from, "err", err)
			continue
		} else if m, err := orbs.Missing(ctx, s.st.Q, to); err != nil || m != nil {
			continue
		}
		if _, err := s.orbs.DeleteUnused(ctx, from, ""); err != nil && !errors.Is(err, orbs.ErrNotFound) {
			slog.Warn("threads: 回收旧 orb 失败", "op", op.ID, "orb", from, "err", err)
			continue
		}
		if _, err := s.st.Q.MarkFromReleased(ctx, db.MarkFromReleasedParams{Now: s.now(), ID: op.ID}); err != nil {
			slog.Warn("threads: 记录旧 orb 已回收失败", "op", op.ID, "err", err)
			continue
		}
		s.publishOrbs(ctx, from, deref(op.ToOrbID))
	}
}

// publishOrbs 推送 orb 的最新状态（阶段变化时来源与目标两台都推，前端已订阅 orb 变化）。
func (s *Service) publishOrbs(ctx context.Context, orbIDs ...string) {
	for _, id := range orbIDs {
		if id == "" {
			continue
		}
		if o, err := s.st.Q.GetOrb(ctx, id); err == nil {
			s.out().Orb(s.orbAPI(ctx, o))
		}
	}
}

// claimSwap / releaseSwap 让同一搬迁同时只有一个 runSwap 推进（受理与恢复可能并发启动）。
func (s *Service) claimSwap(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.swapRunning[id] {
		return false
	}
	s.swapRunning[id] = true
	return true
}

func (s *Service) releaseSwap(id string) {
	s.mu.Lock()
	delete(s.swapRunning, id)
	s.mu.Unlock()
}

// runSwap 推进搬迁直到结束；每一步先写阶段再做下一步。
func (s *Service) runSwap(ctx context.Context, id string) {
	if !s.claimSwap(id) {
		return
	}
	defer s.releaseSwap(id)
	if op, err := s.st.Q.GetSwapOp(ctx, id); err == nil && op.Kind == SwapKindRestore && op.FinishedAt == nil {
		s.markRestoring(ctx, id)
	}
	for {
		op, err := s.st.Q.GetSwapOp(ctx, id)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("threads: 读取搬迁失败", "op", id, "err", err)
			}
			return
		}
		if op.FinishedAt != nil {
			return
		}
		if !knownSwap(op.Kind, op.Stage) {
			slog.Warn("threads: 跳过不认识的搬迁", "op", op.ID, "kind", op.Kind, "stage", op.Stage)
			return
		}
		var step error
		switch op.Stage {
		case SwapStageQuiesce:
			step = s.swapQuiesce(ctx, op)
		case SwapStageSnapshot:
			step = s.swapSnapshot(ctx, op)
		case SwapStageExport:
			step = s.swapExport(ctx, op)
		case SwapStageImport:
			if op.Kind == SwapKindRenew {
				step = s.renewImport(ctx, op)
			} else {
				step = s.swapImport(ctx, op)
			}
		case SwapStageCreateOrb:
			step = s.swapCreateOrb(ctx, op)
		case SwapStageProbe:
			step = s.swapProbe(ctx, op)
		case SwapStageRebind:
			step = s.swapRebind(ctx, op)
		}
		var f *swapFailure
		switch {
		case step == nil:
			continue
		case errors.As(step, &f):
			if ctx.Err() != nil {
				return
			}
			s.failSwap(ctx, op, f.code, f.err)
			return
		case errors.Is(step, errSwapStop):
			return
		default:
			if ctx.Err() == nil {
				slog.Warn("threads: 搬迁中断，重启后续作", "op", op.ID, "stage", op.Stage, "err", step)
			}
			return
		}
	}
}

// advanceSwap 把阶段从 from 推进到 to 并推送两台 orb；0 行（被取消或别处推进）时返回 nil，由 runSwap 重读决定。
func (s *Service) advanceSwap(ctx context.Context, op db.SwapOp, to string) error {
	if _, err := s.st.Q.SetSwapOpStage(ctx, db.SetSwapOpStageParams{ID: op.ID, FromStage: op.Stage, Stage: to, Now: s.now()}); err != nil {
		return err
	}
	s.publishOrbs(ctx, deref(op.FromOrbID), deref(op.ToOrbID))
	return nil
}

// sleepSwap 等 d；控制面关闭时返回 errSwapStop。
func sleepSwap(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return errSwapStop
	case <-t.C:
		return nil
	}
}

// swapStillAt 报告搬迁是否仍未结束且停在 stage：是则 nil，已被别处结束（取消）或推进则 errSwapStop。
func (s *Service) swapStillAt(ctx context.Context, id, stage string) error {
	op, err := s.st.Q.GetSwapOp(ctx, id)
	if err != nil {
		return err
	}
	if op.FinishedAt != nil || op.Stage != stage {
		return errSwapStop
	}
	return nil
}

// swapQuiesce：暂持输入已由 swapGateLocked 生效；每 swapQuiescePoll 调一次 TryQuiesce，静止时在闸门内把阶段推进到
// 下一步（snapshot、跨 provider 的 export 或回滚的 create_orb）。来源已冻结 / 停机时线程本就静止，直接推进、不唤醒
// （跨 provider 的导出在 export 阶段做维护唤醒）。超过 quiesce_timeout 失败。
func (s *Service) swapQuiesce(ctx context.Context, op db.SwapOp) error {
	from := deref(op.FromOrbID)
	next := SwapStageSnapshot
	switch op.Kind {
	case SwapKindRollback:
		next = SwapStageCreateOrb
	case SwapKindTransfer:
		next = SwapStageExport
	}
	// 主人的写入与线程的回合一样要先结束：有在途写入时不推进；推进之后写入口关着，直到改绑或失败（之后的写入等到那时，
	// 落在线程那时所在的 orb 上）
	commit := func() bool {
		if !s.orbs.CloseWrites(from) {
			return false
		}
		n, err := s.st.Q.SetSwapOpStage(ctx, db.SetSwapOpStageParams{ID: op.ID, FromStage: SwapStageQuiesce, Stage: next, Now: s.now()})
		if err != nil || n != 1 {
			s.orbs.OpenWrites(from, false)
			return false
		}
		return true
	}
	for {
		o, err := s.st.Q.GetOrb(ctx, from)
		if err != nil {
			return err
		}
		missing, err := orbs.Missing(ctx, s.st.Q, o)
		if err != nil {
			return err
		}
		// 受理之前就批准的配置调整、正在做的恢复，等它有了结果再拍快照：否则它会落到换下的那台上，agent 却以为
		// 新环境换过了。受理之后不会再有新的（swapActiveTx）。机器不见了的不等，它做不成任何调整
		resizing := false
		if missing == nil {
			if resizing, err = s.resizeInFlight(ctx, from); err != nil {
				return err
			}
		}
		if resizing {
			if s.now() >= op.CreatedAt+resizeTimeout.Milliseconds() {
				return swapFail(SwapFailQuiesceTimeout, "a size change (resize) of orb %s still has no result; try again once the provider responds", from)
			}
			if fn := s.swapWaitsResize; fn != nil {
				fn(from)
			}
			// 机器不见了的（回滚走它）同样没有东西在跑
		} else if o.State == orbs.StateFrozen || o.State == orbs.StateStopped || missing != nil {
			if commit() {
				s.publishOrbs(ctx, from, deref(op.ToOrbID))
				return nil
			}
		} else if s.TryQuiesce(from, commit) {
			s.publishOrbs(ctx, from, deref(op.ToOrbID))
			return nil
		}
		if err := s.swapStillAt(ctx, op.ID, SwapStageQuiesce); err != nil {
			if errors.Is(err, errSwapStop) {
				return nil // 已取消或已推进：runSwap 重读
			}
			return err
		}
		if d := s.cfg.Swap.QuiesceTimeout; d > 0 && s.now() >= op.CreatedAt+d.Milliseconds() {
			return swapFail(SwapFailQuiesceTimeout, "threads or file writes on orb %s did not settle within %s", from, d)
		}
		if err := sleepSwap(ctx, swapQuiescePoll); err != nil {
			return err
		}
	}
}

// swapSnapshot 以受理时落库的快照 id 拍来源 orb 的快照（按 (orb, id) 幂等，重启后加入原任务）。
func (s *Service) swapSnapshot(ctx context.Context, op db.SwapOp) error {
	from := deref(op.FromOrbID)
	if err := s.orbs.Snapshot(ctx, from, deref(op.SnapshotID)); err != nil {
		if ctx.Err() != nil {
			return errSwapStop
		}
		return swapFail(SwapFailSnapshot, "snapshot of orb %s failed: %w", from, err)
	}
	return s.advanceSwap(ctx, op, SwapStageCreateOrb)
}

// swapCreateOrb 建出（或沿用已建的）目标 orb 并等它就绪。快照热换：目标与 swap_ops.to_orb_id 同一事务写入
// （CreateParams.SwapOp），重启后沿用它，不建第二台；沿用来源的项目、GitHub 身份与全自动标记，不带 Profile（改绑时移交）。
// 回滚：唤醒保留的旧 orb。跨 provider 热换与恢复：目标规格见 workspaceTarget（workspace.go），就绪后进入 import。
func (s *Service) swapCreateOrb(ctx context.Context, op db.SwapOp) error {
	from := deref(op.FromOrbID)
	to := deref(op.ToOrbID)
	if op.Kind == SwapKindTransfer {
		// 内容已经保存：来源停机，直到改绑或失败
		if err := s.orbs.StopForArchive(ctx, from); err != nil {
			slog.Warn("threads: 保存之后让来源 orb 停机失败", "op", op.ID, "orb", from, "err", err)
		}
	}
	if op.Kind == SwapKindRenew {
		if err := s.renewGiveUp(ctx, from); err != nil {
			return err
		}
	}
	if to == "" && op.Kind == SwapKindSnapshot {
		// 升级前的行或没走 CreateParams.SwapOp 的目标：按快照 id 找回未绑定的那台
		if o, err := s.st.Q.FindUnboundSnapshotOrb(ctx, deref(op.SnapshotID)); err == nil {
			to = o.ID
		}
	}
	if to == "" {
		var req OrbCreate
		var notices []string
		switch op.Kind {
		case SwapKindTransfer, SwapKindRestore:
			r, n, err := s.workspaceTarget(ctx, op)
			if err != nil {
				return err
			}
			req, notices = r, n
		case SwapKindRenew:
			src, err := s.st.Q.GetOrb(ctx, from)
			if err != nil {
				return err
			}
			req = OrbCreate{ProviderID: op.TargetProvider, Type: op.TargetType, ProjectID: deref(src.ProjectID),
				GithubIdentity: src.GithubIdentity, Automation: src.Automation, Untrusted: src.Untrusted, SwapOp: op.ID}
		default:
			src, err := s.st.Q.GetOrb(ctx, from)
			if err != nil {
				return err
			}
			// 新 orb 沿用来源的 GitHub 身份、全自动与不可信标记（跨计划契约 10，M38）。热换只用这台 orb 自己的快照（SnapshotID
			// 非空时 orbs 不选用项目快照），也不认领预热池（契约 11）。
			req = OrbCreate{Type: op.TargetType, ProjectID: deref(src.ProjectID), SnapshotOf: from, SnapshotID: deref(op.SnapshotID),
				GithubIdentity: src.GithubIdentity, Automation: src.Automation, Untrusted: src.Untrusted, SwapOp: op.ID}
		}
		o, err := s.orbs.Create(ctx, req)
		if err != nil {
			if ctx.Err() != nil {
				return errSwapStop
			}
			if err := s.swapStillAt(ctx, op.ID, SwapStageCreateOrb); err != nil {
				return err
			}
			code := SwapFailCreate
			if errors.Is(err, orbs.ErrNoProvider) {
				code = SwapFailNoProvider
			}
			return swapFail(code, "creating the new orb failed: %w", err)
		}
		to = o.ID
		op.ToOrbID = &to
		s.publishOrbs(ctx, from, to)
		s.swapNotice(ctx, op.ID, notices...)
	}
	// 新 orb 接替来源的关联仓库挂载（M53；恢复的来源是归档行的 orb，已软删但挂载行仍在）。幂等，重启续作时再复制一次无妨；
	// 回滚时把新 orb 上中途挂载的仓库带回旧 orb。目标的 runPhase 按挂载清单克隆（快照热换已有检出则跳过）。
	if from != "" && from != to {
		if err := s.orbs.CopyLinked(ctx, from, to); err != nil {
			if ctx.Err() != nil {
				return errSwapStop
			}
			return err
		}
	}
	if err := s.waitSwapTarget(ctx, op, to); err != nil {
		return err
	}
	op.ToOrbID = &to
	next := SwapStageProbe
	if importsWorkspace(op.Kind) {
		next = SwapStageImport
	}
	return s.advanceSwap(ctx, op, next)
}

// waitSwapTarget 等目标 orb ready 且 link 已接入；冻结 / 停机的（回滚的旧 orb）先唤醒，failed / 删除即失败。
// 跨 provider 热换与恢复在导入完成之前，等的是目标跑完 setup、停下来等导入（orbs.AwaitingImport）。
func (s *Service) waitSwapTarget(ctx context.Context, op db.SwapOp, to string) error {
	woke := false
	importing := importsWorkspace(op.Kind) && op.Stage != SwapStageProbe
	for {
		if importing && s.orbs.AwaitingImport(to) {
			return nil
		}
		o, err := s.st.Q.GetOrb(ctx, to)
		if errors.Is(err, sql.ErrNoRows) {
			return swapFail(SwapFailCreate, "the target orb %s no longer exists", to)
		}
		if err != nil {
			return err
		}
		switch o.State {
		case orbStateReady:
			if _, ok := s.orbs.Ctl(to); ok {
				return nil
			}
		case orbStateFailed, orbs.StateDeleting, orbStateDeleted:
			return swapFail(SwapFailCreate, "the target orb %s is %s", to, o.State)
		case orbs.StateFrozen, orbs.StateStopped:
			if !woke {
				if err := s.orbs.Wake(ctx, to); err != nil {
					if ctx.Err() != nil {
						return errSwapStop
					}
					return swapFail(SwapFailCreate, "waking orb %s failed: %w", to, err)
				}
				woke = true
			}
		default:
			m, err := orbs.Missing(ctx, s.st.Q, o)
			if err != nil {
				return err
			}
			if m != nil && s.now()-m.Since >= swapMissingWait.Milliseconds() {
				return swapFail(SwapFailCreate, "the target orb %s could not be reached: %s: %s", to, m.Reason, m.Detail)
			}
		}
		if err := s.swapStillAt(ctx, op.ID, op.Stage); err != nil {
			return err
		}
		if err := sleepSwap(ctx, swapPoll); err != nil {
			return err
		}
	}
}

// swapProbe 对目标 orb 发 swap.probe：每个线程的会话目录、工作目录与控制面游标；任何线程不通过即失败。
// 回滚时目标是旧盘：换来之后在新 orb 上有过新消息的不能回去（旧盘上没有它们）。
func (s *Service) swapProbe(ctx context.Context, op db.SwapOp) error {
	to := deref(op.ToOrbID)
	if err := s.waitSwapTarget(ctx, op, to); err != nil {
		return err
	}
	tids, err := s.st.Q.ListSwapOpThreads(ctx, op.ID)
	if err != nil {
		return err
	}
	var movedAt int64
	if op.Kind == SwapKindRollback {
		orig, err := s.st.Q.GetRetainedSwapOpByTarget(ctx, deref(op.FromOrbID))
		if err != nil {
			return err
		}
		movedAt = deref(orig.FinishedAt)
	}
	var list []apigen.LinkCtlSwapProbeThread
	for _, id := range tids {
		row, err := s.st.Q.GetThread(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue // 搬迁期间删掉的线程：改绑的 CAS 本就不会再看到它
		}
		if err != nil {
			return err
		}
		if op.Kind == SwapKindRollback {
			talked, err := s.st.Q.HasMessagesSince(ctx, db.HasMessagesSinceParams{ThreadID: id, Since: movedAt})
			if err != nil {
				return err
			}
			if talked {
				return swapFail(SwapFailProbe, "%s has new messages since the move", id)
			}
		}
		cs, err := s.swapCursors(ctx, op.Kind, id)
		if err != nil {
			return err
		}
		pt := apigen.LinkCtlSwapProbeThread{ThreadID: id, SessionDir: row.SessionDir, Cwd: row.Cwd, Cursors: cs}
		list = append(list, pt)
	}
	if len(list) > 0 {
		res, err := s.orbs.SwapProbe(ctx, to, list, s.cfg.Swap.ProbeTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return errSwapStop
			}
			return swapFail(SwapFailProbe, "swap.probe on orb %s failed: %w", to, err)
		}
		var bad []string
		for _, r := range res.Threads {
			if r.Ok {
				continue
			}
			msg := r.ThreadID + ": " + string(deref(r.Reason))
			if d := deref(r.Detail); d != "" {
				msg += " (" + d + ")"
			}
			bad = append(bad, msg)
		}
		if len(bad) > 0 {
			return swapFail(SwapFailProbe, "sessions cannot be resumed on orb %s: %s", to, strings.Join(bad, "; "))
		}
	}
	return s.advanceSwap(ctx, op, SwapStageRebind)
}

// swapRebind：先停掉来源 orb 上各线程的 agent（旧 orb 冻结前不再写会话），再在一个事务里（经 ProfileHandOver，与
// Profile 租约、桌面出口覆盖的移交同一事务）核对线程集合、CAS 改绑、复制未过期的公开分享并把阶段写成 done。
// 提交后各线程改指新 orb、放出暂持的输入并启动 agent；旧 orb 冻结保留到 retain_until。跨 provider 热换在同一事务里软删
// 中转归档、提交后删文件；恢复走 restoreRebind（来源 orb 已删除，没有 Profile 移交）。
func (s *Service) swapRebind(ctx context.Context, op db.SwapOp) error {
	if op.Kind == SwapKindRestore {
		return s.restoreRebind(ctx, op)
	}
	from, to := deref(op.FromOrbID), deref(op.ToOrbID)
	tids, err := s.st.Q.ListSwapOpThreads(ctx, op.ID)
	if err != nil {
		return err
	}
	if ctl, ok := s.orbs.Ctl(from); ok {
		for _, id := range tids {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := ctl.Call(cctx, "agent.stop", apigen.LinkCtlAgentStopParams{ThreadID: id, GraceSeconds: 5}, nil); err != nil {
				slog.Debug("threads: 改绑前 agent.stop 失败", "thread", id, "err", err)
			}
			cancel()
		}
	}
	members := make(map[string]bool, len(tids))
	for _, id := range tids {
		members[id] = true
	}
	now := s.now()
	retain := now
	if op.Kind == SwapKindSnapshot || op.Kind == SwapKindTransfer {
		retain = now + s.cfg.Swap.RetainOld.Milliseconds()
	}
	src, err := s.st.Q.GetOrb(ctx, from)
	if err != nil {
		return err
	}
	if missing, err := orbs.Missing(ctx, s.st.Q, src); err != nil {
		return err
	} else if missing != nil {
		retain = keptUntilDeleted
	}
	var moved []db.Thread
	inTx := func(q *db.Queries) error {
		cur, err := q.ListThreadsByOrb(ctx, &from)
		if err != nil {
			return err
		}
		for _, r := range cur {
			if !members[r.ID] {
				return fmt.Errorf("%w: thread %s", errThreadsChanged, r.ID)
			}
		}
		n, err := q.RebindThreadsCAS(ctx, db.RebindThreadsCASParams{ToOrb: to, FromOrb: from, UpdatedAt: now})
		if err != nil {
			return err
		}
		if n != int64(len(cur)) {
			return fmt.Errorf("%w: rebound %d of %d threads", errThreadsChanged, n, len(cur))
		}
		if op.Kind == SwapKindRenew { // 放回去的附件已经登记过
			if err = renewCursorsTx(ctx, q, cur); err == nil {
				err = q.KeepRetainedFor(ctx, db.KeepRetainedForParams{Keep: &retain, Now: now, ToOrb: from})
			}
		} else {
			err = q.CarryOrbCopies(ctx, db.CarryOrbCopiesParams{ToOrb: to, FromOrb: from})
		}
		if err != nil {
			return err
		}
		shares, err := q.ListPortalSharesByOrb(ctx, from)
		if err != nil {
			return err
		}
		for _, sh := range shares {
			if sh.ExpiresAt <= now {
				continue
			}
			if err := q.UpsertPortalShare(ctx, db.UpsertPortalShareParams{OrbID: to, Port: sh.Port, CreatedAt: sh.CreatedAt, ExpiresAt: sh.ExpiresAt}); err != nil {
				return err
			}
		}
		if op.Kind == SwapKindRollback {
			// 被回滚的那次热换不再有回滚窗口，它的旧 orb（就是这次的目标）也不再由 retainSweep 回收
			if orig, err := q.GetRetainedSwapOpByTarget(ctx, from); err == nil && deref(orig.FromOrbID) == to {
				if _, err := q.MarkFromReleased(ctx, db.MarkFromReleasedParams{Now: now, ID: orig.ID}); err != nil {
					return err
				}
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if a := deref(op.ArchiveID); a != "" {
			// 中转归档随改绑一起软删（文件在提交后删；崩溃留下的孤儿文件由 wsarchive.Recover 清理）
			if _, err := q.SetWorkspaceArchiveDeleted(ctx, db.SetWorkspaceArchiveDeletedParams{Now: now, ID: a}); err != nil {
				return err
			}
		}
		n, err = q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: op.ID, FromStage: SwapStageRebind, Stage: SwapStageDone, RetainUntil: &retain, Now: now})
		if err != nil {
			return err
		}
		if n == 0 {
			return errSwapMoved
		}
		moved = cur
		return nil
	}
	if s.handOver != nil {
		err = s.handOver.HandOver(ctx, from, to, inTx)
	} else {
		err = s.st.Tx(ctx, inTx)
	}
	switch {
	case errors.Is(err, errThreadsChanged):
		return swapFail(SwapFailThreadsChanged, "%w", err)
	case errors.Is(err, errSwapMoved):
		return errSwapStop
	case err != nil:
		if ctx.Err() != nil {
			return errSwapStop
		}
		return swapFail(SwapFailRebind, "rebinding threads failed: %w", err)
	}
	slog.Info("threads: orb 搬迁完成", "op", op.ID, "kind", op.Kind, "from", from, "to", to, "threads", len(moved))
	s.dropArchive(ctx, deref(op.ArchiveID))
	s.rebound(ctx, to, moved)
	s.orbs.OpenWrites(from, true)
	s.publishOrbs(ctx, from, to)
	if retain != keptUntilDeleted && op.Kind != SwapKindTransfer { // 不见了的本就没在跑；跨 provider 的来源保存之后就停机了
		if err := s.orbs.Pause(ctx, from, orbs.PauseFreeze); err != nil {
			slog.Info("threads: 冻结被换下的 orb 未执行", "orb", from, "err", err)
		}
	}
	return errSwapStop
}

// rebound 在改绑提交后更新各线程的内存状态（同 orb 删除时的重置，handleOrbEvent），放出暂持的输入并在新 orb 上启动 agent。
// 提交之后（Profile 装载期间）才从库加载的线程已经指向新 orb，期间受理的命令已按新 orb 排队或下发：不重置，免得关掉
// 新 orb 上刚起的 agent、丢掉在途应答；没有 agent 时照常启动。恢复的线程（原来没有 orb）同时清掉恢复中与上次恢复失败的标记。
func (s *Service) rebound(ctx context.Context, to string, rows []db.Thread) {
	var starts []string
	for _, r := range rows {
		t, err := s.get(ctx, r.ID)
		if err != nil {
			continue
		}
		t.mu.Lock()
		if t.orbID == to {
			if t.agent == nil && !t.starting && (r.ArchivedAt == nil || len(t.queue) > 0 || len(t.msgOrder) > 0) {
				starts = append(starts, t.id)
			}
			t.mu.Unlock()
			continue
		}
		if t.orbID == "" {
			t.restoring = false
			s.clearFailedLocked(t)
		}
		t.orbID = to
		if t.agent != nil {
			t.agent.close()
			t.agent = nil
		}
		t.stopping = false
		t.wakeAfterStart = false
		s.setAgentStatusLocked(t, apigen.AgentStatusNone)
		t.unsynced = false
		s.resetLiveLocked(t)
		s.broadcastLiveResetLocked(t, true)
		_ = s.releaseHeldLocked(ctx, t) // 已记日志，仍暂持
		if !s.recompute(ctx, t) {
			s.publish(ctx, t.id)
		}
		// 归档线程不主动启动 agent，除非有待下发的输入（同 handleOrbEvent 的就绪规则）
		if r.ArchivedAt == nil || len(t.queue) > 0 || len(t.msgOrder) > 0 {
			starts = append(starts, t.id)
		}
		t.mu.Unlock()
	}
	for _, id := range starts {
		s.scheduleStart(id)
	}
}

// failSwap 以 failed 结束搬迁：快照热换删掉目标 orb（没有线程，快照随它释放），回滚把唤醒的旧 orb 重新冻结；线程留在
// 来源 orb（不进 error），暂持的输入放回并推一条 notice。来源 orb 从不删除。跨 provider 热换同快照热换删掉目标，并删除
// 中转归档；恢复走 failRestore（线程没有可回的 orb：进 error，归档保留，暂持的消息留到下一次恢复）。
func (s *Service) failSwap(ctx context.Context, op db.SwapOp, code string, cause error) {
	if op.Kind == SwapKindRestore {
		s.failRestore(ctx, op, code, cause)
		return
	}
	// 阶段开始时读到的行可能还没有目标（本阶段刚建出来，与 orb 同一事务写入 to_orb_id）：以库里的为准
	if cur, err := s.st.Q.GetSwapOp(ctx, op.ID); err == nil {
		op.ToOrbID, op.ArchiveID = cur.ToOrbID, cur.ArchiveID
	}
	to := deref(op.ToOrbID)
	if op.Kind == SwapKindSnapshot && to == "" {
		if o, err := s.st.Q.FindUnboundSnapshotOrb(ctx, deref(op.SnapshotID)); err == nil {
			to = o.ID
		}
	}
	if to != "" {
		if op.Kind != SwapKindRollback {
			if _, err := s.orbs.DeleteUnused(ctx, to, ""); err != nil {
				slog.Warn("threads: 回收失败搬迁的目标 orb 失败", "op", op.ID, "orb", to, "err", err)
			}
		} else if err := s.orbs.Pause(ctx, to, orbs.PauseFreeze); err != nil {
			slog.Info("threads: 重新冻结回滚失败的旧 orb 未执行", "orb", to, "err", err)
		}
	}
	s.dropArchive(ctx, deref(op.ArchiveID))
	msg := cause.Error()
	n, err := s.st.Q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: op.ID, FromStage: op.Stage, Stage: SwapStageFailed, ErrorCode: &code, Error: &msg, Now: s.now()})
	if err != nil || n == 0 {
		if err != nil {
			slog.Warn("threads: 记录搬迁失败失败", "op", op.ID, "err", err)
		}
		return
	}
	if op.Kind == SwapKindTransfer && op.Stage != SwapStageQuiesce {
		// 来源为保存停过机：重新唤醒，服务照常起来（线程的消息也会唤醒它，但没有消息时服务也该回来）
		from := deref(op.FromOrbID)
		if err := s.orbs.Wake(ctx, from); err != nil {
			slog.Warn("threads: 更换失败后唤醒来源 orb 失败", "op", op.ID, "orb", from, "err", err)
		}
		s.orbs.Resume(from)
	}
	s.orbs.OpenWrites(deref(op.FromOrbID), false)
	slog.Warn("threads: orb 搬迁失败，线程留在原 orb", "op", op.ID, "kind", op.Kind, "orb", deref(op.FromOrbID), "code", code, "err", cause)
	s.swapEnded(ctx, op.ID, fmt.Sprintf("Changing this thread's orb failed (%s); the thread stays on its current orb. %s", code, msg))
	s.publishOrbs(ctx, deref(op.FromOrbID), to)
}

// swapEnded 在搬迁失败或取消后把暂持的输入放回线程现在的 orb（returnHeldLocked），notice 非空时推给每个线程。
// returnHeldLocked 不唤醒已冻结 / 停机的 orb，搬迁结束后才加载的线程（暂持帧在 get 里已按搬迁结束放出）也不经过它：
// 这两种情况队列里有待下发的输入时在这里唤醒，同普通命令。
func (s *Service) swapEnded(ctx context.Context, opID, notice string) {
	tids, err := s.st.Q.ListSwapOpThreads(ctx, opID)
	if err != nil {
		slog.Warn("threads: 读取搬迁线程失败", "op", opID, "err", err)
		return
	}
	var frame json.RawMessage
	if notice != "" {
		frame, _ = json.Marshal(map[string]string{"type": "notice", "level": "warning", "message": notice, "source": "oryn"})
	}
	for _, id := range tids {
		t, err := s.get(ctx, id)
		if err != nil {
			continue
		}
		t.mu.Lock()
		held := len(t.swapHeld) > 0
		if held {
			s.returnHeldLocked(ctx, t)
		} else {
			s.recompute(ctx, t)
		}
		st := s.orbState(t.orbID)
		down := st == orbStateFailed || st == orbs.StateDeleting || st == orbStateDeleted
		woken := held && !orbGoingDown(st) // returnHeldLocked 已按需唤醒
		if !woken && t.orbID != "" && !t.stopping && !down && !(t.agentReady() && !orbSuspended(st)) && (t.queueNeedsWake() || len(t.msgOrder) > 0) {
			s.wake(t.id, t.orbID)
		}
		if frame != nil {
			s.out().Frame(t.id, frame)
		}
		t.mu.Unlock()
	}
}
