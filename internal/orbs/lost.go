package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 机器不见了的 orb。就绪过的 orb 找不到机器时，provider 不新建空的，而是报告两种结论之一：
//
//   - 暂时查不到（orb_unavailable）：orb 停在 waking，同一条 spawn 任务隔一段时间再试（jobs.retryLater），机器回来后照常接上；
//   - 已经不在了（orb_lost）：orb 进入 failed 并记下 orbs.lost_at。此后 Wake 一律返回 ErrOrbLost，只有主人要求重新查找
//     （Recheck）才再问 provider 一次。机器真的起来之后才清除 lost_at。
//
// 两种情况都不动原来的机器，也不删 orb 的行。

// ErrOrbLost 表示 orb 的机器已经不在：不自动唤醒，等主人处理。它也是 ErrOrbNotReady，不关心原因的调用方照旧处理。
var ErrOrbLost = fmt.Errorf("%w: its machine is gone", ErrOrbNotReady)

// EventMissing 表示暂时查不到机器的原因有变化（From == To == 当前状态，只需推送 orb 更新）。
const EventMissing = "missing"

// 控制面自己给出的原因；其余由 provider 给出（internal/providerrt/ledger.go）。
const (
	missingProviderOutdated = "provider_outdated"
	missingProviderOffline  = "provider_offline"
	missingReplaced         = "replaced"
	missingUnknown          = "unknown"
)

// lostError 是控制面自己判定机器不在了时的错误文本，格式同 provider 给的。
func lostError(reason, detail string) string { return jobs.LostPrefix + reason + ": " + detail }

// Missing 返回机器不见了的 orb 的情况：nil = 没有这回事。
func Missing(ctx context.Context, q *db.Queries, o db.Orb) (*apigen.OrbMissing, error) {
	switch o.State {
	case StateFailed:
		if o.LostAt == nil {
			return nil, nil
		}
		return missingView(apigen.OrbMissingKindLost, *o.LostAt, derefStr(o.LostReason)), nil
	case StateRequested, StateSpawning, StateWaking:
	default:
		return nil, nil
	}
	pending, err := q.ListUnfinishedJobsByOrb(ctx, &o.ID)
	if err != nil {
		return nil, err
	}
	for _, j := range pending {
		if j.Op != jobs.OpSpawn {
			continue
		}
		if msg, ok := strings.CutPrefix(derefStr(j.Error), jobs.UnavailablePrefix); ok {
			return missingView(apigen.OrbMissingKindUnavailable, j.CreatedAt, msg), nil
		}
		if j.State != jobs.StateQueued {
			continue
		}
		ready, err := q.OrbMustExist(ctx, o.ID)
		if err != nil || !ready {
			return nil, err
		}
		p, err := q.GetProvider(ctx, o.ProviderID)
		if err != nil {
			return nil, err
		}
		if !jobs.ReportsMissing(p) {
			return missingView(apigen.OrbMissingKindUnavailable, j.CreatedAt, missingProviderOutdated+": "+p.Name), nil
		}
		if p.InstanceID == nil || p.LeaseUntil == nil || *p.LeaseUntil <= time.Now().UnixMilli() {
			return missingView(apigen.OrbMissingKindUnavailable, j.CreatedAt, missingProviderOffline+": "+p.Name), nil
		}
	}
	return nil, nil
}

func missingView(kind apigen.OrbMissingKind, since int64, msg string) *apigen.OrbMissing {
	reason, detail, ok := strings.Cut(msg, ": ")
	if !ok {
		reason, detail = missingUnknown, msg
	}
	return &apigen.OrbMissing{Kind: kind, Since: since, Reason: reason, Detail: detail}
}

// Recheck 是主人要求的唤醒：已经判定不在的 orb 再查一次，正在等下一次的马上再试。仍然只找原来的机器，不新建。
func (s *Service) Recheck(ctx context.Context, orbID string) error {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if orb.State == StateFailed && orb.LostAt != nil {
		if err := s.notSwapping(ctx, orbID); err != nil {
			return err
		}
		_, _, err := s.transitionThen(ctx, orbID, StateFailed, StateWaking, map[string]any{"reason": "recheck"}, s.spawnIn)
		return err
	}
	if orb.State == StateWaking {
		return s.jobs.RetryNow(ctx, orb.ProviderID, orbID)
	}
	return s.Wake(ctx, orbID)
}

// ErrNotMissing 表示 orb 的机器没有不见：不能放弃它。
var ErrNotMissing = errors.New("orbs: the machine of this orb is not missing")

// GiveUp 停止等待一台不见了的 orb：主人决定在新环境继续。暂时查不到的也进入 failed 并记下原因，不再自动重试；机器和它的
// 文件都不动，之后可以重新查找（Recheck）。已经判定不在的不变；机器已经回来时返回 ErrNotMissing。
func (s *Service) GiveUp(ctx context.Context, orbID string) error {
	for {
		orb, err := s.Get(ctx, orbID)
		if err != nil {
			return err
		}
		m, err := Missing(ctx, s.st.Q, orb)
		if err != nil {
			return err
		}
		if m == nil {
			return fmt.Errorf("%w: orb %s is %s", ErrNotMissing, orbID, orb.State)
		}
		if orb.State == StateFailed {
			return nil
		}
		msg := m.Reason + ": " + m.Detail
		ch, err := s.transitionTx(ctx, orbID, orb.State, StateFailed, map[string]any{"reason": jobs.LostPrefix + msg}, transitionOpts{lost: msg,
			then: func(t *txn) error {
				return t.q.CancelQueuedSpawns(t.ctx, db.CancelQueuedSpawnsParams{Reason: "the owner continued in a new environment", FinishedAt: &t.now, OrbID: &orbID})
			}})
		if err != nil {
			return err
		}
		if ch != nil {
			s.publish(ch)
			return nil
		}
	}
}

// lostReason 返回失败的任务里 provider 给出的「机器不在了」的原因；别的失败返回空。
func lostReason(job db.Job) string {
	if msg, ok := strings.CutPrefix(derefStr(job.Error), jobs.LostPrefix); ok {
		return msg
	}
	return ""
}

// onJobPutOff 在任务被放回去稍后再试时推送 orb：原因与已经等了多久在 Missing 里。
func (s *Service) onJobPutOff(ctx context.Context, job db.Job) {
	if job.OrbID == nil {
		return
	}
	orb, err := s.Get(ctx, *job.OrbID)
	if err != nil {
		slog.Warn("任务稍后再试，读取 orb 失败", "orb", *job.OrbID, "job", job.ID, "err", err)
		return
	}
	s.emitInfo(ctx, EventMissing, orb)
}

// watchMissing 推送原因刚有变化的 orb：provider 离线与上线不经过任务，没有别的事件会让页面更新。只在 Run 的循环里调用。
func (s *Service) watchMissing(ctx context.Context, live []db.Orb) {
	seen := map[string]string{}
	for _, o := range live {
		if IsRunner(o) || o.State != StateWaking && o.State != StateSpawning && o.State != StateRequested {
			continue
		}
		m, err := Missing(ctx, s.st.Reader(), o)
		if err != nil {
			slog.Warn("读取查不到机器的原因失败", "orb", o.ID, "err", err)
			continue
		}
		if m != nil {
			seen[o.ID] = m.Reason
		}
		if s.missingSeen[o.ID] != seen[o.ID] {
			s.emitInfo(ctx, EventMissing, o)
		}
	}
	s.missingSeen = seen
}

// foundIn 在机器起来的那个事务里清除丢失的记录，并记下抢救之后保留的原容器。
func foundIn(rescue *apigen.JobRescue) func(t *txn) error {
	return func(t *txn) error {
		var raw *string
		if rescue != nil {
			b, err := json.Marshal(rescue)
			if err != nil {
				return err
			}
			raw = new(string(b))
		}
		return t.q.MarkOrbFound(t.ctx, db.MarkOrbFoundParams{Rescue: raw, ID: t.orb.ID})
	}
}
