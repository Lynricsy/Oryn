package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M45：共享电脑上每个 Bot 一块屏。屏幕按需拉起（EnsureScreen），空闲满 ParkIdle 就 park：先按现有写回语义对这块屏
// 做关闭式保存（有租约时），再让 orbd 停掉这块屏的进程（目录与 Profile 保留），镜像标 parked。main 屏从不 park。
// 租约在 park 后仍留在这块屏上（绑定不变，下次拉起直接沿用本地目录）；整台 orb 冻结 / 停机时照旧统一释放。

const (
	defaultParkIdle     = 15 * time.Minute
	defaultParkInterval = time.Minute
	// screenTimeout 是一次 ensure / park / 列屏请求的上限（ensure 含拉起整套显示栈）。
	screenTimeout = 60 * time.Second
	// codeScreenNotFound 是 orbd 对不存在的非 main 屏回的错误码。
	codeScreenNotFound = "screen_not_found"
	// codeScreenUnavailable 是 orbd 拉起屏幕失败的错误码。
	codeScreenUnavailable = "screen_unavailable"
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
// 本控制面有观看者或镜像最近一次上报在用的跳过，其余在 park 前再向 orbd 复核（parkLocked）。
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

// ParkScreen 让 orb 上的 screen 这块屏 park（coord 在 Bot 归档时调用）：先关闭式写回它租用的 Profile，再让 orbd 停掉
// 这块屏的进程（目录与 Profile 保留，下次 EnsureScreen 或使用时重新拉起），镜像标 parked。不看空闲与否。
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

// park 持这块屏的锁：idle 为真（park 循环）时先向 orbd 复核（GET /desktop/screens：仍是 ready、不在用、最近活动
// 早于 ParkIdle），不满足就放弃；然后关闭式写回（失败只记录：Profile 目录随屏保留，下次拉起时登录态还在）→
// POST /desktop/screens/{id}/park → 镜像标 parked 并推送。
func (s *Service) park(ctx context.Context, k deskKey, idle bool) error {
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	unlock, err := s.orbLocks.lock(cctx, k.String())
	if err != nil {
		return err
	}
	defer unlock()
	if idle {
		sc, ok, err := s.orbdScreen(cctx, k)
		if err != nil {
			return err
		}
		if !ok {
			return s.markParked(cctx, k)
		}
		s.noteActivity(k, sc)
		if sc.State != apigen.LinkDesktopScreenStateReady {
			if sc.State == apigen.LinkDesktopScreenStateParked {
				return s.markParked(cctx, k)
			}
			return nil
		}
		if screenBusy(sc) || s.busyHere(k) || sc.LastActiveAt >= s.cfg.Now().Add(-s.cfg.ParkIdle).UnixMilli() {
			return nil
		}
	}
	if err := s.checkinLocked(cctx, k, exportClosed); err != nil {
		slog.Warn("park 前写回 Profile 失败（继续 park，目录保留）", "screen", k.String(), "err", err)
	}
	tctx, tcancel := context.WithTimeout(cctx, screenTimeout)
	defer tcancel()
	resp, err := s.orbdCall(tctx, mainKey(k.OrbID), http.MethodPost, "/desktop/screens/"+k.Screen+"/park", nil, nil, 0)
	if err != nil {
		if orbdCode(err) == codeScreenNotFound {
			return s.markParked(cctx, k)
		}
		return err
	}
	resp.Body.Close()
	slog.Info("屏已 park", "screen", k.String(), "idle", idle)
	return s.markParked(cctx, k)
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

// orbdScreen 向 orbd 读一块屏的当前状态（GET /desktop/screens）；orbd 上没有这块屏时 ok=false。
func (s *Service) orbdScreen(ctx context.Context, k deskKey) (apigen.LinkDesktopScreen, bool, error) {
	var out apigen.LinkDesktopScreen
	if !s.o.HasFeature(k.OrbID, orbs.FeatureDesktopScreens) {
		return out, false, orbs.ErrOrbdOutdated
	}
	tctx, cancel := context.WithTimeout(ctx, screenTimeout)
	defer cancel()
	resp, err := s.orbdCall(tctx, mainKey(k.OrbID), http.MethodGet, "/desktop/screens", nil, nil, 0)
	if err != nil {
		return out, false, err
	}
	defer resp.Body.Close()
	var body struct {
		Screens []apigen.LinkDesktopScreen `json:"screens"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return out, false, fmt.Errorf("desktop: orbd 返回的屏幕列表无效: %w", err)
	}
	for _, sc := range body.Screens {
		if sc.ID == k.Screen {
			return sc, true, nil
		}
	}
	return out, false, nil
}

// EnsureScreen 确保 orb 上的 screen 这块屏已拉起（coord 在助手第一次用这块屏、或它已 park 时调用）：先唤醒 orb
// （至多 wakeWait），main 只确认桌面可用；其余 POST /desktop/screens/{id}/ensure（orbd 单飞，等到显示就绪才应答），
// 把应答写进这块屏的镜像（state / lastActiveAt 一并写）。orbd 不支持多屏 → ErrOrbdOutdated；拉起失败 → 503 screen_unavailable。
func (s *Service) EnsureScreen(ctx context.Context, orbID, screen string) error {
	k := keyOf(orbID, screen)
	if !k.main() && !orbs.ValidScreenID(k.Screen) {
		return errf(http.StatusBadRequest, "invalid_request", "屏幕 id 无效")
	}
	if err := s.usable(ctx, k, orbs.FeatureDesktop, true, wakeWait); err != nil {
		return err
	}
	if k.main() {
		return nil
	}
	tctx, cancel := context.WithTimeout(ctx, screenTimeout)
	defer cancel()
	resp, err := s.orbdCall(tctx, mainKey(orbID), http.MethodPost, "/desktop/screens/"+k.Screen+"/ensure", nil, nil, 0)
	if err != nil {
		return screenErr(err)
	}
	defer resp.Body.Close()
	var sc apigen.LinkDesktopScreen
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&sc); err != nil {
		return fmt.Errorf("desktop: orbd 返回的屏幕状态无效: %w", err)
	}
	s.noteActivity(k, sc)
	s.o.ApplyDesktopReply(ctx, orbID, k.Screen, orbs.ScreenState(sc))
	if sc.State.Valid() {
		var last *int64
		if sc.LastActiveAt > 0 {
			last = new(sc.LastActiveAt)
		}
		if _, err := s.st.Q.SetOrbDesktopActivity(ctx, db.SetOrbDesktopActivityParams{
			State: string(sc.State), LastActiveAt: last, OrbID: orbID, Screen: k.Screen,
		}); err != nil {
			return err
		}
		s.refresh(ctx, k)
	}
	return nil
}
