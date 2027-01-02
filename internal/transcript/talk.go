package transcript

import (
	"bytes"
	"cmp"
	"encoding/json"
	"regexp"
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
	// EditCalls 是这条回复里改文件的工具调用（id → 参数里的路径，补丁形式的没有），成没成功要看它们的结果。
	EditCalls map[string]string
	// ResultOf 是工具结果（Role 为 toolResult）对应的调用；Applied 为真表示预览过的改写已经应用。
	ResultOf string
	Failed   bool
	Applied  bool
	details  json.RawMessage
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
			ToolCallID  string          `json:"toolCallId"`
			IsError     bool            `json:"isError"`
			Details     json.RawMessage `json:"details"`
		} `json:"message"`
	}
	if json.Unmarshal(e.Payload, &p) != nil || p.Message == nil {
		return t, false
	}
	m := p.Message
	if m.Role == "toolResult" {
		return Talk{
			Role: m.Role, ResultOf: m.ToolCallID, Failed: m.IsError,
			Applied: appliesPreview(m.Details, m.IsError), details: m.Details,
		}, true
	}
	if m.Role != "user" && m.Role != "assistant" {
		return t, false
	}
	content := blocks(m.Content)
	text := blockText(content)
	t = Talk{Role: m.Role, StopReason: m.StopReason, Chars: min(utf8.RuneCountInString(text), talkCharsMax)}
	if m.Role == "assistant" {
		for _, b := range content {
			if path, ok := editsFile(b); ok {
				if t.EditCalls == nil {
					t.EditCalls = map[string]string{}
				}
				t.EditCalls[b.ID] = path
			}
		}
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

// 注入块可能出现在自动消息的来源头之前，不能据此把自动消息认成主人发言。
var injectedBlocks = func() *regexp.Regexp {
	names := []string{"system-reminder", "system-notice", "system-interrupt", "advisory", "task-result", "skill", "system"}
	alts := make([]string, len(names))
	for i, n := range names {
		alts[i] = `<` + n + `(?:\s[^>]*)?>.*?</` + n + `\s*>`
	}
	return regexp.MustCompile(`(?s)` + strings.Join(alts, "|"))
}()

// WithoutInjections 去掉系统提醒、子任务结果和技能正文等注入块。
func WithoutInjections(text string) string {
	if !strings.Contains(text, "<") {
		return text
	}
	return injectedBlocks.ReplaceAllString(text, "")
}

// IsAutomatedPrompt 在还含注入块的消息或技能参数上识别自动来源。
func IsAutomatedPrompt(text string) bool {
	return IsAutomatedUserText(WithoutInjections(text))
}

// ContainsOwnerQuote 要求原话连续出现在非自动消息里，不跨注入块拼接。
func ContainsOwnerQuote(text, quote string) bool {
	if !strings.Contains(text, quote) || IsAutomatedPrompt(text) {
		return false
	}
	if !strings.Contains(text, "<") {
		return true
	}
	start := 0
	for _, span := range injectedBlocks.FindAllStringIndex(text, -1) {
		if strings.Contains(text[start:span[0]], quote) {
			return true
		}
		start = span[1]
	}
	return strings.Contains(text[start:], quote)
}

// 控制面生成消息和记忆核对共用完整头行；只凭标签会误删主人写的示例。
const (
	AttachmentBlockHead = "<oryn-attachments>\nThe user attached these files. They are stored outside the repository; " +
		"read them when relevant and do not copy them into the repository unless asked.\n"
	DraftEditsBlockHead = draftEditsHead + " The text below is the current version of each; build on it rather than on your original wording.\n"
)

// OwnerMessageText 只剪掉普通消息末尾由控制面追加的块。先去附件再去改稿；同名示例不跨闭标签匹配。
func OwnerMessageText(text string) string {
	text = cutGeneratedTail(text, AttachmentBlockHead, "</oryn-attachments>")
	return cutGeneratedTail(text, DraftEditsBlockHead, draftEditsClose)
}

func cutGeneratedTail(text, head, close string) string {
	body, ok := strings.CutSuffix(strings.TrimRight(text, " \t\r\n"), "\n"+close)
	if !ok {
		return text
	}
	// 改稿正文中的闭标签已经转义，开标签却可能原样出现。
	start := 0
	if i := strings.LastIndex(body, close); i >= 0 {
		start = i + len(close)
	}
	if start == 0 && strings.HasPrefix(body, head) {
		return ""
	}
	if i := strings.Index(body[start:], "\n\n"+head); i >= 0 {
		return text[:start+i]
	}
	return text
}

// withoutTails 去掉控制面追加在主人消息末尾、给 agent 读的附件块与改稿块。
func withoutTails(text string) string {
	if m := attachmentBlockRE.FindStringIndex(text); m != nil {
		text = text[:m[0]]
	}
	if m := draftEditsBlockRE.FindStringIndex(text); m != nil {
		text = text[:m[0]]
	}
	return text
}

// ownerQuestion 去掉给 agent 读的附件块、改稿块、回执外壳与包成块的粘贴，剩下主人写的话。
func ownerQuestion(text string) string {
	text = withoutTails(text)
	if m := viewReceiptRE.FindStringSubmatch(text); m != nil {
		text = viewAnswerJSON.ReplaceAllString(m[1], "")
	}
	return strings.TrimSpace(attRE.ReplaceAllString(text, " "))
}

// editsFile 报告这个块是不是改文件的工具调用，连同参数里的路径；write 也用来写 `agent://` 这类地址，那不算。ast_edit 只出预览，
// 应用时另有结果（appliesPreview）。
func editsFile(b block) (path string, ok bool) {
	if b.Type != "toolCall" || b.Name != "edit" && b.Name != "write" {
		return "", false
	}
	var a struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(b.Arguments, &a) != nil || a.Path == "" || strings.Contains(a.Path, "://") {
		return "", b.Name == "edit"
	}
	return a.Path, true
}

// filled 只记一个字符串字段是不是非空：diff 可能很大，不为此拷一份。
type filled bool

func (f *filled) UnmarshalJSON(b []byte) error {
	*f = len(b) > 2 && b[0] == '"'
	return nil
}

// LandedFiles 取改文件的结果里写明已经落地的文件（移动算目标），口径同 web/src/tool-render/tools/edit.tsx 的 `editOutcome`
// 与 `landed`；有的操作被拒、整体算失败时，落地的仍在内。要把整份改动读一遍，只对改文件的调用用。
func (t Talk) LandedFiles() []string {
	details, failed := t.details, t.Failed
	type outcome struct {
		Path    string `json:"path"`
		Move    string `json:"move"`
		Op      string `json:"op"`
		Diff    filled `json:"diff"`
		IsError bool   `json:"isError"`
	}
	var d struct {
		outcome
		ResolvedPath   string    `json:"resolvedPath"`
		Rejected       string    `json:"rejected"`
		PerFileResults []outcome `json:"perFileResults"`
	}
	if len(details) == 0 || json.Unmarshal(details, &d) != nil {
		return nil
	}
	if d.ResolvedPath != "" && !failed {
		return []string{d.ResolvedPath}
	}
	all := d.PerFileResults
	if len(all) == 0 && (!failed || d.Rejected != "") {
		d.IsError = false
		all = []outcome{d.outcome}
	}
	var files []string
	for _, f := range all {
		path := cmp.Or(f.Move, f.Path)
		landed := bool(f.Diff) || f.Move != "" || f.Op == "create" || f.Op == "delete"
		if path != "" && landed && !f.IsError && !strings.Contains(path, "://") {
			files = append(files, path)
		}
	}
	return files
}

// appliesPreview 报告这个结果是不是把 ast_edit 的预览写进了文件；经 `write xd://resolve` 调用时包在 xdev 里，经 bash 工具命令
// 调用时在 toolCommands 里（脚本里的命令各看自己的退出码，与脚本整体成败无关）。
func appliesPreview(details json.RawMessage, failed bool) bool {
	// 工具结果可能很大，绝大多数和它无关：先找名字，找到再解析
	if !bytes.Contains(details, []byte(`"ast_edit"`)) {
		return false
	}
	type outcome struct {
		Action string `json:"action"`
		Source string `json:"sourceToolName"`
	}
	var d struct {
		outcome
		Xdev struct {
			Inner outcome `json:"inner"`
		} `json:"xdev"`
		ToolCommands []struct {
			Tool     string `json:"tool"`
			ExitCode int    `json:"exitCode"`
			// 别的工具的 details 形状各异，只解析 resolve 的
			Inner json.RawMessage `json:"inner"`
		} `json:"toolCommands"`
	}
	if json.Unmarshal(details, &d) != nil {
		return false
	}
	applied := outcome{Action: "apply", Source: "ast_edit"}
	if !failed && (d.outcome == applied || d.Xdev.Inner == applied) {
		return true
	}
	for _, c := range d.ToolCommands {
		var o outcome
		if c.Tool == "resolve" && c.ExitCode == 0 && json.Unmarshal(c.Inner, &o) == nil && o == applied {
			return true
		}
	}
	return false
}
