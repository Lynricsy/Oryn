package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	recoveryTick      = 2 * time.Second
	recoveryLease     = 2 * time.Minute
	recoveryGrace     = time.Minute
	recoveryWakeLimit = 3
)

type recoveryWorker struct {
	s      *Service
	now    func() int64
	budget func(context.Context) (apigen.BudgetStatus, error)
}

// StartRecovery 在接受请求前调用一次。关闭功能后重启不会留下可在下次启用时复活的意图。
func (s *Service) StartRecovery(ctx context.Context, budget func(context.Context) (apigen.BudgetStatus, error)) error {
	if s.cfg.RecoveryQuota == nil {
		return s.st.Q.DiscardDisabledRecoveries(ctx)
	}
	if budget == nil {
		return errors.New("额度恢复缺少预算检查")
	}
	w := &recoveryWorker{s: s, now: s.now, budget: budget}
	s.go_(w.run)
	return nil
}

// 定期按墙上时间重取，不把长时间等待交给内存计时器。单个慢环境不能堵住后面的供应商。
func (w *recoveryWorker) run(ctx context.Context) {
	tick := time.NewTicker(recoveryTick)
	defer tick.Stop()
	const parallel = 8
	finished := make(chan string, parallel)
	active := make(map[string]bool)
	for {
		ids, err := w.s.st.Reader().ListDueThreadRecoveries(ctx, db.ListDueThreadRecoveriesParams{Now: w.now(), Limit: 32})
		if err != nil && ctx.Err() == nil {
			slog.Warn("读取到期额度记录失败", "err", err)
		}
		for _, id := range ids {
			if len(active) >= parallel {
				break
			}
			if active[id] {
				continue
			}
			// 顺序决定谁先认领名额，耗时的唤醒和 RPC 在认领之后并行。
			r, err := w.prepare(ctx, id)
			if err != nil && ctx.Err() == nil {
				slog.Warn("核对额度恢复失败", "thread", id, "err", err)
			}
			if r == nil {
				continue
			}
			active[id] = true
			if !w.s.go_(func(ctx context.Context) {
				defer func() { finished <- id }()
				if err := w.dispatch(ctx, *r); err != nil && ctx.Err() == nil {
					slog.Warn("额度接续失败", "thread", id, "err", err)
				}
			}) {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case id := <-finished:
			delete(active, id)
		}
	}
}

// 自动退避、未同步、排队输入或仍在等工具的会话不是停下来的会话。
func recoveryBusy(t *thread) bool {
	return !t.settled || t.unsynced || t.live.working || t.live.pendingAsync || t.state == StateWorking || t.state == StateAwaitingInput || t.stopping || t.starting || t.deliveries > 0 || len(t.msgOrder) > 0 || len(t.queue) > 0 || t.crashResume != nil || t.recalling || t.forkPending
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
	if orb == "" || deref(th.OrbID) != orb {
		return "workspace_changed", nil
	}
	manual, err := q.OrbPausedByOwnerSince(ctx, db.OrbPausedByOwnerSinceParams{OrbID: orb, Since: r.Since})
	if manual {
		return "manual_stop", nil
	}
	return "", err
}

func (w *recoveryWorker) prepare(ctx context.Context, id string) (*db.ThreadRecovery, error) {
	q := w.s.st.Reader()
	r, err := q.GetThreadRecovery(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := w.now()
	if r.DueAt == nil || *r.DueAt > now {
		return nil, nil
	}
	t, err := w.s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	busy, orb, stopped := recoveryBusy(t), t.orbID, t.startStopped
	t.mu.Unlock()
	if stopped {
		return nil, w.stop(ctx, r, "manual_stop")
	}
	if busy {
		return nil, w.later(ctx, r, recoveryTick)
	}
	if now-r.Since > recoveryHorizon.Milliseconds() {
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
		if r.ResumeAt != nil && now < *r.ResumeAt {
			return nil, w.later(ctx, r, time.Duration(*r.ResumeAt-now)*time.Millisecond)
		}
		if r.ResumeAt == nil {
			// 包括在 Core 退避期间收到、等静止才核对的候选。
			return nil, w.s.checkInitialRecovery(ctx, t, r, w.now)
		}
		read, cancel := context.WithTimeout(ctx, 15*time.Second)
		status, err := w.s.cfg.RecoveryQuota.Status(read, r.Provider, r.Model)
		cancel()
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
	if over, err := w.overBudget(ctx); err != nil {
		return nil, w.later(ctx, r, time.Minute)
	} else if over {
		return nil, w.stop(ctx, r, "budget")
	}
	ok, err := w.claim(ctx, &r)
	if !ok || err != nil {
		return nil, err
	}
	return &r, nil
}

func (w *recoveryWorker) claim(ctx context.Context, r *db.ThreadRecovery) (bool, error) {
	claimed, changed := false, false
	err := w.s.st.Tx(ctx, func(q *db.Queries) error {
		now := w.now()
		if r.ResumeAt != nil && now < *r.ResumeAt {
			return nil
		}
		phase := "resuming"
		due := now + recoveryLease.Milliseconds()
		if r.Phase != "resuming" {
			count, err := q.RunningRecoveries(ctx, db.RunningRecoveriesParams{Provider: r.Provider, WindowScope: r.WindowScope})
			if err != nil {
				return err
			}
			if count >= 3 || count > 0 && (!r.Primed || r.Serial) {
				phase = "queued"
				due = now + recoveryTick.Milliseconds()
			}
		}
		if phase == "queued" && r.Phase == phase {
			_, err := q.DeferThreadRecovery(ctx, db.DeferThreadRecoveryParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, DueAt: &due})
			return err
		}
		n, err := q.ClaimThreadRecovery(ctx, db.ClaimThreadRecoveryParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Now: now, Phase: phase, DueAt: &due})
		if n > 0 {
			changed = true
			r.Revision++
			r.Phase = phase
			r.DueAt = &due
			claimed = phase == "resuming"
		}
		return err
	})
	if err == nil && changed {
		w.changed(r.ThreadID)
	}
	return claimed, err
}

func (w *recoveryWorker) failedWake(ctx context.Context, r db.ThreadRecovery, why string, permanent bool) error {
	p := db.RecoveryWakeFailedParams{ThreadID: r.ThreadID, ID: r.ID, Revision: r.Revision, Phase: "waiting", Reason: "wake_failed", WakeReason: &why}
	if permanent || r.WakeAttempts+1 >= recoveryWakeLimit {
		p.Phase = "stopped"
	} else {
		p.DueAt = new(w.now() + (r.WakeAttempts+1)*time.Minute.Milliseconds())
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
		var why string
		err = s.orbs.WakeIf(ctx, orb, func(q *db.Queries) error {
			var e error
			why, e = recoveryAllowed(ctx, q, r, orb)
			if why != "" || w.now() < deref(r.ResumeAt) {
				return errRecoveryMoved
			}
			return e
		})
		switch {
		case why != "":
			return w.stop(ctx, r, why)
		case errors.Is(err, errRecoveryMoved):
			return nil
		case errors.Is(err, orbs.ErrBoxStopped):
			return w.stop(ctx, r, "manual_stop")
		case errors.Is(err, orbs.ErrOrbLost):
			return w.failedWake(ctx, r, "machine_lost", true)
		case errors.Is(err, orbs.ErrRunnerOffline):
			return w.failedWake(ctx, r, "runner_offline", false)
		case err != nil:
			return w.failedWake(ctx, r, "provider_offline", false)
		}
		if s.orbState(orb) == orbStateReady {
			s.scheduleStart(t.id)
		}
		if err = s.waitAgentReady(ctx, t, s.cfg.AgentStartTimeout); err != nil {
			if s.orbState(orb) == orbStateFailed {
				if detail, e := orbs.FailureReason(ctx, s.st.Reader(), orb); e == nil {
					cause, _ := classifyFailure(apigen.OrbFailed, detail)
					if cause == apigen.ImageMissing || cause == apigen.ImagePullDenied || cause == apigen.MachineLost {
						return w.failedWake(ctx, r, string(cause), true)
					}
				}
			}
			return w.failedWake(ctx, r, "wake_timeout", false)
		}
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
	if over, err := w.overBudget(ctx); err != nil {
		return w.later(ctx, r, time.Minute)
	} else if over {
		return w.stop(ctx, r, "budget")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.agent != ac || !t.agentReady() || recoveryBusy(t) || t.orbID != orb || s.orbState(orb) != orbStateReady {
		return w.later(ctx, r, recoveryTick)
	}
	if t.startStopped || t.archivedAt != nil {
		return w.stop(ctx, r, "manual_stop")
	}
	// 只有静止、文件也追平后才能判未送达。重启过程中收到了新的助手消息时，旧登记的条件更新会失效。
	if r.ResentAt != nil || r.Progress != "none" {
		return w.stop(ctx, r, "delivery_unknown")
	}
	frame, err := recoveryRetry(ctx, s.st.Reader(), r, snapshot)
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
		if env.OK() && json.Unmarshal(data, &result) == nil && !result.Retried {
			if err := w.stop(s.ctx, r, "retry_refused"); err != nil {
				slog.Warn("记录重试被拒失败", "thread", t.id, "err", err)
			}
		}
	}}
	s.dispatchLocked(t, frame)
	s.publish(ctx, t.id)
	return nil
}
