package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// GetNotificationSummarySettings 对应 `GET settings/notification-summary`；尚未初始化所有者时为缺省值（关闭、8 秒、
// 不选模型、不指定思考档位）。
func (s *Server) GetNotificationSummarySettings(w http.ResponseWriter, r *http.Request) {
	row, err := s.Store.Q.GetOwnerNotificationSummary(r.Context())
	if errors.Is(err, sql.ErrNoRows) {
		row, err = db.GetOwnerNotificationSummaryRow{NotifySummaryTimeoutMs: 8000}, nil
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.NotificationSummarySettings{Enabled: row.NotifySummary == 1, TimeoutSeconds: int(row.NotifySummaryTimeoutMs / 1000),
		ThinkingLevel: row.NotifySummaryThinkingLevel}
	if row.NotifySummaryModel != nil {
		if p, id, ok := strings.Cut(*row.NotifySummaryModel, "/"); ok && p != "" && id != "" {
			out.Model = &apigen.ModelRef{Provider: p, ID: id}
		}
	}
	WriteJSON(w, http.StatusOK, out)
}

// PutNotificationSummarySettings 对应 `PUT settings/notification-summary`：整体替换；尚未初始化所有者 → 409。
// 通知服务在每条完成通知开始去抖时读取，不需要通知任何人。
func (s *Server) PutNotificationSummarySettings(w http.ResponseWriter, r *http.Request) {
	// enabled 与 timeoutSeconds 必填：解到指针，缺省或 null 回 400；model 与 thinkingLevel 省略 = 不设
	var req struct {
		Enabled        *bool            `json:"enabled"`
		TimeoutSeconds *int             `json:"timeoutSeconds"`
		Model          *apigen.ModelRef `json:"model"`
		ThinkingLevel  *string          `json:"thinkingLevel"`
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
	var model *string
	if m := req.Model; m != nil {
		if m.Provider == "" || m.ID == "" || strings.Contains(m.Provider, "/") {
			writeErr(w, r, errInvalid("model 须为非空的 provider 与 id（provider 不含 /）"))
			return
		}
		model = new(m.Provider + "/" + m.ID)
	}
	// 与研究员的 thinkingLevel 一样：空串 = 不设；选择器里的 auto 在直连调用里就是模型缺省，也存为不设。
	// persistent 是会话层的模式，直连调用没有对应 → 400
	var thinking *string
	if req.ThinkingLevel != nil {
		switch v := strings.TrimSpace(*req.ThinkingLevel); {
		case v == "" || v == "auto":
		case gate.ThinkingLevelSupported(v):
			thinking = &v
		default:
			writeErr(w, r, errInvalid("thinkingLevel 须为 off / minimal / low / medium / high / xhigh / max（或 auto、空 = 不设）"))
			return
		}
	}
	var on int64
	if *req.Enabled {
		on = 1
	}
	n, err := s.Store.Q.SetOwnerNotificationSummary(r.Context(), db.SetOwnerNotificationSummaryParams{
		NotifySummary: on, NotifySummaryTimeoutMs: int64(*req.TimeoutSeconds) * 1000,
		NotifySummaryModel: model, NotifySummaryThinkingLevel: thinking})
	if !savedOwner(w, r, n, err) {
		return
	}
	WriteJSON(w, http.StatusOK, apigen.NotificationSummarySettings{Enabled: *req.Enabled, TimeoutSeconds: *req.TimeoutSeconds,
		Model: req.Model, ThinkingLevel: thinking})
}
