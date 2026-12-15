package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 1Password 代填登录在 orbd 的落点（orbd.sock 的 login.list / login.fill，见 orbsock.MethodLoginList）。
//
// orbd 经自己的 CDP 会话客户端（cdpSession，连 desktop.devtoolsWS，不经前门）选出登录页所在的标签，以该标签的地址转发
// ctl login.list / login.get；控制面核对调用方线程与登录项网址后才给明文。填写在页面的隔离世界（Page.createIsolatedWorld）
// 里进行：页面脚本看不到 orbd 的函数与它记下的字段，值作为 Runtime.callFunctionOn 的参数传入，不拼进脚本源码。
// 每个字段先核对 location.origin 等于控制面给出的 origin、聚焦并选中原内容，再用 Input.insertText 写入（与真实键入
// 一样触发 beforeinput / input，受控输入能拿到值），写后再核对 origin 与焦点；全部写完稍等片刻回读确认值保持住
// （只回布尔）。不提交表单，只处理顶层 frame。明文不进 sock 结果、日志与错误信息，用完即丢弃引用。

// loginCtlTimeout 是 ctl login.list / login.get 的转发上限：控制面可能要先重新登录 1Password 再调 op。
const loginCtlTimeout = 60 * time.Second

// loginSettle 是全部写完到回读确认之间的等待：让页面的 input 处理器（受控输入、格式化、自动跳格）跑完。
const loginSettle = 300 * time.Millisecond

// loginWorldName 是填写用的隔离世界名。
const loginWorldName = "oryn-login"

// handleLoginSock 处理 orbd.sock 的 login.list / login.fill。
func (r *Runtime) handleLoginSock(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method == orbsock.MethodLoginList {
		var p orbsock.LoginListParams
		if err := decodeSock(params, &p); err != nil {
			return nil, err
		}
		if !validThreadID(p.ThreadID) {
			return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "invalid threadId %q", p.ThreadID)
		}
		return r.loginList(ctx, p)
	}
	var p orbsock.LoginFillParams
	if err := decodeSock(params, &p); err != nil {
		return nil, err
	}
	switch {
	case !validThreadID(p.ThreadID):
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "invalid threadId %q", p.ThreadID)
	case strings.TrimSpace(p.ID) == "":
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "missing login item id")
	case !p.Field.Valid():
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "field must be login or otp")
	}
	return r.loginFill(ctx, p)
}

// loginBrowser 检查桌面与控制状态，返回桌面与浏览器级 DevTools 端点。
func (r *Runtime) loginBrowser() (*desktop, string, error) {
	d := r.desk
	if d == nil {
		return nil, "", orbsock.Errorf(orbsock.CodeNotSupported, "the desktop is not enabled on this orb")
	}
	if !d.agentMayFill() {
		return nil, "", errLoginControlUser
	}
	ws := d.devtoolsWS()
	if ws == "" {
		return nil, "", orbsock.Errorf(orbsock.CodeNoBrowser, "the desktop browser is not running; open the login page in the browser first")
	}
	return d, ws, nil
}

var errLoginControlUser = orbsock.Errorf(orbsock.CodeControlUser,
	"the user has taken over the desktop or is asked to operate it; wait until control returns to the agent")

// agentMayFill 在同一次 mu 里检查控制状态并记一次 agent 操作桌面：用户接管或有待答的 desktop_ask_user（user / ask）
// 时返回 false，什么都不记。
func (d *desktop) agentMayFill() bool {
	d.mu.Lock()
	switch d.controlLocked().State {
	case apigen.OrbDesktopControlStateUser, apigen.OrbDesktopControlStateAsk:
		d.mu.Unlock()
		return false
	}
	d.touchAgentUseLocked(time.Now()) // 释放 mu
	return true
}

// loginList 选出登录页标签，以它的地址转发 ctl login.list。
func (r *Runtime) loginList(ctx context.Context, p orbsock.LoginListParams) (any, error) {
	_, ws, err := r.loginBrowser()
	if err != nil {
		return nil, err
	}
	c, err := dialCDP(ctx, ws)
	if err != nil {
		return nil, orbsock.Errorf(orbsock.CodeNoBrowser, "connect to the desktop browser: %v", err)
	}
	defer c.close()
	page, err := pickLoginPage(ctx, c, p.URL)
	if err != nil {
		return nil, err
	}
	raw, err := r.ctlForwardFor(ctx, apigen.MethodLoginList, apigen.LinkCtlLoginListParams{ThreadID: p.ThreadID, URL: page.url}, loginCtlTimeout)
	if err != nil {
		return nil, err
	}
	var res apigen.LinkCtlLoginListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, orbsock.Errorf(orbsock.CodeInternal, "decode login.list result: %v", err)
	}
	if res.Logins == nil {
		res.Logins = []apigen.LinkCtlLoginItem{}
	}
	return res, nil
}

// loginPage 是选中的登录页标签；sessionID 是 flatten 会话（只在 login.fill 用到）。
type loginPage struct {
	targetID, url, origin, sessionID string
}

// cdpTargetInfo 是 Target.getTargets 的一项。
type cdpTargetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
}

// pickLoginPage 选出登录页所在的标签并附着（flatten 会话）：want 非空时按 origin 匹配、优先完全相同的地址（不计片段），
// 仍有多个时只留可见的；want 为空时取唯一可见（document.visibilityState = visible）的 http(s) 页面标签。
// 没有或多于一个时回 no_page / ambiguous_page，消息里只列 origin。
func pickLoginPage(ctx context.Context, c *cdpSession, want string) (loginPage, error) {
	var res struct {
		TargetInfos []cdpTargetInfo `json:"targetInfos"`
	}
	if err := c.call(ctx, "", "Target.getTargets", nil, &res); err != nil {
		return loginPage{}, orbsock.Errorf(orbsock.CodeNoBrowser, "list browser tabs: %v", err)
	}
	var pages []loginPage
	for _, t := range res.TargetInfos {
		if t.Type != "page" {
			continue
		}
		if o, ok := webOrigin(t.URL); ok {
			pages = append(pages, loginPage{targetID: t.TargetID, url: t.URL, origin: o})
		}
	}
	cands := pages
	if want != "" {
		wo, ok := webOrigin(want)
		if !ok {
			return loginPage{}, orbsock.Errorf(orbsock.CodeInvalidParams, "url must be an http(s) address")
		}
		cands = nil
		var exact []loginPage
		for _, pg := range pages {
			if pg.origin != wo {
				continue
			}
			cands = append(cands, pg)
			if stripFragment(pg.url) == stripFragment(want) {
				exact = append(exact, pg)
			}
		}
		if len(exact) > 0 {
			cands = exact
		}
		if len(cands) == 0 {
			return loginPage{}, orbsock.Errorf(orbsock.CodeNoPage, "no open tab is on %s%s", wo, openOrigins(pages))
		}
	}
	if want != "" && len(cands) == 1 {
		pg := cands[0]
		sid, err := attachPage(ctx, c, pg.targetID)
		if err != nil {
			return loginPage{}, err
		}
		pg.sessionID = sid
		return pg, nil
	}
	var visible []loginPage
	for _, pg := range cands {
		sid, err := attachPage(ctx, c, pg.targetID)
		if err != nil {
			return loginPage{}, err
		}
		var v struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		if err := c.call(ctx, sid, "Runtime.evaluate", map[string]any{"expression": "document.visibilityState", "returnByValue": true}, &v); err == nil && v.Result.Value == "visible" {
			pg.sessionID = sid
			visible = append(visible, pg)
		} else {
			_ = c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": sid}, nil)
		}
	}
	switch {
	case len(visible) == 1:
		return visible[0], nil
	case len(visible) > 1:
		return loginPage{}, orbsock.Errorf(orbsock.CodeAmbiguousPage, "several tabs are visible%s; pass url to pick the login page", openOrigins(visible))
	case want != "":
		return loginPage{}, orbsock.Errorf(orbsock.CodeAmbiguousPage, "several tabs are on %s and none is visible; bring the login page to the front or pass its full url", cands[0].origin)
	default:
		return loginPage{}, orbsock.Errorf(orbsock.CodeNoPage, "no visible http(s) tab%s; open the login page in the desktop browser first", openOrigins(pages))
	}
}

// attachPage 以 flatten 方式附着到页面，返回 sessionId。
func attachPage(ctx context.Context, c *cdpSession, targetID string) (string, error) {
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &res); err != nil {
		return "", orbsock.Errorf(orbsock.CodeNoPage, "attach to the tab: %v", err)
	}
	return res.SessionID, nil
}

// webOrigin 返回 http(s) 地址的 origin（小写主机，去掉默认端口）；不是 http(s) 时 ok 为 false。
func webOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && !(u.Scheme == "http" && port == "80") && !(u.Scheme == "https" && port == "443") {
		host += ":" + port
	}
	return u.Scheme + "://" + host, true
}

func stripFragment(raw string) string {
	s, _, _ := strings.Cut(raw, "#")
	return s
}

// openOrigins 把标签的 origin（去重排序）写成「 (open tabs: a, b)」；没有标签时为空串。
func openOrigins(pages []loginPage) string {
	var os []string
	for _, pg := range pages {
		if !slices.Contains(os, pg.origin) {
			os = append(os, pg.origin)
		}
	}
	if len(os) == 0 {
		return ""
	}
	slices.Sort(os)
	return " (open tabs: " + strings.Join(os, ", ") + ")"
}

// ---- 填写 ----

// loginFound 是 loginFindJS 的结果：Fields 是找到的字段（username / password / otp），Cells 是分格 OTP 的格数（单个
// 输入框为 0）。
type loginFound struct {
	Origin string   `json:"origin"`
	Fields []string `json:"fields"`
	Cells  int      `json:"cells"`
}

// loginStep 是一次写入：字段 name 的第 index 个元素（分格 OTP 才有多个）写入 value。
type loginStep struct {
	name  string
	index int
	value string
}

// loginFill 在登录页上填写 ctl login.get 取回的用户名与密码或一次性密码。
func (r *Runtime) loginFill(ctx context.Context, p orbsock.LoginFillParams) (any, error) {
	d, ws, err := r.loginBrowser()
	if err != nil {
		return nil, err
	}
	c, err := dialCDP(ctx, ws)
	if err != nil {
		return nil, orbsock.Errorf(orbsock.CodeNoBrowser, "connect to the desktop browser: %v", err)
	}
	defer c.close()
	page, err := pickLoginPage(ctx, c, p.URL)
	if err != nil {
		return nil, err
	}
	w, err := openLoginWorld(ctx, c, page.sessionID)
	if err != nil {
		return nil, err
	}
	defer w.cleanup()
	// 先找字段：页面上没有可填的字段时不必向控制面取明文。
	var found loginFound
	if err := w.run(ctx, loginFindJS, []any{string(p.Field)}, &found); err != nil {
		return nil, orbsock.Errorf(orbsock.CodeFillFailed, "inspect the page: %v", err)
	}
	if len(found.Fields) == 0 {
		what := "username or password"
		if p.Field == apigen.LoginFieldOtp {
			what = "one-time code"
		}
		return nil, orbsock.Errorf(orbsock.CodeNoField, "no visible, editable %s field on %s (only the top-level frame is searched; forms inside iframes are not supported)", what, found.Origin)
	}
	raw, err := r.ctlForwardFor(ctx, apigen.MethodLoginGet, apigen.LinkCtlLoginGetParams{
		ThreadID: p.ThreadID, ID: p.ID, Field: p.Field, URL: page.url,
	}, loginCtlTimeout)
	if err != nil {
		return nil, err
	}
	var cred apigen.LinkCtlLoginGetResult
	err = json.Unmarshal(raw, &cred)
	clear(raw)
	if err != nil {
		return nil, orbsock.Errorf(orbsock.CodeInternal, "decode login.get result")
	}
	steps, filled, note, err := loginSteps(found, &cred)
	cred = apigen.LinkCtlLoginGetResult{Origin: cred.Origin}
	defer clear(steps)
	if err != nil {
		return nil, err
	}
	if !d.agentMayFill() {
		return nil, errLoginControlUser
	}
	if err := w.write(ctx, cred.Origin, steps); err != nil {
		return nil, err
	}
	return orbsock.LoginFillResult{Origin: cred.Origin, Filled: filled, Note: note}, nil
}

// loginSteps 把找到的字段与取回的值配成写入步骤；cred 的明文只复制进步骤，不进返回的错误。
func loginSteps(found loginFound, cred *apigen.LinkCtlLoginGetResult) ([]loginStep, []string, string, error) {
	if found.Origin != cred.Origin {
		return nil, nil, "", orbsock.Errorf(orbsock.CodeOriginMismatch, "the page is on %s but the login item was released for %s", found.Origin, cred.Origin)
	}
	var steps []loginStep
	var filled []string
	has := func(name string) bool { return slices.Contains(found.Fields, name) }
	if slices.Contains(found.Fields, orbsock.LoginFilledOTP) {
		if cred.Otp == nil || *cred.Otp == "" {
			return nil, nil, "", orbsock.Errorf(orbsock.CodeNoField, "the login item returned no one-time code")
		}
		if found.Cells == 0 {
			steps = append(steps, loginStep{name: orbsock.LoginFilledOTP, value: *cred.Otp})
		} else {
			chars := []rune(*cred.Otp)
			if len(chars) != found.Cells {
				return nil, nil, "", orbsock.Errorf(orbsock.CodeNoField, "the page has %d one-time code boxes but the code has %d characters", found.Cells, len(chars))
			}
			for i, ch := range chars {
				steps = append(steps, loginStep{name: orbsock.LoginFilledOTP, index: i, value: string(ch)})
			}
		}
		return steps, []string{orbsock.LoginFilledOTP}, "", nil
	}
	if has(orbsock.LoginFilledUsername) && cred.Username != nil && *cred.Username != "" {
		steps = append(steps, loginStep{name: orbsock.LoginFilledUsername, value: *cred.Username})
		filled = append(filled, orbsock.LoginFilledUsername)
	}
	if has(orbsock.LoginFilledPassword) && cred.Password != nil && *cred.Password != "" {
		steps = append(steps, loginStep{name: orbsock.LoginFilledPassword, value: *cred.Password})
		filled = append(filled, orbsock.LoginFilledPassword)
	}
	if len(steps) == 0 {
		return nil, nil, "", orbsock.Errorf(orbsock.CodeNoField, "the login item has no value for the %s field on this page", strings.Join(found.Fields, " / "))
	}
	note := ""
	switch {
	case !has(orbsock.LoginFilledPassword):
		note = "only a username field is on this page (multi-step sign-in): submit it, then call fill again on the password step"
	case !slices.Contains(filled, orbsock.LoginFilledPassword):
		note = "the login item has no password; only the username was filled"
	case !has(orbsock.LoginFilledUsername):
		note = "only a password field is on this page; the username step is probably already done"
	case !slices.Contains(filled, orbsock.LoginFilledUsername):
		note = "the login item has no username; only the password was filled"
	}
	return steps, filled, note, nil
}

// loginWorld 是登录页顶层 frame 里的隔离世界。
type loginWorld struct {
	c     *cdpSession
	sess  string
	ctxID int
}

// openLoginWorld 在页面的顶层 frame 里建一个隔离世界。
func openLoginWorld(ctx context.Context, c *cdpSession, sess string) (*loginWorld, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := c.call(ctx, sess, "Page.getFrameTree", nil, &tree); err != nil {
		return nil, orbsock.Errorf(orbsock.CodeFillFailed, "read the page frames: %v", err)
	}
	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := c.call(ctx, sess, "Page.createIsolatedWorld", map[string]any{
		"frameId": tree.FrameTree.Frame.ID, "worldName": loginWorldName, "grantUniveralAccess": false,
	}, &world); err != nil {
		return nil, orbsock.Errorf(orbsock.CodeFillFailed, "prepare the page: %v", err)
	}
	return &loginWorld{c: c, sess: sess, ctxID: world.ExecutionContextID}, nil
}

// errLoginScript 表示页面里的函数抛了异常或执行上下文没了（多半是页面跳转了）；不带细节，参数里可能有明文。
var errLoginScript = errors.New("the page changed while filling (navigated or re-rendered)")

// run 在隔离世界里调用函数 fn，args 作为参数（按值）传入，返回值按值解码进 out。
func (w *loginWorld) run(ctx context.Context, fn string, args []any, out any) error {
	cargs := make([]map[string]any, len(args))
	for i, a := range args {
		cargs[i] = map[string]any{"value": a}
	}
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	err := w.c.call(ctx, w.sess, "Runtime.callFunctionOn", map[string]any{
		"functionDeclaration": fn, "executionContextId": w.ctxID, "arguments": cargs, "returnByValue": true,
	}, &res)
	clear(cargs)
	if err != nil || len(res.ExceptionDetails) > 0 {
		return errLoginScript
	}
	if out != nil {
		if err := json.Unmarshal(res.Result.Value, out); err != nil {
			return errLoginScript
		}
	}
	return nil
}

// write 逐个字段写入：核对 origin、聚焦并选中原内容、Input.insertText、写后核对 origin 与焦点；全部写完等 loginSettle
// 后回读确认值保持住。
func (w *loginWorld) write(ctx context.Context, origin string, steps []loginStep) error {
	check := func(what string, verdict string) error {
		switch verdict {
		case "":
			return nil
		case "origin":
			return orbsock.Errorf(orbsock.CodeOriginMismatch, "the page left %s while filling", origin)
		case "focus":
			return orbsock.Errorf(orbsock.CodeFillFailed, "the %s field lost focus while filling; nothing was submitted", what)
		default:
			return orbsock.Errorf(orbsock.CodeFillFailed, "the %s field disappeared while filling (the page re-rendered or navigated)", what)
		}
	}
	verify := []any{origin}
	defer clear(verify)
	for _, s := range steps {
		var v string
		if err := w.run(ctx, loginFocusJS, []any{origin, s.name, s.index}, &v); err != nil {
			return orbsock.Errorf(orbsock.CodeFillFailed, "%s field: %v", s.name, err)
		}
		if err := check(s.name, v); err != nil {
			return err
		}
		if err := w.c.call(ctx, w.sess, "Input.insertText", map[string]any{"text": s.value}, nil); err != nil {
			return orbsock.Errorf(orbsock.CodeFillFailed, "type into the %s field failed", s.name)
		}
		if err := w.run(ctx, loginAfterJS, []any{origin, s.name, s.index}, &v); err != nil {
			return orbsock.Errorf(orbsock.CodeFillFailed, "%s field: %v", s.name, err)
		}
		if err := check(s.name, v); err != nil {
			return err
		}
		verify = append(verify, s.name, s.index, s.value)
	}
	select {
	case <-time.After(loginSettle):
	case <-ctx.Done():
		return ctx.Err()
	}
	var ok bool
	if err := w.run(ctx, loginVerifyJS, verify, &ok); err != nil {
		return orbsock.Errorf(orbsock.CodeFillFailed, "check the filled values: %v", err)
	}
	if !ok {
		return orbsock.Errorf(orbsock.CodeFillFailed, "the filled values did not stick (the page cleared, reformatted or re-rendered the fields, or left %s)", origin)
	}
	return nil
}

// cleanup 丢掉隔离世界里记下的字段引用（尽力而为，页面已跳转时无所谓）。
func (w *loginWorld) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), cdpTimeout)
	defer cancel()
	_ = w.run(ctx, loginCleanupJS, nil, nil)
}

// ---- 隔离世界里的函数（Runtime.callFunctionOn 的 functionDeclaration；值只经参数传入） ----

// loginFindJS(kind) 在顶层 frame 里找字段，把元素记在隔离世界的 globalThis.__orynLogin（页面脚本看不到），返回
// loginFound。kind = login：密码框（可见、可编辑的 input[type=password]，优先 autocomplete=current-password）与其前
// 面的用户名框（email / text / tel，参考 autocomplete=username / email、name / id / placeholder / aria-label 关键词、
// 同一表单）；没有密码框时只找用户名框（多步登录页）。kind = otp：autocomplete=one-time-code 的输入框，否则连续 ≥4 个
// maxlength=1 的分格输入，否则按关键词认的单个输入框。
const loginFindJS = `function (kind) {
	const USER = /user|login|e-?mail|account|identifier|phone|mobile|账号|帐号|用户|邮箱|手机/i;
	const OTP = /otp|one.?time|totp|2fa|mfa|two.?factor|verif|passcode|security.?code|auth.?code|code|token|pin|验证码|动态码|校验码/i;
	const NOT = /search|query|zip|postal|country|promo|coupon|captcha|address|city/i;
	const hint = (el) => [el.name, el.id, el.getAttribute("placeholder"), el.getAttribute("aria-label")].filter(Boolean).join(" ");
	const ac = (el) => (el.getAttribute("autocomplete") || "").toLowerCase().split(/\s+/);
	const usable = (el) => {
		if (!el.isConnected || el.disabled || el.readOnly) return false;
		if (typeof el.checkVisibility === "function" && !el.checkVisibility({ visibilityProperty: true, checkVisibilityCSS: true })) return false;
		const r = el.getBoundingClientRect();
		if (r.width < 2 || r.height < 2) return false;
		return r.right + window.scrollX > 0 && r.bottom + window.scrollY > 0;
	};
	const inputs = Array.from(document.querySelectorAll("input")).filter(usable);
	const before = (a, b) => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
	const out = { origin: location.origin, fields: [], cells: 0 };
	const store = {};
	if (kind === "otp") {
		const single = inputs.filter((el) => ["text", "tel", "number", "password"].includes(el.type));
		const marked = single.find((el) => ac(el).includes("one-time-code") && el.maxLength !== 1);
		let cells = null;
		if (!marked) {
			// 分格：文档顺序上相邻、父元素或祖父元素相同的 maxlength=1 输入框，至少 4 格。
			const cell = (el) => single.includes(el) && el.maxLength === 1;
			const near = (a, b) => a.parentElement === b.parentElement || (a.parentElement && b.parentElement && a.parentElement.parentElement === b.parentElement.parentElement);
			let run = [];
			for (const el of inputs) {
				if (cell(el) && run.length > 0 && near(el, run[run.length - 1])) {
					run.push(el);
					continue;
				}
				if (run.length >= 4) break;
				run = cell(el) ? [el] : [];
			}
			if (run.length >= 4) cells = run;
		}
		let pick = marked;
		if (!pick && !cells) {
			pick = single.find((el) => el.type !== "password" && OTP.test(hint(el)) && !NOT.test(hint(el)));
		}
		if (cells) {
			store.otp = cells;
			out.cells = cells.length;
			out.fields.push("otp");
		} else if (pick) {
			store.otp = [pick];
			out.fields.push("otp");
		}
	} else {
		const pws = inputs.filter((el) => el.type === "password");
		const pw = pws.find((el) => ac(el).includes("current-password")) || pws.find((el) => !ac(el).includes("new-password")) || pws[0];
		const score = (el) => {
			if (!["text", "email", "tel"].includes(el.type)) return -1;
			const a = ac(el), h = hint(el);
			if (a.includes("one-time-code") || NOT.test(h)) return -1;
			let s = 0;
			if (a.includes("username") || a.includes("email")) s += 100;
			if (el.type === "email") s += 30;
			if (USER.test(h)) s += 20;
			if (pw && pw.form && el.form === pw.form) s += 10;
			return s;
		};
		let user = null, best = 0;
		for (const el of inputs) {
			if (pw && !before(el, pw)) continue;
			const s = score(el);
			// 有密码框时同分取离它最近的（文档顺序靠后的）；只有用户名框时要有明确的信号（autocomplete、email 类型或关键词）。
			if (s > 0 && (pw ? s >= best : s > best && s >= 20)) {
				user = el;
				best = s;
			}
		}
		if (user) {
			store.username = [user];
			out.fields.push("username");
		}
		if (pw) {
			store.password = [pw];
			out.fields.push("password");
		}
	}
	globalThis.__orynLogin = store;
	return out;
}`

// loginFocusJS(origin, name, index) 核对 origin、聚焦字段并选中原内容；返回 ""（可以写）、"origin"、"gone" 或 "focus"。
const loginFocusJS = `function (origin, name, index) {
	if (location.origin !== origin) return "origin";
	const list = (globalThis.__orynLogin || {})[name] || [];
	const el = list[index];
	if (!el || !el.isConnected) return "gone";
	el.focus();
	try { el.select(); } catch (e) {}
	if (el.value) { try { document.execCommand("selectAll"); } catch (e) {} }
	return document.activeElement === el ? "" : "focus";
}`

// loginAfterJS(origin, name, index) 写后核对 origin 与焦点：焦点仍在该字段；分格 OTP 写一格后页面常把焦点移到下一格
// 或移出（填满后自动提交），只核对 origin。
const loginAfterJS = `function (origin, name, index) {
	if (location.origin !== origin) return "origin";
	const list = (globalThis.__orynLogin || {})[name] || [];
	const el = list[index];
	if (!el || !el.isConnected) return "gone";
	if (list.length > 1) return "";
	return document.activeElement === el ? "" : "focus";
}`

// loginVerifyJS(origin, name, index, value, …) 回读确认每个字段的值保持住，只回布尔。
const loginVerifyJS = `function (origin, ...steps) {
	if (location.origin !== origin) return false;
	const store = globalThis.__orynLogin || {};
	for (let i = 0; i + 2 < steps.length; i += 3) {
		const el = (store[steps[i]] || [])[steps[i + 1]];
		if (!el || !el.isConnected || el.value !== steps[i + 2]) return false;
	}
	return true;
}`

// loginCleanupJS 丢掉记下的字段引用。
const loginCleanupJS = `function () { delete globalThis.__orynLogin; }`
