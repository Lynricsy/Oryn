package coord

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 演示模式（M47，docs/plan-m47.md「C. 演示学技能 · 入口二」）：主人在 Bot 的电脑页点「录一段演示」，控制面代主人接管
// 这个 Bot 的屏并让 orbd 开始演示录制（orbd 的 /desktop/demo/*，只在主人持有这块屏时能开始）；主人点「停止」（或交还、
// 自动交还、park、10 分钟到点自动结束）后，控制面取回视频存进文件库（来源为主人、作用域为这个 Bot 的主线对话），
// 再交还这块屏的控制（Bot 学习时要用自己的电脑）。只有主人的 REST 能做（apipolicy 对 Bot deny）。
//
// 开始时由接口代为接管，而不是要求主人先在桌面面板里点「接管」：Web 的确认对话框已经说明「接管并开始录制」，
// 一次请求完成两步，也不会出现「接管了却没开始录」的中间态需要主人自己收拾。

// demoRequest 向电脑 orbID 上 t 这块屏的 orbd 本机路由发一次 POST（?screen= 选屏，main 省略），out 非 nil 时解码应答。
func (s *Service) demoRequest(ctx context.Context, orbID string, t compTarget, p string, extra url.Values, out any) error {
	q := t.screenQuery()
	if q == nil {
		q = url.Values{}
	}
	for k, v := range extra {
		q[k] = v
	}
	res, err := s.orbDoAt(ctx, s.machines, orbID, nil, orbRequest{method: http.MethodPost, path: p, query: q})
	if err != nil {
		return screenErr(err)
	}
	defer res.Body.Close()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, orbJSONMax)).Decode(out); err != nil {
		return errf("orbd_error", "the computer answered an invalid response: %s", err.Error())
	}
	return nil
}

// demoTarget 解析 t 的电脑与屏（电脑没有或没在运行时按 useOrb 的规则创建或唤醒），并确认它的 orbd 支持演示录制。
func (s *Service) demoTarget(ctx context.Context, t compTarget) (compTarget, apigen.Orb, error) {
	o, err := s.useOrb(ctx, t)
	if err != nil {
		return t, apigen.Orb{}, codedOrbErr(err)
	}
	if !slices.Contains(o.Features, orbs.FeatureDesktopDemo) {
		return t, o, errf("orbd_outdated", "the computer's orbd is too old to record a demonstration; reset the computer to update it")
	}
	t, err = t.withScreen(o)
	return t, o, err
}

// StartComputerDemo 在 Bot botID 的屏上开始演示录制：非 main 屏先拉起，代主人接管这块屏，再开始录制。开始录制失败时，
// 只有这次请求自己接管的（接管前主人没有持有这块屏）才交还；主人原本就持有的不动。
func (s *Service) StartComputerDemo(ctx context.Context, botID string) (apigen.BotComputerDemoStarted, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.BotComputerDemoStarted{}, err
	}
	t, o, err := s.demoTarget(ctx, t)
	if err != nil {
		return apigen.BotComputerDemoStarted{}, err
	}
	if p := t.screenParam(); p != nil {
		res, err := s.orbDoAt(ctx, s.machines, o.ID, nil, orbRequest{method: http.MethodPost, path: "/desktop/screens/" + *p + "/ensure"})
		if err != nil {
			return apigen.BotComputerDemoStarted{}, screenErr(err)
		}
		res.Body.Close()
	}
	// 接管前主人是否已持有这块屏：开录失败时只收回本次代为接管的控制
	var before apigen.LinkCtlDesktopStateParams
	res, err := s.orbDoAt(ctx, s.machines, o.ID, nil, orbRequest{method: http.MethodGet, path: "/desktop/state", query: t.screenQuery()})
	if err != nil {
		return apigen.BotComputerDemoStarted{}, screenErr(err)
	}
	err = json.NewDecoder(io.LimitReader(res.Body, orbJSONMax)).Decode(&before)
	res.Body.Close()
	if err != nil {
		return apigen.BotComputerDemoStarted{}, errf("orbd_error", "the computer answered an invalid response: %s", err.Error())
	}
	heldBefore := before.Control != nil && before.Control.UserHeld
	if err := s.demoRequest(ctx, o.ID, t, "/desktop/control/take", nil, nil); err != nil {
		return apigen.BotComputerDemoStarted{}, err
	}
	var started orbsock.DesktopRecordStartResult
	if err := s.demoRequest(ctx, o.ID, t, "/desktop/demo/start", nil, &started); err != nil {
		if !heldBefore {
			// 请求可能已被取消或超时：交还用独立的上下文
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if rerr := s.demoRequest(rctx, o.ID, t, "/desktop/control/release", nil, nil); rerr != nil {
				slog.Warn("coord: 演示录制没能开始，交还代为接管的控制失败", "bot", t.bot.ID, "orb", o.ID, "screen", t.screen, "err", rerr)
			}
			cancel()
		}
		return apigen.BotComputerDemoStarted{}, err
	}
	slog.Info("coord: 已开始演示录制", "bot", t.bot.ID, "orb", o.ID, "screen", t.screen, "path", started.Path)
	return apigen.BotComputerDemoStarted{OrbID: o.ID, Screen: t.screen, StartedAt: time.Now().UnixMilli()}, nil
}

// StopComputerDemo 结束 Bot botID 的屏上的演示录制（已自动结束时取走那一次）并交还这块屏的控制；discard 时从电脑上删掉视频，
// 否则存进文件库（来源为主人，作用域为这个 Bot 的主线对话）后删掉。超过 transferMax → too_large，视频留在电脑上、消息里写明路径；
// 存库失败时同样留在电脑上。
func (s *Service) StopComputerDemo(ctx context.Context, botID string, discard bool) (apigen.BotComputerDemoResult, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.BotComputerDemoResult{}, err
	}
	if !discard {
		if err := s.libraryReady(); err != nil {
			return apigen.BotComputerDemoResult{}, err
		}
	}
	t, o, err := s.demoTarget(ctx, t)
	if err != nil {
		return apigen.BotComputerDemoResult{}, err
	}
	var rec orbsock.DesktopRecording
	if err := s.demoRequest(ctx, o.ID, t, "/desktop/demo/stop", nil, &rec); err != nil {
		if errCode(err) == "screen_not_found" {
			return apigen.BotComputerDemoResult{}, errf("not_recording", "no demonstration is being recorded on this bot's screen")
		}
		return apigen.BotComputerDemoResult{}, err
	}
	// 结果已从 orbd 取走：之后的失败都要把视频的位置告诉主人
	if err := s.demoRequest(ctx, o.ID, t, "/desktop/control/release", nil, nil); err != nil {
		slog.Warn("coord: 演示录制结束后交还控制失败", "bot", t.bot.ID, "orb", o.ID, "screen", t.screen, "err", err)
	}
	out := apigen.BotComputerDemoResult{DurationMs: rec.DurationMs, SizeBytes: rec.Bytes, StoppedBy: rec.StoppedBy}
	if rec.Truncated {
		out.Truncated = new(true)
	}
	drop := func() {
		if err := s.demoRequest(context.WithoutCancel(ctx), o.ID, t, "/desktop/demo/delete", url.Values{"path": {rec.Path}}, nil); err != nil {
			slog.Warn("coord: 删除电脑上的演示录制失败", "orb", o.ID, "path", rec.Path, "err", err)
		}
	}
	if discard {
		drop()
		return out, nil
	}
	if rec.Bytes > s.transferMax() {
		return apigen.BotComputerDemoResult{}, errf(CodeTooLarge, "the demonstration video (%.1f MiB) is larger than %d MiB, so it was not saved into the library; "+
			"it stays on the computer at %s", float64(rec.Bytes)/(1<<20), s.transferMax()>>20, rec.Path)
	}
	main, err := s.EnsureMain(ctx, t.bot.ID)
	if err != nil {
		return apigen.BotComputerDemoResult{}, err
	}
	convOrb, err := s.conversationOrb(ctx, main.ID)
	if err != nil {
		return apigen.BotComputerDemoResult{}, err
	}
	f, err := s.saveComputerFile(ctx, main.ID, convOrb, o.ID, rec.Path, path.Base(rec.Path), library.ScopeConversation, library.SourceUpload)
	if err != nil {
		code := errCode(err)
		if code == "" {
			code = "orbd_error"
		}
		return apigen.BotComputerDemoResult{}, errf(code, "saving the demonstration into the library failed (%s); it stays on the computer at %s",
			errMessage(err), rec.Path)
	}
	drop()
	out.FileID, out.Name = &f.ID, &f.Name
	return out, nil
}
