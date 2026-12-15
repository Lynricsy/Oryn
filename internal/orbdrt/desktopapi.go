package orbdrt

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 桌面本机 API（M8 计划 2.7，docs/protocol.md「orbd 本机 API（desktop 特性）」）与 orbd.sock 方法（2.10）。
// 桌面未启用（r.desk == nil）时这些路由回 404 not_found、sock 方法回 not_supported。
// M45：/desktop/* 接受 `?screen=`（缺省 main）；非 main 屏不存在回 404 screen_not_found，只有 PUT / DELETE /desktop/profile
// 会顺带登记它（已 park，好在第一次拉起之前装进 Profile）。屏幕的拉起与 park 见 deskscreens.go。orbd.sock 方法只作用于 main。

var profileIDRe = regexp.MustCompile(`^bpf_[0-9A-Z]{26}$`)

// deskRoutes 把桌面路由挂到本机 API。
func (r *Runtime) deskRoutes(mux *http.ServeMux) {
	routeOn := func(create bool, pattern string, h func(*desktop, http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			if r.desk == nil {
				writeErr(w, errf(http.StatusNotFound, "not_found", "the desktop is not enabled on this orb"))
				return
			}
			d, err := r.desk.set.screenOf(req, create)
			if err != nil {
				writeErr(w, err)
				return
			}
			h(d, w, req)
		})
	}
	route := func(pattern string, h func(*desktop, http.ResponseWriter, *http.Request)) { routeOn(false, pattern, h) }
	route("GET /desktop/state", func(d *desktop, w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, d.snapshot())
	})
	route("POST /desktop/browser/start", (*desktop).handleBrowserStart)
	route("POST /desktop/browser/stop", func(d *desktop, w http.ResponseWriter, _ *http.Request) {
		d.stopBrowser(browserStopGrace)
		writeJSON(w, http.StatusOK, d.snapshot())
	})
	routeOn(true, "PUT /desktop/profile", (*desktop).handleProfilePut)
	routeOn(true, "DELETE /desktop/profile", (*desktop).handleProfileDelete)
	route("GET /desktop/profile/export", (*desktop).handleProfileExport)
	route("POST /desktop/control/take", func(d *desktop, w http.ResponseWriter, _ *http.Request) {
		d.takeControl()
		writeJSON(w, http.StatusOK, d.snapshot())
	})
	route("POST /desktop/control/release", func(d *desktop, w http.ResponseWriter, _ *http.Request) {
		d.releaseControl(false)
		writeJSON(w, http.StatusOK, d.snapshot())
	})
	route("POST /desktop/record/start", (*desktop).handleRecordStart)
	route("POST /desktop/record/stop", (*desktop).handleRecordStop)
	// M47 演示录制（deskdemo.go）：只由控制面在主人持有这块屏时调用
	route("POST /desktop/demo/start", (*desktop).handleDemoStart)
	route("POST /desktop/demo/stop", (*desktop).handleDemoStop)
	route("POST /desktop/demo/delete", (*desktop).handleDemoDelete)
	// M25 桌面应用与窗口（deskapps.go，docs/protocol.md「M25：桌面应用与窗口」）。成功都回当前快照。
	route("POST /desktop/apps/{id}/launch", func(d *desktop, w http.ResponseWriter, req *http.Request) {
		if err := d.launchApp(req.Context(), req.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, d.snapshot())
	})
	route("POST /desktop/windows/{wid}/{action}", func(d *desktop, w http.ResponseWriter, req *http.Request) {
		if err := d.windowAction(req.PathValue("wid"), req.PathValue("action")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, d.snapshot())
	})
	route("GET /desktop/apps/{id}/icon", (*desktop).handleAppIcon)
	// M45 屏幕管理（不看 ?screen=：屏由路径里的 id 指定）。
	r.screenRoutes(route)
}

func (d *desktop) handleBrowserStart(w http.ResponseWriter, req *http.Request) {
	// 显式启动浏览器算这块屏的一次活动（作废 park 预留）；已置 parked 的屏不起浏览器。
	if !d.touch() {
		writeErr(w, errScreenParkedAPI)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), browserStartWait)
	defer cancel()
	if err := d.startBrowser(ctx); err != nil {
		if errors.Is(err, errNotReady) {
			writeErr(w, errf(http.StatusConflict, "not_ready", "%v", err))
			return
		}
		writeErr(w, errf(http.StatusInternalServerError, "failed", "start browser: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, d.snapshot())
}

// profileModeQuery 解析 `mode=exclusive|readonly`（缺省 exclusive）。
func profileModeQuery(req *http.Request) (apigen.BrowserProfileAccess, error) {
	switch v := apigen.BrowserProfileAccess(req.URL.Query().Get("mode")); v {
	case "":
		return apigen.BrowserProfileAccessExclusive, nil
	case apigen.BrowserProfileAccessExclusive, apigen.BrowserProfileAccessReadonly:
		return v, nil
	default:
		return "", badRequest("invalid mode=%q (want exclusive or readonly)", v)
	}
}

// withMode 返回把 m 的使用方式改为 mode 的副本：转入只读时原因记为 requested（已是只读则保留原因）。
func withMode(m profileMarker, mode apigen.BrowserProfileAccess) profileMarker {
	if mode == apigen.BrowserProfileAccessReadonly {
		if m.access() != apigen.BrowserProfileAccessReadonly {
			m.ReadonlyReason = apigen.BrowserProfileReadonlyReasonRequested
		}
		m.Mode = mode
		return m
	}
	m.Mode = apigen.BrowserProfileAccessExclusive
	m.ReadonlyReason = ""
	return m
}

// handleProfilePut：`keep=1` 只校验标记并改写使用方式；否则把请求体（tar.gz；Content-Length: 0 = 空 Profile）
// 先解到 profile.new，成功后停浏览器、换入目录、写标记、dirty=false。失败时原目录与标记不动。
func (d *desktop) handleProfilePut(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	id, name := q.Get("id"), q.Get("name")
	if !profileIDRe.MatchString(id) {
		writeErr(w, badRequest("invalid id=%q", id))
		return
	}
	mode, err := profileModeQuery(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	keep, err := boolQuery(req, "keep", false)
	if err != nil {
		writeErr(w, err)
		return
	}
	orbID := d.r.cfg.OrbID
	d.opMu.Lock()
	defer d.opMu.Unlock()

	if keep {
		d.mu.Lock()
		m := d.marker
		d.mu.Unlock()
		if m == nil || m.OrbID != orbID || m.ProfileID != id {
			writeErr(w, errf(http.StatusConflict, "profile_mismatch", "local profile does not match %s", id))
			return
		}
		nm := withMode(*m, mode)
		if name != "" {
			nm.Name = name
		}
		var dirty *bool
		switch {
		case mode == apigen.BrowserProfileAccessReadonly:
			dirty = new(false)
		case m.access() == apigen.BrowserProfileAccessReadonly:
			// 只读转回独占且沿用本地目录：运行中的浏览器之后的改动要能存回去。
			dirty = new(d.browserPid() != 0)
		}
		if err := d.commitMarker(nm, dirty); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	newDir := d.profileNewDir()
	if err := os.RemoveAll(newDir); err != nil {
		writeErr(w, err)
		return
	}
	if req.ContentLength == 0 {
		err = os.MkdirAll(newDir, 0o700)
	} else {
		err = extractProfileArchive(http.MaxBytesReader(w, req.Body, maxProfileArchiveBytes), newDir)
	}
	if err != nil {
		_ = os.RemoveAll(newDir)
		writeErr(w, archiveErr(err))
		return
	}
	d.stopBrowserLocked(browserStopGrace)
	// 先删标记再换目录：中途失败时 Profile 处于「未定」，控制面下次同步会重新装载。
	if err := d.removeMarker(); err != nil {
		_ = os.RemoveAll(newDir)
		writeErr(w, err)
		return
	}
	if err := os.RemoveAll(d.profileDir()); err != nil {
		_ = os.RemoveAll(newDir)
		writeErr(w, err)
		return
	}
	if err := os.Rename(newDir, d.profileDir()); err != nil {
		_ = os.RemoveAll(newDir)
		writeErr(w, err)
		return
	}
	if err := d.commitMarker(withMode(profileMarker{OrbID: orbID, ProfileID: id, Name: name}, mode), new(false)); err != nil {
		writeErr(w, err)
		return
	}
	d.log.Info("browser profile loaded", "profile", id, "mode", mode)
	w.WriteHeader(http.StatusNoContent)
}

// archiveErr 把装载错误映射为本机 API 错误：too_large / no_space 原样，格式与路径问题 → invalid_archive。
func archiveErr(err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return errf(http.StatusInsufficientStorage, "no_space", "%v", err)
	case errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR), errors.Is(err, fs.ErrExist):
		return invalidArchive("%v", err)
	}
	return err
}

// handleProfileDelete「定为不用 Profile」：标记已是 {本 orb, ""} 时什么都不动（不带 Profile 的 orb 每次唤醒都会
// 收到它，本地的临时浏览器数据因此跨冻结保留）；否则停浏览器、删除 profile/、写标记、dirty=false。
func (d *desktop) handleProfileDelete(w http.ResponseWriter, _ *http.Request) {
	orbID := d.r.cfg.OrbID
	d.opMu.Lock()
	defer d.opMu.Unlock()
	d.mu.Lock()
	m := d.marker
	d.mu.Unlock()
	if m != nil && m.OrbID == orbID && m.ProfileID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	d.stopBrowserLocked(browserStopGrace)
	if err := d.removeMarker(); err != nil {
		writeErr(w, err)
		return
	}
	if err := os.RemoveAll(d.profileDir()); err != nil {
		writeErr(w, err)
		return
	}
	if err := d.commitMarker(profileMarker{OrbID: orbID}, new(false)); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProfileExport 流式输出 Profile 归档。closed：先优雅关闭浏览器（Cookie 落盘），成功后 dirty=false；
// stopped（M45 park 之后的写回）：同 closed，但绝不关浏览器——取得 opMu 时浏览器在运行（park 之后屏又被新活动拉起、
// 浏览器已经起来）回 409 browser_running，什么都不做；否则从磁盘导出，成功后 dirty=false。整个导出持有 opMu，
// 期间重新拉起的屏要起浏览器（launchBrowser 取 opMu）只能等导出结束，Chromium 不会写到正在归档的目录；
// live：浏览器在运行时先经 CDP 取一份持久 Cookie 快照（磁盘上的 Cookie 库可能落后约 30 秒），再对其进程组
// SIGSTOP，归档结束（无论成败）SIGCONT，dirty 不变。开始输出前按还原上限预估条目数与解包字节，超限回
// 413 too_large；中途出错直接断开（分块编码没有终止块）。
func (d *desktop) handleProfileExport(w http.ResponseWriter, req *http.Request) {
	closed, stopped := false, false
	switch v := req.URL.Query().Get("mode"); v {
	case "live":
	case "closed":
		closed = true
	case "stopped":
		closed, stopped = true, true
	default:
		writeErr(w, badRequest("invalid mode=%q (want live, closed or stopped)", v))
		return
	}
	d.opMu.Lock()
	defer d.opMu.Unlock()
	d.mu.Lock()
	m, running := d.marker, d.proc != nil
	d.mu.Unlock()
	switch {
	case m == nil || m.ProfileID == "":
		writeErr(w, errf(http.StatusConflict, "no_profile", "this orb has no browser profile"))
		return
	case m.access() == apigen.BrowserProfileAccessReadonly:
		writeErr(w, errf(http.StatusConflict, "profile_readonly", "the browser profile is a read-only copy"))
		return
	case stopped && running:
		writeErr(w, errf(http.StatusConflict, "browser_running", "the browser is running again; not exporting (mode=stopped never stops it)"))
		return
	}
	var cookies []byte
	if closed {
		d.stopBrowserLocked(browserStopGrace) // stopped：浏览器已停，空操作
	} else if pid := d.browserPid(); pid != 0 {
		if ws := d.devtoolsWS(); ws != "" {
			c, err := liveCookies(req.Context(), ws)
			if err != nil {
				// 取不到就只存磁盘上的那份（可能缺最近约 30 秒的 Cookie 变化），不让整次保存失败。
				d.log.Warn("live cookie snapshot failed; exporting the on-disk cookie store only", "err", err)
			} else {
				cookies = c
				d.recordCookieSites(c)
			}
		}
		_ = procgroup.Suspend(pid)
		defer func() { _ = procgroup.Resume(pid) }()
	}
	if err := checkProfileLimits(d.profileDir(), cookies); err != nil {
		writeErr(w, archiveErr(err))
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("X-Oryn-Profile-Id", m.ProfileID)
	d.mu.Lock()
	if cur := d.marker; cur != nil && cur.Sites != nil {
		w.Header().Set("X-Oryn-Profile-Sites", strconv.Itoa(*cur.Sites))
	}
	d.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	if err := writeProfileArchive(w, d.profileDir(), cookies); err != nil {
		d.log.Warn("browser profile export failed", "profile", m.ProfileID, "err", err)
		panic(http.ErrAbortHandler)
	}
	if closed {
		d.persistDirty(false)
		d.mu.Lock()
		d.dirty = false
		d.bumpLocked()
		d.unlockAndEmit()
	}
}

// ---- orbd.sock ----

func (r *Runtime) handleDesktopSock(ctx context.Context, method string) (any, error) {
	d := r.desk
	if d == nil {
		return nil, orbsock.Errorf(orbsock.CodeNotSupported, "the desktop is not enabled on this orb")
	}
	switch method {
	case orbsock.MethodDesktopRecordStart:
		res, err := d.recorder().start(ctx)
		if err != nil {
			return nil, recordSockErr(err)
		}
		return res, nil
	case orbsock.MethodDesktopRecordStop:
		res, err := d.recorder().stop(ctx)
		if err != nil {
			return nil, recordSockErr(err)
		}
		return res, nil
	case orbsock.MethodDesktopBrowserStart:
		sctx, cancel := context.WithTimeout(ctx, browserStartWait)
		err := d.startBrowser(sctx)
		cancel()
		switch {
		case errors.Is(err, errNotReady):
			return nil, orbsock.Errorf(orbsock.CodeNotReady, "the desktop display or browser profile is not ready yet")
		case err != nil:
			return nil, orbsock.Errorf(orbsock.CodeInternal, "start browser: %v", err)
		}
	case orbsock.MethodDesktopBrowserStop:
		d.stopBrowser(browserStopGrace)
	}
	return d.result(), nil
}

// result 是 desktop.* sock 方法的结果。
func (d *desktop) result() orbsock.DesktopResult {
	d.mu.Lock()
	st := d.snapshotLocked()
	name := ""
	if d.marker != nil && d.marker.ProfileID != "" {
		name = d.marker.Name
		if name == "" {
			name = d.marker.ProfileID
		}
	}
	display := d.display
	d.mu.Unlock()
	return orbsock.DesktopResult{State: st, Display: display, CDPURL: "http://" + d.cdpAddr(), ProfileName: name}
}
