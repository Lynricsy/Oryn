package threads

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 测试和嵌入环境可以在构造时提供额度源。正式服务要等模型目录、登录服务全部就绪后才接上。
func (s *Service) recoverySource() *quota.Service {
	if s.cfg.RecoveryQuota != nil {
		return s.cfg.RecoveryQuota
	}
	return s.runtimeQuota.Load()
}

// ConfigureRecovery 在接受请求前读取主人的选择，不因启动、升级或重新打开而恢复旧任务。
func (s *Service) ConfigureRecovery(ctx context.Context, src *quota.Service) error {
	enabled, err := s.st.Reader().OwnerQuotaRecovery(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	cards, err := s.st.Reader().HasRecoveryCards(ctx)
	if err != nil {
		return err
	}
	s.recoveryCards.Store(cards)
	s.recoveryOff.Store(enabled != 1)
	s.runtimeQuota.Store(src)
	return nil
}

func (s *Service) AutomaticRecovery() bool { return s.recoverySource() != nil && !s.recoveryOff.Load() }

// SetAutomaticRecovery 与新失败的登记共用写事务边界。关掉不打断已投递的回合；旧卡不再持有调度时间。
func (s *Service) SetAutomaticRecovery(ctx context.Context, enabled bool) error {
	if s.recoverySource() == nil {
		return ErrNotFound
	}
	s.recoverySettings.Lock()
	defer s.recoverySettings.Unlock()
	wasOff := s.recoveryOff.Load()
	var changed []string
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var value int64
		if enabled {
			value = 1
		}
		n, err := q.SetOwnerQuotaRecovery(ctx, value)
		if err != nil {
			return err
		}
		if n == 0 {
			return errf("conflict", "owner_not_initialized")
		}
		if !enabled && !wasOff {
			if changed, err = q.DisablePendingRecoveries(ctx); err != nil {
				return err
			}
			cards, err := q.HasRecoveryCards(ctx)
			if err != nil {
				return err
			}
			s.recoveryCards.Store(cards)
		}
		// 在释放写连接前切换，排在后面的入库事务不能沿用关停前的判断。
		s.recoveryOff.Store(!enabled)
		return nil
	})
	if err != nil {
		s.recoveryOff.Store(wasOff)
		return err
	}
	s.publishRecoveries(changed)
	s.signalRecovery()
	return nil
}
