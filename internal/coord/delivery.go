package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
)

// M55：投递关口。每条主线消息记下档位：主人没要求的（助手自行设定的盯守、自动挖掘或内部关联的研究发现、邮件日程检查、
// 对话跟进）算 proactive，推送受每 24 小时的配额约束；其余（回答主人、主人要求或批准的结果）算 agreed，永远立刻推送。
// 认不出来源的回合一律按 agreed（宁可多推，不压住约好的结果）。消息本身总会写进主线并标未读，关口只管推送。

const (
	classAgreed    = "agreed"
	classProactive = "proactive"
)

// 配额份额（main_messages.bucket）。
const (
	bucketNormal = "normal"
	bucketUrgent = "urgent"
)

// 没推送的原因（tell_owner 结果的 delivery.reason）。
const (
	pushFocused = "focused"
	pushQuota   = "quota"
)

// speechTrigger 是一条主线消息的触发来源（写进 tell_owner 的结果，界面据此显示来源）。
type speechTrigger struct {
	Kind       string   `json:"kind"` // owner / schedule / research / automation
	Name       string   `json:"name,omitempty"`
	ScheduleID string   `json:"scheduleId,omitempty"`
	RunIDs     []string `json:"runIds,omitempty"`
}

// classifySpeech 判定当前回合说的话算哪一档。认不出来源的一律 agreed（宁可多推，不压住约好的结果）。
func (s *Service) classifySpeech(ctx context.Context, c toolCtx) (string, *speechTrigger) {
	switch tag := c.TurnTag; {
	case strings.HasPrefix(tag, schedule.RunTagPrefix):
		row, err := s.st.Q.GetScheduleOfRun(ctx, tag)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("coord: 读取定时运行的归属失败", "run", tag, "err", err)
			}
			return classAgreed, nil
		}
		trig := &speechTrigger{Kind: "schedule", Name: row.Name, ScheduleID: row.ID}
		// 主人手动「立即运行」的那一次是主人要的，按约定
		if row.SelfInitiated == 1 && row.Trigger != string(apigen.ScheduleRunTriggerManual) {
			return classProactive, trig
		}
		return classAgreed, trig
	case strings.HasPrefix(tag, inboxTagPrefix):
		s.mu.Lock()
		defer s.mu.Unlock()
		bm := s.mainOfLocked(c.ThreadID)
		if bm == nil {
			return classAgreed, nil
		}
		p := bm.restrict.inflight[strings.TrimPrefix(tag, inboxTagPrefix)]
		if p == nil {
			return classAgreed, nil
		}
		trig := &speechTrigger{Kind: "automation", RunIDs: p.sources}
		if p.kind == "research" {
			trig.Kind = "research"
		}
		if p.proactive {
			return classProactive, trig
		}
		return classAgreed, trig
	case strings.HasPrefix(tag, proactiveTagPrefix):
		s.mu.Lock()
		defer s.mu.Unlock()
		trig := &speechTrigger{Kind: "research"}
		// 登记只在内存里：重启后续投的查不到是哪几次运行，但标签本身已经说明是主动投递
		if bm := s.mainOfLocked(c.ThreadID); bm != nil {
			if p := bm.proactive[strings.TrimPrefix(tag, proactiveTagPrefix)]; p != nil {
				trig.RunIDs = p.sources
			}
		}
		return classProactive, trig
	case c.OwnerTurn && tag == "":
		return classAgreed, &speechTrigger{Kind: "owner"}
	}
	return classAgreed, nil
}
