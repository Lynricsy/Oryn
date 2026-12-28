package github

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// recheckPulls 定时向 GitHub 核对关联 PR 的状态与检查结果，让漏收或乱序的事件之后也能更正。每个 PR 一次 GraphQL 请求，
// 只有状态对不上时才再读 PR 本体。逐个放进任务队列执行，与事件处理互不穿插；额度用尽或账号失效时放弃本轮。
func (s *Service) recheckPulls(ctx context.Context) {
	rows, err := s.st.Q.ListRecheckPulls(ctx, db.ListRecheckPullsParams{
		Since: s.now().Add(-pullRecheckWindow).UnixMilli(), Lim: pullRecheckLimit,
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("github: 读取待核对的 PR 失败", "err", err)
		}
		return
	}
	for _, r := range rows {
		done := make(chan error, 1)
		if !s.enqueue(func(ctx context.Context) { done <- s.recheckPull(ctx, r.RepoID, r.Number) }) {
			return // 队列已满：先让事件处理完，下轮再来
		}
		select {
		case <-ctx.Done():
			return
		case err = <-done:
		}
		if err == nil || ctx.Err() != nil {
			continue
		}
		slog.Warn("github: 核对 PR 状态失败", "repo", r.RepoID, "number", r.Number, "err", err)
		if k := errKind(err); k == kindRateLimited || k == kindReauth {
			return
		}
	}
}

// recheckPull 核对一个 PR：汇总检查结果，状态与 GitHub 不同时按读到的 PR 补做一遍事件处理。
func (s *Service) recheckPull(ctx context.Context, repoID, number int64) error {
	stale, err := s.doRollup(ctx, repoID, number, false)
	if err != nil || !stale {
		return err
	}
	prev, err := s.st.Q.GetGithubPull(ctx, db.GetGithubPullParams{RepoID: repoID, Number: number})
	if err != nil {
		return err
	}
	slot, err := s.pullSlot(ctx, repoID, number)
	if err != nil {
		return err
	}
	var pr pullPayload
	if err := s.callAs(ctx, slot, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", prev.RepoFullName, number), nil, &pr); err != nil {
		return err
	}
	action := pullAction(&prev, pr)
	if action == "" {
		return nil
	}
	slog.Info("github: PR 状态与 GitHub 不同，已更正", "repo", prev.RepoFullName, "number", number, "was", prev.State, "action", action)
	s.notifyCIPull(repoID, number)
	if err := s.applyPull(ctx, repoID, prev.RepoFullName, pr, action); err != nil {
		return err
	}
	_, err = s.doRollup(ctx, repoID, number, false)
	return err
}
