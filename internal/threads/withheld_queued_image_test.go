package threads

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 助手与 Space 对话的内联图片没有附件，只有条目 key；Core 排队之前又会转码。主人在排队条里给它打码时，页面手上只有转码之后的字节。
type queuedImage struct{ key, data string }

func (i queuedImage) webp() string {
	return base64.StdEncoding.EncodeToString([]byte(i.data + ".webp"))
}

// sendInline 发一条只有内联图片的消息，返回它在 Core 排队区里的样子。
func (q queueScene) sendInline(id, text string, images ...queuedImage) map[string]any {
	q.t.Helper()
	var in, core []map[string]string
	for _, i := range images {
		in = append(in, map[string]string{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString([]byte(i.data)), "orynRef": i.key})
		core = append(core, map[string]string{"type": "image", "mimeType": "image/webp", "data": i.webp()})
	}
	b, _ := json.Marshal(map[string]any{"type": "steer", "message": text, "images": in})
	require.NoError(q.t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
	m := q.recv()
	q.answer(m, nil)
	return map[string]any{"id": id, "text": m.Message, "images": core}
}

func (q queueScene) pushQueue(entries ...map[string]any) {
	b, _ := json.Marshal(map[string]any{"type": "queue_update", "steering": entries, "followUp": []any{}})
	q.s.onFrame(q.ctx, q.th, q.th.orbID, b)
}

// markup 给聊天或排队条里的图打码；页面只说得出它的内容。
func (q queueScene) markup(i queuedImage) apigen.WithheldAttachments {
	q.t.Helper()
	out, err := q.s.RecordDerivation(q.ctx, q.th.id, DerivationInput{Child: "copy", Image: sumOf(i.data + ".webp"), Redacted: true, Name: "image-annotated.png", Device: "devA"})
	require.NoError(q.t, err)
	return out
}

// settle 扮演 Core 应答撤回，返回最后各条排队消息带着的图片；撤回后重新排队的算在原来那条上。
func (q queueScene) settleQueue(entries ...map[string]any) map[string][]string {
	q.t.Helper()
	left := map[string][]string{}
	for _, e := range entries {
		left[e["id"].(string)] = datas(e["images"].([]map[string]string))
	}
	removed := ""
	for {
		select {
		case raw := <-q.a.out:
			var m queueFrame
			require.NoError(q.t, json.Unmarshal([]byte(raw), &m))
			switch m.Type {
			case "get_queue":
				q.answer(m, map[string]any{"steering": entries, "followUp": []any{}})
			case "queue_remove":
				require.Contains(q.t, left, m.QueueID)
				removed = m.QueueID
				delete(left, removed)
				q.answer(m, map[string]any{"removed": true})
			case "prompt":
				require.NotEmpty(q.t, removed, "没撤回就重发")
				left[removed] = datas(m.Images)
				removed = ""
				q.answer(m, nil)
			}
		case <-time.After(300 * time.Millisecond):
			require.Empty(q.t, removed, "撤回之后没有重发")
			return left
		}
	}
}

func datas(images []map[string]string) []string {
	out := []string{}
	for _, i := range images {
		b, _ := base64.StdEncoding.DecodeString(i["data"])
		out = append(out, string(b))
	}
	return out
}

func TestQueuedImageRedacted(t *testing.T) {
	red, green, blue := queuedImage{"k-red", "red"}, queuedImage{"k-green", "green"}, queuedImage{"k-blue", "blue"}
	redAgain := queuedImage{"k-red2", "red"}
	start := func(t *testing.T) queueScene {
		q := newQueueScene(t)
		q.send("prompt", "先跑着")
		q.answer(q.recv(), nil)
		return q
	}
	same := func(e map[string]any, images ...queuedImage) map[string]any {
		core := []map[string]string{}
		for _, i := range images {
			core = append(core, map[string]string{"type": "image", "data": i.webp()})
		}
		return map[string]any{"id": e["id"], "text": e["text"], "images": core}
	}

	t.Run("一条多图只打一张", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		q.pushQueue(s1)
		out := q.markup(red)
		assert.Equal(t, apigen.SourceMatched, *out.Source)
		assert.Equal(t, map[string][]string{"s1": {"green.webp"}}, q.settleQueue(s1))
	})
	t.Run("标注期间别处移除了前一张", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green, blue)
		q.pushQueue(s1)
		s1 = same(s1, green, blue)
		q.pushQueue(s1)
		q.markup(green)
		assert.Equal(t, map[string][]string{"s1": {"blue.webp"}}, q.settleQueue(s1))
	})
	t.Run("标注期间别处移除了这一张", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		q.pushQueue(s1)
		s1 = same(s1, green)
		q.pushQueue(s1)
		q.markup(red)
		assert.Equal(t, map[string][]string{"s1": {"green.webp"}}, q.settleQueue(s1))
	})
	t.Run("标注期间撤回后重新排队", func(t *testing.T) {
		q := start(t)
		q.pushQueue(q.sendInline("s1", "look", red, green))
		s2 := q.sendInline("s2", "look again", red, green)
		q.pushQueue(s2)
		q.markup(red)
		assert.Equal(t, map[string][]string{"s2": {"green.webp"}}, q.settleQueue(s2))
	})
	t.Run("正文相同图不同", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red)
		q.pushQueue(s1)
		s2 := q.sendInline("s2", "look", green)
		q.pushQueue(s1, s2)
		q.markup(red)
		assert.Equal(t, map[string][]string{"s1": {}, "s2": {"green.webp"}}, q.settleQueue(s1, s2))
	})
	t.Run("正文相同图不同，没分清是哪一条", func(t *testing.T) {
		q := start(t)
		s1, s2 := q.sendInline("s1", "look", red), q.sendInline("s2", "look", green)
		q.pushQueue(s1, s2)
		q.markup(red)
		assert.Equal(t, map[string][]string{"s1": {}, "s2": {"green.webp"}}, q.settleQueue(s1, s2))
	})
	t.Run("同一张图发了两次", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		q.pushQueue(s1)
		s2 := q.sendInline("s2", "again", redAgain)
		q.pushQueue(s1, s2)
		out := q.markup(red)
		assert.Equal(t, apigen.SourceMatched, *out.Source)
		assert.Equal(t, map[string][]string{"s1": {"green.webp"}, "s2": {}}, q.settleQueue(s1, s2), "内容相同的都不能带原图发出")
		q.sendInline("s3", "new", queuedImage{"k-red3", "red"})
	})
	t.Run("同一条里有两张一样的图", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green, redAgain)
		q.pushQueue(s1)
		q.markup(red)
		assert.Equal(t, map[string][]string{"s1": {"green.webp"}}, q.settleQueue(s1))
	})
	t.Run("没见到它排进去", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		q.markup(red)
		assert.Equal(t, map[string][]string{"s1": {"green.webp"}}, q.settleQueue(s1))
	})
	t.Run("没有登记过的消息", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		_, err := q.st.DB.Exec("DELETE FROM sent_images")
		require.NoError(t, err)
		q.markup(red)
		assert.NotContains(t, q.settleQueue(s1)["s1"], "red.webp")
	})
	t.Run("标注期间整条被移走", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		q.pushQueue(s1)
		require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"queue_remove","queueId":"s1"}`), func(b json.RawMessage) { q.replies <- b }))
		q.answer(q.recv(), map[string]any{"removed": true})
		q.pushQueue()
		out := q.markup(red)
		assert.Equal(t, apigen.SourceMatched, *out.Source, "移走了也认得出是哪张图")
		q.s.onFrame(q.ctx, q.th, q.th.orbID, []byte(`{"type":"session_settled"}`))
		out, err := getWithheld(q.ctx, q.st.Q, q.th.id)
		require.NoError(t, err)
		assert.Empty(t, out.Recalls, "没有送出去的不说「无法确认」")
	})
	t.Run("正好被读走", func(t *testing.T) {
		q := start(t)
		s1 := q.sendInline("s1", "look", red, green)
		q.pushQueue(s1)
		q.pushQueue()
		line, _ := json.Marshal(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": []any{
			map[string]string{"type": "text", "text": s1["text"].(string)}, map[string]string{"type": "image", "data": red.webp()}, map[string]string{"type": "image", "data": green.webp()},
		}}})
		q.s.onFrame(q.ctx, q.th, q.th.orbID, line)
		out := q.markup(red)
		require.Len(t, out.Recalls, 1)
		assert.Equal(t, apigen.RecallStatusRead, out.Recalls[0].Status)
	})
	for _, to := range []string{"主会话", "子 agent"} {
		t.Run("附件里有两份一样的/"+to, func(t *testing.T) {
			q := start(t)
			_, err := q.st.DB.Exec("UPDATE attachments SET sha256 = 'same' WHERE id IN (?, ?)", attShot, attCat)
			require.NoError(t, err)
			if to == "子 agent" {
				b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look", "orynAttachments": []string{attShot, attCat, attNotes}})
				require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
			} else {
				q.send("steer", "look", attShot, attCat, attNotes)
			}
			m := q.recv()
			q.answer(m, nil)
			_, err = q.s.RecordDerivation(q.ctx, q.th.id, DerivationInput{Child: "copy", Parents: []string{attShot}, Redacted: true, Name: "x-annotated.png", Device: "devA"})
			require.NoError(t, err)
			held, err := q.st.Q.ListWithheldAmong(q.ctx, []string{attShot, attCat, attNotes})
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{attShot, attCat}, held)
		})
	}
}

// 登记存好了、应答丢了：同一请求重来得到同样的结果，哪怕那条消息已经不在。
func TestQueuedImageRedactionReplayed(t *testing.T) {
	red := queuedImage{"k-red", "red"}
	twin := queuedImage{"k-red2", "red"}
	q := newQueueScene(t)
	q.send("prompt", "先跑着")
	q.answer(q.recv(), nil)
	s1 := q.sendInline("s1", "look", red, twin)
	q.pushQueue(s1)
	q.markup(red)
	q.settleQueue(s1)
	out := q.markup(red)
	assert.Equal(t, apigen.SourceMatched, *out.Source)
	held, err := q.st.Q.ListWithheldAmong(q.ctx, []string{red.key, twin.key})
	require.NoError(t, err)
	assert.Len(t, held, 2)
}
