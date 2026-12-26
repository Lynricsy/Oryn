package desktop

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Profile 的同步与保存（protocol.md「M8 → 控制面同步与保存」）。同一块屏的同步与保存经 orbLocks 串行；
// 同一 Profile 的装载 / 提交新修订 / 删除经 profLocks 串行（锁序：先屏后 Profile，导出流不持 Profile 锁）。
// M45：绑定、本地修订、围栏与租约都按屏（deskKey）；线程 orb 与独立电脑只有 main，行为与此前相同。

const (
	accessExclusive = string(apigen.BrowserProfileAccessExclusive)
	accessReadonly  = string(apigen.BrowserProfileAccessReadonly)
	exportLive      = "live"
	exportClosed    = "closed"
	// exportStopped 是 park 之后的写回（M45）：同 closed，但 orbd 绝不关浏览器，浏览器又在跑时回 browser_running。
	exportStopped = "stopped"
)

// deskKey 是控制面里的一块屏（M45）：orb 加屏幕 id（main = 原有的 :1）。
type deskKey struct {
	OrbID, Screen string
}

// mainKey 返回 orb 的 main 屏。
func mainKey(orbID string) deskKey { return deskKey{OrbID: orbID, Screen: orbs.MainScreen} }

// keyOf 返回 orb 上 screen 这块屏（空 = main）。
func keyOf(orbID, screen string) deskKey { return deskKey{OrbID: orbID, Screen: orbs.ScreenOr(screen)} }

// main 报告是否为 main 屏。
func (k deskKey) main() bool { return k.Screen == orbs.MainScreen }

// String 是锁键与日志里的形态：main 屏就是 orb id（与此前按 orb 的键相同），其余为 orb/屏。
func (k deskKey) String() string {
	if k.main() {
		return k.OrbID
	}
	return k.OrbID + "/" + k.Screen
}

// holderKey 返回 Profile 独占租约的持有屏；没有持有者时 ok=false。
func holderKey(p db.BrowserProfile) (deskKey, bool) {
	if p.HolderOrbID == nil {
		return deskKey{}, false
	}
	screen := ""
	if p.HolderScreen != nil {
		screen = *p.HolderScreen
	}
	return keyOf(*p.HolderOrbID, screen), true
}

// heldBy 报告 Profile 的独占租约是否在 k 手里。
func heldBy(p db.BrowserProfile, k deskKey) bool { return orbs.HoldsProfile(p, k.OrbID, k.Screen) }

// heldByOther 报告 Profile 被 k 之外的屏（本 orb 或别的 orb 上）独占持有。
func heldByOther(p db.BrowserProfile, k deskKey) bool { return p.HolderOrbID != nil && !heldBy(p, k) }

// usable 确认 orb 可用于 k 这块屏上的 feature（必要时唤醒）：非 main 屏要求 orbd 声明 desktop-screens，否则
// ErrOrbdOutdated（旧 orbd 不认识 ?screen=，会把请求落到 main 上）。
func (s *Service) usable(ctx context.Context, k deskKey, feature string, wake bool, wait time.Duration) error {
	if wake {
		s.o.CancelReclaim(ctx, k.OrbID)
	}
	if !k.main() {
		if err := s.o.EnsureUsable(ctx, k.OrbID, orbs.FeatureDesktopScreens, wake, wait); err != nil {
			return err
		}
		if feature == orbs.FeatureDesktop {
			return nil
		}
		wake, wait = false, 0
	}
	return s.o.EnsureUsable(ctx, k.OrbID, feature, wake, wait)
}

// orbdError 是 orbd 本机 API 的非 2xx 应答。
type orbdError struct {
	Status        int
	Code, Message string
}

func (e *orbdError) Error() string {
	return fmt.Sprintf("orbd %d %s: %s", e.Status, e.Code, e.Message)
}

// orbdCall 向 k 所在 orb 的 orbd 本机 API 发请求，非 main 屏带 `?screen=`（main 省略，旧 orbd 照旧可用）；
// 非 2xx 时读出 {code, message} 并返回 *orbdError（响应体已关闭）。非 main 屏而 orbd 未声明 desktop-screens →
// ErrOrbdOutdated，请求不发出（旧 orbd 会忽略 screen、把它当成 main）。
func (s *Service) orbdCall(ctx context.Context, k deskKey, method, path string, query url.Values, body io.Reader, size int64) (*http.Response, error) {
	if !k.main() {
		if !s.o.HasFeature(k.OrbID, orbs.FeatureDesktopScreens) {
			return nil, orbs.ErrOrbdOutdated
		}
		q := url.Values{}
		for name, v := range query {
			q[name] = v
		}
		q.Set("screen", k.Screen)
		query = q
	}
	u := "http://orbd" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
	}
	resp, err := s.o.Do(ctx, k.OrbID, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	e := &orbdError{Status: resp.StatusCode, Code: "failed"}
	var b struct{ Code, Message string }
	if raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)); json.Unmarshal(raw, &b) == nil && b.Code != "" {
		e.Code, e.Message = b.Code, b.Message
	}
	if e.Status == http.StatusNotFound && e.Code == "not_found" {
		// orbd 没有 /desktop/* 路由（未启用桌面）
		return nil, orbs.ErrOrbdOutdated
	}
	return nil, e
}

func orbdCode(err error) string {
	var oe *orbdError
	if errors.As(err, &oe) {
		return oe.Code
	}
	return ""
}

// event 写一条 Profile 审计事件（同时记 slog）；非 main 屏在 detail 里带 screen。
func (s *Service) event(ctx context.Context, profileID string, k deskKey, ev apigen.BrowserProfileEvent, detail map[string]any) {
	if k.OrbID != "" && !k.main() {
		if detail == nil {
			detail = map[string]any{}
		}
		detail["screen"] = k.Screen
	}
	raw, _ := json.Marshal(detail)
	var orb *string
	if k.OrbID != "" {
		orb = &k.OrbID
	}
	slog.Info("浏览器 Profile 事件", "event", string(ev), "profile", profileID, "orb", k.OrbID, "screen", k.Screen, "detail", string(raw))
	if err := s.st.Q.InsertBrowserProfileEvent(ctx, db.InsertBrowserProfileEventParams{
		ProfileID: profileID, OrbID: orb, Ts: s.nowMs(), Event: string(ev), Detail: string(raw),
	}); err != nil {
		slog.Warn("写入 Profile 事件失败", "profile", profileID, "event", string(ev), "err", err)
	}
}

func (s *Service) setLocal(ctx context.Context, k deskKey, localRev int64, profileErr *string, fence int64) error {
	return s.st.Q.SetOrbDesktopLocal(ctx, db.SetOrbDesktopLocalParams{
		LocalRev: localRev, ProfileError: profileErr, Fence: fence, Now: s.nowMs(), OrbID: k.OrbID, Screen: k.Screen,
	})
}

// getDesktop 读一块屏的桌面行；没有行返回 ok=false。
func (s *Service) getDesktop(ctx context.Context, k deskKey) (db.OrbDesktop, bool, error) {
	d, err := s.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: k.OrbID, Screen: k.Screen})
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

// refresh 推送 k 所在 orb 的更新（EventDesktop 带屏）。
func (s *Service) refresh(ctx context.Context, k deskKey) {
	s.o.RefreshDesktopScreen(ctx, k.OrbID, k.Screen)
}

// ---- 同步 ----

// sync 让一块屏本地的 Profile 目录与绑定一致（BeforeReady 与 SetOrbProfile 调用）。
func (s *Service) sync(ctx context.Context, k deskKey) error {
	unlock, err := s.orbLocks.lock(ctx, k.String())
	if err != nil {
		return err
	}
	defer unlock()
	return s.syncLocked(ctx, k)
}

func (s *Service) syncLocked(ctx context.Context, k deskKey) error {
	defer s.refresh(context.WithoutCancel(ctx), k)
	d, ok, err := s.getDesktop(ctx, k)
	if err != nil {
		return err
	}
	if !ok || d.ProfileID == nil {
		return s.clearLocal(ctx, k, ok, nil)
	}
	p, err := getProfile(ctx, s.st.Q, *d.ProfileID)
	if errors.Is(err, errNotFound) {
		return s.clearLocal(ctx, k, true, nil)
	}
	if err != nil {
		return err
	}
	if d.ProfileMode == accessReadonly {
		// 只读副本：不取租约、从不回写
		return s.load(ctx, k, d, p.ID, 0, accessReadonly)
	}
	if d.Takeover != 0 {
		if err := s.takeover(ctx, k, p); err != nil {
			slog.Warn("接管浏览器 Profile 失败", "screen", k.String(), "profile", p.ID, "err", err)
		}
	}
	fence, err := s.st.Q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{OrbID: k.OrbID, Screen: k.Screen, Now: s.nowMs(), ID: p.ID})
	if errors.Is(err, sql.ErrNoRows) {
		// 被另一块屏独占持有：本地目录清空（视图 in_use）
		return s.clearLocal(ctx, k, true, nil)
	}
	if err != nil {
		return err
	}
	return s.load(ctx, k, d, p.ID, fence, accessExclusive)
}

// clearLocal 把一块屏定为不用 Profile（DELETE /desktop/profile，幂等），有桌面行时记 local_rev=-1。
func (s *Service) clearLocal(ctx context.Context, k deskKey, hasRow bool, profileErr *string) error {
	resp, err := s.orbdCall(ctx, k, http.MethodDelete, "/desktop/profile", nil, nil, 0)
	if err == nil {
		resp.Body.Close()
	}
	if hasRow {
		if serr := s.setLocal(ctx, k, -1, profileErr, 0); serr != nil && err == nil {
			err = serr
		}
	}
	return err
}

// load 按绑定装载 Profile 到一块屏：已装载过且（独占时）本地就是当前修订 → keep=1（profile_mismatch 才全量）；
// 否则把当前修订的归档解密后作为 PUT 体（修订 0 = 空体）。失败 → 清空本地、独占时释放这块屏的租约、记 profile_error。
func (s *Service) load(ctx context.Context, k deskKey, d db.OrbDesktop, profileID string, fence int64, access string) error {
	unlock, err := s.profLocks.lock(ctx, profileID)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := getProfile(ctx, s.st.Q, profileID)
	if err != nil {
		return err
	}
	q := url.Values{"id": {p.ID}, "name": {p.Name}, "mode": {access}}
	keep := d.LocalRev >= 0 && (access == accessReadonly || d.LocalRev == p.Revision)
	if keep {
		kq := url.Values{"id": {p.ID}, "name": {p.Name}, "mode": {access}, "keep": {"1"}}
		resp, err := s.orbdCall(ctx, k, http.MethodPut, "/desktop/profile", kq, http.NoBody, 0)
		if err == nil {
			resp.Body.Close()
			return s.setLocal(ctx, k, d.LocalRev, nil, fence)
		}
		if orbdCode(err) != "profile_mismatch" {
			return s.loadFailed(ctx, k, profileID, access, err)
		}
		slog.Info("屏本地 Profile 与绑定不符，全量装载", "screen", k.String(), "profile", p.ID)
	}
	tctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	var body io.Reader = http.NoBody
	var size int64
	var src *trackedReader
	if p.Revision > 0 {
		f, err := os.Open(s.archivePath(p.ID, p.Revision))
		if err != nil {
			return s.loadFailed(ctx, k, profileID, access, fmt.Errorf("打开归档: %w", err))
		}
		defer f.Close()
		plain, err := s.cfg.Box.OpenStream(f, archiveName(p.ID, p.Revision))
		if err != nil {
			return s.loadFailed(ctx, k, profileID, access, fmt.Errorf("解密归档: %w", err))
		}
		src = &trackedReader{r: plain}
		body, size = src, -1
	}
	resp, err := s.orbdCall(tctx, k, http.MethodPut, "/desktop/profile", q, body, size)
	if err == nil {
		resp.Body.Close()
		if src != nil && src.err != nil {
			err = fmt.Errorf("解密归档: %w", src.err)
		}
	}
	if err != nil {
		if src != nil && src.err != nil && orbdCode(err) == "" {
			err = fmt.Errorf("解密归档: %w", src.err)
		}
		return s.loadFailed(ctx, k, profileID, access, err)
	}
	return s.setLocal(ctx, k, p.Revision, nil, fence)
}

// loadFailed 处理装载失败：DELETE、独占时释放这块屏的租约、记 profile_error（orbd 的错误码，否则 load_failed）。
func (s *Service) loadFailed(ctx context.Context, k deskKey, profileID, access string, cause error) error {
	code := orbdCode(cause)
	if code == "" {
		code = "load_failed"
	}
	slog.Warn("装载浏览器 Profile 失败", "screen", k.String(), "profile", profileID, "code", code, "err", cause)
	resp, err := s.orbdCall(ctx, k, http.MethodDelete, "/desktop/profile", nil, nil, 0)
	if err == nil {
		resp.Body.Close()
	}
	if access == accessExclusive {
		if _, err := s.st.Q.ReleaseBrowserProfileByScreen(ctx, db.ReleaseBrowserProfileByScreenParams{OrbID: k.OrbID, Screen: k.Screen}); err != nil {
			slog.Warn("释放 Profile 租约失败", "screen", k.String(), "err", err)
		}
	}
	if err := s.setLocal(ctx, k, -1, &code, 0); err != nil {
		return err
	}
	return cause
}

// trackedReader 记下底层读取器的第一个非 EOF 错误（归档解密失败与传输失败区分开）。
type trackedReader struct {
	r   io.Reader
	err error
}

func (t *trackedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF && t.err == nil {
		t.err = err
	}
	return n, err
}

// profileModeParams 返回发给 k 所在 orbd 的 profile.mode 参数：非 main 屏带 screen（main 省略，旧 orbd 照旧可解）。
func profileModeParams(k deskKey, profileID string, reason apigen.BrowserProfileReadonlyReason) apigen.LinkCtlProfileModeParams {
	mp := apigen.LinkCtlProfileModeParams{ProfileID: profileID, Mode: apigen.BrowserProfileAccessReadonly, Reason: reason}
	if !k.main() {
		mp.Screen = new(k.Screen)
	}
	return mp
}

// takeover 把 Profile 从当前持有的屏手里转给 k：持有者可用时先请它活体保存（takeoverSaveTimeout；失败记
// takeover_unsaved 后继续），再在同一事务里按保存之前读到的围栏代数 StealBrowserProfile、把原持有屏降级为只读、
// 写 profile.taken_over；最后经 ctl 向原 orbd 发 profile.mode（带原持有屏）。CAS 失败则重读重试（至多 3 次）：
// 每次尝试都针对本次读到的（持有屏, 代数）先保存一次（同一对只存一次），新持有者刚产生的登录态不会被跳过；
// 没有持有者或持有者已是自己时不做任何事（随后的 Acquire 取得租约）。原持有屏可以在同一台 orb 上（M45 共享电脑）。
//
// profile.mode 只带 profileId / mode / reason / screen：接管方线程的标题与 id 只写进库（orb_desktops.readonly_by*，
// 面板据此展示），不下发给 orb（orb 对控制面不可信，见安全审查 F5）。
func (s *Service) takeover(ctx context.Context, k deskKey, p db.BrowserProfile) error {
	saved := ""
	for attempt := range 3 {
		holder, held := holderKey(p)
		if !held || holder == k {
			return nil
		}
		fence := p.Fence
		if key := fmt.Sprintf("%s/%d", holder, fence); key != saved {
			s.preTakeoverSave(ctx, holder, p)
			saved = key
		}
		if s.beforeSteal != nil {
			s.beforeSteal(k.String(), attempt)
		}
		var by *string
		var byThread *string
		if rep, err := s.st.Q.GetOrbRepresentativeThread(ctx, k.OrbID); err == nil {
			by, byThread = new(store.DisplayTitle(rep.Title)), &rep.ID
		}
		var newFence int64
		stolen := false
		err := s.st.Tx(ctx, func(q *db.Queries) error {
			f, err := q.StealBrowserProfile(ctx, db.StealBrowserProfileParams{OrbID: k.OrbID, Screen: k.Screen, Now: s.nowMs(), ID: p.ID, ExpectedFence: fence})
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if _, err := q.DemoteOrbDesktopReadonly(ctx, db.DemoteOrbDesktopReadonlyParams{
				ReadonlyBy: by, ReadonlyByThreadID: byThread, Now: s.nowMs(), OrbID: holder.OrbID, Screen: holder.Screen, ProfileID: p.ID,
			}); err != nil {
				return err
			}
			newFence, stolen = f, true
			return nil
		})
		if err != nil {
			return err
		}
		if stolen {
			detail := map[string]any{"by": k.OrbID, "fence": newFence}
			if !k.main() {
				detail["byScreen"] = k.Screen
			}
			s.event(ctx, p.ID, holder, apigen.BrowserProfileEventTakenOver, detail)
			if err := s.o.SendProfileMode(ctx, holder.OrbID, profileModeParams(holder, p.ID, apigen.BrowserProfileReadonlyReasonTakenOver)); err != nil {
				// 丢失无害：迟到的保存会被 confirmLease 与围栏挡下，下次同步的 PUT 也带 mode；
				// 它若迟到、落在原持有者反向接管之后，由 DesktopReported 的纠正以库为准改回。
				slog.Info("向原持有者发 profile.mode 失败（忽略）", "screen", holder.String(), "profile", p.ID, "err", err)
			}
			s.refresh(ctx, holder)
			return nil
		}
		var err2 error
		if p, err2 = getProfile(ctx, s.st.Q, p.ID); err2 != nil {
			return err2
		}
	}
	return errors.New("desktop: 接管时租约反复变化")
}

// preTakeoverSave 在接管前请原持有屏活体保存：它所在的 orb 已冻结 / 不可达时跳过；失败给 Profile 记 takeover_unsaved。
func (s *Service) preTakeoverSave(ctx context.Context, holder deskKey, p db.BrowserProfile) {
	orb, err := s.o.Get(ctx, holder.OrbID)
	if err != nil || orb.State != orbs.StateReady || s.usable(ctx, holder, orbs.FeatureDesktop, false, 0) != nil {
		slog.Info("接管：原持有者不可用，跳过保存", "screen", holder.String(), "profile", p.ID)
		return
	}
	cctx, cancel := context.WithTimeout(ctx, takeoverSaveTimeout)
	defer cancel()
	if err := s.checkin(cctx, holder, exportLive); err != nil {
		slog.Warn("接管：原持有者的保存失败，接管方装载更早的修订", "screen", holder.String(), "profile", p.ID, "err", err)
		code := string(apigen.TakeoverUnsaved)
		if serr := s.st.Q.SetBrowserProfileSaveError(ctx, db.SetBrowserProfileSaveErrorParams{SaveError: &code, Now: s.nowMs(), ID: p.ID}); serr != nil {
			slog.Warn("记录 Profile 保存错误失败", "profile", p.ID, "err", serr)
		}
	}
}

// ---- 保存 ----

// saveError 是一次保存失败（code ∈ too_large | export_failed）。
type saveError struct {
	code  string
	cause error
}

func (e *saveError) Error() string { return "desktop: save " + e.code + ": " + e.cause.Error() }
func (e *saveError) Unwrap() error { return e.cause }

// checkin 把一块屏本地的 Profile 存为新修订（mode ∈ live | closed）。
func (s *Service) checkin(ctx context.Context, k deskKey, mode string) error {
	unlock, err := s.orbLocks.lock(ctx, k.String())
	if err != nil {
		return err
	}
	defer unlock()
	return s.checkinLocked(ctx, k, mode)
}

// checkinLocked：只对独占绑定；持有者是别人 / 本地不是当前修订 / dirty=0 → 不保存。导出体经 LimitReader 同时算
// SHA-256 并 SealStream 到临时文件；摘要与当前修订相同不产生新修订；否则 rename 为 <revision+1>.oss 后
// SaveBrowserProfileRevision（被围栏挡下 → 删除新文件、记 profile.save_fenced，不报错）。
func (s *Service) checkinLocked(ctx context.Context, k deskKey, mode string) error {
	d, ok, err := s.getDesktop(ctx, k)
	if err != nil || !ok || d.ProfileID == nil || d.ProfileMode != accessExclusive {
		return err
	}
	p, err := getProfile(ctx, s.st.Q, *d.ProfileID)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Revision != d.LocalRev || d.Dirty == 0 {
		return nil
	}
	if s.beforeLease != nil {
		s.beforeLease(k.String())
	}
	fence, ok, err := s.confirmLease(ctx, k, d)
	if err != nil || !ok {
		return err
	}
	defer s.refresh(context.WithoutCancel(ctx), k)
	// 复核、纠正与（至多一次的）重试导出共用这一个预算
	tctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	export := func() (*http.Response, error) {
		return s.orbdCall(tctx, k, http.MethodGet, "/desktop/profile/export", url.Values{"mode": {mode}}, nil, 0)
	}
	resp, err := export()
	if orbdCode(err) == "profile_readonly" && s.reassertExclusive(tctx, k, p.ID, fence) {
		// 迟到的 profile.mode 把仍是当前持有者的这块屏降成了只读：以库为准改回独占后重试一次，
		// 否则停机 / 删除前的关闭式保存会被跳过，最新的登录态随容器一起丢失
		resp, err = export()
	}
	if err != nil {
		switch orbdCode(err) {
		case "no_profile", "profile_readonly":
			slog.Info("orbd 没有可导出的 Profile，跳过保存", "screen", k.String(), "profile", p.ID, "code", orbdCode(err))
			return nil
		case "browser_running":
			// mode=stopped：park 之后这块屏已被新活动重新拉起、浏览器又在跑。不打断它，这次不写回（dirty 保留，
			// 之后的冻结 / 停机 / 手动保存照常写回）。
			slog.Info("park 之后浏览器已重新运行，跳过这次写回", "screen", k.String(), "profile", p.ID)
			return nil
		case "too_large":
			// orbd 在开始输出前按还原端的条目数 / 解包大小上限检查过：超限不交出无法还原的归档，旧修订保留
			return s.saveFailed(ctx, k, p.ID, string(apigen.TooLarge), err)
		}
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("X-Oryn-Profile-Id"); got != p.ID {
		slog.Warn("导出的 Profile 与绑定不符，放弃保存", "screen", k.String(), "want", p.ID, "got", got)
		return nil
	}
	sites := profileSites(resp.Header)
	base := p.Revision
	dir := s.profileDir(p.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	next := base + 1
	w, err := s.cfg.Box.SealStream(tmp, archiveName(p.ID, next))
	if err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, w), io.LimitReader(resp.Body, maxArchiveBytes+1))
	if err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	if n > maxArchiveBytes {
		return s.saveFailed(ctx, k, p.ID, string(apigen.TooLarge), fmt.Errorf("归档超过 %d 字节", maxArchiveBytes))
	}
	if err := w.Close(); err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	if err := tmp.Sync(); err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	st, err := tmp.Stat()
	if err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	if err := tmp.Close(); err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if s.beforeSave != nil {
		s.beforeSave(k.String())
	}

	unlock, err := s.profLocks.lock(ctx, p.ID)
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := getProfile(ctx, s.st.Q, p.ID)
	if err != nil {
		return err
	}
	if cur.Revision == base && cur.ContentSha256 != nil && *cur.ContentSha256 == sum {
		slog.Debug("Profile 内容未变，不产生新修订", "screen", k.String(), "profile", p.ID)
		if sites != nil && (cur.SiteCount == nil || *cur.SiteCount != *sites) {
			// 内容没变但站点数变了（例如上次保存时浏览器没在运行、没算出计数）：按同样的持有者与围栏条件只写计数
			if _, err := s.st.Q.SetBrowserProfileSiteCount(ctx, db.SetBrowserProfileSiteCountParams{
				SiteCount: sites, ID: p.ID, OrbID: k.OrbID, Screen: k.Screen, Fence: fence,
			}); err != nil {
				slog.Warn("记录 Profile 站点数失败", "screen", k.String(), "profile", p.ID, "err", err)
			}
		}
		return nil
	}
	if cur.Revision != base {
		// 期间别的屏保存过：本次一定会被围栏挡下
		s.fenced(ctx, k, p.ID, fence, cur.Fence)
		return nil
	}
	final := s.archivePath(p.ID, next)
	if err := os.Rename(tmpName, final); err != nil {
		return s.saveFailed(ctx, k, p.ID, string(apigen.ExportFailed), err)
	}
	committed = true
	syncDir(dir)
	rev, err := s.st.Q.SaveBrowserProfileRevision(ctx, db.SaveBrowserProfileRevisionParams{
		SizeBytes: st.Size(), ContentSha256: sum, Now: s.nowMs(), SiteCount: sites, ID: p.ID, OrbID: k.OrbID, Screen: k.Screen, Fence: fence,
	})
	if errors.Is(err, sql.ErrNoRows) {
		_ = os.Remove(final)
		s.fenced(ctx, k, p.ID, fence, cur.Fence)
		return nil
	}
	if err != nil {
		_ = os.Remove(final)
		return err
	}
	if rev != next {
		// 不应发生（同一 Profile 的提交由 profLocks 串行）
		slog.Error("Profile 修订号与预期不符", "profile", p.ID, "want", next, "got", rev)
	}
	if err := s.setLocal(ctx, k, rev, nil, fence); err != nil {
		slog.Warn("记录本地修订失败", "screen", k.String(), "err", err)
	}
	s.pruneArchives(p.ID, rev)
	s.event(ctx, p.ID, k, apigen.BrowserProfileEventSaved, map[string]any{"revision": rev, "sizeBytes": st.Size(), "mode": mode})
	return nil
}

// profileSites 读导出响应头 X-Oryn-Profile-Sites（orbd 最近一次在浏览器运行时算出的站点数）：
// 非负十进制整数才采用；没有或非法 → nil（未知，库里保留旧值）。
func profileSites(h http.Header) *int64 {
	v := h.Get("X-Oryn-Profile-Sites")
	if v == "" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

// confirmLease 在一个事务里复核保存资格，给出本次保存要出示的围栏代数（ok=false = 不保存）：
//   - 绑定仍是同一 Profile 的独占，本地修订与围栏代数与开始保存时读到的一致，且就是 Profile 的当前修订与代数；
//   - 这块屏仍持有租约 → 沿用该代数；
//   - 租约空着且代数仍是这块屏上次持有时的值（期间没有别的屏持有过，例如冻结释放租约后停机前的关闭式保存）
//     → 重新取得租约并记下新代数；
//   - 其余（已被接管降级、别的屏持有或持有过）→ 不保存。迟到的保存因此不能把已释放的租约重新领成新围栏。
func (s *Service) confirmLease(ctx context.Context, k deskKey, d db.OrbDesktop) (int64, bool, error) {
	if d.ProfileID == nil || d.Fence <= 0 {
		return 0, false, nil
	}
	var fence int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cd, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: k.OrbID, Screen: k.Screen})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cd.ProfileID == nil || *cd.ProfileID != *d.ProfileID || cd.ProfileMode != accessExclusive ||
			cd.LocalRev != d.LocalRev || cd.Fence != d.Fence {
			return nil
		}
		p, err := q.GetBrowserProfile(ctx, *cd.ProfileID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if p.Revision != cd.LocalRev || p.Fence != cd.Fence {
			return nil
		}
		switch {
		case heldBy(p, k):
			fence = p.Fence
		case p.HolderOrbID == nil:
			f, err := q.AcquireBrowserProfile(ctx, db.AcquireBrowserProfileParams{OrbID: k.OrbID, Screen: k.Screen, Now: s.nowMs(), ID: p.ID})
			if err != nil {
				return err
			}
			if err := q.SetOrbDesktopLocal(ctx, db.SetOrbDesktopLocalParams{
				LocalRev: cd.LocalRev, ProfileError: cd.ProfileError, Fence: f, Now: s.nowMs(), OrbID: k.OrbID, Screen: k.Screen,
			}); err != nil {
				return err
			}
			fence = f
		}
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	if fence == 0 {
		slog.Info("保存资格已失效（被接管或租约换过手），不保存", "screen", k.String(), "profile", *d.ProfileID, "fence", d.Fence)
	}
	return fence, fence > 0, nil
}

// reassertExclusive 在保存路径上处理 orbd 回的 profile_readonly（调用方持屏锁）：以库为准复核这块屏仍是
// profileID 的独占持有者——绑定是同一 Profile 的 exclusive、本地修订与围栏代数都是 Profile 的当前值、持有者是
// 这块屏且代数等于本次保存出示的 fence——成立则 PUT keep=1&mode=exclusive 把 orbd 改回独占（只改标记，不动
// 本地目录；标记的 Profile 不符时 orbd 回 profile_mismatch，这里不做全量装载，免得覆盖本地数据）。
// 返回 true 表示已改回、调用方可重试一次导出；复核不通过或纠正失败返回 false（照旧跳过保存）。
func (s *Service) reassertExclusive(ctx context.Context, k deskKey, profileID string, fence int64) bool {
	d, ok, err := s.getDesktop(ctx, k)
	if err != nil || !ok || d.ProfileID == nil || *d.ProfileID != profileID || d.ProfileMode != accessExclusive || d.Fence != fence {
		return false
	}
	p, err := getProfile(ctx, s.st.Q, profileID)
	if err != nil || !heldBy(p, k) || p.Fence != fence || p.Revision != d.LocalRev {
		return false
	}
	slog.Warn("保存时 orbd 报只读，但库里这块屏仍是独占持有者（迟到的 profile.mode），改回独占后重试导出", "screen", k.String(), "profile", profileID)
	q := url.Values{"id": {p.ID}, "name": {p.Name}, "mode": {accessExclusive}, "keep": {"1"}}
	resp, err := s.orbdCall(ctx, k, http.MethodPut, "/desktop/profile", q, http.NoBody, 0)
	if err != nil {
		slog.Warn("改回独占失败，跳过保存", "screen", k.String(), "profile", profileID, "err", err)
		return false
	}
	resp.Body.Close()
	return true
}

// fenced 记录一次被围栏挡下的保存（不报错给用户）。
func (s *Service) fenced(ctx context.Context, k deskKey, profileID string, fence, current int64) {
	s.event(ctx, profileID, k, apigen.BrowserProfileEventSaveFenced, map[string]any{"fence": fence, "currentFence": current})
}

// saveFailed 给 Profile 记 save_error、写 profile.save_failed，返回 *saveError。
func (s *Service) saveFailed(ctx context.Context, k deskKey, profileID, code string, cause error) error {
	bg := context.WithoutCancel(ctx)
	if err := s.st.Q.SetBrowserProfileSaveError(bg, db.SetBrowserProfileSaveErrorParams{SaveError: &code, Now: s.nowMs(), ID: profileID}); err != nil {
		slog.Warn("记录 Profile 保存错误失败", "profile", profileID, "err", err)
	}
	s.event(bg, profileID, k, apigen.BrowserProfileEventSaveFailed, map[string]any{"code": code, "error": cause.Error()})
	return &saveError{code: code, cause: cause}
}

// pruneArchives 删除比 keep 更旧的归档文件。
func (s *Service) pruneArchives(profileID string, keep int64) {
	entries, err := os.ReadDir(s.profileDir(profileID))
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".oss") {
			continue
		}
		rev, err := strconv.ParseInt(strings.TrimSuffix(name, ".oss"), 10, 64)
		if err != nil || rev >= keep {
			continue
		}
		if err := os.Remove(filepath.Join(s.profileDir(profileID), name)); err != nil {
			slog.Warn("删除旧归档失败", "profile", profileID, "file", name, "err", err)
		}
	}
}

// syncDir 尽力 fsync 目录（让 rename 落盘）。
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// ---- 生命周期钩子（orbs.DesktopHooks） ----

// screensOf 返回钩子要处理的屏：main 总在（即使还没有行），其余是这台 orb 有镜像行的非 main 屏——只在 orbd 声明了
// desktop-screens 时（旧 orbd 不认识 ?screen=）。onlyBound 为真时跳过从未装载过、也没有绑定的非 main 屏。
func (s *Service) screensOf(ctx context.Context, orbID string, onlyBound bool) ([]deskKey, []db.OrbDesktop) {
	keys := []deskKey{mainKey(orbID)}
	rows, err := s.st.Q.ListOrbDesktops(ctx, orbID)
	if err != nil {
		slog.Warn("列出 orb 的屏失败，只处理 main", "orb", orbID, "err", err)
		return keys, nil
	}
	multi := s.o.HasFeature(orbID, orbs.FeatureDesktopScreens)
	var out []db.OrbDesktop
	for _, d := range rows {
		if d.Screen == orbs.MainScreen {
			out = append(out, d)
			continue
		}
		if !multi || (onlyBound && d.ProfileID == nil && d.LocalRev < 0) {
			continue
		}
		keys = append(keys, deskKey{OrbID: orbID, Screen: d.Screen})
		out = append(out, d)
	}
	return keys, out
}

// BeforeReady 在 orb 进入 ready 之前同步每块屏的 Profile（main 与有绑定的非 main 屏；已 park 的屏由 orbd 只改标记，不拉起）。
func (s *Service) BeforeReady(ctx context.Context, orbID string) {
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	keys, _ := s.screensOf(cctx, orbID, true)
	for _, k := range keys {
		if err := s.sync(cctx, k); err != nil {
			slog.Warn("同步浏览器 Profile 失败", "screen", k.String(), "err", err)
		}
	}
}

// NeedsFreezeSave 报告冻结前是否值得保存：有一块屏是独占绑定、本地是当前修订、dirty、持有者为空或是它自己。
func (s *Service) NeedsFreezeSave(ctx context.Context, orbID string) bool {
	_, rows := s.screensOf(ctx, orbID, true)
	for _, d := range rows {
		if s.needsSave(ctx, d) {
			return true
		}
	}
	return false
}

// needsSave 是 NeedsFreezeSave 对一块屏的判定（只读库）。
func (s *Service) needsSave(ctx context.Context, d db.OrbDesktop) bool {
	if d.ProfileID == nil || d.ProfileMode != accessExclusive || d.Dirty == 0 {
		return false
	}
	p, err := getProfile(ctx, s.st.Q, *d.ProfileID)
	if err != nil {
		return false
	}
	return p.Revision == d.LocalRev && (p.HolderOrbID == nil || heldBy(p, deskKey{OrbID: d.OrbID, Screen: d.Screen}))
}

// BeforeFreeze 冻结前对每块屏活体保存（浏览器原样保留）。
func (s *Service) BeforeFreeze(ctx context.Context, orbID string) {
	s.hookCheckin(ctx, orbID, exportLive)
}

// BeforeShutdown 停机 / 删除前对每块屏关闭式保存。
func (s *Service) BeforeShutdown(ctx context.Context, orbID string) {
	s.hookCheckin(ctx, orbID, exportClosed)
}

// hookCheckin 逐块屏保存（共用一个 hookTimeout 预算；一块屏失败不影响其余）。
func (s *Service) hookCheckin(ctx context.Context, orbID, mode string) {
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	keys, _ := s.screensOf(cctx, orbID, true)
	for _, k := range keys {
		if err := s.checkin(cctx, k, mode); err != nil {
			slog.Warn("保存浏览器 Profile 失败", "screen", k.String(), "mode", mode, "err", err)
		}
	}
}

// ---- 以库为准纠正 orbd 本地的使用方式 ----

// reportedMode 是一块屏上报的本地 Profile 标记。
type reportedMode struct {
	profileID string
	mode      apigen.BrowserProfileAccess
}

// DesktopReported 实现 orbs.DesktopHooks（不阻塞）：st 的顶层字段属于 screen；desktop.state 通知（screen = main）另在
// screens[] 里带其余屏。记下每块屏最新的 Profile 标记并排入纠正队列，同时记下 park 判定要用的活动（见 screens.go）。
func (s *Service) DesktopReported(orbID, screen string, st apigen.LinkCtlDesktopStateParams) {
	k := keyOf(orbID, screen)
	s.noteMode(k, st.ProfileID, st.ProfileMode)
	if !k.main() {
		return
	}
	for _, sc := range st.Screens {
		if !orbs.ValidScreenID(sc.ID) {
			continue
		}
		sk := deskKey{OrbID: orbID, Screen: sc.ID}
		s.noteActivity(sk, sc)
		if !sk.main() {
			s.noteMode(sk, sc.ProfileID, sc.ProfileMode)
		}
	}
}

// noteMode 排入一块屏的纠正（报告里没有 Profile 标记时不排）。
func (s *Service) noteMode(k deskKey, profileID *string, mode *apigen.BrowserProfileAccess) {
	if profileID == nil || *profileID == "" || mode == nil {
		return
	}
	s.fixMu.Lock()
	_, queued := s.fixes[k]
	s.fixes[k] = reportedMode{profileID: *profileID, mode: *mode}
	s.fixMu.Unlock()
	if !queued {
		s.modeFixes.push(k)
	}
}

func (s *Service) modeFixLoop() {
	for {
		k, ok := s.modeFixes.pop(s.ctx)
		if !ok {
			return
		}
		s.fixMu.Lock()
		rm, has := s.fixes[k]
		delete(s.fixes, k)
		s.fixMu.Unlock()
		if has {
			s.fixMode(s.ctx, k, rm)
		}
		if s.onModeFixed != nil {
			s.onModeFixed(k.String())
		}
	}
}

// fixMode 让 orbd 上一块屏本地标记的使用方式与库里的绑定一致（profile.mode 没有代数，消息可能迟到）：
//   - orbd 报只读、库里是这块屏独占且仍持有当前修订与代数（迟到的降级落在反向接管之后）→ 按绑定重新装载
//     （本地就是当前修订，即 keep=1&mode=exclusive），orbd 恢复独占、dirty 按浏览器是否在运行重算；
//   - orbd 报独占、库里已降为只读（profile.mode 丢失）→ 重发 profile.mode。
//
// 两种动作都只是把 orbd 改成库里的样子，基于过时的报告执行也无害；持屏锁，与同步 / 保存串行。
func (s *Service) fixMode(ctx context.Context, k deskKey, rm reportedMode) {
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	unlock, err := s.orbLocks.lock(cctx, k.String())
	if err != nil {
		return
	}
	defer unlock()
	d, ok, err := s.getDesktop(cctx, k)
	if err != nil || !ok || d.ProfileID == nil || *d.ProfileID != rm.profileID {
		return
	}
	reported := string(rm.mode)
	switch {
	case reported == accessReadonly && d.ProfileMode == accessExclusive:
		p, err := getProfile(cctx, s.st.Q, *d.ProfileID)
		if err != nil || !heldBy(p, k) || p.Fence != d.Fence || d.LocalRev != p.Revision {
			return
		}
		slog.Warn("orbd 把当前持有者的 Profile 记成了只读（迟到的 profile.mode），以库为准改回独占", "screen", k.String(), "profile", p.ID)
		if err := s.load(cctx, k, d, p.ID, d.Fence, accessExclusive); err != nil {
			slog.Warn("纠正 Profile 使用方式失败", "screen", k.String(), "profile", p.ID, "err", err)
		}
		s.refresh(context.WithoutCancel(cctx), k)
	case reported == accessExclusive && d.ProfileMode == accessReadonly:
		reason := apigen.BrowserProfileReadonlyReasonRequested
		if d.ReadonlyReason != nil {
			reason = apigen.BrowserProfileReadonlyReason(*d.ReadonlyReason)
		}
		slog.Info("orbd 仍以独占使用已降为只读的 Profile，重发 profile.mode", "screen", k.String(), "profile", *d.ProfileID)
		if err := s.o.SendProfileMode(cctx, k.OrbID, profileModeParams(k, *d.ProfileID, reason)); err != nil {
			slog.Info("重发 profile.mode 失败（忽略）", "screen", k.String(), "err", err)
		}
	}
}

// ---- 面向 REST 的操作 ----

// SetOrbProfile 切换 orb 上 screen 这块屏（空 = main）选用的 Profile（profileID 为空 = 解除）：先唤醒；以 exclusive
// 选用正被别的屏（本 orb 或别的 orb 上）持有的 Profile → profile_in_use（不做任何改动）；以 takeover 选用则在同步时接管。
// 这块屏当前独占持有另一个 Profile 时先关闭式保存，再在一个事务里释放旧租约、取得目标租约并写绑定；目标在保存期间
// 被别的屏取得 → 事务回滚、按原绑定重新装载，返回 profile_in_use。非 main 屏而 orbd 不支持 desktop-screens → ErrOrbdOutdated。
func (s *Service) SetOrbProfile(ctx context.Context, orbID, screen, profileID string, mode apigen.BrowserProfileMode) error {
	k := keyOf(orbID, screen)
	mode, err := normMode(mode)
	if err != nil {
		return err
	}
	if err := s.usable(ctx, k, orbs.FeatureDesktop, true, wakeWait); err != nil {
		return err
	}
	if profileID != "" {
		p, err := getProfile(ctx, s.st.Q, profileID)
		if err != nil {
			return err
		}
		if mode == apigen.BrowserProfileModeExclusive && heldByOther(p, k) {
			return s.inUse(ctx, s.st.Q, p)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	unlock, err := s.orbLocks.lock(cctx, k.String())
	if err != nil {
		return err
	}
	defer unlock()
	// 搬迁（M37 热换）期间不改绑定：HandOver 会把这台 orb 的绑定原样带到新 orb
	if err := notSwapping(cctx, s.st.Q, orbID); err != nil {
		return err
	}
	access := accessExclusive
	if mode == apigen.BrowserProfileModeReadonly {
		access = accessReadonly
	}
	d, ok, err := s.getDesktop(cctx, k)
	if err != nil {
		return err
	}
	var same bool
	if !ok || d.ProfileID == nil {
		same = profileID == ""
	} else {
		same = *d.ProfileID == profileID && d.ProfileMode == access
	}
	exclusiveSwitch := !same && profileID != "" && mode == apigen.BrowserProfileModeExclusive
	if exclusiveSwitch {
		// 锁内复核：锁外预检之后目标可能已被别的屏取得，此时还没动旧 Profile
		p, err := getProfile(cctx, s.st.Q, profileID)
		if err != nil {
			return err
		}
		if heldByOther(p, k) {
			return s.inUse(cctx, s.st.Q, p)
		}
	}
	leaving := ok && d.ProfileID != nil && d.ProfileMode == accessExclusive && !same
	if leaving {
		if err := s.checkinLocked(cctx, k, exportClosed); err != nil {
			slog.Warn("切换 Profile 前保存失败（继续）", "screen", k.String(), "profile", *d.ProfileID, "err", err)
		}
	}
	// 同一绑定不重写（重写会把 local_rev 置 -1、强制重装）；对已持有的 Profile 再要求接管也无需重写
	rebind := !same || (mode == apigen.BrowserProfileModeTakeover && !s.holds(cctx, k, profileID))
	// 释放旧租约、取得目标租约（与所有申请方同一个 CAS）与写绑定同一事务：取不到目标就什么都不改
	err = s.st.Tx(cctx, func(q *db.Queries) error {
		// 与搬迁受理同一把写锁复核：锁外检查之后受理的搬迁不会被这里的改绑落空
		if err := notSwapping(cctx, q, orbID); err != nil {
			return err
		}
		if leaving {
			if _, err := q.ReleaseBrowserProfileByScreen(cctx, db.ReleaseBrowserProfileByScreenParams{OrbID: k.OrbID, Screen: k.Screen}); err != nil {
				return err
			}
		}
		if exclusiveSwitch {
			if _, err := q.AcquireBrowserProfile(cctx, db.AcquireBrowserProfileParams{OrbID: k.OrbID, Screen: k.Screen, Now: s.nowMs(), ID: profileID}); err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				p, err := getProfile(cctx, q, profileID)
				if err != nil {
					return err
				}
				return s.inUse(cctx, q, p)
			}
		}
		if rebind {
			return q.UpsertOrbDesktopProfile(cctx, bindingOn(k, profileID, mode, s.nowMs()))
		}
		return nil
	})
	if err != nil {
		if leaving {
			// 关闭式保存已经关掉了旧浏览器：绑定与租约未变，按原绑定重新装载
			if serr := s.syncLocked(cctx, k); serr != nil {
				slog.Warn("切换失败后重新装载原 Profile 失败", "screen", k.String(), "profile", *d.ProfileID, "err", serr)
			}
		}
		return err
	}
	if rebind && k.main() {
		// 有效出口可能跟着 Profile 的代理变了：在装载（浏览器重启）之前下发。出口转发器按 orb，跟随 main 屏的绑定
		s.bindingChanged(cctx, orbID)
	}
	return s.syncLocked(cctx, k)
}

// bindingOn 返回把 profileID 以 mode 绑定到 k 这块屏的参数（见 orbs.ProfileBinding）。
func bindingOn(k deskKey, profileID string, mode apigen.BrowserProfileMode, now int64) db.UpsertOrbDesktopProfileParams {
	p := orbs.ProfileBinding(k.OrbID, profileID, mode, now)
	p.Screen = k.Screen
	return p
}

// notSwapping 在 orb 有未结束的搬迁（M37 热换，作为来源或目标）时返回 409 orb_swapping。
func notSwapping(ctx context.Context, q *db.Queries, orbID string) error {
	_, err := q.GetActiveSwapOpByOrb(ctx, orbID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	return errSwapping
}

// HandOver 把 from 的 Profile 绑定与独占租约、以及桌面出口的临时覆盖（M36 proxy_override）移交给 to（M37 热换改绑；
// 跨计划契约 8）。只作用于 main 屏：热换只发生在线程 orb 上，它们只有 main。两台 orb 按 id 顺序加屏锁；from 独占持有
// Profile 时先关闭式保存（失败记录并继续）；然后一个事务里释放 from 的租约 → 由 to 取得 → 以原模式写 to 的绑定、把 from
// 的绑定清为不用 → 复制 proxy_override → inTx(q)。事务失败时绑定与租约都不变，按原绑定重新装载 from；成功后通知出口
// 重新下发（BindingChanged）并装载 to。from 没有桌面行时只执行 inTx。from 的绑定是独占、但租约已被别的屏接管时只复制
// 绑定（to 装载时视为 in_use）。
func (s *Service) HandOver(ctx context.Context, from, to string, inTx func(q *db.Queries) error) error {
	cctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	fk, tk := mainKey(from), mainKey(to)
	first, second := fk, tk
	if second.String() < first.String() {
		first, second = second, first
	}
	unlock1, err := s.orbLocks.lock(cctx, first.String())
	if err != nil {
		return err
	}
	defer unlock1()
	unlock2, err := s.orbLocks.lock(cctx, second.String())
	if err != nil {
		return err
	}
	defer unlock2()
	d, ok, err := s.getDesktop(cctx, fk)
	if err != nil {
		return err
	}
	bound := ok && d.ProfileID != nil
	override := ok && d.ProxyOverride != nil
	leaving := bound && d.ProfileMode == accessExclusive && s.holds(cctx, fk, *d.ProfileID)
	if leaving {
		if err := s.checkinLocked(cctx, fk, exportClosed); err != nil {
			slog.Warn("移交 Profile 前保存失败（继续）", "from", from, "to", to, "profile", *d.ProfileID, "err", err)
		}
	}
	err = s.st.Tx(cctx, func(q *db.Queries) error {
		now := s.nowMs()
		if leaving {
			if _, err := q.ReleaseBrowserProfileByScreen(cctx, db.ReleaseBrowserProfileByScreenParams{OrbID: fk.OrbID, Screen: fk.Screen}); err != nil {
				return err
			}
			if _, err := q.AcquireBrowserProfile(cctx, db.AcquireBrowserProfileParams{OrbID: tk.OrbID, Screen: tk.Screen, Now: now, ID: *d.ProfileID}); err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				p, err := getProfile(cctx, q, *d.ProfileID)
				if err != nil {
					return err
				}
				return s.inUse(cctx, q, p)
			}
		}
		if bound {
			mode := apigen.BrowserProfileModeExclusive
			if d.ProfileMode == accessReadonly {
				mode = apigen.BrowserProfileModeReadonly
			}
			if err := q.UpsertOrbDesktopProfile(cctx, bindingOn(tk, *d.ProfileID, mode, now)); err != nil {
				return err
			}
			if err := q.UpsertOrbDesktopProfile(cctx, bindingOn(fk, "", "", now)); err != nil {
				return err
			}
		}
		if override {
			if err := q.SetOrbDesktopProxyOverride(cctx, db.SetOrbDesktopProxyOverrideParams{OrbID: tk.OrbID, Screen: tk.Screen, ProxyOverride: d.ProxyOverride, Now: now}); err != nil {
				return err
			}
		}
		return inTx(q)
	})
	if err != nil {
		if leaving {
			// 关闭式保存已经关掉了旧浏览器：绑定与租约未变，按原绑定重新装载
			if serr := s.syncLocked(cctx, fk); serr != nil {
				slog.Warn("移交失败后重新装载原 Profile 失败", "orb", from, "profile", *d.ProfileID, "err", serr)
			}
		}
		return err
	}
	if !bound && !override {
		return nil
	}
	// 有效出口可能随绑定 / 覆盖变了：在装载（浏览器启动）之前下发
	s.bindingChanged(cctx, to)
	if bound {
		if err := s.syncLocked(cctx, tk); err != nil {
			// 改绑已提交：装载失败与 SetOrbProfile 之后的装载失败相同，由下一次 BeforeReady / 同步重试
			slog.Warn("移交后装载 Profile 失败", "orb", to, "profile", *d.ProfileID, "err", err)
		}
	}
	return nil
}

// Save 手动「立即保存」screen 这块屏（空 = main）的 Profile（活体）；这块屏没有独占持有 Profile → no_profile，
// 只读副本 → profile_readonly。
func (s *Service) Save(ctx context.Context, orbID, screen string) (apigen.BrowserProfile, error) {
	k := keyOf(orbID, screen)
	if err := s.usable(ctx, k, orbs.FeatureDesktop, true, wakeWait); err != nil {
		return apigen.BrowserProfile{}, err
	}
	d, ok, err := s.getDesktop(ctx, k)
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	if !ok || d.ProfileID == nil {
		return apigen.BrowserProfile{}, errNoProfile
	}
	if d.ProfileMode == accessReadonly {
		return apigen.BrowserProfile{}, errReadonly
	}
	p, err := getProfile(ctx, s.st.Q, *d.ProfileID)
	if err != nil {
		return apigen.BrowserProfile{}, err
	}
	if !heldBy(p, k) {
		return apigen.BrowserProfile{}, errNoProfile
	}
	if err := s.checkin(ctx, k, exportLive); err != nil {
		var se *saveError
		if errors.As(err, &se) {
			if se.code == string(apigen.TooLarge) {
				return apigen.BrowserProfile{}, errf(http.StatusRequestEntityTooLarge, "profile_too_large", "Profile 归档超过上限")
			}
			return apigen.BrowserProfile{}, errf(http.StatusBadGateway, "profile_save_failed", se.cause.Error())
		}
		return apigen.BrowserProfile{}, err
	}
	return s.get(ctx, p.ID)
}

// SetBrowser 启动或停止 orb 上 screen 这块屏（空 = main）的浏览器，把 orbd 返回的状态写进这块屏的镜像。
func (s *Service) SetBrowser(ctx context.Context, orbID, screen string, run bool) error {
	_, err := s.browser(ctx, keyOf(orbID, screen), run)
	return err
}

// browser 同 SetBrowser，另返回 orbd 回的桌面状态（start 时 orbd 等到 DevTools 就绪才应答）。
func (s *Service) browser(ctx context.Context, k deskKey, run bool) (apigen.LinkCtlDesktopStateParams, error) {
	var st apigen.LinkCtlDesktopStateParams
	if err := s.usable(ctx, k, orbs.FeatureDesktop, true, wakeWait); err != nil {
		return st, err
	}
	path := "/desktop/browser/stop"
	if run {
		path = "/desktop/browser/start"
	}
	cctx, cancel := context.WithTimeout(ctx, browserTimeout)
	defer cancel()
	resp, err := s.orbdCall(cctx, k, http.MethodPost, path, nil, nil, 0)
	if err != nil {
		if orbdCode(err) == "not_ready" {
			return st, errf(http.StatusServiceUnavailable, "orb_unavailable", "桌面或 Profile 尚未就绪")
		}
		return st, screenErr(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return st, fmt.Errorf("desktop: orbd 返回的桌面状态无效: %w", err)
	}
	s.o.ApplyDesktopReply(ctx, k.OrbID, k.Screen, st)
	return st, nil
}

// SetControl 接管（take）或交还（release）orb 上 screen 这块屏（空 = main）的桌面控制，把 orbd 返回的状态写进镜像。
// take 先唤醒 orb；release 不唤醒（不可用时 orbd 本就无从持有控制）。orbd 不认识该路由（旧 orbd）→ ErrOrbdOutdated。
func (s *Service) SetControl(ctx context.Context, orbID, screen string, take bool) error {
	k := keyOf(orbID, screen)
	if err := s.usable(ctx, k, orbs.FeatureDesktop, take, wakeWait); err != nil {
		return err
	}
	path := "/desktop/control/release"
	if take {
		path = "/desktop/control/take"
	}
	cctx, cancel := context.WithTimeout(ctx, browserTimeout)
	defer cancel()
	resp, err := s.orbdCall(cctx, k, http.MethodPost, path, nil, nil, 0)
	if err != nil {
		var oe *orbdError
		if errors.As(err, &oe) && oe.Status == http.StatusNotFound && oe.Code != codeScreenNotFound {
			return orbs.ErrOrbdOutdated
		}
		return screenErr(err)
	}
	defer resp.Body.Close()
	var st apigen.LinkCtlDesktopStateParams
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return fmt.Errorf("desktop: orbd 返回的桌面状态无效: %w", err)
	}
	s.o.ApplyDesktopReply(ctx, k.OrbID, k.Screen, st)
	return nil
}

// holds 报告 k 这块屏是否独占持有 Profile。
func (s *Service) holds(ctx context.Context, k deskKey, profileID string) bool {
	p, err := getProfile(ctx, s.st.Q, profileID)
	return err == nil && heldBy(p, k)
}
