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

// AdvisorStatusCustomType 是独立展示的顾问状态，不唤醒主模型，也不算顾问意见。
const AdvisorStatusCustomType = "advisor-status"

// Answer 是一轮里说完的一段答复。
type Answer struct {
	Seq     int64
	EntryID string
	Text    string
	// Supplement 为真表示这是顾问提醒之后的补充：前面已有说完的结论，其后来过顾问意见。为假的另起一段（第一次说完，或后台任务等
	// 又唤醒了 agent）。
	Supplement bool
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
	}
}

func (t *AnswerTracker) custom(f answerFrame) {
	switch {
	case f.Attribution == "user": // 主人运行的技能开始新的一轮
		t.NextTurn()
	case f.CustomType == AdvisorCustomType:
		t.advised = t.advised || t.rested
	case f.CustomType == AdvisorStatusCustomType:
		return
	default:
		t.wake()
	}
}

// ownerCustom 报告一条条目是不是归属为主人的 custom_message（主人运行的技能）：它不带 user 条目，自己就开始新的一轮。
func ownerCustom(e Entry) bool {
	if e.Type != "custom_message" {
		return false
	}
	var f answerFrame
	return json.Unmarshal(e.Payload, &f) == nil && f.Attribution == "user"
}

// OwnerSkill 读出主人运行技能的条目里的技能名与主人自己写的要求（没写为空）：技能正文在 content 里，控制面追加的附件块、改稿块
// 在要求末尾，都不是主人的话。
// agent 自己载入的技能、别的 custom_message 返回假。
func OwnerSkill(e Entry) (name, request string, ok bool) {
	if e.Type != "custom_message" {
		return "", "", false
	}
	var f struct {
		answerFrame
		Details struct {
			Name string `json:"name"`
			Args string `json:"args"`
		} `json:"details"`
	}
	if json.Unmarshal(e.Payload, &f) != nil || f.CustomType != "skill-prompt" || f.Attribution != "user" {
		return "", "", false
	}
	return f.Details.Name, withoutTails(f.Details.Args), true
}

// wake：说完之后被顾问以外的事唤醒，接下来的答复另起一段。干活途中插进来的不算。
func (t *AnswerTracker) wake() {
	if t.rested {
		t.rested, t.advised, t.failed = false, false, false
	}
}

func (t *AnswerTracker) assistant(e Entry, stop, text string) {
	a := Answer{Seq: e.Seq, EntryID: e.EntryID, Text: text, Supplement: t.advised}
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

// Answers 返回当前这一轮说完的答复；一段也没有时是最近一条有正文的助手消息，仍没有则为空。
func (t *AnswerTracker) Answers() []Answer {
	if len(t.answers) == 0 && t.last.Text != "" {
		a := t.last
		a.Supplement = false
		return []Answer{a}
	}
	return t.answers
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

// LastTurn 从活动分支末尾往回收集最后一轮（工具结果不留）。Back 返回假时已收集完。最后一轮没有正文时接着看上一轮；ThisTurn 为真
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
		if ownerCustom(e) {
			return l.boundary()
		}
		l.entries = append(l.entries, e)
		return true
	}
	m, ok := ParseMessage(e)
	switch {
	case !ok || m.Role == "toolResult":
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
