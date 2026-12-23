package orbs

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// 工作区保存与导入期间的搁置。orb 的内容正在被整份保存（闲置回收、跨 provider 更换的来源），或正等着导入一份备份
// （恢复、跨 provider 更换的目标）时，orbd 连上之后不往下走：不跑 resume 脚本、不起受管服务、不同步浏览器 Profile，也就
// 不进 ready、不起 agent。orb 里于是没有东西在写文件，保存的是停机那一刻的内容，导入的内容也不会被抢先起来的服务改掉。
//
// 搁置只由库里的行决定（进行中的归档、没结束的搬迁，见 OrbWorkspaceHold），控制面重启后照旧成立；解除之后由
// Resume（或周期对账）从 connecting 接着走完。
const (
	// holdSource：orb 是保存的来源。停在 connecting，link 保持，归档经 link 读取内容。
	holdSource = "source"
	// holdTarget：orb 是导入的目标。照常跑 setup（不含 resume 与服务），停在 setting_up 等导入完成。
	holdTarget = "target"
	// holdPoll 是等导入完成的轮询间隔。
	holdPoll = 100 * time.Millisecond
)

func (s *Service) hold(ctx context.Context, orbID string) (string, error) {
	h, err := s.st.Reader().OrbWorkspaceHold(ctx, orbID)
	if err != nil {
		return "", fmt.Errorf("读取 orb 是否在保存或导入工作区: %w", err)
	}
	return h, nil
}

// Resume 让解除搁置的 orb 接着跑 resume、进入 ready；没有在 connecting 等着的 link 时无操作（它的 hello 会照常推进）。
func (s *Service) Resume(orbID string) { s.advance(orbID) }

// StopForArchive 让 orb 停机，供保存工作区：先请 orbd 正常停掉 agent、受管服务与浏览器，再停容器。与 Pause 不同，它也
// 接受搁置中的（connecting）与正在搬迁的 orb。已停机时无操作；其余状态返回 ErrInvalidState。
func (s *Service) StopForArchive(ctx context.Context, orbID string) error {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	switch orb.State {
	case StateStopped, StateStopping:
		return nil
	case StateReady, StateFrozen, StateConnecting:
		ch, err := s.stopTx(ctx, orbID, orb.State, "workspace archive", nil)
		s.afterStop(ch)
		return err
	}
	return fmt.Errorf("%w: orb %s 处于 %s，不能停机", ErrInvalidState, orbID, orb.State)
}

// AwaitingImport 报告 orb 已跑完 setup、停在搁置里等导入（见 awaitImport）。
func (s *Service) AwaitingImport(orbID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.awaiting[orbID]
}

// awaitImport 在目标 orb 的 setup 之后、resume 之前等导入完成（搬迁离开 import 阶段）；link 断开时返回 false。
func (s *Service) awaitImport(ctx context.Context, l *orbLink) bool {
	s.mu.Lock()
	s.awaiting[l.orbID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.awaiting, l.orbID)
		s.mu.Unlock()
	}()
	t := time.NewTicker(holdPoll)
	defer t.Stop()
	for {
		h, err := s.hold(ctx, l.orbID)
		if err != nil {
			slog.Warn("等待导入时读取搁置状态失败，稍后再读", "orb", l.orbID, "err", err)
		} else if h != holdTarget {
			return l.ctl.Err() == nil
		}
		select {
		case <-l.ctl.Done():
			return false
		case <-t.C:
		}
	}
}
