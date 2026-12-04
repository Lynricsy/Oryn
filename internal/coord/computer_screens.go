package coord

import (
	"context"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// M45：共享电脑上每个 Bot 一块屏。屏的选取、屏幕锁与调用带屏见 computer.go / computer_lease.go；这里是经桌面服务的
// 按屏操作：给 Bot 的屏借用 / 归还浏览器 Profile（REST，只有主人能做），以及 Bot 归档时 park 它的屏。

// ComputerScreens 是助手电脑上按屏的桌面操作（*desktop.Service 实现，server 用 SetScreens 接线）。screen 空 = main。
type ComputerScreens interface {
	// ParkScreen 先关闭式写回这块屏租用的 Profile，再让 orbd 停掉它的进程（目录与 Profile 保留）；orb 不在运行时什么也不做。
	ParkScreen(ctx context.Context, orbID, screen string) error
	// SetOrbProfile 切换这块屏借用的 Profile（profileID 空 = 归还）；独占冲突回 *desktop.Error（profile_in_use）。
	SetOrbProfile(ctx context.Context, orbID, screen, profileID string, mode apigen.BrowserProfileMode) error
}

// SetScreens 设置按屏的桌面操作入口；须在服务对外可用之前调用。未设置时 Profile 借用回 coordinator_unavailable，
// Bot 归档不 park 屏。
func (s *Service) SetScreens(sc ComputerScreens) { s.screens = sc }

// SetComputerProfile 给 Bot botID 的屏借用浏览器 Profile（profileID 空 = 归还，mode 忽略）：共享电脑作用于它的屏
// （主 Bot 为 main），独立电脑作用于 main；电脑没有或没醒时按 WakeComputer 的规则创建或唤醒。不用电脑 →
// invalid_request；mode 只能是 exclusive 或 readonly；共享电脑的 orbd 不支持多屏时专职 Bot 没有自己的屏 → orbd_outdated
// （不能把主 Bot 那块 main 屏的 Profile 换掉）。桌面服务的错误（profile_in_use 等 *desktop.Error）原样返回。
func (s *Service) SetComputerProfile(ctx context.Context, botID, profileID string, mode apigen.BrowserProfileAccess) (apigen.AssistantComputer, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if t.none() {
		return apigen.AssistantComputer{}, errf(CodeInvalid, "this bot does not use a computer")
	}
	m := apigen.BrowserProfileModeExclusive
	if profileID != "" {
		switch mode {
		case apigen.BrowserProfileAccessExclusive:
		case apigen.BrowserProfileAccessReadonly:
			m = apigen.BrowserProfileModeReadonly
		default:
			return apigen.AssistantComputer{}, errf(CodeInvalid, "mode must be exclusive or readonly")
		}
	}
	if s.screens == nil {
		return apigen.AssistantComputer{}, errf(CodeCoordinatorUnavailable, "the desktop service is not available")
	}
	t, orbID, err := s.useScreen(ctx, t)
	if err != nil {
		return apigen.AssistantComputer{}, codedOrbErr(err)
	}
	if t.shared() && !t.multi && !bots.IsPrimary(t.bot) {
		return apigen.AssistantComputer{}, codedOrbErr(orbs.ErrOrbdOutdated)
	}
	if err := s.screens.SetOrbProfile(ctx, orbID, t.screen, profileID, m); err != nil {
		return apigen.AssistantComputer{}, err
	}
	return s.computerStatus(ctx, t)
}

// parkBotScreen 在 Bot botID 归档时 park 它在共享电脑上的屏（Profile 写回、目录保留；取消归档后按需再起）。主 Bot、
// 独立电脑、不用电脑、旧 orbd 都没有可 park 的屏；电脑不在运行时桌面服务什么也不做。失败只记录。
func (s *Service) parkBotScreen(ctx context.Context, botID string) {
	if s.screens == nil || s.machines == nil {
		return
	}
	b, err := s.bots.Get(ctx, botID)
	if err != nil {
		slog.Warn("coord: 读取归档 Bot 失败，不 park 它的屏", "bot", botID, "err", err)
		return
	}
	t := targetOf(b)
	if !t.shared() {
		return
	}
	o, ok, err := s.machines.Computer(ctx, t.owner())
	if err != nil || !ok || computerGone(o) {
		return
	}
	if t, err = t.withScreen(o); err != nil || t.screenParam() == nil {
		return
	}
	if err := s.screens.ParkScreen(ctx, o.ID, t.screen); err != nil {
		slog.Warn("coord: park 归档 Bot 的屏失败", "bot", botID, "orb", o.ID, "screen", t.screen, "err", err)
		return
	}
	slog.Info("coord: 已 park 归档 Bot 的屏", "bot", botID, "orb", o.ID, "screen", t.screen)
}
