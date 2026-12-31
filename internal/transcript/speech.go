package transcript

// ToolTellOwner 是主线（M41）对主人说话的宿主工具名（coord 注册它；各读取方据此识别已发送的消息）。
const ToolTellOwner = "tell_owner"

// 视图工具名（M33）与健康卡片（M57）：主线上的视图与卡片自己就是一次投递（落 main_messages，正文为标题）。
const (
	ToolRenderUI   = "render_ui"
	ToolRenderHTML = "render_html"
	ToolHealthCard = "health_card"
)

// 制作角色的两张卡片：开工、改一处。
const (
	ToolMakeCharacter   = "make_character"
	ToolChangeCharacter = "change_character"
)

// IsViewTool 报告 name 是否为视图工具（含健康卡片与制作角色的卡片）。
func IsViewTool(name string) bool {
	switch name {
	case ToolRenderUI, ToolRenderHTML, ToolHealthCard, ToolMakeCharacter, ToolChangeCharacter:
		return true
	}
	return false
}

// IsSpeechTool 报告 name 的调用在主线上是否是一次对主人的投递（tell_owner 或视图）。
func IsSpeechTool(name string) bool { return name == ToolTellOwner || IsViewTool(name) }

// Speech 是主线（M41）「主人看得到什么」的口径：Since（主 Bot 的 speech_since）及之后的 assistant 消息里，只有已落库的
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
// 或各次已落库的投递正文以空行连接（视图写成 "[view] <标题>"；草稿为空串）。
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
		if !IsSpeechTool(tc.Name) || !ok {
			continue
		}
		if IsViewTool(tc.Name) {
			text = "[view] " + text
		}
		if out != "" {
			out += "\n\n"
		}
		out += text
	}
	return out
}
