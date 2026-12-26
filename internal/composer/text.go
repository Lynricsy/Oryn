package composer

// text.go：归一化键、相似度、助手口吻判定与「这条消息能不能学」的过滤（纯函数）。

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

// MaxTextRunes 是习惯的长度上限（字符）：只学短句。
const MaxTextRunes = 120

// edgeTrim 是归一化键首尾要去掉的引号与标点（空白另由 strings.Fields 处理）。
func edgeTrim(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.Is(unicode.Pi, r) || unicode.Is(unicode.Pf, r) ||
		strings.ContainsRune("`~～…", r)
}

// Key 是去重与计数用的归一化键：NFKC、小写、空白折叠成一个空格、去掉首尾的引号与标点。全是标点时为空串。
func Key(text string) string {
	s := strings.ToLower(norm.NFKC.String(text))
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimFunc(s, edgeTrim)
}

// bigrams 是键去掉空白后的字符二元组集合；不足两个字符时是单字符集合。
func bigrams(key string) map[string]struct{} {
	rs := []rune(strings.Join(strings.Fields(key), ""))
	out := map[string]struct{}{}
	if len(rs) < 2 {
		for _, r := range rs {
			out[string(r)] = struct{}{}
		}
		return out
	}
	for i := 0; i+1 < len(rs); i++ {
		out[string(rs[i:i+2])] = struct{}{}
	}
	return out
}

// Similarity 是两段文本归一化键的字符二元组 Dice 系数（0..1）；键相同为 1，任一为空为 0。
func Similarity(a, b string) float64 {
	return keySimilarity(Key(a), Key(b))
}

func keySimilarity(ka, kb string) float64 {
	if ka == "" || kb == "" {
		return 0
	}
	if ka == kb {
		return 1
	}
	A, B := bigrams(ka), bigrams(kb)
	both := 0
	for g := range A {
		if _, ok := B[g]; ok {
			both++
		}
	}
	return 2 * float64(both) / float64(len(A)+len(B))
}

// offerPrefixes 是助手口吻的开头（小写，参照 RokBot suggestion-voice）：主人不会这样跟 Bot 说话，学到了也不该补给主人。
var offerPrefixes = []string{
	"要不要我", "需不需要我", "需要我", "我可以帮你", "我可以为你", "我来帮你", "我帮你", "让我来",
	"would you like me", "shall i", "do you want me", "let me", "i can help you", "i'll help you", "i will help you",
}

// offerExceptions 是以助手口吻前缀开头、其实是主人在提要求的说法。
var offerExceptions = []string{"let me know"}

// leadingNoise 是判定口吻前要去掉的开头空白、引号与标点。
var leadingNoise = regexp.MustCompile(`^[\s"'“”‘’` + "`" + `「」『』（）()【】\[\]<>《》.,，。、!！?？:：;；~～…\-—*_#>]+`)

// IsAssistantOffer 报告 text 是不是助手主动提出帮忙的口吻（「要不要我…」「Would you like me…」）；
// 「let me know …」是主人在要求，不算。拉丁前缀要落在词边界上（「let men」不是「let me」）。
func IsAssistantOffer(text string) bool {
	s := strings.ToLower(norm.NFKC.String(text))
	s = strings.NewReplacer("’", "'", "‘", "'").Replace(s)
	s = strings.Join(strings.Fields(leadingNoise.ReplaceAllString(s, "")), " ")
	if s == "" {
		return false
	}
	for _, p := range offerExceptions {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	for _, p := range offerPrefixes {
		if !strings.HasPrefix(s, p) {
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(p)
		next, _ := utf8.DecodeRuneInString(s[len(p):])
		if isLatinLetter(last) && isLatinLetter(next) {
			continue
		}
		return true
	}
	return false
}

func isLatinLetter(r rune) bool { return r < utf8.RuneSelf && unicode.IsLetter(r) }

// replyPrefix 是一行式的回复前缀（「[In reply to …]」「[回复 …]」）。
var replyPrefix = regexp.MustCompile(`(?i)^\s*\[(?:in reply to|replying to|reply to|回复)[^\]\n]*\]\s*`)

// quoteLine 是 Markdown 引用行（至多 3 个空格缩进后跟 `>`）：Web 的「引用回复」把被引用的原文以引用块放在正文最前
// （web/src/lib/quote.ts 的 composeQuoted）。
var quoteLine = regexp.MustCompile(`^ {0,3}>`)

// refToken 是输入框 `#` 菜单插入的 issue / PR 引用（`issue://…`、`pr://…`）。
var refToken = regexp.MustCompile(`(?i)\b(?:issue|pr)://`)

// stripReply 去掉开头的引用前缀：一行式的回复前缀，以及开头连续的 Markdown 引用行与其后的空行。
func stripReply(text string) string {
	text = replyPrefix.ReplaceAllString(strings.ReplaceAll(text, "\r\n", "\n"), "")
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) && quoteLine.MatchString(lines[i]) {
		i++
	}
	if i == 0 {
		return text
	}
	return strings.Join(lines[i:], "\n")
}

// Learnable 判定一条主人发出的 user 消息能不能学成习惯，能学时返回要存的原文（去掉引用前缀、空白折叠成一个空格）。
// 不学：控制面代发（`transcript.IsAutomatedUserText`）、带内联图片或附件 / 改稿 / 选中元素等控制面块、带 `#` 引用
// （issue / PR）或正文里还有引用块、超过 MaxTextRunes、助手口吻、归一化后为空。已知密钥另由服务在入库前判定。
func Learnable(text string, images int) (string, bool) {
	if images > 0 || transcript.IsAutomatedUserText(text) {
		return "", false
	}
	if strings.Contains(text, "<oryn-") || strings.Contains(text, "oryn-data-") {
		return "", false
	}
	body := stripReply(text)
	for line := range strings.SplitSeq(body, "\n") {
		if quoteLine.MatchString(line) {
			return "", false
		}
	}
	if refToken.MatchString(body) {
		return "", false
	}
	clean := strings.Join(strings.Fields(body), " ")
	if clean == "" || utf8.RuneCountInString(clean) > MaxTextRunes {
		return "", false
	}
	if IsAssistantOffer(clean) || Key(clean) == "" {
		return "", false
	}
	return clean, true
}
