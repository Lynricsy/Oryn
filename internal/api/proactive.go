package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// GetProactiveSettings 对应 `GET assistant/proactive`：主动消息设置与过去 24 小时用量（M55）。
func (s *Server) GetProactiveSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.ProactiveSettings(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutProactiveSettings 对应 `PUT assistant/proactive`：主人的整体替换。
func (s *Server) PutProactiveSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var in apigen.ProactiveSettings
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := svc.PutProactiveSettings(r.Context(), in)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// PatchProactiveSettings 对应 `PATCH assistant/proactive`：主人只改出现的字段。
func (s *Server) PatchProactiveSettings(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	edit, ok := decodeSettingsPatch[apigen.ProactiveSettings](w, r)
	if !ok {
		return
	}
	out, err := svc.EditProactiveSettings(r.Context(), edit)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListProactivePrefsVersions 对应 `GET assistant/proactive/versions`：主动偏好被覆盖前的最近 10 版。
func (s *Server) ListProactivePrefsVersions(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	out, err := svc.ProactivePrefsVersions(r.Context())
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}
