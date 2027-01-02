// Package transcript 是线程转录的纯函数：活动分支、消息文本、公开视图与 Markdown 导出。
// CLI（show / attach）、公开分享与通知共用；不依赖其它内部包。
//
// 语义与 web/src/state/transcript.ts 一致：只有主会话文件（不含 "/"）参与活动分支，子 agent 转录不含在内；
// 公开视图对隐藏类型的条目「保留链、清空内容」，因为活动分支沿 parentId 回溯，丢掉条目会让链断开。
package transcript

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// Entry 是一条已复制入库的会话 JSONL 行（字段与 threads.Entry / apigen.Entry 同形）。
type Entry struct {
	Seq      int64           `json:"seq"`
	File     string          `json:"file"`
	EntryID  string          `json:"entryId"`
	ParentID *string         `json:"parentId,omitempty"`
	Type     string          `json:"type"`
	TS       *int64          `json:"ts,omitempty"`
	Payload  json.RawMessage `json:"payload"`
}

// IsMainFile 报告 file 是否是主会话文件：不含 "/" 且以 .jsonl 结尾（子 agent 转录在产物子目录里）。
func IsMainFile(file string) bool {
	return !strings.Contains(file, "/") && strings.HasSuffix(file, ".jsonl")
}

// isSynthetic 报告条目 id 是否是入库时合成的（标题槽 `__title__`、会话头 `__session__`）。
func isSynthetic(id string) bool { return strings.HasPrefix(id, "__") }

// ActiveBranch 返回活动分支上的主会话条目：主会话文件按首次出现的 seq 拼接；
// 含 leaf 的文件从 leaf 沿 parentId 回溯，其余文件从其最后一条（按输入顺序）回溯。最后一条带 `activeLeafId`
// （写在活动分支之外的条目，如迟到的 model_usage）时改从它指向的条目回溯，指向 null 或本文件里没有的条目时该文件不贡献条目
// （与 web/src/state/transcript.ts 的 branchPath 一致；只看得到 Payload 时生效，只取链路的调用方用 store.MainBranchLinks）。
// leaf 为 nil 表示叶子未知（各文件都从最后一条回溯）；指向 "" 表示明确的空分支（回退到了会话的第一条消息之前）：
// 当前会话文件（最晚开始的主会话文件）不贡献条目，更早的文件照常。
// 合成 id 的条目与子 agent 文件不在结果里；遇到环或断链即停止回溯。
// 只用到 Seq / File / EntryID / ParentID 与各文件最后一条的 Payload（其余 Payload 可为空），输入应按 seq 升序。
func ActiveBranch(entries []Entry, leaf *string) []Entry {
	path := branchPath(entries, leaf, nil)
	if len(path) == 0 {
		return nil
	}
	out := make([]Entry, len(path))
	for i, e := range path {
		out[i] = *e
	}
	return out
}

// BranchSeqs 只取活动分支上的序号。keep 只影响输出，不剪断中间的消息或改变文件和叶子的选择。
func BranchSeqs(entries []Entry, leaf *string, keep func(*Entry) bool) []int64 {
	path := branchPath(entries, leaf, keep)
	seqs := make([]int64, len(path))
	for i, e := range path {
		seqs[i] = e.Seq
	}
	return seqs
}

func branchPath(entries []Entry, leaf *string, keep func(*Entry) bool) []*Entry {
	type fileEntries struct {
		byID map[string]*Entry
		last *Entry
	}
	files := make(map[string]*fileEntries)
	var ordered []*fileEntries
	for i := range entries {
		e := &entries[i]
		if !IsMainFile(e.File) || isSynthetic(e.EntryID) {
			continue
		}
		f := files[e.File]
		if f == nil {
			f = &fileEntries{byID: make(map[string]*Entry)}
			files[e.File] = f
			ordered = append(ordered, f)
		}
		f.byID[e.EntryID] = e
		f.last = e
	}
	var out []*Entry
	for i, f := range ordered {
		if leaf != nil && *leaf == "" && i == len(ordered)-1 {
			break
		}
		start := f.last.EntryID
		if leaf != nil && f.byID[*leaf] != nil {
			start = *leaf
		} else if to, off := offBranchLeaf(f.last.Payload); off {
			start = to
		}
		// 每个文件只回溯一次。取走节点兼作环检测，不再复制整条链、另建 visited 表。
		begin := len(out)
		for id := start; id != ""; {
			e := f.byID[id]
			if e == nil {
				break
			}
			delete(f.byID, id)
			if keep == nil || keep(e) {
				out = append(out, e)
			}
			if e.ParentID == nil {
				break
			}
			id = *e.ParentID
		}
		slices.Reverse(out[begin:])
	}
	return out
}

// offBranchLeaf 读条目的 `activeLeafId`：off 表示字段存在（条目不在活动分支上），to 是它指向的条目（null 或非字符串为 ""）。
func offBranchLeaf(payload json.RawMessage) (to string, off bool) {
	if len(payload) == 0 {
		return "", false
	}
	var h struct {
		ActiveLeafID json.RawMessage `json:"activeLeafId"`
	}
	if json.Unmarshal(payload, &h) != nil || len(h.ActiveLeafID) == 0 {
		return "", false
	}
	_ = json.Unmarshal(h.ActiveLeafID, &to)
	return to, true
}

// ToolCall 是 assistant 消息里的一次工具调用。
type ToolCall struct {
	ID, Name string
	Args     json.RawMessage
}

// Message 是 message 条目里 omp 消息的文本化视图。
type Message struct {
	Role       string // user | assistant | toolResult | custom | hookMessage | bashExecution …
	ToolName   string // toolResult
	ToolCallID string // toolResult
	Text       string // text 块按出现顺序以 "\n" 连接（content 为字符串时即该串）
	Thinking   string // thinking 块按出现顺序以 "\n" 连接
	ToolCalls  []ToolCall
	Images     int
	IsError    bool
	// Steering 为真表示这条 user 消息是插话，Synthetic 是 omp 自己注入的：执行时有回合在跑就并进去，不另开回合。
	Steering, Synthetic bool
	// StopReason 是 assistant 消息停下的原因（见 IsAnswer）；旧格式没有。
	StopReason string
}

// rawMessage 是 payload.message 中本包关心的字段。
type rawMessage struct {
	Role       string          `json:"role"`
	ToolName   string          `json:"toolName"`
	ToolCallID string          `json:"toolCallId"`
	Content    json.RawMessage `json:"content"`
	Files      []fileMention   `json:"files"`
	IsError    bool            `json:"isError"`
	Display    *bool           `json:"display"`
	Steering   bool            `json:"steering"`
	Synthetic  bool            `json:"synthetic"`
	StopReason string          `json:"stopReason"`
}

// fileMention 只辨认 @文件 的类型，不读文件正文、路径或媒体数据。
type fileMention struct {
	Audio *struct{} `json:"audio"`
	Video *struct{} `json:"video"`
	Image *struct{} `json:"image"`
}

func (f fileMention) kind() string {
	switch {
	case f.Video != nil: // 视频还可能带一张预览图，只算一次
		return "video"
	case f.Audio != nil:
		return "audio"
	case f.Image != nil:
		return "image"
	default:
		return "file"
	}
}

func (r rawMessage) mentionText(open, close string) string {
	var b strings.Builder
	for i, f := range r.Files {
		if i != 0 {
			b.WriteByte('\n')
		}
		b.WriteString(open)
		b.WriteString(f.kind())
		b.WriteString(close)
	}
	return b.String()
}

// block 是消息 content 数组的一个元素。
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"thinkingSignature"`
	Narration bool            `json:"narration"`
	Titles    bool            `json:"titles"`
	Progress  bool            `json:"progressUpdate"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// parseRaw 解出 message 条目的 payload.message；非 message 条目或无 message 对象时返回 false。
func parseRaw(e Entry) (rawMessage, bool) {
	if e.Type != "message" {
		return rawMessage{}, false
	}
	var p struct {
		Message *rawMessage `json:"message"`
	}
	if json.Unmarshal(e.Payload, &p) != nil || p.Message == nil {
		return rawMessage{}, false
	}
	return *p.Message, true
}

// blocks 把 content 规整为块序列：字符串 content 视为一个 text 块。
func blocks(content json.RawMessage) []block {
	var s string
	if json.Unmarshal(content, &s) == nil {
		if s == "" {
			return nil
		}
		return []block{{Type: "text", Text: s}}
	}
	var bs []block
	_ = json.Unmarshal(content, &bs)
	return bs
}

// ParseMessage 解出 message 条目里的消息；非 message 条目（或 payload 已被清空）返回 false。
func ParseMessage(e Entry) (Message, bool) {
	r, ok := parseRaw(e)
	if !ok {
		return Message{}, false
	}
	m := Message{Role: r.Role, ToolName: r.ToolName, ToolCallID: r.ToolCallID, IsError: r.IsError, Steering: r.Steering, Synthetic: r.Synthetic, StopReason: r.StopReason}
	var text, thinking []string
	for _, b := range blocks(r.Content) {
		switch b.Type {
		case "text":
			text = append(text, b.Text)
		case "thinking":
			thinking = append(thinking, b.Thinking)
		case "toolCall":
			m.ToolCalls = append(m.ToolCalls, ToolCall{ID: b.ID, Name: b.Name, Args: b.Arguments})
		case "image":
			m.Images++
		}
	}
	m.Text = strings.Join(text, "\n")
	m.Thinking = strings.Join(thinking, "\n")
	return m, true
}

// ToolCallArgs 在 assistant 消息条目里找 id 为 callID、工具名为 name 的调用，返回它的参数（转录里的原始 JSON，
// 即模型的原始输出）；不是 assistant 消息或没有这次调用时 ok 为假。
func ToolCallArgs(e Entry, callID, name string) (json.RawMessage, bool) {
	r, ok := parseRaw(e)
	if !ok || r.Role != "assistant" {
		return nil, false
	}
	for _, b := range blocks(r.Content) {
		if b.Type == "toolCall" && b.ID == callID && b.Name == name {
			return b.Arguments, true
		}
	}
	return nil, false
}

// automatedPrefix 是控制面代发的 user 消息的头行前缀（线程回报、定时运行、GitHub 事件等，
// 见 coord/reports.go、schedule/loop.go、github/message.go）。
const automatedPrefix = "[Oryn "

// IsAutomatedUserText 报告一条 user 消息的正文是否是控制面代发的自动消息：去掉开头空白后以 `[Oryn ` 开头。
// 这是全仓库判定「不是主人亲手输入」的唯一口径；新增代发消息时头行必须沿用该前缀。
func IsAutomatedUserText(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), automatedPrefix)
}

// LineText 返回消息条目的角色与单段文本（`oryn thread show --entries` 的输出）：
// text 块原样、toolCall 写成 `<tool 名 参数>`、媒体和文件只写类型（如 `<image>`），按 "\n" 连接；
// toolResult 的角色带工具名（`toolResult:bash`）。非消息条目返回空角色。
func LineText(e Entry) (role, text string) {
	r, ok := parseRaw(e)
	if !ok {
		return "", ""
	}
	var s string
	if r.Role == "fileMention" {
		text = r.mentionText("<", ">")
	} else if json.Unmarshal(r.Content, &s) == nil {
		text = s
	} else {
		var bs []block
		_ = json.Unmarshal(r.Content, &bs)
		var parts []string
		for _, b := range bs {
			switch b.Type {
			case "text":
				parts = append(parts, b.Text)
			case "toolCall":
				parts = append(parts, "<tool "+b.Name+" "+string(b.Arguments)+">")
			case "image", "audio", "video", "file":
				parts = append(parts, "<"+b.Type+">")
			}
		}
		text = strings.Join(parts, "\n")
	}
	role = r.Role
	if role == "toolResult" && r.ToolName != "" {
		role += ":" + r.ToolName
	}
	return role, text
}

// publicTypes 是公开视图保留内容的条目类型（站内渲染的类型：消息、压缩、分支摘要、自定义消息与元信息行）。
var publicTypes = map[string]bool{
	"message":               true,
	"compaction":            true,
	"branch_summary":        true,
	"custom_message":        true,
	"model_change":          true,
	"thinking_level_change": true,
	"mode_change":           true,
	"ttsr_injection":        true,
	"title_change":          true,
}

// Public 返回条目的公开视图。子 agent 文件 → ok=false（不公开）。
// 类型不在白名单、`role ∈ {custom, hookMessage}` 且 `display:false` 的消息、`display:false` 的 custom_message
// → Payload 换成 `{"type":"<type>"}`（保留链、清空内容）；用户消息末尾的写作块改稿块缩成只含 kind / title 的空壳
// （见 redactDraftEdits）；agent 崩溃提示去掉 stderr（见 redactCrashNotice），协调者中止的记录去掉 Space 名与原因
// （见 redactStopNotice）；其余原样返回。
func Public(e Entry) (Entry, bool) {
	if !IsMainFile(e.File) {
		return Entry{}, false
	}
	if !publicTypes[e.Type] || hiddenByDisplay(e) {
		b, _ := json.Marshal(struct {
			Type string `json:"type"`
		}{e.Type})
		e.Payload = b
		return e, true
	}
	switch e.Type {
	case "message":
		e.Payload, _ = redactDraftEdits(e.Payload)
		e.Payload = WithoutSpotlight(e.Payload)
	case "custom_message":
		e.Payload = redactStopNotice(redactCrashNotice(e.Payload))
	}
	return e, true
}

// ProjectRulesCustomType 是随消息送进对话的项目规矩（orbdrt/assets/oryn-orb.ts 的 RULES_TYPE）。恒为 `display:false`，
// 公开页由 Public 清空。
const ProjectRulesCustomType = "oryn-rules"

// WithoutProjectRules 把规矩条目清成只剩类型的空壳（保留链）：主人导出的对话会拿给别人看，里面不能有他定的规矩。
func WithoutProjectRules(e Entry) Entry {
	if e.Type != "custom_message" {
		return e
	}
	var p struct {
		CustomType string `json:"customType"`
	}
	if json.Unmarshal(e.Payload, &p) == nil && p.CustomType == ProjectRulesCustomType {
		e.Payload = json.RawMessage(`{"type":"custom_message"}`)
	}
	return e
}

// AgentCrashCustomType 是 orbd 在回合中途崩溃后写进会话的提示（orbdrt/crashmark.go 的 crashCustomType）。
const AgentCrashCustomType = "oryn-agent-crash"

// redactCrashNotice 把 agent 崩溃提示换成公开形态：stderr 可能带路径、环境变量甚至凭据，只在私有视图里出现。
// content 换成只含退出码的固定文案，details 只留 exitCode 与 interruptedTools；其余字段（链、时间戳、display）原样保留。
// 不是崩溃提示或载荷解析失败时原样返回。
func redactCrashNotice(payload json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(payload, &m) != nil {
		return payload
	}
	var ct string
	if json.Unmarshal(m["customType"], &ct) != nil || ct != AgentCrashCustomType {
		return payload
	}
	var d struct {
		ExitCode         *int            `json:"exitCode,omitempty"`
		InterruptedTools json.RawMessage `json:"interruptedTools,omitempty"`
	}
	_ = json.Unmarshal(m["details"], &d)
	text := "[Oryn] The agent process exited unexpectedly in the middle of a turn, so the turn was interrupted."
	if d.ExitCode != nil {
		text = fmt.Sprintf("[Oryn] The agent process exited unexpectedly (exit code %d) in the middle of a turn, so the turn was interrupted.", *d.ExitCode)
	}
	m["content"], _ = json.Marshal(text)
	m["details"], _ = json.Marshal(d)
	out, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage(`{"type":"custom_message"}`)
	}
	return out
}

// StopNoticeCustomType 是 Space 协调者中止回合时写进会话的记录（orbdrt/assets/oryn-orb.ts 的 STOP_NOTICE_TYPE）。
const StopNoticeCustomType = "oryn-coordinator-stop"

// redactStopNotice 把协调者中止的记录换成公开形态：不带 Space 名与原因。不是这种记录或解析失败时原样返回。
func redactStopNotice(payload json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(payload, &m) != nil {
		return payload
	}
	var ct string
	if json.Unmarshal(m["customType"], &ct) != nil || ct != StopNoticeCustomType {
		return payload
	}
	m["content"] = json.RawMessage(`"[Oryn] A Space coordinator stopped this turn."`)
	delete(m, "details")
	out, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage(`{"type":"custom_message"}`)
	}
	return out
}

// PublicLiveMessage 返回实时帧里一条消息对象的公开形态（与已入库条目同一条 Public 规则）：
// `display:false` 的注入消息与非对象 → ok=false（不发）；用户消息的改稿块缩成空壳；协调者中止的记录去掉 Space 名与原因；其余原样返回。
func PublicLiveMessage(msg json.RawMessage) (_ json.RawMessage, ok bool) {
	msg = bytes.TrimSpace(msg)
	if len(msg) == 0 || msg[0] != '{' {
		return nil, false
	}
	msg = redactStopNotice(msg)
	payload := make([]byte, 0, len(msg)+12)
	payload = append(payload, `{"message":`...)
	payload = append(payload, msg...)
	payload = append(payload, '}')
	e := Entry{File: "live.jsonl", Type: "message", Payload: payload}
	if hiddenByDisplay(e) {
		return nil, false
	}
	red, changed := redactDraftEdits(payload)
	if !changed {
		return WithoutSpotlight(msg), true
	}
	var p struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(red, &p) != nil || len(p.Message) == 0 {
		return nil, false
	}
	return WithoutSpotlight(p.Message), true
}

// hiddenByDisplay 报告条目是否是 `display:false` 的注入消息。
func hiddenByDisplay(e Entry) bool {
	switch e.Type {
	case "message":
		r, ok := parseRaw(e)
		return ok && (r.Role == "custom" || r.Role == "hookMessage") && r.Display != nil && !*r.Display
	case "custom_message":
		var p struct {
			Display *bool `json:"display"`
		}
		return json.Unmarshal(e.Payload, &p) == nil && p.Display != nil && !*p.Display
	}
	return false
}

// Snippet 把 Markdown 文本压成一行摘要：去掉反引号围栏行与行首的 `#` / `>` / `-` / `*` / `+` 标记，链接与图片降级成
// 文字（plainLinks；围栏代码块里不动），空白折叠为单个空格；超过 maxRunes 个字符时截断并以 "…" 结尾（结果至多 maxRunes 个字符）。
func Snippet(text string, maxRunes int) string {
	var parts []string
	fence := false
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fence = !fence
			continue
		}
		l = stripMarkers(l)
		if !fence {
			l = plainLinks(l)
		}
		if l != "" {
			parts = append(parts, l)
		}
	}
	s := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)[:maxRunes-1]
	return strings.TrimRight(string(r), " ") + "…"
}

// stripMarkers 去掉行首的引用 `>`、标题 `# `、列表 `- ` / `* ` / `+ ` 标记（可叠加，如 `> - item`）。
func stripMarkers(l string) string {
	for {
		l = strings.TrimLeft(l, " \t")
		switch {
		case strings.HasPrefix(l, ">"):
			l = l[1:]
		case strings.HasPrefix(l, "#"):
			t := strings.TrimLeft(l, "#")
			if t == "" {
				return ""
			}
			if t[0] != ' ' && t[0] != '\t' {
				return l
			}
			l = t
		case len(l) >= 2 && (l[0] == '-' || l[0] == '*' || l[0] == '+') && (l[1] == ' ' || l[1] == '\t'):
			l = l[2:]
		default:
			return l
		}
	}
}

// plainLinks 把一行里的 Markdown 链接降级成读得懂的文字（M51 契约 5）：`![说明](目标)` → 说明，没有说明时取目标的文件名；
// `[文字](目标)` → 文字；`<oryn://k/id>` → `k/id`。行内代码（反引号对）原样保留、里面不处理；`$$IMG1$$` 等令牌与
// 其它 autolink 不变。不成对的 `[`、`]`、`(` 原样保留。反斜杠转义的字符原样复制（不当作语法）。
func plainLinks(l string) string {
	if !strings.ContainsAny(l, "[<") {
		return l
	}
	var b strings.Builder
	for i := 0; i < len(l); {
		switch c := l[i]; {
		case c == '\\' && i+1 < len(l):
			b.WriteString(l[i : i+2])
			i += 2
		case c == '`':
			n := len(l[i:]) - len(strings.TrimLeft(l[i:], "`"))
			end := codeSpanEnd(l, i+n, n)
			if end < 0 {
				// 没有配对的反引号串：这串反引号只是文字
				end = i + n
			}
			b.WriteString(l[i:end])
			i = end
		case c == '<' && strings.HasPrefix(l[i:], "<oryn://"):
			j := strings.IndexAny(l[i+1:], "<> \t")
			if j < 0 || l[i+1+j] != '>' {
				b.WriteByte(c)
				i++
				continue
			}
			b.WriteString(strings.TrimPrefix(l[i+1:i+1+j], "oryn://"))
			i += j + 2
		case c == '[' || c == '!' && strings.HasPrefix(l[i:], "!["):
			image, open := c == '!', i
			if image {
				open++
			}
			text, target, end := mdLink(l, open)
			if end < 0 {
				b.WriteByte(c)
				i++
				continue
			}
			if image {
				text = cmp.Or(strings.TrimSpace(text), targetName(target))
			} else {
				text = plainLinks(text)
			}
			b.WriteString(text)
			i = end
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// codeSpanEnd 返回从 from 起第一串恰好 n 个反引号之后的位置；没有时 -1。
func codeSpanEnd(l string, from, n int) int {
	for i := from; i < len(l); {
		if l[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(l) && l[j] == '`' {
			j++
		}
		if j-i == n {
			return j
		}
		i = j
	}
	return -1
}

// mdLink 解析 l[open:] 处的 `[文字](目标 "可选标题")`（l[open] 是 `[`）：文字里的方括号须成对；目标可写成 `<…>`，
// 圆括号须成对。返回文字、目标与链接之后的位置；不成链接时 end = -1。
func mdLink(l string, open int) (text, target string, end int) {
	depth := 0
	closeBracket := -1
	for i := open; i < len(l) && closeBracket < 0; i++ {
		switch l[i] {
		case '\\':
			i++
		case '[':
			depth++
		case ']':
			if depth--; depth == 0 {
				closeBracket = i
			}
		}
	}
	if closeBracket < 0 || closeBracket+1 >= len(l) || l[closeBracket+1] != '(' {
		return "", "", -1
	}
	depth = 0
	angle := false
	for i := closeBracket + 1; i < len(l); i++ {
		switch c := l[i]; {
		case c == '\\':
			i++
		case angle:
			angle = c != '>'
		case c == '<':
			angle = true
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				dest := strings.TrimSpace(l[closeBracket+2 : i])
				if strings.HasPrefix(dest, "<") {
					if k := strings.IndexByte(dest, '>'); k > 0 {
						dest = dest[1:k]
					}
				} else if k := strings.IndexAny(dest, " \t"); k >= 0 {
					dest = dest[:k]
				}
				return l[open+1 : closeBracket], dest, i + 1
			}
		}
	}
	return "", "", -1
}

// targetName 是图片目标的文件名：去掉 `?query` 与 `#片段` 后取最后一段；取不到时返回目标原文。
func targetName(target string) string {
	p, _, _ := strings.Cut(target, "?")
	p, _, _ = strings.Cut(p, "#")
	if name := path.Base(p); name != "." && name != "/" && name != "" {
		return name
	}
	return target
}
