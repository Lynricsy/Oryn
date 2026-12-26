package transcript

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Talk 是对话目录需要的一条 user / assistant 消息。
type Talk struct {
	Role       string
	StopReason string
	// Owner 为真表示主人自己说的（口径同 web/src/lib/oryn-message.ts 的 parseAutoMessage）；Question 是他写的正文。
	Owner    bool
	Question string
	// Chars 是正文字数，过程与工具调用不算；一条最多算 talkCharsMax。
	Chars int
	// Edited 为真表示这条回复调用了改文件的工具。
	Edited bool
}

// talkCharsMax 与 web/src/components/transcript/turn-rail.ts 的 TEXT_CAP 一致。
const talkCharsMax = 6000

// noticePrefix 是环境通知（资源紧张、桌面交接、换配置结果等）的开头，见 web/src/lib/oryn-message.ts 的 NOTICES。
const noticePrefix = "[Oryn] "

var (
	// attRE 匹配包成块的粘贴，viewReceiptRE 匹配视图作答的回执（同 web/src/lib/user-tokens.ts、web/src/lib/view/answer.ts）。
	attRE           = regexp.MustCompile(`<ATT id="[1-9]\d*">\n[\s\S]*?\n</ATT>`)
	viewReceiptRE   = regexp.MustCompile(`^<oryn-view-answer [^>\n]*>\n([\s\S]*)\n</oryn-view-answer>\s*$`)
	viewAnswerJSON  = regexp.MustCompile("\n*```json\n[^\n]*\n```\\s*$")
	ownerSuggestion = regexp.MustCompile(`^\[Oryn suggestion · started by owner\](?: ([^\n]*))?(?:\n|$)`)
)

// TalkOf 解析一条消息条目；不是 user / assistant 消息时 ok 为假。
func TalkOf(e Entry) (t Talk, ok bool) {
	var p struct {
		Message *struct {
			Role        string          `json:"role"`
			Content     json.RawMessage `json:"content"`
			StopReason  string          `json:"stopReason"`
			Synthetic   bool            `json:"synthetic"`
			Attribution string          `json:"attribution"`
			ParentIrc   json.RawMessage `json:"parentIrc"`
		} `json:"message"`
	}
	if json.Unmarshal(e.Payload, &p) != nil || p.Message == nil {
		return t, false
	}
	m := p.Message
	if m.Role != "user" && m.Role != "assistant" {
		return t, false
	}
	content := blocks(m.Content)
	text := blockText(content)
	t = Talk{Role: m.Role, StopReason: m.StopReason, Chars: min(utf8.RuneCountInString(text), talkCharsMax)}
	if m.Role == "assistant" {
		t.Edited = slices.ContainsFunc(content, editsFile)
	}
	if m.Role != "user" || m.Synthetic || m.Attribution == "agent" || len(m.ParentIrc) > 0 && m.ParentIrc[0] == '{' {
		return t, true
	}
	if s := ownerSuggestion.FindStringSubmatchIndex(text); s != nil {
		body := strings.TrimSpace(text[s[1]:])
		if body == "" && s[2] >= 0 {
			body = text[s[2]:s[3]]
		}
		text = body
	} else if head := strings.TrimSpace(text); strings.HasPrefix(head, automatedPrefix) || strings.HasPrefix(head, noticePrefix) {
		// 宁可多认：主人自己以 `[Oryn` 开头打的字只是不进目录，自动消息的正文却不能漏进来
		return t, true
	}
	t.Owner, t.Question = true, ownerQuestion(text)
	return t, true
}

// ownerQuestion 去掉给 agent 读的附件块、改稿块、回执外壳与包成块的粘贴，剩下主人写的话。
func ownerQuestion(text string) string {
	if m := attachmentBlockRE.FindStringIndex(text); m != nil {
		text = text[:m[0]]
	}
	if m := draftEditsBlockRE.FindStringIndex(text); m != nil {
		text = text[:m[0]]
	}
	if m := viewReceiptRE.FindStringSubmatch(text); m != nil {
		text = viewAnswerJSON.ReplaceAllString(m[1], "")
	}
	return strings.TrimSpace(attRE.ReplaceAllString(text, " "))
}

// editsFile 报告这个块是不是改文件的工具调用；write 也用来写 `agent://` 这类地址，那不算。
func editsFile(b block) bool {
	if b.Type != "toolCall" {
		return false
	}
	switch b.Name {
	case "edit", "ast_edit":
		return true
	case "write":
		var a struct {
			Path string `json:"path"`
		}
		return json.Unmarshal(b.Arguments, &a) == nil && a.Path != "" && !strings.Contains(a.Path, "://")
	}
	return false
}
