package browserproxy

import "github.com/Lynricsy/Oryn/internal/nettunnel"

// orbTunnels 返回 orb 的隧道集合（没有就新建）：每台 orb 上限 max_tunnels_per_orb、空闲回收 tunnel_idle，
// 全部 orb 共用 max_tunnels 的额度。经代理的每条隧道在拨号之前从这里预留额度，不足即 tunnel_limit。
func (s *Service) orbTunnels(orbID string) *nettunnel.Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.sets[orbID]
	if set == nil {
		set = &nettunnel.Set{Max: s.cfg.Settings.MaxTunnelsPerOrb, Idle: s.cfg.Settings.TunnelIdle.D(), Budget: s.budget}
		s.sets[orbID] = set
	}
	return set
}

// closeOrbTunnels 关掉 orb 在控制面这边的全部隧道（出口改变时），之后的隧道进新的集合。
func (s *Service) closeOrbTunnels(orbID string) {
	s.mu.Lock()
	set := s.sets[orbID]
	delete(s.sets, orbID)
	s.mu.Unlock()
	if set != nil {
		set.Close()
	}
}
