package orbs

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// makeRoom 在 provider 没有名额启动 orb 时停掉它上面冻结最久的一台：冻结的 orb 仍占着内存，本来到 stop_after_frozen 也会停机，
// 主人回来时照常唤醒。已有 orb 正在停机时先等它，不多停。返回 false = 没有冻结的可停，名额都被在用的 orb 占着；或者这次启动
// 不值得为它停掉别人：orb 已经在删除或停机，或只是给预热池补位、预先构建。
func (s *Service) makeRoom(ctx context.Context, job db.Job) bool {
	s.roomMu.Lock()
	defer s.roomMu.Unlock()
	if job.OrbID == nil {
		return false
	}
	asker, err := s.Get(ctx, *job.OrbID)
	if err != nil {
		slog.Warn("腾名额失败", "err", err)
		return false
	}
	switch asker.State {
	case StateRequested, StateSpawning, StateWaking:
	default:
		return false
	}
	if p := derefStr(asker.PoolState); p == PoolWarming || p == PoolPrebuild {
		return false
	}
	rq := s.st.Reader()
	live, err := rq.ListLiveOrbs(ctx)
	if err != nil {
		slog.Warn("腾名额失败", "err", err)
		return false
	}
	live = slices.DeleteFunc(live, func(o db.Orb) bool { return o.ProviderID != job.ProviderID })
	if slices.ContainsFunc(live, func(o db.Orb) bool { return o.State == StateStopping }) {
		return true
	}
	frozen, err := rq.ListIdleOrbCandidates(ctx, StateFrozen)
	if err != nil {
		slog.Warn("腾名额失败", "err", err)
		return false
	}
	busy, err := s.busyOrbIDs(ctx)
	if err != nil {
		slog.Warn("腾名额失败", "err", err)
		return false
	}
	slices.SortStableFunc(frozen, func(a, b db.ListIdleOrbCandidatesRow) int { return cmp.Compare(a.StateChangedAt, b.StateChangedAt) })
	for _, c := range frozen {
		if busy[c.ID] || !slices.ContainsFunc(live, func(o db.Orb) bool { return o.ID == c.ID }) {
			continue
		}
		var ch *change
		var serr error
		s.tryQuiesce(c.ID, func() bool {
			ch, serr = s.stopTx(ctx, c.ID, StateFrozen, "making room", nil)
			return serr == nil && ch != nil
		})
		if serr != nil {
			slog.Warn("腾名额时停机失败", "orb", c.ID, "err", serr)
		}
		if ch != nil {
			slog.Info("名额不够，停掉冻结最久的 orb", "orb", c.ID, "for", asker.ID)
			s.afterStop(ch)
			return true
		}
	}
	return false
}

// retryDelete 重新删除一台删除失败的 orb：早先的版本试三次就放弃，机器一直留在宿主机上。只认最近一次变化是
// deleting → failed 的，之后又用起来的不算；仍有线程的也不删。两条都在进入 deleting 的事务里复核。
func (s *Service) retryDelete(ctx context.Context, orb db.Orb) error {
	ev, err := s.st.Reader().GetLatestOrbStateChange(ctx, orb.ID)
	if err != nil || ev.FromState != StateDeleting || ev.ToState != StateFailed {
		return err
	}
	_, err = s.DeleteIf(ctx, orb.ID, func(q *db.Queries) (bool, error) {
		last, err := q.GetLatestOrbStateChange(ctx, orb.ID)
		if err != nil || last.ID != ev.ID {
			return false, err
		}
		n, err := q.CountOtherThreadsByOrb(ctx, db.CountOtherThreadsByOrbParams{OrbID: orb.ID})
		return n == 0, err
	})
	return err
}
