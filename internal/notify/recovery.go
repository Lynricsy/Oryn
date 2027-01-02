package notify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const checkingGrace = 3 * time.Minute

// RecoveryChanged 由线程服务持锁调用，只入队。即使状态没有变化，也要重读登记。
func (s *Service) RecoveryChanged(threadID string) {
	s.mu.Lock()
	s.queue = append(s.queue, event{kind: evRecovery, threadID: threadID, gen: s.threadGen[threadID]})
	s.mu.Unlock()
	signal(s.wake)
}

// SessionSettled 在 Core 真正静止时唤醒还在等确认的通知，不借静止事件新建通知。
func (s *Service) SessionSettled(threadID string) {
	s.mu.Lock()
	if s.emitting == 0 {
		pt := s.timers[threadID][timerKey{kind: KindDone}]
		if pt == nil {
			pt = s.timers[threadID][timerKey{kind: KindError}]
		}
		if pt == nil || pt.recoveryID == "" || pt.stop != nil || pt.answered {
			s.mu.Unlock()
			return
		}
	}
	s.queue = append(s.queue, event{kind: evSettled, threadID: threadID, gen: s.threadGen[threadID]})
	s.mu.Unlock()
	signal(s.wake)
}

// 事件和 emit 串行，读库后重新挂起原通知的窗口里不会丢失唤醒。
func (s *Service) recheckRecoveryLocked(ev event) {
	id := ev.threadID
	if ev.gen != s.threadGen[id] || s.Watching(id) {
		return
	}
	for _, key := range [...]timerKey{{kind: KindDone}, {kind: KindError}} {
		if pt := s.timers[id][key]; pt != nil {
			// 原去抖还没到的照常等；到点被挂起的现在复查。
			if pt.recoveryID != "" && (ev.kind == evRecovery || pt.stop == nil && !pt.answered) {
				s.queue = append(s.queue, event{kind: evEmit, threadID: id, key: key, timer: pt})
			}
			return
		}
	}
	if ev.kind == evRecovery {
		s.armLocked(id, timerKey{kind: KindError}, s.cfg.DoneDelay, &pendingTimer{gen: ev.gen, recoveryOnly: true})
	}
}

// 仍用 ntf_<ULID>，让通知表的主键在重启和重复事件之间去重。分组依据不进入推送。
func recoveryNoticeID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "ntf_" + ulid.ULID(sum[:16]).String()
}

// 有窗口的沿用线程摘要的分组依据和本轮恢复时刻；不知道恢复时刻时按首次失败每三分钟合并。
func stoppedNoticeID(r *db.ThreadRecovery) string {
	var window int64
	if r.WindowMs != nil {
		window = *r.WindowMs
	}
	round := fmt.Sprintf("since:%d", r.Since/checkingGrace.Milliseconds())
	if r.ResumeAt != nil {
		round = fmt.Sprintf("resume:%d", *r.ResumeAt)
	}
	return recoveryNoticeID(fmt.Sprintf("stop:%q:%d:%q:%s", r.Provider, window, deref(r.WindowScope), round))
}

// 保留当时的供应商标识，不把账号、推送短句或报错原文当作协议。
func (s *Service) recoveryMetadata(ctx context.Context, r *db.ThreadRecovery) apigen.RecoveryNotice {
	n := apigen.RecoveryNotice{Provider: r.Provider, Phase: r.Phase, Reason: r.Reason, Count: 1, ResumeAt: r.ResumeAt}
	if r.Phase == "stopped" {
		start := r.Since - r.Since%checkingGrace.Milliseconds()
		var window int64
		if r.WindowMs != nil {
			window = *r.WindowMs
		}
		count, err := s.st.Reader().CountStoppedRecoveryNotices(ctx, db.CountStoppedRecoveryNoticesParams{
			Provider: r.Provider, WindowMs: window, Scope: deref(r.WindowScope), ResumeAt: r.ResumeAt, Start: start, EndTime: start + checkingGrace.Milliseconds(),
		})
		if err == nil && count > 1 {
			n.Count = int(count)
		}
	}
	return n
}

// 没有登记是普通线程，不能把数据库故障也当成没有登记。
func currentRecovery(ctx context.Context, q *db.Queries, id string) (db.ThreadRecovery, error) {
	r, err := q.GetRecoveryCard(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.Reason == "owner_took_over" {
		return db.ThreadRecovery{}, nil
	}
	return r, err
}

// holdRecovery 留住已到期的原通知。更新登记不重置三分钟期限；主人看过、又开始工作则和普通通知一起取消。
func (s *Service) holdRecovery(id string, key timerKey, pt *pendingTimer, r *db.ThreadRecovery, delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threadGen[id] != pt.gen || s.Watching(id) {
		return
	}
	next := *pt
	// 标题或顾问的等待已到期，迟到的事件不能再唤醒或重置额度定时器。
	next.waitingTitle, next.waitingAdvisor = false, false
	next.recoveryID = r.ID
	next.answered = r.Phase == "resuming" && r.Progress == "answered"
	s.armLocked(id, key, delay, &next)
}

// recoveryNotice 在普通去抖后复查最新登记。send 为真而 id 为空表示原通知照常发。
func (s *Service) recoveryNotice(ctx context.Context, th *apigen.Thread, key timerKey, pt *pendingTimer, r *db.ThreadRecovery) (id, body string, send bool) {
	if r.ID == "" {
		return "", "", !pt.recoveryOnly && (pt.recoveryID == "" || pt.answered)
	}
	if r.Phase == "stopped" && r.Reason == "model_error" {
		return "", "", !pt.recoveryOnly && (pt.recoveryID == "" || pt.recoveryID == r.ID)
	}
	if th.State != apigen.ThreadStateIdle && th.State != apigen.ThreadStateError {
		return "", "", false
	}
	if r.DueAt == nil {
		if r.Phase != "stopped" {
			return "", "", false
		}
		switch r.Reason {
		case "manual_stop", "archived", "login_ready", "login_dismissed", "owner_stopped", "disabled":
			return "", "", false
		}
		return stoppedNoticeID(r), s.stoppedBody(ctx, r.Reason), true
	}
	// 重试再遇限额时登记 id 会变，沿用首次停下的时间，同一轮最多一次出错、一次更正。
	round := fmt.Sprintf("%s:%d", th.ID, r.Since)
	switch r.Phase {
	case "checking":
		at := max(th.StateChangedAt, r.Since) + checkingGrace.Milliseconds() + 1
		if left := at - s.now(); left > 0 {
			s.holdRecovery(th.ID, key, pt, r, time.Duration(left)*time.Millisecond)
			return "", "", false
		}
		core, ok := s.th.(interface {
			TurnSettled(context.Context, string) (bool, error)
		})
		if !ok {
			return "", "", false
		}
		if settled, err := core.TurnSettled(ctx, th.ID); err != nil || !settled {
			s.holdRecovery(th.ID, key, pt, r, 0)
			return "", "", false
		}
		return recoveryNoticeID("check:" + round), s.st.OwnerText(ctx, "模型报错，任务停下了。正在查额度什么时候恢复", "The model returned an error and the task stopped. Checking when quota will reset."), true
	case "waiting", "queued":
		if _, err := s.st.Reader().GetNotification(ctx, recoveryNoticeID("check:"+round)); err == nil {
			return recoveryNoticeID("wait:" + round), s.st.OwnerText(ctx, "已确认正在等额度，恢复后会自动接着做。", "Waiting for quota. Work will resume automatically when available."), true
		}
	case "resuming":
		if key.kind == KindDone && r.SentAt != nil && r.Progress == "answered" {
			s.holdRecovery(th.ID, key, pt, r, 0)
		}
	}
	return "", "", false
}

// 只发固定短句，绝不拼入供应商文字、账号、窗口名或报错原文。
func (s *Service) stoppedBody(ctx context.Context, reason string) string {
	switch reason {
	case "signed_out":
		return s.st.OwnerText(ctx, "请重新登录，再接着做。", "Sign in again to resume work.")
	case "unreadable", "quota_unknown", "no_reset":
		return s.st.OwnerText(ctx, "无法确认额度恢复时间，请检查额度设置。", "Could not determine the quota reset time. Check quota settings.")
	case "timeout":
		return s.st.OwnerText(ctx, "等待额度超时，请查看线程。", "Timed out waiting for quota. Check the thread.")
	case "attempt_limit":
		return s.st.OwnerText(ctx, "接连试了三次，额度都不够，已停下。", "Three attempts ran out of quota. Work stopped.")
	case "unsafe_retry", "delivery_unknown":
		return s.st.OwnerText(ctx, "无法确认能否安全重试，请查看线程。", "Could not confirm it is safe to retry. Check the thread.")
	case "weekly", "too_late":
		return s.st.OwnerText(ctx, "额度恢复时间超出自动等待范围，请查看线程。", "Quota resets outside the automatic wait period. Check the thread.")
	case "balance", "budget":
		return s.st.OwnerText(ctx, "余额或预算不足，无法自动接着做。", "Insufficient balance or budget. Automatic resume stopped.")
	default:
		return s.st.OwnerText(ctx, "无法自动接着做，请查看线程。", "Automatic resume stopped. Check the thread.")
	}
}
