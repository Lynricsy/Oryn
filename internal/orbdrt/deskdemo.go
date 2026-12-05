package orbdrt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 演示录制（M47 演示模式，docs/plan-m47.md「C. 演示学技能」）：主人在远程桌面里亲手演示、录下来给 Bot 学成技能。
// 它显式打破「主人接管时不录屏」，因此只经控制面的本机路由 POST /desktop/demo/start 开始，并要求这块屏此刻由主人持有
// （userHeld；ask 期间主人仍持有，也算）。规则：
//   - 接管、续期与 ask 的登记 / 作答都不结束演示录制（普通录制照旧被结束，见 takeControl / changeControl）；
//   - 控制变为非主人持有（交还、自动交还，含 park 里的强制交还）之前先以 StoppedBy=control 结束它，另有上限（limit）
//     与显示失效（error）；这些自动结束的结果留在 demoLast，直到控制面 POST /desktop/demo/stop 取走；
//   - 演示录制进行中，普通录制（agent 的 computer_record）的 start 回 demo_recording，stop 看不到它；
//   - 文件在录屏目录的 demos/ 下，名字带 `demo-` 前缀，不参与普通录制的轮转；控制面存进文件库（或丢弃）之后用
//     POST /desktop/demo/delete 删除。
// 状态随 control.demo 上报（recording / stopped，带开始时间），Web 据此显示红点与计时。

// demoNameRe 匹配演示录制的文件名。
var demoNameRe = regexp.MustCompile(`^demo-\d{8}-\d{6}(?:-\d+)?\.mp4$`)

// errControlNotUser：演示录制只能在主人持有这块屏时开始。
var errControlNotUser = errors.New("desktop: the owner does not hold the screen")

// deskDemo 是 control.demo 的原始数据，受 desktop.mu 保护（录制器在 deskRecorder.mu 下维护）。
type deskDemo struct {
	started time.Time
	// done：已结束、结果待取走；此时 res 有效。
	done bool
	res  orbsock.DesktopRecording
}

// view 返回 control.demo 的对外形态。
func (dd *deskDemo) view() *apigen.OrbDesktopDemo {
	v := &apigen.OrbDesktopDemo{State: apigen.OrbDesktopDemoStateRecording, StartedAt: dd.started.UnixMilli()}
	if dd.done {
		v.State = apigen.OrbDesktopDemoStateStopped
		v.DurationMs = new(dd.res.DurationMs)
		v.StoppedBy = new(dd.res.StoppedBy)
	}
	return v
}

// demoRecordingLocked 报告演示录制是否在进行（含正在开始）。调用方持有 d.mu。
func (d *desktop) demoRecordingLocked() bool {
	return d.ctl.demo != nil && !d.ctl.demo.done
}

// demoDir 是这块屏的演示录制目录。
func (d *desktop) demoDir() string { return filepath.Join(d.recordDir(), "demos") }

// setDemoLocked 把 control.demo 改成 rec 的状态（nil = 没有演示录制）并上报。调用方持有 rr.mu，因此与 rr.cur / demoLast 一致。
func (rr *deskRecorder) setDemoLocked(rec *recording) {
	d := rr.d
	d.mu.Lock()
	switch {
	case rec == nil:
		d.ctl.demo = nil
	case rec == rr.cur:
		d.ctl.demo = &deskDemo{started: rec.started}
	default:
		d.ctl.demo = &deskDemo{started: rec.started, done: true, res: rec.res}
	}
	d.activeLocked(time.Now())
	d.unlockAndEmit()
}

// startDemo 开始演示录制：已在录（普通或演示）回 errAlreadyRecording，屏已置 parked 回 errScreenParked，显示未就绪回
// errDisplayNotReady，主人没有持有这块屏回 errControlNotUser。上一次没被取走的演示录制作废（文件删除）。
func (rr *deskRecorder) startDemo(ctx context.Context) (orbsock.DesktopRecordStartResult, error) {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	if rr.cur != nil {
		return orbsock.DesktopRecordStartResult{}, errAlreadyRecording
	}
	d := rr.d
	now := time.Now()
	d.mu.Lock()
	parked, ready, xpid, held := d.parked, d.displayReady, d.xvncPid, d.ctl.userHeld
	if !parked && ready && held {
		// 与检查控制状态在同一次 d.mu 里登记：此后的交还都会先来停这次录制（stopDemoForControl 要等 rr.mu）
		d.ctl.demo = &deskDemo{started: now}
		d.activeLocked(now)
		d.unlockAndEmit()
	} else {
		d.mu.Unlock()
	}
	switch {
	case parked:
		return orbsock.DesktopRecordStartResult{}, errScreenParked
	case !ready:
		return orbsock.DesktopRecordStartResult{}, errDisplayNotReady
	case !held:
		return orbsock.DesktopRecordStartResult{}, errControlNotUser
	}
	w, h := d.rootSize(ctx)
	path, err := newPrefixedRecordingPath(d.demoDir(), "demo-", now)
	if err != nil {
		rr.setDemoLocked(rr.demoLast)
		return orbsock.DesktopRecordStartResult{}, err
	}
	rec, err := d.startFFmpeg(path, w, h)
	if err != nil {
		rr.setDemoLocked(rr.demoLast)
		return orbsock.DesktopRecordStartResult{}, err
	}
	rec.demo = true
	if old := rr.demoLast; old != nil {
		// 没被取走的上一次演示：控制面已经无从取到它，删掉文件
		if err := os.Remove(old.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			d.log.Warn("remove an uncollected demonstration failed", "path", old.path, "err", err)
		}
		rr.demoLast = nil
	}
	rr.cur = rec
	rr.setDemoLocked(rec)
	limit, grace := rr.limit, rr.grace
	d.log.Info("desktop demonstration recording started", "path", path, "size", fmt.Sprintf("%dx%d", w, h), "limit", limit)
	go rr.watch(rec, xpid, limit, grace)
	return orbsock.DesktopRecordStartResult{Path: path}, nil
}

// stopDemo 以 StoppedBy=owner 结束进行中的演示录制并返回结果；没在录演示时取走自动结束的那一次，都没有回 errNotRecording。
// 文件留在原处，由控制面取走后 deleteDemo。
func (rr *deskRecorder) stopDemo(ctx context.Context) (orbsock.DesktopRecording, error) {
	rr.mu.Lock()
	rec := rr.cur
	if rec == nil || !rec.demo {
		last := rr.demoLast
		if last != nil {
			rr.demoLast = nil
			rr.setDemoLocked(nil)
		}
		rr.mu.Unlock()
		if last == nil {
			return orbsock.DesktopRecording{}, errNotRecording
		}
		return last.res, nil
	}
	rr.mu.Unlock()
	select {
	case rec.stopReq <- orbsock.RecordStoppedByOwner:
	default:
	}
	select {
	case <-rec.finished:
	case <-ctx.Done():
		return orbsock.DesktopRecording{}, ctx.Err()
	}
	// 与上限、出错或交还同时发生时，结果已经记成待取走：由这次 stop 取走。
	rr.mu.Lock()
	if rr.demoLast == rec {
		rr.demoLast = nil
		rr.setDemoLocked(nil)
	}
	rr.mu.Unlock()
	return rec.res, nil
}

// stopDemoForControl 以 StoppedBy=control 结束进行中的演示录制并等它收尾，结果留给下一次 stopDemo；没在录演示时立即返回。
// 由交还控制（releaseControl、自动交还）在放开控制之前调用，调用方不能持有 d.mu。
func (rr *deskRecorder) stopDemoForControl() {
	rr.mu.Lock()
	rec := rr.cur
	rr.mu.Unlock()
	if rec == nil || !rec.demo {
		return
	}
	select {
	case rec.stopReq <- orbsock.RecordStoppedByControl:
	default: // 已有停止请求：等同一次收尾
	}
	<-rec.finished
}

// deleteDemo 删除这块屏 demos/ 下的演示录制文件 p（控制面存进文件库或丢弃之后调用）；不是演示录制文件回 errInvalidDemoPath，
// 正在录的回 errAlreadyRecording；文件已不在视为成功。p 恰是待取走的那一次时一并作废。
func (rr *deskRecorder) deleteDemo(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || filepath.Dir(p) != rr.d.demoDir() || !demoNameRe.MatchString(filepath.Base(p)) {
		return errInvalidDemoPath
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()
	if rr.cur != nil && rr.cur.path == p {
		return errAlreadyRecording
	}
	if rr.demoLast != nil && rr.demoLast.path == p {
		rr.demoLast = nil
		rr.setDemoLocked(nil)
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

var errInvalidDemoPath = errors.New("desktop: not a demonstration recording of this screen")

// ---- 本机路由 ----

func (d *desktop) handleDemoStart(w http.ResponseWriter, req *http.Request) {
	res, err := d.recorder().startDemo(req.Context())
	if err != nil {
		writeErr(w, recordAPIErr(err))
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (d *desktop) handleDemoStop(w http.ResponseWriter, req *http.Request) {
	res, err := d.recorder().stopDemo(req.Context())
	if err != nil {
		writeErr(w, recordAPIErr(err))
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleDemoDelete 对应 POST /desktop/demo/delete?path=：删除这块屏的一个演示录制文件。
func (d *desktop) handleDemoDelete(w http.ResponseWriter, req *http.Request) {
	err := d.recorder().deleteDemo(req.URL.Query().Get("path"))
	switch {
	case errors.Is(err, errInvalidDemoPath):
		writeErr(w, badRequest("path must be a demonstration recording under %s", d.demoDir()))
	case err != nil:
		writeErr(w, recordAPIErr(err))
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
