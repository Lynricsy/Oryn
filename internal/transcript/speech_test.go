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

// Speech：切换之前、没有时间与非主线（nil）按正文；之后只取已落库的 tell_owner（多次以空行连接，正文用落库的那份）
// 与兜底消息，被拒绝（没有落库）的 tell_owner 与其余正文是草稿。
func TestSpeechSpoken(t *testing.T) {
	before, after := int64(99), int64(100)
	say := func(id, text string) map[string]any {
		return map[string]any{"type": "toolCall", "id": id, "name": ToolTellOwner, "arguments": map[string]any{"text": text}}
	}
	content := []any{map[string]any{"type": "text", "text": "草稿"}, say("c1", " 一 "), say("c2", "被拒绝的超长消息"), say("c3", "二"),
		map[string]any{"type": "toolCall", "id": "b", "name": "bash", "arguments": map[string]any{"text": "不算"}}}
	sp := &Speech{
		Since:   100,
		Said:    map[string]string{"c1": "一", "c3": "二", "b": "不是 tell_owner"},
		Anchors: map[string]string{"anchor": "兜底送达"},
	}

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

	e, m = speechEntry("x", &after, []any{say("c2", "被拒绝的超长消息")})
	assert.Empty(t, sp.Spoken(e, m), "没有落库的 tell_owner 不算说出口")
	e, m = speechEntry("x", &after, "只是草稿")
	assert.Empty(t, sp.Spoken(e, m))
	e, m = speechEntry("anchor", &after, "  兜底送达  ")
	assert.Equal(t, "兜底送达", sp.Spoken(e, m))

	// 主线上的视图是一次投递：正文写成 "[view] <标题>"，与同一消息里的 tell_owner 以空行连接
	view := map[string]any{"type": "toolCall", "id": "v1", "name": ToolRenderUI, "arguments": map[string]any{"title": "今天的安排"}}
	sp.Said["v1"] = "今天的安排"
	e, m = speechEntry("x", &after, []any{view, say("c1", "一")})
	assert.Equal(t, "[view] 今天的安排\n\n一", sp.Spoken(e, m))
}
