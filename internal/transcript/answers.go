package transcript

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// 一轮（主人或控制面发来一条消息之后，到下一条之前）里 agent 可以说完好几次：顾问在结论之后提意见，它会再补一段；后台任务
// 结束，它会再回一句。取「这一轮的回复」的地方都从这里拿全部说完的答复，不能只取最后一条：最后一条常常只是一句更正。
// 与网页的 lib/answers.ts 同一套规则，共用 testdata/answers.json。

// AdvisorCustomType 是顾问意见在会话里的 customType。
const AdvisorCustomType = "advisor"

// Answer 是一轮里说完的一段答复。
type Answer struct {
	Seq     int64
	EntryID string
	Text    string
	// Supplement 为真表示这是顾问提醒之后的补充：前面已有说完的结论，其后来过顾问意见。为假的另起一段（第一次说完，或后台任务等
	// 又唤醒了 agent）。
	Supplement bool
	// Version 是当前正文的版本：原文是 1，agent 每修订一次加一（revise.go）。
	Version int
	// Merged 是并进这一版的后面几段的 seq。
	Merged []int64
	// Absorbed 为真表示它已经并进前面那段的新版，不再单独算一段（Answers 不返回）。
	Absorbed bool
}

// AnswerTracker 按顺序读条目，得出当前这一轮说完的答复。零值可用。
type AnswerTracker struct {
	answers []Answer
	// last 是最近一条有正文的助手消息：一轮里没有说完的答复时（被打断、旧格式没有 stopReason）用它。
	last Answer
	// rested：最近一条助手消息是说完的答复，其后还没有别的动作；advised：其后来过顾问意见；failed：它因出错而断开。
	rested, advised, failed bool
	turn                    int
}

// Turn 是读到第几轮，用来分辨 Answers 是不是还在说同一轮。
func (t *AnswerTracker) Turn() int { return t.turn }

// NextTurn 开始新的一轮。
func (t *AnswerTracker) NextTurn() { *t = AnswerTracker{turn: t.turn + 1} }

// answerFrame 是一条消息或 custom_message 条目里判定所需的字段。
type answerFrame struct {
	Role        string `json:"role"`
	StopReason  string `json:"stopReason"`
	CustomType  string `json:"customType"`
	Attribution string `json:"attribution"`
	Synthetic   bool   `json:"synthetic"`
	ToolName    string `json:"toolName"`
	IsError     bool   `json:"isError"`
}

// Revise 读一条工具结果；它把前面的答复改成了新的一版时返回真。
func (t *AnswerTracker) Revise(e Entry) bool {
	before := t.Versions()
	t.AddEntry(e)
	return !slices.Equal(before, t.Versions())
}

// AddEntry 读一条活动分支上的条目。
func (t *AnswerTracker) AddEntry(e Entry) {
	switch e.Type {
	case "custom_message":
		var f answerFrame
		if json.Unmarshal(e.Payload, &f) == nil {
			t.custom(f)
		}
	case "message":
		var p struct {
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(e.Payload, &p) == nil {
			t.add(e, p.Message)
		}
	}
}

// AddMessage 读一条 omp 消息（agent_end.messages 的元素）。
func (t *AnswerTracker) AddMessage(msg json.RawMessage) { t.add(Entry{}, msg) }

func (t *AnswerTracker) add(e Entry, msg json.RawMessage) {
	var f answerFrame
	if json.Unmarshal(msg, &f) != nil {
		return
	}
	switch f.Role {
	case "user":
		if f.Synthetic {
			t.wake()
			return
		}
		t.NextTurn()
	case "custom":
		t.custom(f)
	case "developer":
		t.wake()
	case "assistant":
		t.assistant(e, f.StopReason, contentText(msg))
	case "toolResult":
		if f.ToolName == ToolReviseAnswer && !f.IsError {
			t.revise(msg)
		}
	}
}

func (t *AnswerTracker) custom(f answerFrame) {
	switch {
	case f.Attribution == "user": // 主人运行的技能开始新的一轮
		t.NextTurn()
	case f.CustomType == AdvisorCustomType:
		t.advised = t.advised || t.rested
	default:
		t.wake()
	}
}

// wake：说完之后被顾问以外的事唤醒，接下来的答复另起一段。干活途中插进来的不算。
func (t *AnswerTracker) wake() {
	if t.rested {
		t.rested, t.advised, t.failed = false, false, false
	}
}

func (t *AnswerTracker) assistant(e Entry, stop, text string) {
	a := Answer{Seq: e.Seq, EntryID: e.EntryID, Text: text, Supplement: t.advised, Version: 1}
	blank := strings.TrimSpace(text) == ""
	if !blank {
		t.last = a
	}
	if blank || !answerStop(stop) {
		t.rested = false
		return
	}
	if t.rested && t.failed && !t.advised {
		// 出错断开后自动重试：从头重说的，断掉的半截不再要；从断点接着写的，两截都留，同属一段
		prev := t.answers[len(t.answers)-1]
		a.Supplement = prev.Supplement
		if strings.HasPrefix(text, prev.Text) {
			t.answers = t.answers[:len(t.answers)-1]
		}
	}
	t.answers = append(t.answers, a)
	t.rested, t.advised, t.failed = true, false, stop == "error"
}

// IsAnswer 报告一条消息是不是说完的答复：assistant、有正文、不是为了调用工具而停下。
func IsAnswer(m Message) bool {
	return m.Role == "assistant" && answerStop(m.StopReason) && strings.TrimSpace(m.Text) != ""
}

// answerStop：不是为了调用工具而停下的都算说完，被断开、截断或中止的正文也是读者看到的答复。
func answerStop(stop string) bool {
	switch stop {
	case "stop", "length", "error", "aborted":
		return true
	}
	return false
}

// Versions 是这一轮每一段答复的版本，已并进前面那段的为 0。前后两次不同，就是说过新的，或改过旧的。
func (t *AnswerTracker) Versions() []int {
	out := make([]int, len(t.answers))
	for i, a := range t.answers {
		if !a.Absorbed {
			out[i] = a.Version
		}
	}
	return out
}

// Since 返回第 n 段（按 Versions 的序号）起仍单独算一段的答复。
func (t *AnswerTracker) Since(n int) []Answer {
	return slices.DeleteFunc(slices.Clone(t.answers[n:]), func(a Answer) bool { return a.Absorbed })
}

// Answers 返回当前这一轮说完的答复；一段也没有时是最近一条有正文的助手消息，仍没有则为空。
func (t *AnswerTracker) Answers() []Answer {
	if len(t.answers) == 0 && t.last.Text != "" {
		a := t.last
		a.Supplement = false
		return []Answer{a}
	}
	return t.Since(0)
}

// contentText 取消息的正文：text 块以 "\n" 连接，与 ParseMessage 相同。
func contentText(msg json.RawMessage) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(msg, &m)
	var text []string
	for _, b := range blocks(m.Content) {
		if b.Type == "text" {
			text = append(text, b.Text)
		}
	}
	return strings.Join(text, "\n")
}

// LastTurn 从活动分支末尾往回收集最后一轮（工具结果只留修订答复的）。Back 返回假时已收集完。最后一轮没有正文时接着看上一轮；ThisTurn 为真
// 时只有 agent 还没回应才往上看，它回应了却没有正文（只有图片、视图、工具）就是没有。Until 不为零时晚于它（毫秒）的条目不算，且
// 只看那一轮。
type LastTurn struct {
	ThisTurn bool
	Until    int64

	entries       []Entry
	text, replied bool
}

func (l *LastTurn) Back(e Entry) (more bool) {
	if l.Until != 0 && e.TS != nil && *e.TS > l.Until {
		return true
	}
	if e.Type == "custom_message" {
		var f answerFrame
		if json.Unmarshal(e.Payload, &f) != nil {
			return true
		}
		if f.Attribution == "user" {
			return l.boundary()
		}
		l.entries = append(l.entries, e)
		return true
	}
	m, ok := ParseMessage(e)
	switch {
	case !ok || m.Role == "toolResult" && m.ToolName != ToolReviseAnswer:
	case m.Role == "user" && !m.Synthetic:
		return l.boundary()
	default:
		if m.Role == "assistant" {
			l.replied = true
			l.text = l.text || strings.TrimSpace(m.Text) != ""
		}
		l.entries = append(l.entries, e)
	}
	return true
}

func (l *LastTurn) boundary() (more bool) {
	if l.text || l.Until != 0 || l.ThisTurn && l.replied {
		return false
	}
	l.entries = l.entries[:0]
	return true
}

// Answers 返回收集到的那一轮说完的答复，按时间顺序。
func (l *LastTurn) Answers() []Answer {
	var t AnswerTracker
	for _, e := range slices.Backward(l.entries) {
		t.AddEntry(e)
	}
	return t.Answers()
}

// AnswerTexts 取各段答复的正文。
func AnswerTexts(answers []Answer) []string {
	out := make([]string, len(answers))
	for i, a := range answers {
		out[i] = a.Text
	}
	return out
}

// silentMarker 是 agent 表示「没有值得告诉主人的」的回复标记（与 Hermes 定时的约定相同）。
const silentMarker = "[SILENT]"

// Silent 报告一段答复是否表示没什么要说：去掉首尾空白后整条是 [SILENT]，或第一个 / 最后一个非空行是 [SILENT]（不区分大小写）。
// 夹在句子中间的标记不算。
func Silent(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	first, _, _ := strings.Cut(text, "\n")
	last := text[strings.LastIndexByte(text, '\n')+1:]
	return strings.EqualFold(strings.TrimSpace(first), silentMarker) || strings.EqualFold(strings.TrimSpace(last), silentMarker)
}

// Spoken 去掉没什么要说的几段。整轮都没什么要说时原样返回，silent 为真。
func Spoken(answers []Answer) (out []Answer, silent bool) {
	for _, a := range answers {
		if !Silent(a.Text) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return answers, len(answers) > 0
	}
	return out, false
}

// answerSep 隔开拼在一起的几段答复。
const answerSep = "\n\n"

// JoinTexts 按顺序拼接几段文字，总长不超过 limit 个字符。放不下时短的留全，长的平分余下的：结论再长也挤不掉后面的一句更正，
// 反过来也一样。被截短的以 "…" 结尾；只有一段时直接截断。
func JoinTexts(texts []string, limit int) string {
	if len(texts) == 1 {
		if r := []rune(texts[0]); len(r) > limit {
			return string(r[:limit])
		}
		return texts[0]
	}
	if len(texts) == 0 {
		return ""
	}
	room := limit - (len(texts)-1)*len(answerSep)
	sizes := make([]int, len(texts))
	total := 0
	for i, s := range texts {
		sizes[i] = utf8.RuneCountInString(s)
		total += sizes[i]
	}
	if total <= room {
		return strings.Join(texts, answerSep)
	}
	if room < 2*len(texts) { // 分不下：留最后几段
		return JoinTexts(texts[1:], limit)
	}
	// 从最短的一段起分配：不超过平均份额的留全，剩下的份额给更长的
	order := make([]int, len(texts))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return sizes[a] - sizes[b] })
	out := make([]string, len(texts))
	for k, i := range order {
		share := room / (len(order) - k)
		if sizes[i] <= share {
			out[i] = texts[i]
			room -= sizes[i]
			continue
		}
		out[i] = string([]rune(texts[i])[:share-1]) + "…"
		room -= share
	}
	return strings.Join(out, answerSep)
}
