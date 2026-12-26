package threads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// agent 申请给所在的 orb 换配置（orb_resizes）：
//
//	pending ─主人批准→ applying → applied ─整台 orb 静止→ restored
//	        └拒绝→ declined      └→ failed
//
// 批准只经主人的接口：orb 里的一切都由 agent 控制，在那里弹确认框等于让它自己批准自己。
// 不能就地调整的转为一次热换（swapped），不自动换回。
//
// 只调整线程现在所在的 orb：批准与恢复都先确认线程还在这台上。与更换环境互斥：热换受理之后不再开始新的调整
// （swapActiveTx），受理之前已经批准或正在恢复的，热换等它有了结果再拍快照（resizeInFlight、swapQuiesce）。

const (
	// CodeResizePending：这台 orb 已有一条待批准或正在生效的申请。
	CodeResizePending = "resize_pending"
	// CodeResizeNotPending：申请已被处理过（409）。
	CodeResizeNotPending = "resize_not_pending"
	// CodeResizeNotApplied：没有已生效的调整可恢复（409）。
	CodeResizeNotApplied = "resize_not_applied"
	// CodeResizeBusy：现在的占用放不进原来的配置（409）。
	CodeResizeBusy = "resize_busy"

	// CodeResizeOrbReplaced：线程已经换到别的 orb，这条申请针对的是换下的那台（409）。
	CodeResizeOrbReplaced = "resize_orb_replaced"

	// ResizeReasonMax 是申请理由的字数上限。
	ResizeReasonMax = 500

	resizeSweepInterval = time.Minute
	// resizeTimeout 覆盖 provider 任务的 3 次尝试。
	resizeTimeout = 16 * time.Minute
)

func resizeState(s apigen.OrbResizeState) string { return string(s) }

// SetResizeNotify 设置新申请的通知（主人可能不在页面上）；在服务对外可用之前调用一次，nil = 不通知。
func (s *Service) SetResizeNotify(fn func(ctx context.Context, threadID, body string)) {
	s.resizeNotify = fn
}

// ResizeOptions 返回 orb 现在的类型、可选的全部类型与更大的一档；CanRequest 只看这台 orb 上有没有未处理的申请。
func (s *Service) ResizeOptions(ctx context.Context, orbID string, pressure []apigen.OrbPressureKind) (apigen.LinkCtlOrbResizeResult, error) {
	var out apigen.LinkCtlOrbResizeResult
	o, prov, err := s.resizeOrb(ctx, orbID)
	if err != nil {
		return out, err
	}
	open, err := s.st.Q.OrbResizeOpen(ctx, orbID)
	if err != nil {
		return out, err
	}
	out.Current, out.Types, out.CanRequest = o.Type, orbs.ProviderTypes(prov), new(!open)
	if larger, live := orbs.LargerType(prov, o.Type, pressure); larger != nil {
		out.Larger, out.LargerLive = larger, &live
	}
	return out, nil
}

func (s *Service) resizeOrb(ctx context.Context, orbID string) (db.Orb, db.Provider, error) {
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return o, db.Provider{}, ErrNotFound
	}
	if err != nil {
		return o, db.Provider{}, err
	}
	if !swapSourceOK(o) {
		return o, db.Provider{}, errf(CodeSwapUnsupported, "this orb cannot change its size")
	}
	prov, err := s.st.Q.GetProvider(ctx, o.ProviderID)
	return o, prov, err
}

// RequestResize 登记一条待主人批准的申请。调用方已确认 threadID 在这台 orb 上。
func (s *Service) RequestResize(ctx context.Context, orbID, threadID, typ, reason string) (apigen.OrbResize, error) {
	o, prov, err := s.resizeOrb(ctx, orbID)
	if err != nil {
		return apigen.OrbResize{}, err
	}
	reason = strings.TrimSpace(reason)
	switch {
	case reason == "" || utf8.RuneCountInString(reason) > ResizeReasonMax:
		return apigen.OrbResize{}, errf("invalid", fmt.Sprintf("reason must be 1 to %d characters", ResizeReasonMax))
	case typ == o.Type:
		return apigen.OrbResize{}, errf("invalid", "the orb already has type "+typ)
	case !slices.ContainsFunc(orbs.ProviderTypes(prov), func(t apigen.OrbType) bool { return t.Name == typ }):
		return apigen.OrbResize{}, errf("invalid", fmt.Sprintf("there is no orb type %q", typ))
	}
	id := ids.New("rsz")
	err = s.st.Q.CreateOrbResize(ctx, db.CreateOrbResizeParams{ID: id, OrbID: o.ID, ThreadID: threadID, FromType: o.Type, ToType: typ, Reason: reason, Now: s.now()})
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") { // orb_resizes_open
		return apigen.OrbResize{}, errf(CodeResizePending, "this orb already has a request waiting for the owner")
	}
	if err != nil {
		return apigen.OrbResize{}, err
	}
	slog.Info("threads: agent 申请换配置", "resize", id, "orb", o.ID, "thread", threadID, "from", o.Type, "to", typ)
	s.publishOrbs(ctx, o.ID)
	if fn := s.resizeNotify; fn != nil {
		s.go_(func(ctx context.Context) {
			fn(ctx, threadID, s.st.OwnerText(ctx,
				"申请把 orb 从 "+o.Type+" 换成 "+typ+"："+reason,
				"Requests changing the orb from "+o.Type+" to "+typ+": "+reason))
		})
	}
	return s.resizeByID(ctx, id)
}

func errOrbReplaced() error {
	return errf(CodeResizeOrbReplaced, "this thread has moved to another orb since the request was made; ask the agent to request again")
}

func isOrbReplaced(err error) bool {
	te, ok := errors.AsType[*Error](err)
	return ok && te.Code == CodeResizeOrbReplaced
}

// onOrbTx 确认申请的线程还在这台 orb 上，不在时返回 CodeResizeOrbReplaced。线程已删除时看 orb 上还有没有别的线程。
func onOrbTx(ctx context.Context, q *db.Queries, row db.OrbResize) error {
	t, err := q.GetThread(ctx, row.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		ids, err := q.ListThreadIDsByOrb(ctx, &row.OrbID)
		if err == nil && len(ids) == 0 {
			err = errOrbReplaced()
		}
		return err
	}
	if err == nil && deref(t.OrbID) != row.OrbID {
		err = errOrbReplaced()
	}
	return err
}

// cancelReplaced 收掉针对旧 orb 的申请，报告是不是这一次收掉的。
func (s *Service) cancelReplaced(ctx context.Context, row db.OrbResize) bool {
	switch apigen.OrbResizeState(row.State) {
	case apigen.OrbResizePending, apigen.OrbResizeApplying, apigen.OrbResizeApplied:
	default:
		return false
	}
	now := s.now()
	ok := s.setResize(ctx, db.SetOrbResizeStateParams{ID: row.ID, FromState: row.State, State: resizeState(apigen.OrbResizeCancelled), FinishedAt: &now})
	s.publishOrbs(ctx, row.OrbID)
	return ok
}

// DecideResize 执行主人对申请的决定。
func (s *Service) DecideResize(ctx context.Context, orbID, id string, approve bool) (apigen.OrbResize, error) {
	row, prov, err := s.resizeRow(ctx, orbID, id)
	if err != nil {
		return apigen.OrbResize{}, err
	}
	now := s.now()
	to, note := apigen.OrbResizeDeclined, "主人没有同意把这台 orb 换成 "+row.ToType+"。继续使用现在的配置：降低并行度、减少占用，不要重复申请。"
	params := db.SetOrbResizeStateParams{ID: id, FromState: row.State, DecidedAt: &now, FinishedAt: &now}
	live := orbs.CanResizeLive(prov, row.FromType, row.ToType)
	switch {
	case approve && live:
		to, note = apigen.OrbResizeApplying, ""
		params.FinishedAt = nil
	case approve:
		to, note = apigen.OrbResizeSwapped, "主人同意把这台 orb 换成 "+row.ToType+"。这需要换一台机器：当前回合结束后开始，后台进程会停，/tmp 会清空，工作区与家目录保留。"+
			"先把手头的步骤收尾并结束回合；之后用 nproc 与 free -g 确认配置再继续。"
	}
	params.State = resizeState(to)
	// 确认 orb、确认没有别的设备先处理、记下决定，在同一个事务里
	decide := func(q *db.Queries) error {
		if err := onOrbTx(ctx, q, row); err != nil {
			return err
		}
		if to == apigen.OrbResizeApplying { // 正在搬迁：扩的会是马上换下的这台。申请留在待批准
			if err := swapActiveTx(ctx, q, orbID); err != nil {
				return err
			}
		}
		n, err := q.SetOrbResizeState(ctx, params)
		if err == nil && n == 0 {
			err = errf(CodeResizeNotPending, "this request has already been decided")
		}
		return err
	}
	// 旧 orb 可能已经删除，热换会先报别的错误
	err = onOrbTx(ctx, s.st.Q, row)
	switch {
	case err != nil:
	case row.State != resizeState(apigen.OrbResizePending):
		err = errf(CodeResizeNotPending, "this request has already been decided")
	case to == apigen.OrbResizeSwapped:
		// 受理热换可能因搬迁、fork 等原因被拒，此时申请留在待批准，主人可以再试
		_, err = s.SwapOrb(ctx, SwapRequest{OrbID: orbID, Type: row.ToType, decide: decide})
	default:
		err = s.st.Tx(ctx, decide)
	}
	if isOrbReplaced(err) && s.cancelReplaced(ctx, row) && approve {
		s.tellResize(ctx, row.ThreadID, "环境已经更换，主人对换成 "+row.ToType+" 的批准没有生效，没有调整任何配置。仍然需要更大的配置时重新申请。")
	}
	if err != nil {
		return apigen.OrbResize{}, asThreadErr(err)
	}
	slog.Info("threads: 主人处理了换配置申请", "resize", id, "orb", orbID, "to", row.ToType, "state", params.State)
	s.publishOrbs(ctx, orbID)
	if to == apigen.OrbResizeApplying {
		s.go_(func(ctx context.Context) { s.applyResize(ctx, id) })
	} else {
		s.tellResize(ctx, row.ThreadID, note)
	}
	return s.resizeByID(ctx, id)
}

// applyResize 执行已批准的申请。只有 provider 明确报告失败才算失败；结果不明或没记进库时留在 applying、什么都不通知，
// 由 SweepResizes 重做（任务幂等），控制面重启后也一样。
func (s *Service) applyResize(ctx context.Context, id string) {
	if _, running := s.resizing.LoadOrStore(id, struct{}{}); running {
		return
	}
	defer s.resizing.Delete(id)
	row, err := s.st.Q.GetOrbResize(ctx, id)
	if err != nil {
		slog.Warn("threads: 读取换配置申请失败", "resize", id, "err", err)
		return
	}
	if row.State != resizeState(apigen.OrbResizeApplying) {
		return // 巡检读到的是旧状态，上一次执行刚刚完成
	}
	// 热换会等 applying 有结果，走到这里 orb 却已换走的，只有来源机器不见了（热换不等它）
	if err := onOrbTx(ctx, s.st.Q, row); err != nil {
		if isOrbReplaced(err) {
			s.cancelReplaced(ctx, row)
		} else {
			slog.Warn("threads: 确认申请所在的 orb 失败，稍后重做", "resize", id, "err", err)
		}
		return
	}
	jctx, cancel := context.WithTimeout(ctx, resizeTimeout)
	err = s.orbs.Resize(jctx, row.OrbID, row.ToType)
	cancel()
	now := s.now()
	if failed, ok := errors.AsType[*orbs.ResizeError](err); ok {
		msg := failed.Detail
		slog.Warn("threads: 换配置失败", "resize", id, "orb", row.OrbID, "err", err)
		if !s.setResize(ctx, db.SetOrbResizeStateParams{ID: id, FromState: row.State, State: resizeState(apigen.OrbResizeFailed), Error: &msg, FinishedAt: &now}) {
			return
		}
		s.publishOrbs(ctx, row.OrbID)
		s.tellResize(ctx, row.ThreadID, "主人同意了换成 "+row.ToType+"，但没有换成，配置没有变："+msg+"。继续使用现在的配置。")
		return
	}
	if err != nil {
		slog.Warn("threads: 换配置的结果不明，稍后重做", "resize", id, "orb", row.OrbID, "err", err)
		return
	}
	// 接替上一次还没恢复的调整：恢复时回到最初的类型
	base, swapping := row.FromType, false
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := swapActiveTx(ctx, q, row.OrbID); err != nil {
			if _, ok := errors.AsType[*Error](err); !ok {
				return err
			}
			swapping = true
		}
		prev, err := q.GetAppliedOrbResize(ctx, row.OrbID)
		switch {
		case err == nil:
			base = prev.FromType
			if _, err := q.SetOrbResizeState(ctx, db.SetOrbResizeStateParams{ID: prev.ID, FromState: prev.State,
				State: resizeState(apigen.OrbResizeSuperseded), FinishedAt: &now}); err != nil {
				return err
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		next := db.SetOrbResizeStateParams{ID: id, FromState: row.State, State: resizeState(apigen.OrbResizeApplied), AppliedAt: &now}
		if base == row.ToType { // agent 申请换回最初的类型：没有要恢复的了
			next.State, next.FinishedAt = resizeState(apigen.OrbResizeRestored), &now
		}
		if err := q.SetOrbResizeBase(ctx, db.SetOrbResizeBaseParams{FromType: base, ID: id}); err != nil {
			return err
		}
		n, err := q.SetOrbResizeState(ctx, next)
		if err == nil && n == 0 { // orb 刚被删除，申请已收掉
			err = errf(CodeResizeNotPending, "the request is no longer being applied")
		}
		return err
	})
	if err != nil {
		slog.Warn("threads: 记录换配置结果失败，稍后重做", "resize", id, "orb", row.OrbID, "err", err)
		return
	}
	s.publishOrbs(ctx, row.OrbID)
	if swapping { // 消息要等换完或取消才送达，两种结局都要说得对
		s.tellResize(ctx, row.ThreadID, "主人同意了换成 "+row.ToType+"，已在换环境之前的 orb 上生效。主人同时在更换环境：换成之后这次调整不随线程过来，没有换成则仍然有效。用 nproc 与 free -g 确认现在的配置再继续。")
		return
	}
	note := "主人同意了，这台 orb 已换成 " + row.ToType + "，进程没有重启。继续手头的工作"
	if base != row.ToType {
		note += "；这台 orb 冻结或停机后会自动恢复成 " + base + "，内存或 /tmp 的占用放不下时不恢复；恢复之后内存再涨过原来的上限，程序会被系统结束。用完及时清理 /tmp 与后台进程，之后还需要更大的配置就再申请"
	}
	note += "。如果读到这条时已经换过环境，以 nproc 与 free -g 的结果为准"
	s.tellResize(ctx, row.ThreadID, note+"。")
}

// RestoreResize 立即恢复原来的配置（主人主动要求）。
func (s *Service) RestoreResize(ctx context.Context, orbID, id string) (apigen.OrbResize, error) {
	row, _, err := s.resizeRow(ctx, orbID, id)
	if err != nil {
		return apigen.OrbResize{}, err
	}
	if err := onOrbTx(ctx, s.st.Q, row); err != nil {
		if isOrbReplaced(err) {
			s.cancelReplaced(ctx, row)
		}
		return apigen.OrbResize{}, err
	}
	if row.State != resizeState(apigen.OrbResizeApplied) {
		return apigen.OrbResize{}, errf(CodeResizeNotApplied, "there is no size change to undo")
	}
	if err := s.restoreResize(ctx, row); err != nil {
		if failed, ok := errors.AsType[*orbs.ResizeError](err); ok && failed.Busy {
			return apigen.OrbResize{}, errf(CodeResizeBusy, failed.Detail)
		}
		return apigen.OrbResize{}, err
	}
	return s.resizeByID(ctx, id)
}

func (s *Service) restoreResize(ctx context.Context, row db.OrbResize) error {
	ctx, cancel := context.WithTimeout(ctx, resizeTimeout)
	defer cancel()
	// 先登记再看有没有热换；热换先落库再看有没有登记（resizeInFlight）。两边至少有一边看得到对方
	if _, running := s.restoring.LoadOrStore(row.OrbID, struct{}{}); running {
		return errf(CodeResizeBusy, "the orb is already being restored")
	}
	defer s.restoring.Delete(row.OrbID)
	if err := swapActiveTx(ctx, s.st.Q, row.OrbID); err != nil {
		return err
	}
	if err := onOrbTx(ctx, s.st.Q, row); err != nil {
		return err
	}
	if err := s.orbs.Resize(ctx, row.OrbID, row.FromType); err != nil {
		if failed, ok := errors.AsType[*orbs.ResizeError](err); ok && (row.Error == nil || *row.Error != failed.Detail) {
			if err := s.st.Q.SetOrbResizeError(ctx, db.SetOrbResizeErrorParams{Error: &failed.Detail, ID: row.ID}); err != nil {
				slog.Warn("threads: 记录恢复配置失败的原因出错", "resize", row.ID, "err", err)
			}
			s.publishOrbs(ctx, row.OrbID)
		}
		return err
	}
	now := s.now()
	s.setResize(ctx, db.SetOrbResizeStateParams{ID: row.ID, FromState: row.State, State: resizeState(apigen.OrbResizeRestored), FinishedAt: &now})
	slog.Info("threads: 已恢复 orb 原来的配置", "resize", row.ID, "orb", row.OrbID, "type", row.FromType)
	s.publishOrbs(ctx, row.OrbID)
	return nil
}

// SweepResizes 恢复可以恢复的配置，重做已批准、还没有结果的申请（写库失败、等待超时或控制面重启），并收掉 orb 已经不在的申请。
//
// 只在 orb 冻结或停机之后恢复：这两个状态由空闲评估经静止闸门确认，整台 orb 的线程与后台工作都停了，不看单个线程。
// 规格已经是原来的、申请却没收尾的（恢复途中控制面重启）直接收尾，不等冻结。
// 冻结发生在扩容之前的不算（主人可以批准一台冻结的 orb 的申请，它随后会被唤醒来用）。占用放不下时 provider 拒绝，下一轮再试。
func (s *Service) SweepResizes(ctx context.Context) {
	for _, st := range []apigen.OrbResizeState{apigen.OrbResizePending, apigen.OrbResizeApplying, apigen.OrbResizeApplied} {
		rows, err := s.st.Reader().ListOrbResizesByState(ctx, resizeState(st))
		if err != nil {
			slog.Warn("threads: 读取换配置申请失败", "err", err)
			return
		}
		for _, row := range rows {
			o, err := s.st.Reader().GetOrb(ctx, row.OrbID)
			if err != nil {
				slog.Warn("threads: 读取 orb 失败", "orb", row.OrbID, "err", err)
				continue
			}
			restored := st == apigen.OrbResizeApplied && o.Type == row.FromType
			switch {
			case !restored && (o.State == orbs.StateDeleted || o.State == orbs.StateDeleting || s.swappedAway(ctx, o.ID)):
				now := s.now()
				s.setResize(ctx, db.SetOrbResizeStateParams{ID: row.ID, FromState: row.State, State: resizeState(apigen.OrbResizeCancelled), FinishedAt: &now})
				s.publishOrbs(ctx, o.ID)
			case st == apigen.OrbResizeApplying:
				s.go_(func(ctx context.Context) { s.applyResize(ctx, row.ID) })
			case restored:
				// 恢复任务已经成功，等它的一方（控制面重启、请求断开）没来得及收尾
				now := s.now()
				n, err := s.st.Q.SettleRestoredOrbResize(ctx, db.SettleRestoredOrbResizeParams{ID: row.ID, FinishedAt: &now})
				if err != nil {
					slog.Warn("threads: 收尾已恢复的配置失败", "resize", row.ID, "orb", o.ID, "err", err)
				} else if n > 0 {
					s.publishOrbs(ctx, o.ID)
				}
			case st == apigen.OrbResizeApplied && (o.State == orbs.StateFrozen || o.State == orbs.StateStopped) &&
				row.AppliedAt != nil && o.StateChangedAt > *row.AppliedAt:
				if err := s.restoreResize(ctx, row); err != nil {
					slog.Info("threads: 暂不恢复 orb 的配置", "resize", row.ID, "orb", o.ID, "err", err)
				}
			}
		}
	}
}

// resizeInFlight 报告 orb 有没有还没结果的调整：已批准还没记下结果，或正在恢复。
func (s *Service) resizeInFlight(ctx context.Context, orbID string) (bool, error) {
	if _, restoring := s.restoring.Load(orbID); restoring {
		return true, nil
	}
	return s.st.Q.OrbResizeInFlight(ctx, orbID)
}

// swappedAway 报告 orb 是否已被热换换下（线程都不在它上面了）。
func (s *Service) swappedAway(ctx context.Context, orbID string) bool {
	rows, err := s.st.Reader().ListThreadIDsByOrb(ctx, &orbID)
	return err == nil && len(rows) == 0
}

func (s *Service) resizeLoop(ctx context.Context) {
	tick := time.NewTicker(resizeSweepInterval)
	defer tick.Stop()
	for {
		s.SweepResizes(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// setResize 改申请的状态，报告是否改成了（状态已变或写库失败时为 false）。
func (s *Service) setResize(ctx context.Context, p db.SetOrbResizeStateParams) bool {
	n, err := s.st.Q.SetOrbResizeState(ctx, p)
	if err != nil || n == 0 {
		slog.Warn("threads: 更新换配置申请失败", "resize", p.ID, "to", p.State, "rows", n, "err", err)
		return false
	}
	return true
}

// tellResize 把结果告诉申请的线程；线程已归档或删除时没有人要通知。
func (s *Service) tellResize(ctx context.Context, threadID, text string) {
	if _, err := s.Deliver(ctx, threadID, AutoMessage{Text: "[Oryn] " + text, Steer: true}, nil); err != nil {
		slog.Info("threads: 没有把换配置的结果送达线程", "thread", threadID, "err", err)
	}
}

// resizeRow 取属于这台 orb 的申请及其 provider。
func (s *Service) resizeRow(ctx context.Context, orbID, id string) (db.OrbResize, db.Provider, error) {
	row, err := s.st.Q.GetOrbResize(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.OrbID != orbID {
		return row, db.Provider{}, ErrNotFound
	}
	if err != nil {
		return row, db.Provider{}, err
	}
	prov, err := s.resizeProvider(ctx, s.st.Q, orbID)
	return row, prov, err
}

func (s *Service) resizeProvider(ctx context.Context, q *db.Queries, orbID string) (db.Provider, error) {
	o, err := q.GetOrb(ctx, orbID)
	if err != nil {
		return db.Provider{}, err
	}
	return q.GetProvider(ctx, o.ProviderID)
}

func (s *Service) resizeByID(ctx context.Context, id string) (apigen.OrbResize, error) {
	row, err := s.st.Q.GetOrbResize(ctx, id)
	if err != nil {
		return apigen.OrbResize{}, err
	}
	prov, err := s.resizeProvider(ctx, s.st.Q, row.OrbID)
	if err != nil {
		return apigen.OrbResize{}, err
	}
	return resizeToAPI(row, prov), nil
}

func resizeToAPI(r db.OrbResize, prov db.Provider) apigen.OrbResize {
	mode := apigen.OrbResizeSwap
	if orbs.CanResizeLive(prov, r.FromType, r.ToType) {
		mode = apigen.OrbResizeLive
	}
	return apigen.OrbResize{ID: r.ID, OrbID: r.OrbID, ThreadID: r.ThreadID, FromType: r.FromType, ToType: r.ToType, Reason: r.Reason,
		State: apigen.OrbResizeState(r.State), Mode: mode, Error: r.Error, CreatedAt: r.CreatedAt, AppliedAt: r.AppliedAt}
}

// resizeStates 把待批准、正在调整或已生效的申请补进各 orb 的状态；待批准的优先于已生效的。
func (s *Service) resizeStates(ctx context.Context, want map[string]bool, out map[string]OrbSwapState) error {
	for _, st := range []apigen.OrbResizeState{apigen.OrbResizeApplied, apigen.OrbResizeApplying, apigen.OrbResizePending} {
		rows, err := s.st.Reader().ListOrbResizesByState(ctx, resizeState(st))
		if err != nil {
			return err
		}
		for _, r := range rows {
			if !want[r.OrbID] {
				continue
			}
			prov, err := s.resizeProvider(ctx, s.st.Reader(), r.OrbID)
			if err != nil {
				return err
			}
			v := out[r.OrbID]
			v.Resize = new(resizeToAPI(r, prov))
			out[r.OrbID] = v
		}
	}
	return nil
}
