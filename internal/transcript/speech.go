package transcript

// ToolTellOwner 是主线（M37）对主人说话的宿主工具名（coord 注册它；各读取方据此识别已发送的消息）。
const ToolTellOwner = "tell_owner"

// Speech 是主线（M37）「主人看得到什么」的口径：Since（主 Bot 的 speech_since）及之后的 assistant 消息里，只有已落库的
// 消息（main_messages）发给了主人——tell_owner 调用按调用 id 对上 Said，兜底消息按锚定的条目 id 对上 Anchors，正文
// 取落库的那份；被拒绝的 tell_owner（空、超长）与其余 assistant 正文是幕后草稿。更早的条目与没有时间的条目按旧规则
// （正文即回复）。nil 表示不是主线，一律按正文。
type Speech struct {
	Since int64
	// Said 是已落库的 tell_owner：工具调用 id → 正文。
	Said map[string]string
	// Anchors 是兜底送达的消息：承载它的 assistant 条目 id → 正文。
	Anchors map[string]string
}

// After 报告条目是否按新规则判定（在 Since 及之后）。
func (sp *Speech) After(e Entry) bool {
	return sp != nil && e.TS != nil && *e.TS >= sp.Since
}

// Spoken 返回 assistant 消息 m（条目 e）里主人看得到的正文：按旧规则时即 m.Text；按新规则时是兜底消息的正文，
// 或各次已落库的 tell_owner 正文以空行连接（草稿为空串）。
func (sp *Speech) Spoken(e Entry, m Message) string {
	if !sp.After(e) {
		return m.Text
	}
	if text, ok := sp.Anchors[e.EntryID]; ok {
		return text
	}
	var out string
	for _, tc := range m.ToolCalls {
		text, ok := sp.Said[tc.ID]
		if tc.Name != ToolTellOwner || !ok {
			continue
		}
		if out != "" {
			out += "\n\n"
		}
		out += text
	}
	return out
}
