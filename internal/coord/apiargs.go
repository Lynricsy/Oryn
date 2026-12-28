package coord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// apiArgLong 是一项参数直接列在卡面上的字数上限；更长或有多行的放进「内容」。
const apiArgLong = 200

var apiArgIndex = func() map[string]int {
	m := make(map[string]int, len(apiArgNames))
	for i, n := range apiArgNames {
		m[n.key] = i
	}
	return m
}()

// apiArgKey 找参数在 apiArgNames 里的位置，没有时为 -1。
func apiArgKey(parent, name string) int {
	if i, ok := apiArgIndex[parent+"."+name]; ok {
		return i
	}
	if i, ok := apiArgIndex[name]; ok {
		return i
	}
	return -1
}

type apiArgWriter struct {
	s   *Service
	ctx context.Context
	en  bool
}

func (w apiArgWriter) pick(zh, en string) string {
	if w.en {
		return en
	}
	return zh
}

// rows 把打码后的参数（shownArgs 的 JSON）写成「名字 → 值」，skip 里的不列。
func (w apiArgWriter) rows(shown string, skip map[string]bool) []confirmFact {
	dec := json.NewDecoder(strings.NewReader(shown))
	dec.UseNumber()
	var v any
	if shown == "" || dec.Decode(&v) != nil {
		return nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return []confirmFact{{Key: w.pick("内容", "Content"), Value: w.value("", "content", v)}}
	}
	if body, ok := obj["body"].(map[string]any); ok { // 查询参数与请求体的字段不重名，合成一层
		delete(obj, "body")
		for k, v := range body {
			obj[k] = v
		}
	}
	return w.object("", "", obj, skip)
}

func (w apiArgWriter) object(prefix, parent string, obj map[string]any, skip map[string]bool) []confirmFact {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if !apiArgQuiet[k] && !skip[k] {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		if d := apiArgKey(parent, a) - apiArgKey(parent, b); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	var out []confirmFact
	var other []string
	for _, k := range keys {
		i := apiArgKey(parent, k)
		if i < 0 {
			other = append(other, w.value(parent, k, obj[k]))
			continue
		}
		label := prefix + w.pick(apiArgNames[i].zh, apiArgNames[i].en)
		if sub, ok := obj[k].(map[string]any); ok && len(sub) > 0 && k != "model" && k != "mcpTools" {
			out = append(out, w.object(label+" · ", k, sub, nil)...)
			continue
		}
		out = append(out, confirmFact{Key: label, Value: w.value(parent, k, obj[k])})
	}
	if len(other) > 0 {
		out = append(out, confirmFact{Key: prefix + w.pick("其他设置", "Other settings"), Value: strings.Join(other, "\n")})
	}
	return out
}

var redactedBytes = regexp.MustCompile(`^<(\d+) bytes>$`)

func (w apiArgWriter) value(parent, name string, v any) string {
	switch t := v.(type) {
	case nil:
		return w.pick("无", "None")
	case bool:
		if t {
			return w.pick("是", "Yes")
		}
		return w.pick("否", "No")
	case json.Number:
		if n, err := t.Int64(); err == nil && name == "mode" { // 文件权限
			return strconv.FormatInt(n, 8)
		}
		return t.String()
	case string:
		if t == "" {
			return w.pick("清空", "Cleared")
		}
		if t == redactedMark {
			return w.pick("已隐藏", "Hidden")
		}
		if m := redactedBytes.FindStringSubmatch(t); m != nil {
			return m[1] + w.pick(" 字节", " bytes")
		}
		if n, ok := apiArgValues[name+"="+t]; ok {
			return w.pick(n[0], n[1])
		}
		if kind := apiArgObjects[name]; kind != "" && parent != "model" {
			if n := w.s.apiObjectName(w.ctx, kind, t, ""); n != "" {
				return n
			}
		}
		return t
	case []any:
		if len(t) == 0 {
			return w.pick("无", "None")
		}
		sep, parts := w.pick("、", ", "), make([]string, len(t))
		for i, it := range t {
			if _, ok := it.(map[string]any); ok {
				sep = "\n"
			}
			parts[i] = w.value(parent, name, it)
		}
		return strings.Join(parts, sep)
	case map[string]any:
		if p, id := t["provider"], t["id"]; (name == "model" || name == "models") && p != nil && id != nil {
			return fmt.Sprint(p, "/", id)
		}
		if len(t) == 0 {
			return w.pick("无", "None")
		}
		var parts []string
		if name == "mcpTools" { // 键是服务器名
			for _, k := range sortedKeys(t) {
				parts = append(parts, k+w.pick("：", ": ")+w.value(name, "", t[k]))
			}
			return strings.Join(parts, "\n")
		}
		for _, f := range w.object("", name, t, nil) {
			parts = append(parts, f.Key+" "+f.Value)
		}
		return strings.Join(parts, w.pick("，", ", "))
	}
	return fmt.Sprint(v)
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// splitArgs 把参数分成直接列的与太长、要放进「内容」的（写成一段文字）。
func splitArgs(rows []confirmFact, en bool) (short []confirmFact, long string) {
	var b strings.Builder
	for _, f := range rows {
		if !strings.Contains(f.Value, "\n") && utf8.RuneCountInString(f.Value) <= apiArgLong {
			short = append(short, f)
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(argLine(f, en, "\n"))
	}
	return short, b.String()
}

func argLine(f confirmFact, en bool, sep string) string {
	if en {
		return f.Key + ":" + sep + f.Value
	}
	return f.Key + "：" + strings.TrimPrefix(sep, " ") + f.Value
}

// rawRequest 是「详情」里的原始请求：地址，空一行，加打码后的全部参数 JSON。网页按这段 JSON 的长短决定要不要先看全文才能批。
func rawRequest(method, path, args string) string {
	s := method + " " + path
	var buf bytes.Buffer
	if args != "" && args != "{}" && json.Indent(&buf, []byte(args), "", "  ") == nil {
		s += "\n\n" + buf.String()
	}
	return truncRunes(s, confirmParamsMax)
}
