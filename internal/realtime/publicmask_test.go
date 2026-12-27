package realtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/threads"
)

type redactMask struct{ *redact.Redactor }

func (m redactMask) Raw(b json.RawMessage) json.RawMessage {
	out, _ := m.RawJSON(b)
	return out
}

const canary = "zqLive-7Hf3Kd9LmPq2"

func maskOf(vals ...redact.Value) PublicMask {
	return redactMask{redact.New(vals).With("credential", nil)}
}

// openShare 是没有已知密钥的公开视图。
func openShare(id string) *pubShare {
	m := maskOf()
	return &pubShare{id: id, mask: func() (PublicMask, error) { return m, nil }, filter: func(m PublicMask, e threads.Entry) (threads.Entry, bool) {
		e.Payload = m.Raw(e.Payload)
		return e, true
	}}
}

func delta(typ, text string) json.RawMessage {
	b, _ := json.Marshal(text)
	return json.RawMessage(fmt.Sprintf(`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":%q,"contentIndex":0,"delta":%s}}`, typ, b))
}

func deltasOf(t *testing.T, frames []json.RawMessage) string {
	t.Helper()
	var out strings.Builder
	for _, f := range frames {
		var d redact.Delta
		require.NoError(t, json.Unmarshal(f, &d))
		out.WriteString(d.Event.Delta)
	}
	return out.String()
}

// 密钥被切在任意位置，匿名端逐帧收到的增量拼起来也没有它的前半截；工具参数的增量同样。
func TestPublicStreamHoldsSplitSecret(t *testing.T) {
	m := maskOf(redact.Value{ID: "k", Secret: canary})
	for _, typ := range []string{"text_delta", "thinking_delta", "toolcall_delta"} {
		for cut := 1; cut < len(canary); cut++ {
			s := &pubShare{mask: func() (PublicMask, error) { return m, nil }}
			var got []json.RawMessage
			for _, f := range []json.RawMessage{
				json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`),
				delta(typ, "值是 "+canary[:cut]), delta(typ, canary[cut:]), delta(typ, " 完\n"),
			} {
				out, ok, err := s.frame(f)
				require.NoError(t, err)
				if ok {
					got = append(got, out)
				}
			}
			assert.Equal(t, "值是 [REDACTED:credential] 完\n", deltasOf(t, got[1:]), "%s %d", typ, cut)
		}
	}
}

// 迟到的观众拿到的在途内容与已在线的观众逐字相同，之后的增量两边都接得上。
func TestPublicLateViewerContinuesStream(t *testing.T) {
	m := maskOf(redact.Value{ID: "k", Secret: canary})
	s := &pubShare{mask: func() (PublicMask, error) { return m, nil }}
	text := "开头 " + canary + " 中间 abc def " + canary + " 结尾 "
	start := json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)
	frames, seen := []json.RawMessage{start}, ""
	_, _, _ = s.frame(start)
	for i := 0; i < len(text); {
		n := min(4, len(text)-i)
		for i+n < len(text) && text[i+n]&0xc0 == 0x80 {
			n++
		}
		f := delta("text_delta", text[i:i+n])
		i += n
		frames = append(frames, f)
		if out, ok, err := s.frame(f); ok {
			require.NoError(t, err)
			seen += deltasOf(t, []json.RawMessage{out})
		}
		live, _, err := s.live(frames)
		require.NoError(t, err)
		require.Equal(t, seen, deltasOf(t, live[1:]))
	}
	assert.Equal(t, "开头 [REDACTED:credential] 中间 abc def [REDACTED:credential] 结尾 ", seen)
}

// 消息流到一半密钥表变了：剩余增量不再发，等完整消息。
func TestPublicStreamMutedWhenSecretsChange(t *testing.T) {
	m := maskOf()
	s := &pubShare{mask: func() (PublicMask, error) { return m, nil }}
	_, _, _ = s.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`))
	_, ok, _ := s.frame(delta("text_delta", "a b "))
	require.True(t, ok)
	m = maskOf(redact.Value{ID: "k", Secret: canary})
	_, ok, _ = s.frame(delta("text_delta", canary+" "))
	assert.False(t, ok)
	out, ok, _ := s.frame(json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"a b ` + canary + `"}]}}`))
	assert.True(t, ok)
	assert.JSONEq(t, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"a b [REDACTED:credential]"}]}}`, string(out))
}

// 运行中的工具输出停在密钥中间时扣住最后一个词，类型等短字段不受影响。
func TestPublicPartialToolOutput(t *testing.T) {
	m := maskOf(redact.Value{ID: "k", Secret: canary})
	s := &pubShare{mask: func() (PublicMask, error) { return m, nil }}
	out, ok, err := s.frame(json.RawMessage(`{"type":"tool_execution_update","toolCallId":"t1","toolName":"bash","partialResult":{"content":[{"type":"text","text":"行一\n` + canary[:6] + `"}]}}`))
	require.NoError(t, err)
	require.True(t, ok)
	assert.JSONEq(t, `{"type":"tool_execution_update","toolCallId":"t1","toolName":"bash","partialResult":{"content":[{"type":"text","text":"行一\n"}]}}`, string(out))
}

// 读不到密钥时不发内容，连接以 1013 断开（客户端稍后从自己的游标重连）。
func TestPublicPausedClosesViewers(t *testing.T) {
	share := openShare("s")
	share.mask = func() (PublicMask, error) { return nil, errors.New("down") }
	h := &Hub{MaxPending: MaxPendingBytes}
	c := &conn{h: h, public: true, wake: make(chan struct{}, 1)}
	h.pubs = map[string]map[*conn]*pubSub{"T": {c: {share: share}}}
	h.Entries("T", []threads.Entry{{Seq: 1, File: "a.jsonl", EntryID: "e", Type: "message", Payload: json.RawMessage(`{"x":"` + canary + `"}`)}}, nil, 1)
	require.Len(t, c.queue, 1)
	assert.JSONEq(t, `{"type":"live.reset"}`, string(c.queue[0].b))
	assert.True(t, c.closing)
	assert.EqualValues(t, 1013, c.closeCode)
	assert.Empty(t, h.pubs)
}
