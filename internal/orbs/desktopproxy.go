package orbs

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 桌面 Chromium 的出口（M36）：orbd 在本机 127.0.0.1:7824 跑出口转发器，镜像里的受管策略把 Chromium 的代理固定到它；
// 控制面经 ctl desktop.proxy 下发有效出口（直连或所选代理）。orbd 收到之前转发器处于 unconfigured，桌面 Chromium 的
// 连接一律失败（失败关闭），所以 onHello 在放行 setup / resume 之前同步下发一次。

const (
	// FeatureBrowserProxy 是 M36 orbd 的 hello 特性：跑着出口转发器、认识 desktop.proxy，且镜像策略指向转发器。
	FeatureBrowserProxy = "browser-proxy"

	// desktopProxyTimeout 是 desktop.proxy 请求（连同 hello 时计算有效出口）的上限。
	desktopProxyTimeout = 10 * time.Second
)

// DesktopProxyResolver 计算 orb 桌面 Chromium 的有效出口（desktop.proxy 的参数）。
type DesktopProxyResolver func(ctx context.Context, orbID string) (apigen.LinkCtlDesktopProxyParams, error)

// SetDesktopProxyResolver 设置有效出口的计算；须在 orb link 接入之前调用。不设置时 hello 下发直连。
func (s *Service) SetDesktopProxyResolver(fn DesktopProxyResolver) {
	s.hmu.Lock()
	s.deskProxyResolver = fn
	s.hmu.Unlock()
}

// SendDesktopProxy 经 ctl 向 orbd 发 desktop.proxy（10s）。无 link 时返回 ErrOrbNotReady；hello 不含 browser-proxy
// 时返回 ErrOrbdOutdated。
func (s *Service) SendDesktopProxy(ctx context.Context, orbID string, p apigen.LinkCtlDesktopProxyParams) error {
	l := s.currentLink(orbID)
	if l == nil || !l.helloSeen() {
		return fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeatureBrowserProxy) {
		return ErrOrbdOutdated
	}
	cctx, cancel := context.WithTimeout(ctx, desktopProxyTimeout)
	defer cancel()
	return sendDesktopProxy(cctx, l, p)
}

func sendDesktopProxy(ctx context.Context, l *orbLink, p apigen.LinkCtlDesktopProxyParams) error {
	var res apigen.LinkCtlOkResult
	return l.ctl.Call(ctx, string(apigen.MethodDesktopProxy), p, &res)
}

// desktopProxyEligible 报告 hello 之后是否要给这条 link 下发出口：只有普通 orb（不是协调 orb、runner、沙箱、
// 助手的电脑与 box），且 orbd 上报了 browser-proxy。
func desktopProxyEligible(orb db.Orb, l *orbLink) bool {
	return !l.runner && !l.sandbox && !IsRunner(orb) && !IsSandbox(orb) && !orb.Coordinator && orb.Computer == 0 && orb.Box == 0 &&
		slices.Contains(l.hello.Features, FeatureBrowserProxy)
}

// desktopProxyOnHello 在 hello 之后、prepared 关闭之前同步下发一次有效出口：resolver 为 nil 时下发直连；resolver
// 出错时不下发（转发器保持 unconfigured，失败关闭），只记警告。下发失败同样只记警告。
func (s *Service) desktopProxyOnHello(ctx context.Context, l *orbLink) {
	s.hmu.RLock()
	resolve := s.deskProxyResolver
	s.hmu.RUnlock()
	cctx, cancel := context.WithTimeout(ctx, desktopProxyTimeout)
	defer cancel()
	p := apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault}
	if resolve != nil {
		var err error
		if p, err = resolve(cctx, l.orbID); err != nil {
			slog.Warn("计算桌面浏览器出口失败；转发器保持未配置", "orb", l.orbID, "err", err)
			return
		}
	}
	if err := sendDesktopProxy(cctx, l, p); err != nil {
		slog.Warn("desktop.proxy 失败", "orb", l.orbID, "err", err)
	}
}
