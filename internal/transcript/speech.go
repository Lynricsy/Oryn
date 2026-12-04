package transcript

import (
	"encoding/json"
	"strings"
)

// ToolTellOwner 是主线（M37）对主人说话的宿主工具名（coord 注册它；各读取方据此识别已发送的消息）。
const ToolTellOwner = "tell_owner"

// Speech 是主线（M37）「主人看得到什么」的口径：Since（主 Bot 的 speech_since）及之后的 assistant 消息里，只有
// tell_owner 调用的 text 与兜底消息锚点（Anchors，main_messages.anchor_entry_id）的正文发给了主人，其余是幕后草稿；
// 更早的条目与没有时间的条目按旧规则（正文即回复）。nil 表示不是主线，一律按正文。
type Speech struct {
	Since   int64
	Anchors map[string]bool
}

// After 报告条目是否按新规则判定（在 Since 及之后）。
func (sp *Speech) After(e Entry) bool {
	return sp != nil && e.TS != nil && *e.TS >= sp.Since
}

// Spoken 返回 assistant 消息 m（条目 e）里主人看得到的正文：按旧规则时即 m.Text；按新规则时是兜底锚点的正文，
// 或各次 tell_owner 的 text 以空行连接（草稿为空串）。
func (sp *Speech) Spoken(e Entry, m Message) string {
	if !sp.After(e) {
		return m.Text
	}
	if sp.Anchors[e.EntryID] {
		return m.Text
	}
	var parts []string
	for _, tc := range m.ToolCalls {
		if tc.Name != ToolTellOwner {
			continue
		}
		var a struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(tc.Args, &a) == nil && strings.TrimSpace(a.Text) != "" {
			parts = append(parts, a.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}
