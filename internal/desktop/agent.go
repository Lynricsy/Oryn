package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M36：orb 内 agent 经 `oryn profile ls|use|none` 查看与换用浏览器 Profile（docs/plan-m36.md 第 2 节）。
// 请求经 orbd.sock 转成 ctl desktop.profile.list / desktop.profile.use 到达（runner 的 link 不放行）；
// 拒绝以 *link.CtlError 带错误码回到 orbd，再原样回到 CLI。

// agent 路径的错误码。
const (
	codeForbidden         = "forbidden"
	codeControlUser       = "control_user"
	codeProfileNotAllowed = "profile_not_allowed"
	codeAutomationOrb     = "automation_orb"
	codeProfileInUse      = "profile_in_use"
	codeBrowserFailed     = "browser_failed"
)

var (
	// errNotAllowed 同时用于「没有这个名字」与「主人没允许 agent 选用」：措辞完全相同，不泄露 Profile 是否存在。
	errNotAllowed = &link.CtlError{Code: codeProfileNotAllowed,
		Message: "this profile does not exist or the owner has not allowed agents to use it"}
	// errAgentInUse 不带持有方（线程标题与 id），与标记文件「不记接管方」的原则一致。
	errAgentInUse = &link.CtlError{Code: codeProfileInUse,
		Message: "the profile is in use by another orb; use it read-only, or ask the owner to take it over in Oryn"}
	errControlUser = &link.CtlError{Code: codeControlUser,
		Message: "the user is controlling the desktop or answering a desktop_ask_user request; try again after control is handed back"}
	errAutomationOrb = &link.CtlError{Code: codeAutomationOrb,
		Message: "threads started by automation can only switch to no profile"}
)

// agentCaller 校验调用方线程：存在、是工作线程、未归档、属于发起 link 的 orb；否则 forbidden。
func (s *Service) agentCaller(ctx context.Context, orbID, threadID string) error {
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return &link.CtlError{Code: codeForbidden, Message: "calling thread not found"}
	}
	if err != nil {
		return err
	}
	if t.Kind != "work" || t.ArchivedAt != nil || t.OrbID == nil || *t.OrbID != orbID {
		return &link.CtlError{Code: codeForbidden, Message: "calling thread does not belong to this orb"}
	}
	return nil
}

func decodeCtl(params json.RawMessage, v any) error {
	if err := json.Unmarshal(params, v); err != nil {
		return &link.CtlError{Code: link.CodeInvalidParams, Message: err.Error()}
	}
	return nil
}

// controlBusy 报告镜像里的桌面控制状态是否为 user / ask（主人正在操作桌面，不能把浏览器关掉）。
func controlBusy(d db.OrbDesktop) bool {
	if d.Control == nil {
		return false
	}
	var c apigen.OrbDesktopControl
	if json.Unmarshal([]byte(*d.Control), &c) != nil {
		return false
	}
	return c.State == apigen.OrbDesktopControlStateUser || c.State == apigen.OrbDesktopControlStateAsk
}

// OnProfileList 处理 ctl desktop.profile.list：允许 agent 选用的 Profile，加上本 orb 当前绑定的（即使不允许）；
// 按名字排序，不带任何持有方信息。
func (s *Service) OnProfileList(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlProfileListParams
	if err := decodeCtl(params, &p); err != nil {
		return nil, err
	}
	if err := s.agentCaller(ctx, orbID, p.ThreadID); err != nil {
		return nil, err
	}
	// orb 内 agent 只在线程 orb 上（只有 main 屏）
	k := mainKey(orbID)
	d, ok, err := s.getDesktop(ctx, k)
	if err != nil {
		return nil, err
	}
	var cur string
	if ok && d.ProfileID != nil {
		cur = *d.ProfileID
	}
	rows, err := s.st.Q.ListBrowserProfiles(ctx)
	if err != nil {
		return nil, err
	}
	proxies, err := s.st.Q.ListBrowserProxies(ctx)
	if err != nil {
		return nil, err
	}
	proxyNames := make(map[string]string, len(proxies))
	for _, bp := range proxies {
		proxyNames[bp.ID] = bp.Name
	}
	out := apigen.LinkCtlProfileListResult{Profiles: []apigen.LinkCtlProfileListItem{}}
	for _, r := range rows {
		current := r.ID == cur
		if r.AgentSelectable == 0 && !current {
			continue
		}
		it := apigen.LinkCtlProfileListItem{
			Name: r.Name, Current: current, SiteCount: r.SiteCount,
			InUse: heldByOther(r, k),
		}
		if current {
			it.Mode = new(apigen.BrowserProfileAccess(d.ProfileMode))
		}
		if r.ProxyID != nil {
			if name, ok := proxyNames[*r.ProxyID]; ok {
				it.ProxyName = &name
			}
		}
		out.Profiles = append(out.Profiles, it)
	}
	return out, nil
}

// OnProfileUse 处理 ctl desktop.profile.use：按计划第 2 节的规则 1–8 换用 Profile（name 为空串 = 不用），
// 再启动浏览器、等到 DevTools 就绪才应答。这条路径只以 exclusive / readonly 选用，从不接管。
func (s *Service) OnProfileUse(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlProfileUseParams
	if err := decodeCtl(params, &p); err != nil {
		return nil, err
	}
	if err := s.agentCaller(ctx, orbID, p.ThreadID); err != nil {
		return nil, err
	}
	k := mainKey(orbID)
	d, hasDesk, err := s.getDesktop(ctx, k)
	if err != nil {
		return nil, err
	}
	if hasDesk && controlBusy(d) {
		return nil, errControlUser
	}
	readonly := p.Readonly != nil && *p.Readonly
	mode, eventMode := apigen.BrowserProfileModeExclusive, "exclusive"
	if readonly {
		mode, eventMode = apigen.BrowserProfileModeReadonly, "readonly"
	}
	var target db.BrowserProfile
	if p.Name != "" {
		target, err = s.st.Q.GetBrowserProfileByName(ctx, p.Name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotAllowed
		}
		if err != nil {
			return nil, err
		}
		if target.AgentSelectable == 0 {
			return nil, errNotAllowed
		}
		o, err := s.st.Q.GetOrb(ctx, orbID)
		if err != nil {
			return nil, err
		}
		if o.Automation {
			return nil, errAutomationOrb
		}
		if !readonly && heldByOther(target, k) {
			return nil, errAgentInUse
		}
	} else {
		eventMode = "none"
	}
	// none 的事件记在原 Profile 上
	eventProfile := target.ID
	if p.Name == "" && hasDesk && d.ProfileID != nil {
		eventProfile = *d.ProfileID
	}
	if err := s.SetOrbProfile(ctx, orbID, k.Screen, target.ID, mode); err != nil {
		return nil, agentCtlErr(err)
	}
	st, err := s.browser(ctx, k, true)
	if err != nil {
		return nil, &link.CtlError{Code: codeBrowserFailed, Message: "starting the browser failed: " + agentCtlErr(err).Error()}
	}
	if st.Browser != apigen.OrbBrowserStatusRunning {
		return nil, &link.CtlError{Code: codeBrowserFailed, Message: "the browser is " + string(st.Browser) + " after switching the profile"}
	}
	if eventProfile != "" {
		s.event(ctx, eventProfile, k, apigen.BrowserProfileEventAgentSelected, map[string]any{"threadId": p.ThreadID, "mode": eventMode})
	}
	// 出口：换绑定时已经下发并等 orbd 确认（BindingChanged），这里取 orbd 回包里转发器的实际状态
	res := apigen.LinkCtlProfileUseResult{Browser: st.Browser, Proxy: new(orbsock.ProxyLine(st.Proxy))}
	if p.Name != "" {
		// SetOrbProfile 成功即绑定与所请求的一致
		access := apigen.BrowserProfileAccessExclusive
		if readonly {
			access = apigen.BrowserProfileAccessReadonly
		}
		res.Profile = &apigen.LinkCtlProfileUseProfile{Name: target.Name, Mode: access}
	}
	return res, nil
}

// agentCtlErr 把切换与启动浏览器的错误转成 ctl 错误：profile_in_use（切换期间被别的 orb 抢先取得）换成不带持有方的
// 措辞；其它 *Error 保留错误码；orbd 不支持桌面 → not_supported；orb 不可用 → orb_unavailable；orbd 的失败 → browser_failed。
func agentCtlErr(err error) *link.CtlError {
	var ce *link.CtlError
	if errors.As(err, &ce) {
		return ce
	}
	var de *Error
	if errors.As(err, &de) {
		if de.Code == codeProfileInUse {
			return errAgentInUse
		}
		return &link.CtlError{Code: de.Code, Message: de.Message}
	}
	var oe *orbdError
	switch {
	case errors.Is(err, orbs.ErrOrbdOutdated):
		return &link.CtlError{Code: "not_supported", Message: "the desktop is not enabled on this orb"}
	case errors.Is(err, orbs.ErrOrbNotReady):
		return &link.CtlError{Code: "orb_unavailable", Message: "the orb is not ready"}
	case errors.As(err, &oe):
		return &link.CtlError{Code: codeBrowserFailed, Message: oe.Error()}
	}
	return &link.CtlError{Code: link.CodeInternal, Message: err.Error()}
}
