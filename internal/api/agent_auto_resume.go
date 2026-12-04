package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// GetAgentAutoResumeSettings 对应 `GET settings/agent-auto-resume`（issue #9）；尚未初始化所有者时为缺省值（开启）。
func (s *Server) GetAgentAutoResumeSettings(w http.ResponseWriter, r *http.Request) {
	v, err := s.Store.Q.GetOwnerAgentAutoResume(r.Context())
	if errors.Is(err, sql.ErrNoRows) {
		v, err = 1, nil
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AgentAutoResumeSettings{Enabled: v == 1})
}

// PutAgentAutoResumeSettings 对应 `PUT settings/agent-auto-resume`：整体替换；尚未初始化所有者 → 409。
// Core 在下一次崩溃时读取，不需要通知任何人。
func (s *Server) PutAgentAutoResumeSettings(w http.ResponseWriter, r *http.Request) {
	// enabled 必填：解到指针，缺省或 null 回 400，而不是静默当成关闭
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
	var v int64
	if *req.Enabled {
		v = 1
	}
	n, err := s.Store.Q.SetOwnerAgentAutoResume(r.Context(), v)
	if !savedOwner(w, r, n, err) {
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AgentAutoResumeSettings{Enabled: *req.Enabled})
}

// projectAutoResumePatch 解析 ProjectPatch.agentAutoResume 的原始 JSON：set = 给出了该字段；
// 值为 nil 表示 null（改回继承全局）。
func projectAutoResumePatch(raw json.RawMessage) (v *bool, set bool, err error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, nil
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return nil, false, errInvalid("agentAutoResume 须为布尔值或 null")
	}
	return &b, true, nil
}
