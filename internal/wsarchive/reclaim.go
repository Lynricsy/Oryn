package wsarchive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/sandboxes"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 闲置回收（M39 S5，docs/plan-m39.md 第 2、5、6 节）：停机够久的 orb 先唤醒只做保存（归档行一写下，orbs 就把它搁置在
// connecting，见 internal/orbs/hold.go：不跑 setup / resume，不起服务与 agent），经 link 导出
// 工作区、在零凭据断网的验收沙箱里恢复并逐项比对，全部一致才在一个事务里让线程指向归档并删除 orb。任一步失败都保留
// orb、让它回到停机；维护期内有人使用 orb 则取消回收。每轮对账至多处理一台，全局串行。

// 回收专有的错误码（归档行的 error_code，或写行之前就跳过时 Usage 里的失败）。
const (
	// CodeNoSandbox：没有可用的沙箱 provider 做删盘前验收（预检时跳过、不唤醒），或验收沙箱建不出来。
	CodeNoSandbox = "no_sandbox"
	// CodeVerifyFailed：验收沙箱里恢复出的工作区与源端不一致（error = inspect_mismatch:<字段>[:<首个差异路径>]），
	// 或导入 / 比对 / 删盘提交出错。
	CodeVerifyFailed = "verify_failed"
	// CodeImageOutdated：供应端建新 orb 用的镜像太旧，保存的内容恢复不回去。
	CodeImageOutdated = "image_outdated"
	// CodeUserActivity：维护期内有人使用了这台 orb（命令、自动化投递、唤醒、新消息或 agent 活动），回收取消。
	CodeUserActivity = "user_activity"
)

const (
	defaultTick        = 60 * time.Second
	defaultWakeTimeout = 10 * time.Minute
	defaultRetryAfter  = 24 * time.Hour
	wakePoll           = 200 * time.Millisecond
	// skipLimit 是内存里保留的「写行之前就跳过」的记录数（与 Usage 的上限一致）。
	skipLimit = failureLimit
)

// ReclaimOrbs 是回收需要的 orb 生命周期（*orbs.Service 满足）。
type ReclaimOrbs interface {
	Wake(ctx context.Context, orbID string) error
	// StopForArchive 让 orb 停机（包括搁置中的）；Resume 让解除搁置的 orb 接着跑 resume、进入 ready（internal/orbs/hold.go）。
	StopForArchive(ctx context.Context, orbID string) error
	Resume(orbID string)
	// DeleteIf 在 check 于 orb 进入 deleting 的同一事务里返回 true 时删除 orb（删盘提交）。
	DeleteIf(ctx context.Context, orbID string, check func(q *db.Queries) (bool, error)) (bool, error)
	// ReadyForArchive 让搁置中的 orb 能完整保存（internal/orbs/keeper.go）；还没连上时返回 orbs.ErrOrbNotReady。
	ReadyForArchive(ctx context.Context, orbID string) error
	// Writing 报告 orb 是否有在途的主人写入；CloseWrites 在没有在途写入时关上写入口（之后的写入等到 OpenWrites）。
	Writing(orbID string) bool
	CloseWrites(orbID string) bool
	OpenWrites(orbID string, moved bool)
}

// Probes 是删盘前验收用的沙箱（*sandboxes.Service 满足）。
type Probes interface {
	ProbeAvailable(ctx context.Context) (bool, error)
	CreateProbe(ctx context.Context, p sandboxes.ProbeParams) (db.Sandbox, error)
	DestroyProbe(ctx context.Context, id string) error
	// DestroyProbes 销毁全部还在的验收沙箱：控制面启动时调用，上次进程留下的没有人再用。
	DestroyProbes(ctx context.Context) error
}

// reclaimJob 是一次进行中的回收：archive 是它的归档（也是 orb 的维护标记）；aborted 置位后回收方不再碰这台 orb。
type reclaimJob struct {
	archive string
	cancel  context.CancelFunc
	aborted atomic.Bool
}

// EnableReclaim 接上回收需要的 orb 生命周期与验收沙箱；不调用时 Run 只做保留期到期的清理。须在 Run 之前调用。
func (s *Service) EnableReclaim(o ReclaimOrbs, p Probes) { s.ro, s.probes = o, p }

// SetWorkspace 换掉回收参数（服务器订阅 opsconf 后调用；下一轮对账生效，保留期变化时重算已有归档的到期时刻）。
// 从未设置时等同全部为 0：不回收、不提示、归档跟随线程。
func (s *Service) SetWorkspace(w config.Workspace) { s.ws.Store(&w) }

func (s *Service) workspace() config.Workspace {
	if p := s.ws.Load(); p != nil {
		return *p
	}
	return config.Workspace{}
}

// Run 跑回收对账直到 ctx 结束：先收尾上次进程留下的回收（verifying 的回收归档置 failed、orb 回到停机），之后每个
// Tick：按保留期重算到期时刻、释放到期的归档、回收至多一台 orb。启动时的 Recover 须已在任何导出之前调用过。
func (s *Service) Run(ctx context.Context) {
	s.interrupted(ctx)
	t := time.NewTicker(s.cfg.Tick)
	defer t.Stop()
	for {
		s.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// tick 是一轮对账。
func (s *Service) tick(ctx context.Context) {
	s.applyRetention(ctx)
	s.expire(ctx)
	s.reclaimNext(ctx)
}

// interrupted 收尾上次进程留下的回收：verifying 的回收归档没有人再推进（exporting 的已由 Recover 处理），置
// failed(export_interrupted) 并让 orb 回到停机（它是被维护唤醒的，线程服务也不会在它上面拉起 agent）。
func (s *Service) interrupted(ctx context.Context) {
	if s.probes != nil {
		if err := s.probes.DestroyProbes(ctx); err != nil {
			slog.Warn("销毁上次留下的验收沙箱失败，由硬寿命兜底", "err", err)
		}
	}
	rows, err := s.st.Q.ListArchivesByState(ctx, StateVerifying)
	if err != nil {
		slog.Warn("读取验收中的工作区归档失败", "err", err)
		return
	}
	for _, a := range rows {
		if a.Purpose != PurposeReclaim {
			continue
		}
		if ok, err := s.Fail(ctx, a.ID, CodeExportInterrupted, errors.New("control plane restarted during the reclaim")); err != nil || !ok {
			continue
		}
		slog.Warn("回收被重启中断，保留 orb", "archive", a.ID, "orb", a.OrbID)
		s.stopOrb(ctx, a.OrbID)
	}
}

// applyRetention 在保留期变化（含首次）后重算 ready 回收归档的到期时刻：ready_at + 保留期，0 = 跟随线程。
func (s *Service) applyRetention(ctx context.Context) {
	r := s.workspace().ArchiveRetention.D().Milliseconds()
	if s.retention.Load() == r {
		return
	}
	n, err := s.st.Q.SetReclaimArchiveExpiry(ctx, r)
	if err != nil {
		slog.Warn("按保留期重算工作区归档的到期时刻失败", "err", err)
		return
	}
	s.retention.Store(r)
	if n > 0 {
		slog.Info("工作区归档的到期时刻已按保留期重算", "retentionMs", r, "archives", n)
	}
}

// expire 释放过了保留期的 ready 归档：文件删除、线程的引用清空（之后线程只读、不能恢复）。
func (s *Service) expire(ctx context.Context) {
	rows, err := s.st.Q.ListExpiredArchives(ctx, s.nowMs())
	if err != nil {
		slog.Warn("读取到期的工作区归档失败", "err", err)
		return
	}
	for _, a := range rows {
		if err := s.Release(ctx, a.ID); err != nil {
			slog.Warn("释放到期的工作区归档失败", "archive", a.ID, "err", err)
			continue
		}
		slog.Info("工作区归档已过保留期，已释放", "archive", a.ID, "orb", a.OrbID)
	}
}

// ReleaseIfUnused 在没有线程再引用 ready 回收归档时释放它（线程删除后由线程服务调用：归档跟随线程）。进行中的、
// 热换中转的归档不在这里处理。失败只记录。
func (s *Service) ReleaseIfUnused(ctx context.Context, archiveID string) {
	a, err := s.Get(ctx, archiveID)
	if err != nil || a.State != StateReady || a.Purpose != PurposeReclaim {
		return
	}
	n, err := s.st.Q.CountThreadsByArchive(ctx, archiveID)
	if err != nil || n > 0 {
		return
	}
	if err := s.Release(ctx, archiveID); err != nil {
		slog.Warn("释放没有线程引用的工作区归档失败", "archive", archiveID, "err", err)
		return
	}
	slog.Info("工作区归档已没有线程引用，已释放", "archive", archiveID)
}

// ---- 口径（第 2 节） ----

// candidates 返回此刻到期、可回收的 orb（最久没活动的在前）；reclaim_after = 0 时没有。
func (s *Service) candidates(ctx context.Context) ([]db.ListReclaimCandidatesRow, error) {
	after := s.workspace().ReclaimAfter.D()
	if after <= 0 {
		return nil, nil
	}
	now := s.cfg.Now()
	return s.st.Q.ListReclaimCandidates(ctx, db.ListReclaimCandidatesParams{
		Before: now.Add(-after).UnixMilli(), RetryBefore: now.Add(-s.cfg.RetryAfter).UnixMilli(),
	})
}

// Reclaimable 返回已到回收时刻、等待回收的 orb 数（getWorkspaceArchiveUsage 的 reclaimable）。
func (s *Service) Reclaimable(ctx context.Context) (int, error) {
	rows, err := s.candidates(ctx)
	return len(rows), err
}

// ReclaimAt 返回 orb 的预计回收时刻（最后活动 + reclaim_after）；不会被回收（reclaim_after = 0、在排除集里、已删除）时
// ok 为假。不要求 orb 已停机：提示条在停机之前就显示。
func (s *Service) ReclaimAt(ctx context.Context, orbID string) (int64, bool) {
	after := s.workspace().ReclaimAfter.D()
	if after <= 0 {
		return 0, false
	}
	last, err := s.st.Reader().OrbReclaimAt(ctx, orbID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("读取 orb 的回收时刻失败", "orb", orbID, "err", err)
		}
		return 0, false
	}
	return last + after.Milliseconds(), true
}

// blocked 返回 orb 最近一次没能回收的原因（归档失败，或写归档之前的跳过）；主人自己在用、控制面重启不算。since 是 orb 最后
// 活动的时刻：之后又用过的，原因可能已经不在了，等下一次回收再说。
func (s *Service) blocked(ctx context.Context, orbID string, since int64) *Failure {
	var last *Failure
	if a, err := s.st.Reader().GetReclaimBlock(ctx, orbID); err == nil {
		last = new(failureOf(a))
	}
	for _, f := range s.recentSkips() {
		if f.OrbID == orbID && (last == nil || f.At > last.At) {
			last = &f
		}
	}
	if last == nil || last.At < since {
		return nil
	}
	return last
}

// ApplyReclaim 填 Orb.reclaimAt、reclaimNoticeAt（reclaim_notice = 0 时不填）、reclaimBlocked 与 restoredWorkspaceOnly。
func (s *Service) ApplyReclaim(ctx context.Context, v *apigen.Orb) {
	sources, err := s.st.Reader().ListOrbRestoreSources(ctx, v.ID)
	if err != nil {
		slog.Warn("读取 orb 的恢复来源失败", "orb", v.ID, "err", err)
	}
	for _, source := range sources {
		if old, ok := WorkspaceOnly(source.ID, source.WorkspaceOnly); ok && old {
			v.RestoredWorkspaceOnly = new(true)
		}
	}
	at, ok := s.ReclaimAt(ctx, v.ID)
	if !ok {
		return
	}
	v.ReclaimAt = &at
	if f := s.blocked(ctx, v.ID, at-s.workspace().ReclaimAfter.D().Milliseconds()); f != nil {
		v.ReclaimBlocked = &apigen.OrbReclaimBlocked{ErrorCode: f.Code, At: f.At}
		if f.Error != "" {
			v.ReclaimBlocked.Error = &f.Error
		}
		if r := f.Report; r != nil {
			v.ReclaimBlocked.Issues, v.ReclaimBlocked.IssueCount, v.ReclaimBlocked.Bytes = r.Issues, &r.IssueCount, &r.Bytes
		}
	}
	if n := s.workspace().ReclaimNotice.D(); n > 0 {
		notice := at - n.Milliseconds()
		v.ReclaimNoticeAt = &notice
	}
}

// AbortReclaim 在维护期内有人使用 orb 时取消这台 orb 正在进行的回收：归档置 failed(user_activity)、删文件，回收方不再碰
// 这台 orb（不让它回到停机），orb 接着跑 resume、起服务、进入 ready。返回是否取消了一次；返回时维护标记已撤掉。只认本进程
// 在跑的回收：热换（transfer）的导出不受影响，没有回收在跑时只是一次内存查找（命令入口每次都调用）。
func (s *Service) AbortReclaim(ctx context.Context, orbID string) bool {
	s.rmu.Lock()
	j := s.jobs[orbID]
	s.rmu.Unlock()
	if j == nil || !j.aborted.CompareAndSwap(false, true) {
		return false
	}
	ok, err := s.Fail(context.WithoutCancel(ctx), j.archive, CodeUserActivity, errors.New("the orb was used during its maintenance wake"))
	j.cancel()
	if err != nil {
		slog.Warn("取消回收时记录失败出错", "archive", j.archive, "orb", orbID, "err", err)
	}
	if ok {
		slog.Info("维护期间有人使用 orb，回收已取消", "archive", j.archive, "orb", orbID)
		s.ro.Resume(orbID)
	}
	return ok
}

// ---- 回收流程（第 5 节） ----

// reclaimNext 回收至多一台到期的 orb，返回处理的 orb（预检跳过也算处理；没有到期的为空）。
func (s *Service) reclaimNext(ctx context.Context) string {
	if s.ro == nil || s.probes == nil {
		return ""
	}
	rows, err := s.candidates(ctx)
	if err != nil {
		slog.Warn("读取回收候选失败", "err", err)
		return ""
	}
	if len(rows) == 0 {
		return ""
	}
	// orb 所在的机器已低于留空下限：唤醒、保存、验收都会往那块盘写，先不动它；别的机器上的照常
	orbID, full := "", ""
	for _, r := range rows {
		h, err := s.o.WorkspaceHostDisk(ctx, r.ID)
		if err != nil {
			slog.Warn("回收预检读取 provider 可用空间失败", "orb", r.ID, "err", err)
			return ""
		}
		if h.Free < 0 || h.Free >= s.minFree() {
			orbID = r.ID
			break
		}
		if full == "" {
			full = r.ID
			s.skip(full, CodeHostDiskFull, fmt.Sprintf("%v: %d bytes free, %d kept free", orbs.ErrHostDiskFull, h.Free, s.minFree()))
		}
	}
	if orbID == "" {
		return full
	}
	// 预检：总量上限、数据盘与验收沙箱是全局条件，不满足就不唤醒、不写归档（换别的 orb 也一样）
	if ok, err := s.UnderQuota(ctx); err != nil {
		slog.Warn("回收预检读取用量失败", "err", err)
		return ""
	} else if !ok {
		s.skip(orbID, CodeQuotaExceeded, fmt.Sprintf("the workspace archive store is at its %d-byte cap", s.limit()))
		return orbID
	}
	if left, err := s.diskLeft(); err != nil {
		slog.Warn("回收预检读取数据盘可用空间失败", "err", err)
		return ""
	} else if left <= 0 {
		s.skip(orbID, CodeDiskFull, ErrDiskFull.Error())
		return orbID
	}
	if ok, err := s.probes.ProbeAvailable(ctx); err != nil {
		slog.Warn("回收预检读取沙箱 provider 失败", "err", err)
		return ""
	} else if !ok {
		s.skip(orbID, CodeNoSandbox, "no online provider offers sandboxes for the restore check")
		return orbID
	}
	s.reclaim(ctx, orbID)
	return orbID
}

// reclaim 回收一台 orb：写维护标记 → 维护唤醒 → 导出 → 验收 → 删盘提交。失败时保留 orb 并让它回到停机，这台 orb 在
// RetryAfter 之内不再尝试；被用户活动取消时什么也不再做。
func (s *Service) reclaim(ctx context.Context, orbID string) {
	rows, err := s.st.Q.ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		slog.Warn("回收读取 orb 线程失败", "orb", orbID, "err", err)
		return
	}
	threads := make([]string, 0, len(rows))
	for _, r := range rows {
		threads = append(threads, r.ID)
	}
	slices.Sort(threads)

	// 写维护标记与登记任务在同一把锁下：AbortReclaim 要么看不到任务（标记还没写），要么看得到它
	jctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.rmu.Lock()
	a, err := s.Begin(ctx, orbID, PurposeReclaim)
	if err != nil {
		s.rmu.Unlock()
		slog.Info("回收跳过：写归档行失败", "orb", orbID, "err", err)
		return
	}
	j := &reclaimJob{archive: a.ID, cancel: cancel}
	s.jobs[orbID] = j
	s.rmu.Unlock()
	defer func() {
		s.rmu.Lock()
		if s.jobs[orbID] == j {
			delete(s.jobs, orbID)
		}
		s.rmu.Unlock()
	}()
	bg := context.WithoutCancel(ctx)
	fail := func(code string, err error) {
		if j.aborted.Load() {
			return // 用户接手了这台 orb：AbortReclaim 已结束归档，不让它停机
		}
		code = failureCode(err, code)
		if _, ferr := s.Fail(bg, a.ID, code, err); ferr != nil {
			slog.Warn("记录回收失败时出错", "archive", a.ID, "err", ferr)
		}
		slog.Warn("回收失败，保留 orb", "orb", orbID, "archive", a.ID, "code", code, "err", err)
		s.stopOrb(bg, orbID)
	}

	// 列候选与写维护标记之间有人唤醒了它，或有写入在登记任务之前就进来了（正等着唤醒；之后的由 AbortReclaim 取消）：
	// 不是失败，撤掉标记
	if o, err := s.st.Q.GetOrb(ctx, orbID); err != nil || o.State != orbs.StateStopped || s.ro.Writing(orbID) {
		if rerr := s.Release(bg, a.ID); rerr != nil {
			slog.Warn("撤销回收的维护标记失败", "archive", a.ID, "err", rerr)
		}
		s.ro.Resume(orbID) // 别人的唤醒可能已被维护标记搁置
		return
	}
	// 维护唤醒：归档行在，orb 连上之后就停住，不跑 resume、不起服务与 agent
	if err := s.ro.Wake(jctx, orbID); err != nil {
		fail(CodeExportFailed, fmt.Errorf("maintenance wake: %w", err))
		return
	}
	if err := s.waitUsable(jctx, orbID); err != nil {
		fail(CodeExportFailed, fmt.Errorf("maintenance wake: %w", err))
		return
	}
	if _, err := s.Write(jctx, a.ID, threads); err != nil {
		if j.aborted.Load() {
			return
		}
		// Write 已把归档置 failed（导出失败、超出总量上限）或归档已被别处结束
		slog.Warn("回收导出失败，保留 orb", "orb", orbID, "archive", a.ID, "err", err)
		s.stopOrb(bg, orbID)
		return
	}
	if code, err := s.verify(jctx, a.ID, orbID); err != nil {
		fail(code, err)
		return
	}
	// 开始保存之后有任何变化就不删。查完到删盘之间也不会再有：orb 里 orbd 以外的进程从开始保存起一直暂停着
	if err := s.o.WorkspaceUnchanged(jctx, orbID); err != nil {
		fail(CodeVerifyFailed, err)
		return
	}
	// 写入从判定可用到应答都登记为在途，登记后随即置位 aborted：关上写入口时没有在途写入、aborted 也没有置位，
	// 就没有写入落在导出之后；关上期间到来的写入等到删盘提交之后，看到的是删除中的 orb
	deleted := false
	if s.ro.CloseWrites(orbID) {
		if !j.aborted.Load() {
			deleted, err = s.ro.DeleteIf(bg, orbID, s.commitCheck(bg, a.ID, orbID, a.StartedAt))
		}
		s.ro.OpenWrites(orbID, false)
	}
	if err != nil {
		fail(CodeVerifyFailed, fmt.Errorf("delete the orb: %w", err))
		return
	}
	if !deleted {
		// 期间有人用过（新消息、agent 活动、写入、线程增删）或回收已被取消：不删盘，orb 照常
		if !j.aborted.Load() {
			if _, ferr := s.Fail(bg, a.ID, CodeUserActivity, errors.New("the orb was used while its workspace was being saved")); ferr != nil {
				slog.Warn("记录回收失败时出错", "archive", a.ID, "err", ferr)
			}
			slog.Info("回收期间 orb 有活动，不删盘", "orb", orbID, "archive", a.ID)
			s.ro.Resume(orbID)
		}
		return
	}
	slog.Info("闲置 orb 已回收：工作区已保存并通过验收，orb 删除中", "orb", orbID, "archive", a.ID, "threads", len(threads))
}

// waitUsable 等维护唤醒的 orb 连上（停在 connecting）并准备好完整保存（至多 WakeTimeout，见 orbs.ReadyForArchive）；进入 failed
// 或被删除即失败。
func (s *Service) waitUsable(ctx context.Context, orbID string) error {
	deadline := time.NewTimer(s.cfg.WakeTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(wakePoll)
	defer tick.Stop()
	for {
		o, err := s.st.Q.GetOrb(ctx, orbID)
		if err != nil {
			return err
		}
		switch o.State {
		case orbs.StateConnecting:
			if err := s.ro.ReadyForArchive(ctx, orbID); !errors.Is(err, orbs.ErrOrbNotReady) {
				return err
			}
		case orbs.StateFailed, orbs.StateDeleting, orbs.StateDeleted:
			return fmt.Errorf("orb %s is %s", orbID, o.State)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("orb %s did not become usable within %s", orbID, s.cfg.WakeTimeout)
		case <-tick.C:
		}
	}
}

// verify 是删盘前验收（第 6 节）：建零凭据断网的验收沙箱 → 把归档完整恢复进去（orbd 写完后读回来与归档逐项核对）→ 销毁沙箱。
// 失败时返回错误码与原因。
func (s *Service) verify(ctx context.Context, archiveID, orbID string) (string, error) {
	sb, err := s.probes.CreateProbe(ctx, sandboxes.ProbeParams{OwnerOrbID: orbID})
	if err != nil {
		if a, gerr := s.Get(ctx, archiveID); gerr == nil {
			if full := s.diskRoom(a.SizeBytes, 0); errors.Is(full, ErrDiskFull) {
				err = full // 与数据盘共用一块盘时，建不出沙箱是因为盘满
			}
		}
		return CodeNoSandbox, fmt.Errorf("create the restore-check sandbox: %w", err)
	}
	defer func() {
		// 失败只记录：验收沙箱有 2h 硬寿命兜底
		if err := s.probes.DestroyProbe(context.WithoutCancel(ctx), sb.ID); err != nil {
			slog.Warn("销毁验收沙箱失败", "sandbox", sb.ID, "err", err)
		}
	}()
	if _, err := s.importTo(ctx, archiveID, sb.OrbID, true); err != nil {
		if errors.Is(err, orbs.ErrOrbdOutdated) {
			return CodeImageOutdated, errors.New("the provider's image is too old to restore this workspace")
		}
		return CodeVerifyFailed, fmt.Errorf("import into the restore-check sandbox: %w", err)
	}
	return "", nil
}

// commitCheck 是删盘提交的事务内复核（orb 进入 deleting 的同一事务）：归档仍是 verifying；orb 的线程集合与归档的相同；
// 维护唤醒开始之后没有新消息、没有 agent 活动。全部满足时归档转 ready（写到期时刻）、orb 的全部线程挂上归档。
// 不满足时返回 false 且不写任何东西。
func (s *Service) commitCheck(ctx context.Context, archiveID, orbID string, startedAt int64) func(q *db.Queries) (bool, error) {
	return func(q *db.Queries) (bool, error) {
		a, err := q.GetWorkspaceArchive(ctx, archiveID)
		if err != nil {
			return false, err
		}
		if a.State != StateVerifying {
			return false, nil
		}
		man, err := Manifest(a)
		if err != nil {
			return false, err
		}
		if err := fsarchive.Complete(a.Manifest); err != nil {
			return false, err
		}
		want := make([]string, 0, len(man.Threads))
		for _, id := range man.Threads {
			want = append(want, string(id))
		}
		slices.Sort(want)
		rows, err := q.ListThreadsByOrb(ctx, &orbID)
		if err != nil {
			return false, err
		}
		got := make([]string, 0, len(rows))
		for _, r := range rows {
			if r.LastMessageAt != nil && *r.LastMessageAt > startedAt {
				return false, nil
			}
			got = append(got, r.ID)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			return false, nil
		}
		o, err := q.GetOrb(ctx, orbID)
		if err != nil {
			return false, err
		}
		if o.LastAgentActivityAt != nil && *o.LastAgentActivityAt > startedAt {
			return false, nil
		}
		now := s.nowMs()
		var expires *int64
		if r := s.workspace().ArchiveRetention.D(); r > 0 {
			e := now + r.Milliseconds()
			expires = &e
		}
		n, err := q.MarkWorkspaceArchiveReady(ctx, db.MarkWorkspaceArchiveReadyParams{Now: now, ExpiresAt: expires, ID: archiveID})
		if err != nil || n == 0 {
			return false, err
		}
		_, err = q.AttachArchiveToOrbThreads(ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: archiveID, OrbID: orbID})
		return err == nil, err
	}
}

// stopOrb 让回收失败的 orb 回到停机。失败只记录（空闲链路兜底：维护标记已撤，它会照常冻结、停机）。
func (s *Service) stopOrb(ctx context.Context, orbID string) {
	if err := s.ro.StopForArchive(ctx, orbID); err != nil {
		slog.Warn("回收失败后让 orb 停机失败", "orb", orbID, "err", err)
	}
}

// skip 记一次写归档之前的跳过（quota_exceeded、no_sandbox）：同一 orb 同一原因只留最新一条，新的在前。
func (s *Service) skip(orbID, code, msg string) {
	f := Failure{OrbID: orbID, Purpose: PurposeReclaim, Code: code, Error: msg, At: s.nowMs()}
	s.rmu.Lock()
	s.skips = slices.DeleteFunc(s.skips, func(x Failure) bool { return x.OrbID == orbID && x.Code == code })
	s.skips = append([]Failure{f}, s.skips...)
	if len(s.skips) > skipLimit {
		s.skips = s.skips[:skipLimit]
	}
	s.rmu.Unlock()
	slog.Info("回收跳过", "orb", orbID, "code", code, "reason", msg)
}

// recentSkips 返回内存里的跳过记录（新的在前；没有时为空切片）。
func (s *Service) recentSkips() []Failure {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return append([]Failure{}, s.skips...)
}
