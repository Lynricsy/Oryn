package browserproxy

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// wakeWait 是 setOrbDesktopProxy 唤醒 orb 后等它可用的上限（同桌面接口）。
const wakeWait = 25 * time.Second

// Effective 计算 orb 桌面 Chromium 的有效出口：临时覆盖 > Profile 绑定 > 直连（orbs.ResolveDesktopProxy），并带上出口
// 所在地的时区（exitTimezone）。返回 desktop.proxy 的参数与所选代理的行；直连，或所选代理已不存在时行为 nil（后者参数仍是
// mode=proxy、没有名字，orynd 拒绝隧道 proxy_missing，失败关闭）。
func (s *Service) Effective(ctx context.Context, orbID string) (apigen.LinkCtlDesktopProxyParams, *db.BrowserProxy, error) {
	r, err := orbs.ResolveDesktopProxy(ctx, s.st.Q, orbID)
	if err != nil {
		return apigen.LinkCtlDesktopProxyParams{}, nil, err
	}
	r.Params.Timezone = s.exitTimezone(orbID, r.Params.Mode, r.Proxy)
	return r.Params, r.Proxy, nil
}

// Resolver 是给 orbs.SetDesktopProxyResolver 的有效出口计算（hello 时同步下发）。助手的电脑与 box 不能选出口：
// 固定直连，只带上按 link 来源 IP 查到的时区。
func (s *Service) Resolver(ctx context.Context, orbID string) (apigen.LinkCtlDesktopProxyParams, error) {
	orb, err := s.orbs.Get(ctx, orbID)
	if err != nil {
		return apigen.LinkCtlDesktopProxyParams{}, err
	}
	if !orbs.DesktopProxyKind(orb) {
		p := apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault}
		p.Timezone = s.exitTimezone(orbID, p.Mode, nil)
		return p, nil
	}
	p, _, err := s.Effective(ctx, orbID)
	return p, err
}

// exitTimezone 查有效出口所在地的时区（desktop.proxy 的 timezone）：代理模式取所选代理最近一次测试得到的出口 IP，
// 直连取 orb 连控制面的来源 IP（orb 出网 IP 的近似）。只查公网单播地址；没配城市库、没有 IP 或查不到时为 nil。
func (s *Service) exitTimezone(orbID string, mode apigen.LinkCtlDesktopProxyMode, proxy *db.BrowserProxy) *string {
	if s.cfg.Timezone == nil {
		return nil
	}
	var ip netip.Addr
	switch {
	case mode == apigen.LinkCtlDesktopProxyModeProxy:
		if proxy == nil || proxy.LastTestIp == nil {
			return nil
		}
		a, err := netip.ParseAddr(*proxy.LastTestIp)
		if err != nil {
			return nil
		}
		ip = a
	case s.orbs != nil:
		a, ok := s.orbs.LinkRemoteIP(orbID)
		if !ok {
			return nil
		}
		ip = a
	default:
		return nil
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return nil
	}
	if tz := s.cfg.Timezone(ip); tz != "" {
		return &tz
	}
	return nil
}

// push 按当前有效出口重新下发：先关掉控制面这边该 orb 的全部隧道（之后的隧道按新配置拨），再发 desktop.proxy
// 并等 orbd 确认（orbs.SendDesktopProxy，10s）。返回下发的原始错误。
func (s *Service) push(ctx context.Context, orbID string) error {
	p, _, err := s.Effective(ctx, orbID)
	if err != nil {
		return err
	}
	s.closeOrbTunnels(orbID)
	return s.orbs.SendDesktopProxy(ctx, orbID, p)
}

// Apply 在有效出口可能变化后（改代理、改绑定、改 Profile 的代理）重新下发到 orb。orb 不在线或 orbd 不支持出口代理时
// 只记日志：下次 hello 会按当时的有效出口下发；旧 orbd 本来就是直连。助手的电脑与 box 不能选出口，跳过。
func (s *Service) Apply(ctx context.Context, orbID string) error {
	orb, err := s.orbs.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if !orbs.DesktopProxyKind(orb) {
		return nil
	}
	err = s.push(ctx, orbID)
	switch {
	case err == nil:
		slog.Info("桌面浏览器出口已重新下发", "orb", orbID)
	case errors.Is(err, orbs.ErrOrbNotReady), errors.Is(err, orbs.ErrOrbdOutdated):
		slog.Info("桌面浏览器出口未下发（orb 不在线或不支持），下次连上时按当时的配置下发", "orb", orbID, "err", err)
		err = nil
	default:
		slog.Warn("下发桌面浏览器出口失败", "orb", orbID, "err", err)
	}
	s.orbs.RefreshDesktop(ctx, orbID)
	return err
}

// ApplyProfile 对绑定了 Profile 的 orb（ListOrbDesktopsByProfile）逐台 Apply（Profile 的代理变了）。
func (s *Service) ApplyProfile(ctx context.Context, profileID string) {
	ids, err := s.st.Q.ListOrbDesktopsByProfile(ctx, profileID)
	if err != nil {
		slog.Warn("列出绑定 Profile 的 orb 失败", "profile", profileID, "err", err)
		return
	}
	for _, id := range ids {
		_ = s.Apply(ctx, id)
	}
}

// applyProxyUsers 对有效出口用到代理的 orb（ListOrbDesktopsUsingProxy）逐台 Apply（代理改了地址、凭据或名字）。
func (s *Service) applyProxyUsers(ctx context.Context, proxyID string) {
	if s.orbs == nil {
		return
	}
	ids, err := s.st.Q.ListOrbDesktopsUsingProxy(ctx, proxyID)
	if err != nil {
		slog.Warn("列出使用代理的 orb 失败", "proxy", proxyID, "err", err)
		return
	}
	for _, id := range ids {
		_ = s.Apply(ctx, id)
	}
}

// resendProxyUsers 在代理测出的出口 IP 变了之后，给有效出口用到它的普通 orb 重新下发 desktop.proxy，只为更新时区：
// (mode, proxyName) 没变，orbd 不断开连接，这里也不关隧道。orb 不在线或 orbd 不支持时跳过，下次 hello 按当时的 IP 下发。
func (s *Service) resendProxyUsers(ctx context.Context, proxyID string) {
	if s.orbs == nil || s.cfg.Timezone == nil {
		return
	}
	ids, err := s.st.Q.ListOrbDesktopsUsingProxy(ctx, proxyID)
	if err != nil {
		slog.Warn("列出使用代理的 orb 失败", "proxy", proxyID, "err", err)
		return
	}
	for _, id := range ids {
		orb, err := s.orbs.Get(ctx, id)
		if err != nil {
			slog.Warn("读取 orb 失败", "orb", id, "err", err)
			continue
		}
		if !orbs.DesktopProxyKind(orb) {
			continue
		}
		p, _, err := s.Effective(ctx, id)
		if err != nil {
			slog.Warn("计算桌面浏览器出口失败", "orb", id, "err", err)
			continue
		}
		switch err := s.orbs.SendDesktopProxy(ctx, id, p); {
		case err == nil, errors.Is(err, orbs.ErrOrbNotReady), errors.Is(err, orbs.ErrOrbdOutdated):
		default:
			slog.Warn("下发桌面浏览器出口时区失败", "orb", id, "err", err)
		}
	}
}

// SetOrbOverride 实现 setOrbDesktopProxy：follow 清掉临时覆盖，direct / proxy 写临时覆盖（orb_desktops.proxy_override）。
// 先唤醒 orb（orbd 不支持 → orbs.ErrOrbdOutdated，不改库），写库，再下发并等 orbd 确认；下发失败 → 502 orbd_unreachable，
// 新值保留，orbd 下次 hello 时补上。choice=proxy 而代理不存在 → 404 proxy_not_found。
func (s *Service) SetOrbOverride(ctx context.Context, orbID string, req apigen.OrbDesktopProxyPut) error {
	var override *string
	switch req.Choice {
	case apigen.OrbDesktopProxyChoiceFollow:
	case apigen.OrbDesktopProxyChoiceDirect:
		override = new("")
	case apigen.OrbDesktopProxyChoiceProxy:
		if req.ProxyID == nil || *req.ProxyID == "" {
			return badRequest("choice 为 proxy 时须给出 proxyId")
		}
		if _, err := get(ctx, s.st.Q, *req.ProxyID); err != nil {
			return err
		}
		override = req.ProxyID
	default:
		return badRequest("choice 须为 follow、direct 或 proxy")
	}
	orb, err := s.orbs.Get(ctx, orbID)
	if err != nil {
		return err
	}
	if !orbs.DesktopProxyKind(orb) {
		return errf(http.StatusConflict, "not_supported", "这台 orb 不能选择桌面浏览器出口")
	}
	if err := s.orbs.EnsureUsable(ctx, orbID, orbs.FeatureBrowserProxy, true, wakeWait); err != nil {
		return err
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		// 搬迁（M37 热换）期间不改覆盖：改绑事务会把它原样带到新 orb（跨计划契约 8）；与受理同一把写锁判定
		if _, err := q.GetActiveSwapOpByOrb(ctx, orbID); err == nil {
			return errf(http.StatusConflict, "orb_swapping", "这台 orb 正在更换规格；完成或取消后再改浏览器出口")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// 与删除代理（检查引用后删除）同一把写锁：代理在这之间被删时不写进一个悬空的覆盖
		if override != nil && *override != "" {
			if _, err := get(ctx, q, *override); err != nil {
				return err
			}
		}
		return q.SetOrbDesktopProxyOverride(ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: orbID, ProxyOverride: override, Now: s.nowMs(), Screen: "main"})
	})
	if err != nil {
		return err
	}
	slog.Info("设置桌面浏览器出口", "orb", orbID, "choice", req.Choice, "proxy", derefStr(override))
	defer s.orbs.RefreshDesktop(context.WithoutCancel(ctx), orbID)
	if err := s.push(ctx, orbID); err != nil {
		slog.Warn("下发桌面浏览器出口失败（新值已保存）", "orb", orbID, "err", err)
		return errf(http.StatusBadGateway, "orbd_unreachable", "出口已保存，但下发到 orb 失败；orb 下次连上时会补上")
	}
	return nil
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
