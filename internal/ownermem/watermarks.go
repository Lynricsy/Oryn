package ownermem

import (
	"context"
	"errors"
	"fmt"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// BackfillForgottenIDs 启动时分批补齐旧水位。只查本地条目标识，不依赖记忆开关、空闲时间或排除状态。
// 每个来源独立提交；单个失败不挡住后面的来源，下次扫描或重启只补仍缺标识的来源。
func (s *Service) BackfillForgottenIDs(ctx context.Context) error {
	if s.watermarksReady.Load() {
		return nil
	}
	var after string
	var firstErr error
	for {
		ids, err := s.cfg.Q.ListLegacyOwnerMemoryWatermarks(ctx, db.ListLegacyOwnerMemoryWatermarksParams{AfterID: after, Lim: scanBatch})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := s.backfillOne(ctx, id); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("补齐来源 %s 的遗忘界限: %w", id, err)
			}
		}
		if len(ids) < scanBatch {
			if firstErr == nil {
				s.watermarksReady.Store(true)
			}
			return firstErr
		}
		after = ids[len(ids)-1]
	}
}

func (s *Service) backfillOne(ctx context.Context, id string) (progress, error) {
	_, release := s.lockSource(id, false)
	defer release()
	src, err := s.cfg.Q.GetOwnerMemorySource(ctx, id)
	if errors.Is(err, errNoRows) {
		return progress{}, nil // 等门时线程已删除
	}
	if err != nil {
		return progress{}, err
	}
	return s.progressWithIDs(ctx, &src)
}

func (p progress) needsIDs() bool { return p.Forgot > 0 && p.ForgotIDs == nil }

// progressWithIDs 在来源的门内读进度，旧水位先补再用。失败时不允许退回按新序号猜测。
func (s *Service) progressWithIDs(ctx context.Context, src *db.OwnerMemorySource) (progress, error) {
	p, err := readProgress(src.Progress)
	if err != nil || !p.needsIDs() {
		return p, err
	}
	err = s.cfg.Tx(ctx, func(q *db.Queries) error {
		// 父线程的遗忘不拿副本的门，必须在事务内重读继承界限。
		*src, err = q.GetOwnerMemorySource(ctx, src.ThreadID)
		if err != nil {
			return err
		}
		p, err = progressWithIDsTx(ctx, q, src)
		return err
	})
	return p, err
}

func progressWithIDsTx(ctx context.Context, q *db.Queries, src *db.OwnerMemorySource) (progress, error) {
	p, err := readProgress(src.Progress)
	if err == nil && p.needsIDs() {
		err = saveBoundaryTx(ctx, q, src, &p, false)
	}
	return p, err
}

// saveBoundaryTx 与创建副本共用数据库的单写事务。先建的副本会被列到，后建的从父线程继承。
// 事务只用 q，不等来源的门、不访问记忆服务。升级只补界限，不恢复主人已经取消的排除标记。
func saveBoundaryTx(ctx context.Context, q *db.Queries, src *db.OwnerMemorySource, p *progress, exclude bool) error {
	// 水位是第一条未遗忘的序号。只认当前仍在水位前的条目，不按正文或时间猜测曾经的顺序。
	ids, err := q.ListOwnerMemoryForgetIDs(ctx, db.ListOwnerMemoryForgetIDsParams{ThreadID: src.ThreadID, LastSeq: p.Forgot - 1})
	if err != nil {
		return err
	}
	if p.ForgotIDs == nil {
		p.ForgotIDs = make(map[string]bool, len(ids))
	}
	for _, id := range ids {
		p.ForgotIDs[id] = true
	}
	if err := saveProgressTx(ctx, q, src, *p); err != nil {
		return err
	}
	if src.Kind != SourceThread {
		return nil
	}
	forks, err := q.ListMemoryForks(ctx, db.ListMemoryForksParams{ThreadID: src.ThreadID, IncludeMarked: 1})
	if err != nil {
		return err
	}
	for _, id := range forks {
		if exclude {
			if err := q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{
				Kind: string(apigen.OwnerMemoryExclusionThread), TargetID: id, CreatedAt: src.UpdatedAt,
			}); err != nil {
				return err
			}
		}
		if id != src.ThreadID {
			if err := q.InheritOwnerMemoryBoundary(ctx, db.InheritOwnerMemoryBoundaryParams{
				Source: src.ThreadID, Fork: id, Now: src.UpdatedAt,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
