package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/browserproxy"
)

// BrowserProxiesDeps 是 M36 浏览器出口代理接口的依赖。
type BrowserProxiesDeps struct {
	Service *browserproxy.Service
}

// browserProxySvc 返回出口代理服务；未注入时写出 501。
func (s *Server) browserProxySvc(w http.ResponseWriter) (*browserproxy.Service, bool) {
	if s.BrowserProxies == nil || s.BrowserProxies.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "browser proxy service not configured")
		return nil, false
	}
	return s.BrowserProxies.Service, true
}

// writeBrowserProxyErr 把出口代理服务的错误映射为响应：*browserproxy.Error 按其状态与码（proxy_in_use 的体为
// ProxyInUseConflict），orb 通道的错误（唤醒、orbd 不支持等）经 writeOrbHTTPErr，其它按通用映射。
func writeBrowserProxyErr(w http.ResponseWriter, r *http.Request, err error) {
	var be *browserproxy.Error
	if errors.As(err, &be) {
		if body := be.ErrorBody(); body != nil {
			WriteJSON(w, be.Status, body)
			return
		}
		WriteError(w, be.Status, be.Code, be.Message)
		return
	}
	if isOrbChannelErr(err) {
		writeOrbHTTPErr(w, err, false)
		return
	}
	writeErr(w, r, err)
}

// ListBrowserProxies 实现 GET /api/v1/browser-proxies。
func (s *Server) ListBrowserProxies(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.browserProxySvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context())
	if err != nil {
		writeBrowserProxyErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.BrowserProxyList{Proxies: list})
}

// CreateBrowserProxy 实现 POST /api/v1/browser-proxies。
func (s *Server) CreateBrowserProxy(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.browserProxySvc(w)
	if !ok {
		return
	}
	var req apigen.BrowserProxyCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := svc.Create(r.Context(), req)
	if err != nil {
		writeBrowserProxyErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, p)
}

// UpdateBrowserProxy 实现 PATCH /api/v1/browser-proxies/{id}。
func (s *Server) UpdateBrowserProxy(w http.ResponseWriter, r *http.Request, id apigen.BrowserProxyIDPath) {
	svc, ok := s.browserProxySvc(w)
	if !ok {
		return
	}
	var req apigen.BrowserProxyPatch
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := svc.Update(r.Context(), id, req)
	if err != nil {
		writeBrowserProxyErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, p)
}

// DeleteBrowserProxy 实现 DELETE /api/v1/browser-proxies/{id}。
func (s *Server) DeleteBrowserProxy(w http.ResponseWriter, r *http.Request, id apigen.BrowserProxyIDPath) {
	svc, ok := s.browserProxySvc(w)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), id); err != nil {
		writeBrowserProxyErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TestBrowserProxy 实现 POST /api/v1/browser-proxies/{id}/test。
func (s *Server) TestBrowserProxy(w http.ResponseWriter, r *http.Request, id apigen.BrowserProxyIDPath) {
	svc, ok := s.browserProxySvc(w)
	if !ok {
		return
	}
	res, err := svc.Test(r.Context(), id)
	if err != nil {
		writeBrowserProxyErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

// SetOrbDesktopProxy 实现 PUT /api/v1/orbs/{id}/desktop/proxy（M36）。
func (s *Server) SetOrbDesktopProxy(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath) {
	svc, ok := s.browserProxySvc(w)
	if !ok {
		return
	}
	var req apigen.OrbDesktopProxyPut
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := svc.SetOrbOverride(r.Context(), id, req); err != nil {
		writeBrowserProxyErr(w, r, err)
		return
	}
	s.writeOrb(w, r, id, http.StatusOK)
}
