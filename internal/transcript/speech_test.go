package transcript

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func speechEntry(id string, ts *int64, content any) (Entry, Message) {
	b, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": "assistant", "content": content}})
	e := Entry{EntryID: id, Type: "message", TS: ts, Payload: b}
	m, _ := ParseMessage(e)
	return e, m
}

// Speech：切换之前、没有时间与非主线（nil）按正文；之后只取 tell_owner 的 text（多次以空行连接）与兜底锚点的正文。
func TestSpeechSpoken(t *testing.T) {
	before, after := int64(99), int64(100)
	say := func(text string) map[string]any {
		return map[string]any{"type": "toolCall", "id": "c", "name": ToolTellOwner, "arguments": map[string]any{"text": text}}
	}
	content := []any{map[string]any{"type": "text", "text": "草稿"}, say("一"), say(" "), say("二"),
		map[string]any{"type": "toolCall", "id": "b", "name": "bash", "arguments": map[string]any{"text": "不算"}}}
	sp := &Speech{Since: 100, Anchors: map[string]bool{"anchor": true}}

	var none *Speech
	e, m := speechEntry("x", &after, content)
	assert.Equal(t, "草稿", none.Spoken(e, m))
	assert.False(t, none.After(e))
	assert.True(t, sp.After(e))
	assert.Equal(t, "一\n\n二", sp.Spoken(e, m))

	e, m = speechEntry("x", &before, content)
	assert.Equal(t, "草稿", sp.Spoken(e, m))
	e, m = speechEntry("x", nil, content)
	assert.Equal(t, "草稿", sp.Spoken(e, m))

	e, m = speechEntry("x", &after, "只是草稿")
	assert.Empty(t, sp.Spoken(e, m))
	e, m = speechEntry("anchor", &after, "兜底送达")
	assert.Equal(t, "兜底送达", sp.Spoken(e, m))
}
