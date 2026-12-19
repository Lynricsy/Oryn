// Package proactive 是主动投递关口的共用常量与设置读取（M55）。coord 与 research 都要读，research 不能引用 coord，故独立成包。
package proactive

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// PrefsMax 是主动偏好文字的上限（按 Unicode 字符计）。
	PrefsMax = 1500
	// DefaultNormalDaily 等是没有设置行时的缺省上限。
	DefaultNormalDaily   = 4
	DefaultUrgentDaily   = 3
	DefaultFollowupDaily = 1
	// MaxDaily 是普通、紧急推送上限的最大值；MaxFollowupDaily 是对话跟进上限的最大值。
	MaxDaily         = 50
	MaxFollowupDaily = 10
	// Window 是配额的滚动窗口。
	Window = 24 * time.Hour
)

// Load 读主动设置；还没有行时返回缺省值。
func Load(ctx context.Context, q *db.Queries) (db.ProactiveSetting, error) {
	row, err := q.GetProactiveSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return db.ProactiveSetting{ID: 1, NormalDaily: DefaultNormalDaily, UrgentDaily: DefaultUrgentDaily, FollowupDaily: DefaultFollowupDaily}, nil
	}
	return row, err
}
