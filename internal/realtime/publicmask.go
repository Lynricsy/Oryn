package realtime

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// PublicMask 遮掉公开内容里的密钥（internal/share 实现）。同一分享、同一密钥集合返回相等的值。
type PublicMask interface {
	// Raw 遮掉一段 JSON 里的密钥。
	Raw(json.RawMessage) json.RawMessage
	Text(string) string
	// Partial 返回还没写完的文本里现在可以公开的部分。
	Partial(string) string
	Stream() *redact.Stream
}

// pubShare 是一个分享在某线程上的公开视图，由看着它的全部匿名连接共用：同一帧、同一批条目只遮挡、编码一次。
type pubShare struct {
	id     string
	mask   func() (PublicMask, error)
	filter func(PublicMask, threads.Entry) (threads.Entry, bool)

	mu sync.Mutex
	// cur 是当前在途消息开始时的规则。途中密钥变了，前后两段不能再按同一规则拼接：muted 之后本条消息的增量都不发，等
	// message_end 的完整内容。
	cur    PublicMask
	muted  bool
	blocks map[blockKey]*redact.Stream
}

type blockKey struct {
	typ   string
	index int
}

// deltaEvent 是 message_update 里关心的字段。
type deltaEvent struct {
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

func (d *deltaEvent) isDelta() bool { return strings.HasSuffix(d.Event.Type, "_delta") }

// frame 返回一个已过 publicFrame 的帧遮挡后的形态；ok=false 表示这次没有可以公开的内容。
func (s *pubShare) frame(f json.RawMessage) (out json.RawMessage, ok bool, err error) {
	m, err := s.mask()
	if err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(f, &head) != nil {
		return nil, false, nil
	}
	switch head.Type {
	case "message_start", "message_end":
		s.cur, s.muted, s.blocks = m, false, nil
	case "message_update":
		var d deltaEvent
		if json.Unmarshal(f, &d) != nil {
			return nil, false, nil
		}
		if s.cur == nil {
			s.cur = m
		}
		s.muted = s.muted || s.cur != m
		key := blockKey{strings.TrimSuffix(d.Event.Type, "_delta"), d.Event.ContentIndex}
		if !d.isDelta() {
			if t, start := strings.CutSuffix(d.Event.Type, "_start"); start {
				delete(s.blocks, blockKey{t, d.Event.ContentIndex})
			}
			break
		}
		if s.muted {
			return nil, false, nil
		}
		st := s.blocks[key]
		if st == nil {
			if s.blocks == nil {
				s.blocks = map[blockKey]*redact.Stream{}
			}
			st = m.Stream()
			s.blocks[key] = st
		}
		if d.Event.Delta = st.Write(d.Event.Delta); d.Event.Delta == "" {
			return nil, false, nil
		}
		b := marshal(d)
		return b, b != nil, nil
	case "tool_execution_update":
		f = heldTail(m, f, "partialResult")
	case "tool_stream_update":
		f = heldTail(m, f, "update")
	}
	return m.Raw(f), true, nil
}

// live 返回新连接的在途帧：相邻的增量先并成一段再遮挡。不改动 s 自己的流状态（s 是共用的那份时已经处理过这些帧）。
func (s *pubShare) live(frames []json.RawMessage) ([]json.RawMessage, *pubShare, error) {
	own := &pubShare{id: s.id, mask: s.mask, filter: s.filter}
	out := make([]json.RawMessage, 0, len(frames))
	push := func(f json.RawMessage) error {
		pf, ok, err := own.frame(f)
		if ok {
			out = append(out, pf)
		}
		return err
	}
	var held *deltaEvent
	var text strings.Builder
	flush := func() error {
		if held == nil {
			return nil
		}
		held.Event.Delta = text.String()
		b := marshal(held)
		held = nil
		text.Reset()
		return push(b)
	}
	for _, f := range publicLive(frames) {
		var d deltaEvent
		if json.Unmarshal(f, &d) == nil && d.Type == "message_update" && d.isDelta() {
			if held == nil || held.Event.Type != d.Event.Type || held.Event.ContentIndex != d.Event.ContentIndex {
				if err := flush(); err != nil {
					return nil, nil, err
				}
				held = &d
			}
			text.WriteString(d.Event.Delta)
			continue
		}
		if err := flush(); err != nil {
			return nil, nil, err
		}
		if err := push(f); err != nil {
			return nil, nil, err
		}
	}
	if err := flush(); err != nil {
		return nil, nil, err
	}
	return out, own, nil
}

// outputKeys 是运行中的工具结果里承载输出正文的字段：正文可能正好停在密钥中间，扣住没写完的词。
var outputKeys = map[string]bool{"text": true, "output": true, "stdout": true, "stderr": true}

func heldTail(m PublicMask, frame json.RawMessage, field string) json.RawMessage {
	var f map[string]json.RawMessage
	if json.Unmarshal(frame, &f) != nil {
		return frame
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(f[field])))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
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
	f[field] = marshal(walk(v, outputKeys[field]))
	if b := marshal(f); b != nil {
		return b
	}
	return frame
}

// shareOfLocked 返回线程上某个分享已有的公开视图；没有连接看着它时为 nil。调用方持有 h.mu。
func (h *Hub) shareOfLocked(threadID, shareID string) *pubShare {
	for _, ps := range h.pubs[threadID] {
		if ps.shareID == shareID {
			return ps.share
		}
	}
	return nil
}

// sharesOf 返回线程上正被匿名连接看着的分享。线程服务在自己的锁内同步广播，订阅也在同一把锁内登记，因此处理一次广播期间
// 不会有新的分享加入；遮挡与编码据此放在 h.mu 之外。
func (h *Hub) sharesOf(threadID string) []*pubShare {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*pubShare
	seen := map[*pubShare]bool{}
	for _, ps := range h.pubs[threadID] {
		if !seen[ps.share] {
			seen[ps.share] = true
			out = append(out, ps.share)
		}
	}
	return out
}

// toShare 把 b 投递给看着 share 的全部匿名连接（补发中的先缓冲）。
func (h *Hub) toShare(threadID string, share *pubShare, b []byte) {
	if b == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, ps := range h.pubs[threadID] {
		if ps.share != share {
			continue
		}
		if ps.buffering {
			ps.stash(c, b)
			continue
		}
		c.enqueue(b)
	}
}

var liveResetMsg = marshal(apigen.WsPublicLiveReset{Type: apigen.WsPublicLiveResetTypeLiveReset})

// pausePublic 断开看着 share 的全部匿名连接（1013）：暂时没法确认内容里有没有密钥，先不公开。客户端按退避重连，恢复后从
// 自己的游标补发，不丢内容。
func (h *Hub) pausePublic(threadID string, share *pubShare) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.pubs[threadID]
	for c, ps := range m {
		if ps.share != share {
			continue
		}
		c.discard(ps.buf)
		delete(m, c)
		c.finish(liveResetMsg, websocket.StatusTryAgainLater, "paused")
	}
	if len(m) == 0 {
		delete(h.pubs, threadID)
	}
}

// resetViewLocked 让连接从头重新拉取；补发中的等补发完成后再重建。调用方持有 h.mu。
func (h *Hub) resetViewLocked(c *conn, ps *pubSub) {
	switch {
	case ps.resetSent:
	case ps.buffering:
		ps.pending, ps.pendingOverflow = nil, true
	default:
		h.resetPublicLocked(c, ps)
	}
}

// ResetPublic 让该分享开着的页面丢弃已有内容、从头重新拉取（旧内容按新的密钥重新遮挡）。
func (h *Hub) ResetPublic(shareID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.pubs {
		for c, ps := range m {
			if ps.shareID == shareID {
				h.resetViewLocked(c, ps)
			}
		}
	}
}
