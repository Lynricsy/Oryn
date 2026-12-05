package coord

import (
	"strings"

	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M49 巡视建议的「开始」（internal/patrol 写主线收件，这里渲染与投递）。建议的 title / ask 只由代码模板拼出，不含外部
// 文本；首行以 "[Oryn " 开头，所以它是自动消息、不算主人原话（remember 的 ownerQuote、follow add --quote 都不认它）。

// suggestionHeader 是主人开始的建议投进主线时的首行开头，其后接建议标题（Web 的 parseOrynMessage 认它）。
const suggestionHeader = "[Oryn suggestion · started by owner]"

// inboxSuggestion 是主人开始的建议在 assistant_inbox 里的 kind。
const inboxSuggestion = patrol.InboxKind

// suggestionText 把一条 kind = suggestion 的收件拼成自动消息：首行 `[Oryn suggestion · started by owner] <标题>`，
// 其后是 ask 全文。
func suggestionText(r db.AssistantInbox) string {
	title := strings.Join(strings.Fields(r.SourceName), " ")
	return suggestionHeader + " " + title + "\n" + strings.TrimSpace(r.Body)
}

// WakeInbox 给一个 Bot 排一次主线收件投递（已排过则不重排）：别的服务直接写了收件之后调用（patrol.Config.Started）。
func (s *Service) WakeInbox(botID string) { s.armInbox(botID) }
