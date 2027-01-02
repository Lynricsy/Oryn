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
func (s *Service) reserveCardAction(ctx context.Context, id string, token *apigen.StopThreadRecoveryRequest, action apigen.ThreadRecoveryActions) error {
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
		card := recoverySummary(r)
		if card == nil || !slices.Contains(card.Actions, action) {
			return errf(CodeRecoveryGone, CodeRecoveryGone)
		}
		now := s.now()
		deadline, reason := now, "manual_retry"
		if action == apigen.RecoveryChangeRole {
			reason = "model_switching"
			deadline += s.cfg.CallTimeout.Milliseconds()
		}
		n, err := q.BeginRecoveryAction(ctx, db.BeginRecoveryActionParams{ThreadID: id, ID: r.ID, Revision: r.Revision, NewID: newID, Reason: reason, Now: now, Deadline: &deadline})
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
	if err = s.reserveCardAction(ctx, id, &token, apigen.RecoveryRetry); err != nil {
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
	frame := map[string]string{"type": "oryn_select_model"}
	if in.Role != nil {
		frame["role"] = *in.Role
	} else {
		frame["provider"], frame["modelId"] = deref(in.Provider), deref(in.ModelID)
	}
	line, _ := json.Marshal(frame)
	token := apigen.StopThreadRecoveryRequest{ID: in.ID, Revision: in.Revision}
	_, data, callErr := s.callWith(ctx, t, line, &pendingCmd{origin: originUser, checkRecovery: true, selectRecovery: &token})
	if token.ID == in.ID {
		return callErr
	}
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
	n, err := s.st.Q.ResumeSelectedModel(s.ctx, db.ResumeSelectedModelParams{ThreadID: id, ID: token.ID, Model: selected.Model.ID, Provider: selected.Model.Provider, Role: selected.Role, Now: new(s.now())})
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
