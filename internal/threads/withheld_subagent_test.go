package threads

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

type noticeRec struct {
	nopSink
	mu   sync.Mutex
	list []string
}

func (n *noticeRec) Frame(threadID string, raw json.RawMessage) {
	var f struct{ Type, Message string }
	if json.Unmarshal(raw, &f) == nil && f.Type == "notice" {
		n.mu.Lock()
		n.list = append(n.list, threadID+" "+f.Message)
		n.mu.Unlock()
	}
}

// 插话发出之后又打码：说清发给了哪些子 agent、收不回来，删掉 orb 里的副本；只带无关图的子 agent 不提。没被受理的插话不算发出。
func TestRedactionNamesSubagentsAlreadySent(t *testing.T) {
	q := newQueueScene(t)
	rec := &noticeRec{}
	q.s.SetSink(rec)
	revoked := make(chan []string, 8)
	stub := q.s.attach.(*stubAttachments)
	stub.revoke = func(_, _ string, ids []string) { revoked <- ids }
	steer := func(sub, text string, ok bool, ids ...string) {
		images := []map[string]string{}
		for _, id := range ids {
			images = append(images, map[string]string{"type": "image", "mimeType": "image/png", "data": "D", "orynRef": id})
		}
		b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": sub, "message": text, "images": images, "orynAttachments": ids})
		require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
		m := q.recv()
		resp, _ := json.Marshal(map[string]any{"type": "response", "id": m.ID, "command": m.Type, "success": ok, "error": "Subagent not running"})
		q.s.onFrame(q.ctx, q.th, q.th.orbID, resp)
		<-q.replies
	}
	steer("Scout", "look", true, attShot, attCat)
	steer("Other", "look", true, attCat)
	steer("Gone", "look", false, attShot)
	steer("Scout", "text only", true)

	in := DerivationInput{Child: "copy", Parents: []string{attShot}, Redacted: true, Name: "shot-annotated.png", Device: "d"}
	for range 2 { // 重放同一请求得到同样的应答
		out, err := q.s.RecordDerivation(q.ctx, q.th.id, in)
		require.NoError(t, err)
		assert.Equal(t, []string{"Scout"}, out.SentToSubagents)
	}
	select {
	case ids := <-revoked:
		assert.Equal(t, []string{attShot}, ids)
	case <-time.After(5 * time.Second):
		t.Fatal("没有删掉 orb 里的副本")
	}
	rec.mu.Lock()
	assert.True(t, slices.ContainsFunc(rec.list, func(s string) bool { return strings.HasPrefix(s, q.th.id+" ") && strings.Contains(s, "Scout") }), "%v", rec.list)
	rec.mu.Unlock()

	list := func(sub string) (out []string) {
		steers, err := q.s.SubagentSteers(q.ctx, q.th.id, sub)
		require.NoError(t, err)
		for _, s := range steers {
			text, _, _ := strings.Cut(s.Message, "\n")
			if s.Redacted {
				text += " 打过码"
			}
			out = append(out, text)
		}
		return out
	}
	assert.Equal(t, []string{"look 打过码", "text only"}, list("Scout"))
	assert.Equal(t, []string{"look"}, list("Other"))
	assert.Empty(t, list("Gone"))

	// 只画箭头的副本没有遮住什么，不提
	in = DerivationInput{Child: "arrow", Parents: []string{attCat}, Name: "cat-annotated.png", Device: "d"}
	out, err := q.s.RecordDerivation(q.ctx, q.th.id, in)
	require.NoError(t, err)
	assert.Empty(t, out.SentToSubagents)
}

// 图在原线程随插话发出，在 fork 里打码：原线程里提醒，fork 的应答不透露原线程有哪些子 agent。
func TestRedactionInForkTellsTheOtherThread(t *testing.T) {
	q := newQueueScene(t)
	rec := &noticeRec{}
	q.s.SetSink(rec)
	fork := q.thread(q.th.orbID, StateIdle)
	require.NoError(t, q.st.Q.GrantAttachment(q.ctx, db.GrantAttachmentParams{ThreadID: fork.id, AttachmentID: attShot}))
	require.NoError(t, q.st.Q.InsertSubagentSteer(q.ctx, db.InsertSubagentSteerParams{Key: "k", ThreadID: q.th.id, SubagentID: "Scout", Refs: `["` + attShot + `"]`, CreatedAt: 1}))
	out, err := q.s.RecordDerivation(q.ctx, fork.id, DerivationInput{Child: "copy", Parents: []string{attShot}, Redacted: true, Name: "x-annotated.png", Device: "d"})
	require.NoError(t, err)
	assert.Empty(t, out.SentToSubagents)
	require.Len(t, rec.list, 1)
	assert.True(t, strings.HasPrefix(rec.list[0], q.th.id+" "), rec.list[0])
}
