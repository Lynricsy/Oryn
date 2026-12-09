package conv

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// wordJoiner 是插在 `/` 后面的 U+2060：agy 按空白切词，`/<命令名>` 成词时当作斜杠命令展开；插一个 U+2060 后不再成词，模型读到的字不变。
const wordJoiner = "\u2060"

// DefaultSlashCommands 是新会话的 available_commands_update 列出的命令（Magpie cloak.mjs 的 DEFAULT_SLASH_COMMANDS，
// 2026-11-26/27 实测）；会话自己报的命令追加在它们之上。
var DefaultSlashCommands = []string{
	"goal", "compact", "schedule", "browser", "plan", "grill-me", "teamwork", "learn", "boost",
	"agy-customizations", "antigravity-guide", "run-workflow", "swarm",
}

// Slash 消解与还原斜杠命令。agy 按 Go 的 unicode.IsSpace 切词，词恰好是 `/` 加某个命令名（区分大小写）就展开这个命令；
// 系统提示词、技能列表、重放的回答或工具结果里提到的命令会被当成用户在执行它（Magpie 的实测）。nil 的 *Slash 不做任何事。
type Slash struct {
	names map[string]bool
}

// NewSlash 返回命令集合 = 内置默认表 + commands（含空白的名字忽略）。
func NewSlash(commands []string) *Slash {
	s := &Slash{names: make(map[string]bool, len(DefaultSlashCommands)+len(commands))}
	for _, set := range [][]string{DefaultSlashCommands, commands} {
		for _, c := range set {
			if c != "" && strings.IndexFunc(c, unicode.IsSpace) < 0 {
				s.names[c] = true
			}
		}
	}
	return s
}

// Defuse 在每个空白分隔、恰好是 `/<命令名>` 的词的 `/` 后插入 U+2060。
func (s *Slash) Defuse(text string) string {
	if s == nil || !strings.Contains(text, "/") {
		return text
	}
	return s.rewrite(text, false)
}

// Restore 去掉 Defuse 插入的 U+2060（只认 `/` + U+2060 + 命令名 成词的地方）。
func (s *Slash) Restore(text string) string {
	if s == nil || !strings.Contains(text, wordJoiner) {
		return text
	}
	return s.rewrite(text, true)
}

// rewrite 逐词扫描：词的边界是串首尾与 unicode.IsSpace 的字符。
func (s *Slash) rewrite(text string, restore bool) string {
	var b strings.Builder
	changed := false
	start := 0 // 当前词的起点
	flush := func(end int) {
		word := text[start:end]
		if out, ok := s.word(word, restore); ok {
			if !changed {
				b.Grow(len(text) + 8)
				b.WriteString(text[:start])
				changed = true
			}
			b.WriteString(out)
		} else if changed {
			b.WriteString(word)
		}
	}
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			flush(i)
			if changed {
				b.WriteString(text[i : i+n])
			}
			start = i + n
		}
		i += n
	}
	flush(len(text))
	if !changed {
		return text
	}
	return b.String()
}

// word 处理一个词；ok 为真时返回改写后的词。
func (s *Slash) word(w string, restore bool) (string, bool) {
	name, ok := strings.CutPrefix(w, "/")
	if !ok {
		return "", false
	}
	if restore {
		name, ok = strings.CutPrefix(name, wordJoiner)
		if !ok || !s.names[name] {
			return "", false
		}
		return "/" + name, true
	}
	if !s.names[name] {
		return "", false
	}
	return "/" + wordJoiner + name, true
}

// RestoreJSON 还原工具参数（JSON 文本）里每个字符串值中的 U+2060（不论它在 JSON 里是原字符还是 \u2060 转义）。
// 只重写改动了的字符串，其余字节原样保留；对象键不动。不是合法 JSON 时按普通文本还原。
func (s *Slash) RestoreJSON(raw string) string {
	if s == nil || (!strings.Contains(raw, wordJoiner) && !strings.Contains(strings.ToLower(raw), `\u2060`)) {
		return raw
	}
	if !json.Valid([]byte(raw)) {
		return s.Restore(raw)
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] != '"' {
			continue
		}
		end := stringEnd(raw, i)
		tok := raw[i : end+1]
		i = end
		if isKey(raw, end+1) {
			continue
		}
		var v string
		if json.Unmarshal([]byte(tok), &v) != nil {
			continue
		}
		out := s.Restore(v)
		if out == v {
			continue
		}
		b.WriteString(raw[last : end+1-len(tok)])
		writeJSONString(&b, out)
		last = end + 1
	}
	if last == 0 {
		return raw
	}
	b.WriteString(raw[last:])
	return b.String()
}

// stringEnd 返回从 raw[i]（开引号）起的 JSON 字符串的闭引号下标。调用方已保证 raw 是合法 JSON。
func stringEnd(raw string, i int) int {
	for j := i + 1; j < len(raw); j++ {
		switch raw[j] {
		case '\\':
			j++
		case '"':
			return j
		}
	}
	return len(raw) - 1
}

// isKey 报告下标 j 起（跳过空白）是不是冒号，即刚结束的字符串是对象键。
func isKey(raw string, j int) bool {
	for ; j < len(raw); j++ {
		switch raw[j] {
		case ' ', '\t', '\n', '\r':
			continue
		case ':':
			return true
		}
		return false
	}
	return false
}
