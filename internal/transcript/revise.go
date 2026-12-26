package transcript

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf16"
)

// ToolReviseAnswer 是 orb 扩展的「修订答复」工具（internal/orbdrt/assets/oryn-orb.ts）：agent 就地修改这一轮里自己说完的一段答复。
// 原消息不改写，新版本在工具结果的 details.revision 里。
const ToolReviseAnswer = "revise_answer"

// revision 是 details.revision。正文是那条消息全部 text 块以 "\n" 连接的结果；偏移按 UTF-16 单元算（与 JavaScript 字符串相同）。
type revision struct {
	V int `json:"v"`
	// Answer 是这一轮里第几段说完的答复（从 0 起，含已并掉的）。
	Answer  *int   `json:"answer"`
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	Edits   []struct {
		Start *int    `json:"start"`
		Old   string  `json:"old"`
		New   *string `json:"new"`
	} `json:"edits"`
	Text string `json:"text"`
}

// revise 套用一次修订。只认这一轮里的答复、紧接着的版本，且从上一版按 edits 重算的结果要与存下的正文相同；对不上就当没有这次修订。
func (t *AnswerTracker) revise(msg json.RawMessage) {
	var m struct {
		Details struct {
			Revision revision `json:"revision"`
		} `json:"details"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return
	}
	r := m.Details.Revision
	if r.V != 1 || r.Answer == nil || *r.Answer < 0 || *r.Answer >= len(t.answers) || strings.TrimSpace(r.Text) == "" {
		return
	}
	a := &t.answers[*r.Answer]
	if a.Absorbed || r.Version != a.Version+1 {
		return
	}
	switch r.Kind {
	case "edits":
		if text, ok := r.apply(a.Text); !ok || text != r.Text {
			return
		}
	case "full": // 整篇重写把之后的补充一并写进来了
		for i := *r.Answer + 1; i < len(t.answers) && t.answers[i].Supplement; i++ {
			t.answers[i].Absorbed = true
		}
	default:
		return
	}
	a.Text, a.Version = r.Text, r.Version
	// 改完就是说完了：顾问再提意见，之后的答复仍是补充
	t.rested, t.advised, t.failed = true, false, false
}

// apply 把 edits 落到 prev 上；有一处对不上，或没按位置排好，就是假。
func (r revision) apply(prev string) (string, bool) {
	if len(r.Edits) == 0 {
		return "", false
	}
	units := utf16.Encode([]rune(prev))
	out := make([]uint16, 0, len(units))
	from := 0
	for _, e := range r.Edits {
		old := utf16.Encode([]rune(e.Old))
		if len(old) == 0 || e.New == nil || e.Start == nil || *e.Start < from || *e.Start > len(units)-len(old) ||
			!slices.Equal(units[*e.Start:*e.Start+len(old)], old) {
			return "", false
		}
		out = append(append(out, units[from:*e.Start]...), utf16.Encode([]rune(*e.New))...)
		from = *e.Start + len(old)
	}
	return string(utf16.Decode(append(out, units[from:]...))), true
}
