package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/favicon"
)

// FaviconDeps 是网站图标代取（favicon.go）。
type FaviconDeps struct {
	Service *favicon.Service
}

// GetFavicon 对应 `GET favicon?host=`：控制面代取站点图标，浏览器只请求同源。
func (s *Server) GetFavicon(w http.ResponseWriter, r *http.Request, params apigen.GetFaviconParams) {
	if s.Favicon == nil || s.Favicon.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "favicon service not configured")
		return
	}
	host, err := favicon.NormalizeHost(params.Host)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "host must be a public domain name without scheme, port or path")
		return
	}
	icon, err := s.Favicon.Service.Get(r.Context(), host)
	if errors.Is(err, favicon.ErrNotFound) {
		// 浏览器对 404 也按 Cache-Control 缓存，免得每次渲染都再问一遍
		w.Header().Set("Cache-Control", "private, max-age=3600")
		WriteError(w, http.StatusNotFound, "not_found", "no icon for this host")
		return
	}
	if err != nil {
		WriteError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	h := w.Header()
	h.Set("Content-Type", icon.Type)
	h.Set("Content-Length", strconv.Itoa(len(icon.Bytes)))
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	_, _ = w.Write(icon.Bytes)
}
