package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/health"
)

// writeHealthErr 把 internal/health 的错误映射成响应。
func writeHealthErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, health.ErrConsentRequired):
		WriteError(w, http.StatusForbidden, health.CodeConsentRequired, err.Error())
	case errors.Is(err, health.ErrInvalid):
		writeErr(w, r, errInvalid(err.Error()))
	default:
		writeErr(w, r, err)
	}
}

// GetHealthSettings 对应 `GET settings/health`。
func (s *Server) GetHealthSettings(w http.ResponseWriter, r *http.Request) {
	out, err := health.New(s.Store, nil).Settings(r.Context())
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutHealthSettings 对应 `PUT settings/health`：同意或撤回；撤回时删除全部健康数据。变化后全局助手的对话在静止后重启
// （健康工具随之增减）；重启之前的调用在执行时现查同意，撤回立即生效。
func (s *Server) PutHealthSettings(w http.ResponseWriter, r *http.Request) {
	// enabled 必填：缺省或 null 回 400，而不是当成撤回并删除数据
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeErr(w, r, errInvalid("enabled 须为布尔值"))
		return
	}
	changed, err := health.New(s.Store, nil).SetConsent(r.Context(), *req.Enabled)
	if errors.Is(err, health.ErrNoOwner) {
		savedOwner(w, r, 0, nil)
		return
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if changed && s.Coord != nil && s.Coord.Service != nil {
		s.Coord.Service.OnHealthConsentChanged(r.Context())
	}
	s.GetHealthSettings(w, r)
}

// PutHealthDays 对应 `PUT health-data/days`：iOS App 上传每日汇总，只接受设备令牌（数据按设备分开存）。
func (s *Server) PutHealthDays(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	if p.Kind != auth.KindDevice {
		WriteError(w, http.StatusForbidden, "forbidden", "只有已配对的 App 可以上传健康数据")
		return
	}
	var req apigen.HealthDaysUpload
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := health.New(s.Store, nil).Upload(r.Context(), p.ID, req); err != nil {
		writeHealthErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
