package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M39 工作区恢复（docs/plan-m39.md 第 7 节；kind = restore，状态机本体在 swap.go）：orb 被闲置回收删掉后，线程 orb_id
// 为空、workspace_archive_id 指向 ready 的归档。发消息、唤醒或 POST …/workspace/restore 启动恢复：以 orb 为单位，引用该
// 归档的全部线程（含已归档的）一起改绑到同一台新 orb。create_orb → import → probe → rebind。新 orb 沿用归档记下的
// provider / 类型（不可用时取项目默认）、GitHub 身份、全自动与不可信标记；桌面状态（Profile、模式、出口覆盖）按归档原样
// 「显式指定」，绝不回落到项目默认 Profile。不可信归档不认领预热池、不选用项目快照（orbs.Create 对 Untrusted 不选用；
// 这里从不认领池），记着 Profile 则硬拒绝。失败：删目标 orb、归档保留、线程进 error（reason 以 restore_failed: 开头）、
// 暂持的消息留在 startup_frames 等下一次恢复。

// 线程没有 orb 时的错误码（HTTP 409）。
const (
	// CodeWorkspaceRestoring：线程的工作区正在恢复，这条命令要等恢复完成。
	CodeWorkspaceRestoring = "workspace_restoring"
	// CodeWorkspaceSaved：线程的工作区已保存（orb 已被回收）；发一条消息即可恢复。
	CodeWorkspaceSaved = "workspace_saved"
	// RestoreFailedPrefix 是恢复失败时线程错误原因（Thread.error.reason）的前缀：restore_failed: <error_code>: <详情>。
	RestoreFailedPrefix = "restore_failed"
)

// 归档行的状态（表 workspace_archives 的 state，同 internal/wsarchive；本包不引用它）。
const archiveStateReady = "ready"

// archiveDesktop 是归档行 desktop_state 的 JSON（同 wsarchive.DesktopState）：profileId 空 = 显式无 Profile。
type archiveDesktop struct {
	ProfileID      string  `json:"profileId"`
	ProfileMode    string  `json:"profileMode,omitempty"`
	EgressOverride *string `json:"egressOverride,omitempty"`
}

// SetWorkspaceArchives 设置工作区归档服务（internal/wsarchive.Service）。须在 StartSwaps 之前、服务对外可用之前调用；
// 不设置时线程无 orb 一律 no_orb。
func (s *Service) SetWorkspaceArchives(w WorkspaceArchives) { s.wsa = w }

// ---- 受理 ----

// targetProviderOK 报告 provider 能否承载新建的目标 orb：未停用，且不是 runner 或协调宿主。
func targetProviderOK(p db.Provider) bool {
	return p.DisabledAt == nil && p.Driver != orbs.HostDriver && p.Driver != orbs.DriverRunner
}

// RestoreWorkspace 对应 POST /api/v1/threads/{id}/workspace/restore：启动（或加入已有的）恢复并返回那一次搬迁。
// 线程有 orb → conflict；没有可恢复的备份 → no_orb。by 是 owner / assistant。
func (s *Service) RestoreWorkspace(ctx context.Context, threadID, by string) (OrbSwap, error) {
	by, err := normRequestedBy(by)
	if err != nil {
		return OrbSwap{}, err
	}
	row, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return OrbSwap{}, ErrNotFound
	}
	if err != nil {
		return OrbSwap{}, err
	}
	if row.OrbID != nil && *row.OrbID != "" {
		return OrbSwap{}, errf("conflict", "this thread has an orb; there is nothing to restore")
	}
	if s.wsa == nil || row.WorkspaceArchiveID == nil {
		return OrbSwap{}, errf("no_orb", "this thread has no saved workspace to restore")
	}
	op, err := s.startRestore(ctx, *row.WorkspaceArchiveID, by)
	if err != nil {
		return OrbSwap{}, err
	}
	return s.swapViewByID(ctx, op)
}

// startRestore 启动归档的恢复并返回搬迁 id：已有未结束的恢复（swap_ops_active_from：来源是归档的 orb）时直接加入。
// 归档不是 ready（已过期、被释放）或已没有挂在它上面的线程 → no_orb。
func (s *Service) startRestore(ctx context.Context, archiveID, by string) (string, error) {
	a, err := s.wsa.Get(ctx, archiveID)
	if err != nil || a.State != archiveStateReady {
		return "", errf("no_orb", "this thread's saved workspace is no longer available")
	}
	prov, typ := s.restoreTarget(ctx, a)
	id := ids.New("swp")
	created := false
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if cur, err := q.GetActiveSwapOpByOrb(ctx, a.OrbID); err == nil {
			if cur.Kind != SwapKindRestore || deref(cur.ArchiveID) != a.ID {
				return errf(CodeWorkspaceRestoring, "this thread's workspace is being restored")
			}
			id = cur.ID
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		cur, err := q.GetWorkspaceArchive(ctx, a.ID)
		if err != nil || cur.State != archiveStateReady {
			return errf("no_orb", "this thread's saved workspace is no longer available")
		}
		rows, err := q.ListThreadsByArchive(ctx, a.ID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return errf("no_orb", "no thread is waiting for this saved workspace")
		}
		if err := q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: id, Kind: SwapKindRestore, Stage: SwapStageCreateOrb, FromOrbID: &a.OrbID,
			ArchiveID: &a.ID, TargetProvider: prov, TargetType: typ, RequestedBy: by, Now: s.now()}); err != nil {
			return err
		}
		for _, t := range rows {
			if err := q.AddSwapOpThread(ctx, db.AddSwapOpThreadParams{OpID: id, ThreadID: t.ID}); err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	if err != nil {
		return "", asThreadErr(err)
	}
	if created {
		slog.Info("threads: 开始恢复工作区", "op", id, "archive", a.ID, "orb", a.OrbID, "provider", prov, "type", typ, "by", by)
	}
	s.go_(func(ctx context.Context) { s.runSwap(ctx, id) })
	return id, nil
}

// restoreTarget 是恢复的目标规格：优先沿用归档的 provider / 类型；provider 已停用、不存在或类型已不在它的类型表里时
// 取空串（orbs.Create 按项目默认解析）。
func (s *Service) restoreTarget(ctx context.Context, a db.WorkspaceArchive) (string, string) {
	p, err := s.st.Q.GetProvider(ctx, a.ProviderID)
	if err != nil || !targetProviderOK(p) || !typeOf(p, a.Type) {
		return "", ""
	}
	return p.ID, a.Type
}

func typeOf(p db.Provider, typ string) bool {
	for _, t := range orbs.ProviderTypes(p) {
		if t.Name == typ {
			return true
		}
	}
	return false
}

// ---- 线程无 orb 时的入口 ----

// restoreGateLocked 判定没有 orb（t.orbID 为空）的工作线程收到的命令：
//   - 改绑已提交、内存路由还没交接（库里已有 orb_id）：消息类命令暂持（rebound 放出），其余 workspace_restoring；
//   - 线程挂在 ready 的归档上：消息类命令暂持，并返回要启动的归档（调用方在暂持之后 beginRestoreLocked）；
//     其余命令回 workspace_restoring（正在恢复）或 workspace_saved；
//   - 否则 no_orb。
//
// 调用方持有 t.mu。
func (s *Service) restoreGateLocked(ctx context.Context, t *thread, cmdType string) (archiveID string, err error) {
	noOrb := errf("no_orb", "thread has no orb")
	if s.wsa == nil || t.kind != KindWork {
		return "", noOrb
	}
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return "", err
	}
	if row.OrbID != nil && *row.OrbID != "" {
		if heldCommands[cmdType] {
			return "", nil
		}
		return "", errf(CodeWorkspaceRestoring, cmdType+" is not available while this thread's workspace is being restored")
	}
	if row.WorkspaceArchiveID == nil {
		return "", noOrb
	}
	a, err := s.wsa.Get(ctx, *row.WorkspaceArchiveID)
	if err != nil || a.State != archiveStateReady {
		return "", noOrb
	}
	if !heldCommands[cmdType] {
		return "", s.savedErr(ctx, a)
	}
	return a.ID, nil
}

// wakeRestore 是 Wake 在线程没有 orb 时的处理：挂在 ready 的归档上 → 启动（或加入）恢复；改绑已提交、内存还没交接时
// 无需动作（rebound 会启动 agent）；否则 no_orb。
func (s *Service) wakeRestore(ctx context.Context, t *thread) error {
	if s.wsa == nil || t.kind != KindWork {
		return errf("no_orb", "thread has no orb")
	}
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return err
	}
	if row.OrbID != nil && *row.OrbID != "" {
		return nil
	}
	if row.WorkspaceArchiveID == nil {
		return errf("no_orb", "thread has no orb")
	}
	t.mu.Lock()
	s.markRestoringLocked(ctx, t)
	t.mu.Unlock()
	if _, err := s.startRestore(ctx, *row.WorkspaceArchiveID, "owner"); err != nil {
		t.mu.Lock()
		s.unmarkRestoringLocked(ctx, t)
		t.mu.Unlock()
		return err
	}
	return nil
}

// beginRestoreLocked 在一条消息暂持之后启动（或加入）恢复，并把线程标为恢复中。启动失败只记录：消息已持久化在
// startup_frames 里，下一条消息或 POST …/workspace/restore 会再启动。调用方持有 t.mu。
// 先标记再启动：恢复可能很快失败，failRestore 要等 t.mu，之后清掉标记、置 error，不会被这里的标记覆盖。
func (s *Service) beginRestoreLocked(ctx context.Context, t *thread, archiveID string) {
	if archiveID == "" {
		return
	}
	s.markRestoringLocked(ctx, t)
	if _, err := s.startRestore(ctx, archiveID, "owner"); err != nil {
		slog.Warn("threads: 启动工作区恢复失败，消息保持暂持", "thread", t.id, "archive", archiveID, "err", err)
		s.unmarkRestoringLocked(ctx, t)
	}
}

// restoreHeldAfterDelete 在回收删掉的 orb 的 deleted 事件之后（线程已与 orb 解绑）为删盘窗口里暂持了消息的线程启动
// （或加入）恢复（见 reclaimWindow）。不持 t.mu 调用。
func (s *Service) restoreHeldAfterDelete(ctx context.Context, ts []*thread) {
	for _, t := range ts {
		row, err := s.st.Q.GetThread(ctx, t.id)
		if err != nil || row.OrbID != nil || row.WorkspaceArchiveID == nil {
			continue
		}
		t.mu.Lock()
		if t.orbID == "" && len(t.swapHeld) > 0 {
			s.beginRestoreLocked(ctx, t, *row.WorkspaceArchiveID)
		}
		t.mu.Unlock()
	}
}

// markRestoringLocked 把没有 orb 的线程标为恢复中（状态 provisioning，清掉上次恢复失败）。调用方持有 t.mu。
func (s *Service) markRestoringLocked(ctx context.Context, t *thread) {
	if t.orbID != "" || t.restoring {
		return
	}
	t.restoring = true
	s.clearFailedLocked(t)
	if !s.recompute(ctx, t) {
		s.publish(ctx, t.id)
	}
}

// unmarkRestoringLocked 撤销恢复中标记（恢复没能启动）。调用方持有 t.mu。
func (s *Service) unmarkRestoringLocked(ctx context.Context, t *thread) {
	if !t.restoring {
		return
	}
	t.restoring = false
	if !s.recompute(ctx, t) {
		s.publish(ctx, t.id)
	}
}

// markRestoring 把一次恢复的全部线程标为恢复中（runSwap 开始推进 restore 时，含重启续作）。
func (s *Service) markRestoring(ctx context.Context, opID string) {
	tids, err := s.st.Q.ListSwapOpThreads(ctx, opID)
	if err != nil {
		return
	}
	for _, id := range tids {
		t, err := s.get(ctx, id)
		if err != nil {
			continue
		}
		t.mu.Lock()
		s.markRestoringLocked(ctx, t)
		t.mu.Unlock()
	}
}

// savedErr 是挂在 ready 归档上的线程不能执行的命令的错误：正在恢复 → workspace_restoring，否则 workspace_saved。
func (s *Service) savedErr(ctx context.Context, a db.WorkspaceArchive) error {
	if op, err := s.st.Q.GetActiveSwapOpByOrb(ctx, a.OrbID); err == nil && op.Kind == SwapKindRestore {
		return errf(CodeWorkspaceRestoring, "this thread's workspace is being restored; try again once it finishes")
	}
	return errf(CodeWorkspaceSaved, "this thread's workspace was saved; send a message to restore it")
}

// noOrbErr 是不触发恢复的入口（call、UIResponse、waitAgentReady、Fork）在线程没有 orb 时的错误：挂在 ready 归档上 →
// workspace_saved / workspace_restoring，否则 no_orb。
func (s *Service) noOrbErr(ctx context.Context, threadID string) error {
	if s.wsa != nil {
		if row, err := s.st.Q.GetThread(ctx, threadID); err == nil && row.OrbID == nil && row.WorkspaceArchiveID != nil {
			if a, err := s.wsa.Get(ctx, *row.WorkspaceArchiveID); err == nil && a.State == archiveStateReady {
				return s.savedErr(ctx, a)
			}
		}
	}
	return errf("no_orb", "thread has no orb")
}

// ---- 阶段 ----

// workspaceTarget 是恢复新建目标 orb 的参数与要推给线程的 notice：规格见 restoreTarget；身份与标记取归档行（契约 10）；
// Profile、模式与出口覆盖取归档的 desktop_state，以显式指定传入（ResolveForNewOrb 只走显式分支，空串即无 Profile）。
// 归档里的 Profile 已删除 → 以无 Profile 恢复并推 notice；出口覆盖指向已删除的代理同样去掉并推 notice。不可信归档记着
// Profile → untrusted_profile。不认领预热池；项目快照由 orbs.Create 决定（不可信 orb 不选用，契约 11）。
func (s *Service) workspaceTarget(ctx context.Context, op db.SwapOp) (OrbCreate, []string, error) {
	if s.wsa == nil {
		return OrbCreate{}, nil, swapFail(SwapFailCreate, "this control plane has no workspace archive service")
	}
	a, err := s.wsa.Get(ctx, deref(op.ArchiveID))
	if err != nil {
		if ctx.Err() != nil {
			return OrbCreate{}, nil, errSwapStop
		}
		return OrbCreate{}, nil, swapFail(SwapFailCreate, "reading the saved workspace failed: %w", err)
	}
	var desk archiveDesktop
	if len(a.DesktopState) > 0 {
		if err := json.Unmarshal(a.DesktopState, &desk); err != nil {
			return OrbCreate{}, nil, swapFail(SwapFailCreate, "the saved desktop state is unreadable: %w", err)
		}
	}
	if a.Untrusted && desk.ProfileID != "" {
		// 纵深防御：不可信 orb 不能带主人的浏览器 Profile（M38 已保证为空）
		return OrbCreate{}, nil, swapFail(SwapFailUntrustedProfile, "the saved workspace of an untrusted orb records browser profile %s", desk.ProfileID)
	}
	var notices []string
	mode := apigen.BrowserProfileModeExclusive
	if desk.ProfileMode == string(apigen.BrowserProfileModeReadonly) {
		mode = apigen.BrowserProfileModeReadonly
	}
	profile := desk.ProfileID
	if profile != "" {
		if _, err := s.st.Q.GetBrowserProfile(ctx, profile); errors.Is(err, sql.ErrNoRows) {
			profile = ""
			notices = append(notices, "The browser profile this thread used was deleted while its workspace was saved; the workspace was restored without a browser profile.")
		} else if err != nil {
			return OrbCreate{}, nil, err
		}
	}
	if profile != "" && s.profiles != nil {
		id, err := s.profiles.ResolveForNewOrb(ctx, &profile, deref(a.ProjectID), mode)
		if err != nil {
			return OrbCreate{}, nil, swapFail(SwapFailCreate, "browser profile %s cannot be used: %w", profile, err)
		}
		profile = id
	}
	egress := desk.EgressOverride
	if egress != nil && *egress != "" {
		if _, err := s.st.Q.GetBrowserProxy(ctx, *egress); errors.Is(err, sql.ErrNoRows) {
			egress = nil
			notices = append(notices, "The browser proxy this thread's desktop was set to use was deleted; the desktop follows its profile's proxy again.")
		} else if err != nil {
			return OrbCreate{}, nil, err
		}
	}
	req := OrbCreate{Provider: op.TargetProvider, Type: op.TargetType, ProjectID: deref(a.ProjectID), BrowserProfileID: profile,
		EgressOverride: egress, GithubIdentity: a.GithubIdentity, Automation: a.Automation, Untrusted: a.Untrusted, SwapOp: op.ID}
	if profile != "" {
		req.ProfileMode = string(mode)
	}
	return req, notices, nil
}

// swapImport：把归档导入目标 orb；导入前后 setup 输入不同时推 D2 的 notice（不重跑 setup）。
func (s *Service) swapImport(ctx context.Context, op db.SwapOp) error {
	to := deref(op.ToOrbID)
	if s.wsa == nil {
		return swapFail(SwapFailImport, "this control plane has no workspace archive service")
	}
	res, err := s.wsa.Import(ctx, deref(op.ArchiveID), to)
	if err != nil {
		if ctx.Err() != nil {
			return errSwapStop
		}
		return swapFail(SwapFailImport, "importing the workspace into orb %s failed: %w", to, err)
	}
	if res.SetupInputsChanged {
		s.swapNotice(ctx, op.ID, "The workspace was restored from its backup, and its environment scripts differ from the ones this orb was set up with; run `oryn orb setup run` if needed.")
	}
	return s.advanceSwap(ctx, op, SwapStageProbe)
}

// restoreRebind（restore）：一个事务里先读挂在归档上的线程数，再 CAS 改绑（RebindArchivedThreadsCAS：orb_id 为空且仍指向
// 归档的线程），两者必须相等（并发删除线程只会让两者一起变小）；同事务软删归档、写 done，并记 from_released_at（来源
// orb 早已删除，不交给 retainSweep）。提交后删归档文件，各线程改指新 orb、放出暂持的消息并启动 agent。
func (s *Service) restoreRebind(ctx context.Context, op db.SwapOp) error {
	to, archive := deref(op.ToOrbID), deref(op.ArchiveID)
	now := s.now()
	var moved []db.Thread
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		want, err := q.CountThreadsByArchive(ctx, archive)
		if err != nil {
			return err
		}
		rows, err := q.ListThreadsByArchive(ctx, archive)
		if err != nil {
			return err
		}
		n, err := q.RebindArchivedThreadsCAS(ctx, db.RebindArchivedThreadsCASParams{ToOrb: to, UpdatedAt: now, ArchiveID: archive})
		if err != nil {
			return err
		}
		if n != want {
			return fmt.Errorf("%w: rebound %d of %d threads on archive %s", errThreadsChanged, n, want, archive)
		}
		if _, err := q.SetWorkspaceArchiveDeleted(ctx, db.SetWorkspaceArchiveDeletedParams{Now: now, ID: archive}); err != nil {
			return err
		}
		n, err = q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: op.ID, FromStage: SwapStageRebind, Stage: SwapStageDone, RetainUntil: &now, Now: now})
		if err != nil {
			return err
		}
		if n == 0 {
			return errSwapMoved
		}
		if _, err := q.MarkFromReleased(ctx, db.MarkFromReleasedParams{Now: now, ID: op.ID}); err != nil {
			return err
		}
		moved = rows
		return nil
	})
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
	slog.Info("threads: 工作区恢复完成", "op", op.ID, "archive", archive, "to", to, "threads", len(moved))
	s.dropArchive(ctx, archive)
	s.rebound(ctx, to, moved)
	s.publishOrbs(ctx, to)
	return errSwapStop
}

// failRestore 以 failed 结束恢复：删掉建出的目标 orb，归档保留（可重试）；每个线程进 error（reason 为
// restore_failed: <code>: <详情>），暂持的消息留在 startup_frames，下一次恢复成功后下发。
func (s *Service) failRestore(ctx context.Context, op db.SwapOp, code string, cause error) {
	if cur, err := s.st.Q.GetSwapOp(ctx, op.ID); err == nil {
		op.ToOrbID = cur.ToOrbID
	}
	to := deref(op.ToOrbID)
	if to != "" {
		if _, err := s.orbs.DeleteUnused(ctx, to, ""); err != nil {
			slog.Warn("threads: 回收恢复失败的目标 orb 失败", "op", op.ID, "orb", to, "err", err)
		}
	}
	msg := cause.Error()
	n, err := s.st.Q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: op.ID, FromStage: op.Stage, Stage: SwapStageFailed, ErrorCode: &code, Error: &msg, Now: s.now()})
	if err != nil || n == 0 {
		if err != nil {
			slog.Warn("threads: 记录恢复失败失败", "op", op.ID, "err", err)
		}
		return
	}
	slog.Warn("threads: 工作区恢复失败，备份保留", "op", op.ID, "archive", deref(op.ArchiveID), "code", code, "err", cause)
	tids, err := s.st.Q.ListSwapOpThreads(ctx, op.ID)
	if err != nil {
		slog.Warn("threads: 读取恢复线程失败", "op", op.ID, "err", err)
	}
	for _, id := range tids {
		t, err := s.get(ctx, id)
		if err != nil {
			continue
		}
		t.mu.Lock()
		gone := t.orbID != ""
		t.restoring = false
		t.mu.Unlock()
		if !gone {
			s.markFailed(ctx, t, fmt.Errorf("%s: %s: %s", RestoreFailedPrefix, code, msg))
		}
	}
	s.publishOrbs(ctx, to)
}

// dropArchive 删除归档（文件与行；行已在改绑事务里软删时只删文件）；失败只记录（孤儿文件由 wsarchive.Recover 清理）。
// 与 releaseArchive（线程删除后、没人引用时才释放）不同，这里无条件删除。
func (s *Service) dropArchive(ctx context.Context, id string) {
	if id == "" || s.wsa == nil {
		return
	}
	if err := s.wsa.Release(context.WithoutCancel(ctx), id); err != nil {
		slog.Warn("threads: 释放工作区归档失败", "archive", id, "err", err)
	}
}

// swapNotice 给搬迁的每个线程推一条 notice（实时帧，不入库）。
func (s *Service) swapNotice(ctx context.Context, opID string, msgs ...string) {
	if len(msgs) == 0 {
		return
	}
	tids, err := s.st.Q.ListSwapOpThreads(ctx, opID)
	if err != nil {
		return
	}
	for _, m := range msgs {
		frame, _ := json.Marshal(map[string]string{"type": "notice", "level": "warning", "message": m, "source": "oryn"})
		for _, id := range tids {
			s.out().Frame(id, frame)
		}
	}
}

// ---- 视图 ----

// workspaceView 是 Thread.workspace：线程没有 orb 且挂在 ready 的归档上时给出（saved / restoring / restore_failed），
// 否则 nil。状态取该归档最近一次恢复：未结束 → restoring，failed → restore_failed（带原因）。
func (s *Service) workspaceView(ctx context.Context, t db.Thread) *apigen.ThreadWorkspace {
	if t.OrbID != nil || t.WorkspaceArchiveID == nil {
		return nil
	}
	a, err := s.st.Q.GetWorkspaceArchive(ctx, *t.WorkspaceArchiveID)
	if err != nil || a.State != archiveStateReady {
		return nil
	}
	w := &apigen.ThreadWorkspace{State: apigen.ThreadWorkspaceSaved, ArchiveID: a.ID, SavedAt: deref(a.ReadyAt), SizeBytes: a.SizeBytes, ExpiresAt: a.ExpiresAt}
	op, err := s.st.Q.GetLatestSwapOpByArchive(ctx, a.ID)
	if err != nil || op.Kind != SwapKindRestore {
		return w
	}
	switch {
	case op.FinishedAt == nil:
		w.State = apigen.ThreadWorkspaceRestoring
	case op.Stage == SwapStageFailed:
		w.State, w.ErrorCode, w.Error = apigen.ThreadWorkspaceRestoreFailed, op.ErrorCode, op.Error
	}
	return w
}
