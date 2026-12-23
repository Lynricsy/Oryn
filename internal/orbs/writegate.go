package orbs

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// writeHoldWait 是写入口关着时一次写入至多等多久。
const writeHoldWait = 25 * time.Second

// writeGate 是一台 orb 的写入口：主人改动 orb 内容的请求从判定可用之前到拿到应答都算「在途」（n），保存工作区的一方在
// 没有在途写入时才能关上它（closed），之后再删除 orb。于是返回成功的写入要么在关上之前完成（已让回收取消），要么在
// 重新打开之后按 orb 那时的状态重新判定。只在内存里：控制面重启时在途请求与进行中的回收一并中断。
type writeGate struct {
	n int
	// closed 非 nil = 已关上；重新打开时 close 它，唤醒等着的写入。
	closed chan struct{}
}

// SetReclaimCanceler 设置取消闲置回收的钩子（线程服务的 CancelReclaim：取消后补启动 agent）；须在服务对外可用之前调用。
func (s *Service) SetReclaimCanceler(fn func(ctx context.Context, orbID string)) {
	s.cancelReclaim = fn
}

// CancelReclaim 在主人使用 orb 时取消它正在进行的闲置回收；没有回收在跑时只是一次内存查找。
func (s *Service) CancelReclaim(ctx context.Context, orbID string) {
	if s.cancelReclaim != nil {
		s.cancelReclaim(ctx, orbID)
	}
}

// BeginWrite 登记一次主人对 orb 内容的改动：取消正在进行的闲置回收；写入口关着时先等它打开，超过 writeHoldWait 返回
// ErrOrbNotReady（没有写入）。须在判定 orb 可用之前调用，拿到 orbd 的应答（或放弃）之后调用 done。
func (s *Service) BeginWrite(ctx context.Context, orbID string) (done func(), err error) {
	var timeout <-chan time.Time
	for {
		s.gateMu.Lock()
		g := s.gates[orbID]
		if g == nil {
			g = &writeGate{}
			s.gates[orbID] = g
		}
		held := g.closed
		if held == nil {
			g.n++
			s.gateMu.Unlock()
			break
		}
		s.gateMu.Unlock()
		if timeout == nil {
			t := time.NewTimer(writeHoldWait)
			defer t.Stop()
			timeout = t.C
		}
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout:
			return nil, fmt.Errorf("%w: the workspace of orb %s is being moved; nothing was written", ErrOrbNotReady, orbID)
		}
	}
	s.CancelReclaim(ctx, orbID)
	return sync.OnceFunc(func() {
		s.gateMu.Lock()
		defer s.gateMu.Unlock()
		g := s.gates[orbID]
		if g.n--; g.n == 0 && g.closed == nil {
			delete(s.gates, orbID)
		}
	}), nil
}

// Writing 报告 orb 是否有在途写入。
func (s *Service) Writing(orbID string) bool {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	g := s.gates[orbID]
	return g != nil && g.n > 0
}

// CloseWrites 在 orb 没有在途写入时关上写入口并返回 true；之后的写入等到 OpenWrites。
func (s *Service) CloseWrites(orbID string) bool {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	g := s.gates[orbID]
	if g == nil {
		g = &writeGate{}
		s.gates[orbID] = g
	}
	if g.n > 0 {
		return false
	}
	if g.closed == nil {
		g.closed = make(chan struct{})
	}
	return true
}

// OpenWrites 重新打开写入口。
func (s *Service) OpenWrites(orbID string) {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	g := s.gates[orbID]
	if g == nil || g.closed == nil {
		return
	}
	close(g.closed)
	delete(s.gates, orbID)
}
