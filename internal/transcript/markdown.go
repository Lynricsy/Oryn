package transcript

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// MarkdownMeta 是 Markdown 导出的页眉信息。
type MarkdownMeta struct {
	Title    string    // 空则 `Untitled`
	Mode     string    // snapshot | live
	SharedAt time.Time // 以 RFC 3339 UTC 输出
}

const (
	// maxResultRunes 是单个工具结果在导出中的上限（字符）。
	maxResultRunes = 4000
	// maxSummaryRunes 是工具调用参数摘要的上限（字符）。
	maxSummaryRunes = 200
)

// summaryKeys 是工具参数摘要依次尝试的字段。
var summaryKeys = []string{"command", "path", "pattern", "query"}

// attachmentBlockRE 匹配控制面追加在用户消息末尾的附件块；attachmentLineRE 匹配其中的一行（同 web/src/lib/attachments.ts）。
// draftEditsBlockRE 匹配 orynd 追加在正文之后、附件块之前的写作块改稿块；draftLineRE 匹配其中每份草稿的开头（同 web/src/lib/draft-edits.ts）。
var (
	attachmentBlockRE = regexp.MustCompile(`(?:\n\n)?<oryn-attachments>\n([\s\S]*?)</oryn-attachments>\s*$`)
	attachmentLineRE  = regexp.MustCompile(`^- (.+) \(([^,()]+), (\d+) bytes\)$`)
	draftEditsBlockRE = regexp.MustCompile(`(?:\n\n)?<oryn-draft-edits>\n([\s\S]*?)</oryn-draft-edits>\s*$`)
	draftLineRE       = regexp.MustCompile(`<draft kind="(email|message|doc)" title="([^"]*)">`)
	// draftTitleUnescape 还原改稿块里转义过的标题属性值。
	draftTitleUnescape = strings.NewReplacer("&quot;", `"`, "&lt;", "<", "&amp;", "&")
)

// Markdown 把活动分支（通常已经过 Public）写成 Markdown。标签固定为英文：
// `# 标题`、`> Shared from Oryn · <mode> · <时间>`、`## User` / `## Assistant` 段落；
// 连续的 assistant 条目合并在一个 `## Assistant` 下，思考块与工具结果折叠在 `<details>` 里，
// 工具结果按 toolCallId 跟在对应调用之后（找不到则省略）；有输出的会话文件之间插一行 `---`（没有任何输出块的文件——
// 如进程在首条回复前重启留下的启动文件——不产生分隔线）；
// compaction / branch_summary 写成引用行；payload 已清空的条目与其它类型跳过。
func Markdown(w io.Writer, meta MarkdownMeta, branch []Entry) error {
	m := NewMarkdownStream(w, meta)
	for _, e := range branch {
		if err := m.Add(e); err != nil {
			return err
		}
	}
	return m.Close()
}

// 流式导出的前瞻窗口：带工具调用的 assistant 条目要等到它的结果条目才能写出。结果通常紧跟其后；窗口里攒的条目
// 超过 markdownWindowEntries 条或 payload 合计超过 markdownWindowBytes 时，最早的条目不再等，按「找不到结果」写出。
// 内存因此与分支长度无关。
const (
	markdownWindowEntries = 256
	markdownWindowBytes   = 8 << 20
)

// MarkdownStream 按分支顺序逐条接收条目、边收边写 Markdown（格式同 Markdown）。
type MarkdownStream struct {
	w        io.Writer
	md       mdWriter
	prevFile string
	// queue 是等结果的条目及其后到达的条目（保序；工具结果只留不带 payload 的占位）；held 是其中真实条目数，
	// queued 是队列与已收结果的 payload 合计。
	queue  []Entry
	held   int
	queued int
	// need 是队列里工具调用的 id；results 是已到达的、被 need 的结果，resultSize 是其 payload 大小（计入 queued）。
	need       map[string]bool
	results    map[string]rawMessage
	resultSize map[string]int
	err        error
}

// NewMarkdownStream 写出页眉并返回流。
func NewMarkdownStream(w io.Writer, meta MarkdownMeta) *MarkdownStream {
	title := oneLine(meta.Title)
	if title == "" {
		title = "Untitled"
	}
	m := &MarkdownStream{w: w, need: map[string]bool{}, results: map[string]rawMessage{}, resultSize: map[string]int{}}
	m.md.w = w
	m.md.block("# " + title)
	m.md.block("> Shared from Oryn · " + meta.Mode + " · " + meta.SharedAt.UTC().Format(time.RFC3339))
	return m
}

// Add 接收下一条条目。
func (m *MarkdownStream) Add(e Entry) error {
	if m.err != nil {
		return m.err
	}
	// 工具结果自身不产生输出（只跟在对应调用之后渲染）：正文记进 results，队列里只留一个不带 payload、不占窗口的
	// 占位，保住它在会话文件切换上的位置。
	if r, ok := parseRaw(e); ok && r.Role == "toolResult" {
		if id := r.ToolCallID; id != "" && m.need[id] {
			m.queued += len(e.Payload) - m.resultSize[id]
			m.results[id], m.resultSize[id] = r, len(e.Payload)
		}
		if len(m.queue) == 0 {
			m.write(Entry{File: e.File})
		} else {
			m.queue = append(m.queue, Entry{File: e.File})
		}
		m.drain(false)
		return m.md.err
	}
	calls := toolCallIDs(e)
	if len(m.queue) == 0 && len(calls) == 0 {
		m.write(e)
		return m.md.err
	}
	for _, id := range calls {
		m.need[id] = true
	}
	m.queue = append(m.queue, e)
	m.held++
	m.queued += len(e.Payload)
	m.drain(false)
	return m.md.err
}

// Close 写出剩余条目与结尾换行。
func (m *MarkdownStream) Close() error {
	if m.err != nil {
		return m.err
	}
	m.drain(true)
	if m.md.err == nil {
		_, m.md.err = io.WriteString(m.w, "\n")
	}
	m.err = m.md.err
	return m.err
}

// drain 从队首写出已不需要再等的条目：结果都到了、不带工具调用，或窗口已满 / 流结束（all）。
func (m *MarkdownStream) drain(all bool) {
	for len(m.queue) > 0 {
		e := m.queue[0]
		over := m.held > markdownWindowEntries || m.queued > markdownWindowBytes
		if !all && !over && !m.resolved(e) {
			return
		}
		m.write(e)
		for _, id := range toolCallIDs(e) {
			m.queued -= m.resultSize[id]
			delete(m.need, id)
			delete(m.results, id)
			delete(m.resultSize, id)
		}
		m.queue[0] = Entry{}
		m.queue = m.queue[1:]
		if e.Type != "" {
			m.held--
		}
		m.queued -= len(e.Payload)
	}
}

func (m *MarkdownStream) resolved(e Entry) bool {
	for _, id := range toolCallIDs(e) {
		if _, ok := m.results[id]; !ok {
			return false
		}
	}
	return true
}

// toolCallIDs 返回 assistant 消息里工具调用的 id（非 assistant 或没有调用为空）。
func toolCallIDs(e Entry) []string {
	if e.Type != "message" {
		return nil
	}
	r, ok := parseRaw(e)
	if !ok || r.Role != "assistant" {
		return nil
	}
	var ids []string
	for _, b := range blocks(r.Content) {
		if b.Type == "toolCall" && b.ID != "" {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

// write 渲染一条条目。
func (m *MarkdownStream) write(e Entry) {
	md := &m.md
	if m.prevFile != "" && e.File != m.prevFile {
		md.sep = true
		md.section = ""
	}
	m.prevFile = e.File
	switch e.Type {
	case "compaction":
		md.emit("", "> *(context compacted)*")
	case "branch_summary":
		md.emit("", "> *(branch summary)*")
	case "custom_message":
		var p struct {
			Content json.RawMessage `json:"content"`
			Display *bool           `json:"display"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || (p.Display != nil && !*p.Display) {
			return
		}
		if t := blockText(blocks(p.Content)); strings.TrimSpace(t) != "" {
			md.emit("", quote(t))
		}
	case "message":
		r, ok := parseRaw(e)
		if !ok {
			return
		}
		switch r.Role {
		case "fileMention":
			if body := r.mentionText("*[", "]*"); body != "" {
				md.emit("user", body)
			}
		case "user":
			if body := userBody(blocks(r.Content)); body != "" {
				md.section = ""
				md.emit("user", body)
			}
		case "assistant":
			for _, b := range assistantBlocks(blocks(r.Content), m.results) {
				md.emit("assistant", b)
			}
		case "custom", "hookMessage":
			if r.Display != nil && !*r.Display {
				return
			}
			if t := blockText(blocks(r.Content)); strings.TrimSpace(t) != "" {
				md.emit("", quote(t))
			}
		}
	}
}

// mdWriter 逐块写出以空行分隔的内容，并维护 `## User` / `## Assistant` 标题与文件分隔线。
type mdWriter struct {
	w       io.Writer
	err     error
	n       int    // 已写出的块数
	section string // 当前标题对应的角色；"" = 不在任何角色段落里
	sep     bool   // 下一个内容块之前要插 `---`
	content bool   // 页眉之后是否已输出过内容块
}

// block 写出一块（与前一块之间隔一个空行）。
func (m *mdWriter) block(s string) {
	if m.err != nil {
		return
	}
	if m.n > 0 {
		s = "\n\n" + s
	}
	m.n++
	_, m.err = io.WriteString(m.w, s)
}

// emit 输出一个块；role 非空且与当前段落不同时先输出对应标题。
func (m *mdWriter) emit(role, block string) {
	if m.sep && m.content {
		m.block("---")
	}
	m.sep = false
	if role != m.section {
		switch role {
		case "user":
			m.block("## User")
		case "assistant":
			m.block("## Assistant")
		}
		m.section = role
	}
	m.block(block)
	m.content = true
}

// userBody 渲染用户消息：文本（改稿块换成 `*[edited draft: 标题]*` 行，附件块换成 `*[attachment: 名]*` 行），
// 媒体和文件只写类型，每个一行，如 `*[image]*`。
func userBody(bs []block) string {
	text := blockText(bs)
	var drafts, attachments []string
	if m := attachmentBlockRE.FindStringSubmatchIndex(text); m != nil {
		inner := text[m[2]:m[3]]
		text = text[:m[0]]
		for _, l := range strings.Split(inner, "\n") {
			if a := attachmentLineRE.FindStringSubmatch(l); a != nil {
				attachments = append(attachments, "*[attachment: "+a[1][strings.LastIndex(a[1], "/")+1:]+"]*")
			}
		}
	}
	if m := draftEditsBlockRE.FindStringSubmatchIndex(text); m != nil {
		inner := text[m[2]:m[3]]
		text = text[:m[0]]
		for _, d := range draftLineRE.FindAllStringSubmatch(inner, -1) {
			title := draftTitleUnescape.Replace(d[2])
			if title == "" {
				title = d[1]
			}
			drafts = append(drafts, "*[edited draft: "+title+"]*")
		}
	}
	lines := append(drafts, attachments...)
	for _, b := range bs {
		switch b.Type {
		case "image", "audio", "video", "file":
			lines = append(lines, "*["+b.Type+"]*")
		}
	}
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return strings.Join(lines, "\n")
	}
	if len(lines) == 0 {
		return text
	}
	return text + "\n\n" + strings.Join(lines, "\n")
}

// assistantBlocks 按内容块顺序渲染 assistant 消息：思考块（写给用户的话按正文）、文本、工具调用行及其结果。
func assistantBlocks(bs []block, results map[string]rawMessage) []string {
	var out []string
	for _, b := range bs {
		switch b.Type {
		case "thinking":
			if strings.TrimSpace(b.Thinking) == "" {
				continue
			}
			if b.forUser() {
				out = append(out, strings.TrimRight(b.Thinking, "\n"))
			} else {
				out = append(out, "<details><summary>Thinking</summary>\n\n"+strings.TrimRight(b.Thinking, "\n")+"\n\n</details>")
			}
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, strings.TrimRight(b.Text, "\n"))
			}
		case "toolCall":
			line := "**▸ " + oneLine(b.Name) + "**"
			if s := toolSummary(b.Arguments); s != "" {
				line += " " + codeSpan(s)
			}
			out = append(out, line)
			r, ok := results[b.ID]
			if !ok || b.ID == "" {
				continue
			}
			label := "Result"
			if r.IsError {
				label = "Error"
			}
			body := resultText(blocks(r.Content))
			if utf8.RuneCountInString(body) > maxResultRunes {
				body = string([]rune(body)[:maxResultRunes]) + "\n… (truncated)"
			}
			fence := strings.Repeat("`", max(3, longestRun(body, '`')+1))
			out = append(out, "<details><summary>"+label+"</summary>\n\n"+fence+"text\n"+body+"\n"+fence+"\n\n</details>")
		}
	}
	return out
}

// blockText 连接 text 块。
func blockText(bs []block) string {
	var parts []string
	for _, b := range bs {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// resultText 连接工具结果的 text 块，媒体和文件只写类型（如 `[image]`）。
func resultText(bs []block) string {
	var parts []string
	for _, b := range bs {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image", "audio", "video", "file":
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.TrimRight(strings.Join(parts, "\n"), "\n")
}

// toolSummary 取参数里 command / path / pattern / query 中第一个非空字符串，压成单行、至多 200 字符。
func toolSummary(args json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, k := range summaryKeys {
		var s string
		if json.Unmarshal(m[k], &s) != nil {
			continue
		}
		if s = oneLine(s); s != "" {
			if utf8.RuneCountInString(s) > maxSummaryRunes {
				s = string([]rune(s)[:maxSummaryRunes-1]) + "…"
			}
			return s
		}
	}
	return ""
}

// oneLine 把空白折叠为单个空格并去掉首尾空白。
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// quote 把文本写成 Markdown 引用块。
func quote(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

// codeSpan 把 s 写成行内代码：反引号数 = 内容里最长连续反引号 + 1；内容首尾是反引号时两侧补空格。
func codeSpan(s string) string {
	ticks := strings.Repeat("`", longestRun(s, '`')+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return ticks + s + ticks
}

// longestRun 返回 s 中字节 c 的最长连续长度。
func longestRun(s string, c byte) int {
	best, cur := 0, 0
	for i := range len(s) {
		if s[i] == c {
			cur++
			best = max(best, cur)
		} else {
			cur = 0
		}
	}
	return best
}
