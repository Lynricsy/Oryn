package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	recoveryLimit   = 3
	recoveryHorizon = 24 * time.Hour
)

// 报错只用来决定是否查额度，不能决定恢复时间或证明额度用完。
var (
	quotaHint   = regexp.MustCompile(`(?i)insufficient[_ ]quota|usage[_ ]limit|quota[_ ](?:exhausted|reached)|exceeded your current quota|额度已?用完`)
	balanceHint = regexp.MustCompile(`(?i)insufficient[_ ](?:balance|credits?|funds)|credit balance|payment required|余额不足`)
)

func recoveryFailureParams(t *thread, file string, pe *ParsedEntry, now int64) *db.RegisterThreadRecoveryParams {
	var entry struct {
		Message struct {
			Provider, Model, ErrorMessage string
			ErrorStatus                   int
		}
	}
	if json.Unmarshal(pe.Payload, &entry) != nil {
		return nil
	}
	m := entry.Message
	p := &db.RegisterThreadRecoveryParams{ThreadID: t.id, ID: ids.New("rec"), File: file, EntryID: pe.EntryID,
		Provider: m.Provider, Model: m.Model, Since: now, Phase: string(apigen.RecoveryStopped), Reason: "model_error"}
	switch {
	case m.ErrorStatus == 402 || balanceHint.MatchString(m.ErrorMessage):
		p.Reason = "balance"
	case m.ErrorStatus == 401:
		p.Reason = "signed_out"
	case m.Model != "" && m.Provider != "" && (m.ErrorStatus == 429 || quotaHint.MatchString(m.ErrorMessage)):
		p.Phase, p.Reason, p.DueAt = string(apigen.RecoveryChecking), "quota_unknown", &now
	}
	return p
}

// 周窗口即使只剩几分钟也要主人决定。时长来自 quota，不猜窗口名称或错误文案。
func weeklyWindow(w *apigen.QuotaStatusWindow) bool {
	return w != nil && w.WindowMs != nil && *w.WindowMs >= (7*24*time.Hour).Milliseconds()
}

func initialQuotaDecision(status apigen.QuotaStatus, since, now int64) db.ClassifyThreadRecoveryParams {
	p := db.ClassifyThreadRecoveryParams{Phase: string(apigen.RecoveryStopped), Reason: "quota_unknown"}
	until := since + recoveryHorizon.Milliseconds()
	switch status.State {
	case apigen.QuotaAvailable:
		// 上游拒绝了这一次请求，其他账号还有额度：不能自动重试普通限流。
		p.Reason = "model_error"
	case apigen.QuotaExhausted:
		if w := status.Window; w != nil {
			p.WindowLabel, p.WindowMs, p.WindowScope = &w.Label, w.WindowMs, w.Scope
		}
		p.ResumeAt = status.ResumeAt
		switch {
		case status.ResumeAt == nil || *status.ResumeAt <= now:
			p.Reason = "no_reset"
		case weeklyWindow(status.Window):
			p.Reason = "weekly"
		case *status.ResumeAt > until:
			p.Reason = "too_late"
		default:
			p.Phase, p.Reason = string(apigen.RecoveryWaiting), "quota"
			p.CheckAt, p.DueAt = status.CheckAt, status.ResumeAt
		}
	case apigen.QuotaUnknown:
		switch {
		case status.Reason != nil && *status.Reason == apigen.QuotaSignedOut:
			p.Reason = "signed_out"
		case status.Reason != nil && *status.Reason == apigen.QuotaUnreadable:
			p.Reason = "unreadable"
		case status.CheckAt != nil && *status.CheckAt > now && *status.CheckAt <= until:
			p.Phase, p.CheckAt, p.DueAt = string(apigen.RecoveryChecking), status.CheckAt, status.CheckAt
		}
	}
	return p
}

// 失败条目和 checking 同事务落库。网络读取既不持线程锁，也不占写连接。
func (w *recoveryWorker) checkInitialRecovery(ctx context.Context, t *thread, r db.ThreadRecovery) error {
	s, now := w.s, w.now
	status, err := w.quota(ctx, r)
	if err != nil {
		_, saveErr := s.st.Q.DeferThreadRecovery(ctx, db.DeferThreadRecoveryParams{ThreadID: t.id, ID: r.ID, Revision: r.Revision, DueAt: new(now() + time.Minute.Milliseconds())})
		return errors.Join(err, saveErr)
	}
	p := initialQuotaDecision(status, r.Since, now())
	p.ThreadID, p.ID, p.Revision = t.id, r.ID, r.Revision
	t.mu.Lock()
	defer t.mu.Unlock()
	if recoveryBusy(t) {
		return nil
	}
	if p.Phase == string(apigen.RecoveryWaiting) {
		tail, err := recoveryTail(ctx, s.st.Reader(), r)
		if err != nil {
			return err
		}
		if tail == retryUnknown {
			p.Phase, p.Reason, p.DueAt, p.CheckAt = string(apigen.RecoveryStopped), "unsafe_retry", nil, nil
		}
	}
	n, err := s.st.Q.ClassifyThreadRecovery(ctx, p)
	if n > 0 {
		s.publish(ctx, t.id)
	}
	return err
}

const (
	CodeRecoveryChanged  = "recovery_changed"
	CodeRecoveryReplaced = "recovery_replaced"
	CodeRecoverySent     = "recovery_sent"
	CodeRecoveryGone     = "recovery_gone"
)

// CodeQuotaWaiting 表示工作线程还在等额度，自动消息未受理，原来的派发和恢复登记不变。
const CodeQuotaWaiting = "quota_waiting"

// StopWaitingRecovery 只撤掉主人眼前还没写出的那一轮，不把旧卡当作对当前回合的停止。
func (s *Service) StopWaitingRecovery(ctx context.Context, id string, req apigen.StopThreadRecoveryRequest) error {
	if !s.RecoveryEnabled() {
		return ErrNotFound
	}
	t, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.StopWaitingRecovery(ctx, db.StopWaitingRecoveryParams{ThreadID: id, ID: req.ID, Revision: req.Revision})
		if err != nil {
			return err
		}
		if n == 0 {
			current, err := q.GetThreadRecovery(ctx, id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return errf(CodeRecoveryGone, CodeRecoveryGone)
			case err != nil:
				return err
			case current.ID != req.ID:
				return errf(CodeRecoveryReplaced, CodeRecoveryReplaced)
			case current.DueAt == nil:
				return errf(CodeRecoveryGone, CodeRecoveryGone)
			case current.SentAt != nil:
				return errf(CodeRecoverySent, CodeRecoverySent)
			default:
				return errf(CodeRecoveryChanged, CodeRecoveryChanged)
			}
		}
		return t.cancelWaitingResult(ctx, q)
	})
	if err != nil {
		return err
	}
	s.publish(ctx, id)
	return nil
}

// 和 web/src/lib/recovery-commands.json 的契约用例一起维护。先判整轮停止；子任务停止不影响主会话。
func replacesRecovery(typ string) bool {
	switch typ {
	case "oryn_select_model", "set_model", "cycle_model", "set_model_role", "apply_model_preset", "clear_model_preset", "set_thinking_level", "cycle_thinking_level",
		"switch_leaf", "navigate_tree", "clear_context", "fresh", "shake_context":
		return true
	}
	return messageCommands[typ] || ownerTurnCommands[typ]
}

func quotaWaiting(r db.ThreadRecovery, now int64) error {
	when := "还没定"
	if r.ResumeAt != nil && *r.ResumeAt > now {
		when = time.UnixMilli(*r.ResumeAt).UTC().Format(time.RFC3339)
	}
	return errf(CodeQuotaWaiting, "线程正在等额度，消息未受理。预计接着做的时间："+when)
}

// 受理边界：同步检查已通过，尚未排队或写出。自动输入不能抢占；主人取代这一代等待。
// 一条消息从附件占位转到命令队列时不再做第二次，以免撤掉后来登记的新一轮。
func (s *Service) admitRecoveryLocked(ctx context.Context, t *thread, p *pendingCmd, q *db.Queries) error {
	if p == nil || !p.checkRecovery {
		return nil
	}
	p.checkRecovery = false
	if t.archivedAt != nil {
		// 已归档的卡不再受理任何主动操作。
		return errf("archived", "thread is archived")
	}
	r, err := q.GetRecoveryCard(ctx, t.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.origin != originUser {
		if r.DueAt != nil {
			return quotaWaiting(r, s.now())
		}
		return nil
	}
	if r.Reason == "owner_took_over" {
		return nil
	}
	if err := s.cancelRecoveryLocked(ctx, t, q, false); err != nil {
		return err
	}
	p.tookOver = true
	return nil
}

// 主人点停先撤等待，再按原有回合或确认票核对。旧设备没有标识时，只允许绑定眼前
// 这一轮接续的可核实标识，不能替普通停止猜回合，也不把过时的停止转给新回合。
func (s *Service) stopRecoveryLocked(ctx context.Context, t *thread, typ string, turn *string, ticket string) (bool, error) {
	r, err := s.st.Reader().GetThreadRecovery(ctx, t.id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if r.DueAt == nil {
		return false, nil
	}
	if err := s.cancelRecoveryLocked(ctx, t, s.st.Q, typ != "abort_and_prompt"); err != nil {
		return false, err
	}
	s.publish(ctx, t.id)
	if *turn != "" || ticket != "" || typ == "abort_and_prompt" {
		return false, nil
	}
	if t.turn.id == "" && !t.live.working && t.state != StateWorking && r.SentAt == nil {
		return true, nil
	}
	if typ != cmdAbortRetry && t.turn.core && t.turn.id != "" {
		*turn = t.turn.id
	}
	return false, nil
}

// 控制面内部推送没有 HTTP 主体；有主体的 REST 调用只向主人返回反代提供的展示文字。
func (s *Service) showRecovery(ctx context.Context) bool {
	if !s.RecoveryEnabled() {
		return false
	}
	p, ok := auth.FromContext(ctx)
	return !ok || p.Kind == auth.KindDevice || p.Kind == auth.KindWeb && !p.Recovery
}

func recoverySummary(r db.ThreadRecovery) *apigen.ThreadRecovery {
	// 失败消息可以早于 Core 的内部退避和最终回复。尚未核实的候选不对外发布。
	if r.Reason == "model_error" || r.Phase == "checking" && r.CheckAt == nil {
		return nil
	}
	if r.WakeReason != nil && r.Phase == "waiting" && r.DueAt != nil {
		r.Reason = "wake_failed"
	}
	v := &apigen.ThreadRecovery{ID: r.ID, EntryID: r.EntryID, Revision: r.Revision, Phase: apigen.ThreadRecoveryPhase(r.Phase), Reason: r.Reason,
		Provider: r.Provider, Model: r.Model, Role: r.Role, Since: r.Since, ResumeAt: r.ResumeAt, CheckAt: r.CheckAt,
		Attempt: int(r.Attempt), MaxAttempts: recoveryLimit, WakeAttempts: int(r.WakeAttempts), WakeReason: r.WakeReason}
	if r.WindowLabel != nil {
		v.Window = &apigen.QuotaStatusWindow{Label: *r.WindowLabel, WindowMs: r.WindowMs, Scope: r.WindowScope}
		v.GroupID = new(ids.Hash(fmt.Sprintf("%s\x00%d\x00%s", r.Provider, deref(r.WindowMs), deref(r.WindowScope))))
	}
	switch {
	case r.Reason == "owner_took_over":
		v.Actions = []apigen.ThreadRecoveryActions{}
	case r.Reason == "disabled" || r.Reason == "workspace_saved":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryContinue, apigen.RecoveryChangeRole}
	case r.Reason == "model_waking" || r.Reason == "model_switching" || (r.Reason == "model_selected" || r.Reason == "manual_retry" || r.Reason == "manual_continue") && r.SentAt == nil:
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryStopWaiting}
	case r.SentAt != nil && v.Phase == apigen.RecoveryResuming:
		v.Actions = []apigen.ThreadRecoveryActions{}
	case v.Phase == apigen.RecoveryResuming || v.Phase == apigen.RecoveryWaiting && r.Reason == "wake_failed":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryStopWaiting}
		if r.Reason == "wake_failed" {
			v.CheckAt = r.DueAt
		}
	case v.Phase != apigen.RecoveryStopped:
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryStopWaiting, apigen.RecoveryChangeRole}
	case r.Reason == "login_ready" || r.Reason == "login_dismissed":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryContinue, apigen.RecoveryChangeRole}
	case r.Reason == "signed_out":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryLogin, apigen.RecoveryChangeRole}
	case r.Reason == "budget":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryViewBudget}
	case r.Reason == "wake_failed" || r.Reason == "workspace_changed" || r.Reason == "manual_stop":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryViewEnvironment}
	case r.Reason == "unsafe_retry":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryViewPrevious, apigen.RecoveryRetry}
	case r.Reason == "delivery_unknown":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryRetry}
	case r.Reason == "archived":
		v.Actions = []apigen.ThreadRecoveryActions{}
	case r.Reason == "unreadable":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoverySettings, apigen.RecoveryChangeRole}
	case r.Reason == "weekly" || r.Reason == "too_late":
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryChangeRole, apigen.RecoveryWait}
	default:
		v.Actions = []apigen.ThreadRecoveryActions{apigen.RecoveryChangeRole, apigen.RecoveryRetry}
	}
	return v
}

type retryTail int

const (
	retryUnknown retryTail = iota
	retrySafe
	retryNeedsNoReplay
)

// 登记不依赖当时的进程。到点后重新核对父链，并且只信即将接收命令的进程的 get_state。
func recoveryRetry(ctx context.Context, q *db.Queries, r db.ThreadRecovery, state json.RawMessage) (json.RawMessage, error) {
	var caps map[string]json.RawMessage
	if json.Unmarshal(state, &caps) != nil || caps == nil {
		return nil, nil
	}
	tail, err := recoveryTail(ctx, q, r)
	if err != nil || tail == retryUnknown {
		return nil, err
	}
	if string(caps["supportsRetryWithoutToolReplay"]) == "true" {
		return json.RawMessage(`{"type":"retry","replayTools":false}`), nil
	}
	if tail == retrySafe {
		return json.RawMessage(`{"type":"retry"}`), nil
	}
	return nil, nil
}

// 只顺着主文件的父链读，限制损坏记录的开销。失败工具仍须配对完整，不能靠新版能力绕过缺失记录。
func recoveryTail(ctx context.Context, q *db.Queries, r db.ThreadRecovery) (retryTail, error) {
	if rebuilding, err := q.MainResending(ctx, r.ThreadID); err != nil || rebuilding {
		return retryUnknown, err
	}
	cursor, err := q.GetThreadEntryCursor(ctx, r.ThreadID)
	if err != nil {
		return retryUnknown, err
	}
	id := deref(cursor.LeafEntryID)
	found := false
	results := make(map[string]bool)
	tail := retrySafe
	for range 128 {
		if id == "" {
			return retryUnknown, nil
		}
		e, err := q.GetEntry(ctx, db.GetEntryParams{ThreadID: r.ThreadID, File: r.File, EntryID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return retryUnknown, nil
		}
		if err != nil || e.Stale {
			return retryUnknown, err
		}
		id = deref(e.ParentID)
		var line recoveryEntry
		if json.Unmarshal(e.Payload, &line) != nil {
			return retryUnknown, nil
		}
		switch line.kind(e.Type) {
		case tailSkip:
			continue
		case tailContext:
			// 压缩和分支摘要可能保留前面的工具批次，不能当作新的用户输入。
			tail = retryNeedsNoReplay
			continue
		case tailStop:
			return retryUnknown, nil
		case tailUser:
			if found && len(results) == 0 {
				return tail, nil
			}
			return retryUnknown, nil
		}
		m := line.Message
		if !found {
			if e.EntryID != r.EntryID || m.Role != "assistant" || m.StopReason != "error" {
				return retryUnknown, nil
			}
			found = true
			continue
		}
		switch m.Role {
		case "toolResult":
			if m.IsError == nil || m.ToolCallID == "" || results[m.ToolCallID] {
				return retryUnknown, nil
			}
			if *m.IsError {
				tail = retryNeedsNoReplay
			}
			results[m.ToolCallID] = true
			continue
		case "assistant":
			// 多次失败可能在同一个工具批次后留下连续的失败边界。
			if len(results) == 0 && m.StopReason == "error" {
				continue
			}
			var blocks []struct{ Type, ID string }
			if len(results) == 0 || json.Unmarshal(m.Content, &blocks) != nil {
				return retryUnknown, nil
			}
			for _, b := range blocks {
				if b.Type != "toolCall" {
					continue
				}
				if !results[b.ID] {
					return retryUnknown, nil
				}
				delete(results, b.ID)
			}
			if len(results) == 0 {
				return tail, nil
			}
		}
		return retryUnknown, nil
	}
	return retryUnknown, nil
}
