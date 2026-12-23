package orbs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// writeHoldWait 是写入口关着时一次写入至多等多久。
const writeHoldWait = 25 * time.Second

// ErrThreadNotOnOrb 表示线程不在请求指明的 orb 上。
var ErrThreadNotOnOrb = errors.New("orbs: thread is not on this orb")

// writeGate 是一台 orb 的写入口：主人改动 orb 内容的请求从判定可用之前到拿到应答都算「在途」（n），保存工作区的一方在
// 没有在途写入时才能关上它（closed），之后再删除 orb。于是返回成功的写入要么在关上之前完成（已让回收取消），要么在
// 重新打开之后按 orb 那时的状态重新判定。更换环境同理：拍快照（导出）之前关上，改绑或失败之后打开。
// 只在内存里：控制面重启时在途请求与进行中的回收一并中断，未结束的更换由 threads.StartSwaps 重新关上。
type writeGate struct {
	n int
	// closed 非 nil = 已关上；重新打开时 close 它，唤醒等着的写入。
	closed chan struct{}
	// moved 在 close(closed) 之前写好：orb 已被换下，等着的写入不能再落在它上面。
	moved bool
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

// BeginWrite 登记一次主人对 orb 内容的改动：取消正在进行的闲置回收；写入口关着时先等它打开（更换环境、删盘提交），等满
// writeHoldWait 或等到 orb 已被换下时返回 ErrSwapping（没有写入）。须在判定 orb 可用之前调用，拿到 orbd 的应答（或放弃）
// 之后调用 done。知道写入属于哪个线程时用 BeginThreadWrite。
func (s *Service) BeginWrite(ctx context.Context, orbID string) (done func(), err error) {
	done, moved, err := s.enterWrites(ctx, orbID)
	if moved {
		return nil, fmt.Errorf("%w: orb %s was replaced; nothing was written", ErrSwapping, orbID)
	}
	return done, err
}

// BeginThreadWrite 同 BeginWrite，用于发往线程所在 orb 的写入：orbID 是调用方以为的那台，等待期间线程换到了新 orb（或
// 调用方拿的已是换下的旧 orb）时改为登记在新 orb 上。返回登记之后读到的线程行，写入须发往它的 orb_id。
// 线程不在 orbID 上、也不是从它换走的 → ErrThreadNotOnOrb。
func (s *Service) BeginThreadWrite(ctx context.Context, orbID, threadID string) (t db.Thread, done func(), err error) {
	for {
		done, _, err = s.enterWrites(ctx, orbID)
		if err != nil {
			return t, nil, err
		}
		// 登记之后再读：改绑只在写入口关着时提交，读到的 orb_id 在 done 之前不会变
		if t, err = s.st.Reader().GetThread(ctx, threadID); err == nil && derefStr(t.OrbID) == orbID {
			return t, done, nil
		}
		done()
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return t, nil, err
		}
		moved := false
		if err == nil && derefStr(t.OrbID) != "" {
			if moved, err = s.st.Reader().ThreadSwappedAway(ctx, db.ThreadSwappedAwayParams{OrbID: orbID, ThreadID: threadID}); err != nil {
				return t, nil, err
			}
		}
		if !moved {
			return t, nil, ErrThreadNotOnOrb
		}
		orbID = *t.OrbID
	}
}

// enterWrites 等写入口打开并登记一次在途写入。等到 orb 已被换下时 moved 为真、不登记（done 是空操作）。
func (s *Service) enterWrites(ctx context.Context, orbID string) (done func(), moved bool, err error) {
	var timeout <-chan time.Time
	for {
		s.gateMu.Lock()
		g := s.gates[orbID]
		if g == nil {
			g = &writeGate{}
			s.gates[orbID] = g
		}
		if g.closed == nil {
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
		case <-g.closed:
			if g.moved {
				return func() {}, true, nil
			}
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-timeout:
			return nil, false, fmt.Errorf("%w: the workspace of orb %s is still being moved; nothing was written", ErrSwapping, orbID)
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
	}), false, nil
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

// OpenWrites 重新打开写入口；moved 表示线程已搬到别的 orb（更换环境完成）。
func (s *Service) OpenWrites(orbID string, moved bool) {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	g := s.gates[orbID]
	if g == nil || g.closed == nil {
		return
	}
	g.moved = moved
	close(g.closed)
	delete(s.gates, orbID)
}
