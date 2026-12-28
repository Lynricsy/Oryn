package orbs

import (
	"context"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// SetBoxGate 注册 box 闸门（M23）：返回 false 时 Wake 不唤醒这台 box 的 orb（它被主人或时段停掉了）。
func (s *Service) SetBoxGate(fn func(orbID string) bool) {
	s.hmu.Lock()
	s.boxGate = fn
	s.hmu.Unlock()
}

// boxAllowed 报告闸门是否放行 orbID 的唤醒；没有闸门时放行。
func (s *Service) boxAllowed(orbID string) bool {
	s.hmu.RLock()
	fn := s.boxGate
	s.hmu.RUnlock()
	return fn == nil || fn(orbID)
}

// BoxStopped 报告 orbID 是不是一台被闸门挡住的 box（不是 box、没有闸门、读不到 orb 都是 false）。
func (s *Service) BoxStopped(ctx context.Context, orbID string) bool {
	s.hmu.RLock()
	fn := s.boxGate
	s.hmu.RUnlock()
	if fn == nil {
		return false
	}
	orb, err := s.st.Q.GetOrb(ctx, orbID)
	if err != nil || orb.Box == 0 {
		return false
	}
	return !fn(orbID)
}

// Revive 把 ready 却没有 link 的 orb 送回 waking 并入队 spawn（宿主重启、容器退出后的恢复）；状态已变或已经连着则无操作。
// 之后走现成的 spawn → connecting → hello → resuming → ready，orbd 在 resume 结尾拉起服务。
func (s *Service) Revive(ctx context.Context, orbID string) error {
	_, err := s.respawn(ctx, orbID, StateReady)
	return err
}

// respawn 把断了线的 orb 从 from 送回 waking 并入队 spawn，返回有没有拉起；状态已变或已经连着则无操作。先记进 respawning：新机器启动得慢不是又断了线，
// 连上之前 reviveIfLost 不再拉起第二次，一直连不上由 connect 超时处理。
//
// 连没连上在改状态的事务里再看一次：调用方判断断线之后还要读库，期间原来的机器可能自己连回来，也可能已经由另一次检查拉起并就绪
// （状态又是 from）。这时再拉起会换掉正连着的机器，打断上面的回合。
func (s *Service) respawn(ctx context.Context, orbID, from string) (bool, error) {
	s.mu.Lock()
	marked := s.respawning[orbID]
	s.respawning[orbID] = true
	s.mu.Unlock()
	ch, err := s.transitionTx(ctx, orbID, from, StateWaking, map[string]any{"reason": "link lost"}, transitionOpts{
		check: func(*db.Queries) (bool, error) { return !s.Connected(orbID), nil },
		then:  s.spawnIn,
	})
	s.publish(ch)
	if ch == nil && !marked { // 没有拉起（例如原来的机器刚连回来）：撤掉自己记的，之后真的掉线照常处理
		s.mu.Lock()
		delete(s.respawning, orbID)
		s.mu.Unlock()
	}
	return ch != nil, err
}
