package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	CodeModelUnavailable  = "model_unavailable"
	CodeModelSwitchFailed = "model_switch_failed"
	CodeModelStartFailed  = "model_start_failed"
)

func (s *Service) signalRecovery() {
	select {
	case s.recoveryWake <- struct{}{}:
	default:
	}
}

// 只有卡片专属接口能把换模型与启动合为一次请求。原始命令里的任何字段都没有这个权限。
// 受理时持有线程锁；先让旧版本失效，选择回执只认新登记号，任何后来接管均能撤销它。
func (s *Service) reserveCardAction(ctx context.Context, id string, token *apigen.StopThreadRecoveryRequest, target *apigen.RecoveryRoleRequest) error {
	newID := ids.New("rec")
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		r, err := q.GetRecoveryCard(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errf(CodeRecoveryGone, CodeRecoveryGone)
		case err != nil:
			return err
		case r.ID != token.ID:
			return errf(CodeRecoveryReplaced, CodeRecoveryReplaced)
		case r.SentAt != nil && r.Phase == "resuming":
			return errf(CodeRecoverySent, CodeRecoverySent)
		case r.Revision != token.Revision:
			return errf(CodeRecoveryChanged, CodeRecoveryChanged)
		}
		action := apigen.RecoveryRetry
		if target != nil {
			action = apigen.RecoveryChangeRole
		}
		card := recoverySummary(r)
		if card == nil || !slices.Contains(card.Actions, action) {
			return errf(CodeRecoveryGone, CodeRecoveryGone)
		}
		now := s.now()
		reason := "manual_retry"
		if target != nil {
			reason = "model_waking"
			r.Role = target.Role
			if target.Role == nil {
				r.Provider, r.Model = deref(target.Provider), deref(target.ModelID)
			}
		}
		n, err := q.BeginRecoveryAction(ctx, db.BeginRecoveryActionParams{ThreadID: id, ID: r.ID, Revision: r.Revision, NewID: newID, Reason: reason, Now: now, Deadline: &now, Provider: r.Provider, Model: r.Model, Role: r.Role})
		if err != nil {
			return err
		}
		if n == 0 {
			return errf(CodeRecoveryChanged, CodeRecoveryChanged)
		}
		return nil
	})
	if err == nil {
		token.ID = newID
		token.Revision++
		s.publish(ctx, id)
	}
	return err
}

func (s *Service) RetryRecovery(ctx context.Context, id string, token apigen.StopThreadRecoveryRequest) error {
	if !s.RecoveryEnabled() {
		return ErrNotFound
	}
	t, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.archivedAt != nil {
		return errf(CodeRecoveryGone, CodeRecoveryGone)
	}
	if err = s.reserveCardAction(ctx, id, &token, nil); err != nil {
		return err
	}
	s.signalRecovery()
	return nil
}

// SelectRecoveryRole 通过 Core 的原命令切换并记录来源。没有成功响应时不发 retry，超时后的迟到响应无效。
func (s *Service) SelectRecoveryRole(ctx context.Context, id string, in apigen.RecoveryRoleRequest) error {
	if !s.RecoveryEnabled() {
		return ErrNotFound
	}
	t, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.archivedAt != nil {
		t.mu.Unlock()
		return errf(CodeRecoveryGone, CodeRecoveryGone)
	}
	token := apigen.StopThreadRecoveryRequest{ID: in.ID, Revision: in.Revision}
	if err = s.reserveCardAction(ctx, id, &token, &in); err != nil {
		t.mu.Unlock()
		return err
	}
	// 就绪时直接推进到选择中，不给调度器在两次加锁之间抢走同一请求的机会。
	return s.selectAndUnlock(ctx, t, token, in.Role, deref(in.Provider), deref(in.ModelID))
}

// 冷启动和工作区还原不占用模型命令超时。真正写入前再核对一遍代次；停止后的旧回执不能启动重试。
func (s *Service) selectAndUnlock(ctx context.Context, t *thread, token apigen.StopThreadRecoveryRequest, role *string, provider, model string) error {
	id := t.id
	if !t.agentReady() || t.stopping || s.orbState(t.orbID) != orbStateReady {
		t.mu.Unlock()
		s.signalRecovery()
		return nil
	}
	deadline := s.now() + s.cfg.CallTimeout.Milliseconds()
	n, err := s.st.Q.StartRecoverySelection(ctx, db.StartRecoverySelectionParams{ThreadID: id, ID: token.ID, Revision: token.Revision, Deadline: &deadline})
	if err != nil || n == 0 {
		t.mu.Unlock()
		if err != nil {
			return err
		}
		return errf(CodeRecoveryChanged, CodeRecoveryChanged)
	}
	token.Revision++
	cmd := s.newCmdID()
	frame := map[string]string{"id": cmd, "type": "oryn_select_model"}
	if role != nil {
		frame["role"] = *role
	} else {
		frame["provider"], frame["modelId"] = provider, model
	}
	line, _ := json.Marshal(frame)
	ch := make(chan json.RawMessage, 1)
	t.pending[cmd] = &pendingCmd{cmdType: "oryn_select_model", id: cmd, internal: ch, origin: originUser}
	s.dispatchLocked(t, line)
	s.publish(s.ctx, id)
	t.mu.Unlock()
	_, data, callErr := s.awaitCall(ctx, t, cmd, "oryn_select_model", ch)
	var selected struct {
		Model    apigen.ModelRef
		Role     *string
		Baseline bool
	}
	if callErr != nil || json.Unmarshal(data, &selected) != nil || selected.Baseline || selected.Model.ID == "" || selected.Model.Provider == "" {
		reason := CodeModelSwitchFailed
		var te *Error
		if errors.As(callErr, &te) && te.Code == "agent_error" {
			reason = CodeModelUnavailable
		}
		n, e := s.st.Q.StopThreadRecovery(s.ctx, db.StopThreadRecoveryParams{ThreadID: id, ID: token.ID, Revision: token.Revision, Reason: reason})
		if e != nil {
			return e
		}
		if n > 0 {
			s.publishParent(s.ctx, id)
		}
		return errf(reason, reason)
	}
	n, err = s.st.Q.ResumeSelectedModel(s.ctx, db.ResumeSelectedModelParams{ThreadID: id, ID: token.ID, Model: selected.Model.ID, Provider: selected.Model.Provider, Role: selected.Role, Now: new(s.now())})
	if err != nil {
		return errf(CodeModelStartFailed, CodeModelStartFailed)
	}
	if n == 0 {
		return errf(CodeRecoveryChanged, CodeRecoveryChanged)
	}
	s.publishParent(s.ctx, id)
	s.signalRecovery()
	return nil
}
