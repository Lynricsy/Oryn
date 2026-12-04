package browserproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/nettunnel"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// browser_proxy 流的拒绝码（LinkBrowserProxyReply.code；上游错误另见 dial.go 的 Code*）。
const (
	CodeNotAllowed    = "not_allowed"
	CodeInvalidTarget = "invalid_target"
	CodeProxyOff      = "proxy_off"
	CodeProxyMissing  = "proxy_missing"
	CodeTargetDenied  = "target_denied"
	CodeTunnelLimit   = "tunnel_limit"
	codeInternal      = "internal"
)

// deniedSuffixes 是代理模式下拒绝的内网主机名后缀（D4）。
var deniedSuffixes = []string{".local", ".internal", ".lan", ".home.arpa"}

// ServeStream 承接 orbd 的一条 browser_proxy 流（link.StreamBrowserProxy）：桌面 Chromium 经出口转发器发往 h.Target 的
// 一条连接。按有效出口经所选上游代理拨通后回一行 {"ok":true}，之后双向转发（计入该 orb 的隧道额度，空闲回收）；
// 拒绝或失败时回 {"ok":false,"code","message"}。一律不直连：有效出口是直连时回 proxy_off（orbd 的配置已过时）。
// 流由调用方关闭。
func (s *Service) ServeStream(ctx context.Context, orbID string, h link.StreamHeader, st *link.Stream) {
	fail := func(code, msg string) {
		slog.Debug("browser_proxy 流被拒绝", "orb", orbID, "target", h.Target, "code", code, "msg", msg)
		reply(st, apigen.LinkBrowserProxyReply{Ok: false, Code: &code, Message: &msg})
	}
	// 1. 只接受能选出口、且 orbd 跑着出口转发器的普通 orb
	orb, err := s.orbs.Get(ctx, orbID)
	if err != nil {
		fail(codeInternal, "cannot read the orb")
		return
	}
	features, _ := s.orbs.LiveFeatures(orbID)
	if !orbs.DesktopProxyKind(orb) || !slices.Contains(features, orbs.FeatureBrowserProxy) {
		fail(CodeNotAllowed, "this orb cannot use the desktop browser egress proxy")
		return
	}
	// 2. 目标
	host, port, ok := parseTarget(h.Target)
	if !ok {
		fail(CodeInvalidTarget, "target must be host:port")
		return
	}
	target := net.JoinHostPort(host, port)
	// 3. 有效出口
	p, bp, err := s.Effective(ctx, orbID)
	if err != nil {
		slog.Warn("browser_proxy：计算有效出口失败", "orb", orbID, "err", err)
		fail(codeInternal, "cannot resolve the desktop browser egress")
		return
	}
	if p.Mode != apigen.LinkCtlDesktopProxyModeProxy {
		fail(CodeProxyOff, "the desktop browser egress is direct; the proxy setting on this orb is out of date")
		return
	}
	if bp == nil {
		fail(CodeProxyMissing, "the selected egress proxy no longer exists; ask the owner to pick another one")
		return
	}
	// 4. D4：不借主人的代理访问代理所在的内网
	if targetDenied(host) {
		fail(CodeTargetDenied, fmt.Sprintf("%s is a local or private destination and is not reachable through the egress proxy", target))
		return
	}
	// 5. 隧道额度
	tun, err := s.orbTunnels(orbID).Reserve()
	if err != nil {
		if errors.Is(err, nettunnel.ErrLimit) {
			fail(CodeTunnelLimit, "too many connections through the egress proxy")
		} else {
			fail(codeInternal, err.Error())
		}
		return
	}
	// 6. 拨上游
	up, err := s.dialUpstream(ctx, *bp, target)
	if err != nil {
		tun.Release()
		var ue *UpstreamError
		if errors.As(err, &ue) {
			fail(ue.Code, streamMessage(ue, bp.Name))
		} else {
			slog.Warn("browser_proxy：拨上游代理失败", "orb", orbID, "proxy", bp.ID, "err", err)
			fail(codeInternal, "cannot use the egress proxy")
		}
		return
	}
	// 7. 应答，8. 双向转发
	if !reply(st, apigen.LinkBrowserProxyReply{Ok: true}) {
		tun.Release()
		_ = up.Close()
		return
	}
	tun.Run(st, st, up)
}

// reply 写一行应答；失败返回 false。
func reply(st *link.Stream, r apigen.LinkBrowserProxyReply) bool {
	b, _ := json.Marshal(r)
	_, err := st.Write(append(b, '\n'))
	return err == nil
}

// streamMessage 是发回 orb 的上游错误说明：拨不通时的原始错误里带代理的地址，换成只提代理名的说明（地址与凭据
// 永远不进 orb）；其余错误的说明只含目标与状态码。
func streamMessage(ue *UpstreamError, proxyName string) string {
	if ue.Code == CodeUnreachable {
		return fmt.Sprintf("the egress proxy %q is unreachable or did not answer in time", proxyName)
	}
	return ue.Message
}

// parseTarget 解析 host:port：端口 1–65535，主机名转小写、去掉结尾的点，只允许字母、数字、`-`、`_`、`.`（IP 字面量另算）。
func parseTarget(t string) (host, port string, ok bool) {
	h, p, err := net.SplitHostPort(t)
	if err != nil || h == "" || len(h) > 253 {
		return "", "", false
	}
	if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
		return "", "", false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return a.String(), p, true
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "" || strings.IndexFunc(h, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.'
	}) >= 0 {
		return "", "", false
	}
	return h, p, true
}

// targetDenied 报告代理模式下是否拒绝目标主机（D4，已经过 parseTarget）：非公网的 IP 字面量（同 egress 正向代理的判定）、
// localhost 与 *.localhost、单标签主机名、.local / .internal / .lan / .home.arpa，以及最后一段是数字或 0x 开头的主机名
// （127.1、0x7f.1 之类会被上游代理的解析器当成 IP）。公网域名解析到内网地址时挡不住：解析发生在上游代理那里。
func targetDenied(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return !egress.PublicAddr(a)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") {
		return true
	}
	if slices.ContainsFunc(deniedSuffixes, func(suf string) bool { return strings.HasSuffix(host, suf) }) {
		return true
	}
	last := host[strings.LastIndexByte(host, '.')+1:]
	return strings.HasPrefix(last, "0x") || strings.IndexFunc(last, func(r rune) bool { return r < '0' || r > '9' }) < 0
}
