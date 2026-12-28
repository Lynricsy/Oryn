package orbs

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// defaultLinkGrace 是有人在等时，link 断开多久就重新拉起。orbd 断线后至多隔 15 秒重连一次（orbdrt 的 backoffMax），短于它会把
// 正常的重连当成机器没了。
const defaultLinkGrace = 20 * time.Second

// selfManaged 报告 orb 的生死不归这里的拉起管：runner 自己接入，沙箱、box、协调 orb 各有编排方。
func selfManaged(o db.Orb) bool {
	return IsRunner(o) || IsSandbox(o) || o.Box != 0 || o.Coordinator
}

// linkDownSinceLocked 返回 orb 没有 link 的起点：上一条断开的时刻；本进程里还没连上过时为本进程启动的时刻。调用方持有 s.mu。
func (s *Service) linkDownSinceLocked(orbID string) time.Time {
	if at, ok := s.linkDown[orbID]; ok {
		return at
	}
	return s.startedAt
}

// ApplyLink 给 ready 却没有 link 的 orb 补上断开的时刻，界面据此不再显示「就绪」。
func (s *Service) ApplyLink(v *apigen.Orb) {
	if v.State != apigen.OrbStateReady || v.Kind != nil && *v.Kind == apigen.OrbKindRunner ||
		v.Coordinator != nil && *v.Coordinator || v.Sandbox != nil && *v.Sandbox || s.Connected(v.ID) {
		return
	}
	s.mu.Lock()
	at := s.linkDownSinceLocked(v.ID).UnixMilli()
	s.mu.Unlock()
	v.LinkDownAt = &at
}

// inUse 报告 orb 上是否有线程正在跑、在等主人作答、在等环境就绪，或有消息还没送到。
func (s *Service) inUse(ctx context.Context, orbID string) bool {
	rows, err := s.st.Reader().ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		slog.Warn("读取 orb 上的线程失败", "orb", orbID, "err", err)
		return false
	}
	sending, err := s.st.Reader().ListThreadsWithOpenSends(ctx)
	if err != nil {
		slog.Warn("读取没送到的消息失败", "orb", orbID, "err", err)
	}
	return slices.ContainsFunc(rows, func(t db.Thread) bool {
		return t.ArchivedAt == nil && (t.State == "working" || t.State == "awaiting_input" || t.State == "provisioning" || slices.Contains(sending, t.ID))
	})
}

// reviveSoon 在有人等着用这台断了线的 orb 时调用：断开满 linkGrace 仍没连上就重新拉起，不等 reviveUnlinked 的 ConnectTimeout。
func (s *Service) reviveSoon(orbID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviveInLocked(orbID, s.linkGrace-s.now().Sub(s.linkDownSinceLocked(orbID)))
}

// reviveInLocked 排定一次检查，每台 orb 同时至多一个。调用方持有 s.mu。
func (s *Service) reviveInLocked(orbID string, wait time.Duration) {
	if s.closed || s.revives[orbID] != nil {
		return
	}
	s.revives[orbID] = time.AfterFunc(max(wait, 0), func() { s.reviveIfLost(context.Background(), orbID) })
}

// reviveIfLost 重新拉起断线满 linkGrace 的 orb。ready 的直接拉起；准备途中掉线的只自动重来一次，再掉线就等 connect 超时报错，
// 免得一直起不来的环境反复重试。准备途中还没有启动过 agent，重来不会重复执行任何东西。
func (s *Service) reviveIfLost(ctx context.Context, orbID string) {
	s.mu.Lock()
	delete(s.revives, orbID)
	left := s.linkGrace - s.now().Sub(s.linkDownSinceLocked(orbID))
	if l := s.links[orbID]; l != nil && l.helloSeen() || s.respawning[orbID] {
		s.mu.Unlock()
		return
	}
	if left > 0 { // 期间连上又断开过
		s.reviveInLocked(orbID, left)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	orb, err := s.Get(ctx, orbID)
	if err != nil || selfManaged(orb) || orb.State != StateReady && orb.State != StateConnecting {
		return
	}
	busy, err := s.busyOrbIDs(ctx)
	if err != nil {
		slog.Warn("重新拉起断线的 orb 前读取占用失败", "orb", orbID, "err", err)
		return
	}
	pending, err := s.st.Reader().ListUnfinishedJobsByOrb(ctx, &orbID)
	if err != nil {
		slog.Warn("重新拉起断线的 orb 前读取任务失败", "orb", orbID, "err", err)
		return
	}
	if busy[orbID] || len(pending) > 0 {
		// 搬迁、快照等操作本身会让 link 断开：等它们结束
		s.mu.Lock()
		s.reviveInLocked(orbID, s.linkGrace)
		s.mu.Unlock()
		return
	}
	if orb.State == StateReady {
		slog.Warn("有人在等的 orb 断了线，重新拉起", "orb", orbID)
		err = s.Revive(ctx, orbID)
	} else {
		s.mu.Lock()
		again := s.prepRevived[orbID]
		s.prepRevived[orbID] = true
		s.mu.Unlock()
		if again {
			return
		}
		slog.Warn("orb 在准备途中断了线，自动重来一次", "orb", orbID)
		var moved bool
		if moved, err = s.respawn(ctx, orbID, StateConnecting); !moved { // 刚好连回来了：那一次机会留着
			s.mu.Lock()
			delete(s.prepRevived, orbID)
			s.mu.Unlock()
		}
	}
	if err != nil {
		slog.Warn("重新拉起断线的 orb 失败", "orb", orbID, "err", err)
	}
}

// unlinked 是一台 ready orb 被观察到没有 link 的起点。
type unlinked struct {
	since time.Time
	// gen 是起算时该 orb 最近一条 link 的代（linkUps；0 = 本进程里还没连上过）。
	gen uint64
}

// reviveUnlinked 把 ready 却持续没有 link 的 orb 重新拉起（Revive：ready → waking 并入队 spawn）。
//
// orbd 断线后会自己重连，控制面重启后也是由 orbd 来连，所以 link 断开时 orb 留在 ready。但容器或 VM 已经不在时
// （宿主重启、容器退出、OOM）没有人来连：orb 停在 ready，回合中途的线程停在 working；空闲闸门因回合没结束不冻结它，
// Wake 对 ready 无操作，于是永远卡住。这里从首次观察到没有 link 时起算（控制面重启后内存为空，从启动后的第一轮起算），
// 超过 ConnectTimeout 仍没有 link 就拉起；两轮之间连上又断开过（link 代变了）则重新起算。之后走现成的
// spawn → connecting → hello → resuming → ready；新 agent 进程起来时线程按「旧进程没报 exited 就换了进程」结算掉中断的回合。
//
// 这里管没人在用的 orb；有人在等的由 reviveSoon 更早拉起。
//
// 不在此列：runner（自己接入，另有离线计时器）、沙箱（生命周期归 sandboxes）、box（boxes 对账按闸门 Revive）、
// 协调 orb（协调宿主管理）。在途搬迁 / 维护中、或有未完成任务的 orb 重新计时：这些操作（如快照停机）本身会让 link 暂时断开。
// 只在 Run 的循环里调用。
func (s *Service) reviveUnlinked(ctx context.Context) {
	rq := s.st.Reader()
	ready, err := rq.ListOrbsByState(ctx, StateReady)
	if err != nil {
		slog.Warn("无 link 巡检读取 ready orb 失败", "err", err)
		return
	}
	busy, err := s.busyOrbIDs(ctx)
	if err != nil {
		slog.Warn("无 link 巡检失败", "err", err)
		return
	}
	now := s.now()
	next := make(map[string]unlinked, len(s.unlinkedSince))
	for _, o := range ready {
		if selfManaged(o) || busy[o.ID] || s.Connected(o.ID) {
			continue
		}
		pending, err := rq.ListUnfinishedJobsByOrb(ctx, &o.ID)
		if err != nil {
			slog.Warn("无 link 巡检读取未完成任务失败", "orb", o.ID, "err", err)
			continue
		}
		if len(pending) > 0 {
			continue
		}
		s.mu.Lock()
		gen := s.linkUps[o.ID]
		s.mu.Unlock()
		first, seen := s.unlinkedSince[o.ID]
		if !seen || first.gen != gen {
			first = unlinked{since: now, gen: gen}
		}
		if now.Sub(first.since) < s.cfg.ConnectTimeout || s.Connected(o.ID) {
			// 读任务期间可能刚连上：不拉起（下一轮按 link 代重新起算）
			next[o.ID] = first
			continue
		}
		slog.Warn("orb ready 却一直没有 link，重新拉起", "orb", o.ID, "since", first.since)
		if err := s.Revive(ctx, o.ID); err != nil {
			slog.Warn("重新拉起无 link 的 orb 失败", "orb", o.ID, "err", err)
		}
	}
	s.unlinkedSince = next
}
