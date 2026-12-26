package transcript

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf16"
)

// ToolReviseAnswer 是 orb 扩展的「修订答复」工具（internal/orbdrt/assets/oryn-orb.ts）：agent 就地修改这一轮里自己说过的话。
// 从改到的第一段起，之后的几段都并进新的一版。原消息不改写，新版本在工具结果的 details.revision 里。
const ToolReviseAnswer = "revise_answer"

// revision 是 details.revision。一段的正文是那条消息全部 text 块以 "\n" 连接的结果，几段之间隔 answerSep；偏移按 UTF-16 单元算
// （与 JavaScript 字符串相同）。
type revision struct {
	V int `json:"v"`
	// Target、Answer 是从哪一段改起：那条消息的条目 id，与它是这一轮里第几段说完的答复（从 0 起，含已并掉的）。
	Target  string `json:"target"`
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
	if r.V != 1 || r.Answer == nil || strings.TrimSpace(r.Text) == "" {
		return
	}
	// 落盘的条目按 id 找：读取方可能不是从这一轮的开头读起的。agent_end 里的消息没有 id
	at := *r.Answer
	if len(t.answers) > 0 && t.answers[0].EntryID != "" {
		at = slices.IndexFunc(t.answers, func(a Answer) bool { return a.EntryID == r.Target })
	}
	if at < 0 || at >= len(t.answers) || t.answers[at].Absorbed || r.Version != t.answers[at].Version+1 {
		return
	}
	later := t.answers[at+1:]
	switch r.Kind {
	case "edits":
		prev := t.answers[at].Text
		for _, a := range later {
			if !a.Absorbed {
				prev += answerSep + a.Text
			}
		}
		if text, ok := r.apply(prev); !ok || text != r.Text {
			return
		}
	case "full":
	default:
		return
	}
	for i := range later {
		if a := &later[i]; !a.Absorbed {
			t.answers[at].Merged = append(append(t.answers[at].Merged, a.Seq), a.Merged...)
			a.Absorbed = true
		}
	}
	t.answers[at].Text, t.answers[at].Version = r.Text, r.Version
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

// Revised 是一条分支上修订过的答复当前的正文，按那条消息的 seq；已并进前面那段的是空串。
type Revised map[int64]string

// Apply 把条目 e 的正文换成当前的一版；没修订过的原样返回。mask 不为空时正文先经它遮挡。
func (r Revised) Apply(e Entry, mask func(string) string) Entry {
	text, ok := r[e.Seq]
	if !ok {
		return e
	}
	var p, m map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &p) != nil || json.Unmarshal(p["message"], &m) != nil {
		return e
	}
	if mask != nil {
		text = mask(text)
	}
	var bs []json.RawMessage
	if json.Unmarshal(m["content"], &bs) != nil {
		m["content"] = marshalNoEscape(text)
	} else {
		bs = slices.DeleteFunc(bs, func(b json.RawMessage) bool {
			var h block
			return json.Unmarshal(b, &h) == nil && h.Type == "text"
		})
		if text != "" {
			bs = append(bs, marshalNoEscape(map[string]string{"type": "text", "text": text}))
		}
		m["content"] = marshalNoEscape(bs)
	}
	p["message"] = marshalNoEscape(m)
	e.Payload = marshalNoEscape(p)
	return e
}
