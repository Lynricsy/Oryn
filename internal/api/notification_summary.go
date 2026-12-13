package api

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// GetNotificationSummarySettings 对应 `GET settings/notification-summary`；尚未初始化所有者时为缺省值（关闭、8 秒）。
func (s *Server) GetNotificationSummarySettings(w http.ResponseWriter, r *http.Request) {
	row, err := s.Store.Q.GetOwnerNotificationSummary(r.Context())
	if errors.Is(err, sql.ErrNoRows) {
		row, err = db.GetOwnerNotificationSummaryRow{NotifySummaryTimeoutMs: 8000}, nil
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.NotificationSummarySettings{Enabled: row.NotifySummary == 1, TimeoutSeconds: int(row.NotifySummaryTimeoutMs / 1000)})
}

// PutNotificationSummarySettings 对应 `PUT settings/notification-summary`：整体替换；尚未初始化所有者 → 409。
// 通知服务在每条完成通知开始去抖时读取，不需要通知任何人。
func (s *Server) PutNotificationSummarySettings(w http.ResponseWriter, r *http.Request) {
	// 两个字段都必填：解到指针，缺省或 null 回 400
	var req struct {
		Enabled        *bool `json:"enabled"`
		TimeoutSeconds *int  `json:"timeoutSeconds"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeErr(w, r, errInvalid("enabled 须为布尔值"))
		return
	}
	if req.TimeoutSeconds == nil || *req.TimeoutSeconds < 1 || *req.TimeoutSeconds > 60 {
		writeErr(w, r, errInvalid("timeoutSeconds 须为 1–60 的整数"))
		return
	}
	var on int64
	if *req.Enabled {
		on = 1
	}
	n, err := s.Store.Q.SetOwnerNotificationSummary(r.Context(), db.SetOwnerNotificationSummaryParams{
		NotifySummary: on, NotifySummaryTimeoutMs: int64(*req.TimeoutSeconds) * 1000})
	if !savedOwner(w, r, n, err) {
		return
	}
	WriteJSON(w, http.StatusOK, apigen.NotificationSummarySettings{Enabled: *req.Enabled, TimeoutSeconds: *req.TimeoutSeconds})
}
