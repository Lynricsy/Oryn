package orbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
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

// DesktopProxyResolver 计算 orb 桌面 Chromium 的有效出口（desktop.proxy 的参数）。hello 时对所有下发出口的 orb 调用
// （desktopProxyEligible），不能选出口的（助手的电脑、box：DesktopProxyKind 为假）须返回直连。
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

// DesktopProxyKind 报告 orb 的种类是否有桌面 Chromium 出口：只有普通 orb（不是协调 orb、runner、沙箱、助手的电脑与 box）。
func DesktopProxyKind(orb db.Orb) bool {
	return !IsRunner(orb) && !IsSandbox(orb) && !orb.Coordinator && orb.Computer == 0 && orb.Box == 0
}

// desktopProxyEligible 报告 hello 之后是否要给这条 link 下发出口：orbd 上报了 browser-proxy，且不是 runner、沙箱
// 或协调 orb（它们不跑转发器）。助手的电脑与 box 也跑转发器，同样要下发（固定直连，见 desktopProxyOnHello），
// 否则桌面 Chromium 一直停在 unconfigured。
func desktopProxyEligible(orb db.Orb, l *orbLink) bool {
	return !l.runner && !l.sandbox && !IsRunner(orb) && !IsSandbox(orb) && !orb.Coordinator &&
		slices.Contains(l.hello.Features, FeatureBrowserProxy)
}

// linkHasFeature 报告 orb 当前已 hello 的 link 是否声明了特性 f。
func (s *Service) linkHasFeature(orbID, f string) bool {
	l := s.currentLink(orbID)
	return l != nil && l.helloSeen() && slices.Contains(l.hello.Features, f)
}

// LinkRemoteIP 返回 orb 当前 link 的来源 IP（orb 出网 IP 的近似：经 NAT、网关或私有网络连控制面时不同）；
// 没有 link 或来源不是 IP 时 ok 为假。
func (s *Service) LinkRemoteIP(orbID string) (netip.Addr, bool) {
	l := s.currentLink(orbID)
	if l == nil || !l.remoteIP.IsValid() {
		return netip.Addr{}, false
	}
	return l.remoteIP, true
}

// DesktopProxyResolved 是按「临时覆盖 > Profile 绑定 > 直连」算出的桌面 Chromium 有效出口。
type DesktopProxyResolved struct {
	// Params 是要下发给 orbd 的 desktop.proxy 参数；所选代理已不存在时 mode=proxy 但没有 proxyName。
	Params apigen.LinkCtlDesktopProxyParams
	// Choice 是临时覆盖的形态：没有覆盖 = follow，空串 = direct，代理 id = proxy（OverrideID）。
	Choice     apigen.OrbDesktopProxyChoice
	OverrideID string
	// ProxyID 是有效出口所用的代理（mode=proxy 时）；Proxy 是它的行，代理已不存在时为 nil。
	ProxyID string
	Proxy   *db.BrowserProxy
}

// ResolveDesktopProxy 计算 orb 桌面 Chromium 的有效出口（只读库）：orb_desktops.proxy_override 非 NULL 时以它为准
// （空串直连，否则该代理，来源 override）；否则所绑 Profile 的 proxy_id（来源 profile）；否则直连（来源 default）。
// 状态全在 orb_desktops.proxy_override 与 Profile 绑定上，换 orb（M37 热换 / M39 恢复）时须原样拷到新 orb。
func ResolveDesktopProxy(ctx context.Context, q *db.Queries, orbID string) (DesktopProxyResolved, error) {
	// 出口转发器按 orb：有效出口跟随 main 屏的临时覆盖与 Profile 绑定（M45）
	d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: MainScreen})
	if errors.Is(err, sql.ErrNoRows) {
		return resolveDesktopProxy(ctx, q, nil)
	}
	if err != nil {
		return DesktopProxyResolved{}, err
	}
	return resolveDesktopProxy(ctx, q, &d)
}

// resolveDesktopProxy 按 orb_desktops 行（nil = 没有行）计算有效出口，见 ResolveDesktopProxy。
func resolveDesktopProxy(ctx context.Context, q *db.Queries, d *db.OrbDesktop) (DesktopProxyResolved, error) {
	r := DesktopProxyResolved{
		Choice: apigen.OrbDesktopProxyChoiceFollow,
		Params: apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault},
	}
	if d == nil {
		return r, nil
	}
	var id string
	switch {
	case d.ProxyOverride != nil:
		r.Params.Source = apigen.OrbDesktopProxySourceOverride
		if *d.ProxyOverride == "" {
			r.Choice = apigen.OrbDesktopProxyChoiceDirect
			return r, nil
		}
		r.Choice, r.OverrideID, id = apigen.OrbDesktopProxyChoiceProxy, *d.ProxyOverride, *d.ProxyOverride
	case d.ProfileID != nil:
		p, err := q.GetBrowserProfile(ctx, *d.ProfileID)
		if errors.Is(err, sql.ErrNoRows) {
			return r, nil
		}
		if err != nil {
			return DesktopProxyResolved{}, err
		}
		if p.ProxyID == nil || *p.ProxyID == "" {
			return r, nil
		}
		r.Params.Source, id = apigen.OrbDesktopProxySourceProfile, *p.ProxyID
	default:
		return r, nil
	}
	r.Params.Mode, r.ProxyID = apigen.LinkCtlDesktopProxyModeProxy, id
	// 代理已不存在（理论上被 proxy_in_use 挡住）：仍按代理下发、不给名字，orynd 拒绝隧道（proxy_missing），失败关闭
	bp, err := q.GetBrowserProxy(ctx, id)
	switch {
	case err == nil:
		r.Proxy, r.Params.ProxyName = &bp, &bp.Name
	case !errors.Is(err, sql.ErrNoRows):
		return DesktopProxyResolved{}, err
	}
	return r, nil
}

// desktopProxyView 组出 OrbDesktop.proxy：有效出口与临时覆盖来自库，转发器状态来自 orbd 上报的 proxy_state。
// proxy_state 只在 orbd 的 hello 含 browser-proxy 时写入（applyDesktop），所以非 NULL 即 supported。
func desktopProxyView(ctx context.Context, q *db.Queries, d db.OrbDesktop) (*apigen.OrbDesktopProxy, error) {
	r, err := resolveDesktopProxy(ctx, q, &d)
	if err != nil {
		return nil, err
	}
	v := &apigen.OrbDesktopProxy{
		Choice: r.Choice,
		Effective: apigen.OrbDesktopProxyEffective{
			Mode: r.Params.Mode, ProxyName: r.Params.ProxyName, Source: r.Params.Source,
		},
	}
	if r.OverrideID != "" {
		v.ProxyID = new(r.OverrideID)
	}
	if r.ProxyID != "" {
		v.Effective.ProxyID = new(r.ProxyID)
	}
	if d.ProxyState == nil {
		return v, nil
	}
	var st apigen.OrbDesktopProxyState
	if json.Unmarshal([]byte(*d.ProxyState), &st) != nil {
		return v, nil
	}
	v.Supported = true
	v.Error = st.Error
	v.Applied = string(st.Mode) == string(r.Params.Mode) && derefStr(st.ProxyName) == derefStr(r.Params.ProxyName)
	return v, nil
}

// desktopProxyOnHello 在 hello 之后、prepared 关闭之前同步下发一次有效出口：resolver 为 nil 时下发直连；不能选出口的
// orb（助手的电脑、box）同样问 resolver，由它固定为直连（只为带上出口时区）。resolver 出错时不下发（转发器保持
// unconfigured，失败关闭），只记警告。下发失败同样只记警告。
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
