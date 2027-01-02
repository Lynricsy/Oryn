package threads

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type recoveryWait struct {
	id       string
	revision int64
	cancel   context.CancelFunc
}

// 启动环境用工作区准备期限，只有真正发出的 Core 命令才开始计算 CallTimeout。
// 已收起时，恢复登记和创建还原操作在同一写事务内核对，改绑后改用新 orb 再验一次。
func (w *recoveryWorker) wake(ctx context.Context, t *thread, r db.ThreadRecovery, orb string) (string, error) {
	s := w.s
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	waiter := &recoveryWait{r.ID, r.Revision, cancel}
	s.recoveryWaits.Store(t.id, waiter)
	defer s.recoveryWaits.CompareAndDelete(t.id, waiter)
	var why string
	var archive, op string
	check := func(q *db.Queries) error {
		if t.recoveryHolds.Load() != 0 || wait.Err() != nil || w.now() < deref(r.ResumeAt) {
			return errRecoveryMoved
		}
		if archive != "" && orb == "" {
			row, e := q.GetThread(wait, t.id)
			if e != nil {
				return e
			}
			if deref(row.WorkspaceArchiveID) != archive || row.OrbID != nil {
				why = "workspace_changed"
				return errRecoveryMoved
			}
		}
		var e error
		why, e = recoveryAllowed(wait, q, r, orb)
		if why != "" {
			return errRecoveryMoved
		}
		return e
	}
	restore := orb == ""
	var err error
	if restore {
		th, e := s.st.Reader().GetThread(wait, t.id)
		if e != nil {
			return "", e
		}
		if th.OrbID != nil {
			return "", w.later(ctx, r, recoveryTick)
		}
		if s.wsa == nil || th.WorkspaceArchiveID == nil {
			return "", w.failedWake(ctx, r, "workspace_unavailable", true)
		}
		archive = *th.WorkspaceArchiveID
		a, e := s.wsa.Get(wait, archive)
		if e != nil || fsarchive.Complete(a.Manifest) != nil {
			return "", w.stop(ctx, r, "workspace_changed")
		}
		t.mu.Lock()
		s.markRestoringLocked(wait, t)
		t.mu.Unlock()
		op, err = s.startRestoreIf(wait, archive, "owner", check)
		if err != nil {
			t.mu.Lock()
			s.unmarkRestoringLocked(ctx, t)
			t.mu.Unlock()
		}
	} else {
		err = s.orbs.WakeIf(wait, orb, check)
	}
	switch {
	case wait.Err() != nil:
		return "", nil
	case why != "":
		return "", w.stop(ctx, r, why)
	case errors.Is(err, errRecoveryMoved):
		return "", nil
	case errors.Is(err, orbs.ErrBoxStopped):
		return "", w.stop(ctx, r, "manual_stop")
	case errors.Is(err, orbs.ErrOrbLost):
		return "", w.failedWake(ctx, r, "machine_lost", true)
	case errors.Is(err, orbs.ErrRunnerOffline):
		return "", w.failedWake(ctx, r, "runner_offline", false)
	case err != nil && restore:
		return "", w.failedWake(ctx, r, "restore_failed", true)
	case err != nil:
		return "", w.failedWake(ctx, r, "provider_offline", false)
	}
	if !restore && s.orbState(orb) == orbStateReady {
		s.scheduleStart(t.id)
	}
	err = s.waitReady(wait, t, s.cfg.ProvisionTimeout, restore)
	if wait.Err() != nil {
		return "", nil
	}
	if restore {
		t.mu.Lock()
		orb = t.orbID
		t.mu.Unlock()
	}
	if err != nil {
		if restore && orb == "" {
			return "", w.failedWake(ctx, r, "restore_failed", true)
		}
		if s.orbState(orb) == orbStateFailed {
			if detail, e := orbs.FailureReason(ctx, s.st.Reader(), orb); e == nil {
				cause, _ := classifyFailure(apigen.OrbFailed, detail)
				if cause == apigen.ImageMissing || cause == apigen.ImagePullDenied || cause == apigen.MachineLost {
					return "", w.failedWake(ctx, r, string(cause), true)
				}
			}
		}
		return "", w.failedWake(ctx, r, "wake_timeout", false)
	}
	if restore {
		move, e := s.st.Reader().GetSwapOp(ctx, op)
		if e != nil || deref(move.ArchiveID) != archive || move.Stage != SwapStageDone || deref(move.ToOrbID) != orb {
			return "", w.stop(ctx, r, "workspace_changed")
		}
	}
	if e := check(s.st.Reader()); e != nil {
		if errors.Is(e, errRecoveryMoved) {
			return "", nil
		}
		return "", e
	}
	return orb, nil
}

// 归档恢复不能只凭线程 ID：新进程必须打开原主文件，冲刷后的活动父链也必须仍到达原失败消息。
func (s *Service) sameRestoredSession(ctx context.Context, t *thread, r db.ThreadRecovery, state json.RawMessage) bool {
	var snapshot struct{ SessionFile string }
	if json.Unmarshal(state, &snapshot) != nil || !isMainFile(r.File) || path.Base(snapshot.SessionFile) != r.File {
		return false
	}
	// open_session 的 ~/ 在 orbd 展开成该环境的 HOME，控制面只核对展开后不变的线程目录。
	dir := path.Dir(snapshot.SessionFile)
	if dir != path.Clean(t.sessionDir) && !(strings.HasPrefix(t.sessionDir, "~/") && strings.HasSuffix(dir, t.sessionDir[1:])) {
		return false
	}
	tail, err := recoveryTail(ctx, s.st.Reader(), r)
	return err == nil && tail != retryUnknown
}
