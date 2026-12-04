package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M45：共享电脑上每个 Bot 一块屏。屏幕由 orbd 按需拉起（computer.call、desk 流与录屏前的 ensure），空闲满 ParkIdle 就 park：先让 orbd 停掉
// 这块屏的进程（Chromium 优雅关闭、目录与 Profile 保留），再从磁盘按现有写回语义做关闭式保存（有租约时），镜像标 parked。main 屏从不 park。
// 租约在 park 后仍留在这块屏上（绑定不变，下次拉起直接沿用本地目录）；整台 orb 冻结 / 停机时照旧统一释放。

const (
	defaultParkIdle     = 15 * time.Minute
	defaultParkInterval = time.Minute
	// screenTimeout 是一次 reserve / park 请求的上限。
	screenTimeout = 60 * time.Second
	// codeScreenNotFound 是 orbd 对不存在的非 main 屏回的错误码。
	codeScreenNotFound = "screen_not_found"
	// codeScreenUnavailable 是 orbd 拉起屏幕失败的错误码。
	codeScreenUnavailable = "screen_unavailable"
	// codeScreenBusy 是 orbd 的 reserve / 带令牌 park 遇到屏在用或预留已作废时的错误码。
	codeScreenBusy = "screen_busy"
)

var errParkMain = errf(http.StatusBadRequest, "invalid_request", "main 屏不会被 park")

// screenErr 把 orbd 关于屏幕的业务错误映射为同码的 *Error；其余原样返回。
func screenErr(err error) error {
	switch orbdCode(err) {
	case codeScreenNotFound:
		return errf(http.StatusNotFound, codeScreenNotFound, "这台 orb 上没有这块屏")
	case codeScreenUnavailable:
		return errf(http.StatusServiceUnavailable, codeScreenUnavailable, "这块屏没能启动")
	}
	return err
}

// noteActivity 记下 desktop.state screens[] 里一块屏的最近一次上报。
func (s *Service) noteActivity(k deskKey, sc apigen.LinkDesktopScreen) {
	s.actMu.Lock()
	s.activity[k] = sc
	s.actMu.Unlock()
}

// screenBusy 报告一块屏是否在用：有观看者、在途调用、录屏，或用户持有控制（user / ask）。
func screenBusy(sc apigen.LinkDesktopScreen) bool {
	if sc.Viewers > 0 || sc.Inflight > 0 || sc.Recording {
		return true
	}
	return sc.Control != nil && (sc.Control.State == apigen.OrbDesktopControlStateUser || sc.Control.State == apigen.OrbDesktopControlStateAsk)
}

// busyHere 报告控制面这边能看到的占用：这块屏有本控制面的桌面 WS 观看者，或镜像里最近一次上报显示在用。
func (s *Service) busyHere(k deskKey) bool {
	s.wmu.Lock()
	viewers := s.viewers[k]
	s.wmu.Unlock()
	if viewers > 0 {
		return true
	}
	s.actMu.Lock()
	sc, ok := s.activity[k]
	s.actMu.Unlock()
	return ok && screenBusy(sc)
}

// parkLoop 每 ParkInterval 一轮 parkIdle，直到服务关闭。
func (s *Service) parkLoop() {
	t := time.NewTicker(s.cfg.ParkInterval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.parkIdle(s.ctx)
		}
	}
}

// parkIdle 是 park 循环的一轮：镜像里空闲满 ParkIdle 的非 main 屏（ListIdleOrbScreens：屏与 orb 都 ready）逐块 park；
// 本控制面有观看者或镜像最近一次上报在用的跳过，其余在 park 前向 orbd 预留（park 的 reserve 一步）。
func (s *Service) parkIdle(ctx context.Context) {
	before := s.cfg.Now().Add(-s.cfg.ParkIdle).UnixMilli()
	rows, err := s.st.Q.ListIdleOrbScreens(ctx, before)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("列出空闲屏失败", "err", err)
		}
		return
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return
		}
		k := deskKey{OrbID: r.OrbID, Screen: r.Screen}
		if s.busyHere(k) {
			continue
		}
		if err := s.park(ctx, k, true); err != nil {
			slog.Warn("park 空闲屏失败", "screen", k.String(), "err", err)
		}
	}
}

// ParkScreen 让 orb 上的 screen 这块屏 park（coord 在 Bot 归档时调用）：让 orbd 停掉这块屏的进程（目录与 Profile
// 保留，下次使用时由 orbd 重新拉起），再从磁盘写回它租用的 Profile，镜像标 parked。不看空闲与否。
// main → 400 invalid_request；orb 不在运行（冻结 / 停机：屏的进程本就不在、租约已随冻结释放）→ 不做任何事；
// orbd 不支持多屏 → ErrOrbdOutdated；orbd 上没有这块屏 → nil（没有可停的）。
func (s *Service) ParkScreen(ctx context.Context, orbID, screen string) error {
	k := keyOf(orbID, screen)
	if k.main() {
		return errParkMain
	}
	if err := s.usable(ctx, k, orbs.FeatureDesktop, false, 0); err != nil {
		if errors.Is(err, orbs.ErrOrbNotReady) {
			return nil
		}
		return err
	}
	return s.park(ctx, k, false)
}

// park 持这块屏的锁，复核与 park 的原子性由 orbd 保证：
//  1. （只在 idle 为真，即 park 循环）POST /desktop/screens/{id}/reserve?idleMs=：orbd 在保护活动计数的锁里复核
//     仍 ready、不在用、最近活动早于 ParkIdle，登记一个预留令牌；409 screen_busy → 放弃。
//  2. POST /desktop/screens/{id}/park[?token=]：带令牌时 orbd 在同一把锁里确认预留之后没有新活动（调用、观看者、CDP、
//     应用、录屏、接管、ask）并置 parked，再优雅关闭 Chromium（Cookie 落盘）、停执行器与显示栈；有新活动回 409
//     screen_busy，什么都不停 → 放弃，不写回、不碰浏览器，镜像不标 parked。不带令牌（ParkScreen，Bot 归档）即强停。
//  3. park 成功后从磁盘写回（GET /desktop/profile/export?mode=stopped）：浏览器已停，导出不再关浏览器；park 之后
//     屏若已被新活动重新拉起、浏览器又在跑，orbd 回 browser_running，这次不写回（dirty 保留，之后的保存照常）。
//     写回失败只记录：Profile 目录随屏保留，下次拉起时登录态还在。
//
// 归档与空闲 park 共用这一个顺序（强停只少了预留与令牌）。park 成功后镜像标 parked 并推送。
func (s *Service) park(ctx context.Context, k deskKey, idle bool) error {
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	unlock, err := s.orbLocks.lock(cctx, k.String())
	if err != nil {
		return err
	}
	defer unlock()
	var q url.Values
	if idle {
		if s.busyHere(k) {
			return nil
		}
		tok, err := s.reserveScreen(cctx, k)
		switch code := orbdCode(err); {
		case code == codeScreenBusy:
			return nil
		case code == codeScreenNotFound:
			return s.markParked(cctx, k)
		case err != nil:
			return err
		}
		q = url.Values{"token": {tok}}
	}
	tctx, tcancel := context.WithTimeout(cctx, screenTimeout)
	defer tcancel()
	resp, err := s.orbdCall(tctx, mainKey(k.OrbID), http.MethodPost, "/desktop/screens/"+k.Screen+"/park", q, nil, 0)
	if err != nil {
		switch orbdCode(err) {
		case codeScreenNotFound:
			return s.markParked(cctx, k)
		case codeScreenBusy:
			slog.Info("预留之后这块屏有新活动，放弃 park", "screen", k.String())
			return nil
		}
		return err
	}
	resp.Body.Close()
	slog.Info("屏已 park", "screen", k.String(), "idle", idle)
	if err := s.checkinLocked(cctx, k, exportStopped); err != nil {
		slog.Warn("park 后写回 Profile 失败（目录保留）", "screen", k.String(), "err", err)
	}
	return s.markParked(cctx, k)
}

// reserveScreen 向 orbd 为空闲 park 预留这块屏（POST /desktop/screens/{id}/reserve?idleMs=ParkIdle），返回令牌。
func (s *Service) reserveScreen(ctx context.Context, k deskKey) (string, error) {
	if !s.o.HasFeature(k.OrbID, orbs.FeatureDesktopScreens) {
		return "", orbs.ErrOrbdOutdated
	}
	tctx, cancel := context.WithTimeout(ctx, screenTimeout)
	defer cancel()
	q := url.Values{"idleMs": {strconv.FormatInt(s.cfg.ParkIdle.Milliseconds(), 10)}}
	resp, err := s.orbdCall(tctx, mainKey(k.OrbID), http.MethodPost, "/desktop/screens/"+k.Screen+"/reserve", q, nil, 0)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil || body.Token == "" {
		return "", fmt.Errorf("desktop: orbd 返回的 park 预留无效: %v", err)
	}
	return body.Token, nil
}

// markParked 把镜像里这块屏标为 parked 并推送（orbd 随后的 desktop.state 也会报 parked）。
func (s *Service) markParked(ctx context.Context, k deskKey) error {
	n, err := s.st.Q.SetOrbDesktopActivity(ctx, db.SetOrbDesktopActivityParams{
		State: string(apigen.LinkDesktopScreenStateParked), OrbID: k.OrbID, Screen: k.Screen,
	})
	if err != nil {
		return err
	}
	if n > 0 {
		s.refresh(context.WithoutCancel(ctx), k)
	}
	return nil
}
