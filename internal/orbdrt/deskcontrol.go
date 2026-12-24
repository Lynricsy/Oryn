package orbdrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 桌面控制状态（docs/protocol.md「桌面控制状态」）：orbd 是唯一权威，状态随 desktop.state 上报，
// 所有观看者（任意设备）与 `oryn orb desktop status` 看到的是同一份。
//
//	ask   有待答的 desktop_ask_user 请求（oryn-orb.ts 注册的工具，经 ctx.ui.select 阻塞）；
//	user  用户经 POST /desktop/control/take 接管；
//	agent 本 orb 上有线程处于回合中（见 agent_start / agent_end），用户未接管；
//	idle  其余。
//
// 用户持有控制（userHeld）期间 CDP 前门挂起 agent 的浏览器命令（cdpfront.go）；接管与交还时若有线程在工作，
// 经 steer 通知 agent。computer 工具直接作用于 X 显示、无法拦截，steer 是它唯一的约束手段。
//
// agentUsing 与 state 独立，表示 agent 最近确实操作过这块屏：CDP 前门转发了客户端的命令，或线程 eval 的实时输出里
// 出现了新的 computer 调用（statusEvents 的 op=computer）。连续 AgentUse 没有新操作即清除。state=agent 只说明
// 有线程在回合中，Web 的「Agent 正在用电脑」以两者同时成立为准。

// DeskControlTimings 是桌面控制的时限。
type DeskControlTimings struct {
	// UserIdle：接管后这么久没有续期即自动交还。Web 在用户有输入时至多每 30s 续期一次，因此它衡量的是
	// 「用户离开了多久」。10 分钟足够完成登录、二次验证、支付确认这类人工步骤（通常 1–3 分钟），
	// 又不至于让忘记交还的接管把 agent 长时间挡在门外。
	UserIdle time.Duration
	// ViewerGrace：所有桌面观看者断开满这么久即自动交还。60s 覆盖页面刷新、网络抖动与移动端短暂切到后台。
	ViewerGrace time.Duration
	// CDPHold：用户持有控制时 CDP 前门挂起单条命令的上限。45s 低于常见 CDP 客户端的协议超时（Puppeteer 180s），
	// agent 因此拿到的是一条说明原因的错误，而不是含糊的超时。
	CDPHold time.Duration
	// AgentUse：agent 最后一次操作桌面之后 agentUsing 保持这么久（0 取默认值）。agent 两步操作之间要等模型思考，
	// 通常十几到几十秒；60s 让连续操作期间不闪断，停手之后一分钟内收起。
	AgentUse time.Duration
}

var defaultDeskControlTimings = DeskControlTimings{
	UserIdle: 10 * time.Minute, ViewerGrace: 60 * time.Second, CDPHold: 45 * time.Second, AgentUse: 60 * time.Second,
}

// desktop_ask_user 的请求格式（oryn-orb.ts、web/src/lib/desktop-ask.ts 与此处三处一致，见 docs/protocol.md）：
// 标题「需要你操作桌面（<事项>）：<原因>」（other 不带括号），选项恰为「完成」「跳过」。
const (
	askOptionDone = "完成"
	askOptionSkip = "跳过"
	// askReasonMax 是上报原因的上限（按字符）。
	askReasonMax = 500
)

var askTitleRe = regexp.MustCompile(`^需要你操作桌面(?:（(登录|输入验证码|人工验证)）)?：([\s\S]+)$`)

var askKindByLabel = map[string]apigen.OrbDesktopAskKind{
	"":      apigen.OrbDesktopAskKindOther,
	"登录":    apigen.OrbDesktopAskKindSignIn,
	"输入验证码": apigen.OrbDesktopAskKindCode,
	"人工验证":  apigen.OrbDesktopAskKindCheck,
}

// parseDesktopAsk 识别 desktop_ask_user 发出的 select 请求。
func parseDesktopAsk(title string, options []string) (apigen.OrbDesktopAskKind, string, bool) {
	if !slices.Equal(options, []string{askOptionDone, askOptionSkip}) {
		return "", "", false
	}
	m := askTitleRe.FindStringSubmatch(title)
	if m == nil {
		return "", "", false
	}
	reason := m[2]
	if utf8.RuneCountInString(reason) > askReasonMax {
		reason = string([]rune(reason)[:askReasonMax])
	}
	return askKindByLabel[m[1]], reason, true
}

// 发给 agent 的 steer 文本。
const (
	steerUserTook = "[Oryn] 用户接管了桌面（Desktop 面板）。在用户交还之前不要操作桌面：browser 工具的命令会被挂起，" +
		"最多等 45 秒后报错；computer 工具与其它 GUI 操作不会被拦截，也不要使用。可以先做与桌面无关的工作，或等用户交还后再继续。"
	steerUserReleased = "[Oryn] 用户交还了桌面控制，可以继续操作桌面。用户可能改动过页面，继续之前先确认当前状态。"
	steerAutoReleased = "[Oryn] 用户的桌面接管因长时间无操作或观看者全部断开而自动结束，可以继续操作桌面。用户可能改动过页面，继续之前先确认当前状态。"
)

type deskAsk struct {
	seq int
	v   apigen.OrbDesktopAsk
}

// deskControl 是控制状态的原始数据，受 desktop.mu 保护。
type deskControl struct {
	userHeld      bool
	since         time.Time // 接管时间
	renewed       time.Time // 最近一次接管或续期
	viewers       int
	noViewerSince time.Time // viewers 降到 0 的时间
	working       map[string]bool
	asks          map[string]deskAsk // requestId →
	seq           int
	// using：agent 最近操作过桌面（agentUsing），usedAt 是最后一次操作的时间，见 touchAgentUseLocked。
	using  bool
	usedAt time.Time
	// computerSeen：线程 id → eval 调用 id → 已见到的 computer 调用数。回合结束或进程退出时清掉该线程的记录。
	computerSeen map[string]map[string]int
	timer        *time.Timer
	gen          int // 自动交还计时器的代数：旧计时器触发时直接返回
	// hold 是持有代际：每次接管、续期与交还加一。演示开录失败时据此判断本次代为接管的控制是否原样未动（deskdemo.go startDemo）。
	hold int
	// recording：录制器有录制在进行或正在开始（deskrecord.go 在 deskRecorder.mu 下维护）。为 true 时，会放开人工输入的
	// 变化（needRecordStop）要先结束录制再生效，见 takeControl 与 changeControl。
	recording bool
	// demo：演示录制（M47，deskdemo.go；录制器在 deskRecorder.mu 下维护），进行中或已结束待取走；nil = 没有。
	// 进行中时，交还（含自动交还）要先结束它再生效，见 releaseControl 与 controlTimerFired。
	demo *deskDemo
}

// controlLocked 返回控制状态的对外形态。调用方持有 mu。
func (d *desktop) controlLocked() apigen.OrbDesktopControl {
	return d.ctl.view()
}

// view 返回 c 的对外形态。
func (c *deskControl) view() apigen.OrbDesktopControl {
	out := apigen.OrbDesktopControl{State: apigen.OrbDesktopControlStateIdle, UserHeld: c.userHeld}
	if c.userHeld {
		out.UserSince = new(c.since.UnixMilli())
	}
	if c.using {
		out.AgentUsing = new(true)
	}
	switch {
	case len(c.asks) > 0:
		out.State = apigen.OrbDesktopControlStateAsk
		var first *deskAsk
		for _, a := range c.asks {
			if first == nil || a.seq < first.seq {
				first = &a
			}
		}
		out.Ask = new(first.v)
	case c.userHeld:
		out.State = apigen.OrbDesktopControlStateUser
	case len(c.working) > 0:
		out.State = apigen.OrbDesktopControlStateAgent
	}
	if c.demo != nil {
		out.Demo = c.demo.view()
	}
	return out
}

// needRecordStop 报告控制状态从 before 变成 after 时是否要先结束录制（M25 计划 3.5）：进入 user / ask 时网页放开
// 人工输入（登录、验证码、支付确认），agent → idle（回合结束）后面板也放开输入，这些输入不能录进视频。
func needRecordStop(before, after apigen.OrbDesktopControlState) bool {
	switch after {
	case apigen.OrbDesktopControlStateUser, apigen.OrbDesktopControlStateAsk:
		return true
	case apigen.OrbDesktopControlStateIdle:
		return before == apigen.OrbDesktopControlStateAgent
	}
	return false
}

// workingLocked 返回正在工作的线程（按 id 排序，steer 顺序稳定）。调用方持有 mu。
func (d *desktop) workingLocked() []string {
	return slices.Sorted(maps.Keys(d.ctl.working))
}

// takeControl 由用户接管桌面；已接管时只续期。新接管时 steer 正在工作的线程。
// 新接管且有录制在进行时，先不持 mu 结束录制（等 ffmpeg 退出），再接管并上报：网页看到 user 时录制已经结束。
func (d *desktop) takeControl() {
	d.mu.Lock()
	for d.ctl.recording && !d.ctl.userHeld {
		d.mu.Unlock()
		d.rec.stopForControl()
		d.mu.Lock()
	}
	steer := d.takeLocked(time.Now())
	d.unlockAndEmit()
	d.r.steer(steer, steerUserTook)
}

// takeLocked 登记用户接管（已接管时只续期）：刷新续期时间、持有代际与自动交还计时器，返回新接管时要 steer 的线程
// （调用方放开 mu 后 steer）。调用方持有 mu，且已确认没有普通录制在进行或已由用户持有（见 takeControl、startDemo）。
func (d *desktop) takeLocked(now time.Time) []string {
	c := &d.ctl
	var steer []string
	if !c.userHeld {
		c.userHeld, c.since = true, now
		steer = d.workingLocked()
		d.bumpLocked()
	}
	c.renewed = now
	c.hold++
	d.activeLocked(now)
	d.armControlTimerLocked(now)
	return steer
}

// releaseControl 交还控制（auto 为自动交还）；未持有时无操作。交还时 steer 仍在工作的线程。
// 有演示录制在进行时，先不持 mu 结束它（等 ffmpeg 退出），再交还并上报：网页看到交还时演示录制已经结束。
func (d *desktop) releaseControl(auto bool) {
	d.mu.Lock()
	for d.ctl.userHeld && d.demoRecordingLocked() {
		d.mu.Unlock()
		d.rec.stopDemoForControl()
		d.mu.Lock()
	}
	if !d.ctl.userHeld {
		d.mu.Unlock()
		return
	}
	steer := d.releaseLocked()
	d.activeLocked(time.Now())
	d.unlockAndEmit()
	msg := steerUserReleased
	if auto {
		msg = steerAutoReleased
	}
	d.r.steer(steer, msg)
}

// releaseLocked 清除用户控制并停掉计时器，返回要 steer 的线程。调用方持有 mu。
func (d *desktop) releaseLocked() []string {
	c := &d.ctl
	c.userHeld, c.since = false, time.Time{}
	c.hold++
	c.gen++
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	d.bumpLocked()
	return d.workingLocked()
}

// controlDeadlineLocked 返回自动交还的时间：最近续期 + UserIdle；没有观看者时另取
// max(最后一个观看者断开, 接管时间) + ViewerGrace 中较早者。调用方持有 mu。
func (d *desktop) controlDeadlineLocked() time.Time {
	c := &d.ctl
	dl := c.renewed.Add(d.ctlT.UserIdle)
	if c.viewers == 0 {
		base := c.noViewerSince
		if c.since.After(base) {
			base = c.since
		}
		if g := base.Add(d.ctlT.ViewerGrace); g.Before(dl) {
			dl = g
		}
	}
	return dl
}

// armControlTimerLocked 按当前条件重设自动交还计时器。调用方持有 mu。
func (d *desktop) armControlTimerLocked(now time.Time) {
	c := &d.ctl
	c.gen++
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if !c.userHeld {
		return
	}
	gen := c.gen
	c.timer = time.AfterFunc(d.controlDeadlineLocked().Sub(now), func() { d.controlTimerFired(gen) })
}

func (d *desktop) controlTimerFired(gen int) {
	d.mu.Lock()
	c := &d.ctl
	for {
		if gen != c.gen || !c.userHeld {
			d.mu.Unlock()
			return
		}
		if now := time.Now(); now.Before(d.controlDeadlineLocked()) {
			d.armControlTimerLocked(now)
			d.mu.Unlock()
			return
		}
		if !d.demoRecordingLocked() {
			break
		}
		// 自动交还同样先结束演示录制，再按当时的状态重新判断
		d.mu.Unlock()
		d.rec.stopDemoForControl()
		d.mu.Lock()
	}
	d.log.Info("desktop control released automatically", "viewers", c.viewers)
	steer := d.releaseLocked()
	d.unlockAndEmit()
	d.r.steer(steer, steerAutoReleased)
}

// viewerJoin / viewerLeft 由 desk 流在对接 Xvnc 前后调用。观看者数只在 screens[] 里上报（单屏 orb 的快照不变）。
// viewerJoin 与「是否已置 parked」的检查在同一把 mu 里：已置 parked 返回 false，什么都不记（desk 流重新 ensure）。
func (d *desktop) viewerJoin() bool {
	d.mu.Lock()
	if d.parked {
		d.mu.Unlock()
		return false
	}
	now := time.Now()
	d.ctl.viewers++
	d.activeLocked(now)
	d.armControlTimerLocked(now)
	d.unlockAndEmit()
	return true
}

// viewerUndo 撤销一次没对接上的 viewerJoin：不算「观看者断开」（不动 noViewerSince）。
func (d *desktop) viewerUndo() {
	d.mu.Lock()
	d.ctl.viewers--
	d.armControlTimerLocked(time.Now())
	d.unlockAndEmit()
}

func (d *desktop) viewerLeft() {
	d.mu.Lock()
	now := time.Now()
	d.ctl.viewers--
	if d.ctl.viewers == 0 {
		d.ctl.noViewerSince = now
	}
	d.activeLocked(now)
	d.armControlTimerLocked(now)
	d.unlockAndEmit()
}

// waitUserRelease 在用户持有控制时等待交还，至多 max；返回是否已不再持有。
func (d *desktop) waitUserRelease(ctx context.Context, max time.Duration) bool {
	tm := time.NewTimer(max)
	defer tm.Stop()
	for {
		d.mu.Lock()
		held, ch := d.ctl.userHeld, d.changed
		d.mu.Unlock()
		if !held {
			return true
		}
		select {
		case <-ch:
		case <-tm.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

func (d *desktop) userHeld() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ctl.userHeld
}

// ---- agent 帧观察 ----

// agentFrameHead 是控制状态关心的 omp 帧字段。
type agentFrameHead struct {
	ID         string   `json:"id"`
	Method     string   `json:"method"`
	Title      string   `json:"title"`
	Options    []string `json:"options"`
	TargetID   string   `json:"targetId"`
	IsTerminal *bool    `json:"isTerminal"`
}

// evalComputerMarker 是 eval 实时输出里 computer 调用的状态事件（omp 以 JSON.stringify 输出，紧凑无空格）。
// 输出文本与代码里的同样字样被转义成 \"op\":\"computer\"，不会命中。
var evalComputerMarker = []byte(`"op":"computer"`)

// evalUpdate 是 tool_execution_update 帧里 computer 调用计数关心的字段。
type evalUpdate struct {
	ToolCallID    string `json:"toolCallId"`
	PartialResult struct {
		Details struct {
			Cells []struct {
				StatusEvents []struct {
					Op string `json:"op"`
				} `json:"statusEvents"`
			} `json:"cells"`
		} `json:"details"`
	} `json:"partialResult"`
}

// observeAgentFrame 处理 omp → 控制面的帧：agent_start / agent_end 维护「工作中」，
// desktop_ask_user 的 select 请求登记为待答，cancel 撤销；tool_execution_update 里新出现的 computer 调用
// 记一次 agent 使用桌面（observeEvalComputer）。其余类型不解析。
func (d *desktop) observeAgentFrame(threadID, typ string, frame []byte) {
	switch typ {
	case "agent_start", "agent_end", "extension_ui_request":
	case "tool_execution_update":
		d.observeEvalComputer(threadID, frame)
		return
	default:
		return
	}
	var h agentFrameHead
	if json.Unmarshal(frame, &h) != nil {
		return
	}
	d.changeControl(func(c *deskControl) {
		switch typ {
		case "agent_start":
			if c.working == nil {
				c.working = map[string]bool{}
			}
			c.working[threadID] = true
		case "agent_end":
			// 与控制面 threads/live.go 一致：isTerminal=false 的 agent_end 不结束回合
			if h.IsTerminal == nil || *h.IsTerminal {
				delete(c.working, threadID)
				delete(c.computerSeen, threadID)
			}
		case "extension_ui_request":
			switch {
			case h.Method == "cancel" && h.TargetID != "":
				delete(c.asks, h.TargetID)
			case h.Method == "select" && h.ID != "":
				kind, reason, ok := parseDesktopAsk(h.Title, h.Options)
				if !ok {
					break
				}
				if c.asks == nil {
					c.asks = map[string]deskAsk{}
				}
				c.seq++
				c.asks[h.ID] = deskAsk{seq: c.seq, v: apigen.OrbDesktopAsk{ThreadID: threadID, RequestID: h.ID, Kind: kind, Reason: reason}}
			}
		}
	})
}

// observeEvalComputer 处理 eval 的实时输出：每次 computer 调用在 cells[].statusEvents 里追加一条 op=computer，
// 后续输出帧会重复带上已有的事件，因此按调用记已见到的条数，只有条数增加才算一次新操作。
func (d *desktop) observeEvalComputer(threadID string, frame []byte) {
	if !bytes.Contains(frame, evalComputerMarker) {
		return
	}
	var u evalUpdate
	if json.Unmarshal(frame, &u) != nil || u.ToolCallID == "" {
		return
	}
	n := 0
	for _, cell := range u.PartialResult.Details.Cells {
		for _, ev := range cell.StatusEvents {
			if ev.Op == "computer" {
				n++
			}
		}
	}
	d.mu.Lock()
	c := &d.ctl
	seen := c.computerSeen[threadID]
	if n <= seen[u.ToolCallID] {
		d.mu.Unlock()
		return
	}
	if seen == nil {
		if c.computerSeen == nil {
			c.computerSeen = map[string]map[string]int{}
		}
		seen = map[string]int{}
		c.computerSeen[threadID] = seen
	}
	seen[u.ToolCallID] = n
	d.touchAgentUseLocked(time.Now())
}

// touchAgentUse 记一次 agent 操作桌面。CDP 前门在一条数据消息（CDP 命令）的首帧已送达 Chromium 之后调用：
// 用户接管期间被挂起超时、回了错误的命令不算。
func (d *desktop) touchAgentUse() {
	d.mu.Lock()
	d.touchAgentUseLocked(time.Now())
}

// touchAgentUseLocked 记一次 agent 操作桌面并释放 mu：已在用时只刷新时间；否则置 agentUsing、上报，
// 并在 AgentUse 之后检查是否该清除（agentUseExpired）。调用方持有 mu。
func (d *desktop) touchAgentUseLocked(now time.Time) {
	c := &d.ctl
	c.usedAt = now
	if c.using {
		d.mu.Unlock()
		return
	}
	before := d.controlLocked()
	c.using = true
	time.AfterFunc(d.ctlT.AgentUse, d.agentUseExpired)
	d.finishObserveLocked(before)
}

// agentUseExpired 在最后一次操作满 AgentUse 时清除 agentUsing 并上报；期间又有操作就按剩余时间再等。
func (d *desktop) agentUseExpired() {
	d.mu.Lock()
	c := &d.ctl
	if left := d.ctlT.AgentUse - time.Since(c.usedAt); left > 0 {
		time.AfterFunc(left, d.agentUseExpired)
		d.mu.Unlock()
		return
	}
	before := d.controlLocked()
	c.using = false
	d.finishObserveLocked(before)
}

// observeAgentCommand 处理控制面 → omp 的 extension_ui_response：对应的待答请求已作答。
func (d *desktop) observeAgentCommand(line []byte) {
	var h struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(line, &h) != nil || h.ID == "" {
		return
	}
	d.changeControl(func(c *deskControl) { delete(c.asks, h.ID) })
}

// agentExited 在线程的 omp 进程退出后清除它的工作状态与待答请求。
func (d *desktop) agentExited(threadID string) {
	d.changeControl(func(c *deskControl) {
		delete(c.working, threadID)
		delete(c.computerSeen, threadID)
		for id, a := range c.asks {
			if a.v.ThreadID == threadID {
				delete(c.asks, id)
			}
		}
	})
}

// changeControl 在 mu 下用 apply 修改 working / asks / seq / computerSeen（apply 不碰其它字段），控制状态有变化时唤醒等待者并上报。
// 有录制在进行时，先在副本上试算：这次变化会放开人工输入（needRecordStop）就解锁、结束录制并等 ffmpeg 退出，
// 再加锁按当时的状态重来，直到不再有录制。因此新状态写进 d.ctl（被 onState、上报与 snapshot 看到）一定晚于
// ffmpeg 退出；没有录制时与直接修改完全相同。
func (d *desktop) changeControl(apply func(c *deskControl)) {
	d.mu.Lock()
	for d.ctl.recording {
		c := &d.ctl
		next := deskControl{userHeld: c.userHeld, since: c.since, working: maps.Clone(c.working), asks: maps.Clone(c.asks), seq: c.seq}
		apply(&next)
		if !needRecordStop(c.view().State, next.view().State) {
			break
		}
		d.mu.Unlock()
		d.rec.stopForControl()
		d.mu.Lock()
	}
	before := d.controlLocked()
	apply(&d.ctl)
	d.finishObserveLocked(before)
}

// finishObserveLocked 在控制状态有变化时唤醒等待者并上报，否则只释放 mu。控制状态的变化（ask 登记、回合开始 / 结束）
// 都作废 park 预留，但不刷新 lastActive。调用方持有 mu。
func (d *desktop) finishObserveLocked(before apigen.OrbDesktopControl) {
	after := d.controlLocked()
	b1, _ := json.Marshal(before)
	b2, _ := json.Marshal(after)
	if string(b1) == string(b2) {
		d.mu.Unlock()
		return
	}
	d.resvToken = ""
	d.bumpLocked()
	d.unlockAndEmit()
}

// ---- steer ----

var steerSeq atomic.Uint64

// steer 向各线程当前的 omp 进程写一条 steer 命令（id 带 orbd 前缀，应答由 readStdout 在本地吞掉）。
func (r *Runtime) steer(threadIDs []string, msg string) {
	for _, id := range threadIDs {
		p := r.readyAgent(id)
		if p == nil {
			continue
		}
		frame, _ := json.Marshal(map[string]string{
			"type": "steer", "id": fmt.Sprintf("%sdesk-%d", initIDPrefix, steerSeq.Add(1)), "message": msg,
		})
		if err := p.w.WriteRaw(frame); err != nil {
			r.log.Debug("steer agent failed", "thread", id, "err", err)
		}
	}
}

// readyAgent 返回线程当前就绪的 omp 进程；没有时为 nil。
func (r *Runtime) readyAgent(threadID string) *proc {
	r.threadsMu.Lock()
	t := r.threads[threadID]
	r.threadsMu.Unlock()
	if t == nil {
		return nil
	}
	t.mu.Lock()
	p := t.proc
	t.mu.Unlock()
	if p == nil || !p.isReady() {
		return nil
	}
	return p
}
