package api

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/desktop"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// DesktopDeps 是 M8 桌面与浏览器 Profile 接口的依赖。桌面 WebSocket（desktop.WSPath）经 Deps.Mounts 挂载。
type DesktopDeps struct {
	Service *desktop.Service
}

// desktopSvc 返回 Profile 服务；未注入时写出 501。
func (s *Server) desktopSvc(w http.ResponseWriter) (*desktop.Service, bool) {
	if s.Desktop == nil || s.Desktop.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "desktop service not configured")
		return nil, false
	}
	return s.Desktop.Service, true
}

// writeDesktopErr 把 Profile 服务的错误映射为响应：*desktop.Error 按其状态与码（profile_in_use 的体为
// ProfileInUseConflict），orb 通道的错误经 writeOrbHTTPErr。
func writeDesktopErr(w http.ResponseWriter, r *http.Request, err error) {
	var de *desktop.Error
	if errors.As(err, &de) {
		if body := de.ErrorBody(); body != nil {
			WriteJSON(w, de.Status, body)
			return
		}
		WriteError(w, de.Status, de.Code, de.Message)
		return
	}
	if isOrbChannelErr(err) {
		writeOrbHTTPErr(w, err, false)
		return
	}
	writeErr(w, r, err)
}

// ListBrowserProfiles 实现 GET /api/v1/browser-profiles。
func (s *Server) ListBrowserProfiles(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context())
	if err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.BrowserProfileList{Profiles: list})
}

// CreateBrowserProfile 实现 POST /api/v1/browser-profiles。
func (s *Server) CreateBrowserProfile(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	var req apigen.BrowserProfileCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := svc.Create(r.Context(), req)
	if err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, p)
}

// UpdateBrowserProfile 实现 PATCH /api/v1/browser-profiles/{id}。
func (s *Server) UpdateBrowserProfile(w http.ResponseWriter, r *http.Request, id apigen.BrowserProfileIDPath) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	var req apigen.BrowserProfilePatch
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := svc.Update(r.Context(), id, req)
	if err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, p)
}

// DeleteBrowserProfile 实现 DELETE /api/v1/browser-profiles/{id}。
func (s *Server) DeleteBrowserProfile(w http.ResponseWriter, r *http.Request, id apigen.BrowserProfileIDPath) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id); err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deskScreen 读可选的 `screen` 查询参数（M45；缺省 main）：格式不对写出 400 invalid_request 并返回 false。
func deskScreen(w http.ResponseWriter, p *apigen.OrbScreenQuery) (string, bool) {
	if p == nil || *p == "" {
		return orbs.MainScreen, true
	}
	if !orbs.ValidScreenID(*p) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "screen must match ^[a-z0-9]{1,16}$")
		return "", false
	}
	return *p, true
}

// SetOrbDesktopProfile 实现 PUT /api/v1/orbs/{id}/desktop/profile。
func (s *Server) SetOrbDesktopProfile(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.SetOrbDesktopProfileParams) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, params.Screen)
	if !ok {
		return
	}
	var req apigen.OrbDesktopProfilePut
	if !decodeJSON(w, r, &req) {
		return
	}
	var mode apigen.BrowserProfileMode
	if req.ProfileMode != nil {
		mode = *req.ProfileMode
	}
	if err := svc.SetOrbProfile(r.Context(), id, screen, req.ProfileID, mode); err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusOK)
}

// SetOrbDesktopControl 实现 POST /api/v1/orbs/{id}/desktop/control。
func (s *Server) SetOrbDesktopControl(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.SetOrbDesktopControlParams) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, params.Screen)
	if !ok {
		return
	}
	var req apigen.OrbDesktopControlRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !req.Action.Valid() {
		WriteError(w, http.StatusBadRequest, "invalid_request", "action must be take or release")
		return
	}
	if err := svc.SetControl(r.Context(), id, screen, req.Action == apigen.OrbDesktopControlActionTake); err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusOK)
}

// SaveOrbDesktopProfile 实现 POST /api/v1/orbs/{id}/desktop/profile/save。
func (s *Server) SaveOrbDesktopProfile(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.SaveOrbDesktopProfileParams) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, params.Screen)
	if !ok {
		return
	}
	p, err := svc.Save(r.Context(), id, screen)
	if err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, p)
}

// StartOrbBrowser 实现 POST /api/v1/orbs/{id}/desktop/browser/start。
func (s *Server) StartOrbBrowser(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.StartOrbBrowserParams) {
	s.setOrbBrowser(w, r, id, params.Screen, true)
}

// StopOrbBrowser 实现 POST /api/v1/orbs/{id}/desktop/browser/stop。
func (s *Server) StopOrbBrowser(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.StopOrbBrowserParams) {
	s.setOrbBrowser(w, r, id, params.Screen, false)
}

// LaunchOrbDesktopApp 实现 POST /api/v1/orbs/{id}/desktop/apps/{app}/launch（M25）。
func (s *Server) LaunchOrbDesktopApp(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, app apigen.OrbDesktopAppIDPath, params apigen.LaunchOrbDesktopAppParams) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, params.Screen)
	if !ok {
		return
	}
	if err := svc.LaunchApp(r.Context(), id, screen, app); err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusOK)
}

// GetOrbDesktopAppIcon 实现 GET /api/v1/orbs/{id}/desktop/apps/{app}/icon（M25）。不唤醒 orb。
func (s *Server) GetOrbDesktopAppIcon(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, app apigen.OrbDesktopAppIDPath, params apigen.GetOrbDesktopAppIconParams) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, params.Screen)
	if !ok {
		return
	}
	ct, body, err := svc.AppIcon(r.Context(), id, screen, app)
	if err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	defer body.Close()
	h := w.Header()
	// 字节来自 orb：类型已限定为 PNG / SVG；不许探测，且直接打开时不执行 SVG 里的脚本
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, body)
}

// OperateOrbDesktopWindow 实现 POST /api/v1/orbs/{id}/desktop/windows/{window}/{action}（M25）。
func (s *Server) OperateOrbDesktopWindow(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, window apigen.OrbDesktopWindowIDPath, action apigen.OrbDesktopWindowActionPath, params apigen.OperateOrbDesktopWindowParams) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, params.Screen)
	if !ok {
		return
	}
	if err := svc.WindowAction(r.Context(), id, screen, window, string(action)); err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusOK)
}

func (s *Server) setOrbBrowser(w http.ResponseWriter, r *http.Request, id string, screenParam *apigen.OrbScreenQuery, run bool) {
	svc, ok := s.desktopSvc(w)
	if !ok {
		return
	}
	screen, ok := deskScreen(w, screenParam)
	if !ok {
		return
	}
	if err := svc.SetBrowser(r.Context(), id, screen, run); err != nil {
		writeDesktopErr(w, r, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusOK)
}

// isOrbChannelErr 判断 err 是否来自 orb 通道（唤醒 / 可用性判定 / 拨号）。
func isOrbChannelErr(err error) bool {
	return errors.Is(err, orbs.ErrNotFound) || errors.Is(err, orbs.ErrOrbGone) || errors.Is(err, orbs.ErrOrbdOutdated) ||
		errors.Is(err, orbs.ErrOrbNotReady) || errors.Is(err, context.Canceled)
}
