package coord

// 全局助手的备用对话：常驻检查（keepWarm）在协调 orb 上始终备好一个 agent 已就绪、对用户不可见的空白助手对话
// （threads.CoordinatorParams.Hidden）；新建助手对话时直接认领它，免掉起 omp 的几秒「启动中」，随后在后台补一个新的。

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// spareMaxAge 是备用对话的最长保留时间：它的系统提示词（含助手记忆摘要）在起 agent 时就定下了，放久了新对话会带着
// 过时的记忆，超过后换一个新的。
const spareMaxAge = time.Hour

// claimSpare 在常驻开着时把就绪的备用对话交给新对话。没有可认领的备用对话时 ok 为假，调用方照常新建；
// 认领被拒（如文件库 id 无效）时返回错误：认领与首批命令同一事务，备用对话原样保留，留给下一个新对话。
func (s *Service) claimSpare(ctx context.Context, orbID string, p threads.CoordinatorParams) (apigen.Thread, bool, error) {
	if s.cfg.KeepWarm <= 0 {
		return apigen.Thread{}, false, nil
	}
	if s.orbs != nil {
		s.orbs.FlushOmpApply(ctx) // 刚保存、还没下发的配置也算数
	}
	s.spareMu.Lock()
	defer s.spareMu.Unlock()
	if s.spareStale.Load() {
		s.kickSpare()
		return apigen.Thread{}, false, nil
	}
	sp, ok, err := s.th.FindSpare(ctx, orbID)
	if err != nil {
		slog.Warn("coord: 读取备用助手对话失败", "err", err)
		return apigen.Thread{}, false, nil
	}
	if !ok || !sp.Ready {
		return apigen.Thread{}, false, nil
	}
	t, err := s.th.ClaimSpare(ctx, sp.ID, p)
	switch {
	case err == nil:
		s.kickSpare()
		return t, true, nil
	case errors.Is(err, threads.ErrSpareUnavailable):
		return apigen.Thread{}, false, nil
	}
	return apigen.Thread{}, false, err
}

// kickSpare 让常驻检查尽快补一个备用对话（不阻塞；已有待处理的信号时合并）。
func (s *Service) kickSpare() {
	select {
	case s.spareKick <- struct{}{}:
	default:
	}
}

// ConfigApplied 处理一次 omp 配置下发（orbs.OnOmpApplied）：agent 只在启动时读模型与默认角色，备用对话要换一个新的。这里只
// 打标记，由认领与常驻检查处理：备用对话可能正在启动、等着这次下发完成，在回调里删它会互相等待。
func (s *Service) ConfigApplied(rep orbs.ApplyReport) {
	if rep.BuiltinsChanged || rep.ProjectID == "" && (slices.Contains(rep.Changed, agentcfg.ModelsFile) || slices.Contains(rep.Changed, agentcfg.ConfigFile)) {
		s.spareStale.Store(true)
		s.kickSpare()
	}
}

// resetSpare 丢弃当前未认领的备用助手对话并尽快按新设置补一个（默认模型或思考档位变更时调用）。
func (s *Service) resetSpare(ctx context.Context) {
	if s.cfg.KeepWarm <= 0 {
		return
	}
	o, err := s.st.Q.GetCoordinatorOrb(ctx)
	if err != nil {
		return
	}
	s.spareMu.Lock()
	sp, ok, err := s.th.FindSpare(ctx, o.ID)
	if err == nil && ok {
		if derr := s.th.Delete(ctx, sp.ID); derr != nil {
			slog.Warn("coord: 删除旧备用助手对话失败", "thread", sp.ID, "err", derr)
		}
	}
	s.spareMu.Unlock()
	if ok {
		s.kickSpare()
	}
}

// ensureSpare 保证协调 orb 上有一个备用对话：没有就新建（随即起 agent），过了 spareMaxAge 就删掉换新的，
// 已有且未过期时确保它的 agent 在跑（orynd 重启后由这里重新拉起）。
func (s *Service) ensureSpare(ctx context.Context) {
	orbID, err := s.EnsureOrb(ctx)
	if err != nil {
		return
	}
	s.spareMu.Lock()
	defer s.spareMu.Unlock()
	sp, ok, err := s.th.FindSpare(ctx, orbID)
	if err != nil {
		slog.Warn("coord: 读取备用助手对话失败", "err", err)
		return
	}
	stale := s.spareStale.Swap(false)
	if ok {
		if !stale && s.nowMs()-sp.CreatedAt < spareMaxAge.Milliseconds() {
			if err := s.th.KeepWarm(ctx, sp.ID); err != nil && ctx.Err() == nil {
				slog.Debug("coord: 唤醒备用助手对话失败", "thread", sp.ID, "err", err)
			}
			return
		}
		if err := s.th.Delete(ctx, sp.ID); err != nil {
			slog.Warn("coord: 删除过期的备用助手对话失败", "thread", sp.ID, "err", err)
			if stale {
				s.spareStale.Store(true)
			}
			return
		}
	}
	b, err := s.bots.Get(ctx, bots.PrimaryID)
	if err != nil {
		slog.Warn("coord: 读取主 Bot 失败", "err", err)
		return
	}
	defModel, defThinking := s.botDefaults(ctx, b)
	if _, err := s.th.CreateCoordinator(ctx, threads.CoordinatorParams{
		Kind: threads.KindAssistant, OrbID: orbID, Model: defModel, ThinkingLevel: defThinking, Hidden: true,
	}); err != nil && ctx.Err() == nil {
		slog.Warn("coord: 新建备用助手对话失败", "err", err)
	}
}
