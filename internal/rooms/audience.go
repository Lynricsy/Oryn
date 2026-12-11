// Package rooms 是 M46 群聊房间：主人与 2-6 个 Bot 在同一个房间里当面讨论与分工。
package rooms

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Member 是计算受众所需的房间成员：Bot id 与显示名。
type Member struct {
	BotID string
	Name  string
}

// AudienceKind 是一行的受众类别。
type AudienceKind string

const (
	// AudienceEveryone：`@所有人` / `@everyone` / `@all`，唤醒全部非作者成员。
	AudienceEveryone AudienceKind = "everyone"
	// AudienceNamed：点名了至少一个非作者成员（`@名字`、回复其帖、Bot 行里的裸全名）。
	AudienceNamed AudienceKind = "named"
	// AudienceOpen：没有点名任何人，由判官挑应答者。
	AudienceOpen AudienceKind = "open"
)

// Audience 是一行的受众。Named 只在 Kind 为 AudienceNamed 时非空：去重、按成员顺序、不含作者。
type Audience struct {
	Kind  AudienceKind `json:"kind"`
	Named []string     `json:"named,omitempty"`
}

// everyoneWords 是指向全体的 `@` 词（小写）。
var everyoneWords = []string{"所有人", "everyone", "all"}

// genericWords 是名字里太常见、不当别名的词（小写）。
var genericWords = map[string]bool{
	"bot": true, "the": true, "agent": true, "assistant": true, "helper": true, "ai": true, "助手": true, "机器人": true,
}

// Aliases 返回 `@` 能指向的别名表（小写别名 → Bot id）：每个成员的全名与去空格全名，以及只属于一个成员的词
// （名字按空白与标点切开，至少 2 个字符、不在通用词表里）。几个成员共有的词不指向任何人；全名优先于别人的词，
// 两个成员全名相同时该全名也不指向任何人。中文名没有空格，只有全名。
func Aliases(members []Member) map[string]string {
	full := map[string][]string{}
	words := map[string][]string{}
	add := func(m map[string][]string, alias, botID string) {
		if !slices.Contains(m[alias], botID) {
			m[alias] = append(m[alias], botID)
		}
	}
	for _, m := range members {
		name := normName(m.Name)
		if name == "" {
			continue
		}
		add(full, name, m.BotID)
		add(full, strings.ReplaceAll(name, " ", ""), m.BotID)
		for _, w := range strings.FieldsFunc(name, isNameSep) {
			if utf8.RuneCountInString(w) >= 2 && !genericWords[w] {
				add(words, w, m.BotID)
			}
		}
	}
	out := make(map[string]string, len(full)+len(words))
	for w, ids := range words {
		if len(ids) == 1 {
			out[w] = ids[0]
		}
	}
	for a, ids := range full {
		if len(ids) == 1 {
			out[a] = ids[0]
		} else {
			delete(out, a)
		}
	}
	return out
}

// Parse 计算一行的受众。text 是正文，authorBotID 是发帖的 Bot（主人与系统行为空），ownerLine 表示主人的行，
// replyToBotID 是被回复的帖的作者 Bot（不是回复或回复的不是 Bot 时为空）。
//
// 规则：`@所有人` / `@everyone` / `@all` → 全体；`@别名`（`@` 前不能是字母、数字或路径 / 邮箱字符，
// 别名不区分大小写、取最长匹配，英文别名后须是词边界，中文别名后可以紧跟文字）与回复某成员 → 点名；
// Bot 的行另认裸全名（至少 2 个字、不在 URL / 邮箱 / 路径里，英文须在词边界上）；主人的行只认 `@` 与回复。
// 作者从点名里去掉；什么都没点到时为 open。Markdown 代码（围栏代码块、行内代码，见 maskCode）里的内容不算点名。
func Parse(text, authorBotID string, ownerLine bool, replyToBotID string, members []Member) Audience {
	text = maskCode(text)
	aliases := Aliases(members)
	named := map[string]bool{}
	everyone := false

	for i := 0; i < len(text); i++ {
		if text[i] != '@' || !mentionStart(text, i) {
			continue
		}
		rest := text[i+1:]
		best, bestID, bestAll := 0, "", false
		for _, w := range everyoneWords {
			if n, ok := matchAlias(rest, w); ok && n > best {
				best, bestID, bestAll = n, "", true
			}
		}
		for a, id := range aliases {
			if n, ok := matchAlias(rest, a); ok && n > best {
				best, bestID, bestAll = n, id, false
			}
		}
		switch {
		case bestAll:
			everyone = true
		case bestID != "":
			named[bestID] = true
		}
		i += best
	}

	if replyToBotID != "" {
		named[replyToBotID] = true
	}
	if !ownerLine {
		for _, m := range members {
			if !named[m.BotID] && bareName(text, normName(m.Name)) {
				named[m.BotID] = true
			}
		}
	}

	if everyone {
		return Audience{Kind: AudienceEveryone}
	}
	var out []string
	for _, m := range members {
		if named[m.BotID] && m.BotID != authorBotID && !slices.Contains(out, m.BotID) {
			out = append(out, m.BotID)
		}
	}
	if len(out) == 0 {
		return Audience{Kind: AudienceOpen}
	}
	return Audience{Kind: AudienceNamed, Named: out}
}

// normName 把名字规整为小写、空白折叠为单个空格、去掉首尾空白。
func normName(s string) string {
	return strings.Join(strings.Fields(strings.Map(unicode.ToLower, s)), " ")
}

// isNameSep 报告 r 是否切分名字里的词：空白与标点、符号。
func isNameSep(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
}

// isCJK 报告 r 是否是中日韩文字（它们之间没有空格，不按词边界处理）。
func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// isWord 报告 r 是否是构成英文词的字符（字母、数字、下划线，中日韩文字除外）。
func isWord(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') && !isCJK(r)
}

// pathRunes 紧挨着出现时说明处在路径、邮箱、URL 或标识符里。
const pathRunes = `/\@.:~#=&%-`

// mentionStart 报告 text[i] 处的 `@` 能开始一个点名：位于开头，或前一个字符既不是英文词字符、也不是路径 / 邮箱字符。
func mentionStart(text string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:i])
	return !isWord(r) && !strings.ContainsRune(pathRunes, r)
}

// matchAlias 报告 s 是否以别名 a（已小写）开头（不区分大小写，别名里的空格匹配任一空白字符），返回匹配的字节数。
// a 以英文词字符结尾时，后面必须是词边界；以中文结尾时后面可以紧跟文字。
func matchAlias(s, a string) (int, bool) {
	n := 0
	var last rune
	for _, ar := range a {
		r, size := utf8.DecodeRuneInString(s[n:])
		if size == 0 {
			return 0, false
		}
		if ar == ' ' {
			if !unicode.IsSpace(r) {
				return 0, false
			}
		} else if unicode.ToLower(r) != ar {
			return 0, false
		}
		n += size
		last = ar
	}
	if n == 0 {
		return 0, false
	}
	if isWord(last) {
		if r, _ := utf8.DecodeRuneInString(s[n:]); isWord(r) {
			return 0, false
		}
	}
	return n, true
}

// bareName 报告 Bot 行 text 里是否出现了裸全名 name（已规整）：至少 2 个字；不区分大小写；
// 英文的首尾须在词边界上；紧挨着路径 / 邮箱字符或所在片段是 URL 时不算。
func bareName(text, name string) bool {
	if utf8.RuneCountInString(name) < 2 {
		return false
	}
	first, _ := utf8.DecodeRuneInString(name)
	for i := 0; i < len(text); {
		n, ok := matchAlias(text[i:], name)
		if !ok {
			_, size := utf8.DecodeRuneInString(text[i:])
			i += size
			continue
		}
		if bareOK(text, i, i+n, first) {
			return true
		}
		i += n
	}
	return false
}

// bareOK 检查 text[start:end] 处的裸名：前面是词边界、不挨着路径 / 邮箱字符，不在 URL 片段里。
func bareOK(text string, start, end int, first rune) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(text[:start])
		if strings.ContainsRune(pathRunes, prev) || (isWord(first) && isWord(prev)) {
			return false
		}
	}
	if next, size := utf8.DecodeRuneInString(text[end:]); size > 0 {
		switch next {
		case '/', '\\', '@':
			return false
		case '.', ':':
			// `bob.com`、`bob.go`、`bob:8080`：后面紧跟词字符时是域名、文件名或主机
			if r, _ := utf8.DecodeRuneInString(text[end+size:]); isWord(r) || isCJK(r) {
				return false
			}
		}
	}
	tok := token(text, start, end)
	return !strings.Contains(tok, "://") && !strings.HasPrefix(strings.ToLower(tok), "www.")
}

// token 返回 text[start:end] 所在的片段：向两侧延伸到空白或中文标点为止。
func token(text string, start, end int) string {
	sep := func(r rune) bool { return unicode.IsSpace(r) || (unicode.IsPunct(r) && r > 0x2000) }
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:start])
		if sep(r) {
			break
		}
		start -= size
	}
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if sep(r) {
			break
		}
		end += size
	}
	return text[start:end]
}
