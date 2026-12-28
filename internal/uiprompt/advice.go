package uiprompt

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AskAdvice（M49）：Bot 向主人提的问题是否一眼读得懂，给出一条 Tip 回给 Bot。只提示、不拦截：问题已经照原样发出。
// 移植自 Orca 的 bot-item-ask-advice（5 个码、优先级与阈值相同）；扫描线性且有上限：只看前 8000 字，代码、链接目标、
// URL 与路径都先剔除（Bot 已经标出或链接了它们）。

// AdviceCode 是一条建议的码。
type AdviceCode string

// 建议码，按优先级从高到低。
const (
	AdviceProseChoices AdviceCode = "prose_choices"
	AdviceNoQuestion   AdviceCode = "no_question"
	AdviceLongQuestion AdviceCode = "long_question"
	AdviceLongContext  AdviceCode = "long_context"
	AdviceJargon       AdviceCode = "jargon"
)

// adviceOrder 是优先级：只有第一个码的 Tip 显示。
var adviceOrder = []AdviceCode{AdviceProseChoices, AdviceNoQuestion, AdviceLongQuestion, AdviceLongContext, AdviceJargon}

// adviceTips 是各码的 Tip（Oryn 的说法：选项给 ask_owner 的 options，推荐项用 recommended）。
var adviceTips = map[AdviceCode]string{
	AdviceProseChoices: "Ask with ask_owner and give the choices as its options (mark the one you recommend), so they show as quick replies.",
	AdviceNoQuestion:   "Lead with the question itself, ending in a question mark.",
	AdviceLongQuestion: "Keep the question to one line under 140 characters; put the why after it.",
	AdviceLongContext:  "Keep the context short or link to the details.",
	AdviceJargon:       "Say in plain words what each hash or ID is, or link it instead.",
}

const (
	adviceScanLimit     = 8000
	adviceQuestionLimit = 140
	adviceLeadLimit     = 300
	adviceContextLimit  = 300
	adviceContextLines  = 5
	advicePieceLimit    = 200
)

// Advice 是一次建议：Codes 是命中的全部码（按优先级），Tip 只取第一个码。
type Advice struct {
	Codes []AdviceCode `json:"codes"`
	Tip   string       `json:"tip"`
}

// AskQuestion 是结构化提问里的一问。
type AskQuestion struct {
	Prompt string
	// Options 是各选项的文字（标签与说明各算一条）。
	Options []string
}

// Ask 是一次结构化提问：Context 是问题前的说明。
type Ask struct {
	Context   string
	Questions []AskQuestion
}

// AskAdvice 给一次提问出建议；读起来没问题时返回 nil。ask 非 nil 时按结构化提问判断，否则把 comment 当一段正文判断。
func AskAdvice(comment string, ask *Ask) *Advice {
	found := map[AdviceCode]bool{}
	var words string
	if ask != nil {
		context := strings.TrimSpace(ask.Context)
		prompts := make([]string, len(ask.Questions))
		for i, q := range ask.Questions {
			prompts[i] = q.Prompt
		}
		for _, p := range prompts {
			// URL 或代码里的问号不算问题自己的
			if !questionMark.MatchString(prose(p)) {
				found[AdviceNoQuestion] = true
			}
			if utf8.RuneCountInString(p) > adviceQuestionLimit {
				found[AdviceLongQuestion] = true
			}
		}
		lines := 0
		for ln := range strings.SplitSeq(context, "\n") {
			if strings.TrimSpace(ln) != "" {
				lines++
			}
		}
		if utf8.RuneCountInString(context) > adviceContextLimit || lines > adviceContextLines {
			found[AdviceLongContext] = true
		}
		// 每个字段各自剔除代码：代码块不会跨字段配对
		written := []string{prose(context)}
		var bare []string
		for i, q := range ask.Questions {
			written = append(written, prose(prompts[i]))
			if len(q.Options) == 0 {
				bare = append(bare, prose(q.Prompt))
			}
		}
		// 选项写在正文里而不是按钮上；每一问都有选项时，说明里提到的选项就是那些按钮
		if len(bare) > 0 && hasProseChoices(strings.Join(append([]string{prose(context)}, bare...), "\n")) {
			found[AdviceProseChoices] = true
		}
		for _, q := range ask.Questions {
			for _, o := range q.Options {
				written = append(written, prose(o))
			}
		}
		words = strings.Join(written, "\n")
	} else {
		words = prose(comment)
		if hasProseChoices(words) {
			found[AdviceProseChoices] = true
		}
		if !questionMark.MatchString(words) {
			found[AdviceNoQuestion] = true
		}
		if leadLength(truncRunes(comment, adviceScanLimit)) > adviceLeadLimit {
			found[AdviceLongQuestion] = true
		}
	}
	if hasJargon(words) {
		found[AdviceJargon] = true
	}
	var codes []AdviceCode
	for _, c := range adviceOrder {
		if found[c] {
			codes = append(codes, c)
		}
	}
	return adviceOf(codes)
}

// MessageAdvice 给一段写给主人的正文（tell_owner、事项的评论与等待说明）出建议：只在它向主人提问时（最后以问号结尾，
// 或把选项写在了正文里）才给，否则返回 nil；「没有问号」与「说明过长」两个码对普通正文没有意义，不报。
func MessageAdvice(text string) *Advice {
	words := prose(text)
	if !hasProseChoices(words) && !endsWithQuestion(words) {
		return nil
	}
	a := AskAdvice(text, nil)
	if a == nil {
		return nil
	}
	return a.Without(AdviceNoQuestion).Without(AdviceLongContext)
}

// Without 返回去掉一个码后的建议（领头的码被去掉时 Tip 换成下一个码的）；都去掉了返回 nil。
func (a *Advice) Without(code AdviceCode) *Advice {
	if a == nil {
		return nil
	}
	var codes []AdviceCode
	for _, c := range a.Codes {
		if c != code {
			codes = append(codes, c)
		}
	}
	return adviceOf(codes)
}

func adviceOf(codes []AdviceCode) *Advice {
	if len(codes) == 0 {
		return nil
	}
	return &Advice{Codes: codes, Tip: "Posted. Tip: " + adviceTips[codes[0]] + " Only rewrite it if the tip is right."}
}

var (
	// proseChoices 是写在正文里的选项：「Reply **yes**」「Options: (a) …」「A) …」「Option 2」「Pick one:」「A/B」「(recommended)」。
	proseChoices = []*regexp.Regexp{
		regexp.MustCompile("(?i)\\b(?:reply|answer|say)\\s+(?:with\\s+)?(?:e\\.g\\.\\s*)?[*\"\u201c'`]"),
		regexp.MustCompile(`(?i)\b(?:pick(?: one)?|choose|options?)\s*:`),
		regexp.MustCompile(`\(\s*[a-dA-D1-4]\s*\)\s`),
		regexp.MustCompile(`(?m)(?:^|\s)[A-D]\)\s`),
		regexp.MustCompile(`\bOption [A-D1-4]\b`),
		regexp.MustCompile(`\b[A-D]/[A-D]\b`),
		regexp.MustCompile(`(?i)\(recommended\)|,\s*recommended\)`),
		// Oryn 补：中文的「（推荐）」「选项 A」「回复 1」
		regexp.MustCompile(`（推荐）|\(推荐\)|选项\s*[A-D1-4]|回复\s*[A-D1-4]`),
	}
	// replyWith 认「Reply A or B」：字母必须大写或是数字，"reply with a summary" 不是选项 A。
	replyWith = regexp.MustCompile(`(?i)\b(?:reply|answer|say)\s+(?:with\s+)?([a-d1-4])(?:[\s,.;]|$)`)

	hexRun     = regexp.MustCompile(`[0-9a-f]{12,}`)
	internalID = regexp.MustCompile(`^(?:ctx|task|msg|wf|run)_[0-9a-z]{8,}$`)
	uuidRe     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// fused 是连在一起的词：一长串小写接大写或数字（"questionalreadyNeedsyou"），或长过真实英文单词的一串小写
	// （"internationalization" 是 20）；驼峰标识符的小写段都短。
	fused      = regexp.MustCompile(`[a-z]{12}[A-Z0-9]|[a-z]{22}`)
	pieceSplit = regexp.MustCompile("[/+,;:()\\[\\]{}<>\"'\u201c\u201d\u2018\u2019|=*`]+")
	endMarks   = regexp.MustCompile(`^[.!?\x{2026}-]+|[.!?\x{2026}-]+$`)
	// questionMark 认 ASCII、全角（中文、日文）与阿拉伯文问号。
	questionMark = regexp.MustCompile(`[?\x{ff1f}\x{061f}]`)
	digit        = regexp.MustCompile(`\d`)
	hexLetter    = regexp.MustCompile(`[a-f]`)
	nonSpace     = regexp.MustCompile(`\S+`)
	leadEnd      = regexp.MustCompile(`\n\s*\n|\n\s*(?:[-*]|\d+[.)])\s`)
	drivePath    = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

func repliesWithOption(words string) bool {
	for _, m := range replyWith.FindAllStringSubmatch(words, -1) {
		if c := m[1]; c != strings.ToLower(c) || digit.MatchString(c) {
			return true
		}
	}
	return false
}

func hasProseChoices(words string) bool {
	for _, re := range proseChoices {
		if re.MatchString(words) {
			return true
		}
	}
	return repliesWithOption(words)
}

// endsWithQuestion 报告正文最后一个可见字符（去掉结尾的空白、引号与括号）是不是问号。
func endsWithQuestion(words string) bool {
	t := strings.TrimRightFunc(words, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(`"'”’)）*_`, r)
	})
	r, _ := utf8.DecodeLastRuneInString(t)
	return r == '?' || r == '\uff1f' || r == '\u061f'
}

type tickRun struct{ start, end, line int }

// withoutCode 剔除闭合的代码：一串反引号只遮住到下一串同样长度的反引号为止；一两个反引号（行内代码）必须在同一行，
// 三个以上（代码块）可以跨行。没有对应闭合的一串是普通文字。线性。
func withoutCode(text string) string {
	var runs []tickRun
	line := 0
	for i := 0; i < len(text); {
		if text[i] != '`' {
			if text[i] == '\n' {
				line++
			}
			i++
			continue
		}
		start := i
		for i < len(text) && text[i] == '`' {
			i++
		}
		runs = append(runs, tickRun{start, i, line})
	}
	closer := make([]int, len(runs))
	nextOfLength := map[int]int{}
	for k := len(runs) - 1; k >= 0; k-- {
		n := runs[k].end - runs[k].start
		if c, ok := nextOfLength[n]; ok {
			closer[k] = c
		} else {
			closer[k] = -1
		}
		nextOfLength[n] = k
	}
	var b strings.Builder
	at := 0
	for k, run := range runs {
		if run.start < at || closer[k] < 0 {
			continue
		}
		cl := runs[closer[k]]
		if run.end-run.start < 3 && cl.line != run.line {
			continue
		}
		b.WriteString(text[at:run.start])
		b.WriteByte(' ')
		at = cl.end
	}
	b.WriteString(text[at:])
	return b.String()
}

// withoutLinkTargets 剔除闭合的链接目标：`[label](target)` 显示为 `[label]`，要求 label 的 `[` 在同一行、target 里没有
// 空白、方括号或圆括号；其余都是普通文字。线性：target 的扫描在下一个 `]` 或 `(` 处停下，扫描不会重叠。
func withoutLinkTargets(text string) string {
	var b strings.Builder
	at := 0
	labelOpen := false
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\n':
			labelOpen = false
		case '[':
			labelOpen = true
		case ']':
			isLabel := labelOpen
			labelOpen = false
			if !isLabel || i+1 >= len(text) || text[i+1] != '(' {
				continue
			}
			end := i + 2
			for end < len(text) && !strings.ContainsRune(" \t\n\r\f\v()[]", rune(text[end])) {
				end++
			}
			if end < len(text) && text[end] == ')' {
				b.WriteString(text[at : i+1])
				at = end + 1
				i = end
			}
		}
	}
	b.WriteString(text[at:])
	return b.String()
}

// withoutURL 去掉一个词里的 URL（从协议名到词尾），保留它之前的文字和之后的标点。
func withoutURL(word string) string {
	slashes := strings.Index(word, "://")
	if slashes < 0 {
		return word
	}
	start := slashes
	for start > 0 && isSchemeByte(word[start-1]) {
		start--
	}
	end := len(word)
	for end > slashes {
		r, size := utf8.DecodeLastRuneInString(word[:end])
		if !strings.ContainsRune(".,;:!?\uff1f\u061f)", r) {
			break
		}
		end -= size
	}
	return word[:start] + " " + word[end:]
}

func isSchemeByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '.' || c == '-'
}

// prose 是读者看到的文字：闭合的代码、链接目标与 URL 都隐去，其余不动。
func prose(text string) string {
	return nonSpace.ReplaceAllStringFunc(withoutLinkTargets(withoutCode(truncRunes(text, adviceScanLimit))), withoutURL)
}

// isPath 报告一个词是不是路径（可带括号或引号）：Bot 指向了它，里面的 id 不算行话。
func isPath(token string) bool {
	bare := strings.TrimLeft(token, "([{<\"'\u201c\u2018`")
	return strings.HasPrefix(bare, "/") || strings.HasPrefix(bare, "~/") || strings.HasPrefix(bare, "./") ||
		strings.HasPrefix(bare, "../") || drivePath.MatchString(bare)
}

func hasHash(piece string) bool {
	for _, m := range hexRun.FindAllString(piece, -1) {
		if digit.MatchString(m) && hexLetter.MatchString(m) {
			return true
		}
	}
	return false
}

// hasJargon 报告是否有主人读不懂的东西：哈希、内部 id，或两处以上连在一起的词。
func hasJargon(words string) bool {
	fusedN := 0
	for _, token := range strings.Fields(words) {
		if isPath(token) {
			continue
		}
		if strings.Contains(token, "orca_session_id:") {
			return true
		}
		for _, raw := range pieceSplit.Split(token, -1) {
			piece := endMarks.ReplaceAllString(truncRunes(raw, advicePieceLimit), "")
			if utf8.RuneCountInString(piece) < 8 {
				continue
			}
			if internalID.MatchString(piece) || uuidRe.MatchString(piece) || hasHash(piece) {
				return true
			}
			if fused.MatchString(piece) {
				fusedN++
				if fusedN >= 2 {
					return true
				}
			}
		}
	}
	return false
}

// leadLength 是第一段的长度：到空行或第一个列表项为止。
func leadLength(text string) int {
	rest := strings.TrimLeftFunc(text, unicode.IsSpace)
	if loc := leadEnd.FindStringIndex(rest); loc != nil {
		return utf8.RuneCountInString(rest[:loc[0]])
	}
	return utf8.RuneCountInString(rest)
}

// truncRunes 截到前 n 个 rune。
func truncRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
