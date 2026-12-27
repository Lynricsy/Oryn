package redact

import (
	"encoding/json"
	"strings"
	"sync"
)

// Mask 是遮挡实时帧要用的几种做法；*Redactor 与公开分享的规则都实现它。同一套规则返回相等的值。
type Mask interface {
	// Raw 遮掉一段 JSON 里的密钥。
	Raw(json.RawMessage) json.RawMessage
	// Partial 返回还没写完的文本里现在可以放出的部分。
	Partial(string) string
	Stream() *Stream
}

// Raw 同 RawJSON，不报告有没有改动。
func (r *Redactor) Raw(p json.RawMessage) json.RawMessage {
	out, _ := r.RawJSON(p)
	return out
}

// Frames 按到达顺序遮挡一条线程的 omp 实时帧：增量文本跨帧拼着看，密钥从哪里切开都不会漏出半截。零值可用。
type Frames struct {
	// NeedStart 为真时，没见到 message_start 的增量不放出：重启后补来的帧可能从密钥中间开始。
	NeedStart bool

	mu sync.Mutex
	// cur 是当前在途消息开始时的规则。途中密钥变了，前后两段不能再按同一规则拼接：muted 之后本条消息的增量都不发，等
	// message_end 的完整内容。
	cur    Mask
	muted  bool
	blocks map[blockKey]*Stream
}

type blockKey struct {
	typ   string
	index int
}

// Delta 是 message_update 里关心的字段。
type Delta struct {
	Type      string `json:"type"`
	MessageID string `json:"messageId,omitempty"`
	Message   struct {
		Role string `json:"role"`
	} `json:"message"`
	Event struct {
		Type         string `json:"type"`
		ContentIndex int    `json:"contentIndex"`
		Delta        string `json:"delta"`
	} `json:"assistantMessageEvent"`
}

// IsDelta 报告这一帧是不是增量文本。
func (d *Delta) IsDelta() bool { return strings.HasSuffix(d.Event.Type, "_delta") }

// Mask 返回帧遮挡后的形态；ok=false 表示这次没有可以放出的内容。
func (s *Frames) Mask(m Mask, f json.RawMessage) (out json.RawMessage, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(f, &head) != nil {
		return nil, false
	}
	switch head.Type {
	case "message_start":
		s.cur, s.muted, s.blocks = m, false, nil
	case "message_end":
		s.cur, s.muted, s.blocks = m, false, nil
		if s.NeedStart {
			s.cur = nil
		}
	case "message_update":
		var d Delta
		if json.Unmarshal(f, &d) != nil {
			return nil, false
		}
		if s.cur == nil {
			s.cur, s.muted = m, s.NeedStart
		}
		s.muted = s.muted || s.cur != m
		key := blockKey{strings.TrimSuffix(d.Event.Type, "_delta"), d.Event.ContentIndex}
		if !d.IsDelta() {
			if t, start := strings.CutSuffix(d.Event.Type, "_start"); start {
				delete(s.blocks, blockKey{t, d.Event.ContentIndex})
			}
			break
		}
		if s.muted {
			return nil, false
		}
		st := s.blocks[key]
		if st == nil {
			if s.blocks == nil {
				s.blocks = map[blockKey]*Stream{}
			}
			st = m.Stream()
			s.blocks[key] = st
		}
		if d.Event.Delta = st.Write(d.Event.Delta); d.Event.Delta == "" {
			return nil, false
		}
		b, err := json.Marshal(d)
		return b, err == nil
	case "tool_execution_update":
		f = heldTail(m, f, "partialResult")
	case "tool_stream_update":
		f = heldTail(m, f, "update")
	}
	return m.Raw(f), true
}

// outputKeys 是运行中的工具结果里承载输出正文的字段：正文可能正好停在密钥中间，扣住没写完的词。
var outputKeys = map[string]bool{"text": true, "output": true, "stdout": true, "stderr": true}

func heldTail(m Mask, frame json.RawMessage, field string) json.RawMessage {
	var f map[string]json.RawMessage
	if json.Unmarshal(frame, &f) != nil {
		return frame
	}
	v, err := decodeJSON(f[field])
	if err != nil {
		return frame
	}
	var walk func(v any, output bool) any
	walk = func(v any, output bool) any {
		switch t := v.(type) {
		case string:
			if output {
				return m.Partial(t)
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i], false)
			}
		case map[string]any:
			for k := range t {
				t[k] = walk(t[k], outputKeys[k])
			}
		}
		return v
	}
	held, err := json.Marshal(walk(v, outputKeys[field]))
	if err != nil {
		return frame
	}
	f[field] = held
	if b, err := json.Marshal(f); err == nil {
		return b
	}
	return frame
}
