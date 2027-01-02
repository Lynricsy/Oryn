package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	recoveryTick  = 2 * time.Second
	recoveryLease = 2 * time.Minute
	recoveryGrace = time.Minute
)

var recoveryWakeDelays = [...]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

type quotaReading struct {
	status apigen.QuotaStatus
	err    error
}

type recoveryWorker struct {
	s            *Service
	now          func() int64
	budget       func(context.Context) (apigen.BudgetStatus, error)
	readings     map[string]quotaReading // 只属于一轮中的一个供应商，串行访问
	changedQuota func(string) apigen.QuotaStatus
	batchStarted int64
}

// StartRecovery 在接受请求前调用一次。关闭功能后重启不会留下可在下次启用时复活的意图。
func (s *Service) StartRecovery(ctx context.Context, budget func(context.Context) (apigen.BudgetStatus, error)) error {
	if s.recoverySource() == nil {
		// 未装配服务的嵌入环境只清理活动意图，不抹掉主人保留的卡。
		_, err := s.st.Q.DisablePendingRecoveries(ctx)
		return err
	}
	if budget == nil {
		return errors.New("额度恢复缺少预算检查")
	}
	if s.RecoveryEnabled() {
		if err := s.st.Q.ResumeUnsentClaims(ctx, new(s.now())); err != nil {
			return err
		}
	}
	w := &recoveryWorker{s: s, now: s.now, budget: budget}
	s.go_(w.run)
	return nil
}

// 定期按墙上时间重取，不把长时间等待交给内存计时器。单个慢环境不能堵住后面的供应商。
func (w *recoveryWorker) run(ctx context.Context) {
	tick := time.NewTicker(recoveryTick)
	defer tick.Stop()
	var providers, active sync.Map
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		// 关闭且没有历史卡时，连第一次到期查询也不需要，以设置变化为唯一唤醒源。
		if w.s.recoveryOff.Load() && !w.s.recoveryCards.Load() {
			select {
			case <-ctx.Done():
				return
			case <-w.s.recoveryWake:
				continue
			}
		}
		now := w.now()
		due, err := w.s.st.Reader().ListDueThreadRecoveries(ctx, db.ListDueThreadRecoveriesParams{Now: now, Cutoff: now - recoveryHorizon.Milliseconds(), Limit: 32})
		if err != nil && ctx.Err() == nil {
			slog.Warn("读取到期额度记录失败", "err", err)
		}
		batches := make(map[string][]string)
		if len(due) == 0 && w.s.recoveryOff.Load() {
			has, err := w.s.st.Reader().HasDueRecoveries(ctx)
			if err == nil && !has {
				select {
				case <-ctx.Done():
					return
				case <-w.s.recoveryWake:
					continue
				}
			}
		}
		for _, r := range due {
			batches[r.Provider] = append(batches[r.Provider], r.ThreadID)
		}
		for provider, ids := range batches {
			if _, running := providers.LoadOrStore(provider, true); running {
				continue
			}
			// 同一供应商按原停下时间串行认领，不让网络请求占用其它供应商的唤醒名额。
			wg.Go(func() {
				defer providers.Delete(provider)
				batch := *w
				batch.batchStarted = now
				batch.readings = make(map[string]quotaReading)
				for _, id := range ids {
					if ctx.Err() != nil || len(slots) == cap(slots) {
						return
					}
					if _, busy := active.Load(id); busy {
						continue
					}
					r, err := batch.prepareFor(ctx, id, provider)
					if err != nil && ctx.Err() == nil {
						slog.Warn("核对额度恢复失败", "thread", id, "err", err)
					}
					if r == nil {
						continue
					}
					select {
					case slots <- struct{}{}:
					case <-ctx.Done():
						return
					}
					active.Store(id, true)
					wg.Go(func() {
						defer func() { active.Delete(id); <-slots }()
						if err := w.dispatch(ctx, *r); err != nil && ctx.Err() == nil {
							slog.Warn("额度接续失败", "thread", id, "err", err)
						}
					})
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-w.s.recoveryWake:
		}
	}
}

func (w *recoveryWorker) quota(ctx context.Context, r db.ThreadRecovery) (apigen.QuotaStatus, error) {
	if v, ok := w.readings[r.Model]; ok {
		return v.status, v.err
	}
	read, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	status, err := w.s.recoverySource().Status(read, r.Provider, r.Model)
	if w.readings != nil {
		w.readings[r.Model] = quotaReading{status, err}
	}
	return status, err
}

// 自动退避、未同步、排队输入或仍在等工具的会话不是停下来的会话。
func recoveryBusy(t *thread) bool {
	return t.recoveryHolds.Load() != 0 || !t.settled || t.unsynced || t.live.working || t.live.pendingAsync ||
		t.state == StateWorking || t.state == StateAwaitingInput || t.stopping || t.starting ||
		t.deliveries > 0 || len(t.msgOrder) > 0 || len(t.queue) > 0 || t.crashResume != nil || t.recalling || t.forkPending
}

// 可能从持有线程锁的命令回调调用。只异步重读最新摘要，和同一线程的其它推送串行。
func (w *recoveryWorker) changed(id string) {
	w.s.go_(func(ctx context.Context) { w.s.publishParent(ctx, id) })
}

func (w *recoveryWorker) stop(ctx context.Context, r db.ThreadRecovery, reason string) error {
	n, err := w.s.st.Q.StopThreadRecovery(ctx, db.StopThreadRecoveryParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Reason: reason})
	if n > 0 {
		w.changed(r.ThreadID)
	}
	return err
}

func (w *recoveryWorker) later(ctx context.Context, r db.ThreadRecovery, d time.Duration) error {
	_, err := w.s.st.Q.DeferThreadRecovery(ctx, db.DeferThreadRecoveryParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, DueAt: new(w.now() + d.Milliseconds())})
	return err
}

func (w *recoveryWorker) overBudget(ctx context.Context) (bool, error) {
	b, err := w.budget(ctx)
	return b.Budget.Enabled && (b.Day.Level == apigen.BudgetLevelOver || b.Month.Level == apigen.BudgetLevelOver), err
}

var errRecoveryMoved = errors.New("恢复登记已失效")

// 唤醒和写出各在自己的写事务内重查，不能拿网络请求前的检查结果放行。
func recoveryAllowed(ctx context.Context, q *db.Queries, r db.ThreadRecovery, orb string) (string, error) {
	cur, err := q.GetThreadRecovery(ctx, r.ThreadID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (cur.ID != r.ID || cur.Revision != r.Revision || cur.DueAt == nil) {
		return "", errRecoveryMoved
	}
	if err != nil {
		return "", err
	}
	th, err := q.GetThread(ctx, r.ThreadID)
	if err != nil {
		return "", err
	}
	if th.ArchivedAt != nil {
		return "archived", nil
	}
	if orb == "" && th.OrbID == nil && th.WorkspaceArchiveID != nil {
		if explicitRecovery(r.Reason) || r.Reason == "login_continue" {
			return "", nil
		}
		return "workspace_saved", nil
	}
	if orb == "" || deref(th.OrbID) != orb {
		return "workspace_changed", nil
	}
	manual, err := q.OrbPausedByOwnerSince(ctx, db.OrbPausedByOwnerSinceParams{OrbID: orb, Since: r.Since})
	if manual {
		return "manual_stop", nil
	}
	return "", err
}

func recoveryRoom(ctx context.Context, q *db.Queries, r db.ThreadRecovery) (bool, error) {
	g, err := q.RunningRecoveries(ctx, db.RunningRecoveriesParams{Provider: r.Provider, WindowScope: r.WindowScope})
	return g.Active == 0 || g.Active < 3 && !r.Serial && g.SingleFile == 0 && g.Answered > 0, err
}

func (w *recoveryWorker) prepareFor(ctx context.Context, id, provider string) (*db.ThreadRecovery, error) {
	q := w.s.st.Reader()
	r, err := q.GetThreadRecovery(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := w.now()
	if r.DueAt == nil || *r.DueAt > now || provider != "" && r.Provider != provider {
		return nil, nil
	}
	if r.Reason == "model_switching" {
		return nil, w.stop(ctx, r, "model_switch_failed")
	}
	t, err := w.s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	busy, orb, stopped := recoveryBusy(t), t.orbID, t.startStopped
	if t.state == StateAwaitingInput && r.Progress == "answered" {
		n, err := w.s.st.Q.FinishAnsweredRecovery(ctx, id)
		t.mu.Unlock()
		if n > 0 {
			w.changed(id)
		}
		return nil, err
	}
	t.mu.Unlock()
	if stopped {
		return nil, w.stop(ctx, r, "manual_stop")
	}
	if busy && orb != "" || t.recoveryHolds.Load() != 0 {
		return nil, w.later(ctx, r, recoveryGrace)
	}
	if now-r.Since >= recoveryHorizon.Milliseconds() && r.SentAt == nil {
		return nil, w.stop(ctx, r, "timeout")
	}
	if reason, err := recoveryAllowed(ctx, q, r, orb); err != nil {
		return nil, err
	} else if reason != "" {
		return nil, w.stop(ctx, r, reason)
	}
	if r.SentAt == nil {
		if r.Attempt >= recoveryLimit {
			return nil, w.stop(ctx, r, "attempt_limit")
		}
		// 读额度期间又换过凭据的行留给下一批，不能套用前一次的快照。
		if w.batchStarted != 0 && r.CheckAt != nil && *r.CheckAt > w.batchStarted && w.changedQuota != nil {
			return nil, nil
		}
		switch r.Reason {
		case "credential_changed", "key_changed", "login_continue":
			return nil, w.checkCredentials(ctx, r)
		case "credential_unknown", "key_unknown":
			if r.ResumeAt == nil {
				return nil, w.checkCredentials(ctx, r)
			}
		}
		if r.ResumeAt != nil && now < *r.ResumeAt {
			return nil, w.later(ctx, r, time.Duration(*r.ResumeAt-now)*time.Millisecond)
		}
		if r.ResumeAt == nil {
			return nil, w.checkInitialRecovery(ctx, t, r)
		}
		if r.Phase != "resuming" {
			room, err := recoveryRoom(ctx, q, r)
			if err != nil {
				return nil, err
			}
			if !room {
				if r.Phase != "queued" {
					n, err := w.s.st.Q.ClaimThreadRecovery(ctx, db.ClaimThreadRecoveryParams{ThreadID: id, ID: r.ID, Revision: r.Revision, Now: now, Phase: "queued", DueAt: r.DueAt})
					if n > 0 {
						w.changed(id)
					}
					return nil, err
				}
				return nil, nil
			}
		}
		if !explicitRecovery(r.Reason) {
			status, err := w.quota(ctx, r)
			if err != nil {
				return nil, w.later(ctx, r, time.Minute)
			}
			// 有确切时间、后来反代令牌失效：到原定时刻仍试一次，不把它误说成账户登出。
			unreadable := status.Reason != nil && *status.Reason == apigen.QuotaUnreadable
			if status.State != apigen.QuotaAvailable && !unreadable {
				p := initialQuotaDecision(status, r.Since, w.now())
				if p.Phase == "checking" && r.ResumeAt != nil {
					p.ResumeAt, p.WindowLabel, p.WindowMs, p.WindowScope = r.ResumeAt, r.WindowLabel, r.WindowMs, r.WindowScope
				}
				p.ThreadID, p.ID, p.Revision = id, r.ID, r.Revision
				n, err := w.s.st.Q.ClassifyThreadRecovery(ctx, p)
				if n > 0 {
					w.changed(id)
				}
				return nil, err
			}
		}
	}
	if r.SentAt == nil {
		if over, err := w.overBudget(ctx); err != nil {
			return nil, w.later(ctx, r, time.Minute)
		} else if over {
			return nil, w.stop(ctx, r, "budget")
		}
	}
	ok, err := w.claim(ctx, &r)
	if !ok || err != nil {
		return nil, err
	}
	return &r, nil
}

func (w *recoveryWorker) claim(ctx context.Context, r *db.ThreadRecovery) (bool, error) {
	claimed := false
	err := w.s.st.Tx(ctx, func(q *db.Queries) error {
		now := w.now()
		if r.ResumeAt != nil && now < *r.ResumeAt {
			return nil
		}
		due := now + recoveryLease.Milliseconds()
		if r.Phase != "resuming" {
			if room, err := recoveryRoom(ctx, q, *r); err != nil || !room {
				return err
			}
		}
		n, err := q.ClaimThreadRecovery(ctx, db.ClaimThreadRecoveryParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Now: now, Phase: "resuming", DueAt: &due})
		if n > 0 {
			r.Revision++
			r.Phase = "resuming"
			r.DueAt = &due
			claimed = true
		}
		return err
	})
	if err == nil && claimed {
		w.changed(r.ThreadID)
	}
	return claimed, err
}

func explicitRecovery(reason string) bool {
	switch reason {
	case "model_waking", "model_selected", "manual_retry", "manual_continue":
		return true
	}
	return false
}

func (w *recoveryWorker) failedWake(ctx context.Context, r db.ThreadRecovery, why string, permanent bool) error {
	p := db.RecoveryWakeFailedParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Phase: "waiting", Reason: "wake_failed", WakeReason: &why}
	if permanent || r.WakeAttempts >= int64(len(recoveryWakeDelays)) {
		p.Phase = "stopped"
	} else {
		p.DueAt = new(w.now() + recoveryWakeDelays[r.WakeAttempts].Milliseconds())
		if explicitRecovery(r.Reason) {
			p.Reason = r.Reason
		}
		if r.SentAt != nil {
			p.Phase = "resuming"
		}
	}
	n, err := w.s.st.Q.RecoveryWakeFailed(ctx, p)
	if n > 0 {
		w.changed(r.ThreadID)
	}
	return err
}

func (w *recoveryWorker) dispatch(ctx context.Context, r db.ThreadRecovery) error {
	s := w.s
	t, err := s.get(ctx, r.ThreadID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	orb := t.orbID
	ready := t.agentReady() && s.orbState(orb) == orbStateReady
	t.mu.Unlock()
	if !ready {
		orb, err = w.wake(ctx, t, r, orb)
		if err != nil || orb == "" {
			return err
		}
	}
	restored := false
	if explicitRecovery(r.Reason) {
		move, e := s.st.Reader().RecoveryMove(ctx, db.RecoveryMoveParams{ThreadID: t.id, Since: r.Since})
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e == nil {
			if move.Kind != SwapKindRestore || deref(move.ToOrbID) != orb {
				return w.stop(ctx, r, "workspace_changed")
			}
			restored = true
		}
	}
	if r.Reason == "model_waking" && !restored {
		t.mu.Lock()
		return s.selectAndUnlock(ctx, t, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}, r.Role, r.Provider, r.Model)
	}
	// 先问当前进程，再让会话文件追平。期间若换流、主人发话或已开始别的回合，不能沿用快照。
	t.mu.Lock()
	ac := t.agent
	if !t.agentReady() || t.stopping || s.orbState(orb) != orbStateReady {
		t.mu.Unlock()
		return w.later(ctx, r, recoveryTick)
	}
	id := s.newCmdID()
	ch := make(chan json.RawMessage, 1)
	t.pending[id] = &pendingCmd{cmdType: "get_state", id: id, internal: ch, check: true, proc: t.rxProc}
	s.dispatchLocked(t, mustSetKeys([]byte(`{"type":"get_state"}`), map[string]any{"id": id}))
	t.mu.Unlock()
	_, snapshot, err := s.awaitCall(ctx, t, id, "get_state", ch)
	if err != nil {
		return w.failedWake(ctx, r, "agent_unreachable", false)
	}
	var state RunState
	if json.Unmarshal(snapshot, &state) != nil || state.IsStreaming == nil || state.IsSettled == nil {
		return w.stop(ctx, r, "unsafe_retry")
	}
	if *state.IsStreaming || !*state.IsSettled {
		if r.SentAt != nil {
			if err := s.st.Q.MarkRecoveryActivity(ctx, t.id); err != nil {
				return err
			}
		}
		return w.later(ctx, r, recoveryGrace)
	}
	if current, err := s.orbs.FlushEntries(ctx, orb, t.id); err != nil || !current {
		return w.failedWake(ctx, r, "history_not_synced", errors.Is(err, orbs.ErrOrbdOutdated))
	}
	if restored && r.SentAt == nil {
		if !s.sameRestoredSession(ctx, t, r, snapshot) {
			return w.stop(ctx, r, "workspace_changed")
		}
		if r.Reason == "model_waking" {
			t.mu.Lock()
			return s.selectAndUnlock(ctx, t, apigen.StopThreadRecoveryRequest{ID: r.ID, Revision: r.Revision}, r.Role, r.Provider, r.Model)
		}
	}
	var over bool
	var budgetErr error
	if r.Progress == "none" && r.ResentAt == nil {
		over, budgetErr = w.overBudget(ctx)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.agent != ac || !t.agentReady() || recoveryBusy(t) || t.orbID != orb || s.orbState(orb) != orbStateReady {
		return w.later(ctx, r, recoveryGrace)
	}
	if t.startStopped || t.archivedAt != nil {
		return w.stop(ctx, r, "manual_stop")
	}
	// 只有静止、文件也追平后才能判未送达。重启过程中收到了新的助手消息时，旧登记的条件更新会失效。
	if r.SentAt != nil {
		cur, err := s.st.Reader().GetThreadRecovery(ctx, t.id)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (cur.ID != r.ID || cur.Revision != r.Revision) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.Progress == "answered" {
			n, err := s.st.Q.FinishAnsweredRecovery(ctx, t.id)
			if n > 0 {
				s.publish(ctx, t.id)
			}
			return err
		}
		if cur.ResentAt != nil || cur.Progress != "none" {
			return w.stop(ctx, r, "delivery_unknown")
		}
	}
	if budgetErr != nil {
		return w.later(ctx, r, time.Minute)
	}
	if over {
		return w.stop(ctx, r, "budget")
	}
	if r.Reason == "model_selected" {
		selected, ok := omprpc.ParseModelState(snapshot)
		if !ok || selected.Provider != r.Provider || selected.ModelID != r.Model {
			return w.stop(ctx, r, "model_start_failed")
		}
	}
	var frame json.RawMessage
	if r.Reason == "manual_retry" {
		// 只有主人从带版本的重试入口明确确认后才允许原生重试。
		frame = json.RawMessage(`{"type":"retry"}`)
	} else {
		frame, err = recoveryRetry(ctx, s.st.Reader(), r, snapshot)
	}
	if err != nil {
		return err
	}
	if frame == nil {
		return w.stop(ctx, r, "unsafe_retry")
	}
	now := w.now()
	if now < deref(r.ResumeAt) {
		return w.later(ctx, r, recoveryTick)
	}
	if now-r.Since > recoveryHorizon.Milliseconds() {
		return w.stop(ctx, r, "timeout")
	}
	var why string
	var n int64
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		var e error
		why, e = recoveryAllowed(ctx, q, r, orb)
		if e != nil || why != "" {
			return e
		}
		n, e = q.RecordRecoverySend(ctx, db.RecordRecoverySendParams{ThreadID: t.id, ID: r.ID, Revision: r.Revision, Now: now, DueAt: new(now + recoveryGrace.Milliseconds())})
		return e
	})
	if errors.Is(err, errRecoveryMoved) {
		return nil
	}
	if err != nil {
		return err
	}
	if why != "" {
		return w.stop(ctx, r, why)
	}
	if n == 0 {
		return nil
	}
	r.Revision++
	id = s.newCmdID()
	// 登记 ID 每次失败都更新，只有同一轮核实后的那次补发复用它。
	key := r.ID
	frame = mustSetKeys(frame, map[string]any{"id": id, orynKeyField: key})
	t.pending[id] = &pendingCmd{cmdType: "retry", id: id, origin: originAuto, proc: t.rxProc, after: func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		var result struct{ Retried bool }
		if !env.OK() || json.Unmarshal(data, &result) == nil && !result.Retried {
			reason := "retry_refused"
			if r.Reason == "model_selected" {
				reason = "model_start_failed"
			}
			if err := w.stop(s.ctx, r, reason); err != nil {
				slog.Warn("记录重试被拒失败", "thread", t.id, "err", err)
			}
		}
	}}
	s.dispatchLocked(t, frame)
	s.publish(ctx, t.id)
	return nil
}
