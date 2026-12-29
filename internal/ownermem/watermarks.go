package ownermem

import (
	"context"
	"errors"
	"fmt"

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
	return s.progressWithIDs(ctx, src)
}

func (p progress) needsIDs() bool { return p.Forgot > 0 && p.ForgotIDs == nil }

// progressWithIDs 在来源的门内读进度，旧水位先补再用。失败时不允许退回按新序号猜测。
func (s *Service) progressWithIDs(ctx context.Context, src db.OwnerMemorySource) (progress, error) {
	p, err := readProgress(src.Progress)
	if err != nil || !p.needsIDs() {
		return p, err
	}
	if err := s.collectForgottenIDs(ctx, src.ThreadID, &p); err != nil {
		return progress{}, err
	}
	return p, s.storeProgressAt(ctx, src.ThreadID, p, src.UpdatedAt)
}

// 水位是第一条未遗忘的序号。只认当前仍在水位前的条目，不按正文或时间猜测曾经的顺序。
func (s *Service) collectForgottenIDs(ctx context.Context, id string, p *progress) error {
	ids, err := s.cfg.Q.ListOwnerMemoryForgetIDs(ctx, db.ListOwnerMemoryForgetIDsParams{ThreadID: id, LastSeq: p.Forgot - 1})
	if err != nil {
		return err
	}
	if p.ForgotIDs == nil {
		p.ForgotIDs = make(map[string]bool, len(ids))
	}
	for _, id := range ids {
		p.ForgotIDs[id] = true
	}
	return nil
}
