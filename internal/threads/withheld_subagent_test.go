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
	gone []string // queue_removed 帧
}

func (n *noticeRec) Frame(threadID string, raw json.RawMessage) {
	var f struct{ Type, Message string }
	_ = json.Unmarshal(raw, &f)
	n.mu.Lock()
	defer n.mu.Unlock()
	switch f.Type {
	case "notice":
		n.list = append(n.list, threadID+" "+f.Message)
	case "queue_removed":
		n.gone = append(n.gone, string(raw))
	}
}

func (n *noticeRec) removed() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.gone)
}

func (n *noticeRec) has(parts ...string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.ContainsFunc(n.list, func(s string) bool {
		return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(s, p) })
	})
}

// 插话发出之后又打码、Core 不支持撤回：说清发给了哪些子 agent、收不回来，删掉 orb 里的副本；只带无关图的子 agent 不提。没被受理的
// 插话不算发出。
func TestRedactionNamesSubagentsAlreadySent(t *testing.T) {
	q := newQueueScene(t)
	rec := &noticeRec{}
	q.s.SetSink(rec)
	revoked := make(chan []string, 8)
	stub := q.s.attach.(*stubAttachments)
	stub.revoke = func(_, _ string, ids []string) error { revoked <- ids; return nil }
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
	remove := q.recv()
	require.Equal(t, "subagent_queue_remove", remove.Type)
	resp, _ := json.Marshal(map[string]any{"type": "response", "id": remove.ID, "command": remove.Type, "success": false, "error": "Unknown command: subagent_queue_remove"})
	q.s.onFrame(q.ctx, q.th, q.th.orbID, resp)
	assert.Eventually(t, func() bool { return rec.has(q.th.id+" ", "Scout", "不能撤回", "shot.png") }, 5*time.Second, 5*time.Millisecond)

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
	q.th.mu.Lock()
	q.th.agent = nil
	q.th.mu.Unlock()
	out, err := q.s.RecordDerivation(q.ctx, fork.id, DerivationInput{Child: "copy", Parents: []string{attShot}, Redacted: true, Name: "x-annotated.png", Device: "d"})
	require.NoError(t, err)
	assert.Empty(t, out.SentToSubagents)
	require.Len(t, rec.list, 1)
	assert.True(t, strings.HasPrefix(rec.list[0], q.th.id+" "), rec.list[0])
}

// 撤回子 agent 插话的每种结果：只有 Core 说撤回了、而且原来的会话还在跑时才补发，带着那个会话的标识；别的都不发，如实说明。
func TestSteerRecallOutcomes(t *testing.T) {
	img := map[string]any{"type": "image", "mimeType": "image/png", "data": "D"}
	removed := func(current any, content bool) map[string]any {
		d := map[string]any{"status": "removed", "instance": "i1", "currentInstance": current}
		if content {
			d["text"], d["images"] = "look", []any{img, img}
		}
		return d
	}
	for _, c := range []struct {
		name    string
		answer  map[string]any
		refuse  bool // 补发时会话换了
		outcome string
		told    string
	}{
		{"原来的会话还在", removed("i1", true), false, "resent", "还没有读到"},
		{"补发途中换了会话", removed("i1", true), true, "returned", "没有送达"},
		{"同名重建了", removed("i2", false), false, "returned", "没有送达"},
		{"同名重建了却带回内容", removed("i2", true), false, "returned", "没有送达"},
		{"已经结束", removed(nil, false), false, "returned", "没有送达"},
		{"内容过期", removed("i1", false), false, "returned", "没有送达"},
		{"已经读到", map[string]any{"status": "taken"}, false, "taken", "收不回来"},
		{"找不到", map[string]any{"status": "unknown"}, false, "unknown", "无法确认"},
		{"不认识的结果", map[string]any{"status": "later"}, false, "unknown", "无法确认"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := newQueueScene(t)
			rec := &noticeRec{}
			q.s.SetSink(rec)
			b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look", "orynAttachments": []string{attShot, attCat},
				"images": []map[string]string{{"type": "image", "mimeType": "image/png", "data": "D-SHOT", "orynRef": attShot}, {"type": "image", "mimeType": "image/png", "data": "D-CAT", "orynRef": attCat}}})
			require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
			raw := func() (m map[string]any) {
				select {
				case line := <-q.a.out:
					require.NoError(t, json.Unmarshal(line, &m))
				case <-time.After(5 * time.Second):
					t.Fatal("没有等到命令")
				}
				return m
			}
			reply := func(m map[string]any, ok bool, data any) {
				resp, _ := json.Marshal(map[string]any{"type": "response", "id": m["id"], "command": m["type"], "success": ok, "error": "gone", "data": data})
				q.s.onFrame(q.ctx, q.th, q.th.orbID, resp)
			}
			sent := raw()
			key := sent["orynMessageId"]
			assert.NotEmpty(t, key)
			assert.NotContains(t, sent, "orynInstance", "主人自己发的不限定会话")
			reply(sent, true, nil)
			<-q.replies

			q.redact()
			m := raw()
			assert.Equal(t, "subagent_queue_remove", m["type"])
			assert.Equal(t, key, m["messageId"])
			assert.Equal(t, "Scout", m["subagentId"])
			reply(m, true, c.answer)
			if c.outcome == "resent" || c.refuse {
				m = raw()
				assert.Equal(t, "steer_subagent", m["type"])
				assert.Equal(t, "i1", m["orynInstance"])
				assert.NotEqual(t, key, m["orynMessageId"], "补发用新的标识")
				assert.Len(t, m["images"], 1)
				assert.NotContains(t, m["message"], attShot)
				assert.Contains(t, m["message"], attCat)
				reply(m, !c.refuse, nil)
			}
			var got string
			require.Eventually(t, func() bool {
				return q.st.DB.QueryRow("SELECT outcome FROM subagent_steers WHERE key = ?", key).Scan(&got) == nil && got == c.outcome
			}, 5*time.Second, 5*time.Millisecond, "%s", got)
			assert.Eventually(t, func() bool { return rec.has(c.told) }, 5*time.Second, 5*time.Millisecond, "%v", rec.list)
			d, err := q.s.GetComposerDraft(q.ctx, q.th.id)
			require.NoError(t, err)
			if c.outcome == "returned" {
				require.Len(t, d.Conflicts, 1)
				assert.Equal(t, "look", d.Conflicts[0].Text)
				assert.Contains(t, d.Conflicts[0].State, attCat)
				assert.NotContains(t, d.Conflicts[0].State, attShot)
				assert.True(t, strings.HasSuffix(d.Conflicts[0].Device, "-Scout"))
			} else {
				assert.Empty(t, d.Conflicts)
			}
			select {
			case line := <-q.a.out:
				t.Fatalf("多发了一条：%s", line)
			case <-time.After(50 * time.Millisecond):
			}
			open, err := q.st.Q.ListOpenSubagentSteers(q.ctx, q.th.id)
			require.NoError(t, err)
			want := 0
			if c.outcome == "resent" { // 补发的那条自己也登记着，再打码还能撤
				want = 1
			}
			assert.Len(t, open, want)
		})
	}
}

// 撤回了、还没补发完时控制面重启，Core 也换了进程、不再记得这条：确定撤回过，放回输入框，不说成「可能已读到」。
func TestSteerRecallAfterBothRestart(t *testing.T) {
	q := newQueueScene(t)
	rec := &noticeRec{}
	q.s.SetSink(rec)
	require.NoError(t, q.st.Q.InsertSubagentSteer(q.ctx, db.InsertSubagentSteerParams{Key: "k", ThreadID: q.th.id, SubagentID: "Scout", Message: "look", Refs: `["` + attShot + `"]`, ImageRefs: "[]", CreatedAt: 1}))
	require.NoError(t, q.st.Q.SetSubagentSteerOutcome(q.ctx, db.SetSubagentSteerOutcomeParams{Key: "k", Outcome: "removed", ResendKey: "k2"}))
	q.redact()
	m := q.recv()
	for ; m.Type != "subagent_queue_remove"; m = q.recv() {
	}
	q.answer(m, map[string]any{"status": "unknown"})
	assert.Eventually(t, func() bool { return rec.has("没有送达") }, 5*time.Second, 5*time.Millisecond)
	assert.False(t, rec.has("无法确认"))
}

// 子 agent 没读到就结束了的插话由主人放回输入框或丢弃：先让 Core 撤掉；读到了的、还在运行又撤不掉的不动，免得同一段话送到两次。
func TestCloseSubagentSteer(t *testing.T) {
	const unsupported = "Unknown command: subagent_queue_remove"
	for name, c := range map[string]struct {
		status  string // Core 的回答；空 = agent 不在线，不问
		running bool
		restore bool
		code    string
	}{
		"结束了放回":      {status: "unknown", restore: true},
		"结束了丢弃":      {status: "unknown"},
		"旧 Core 结束了": {status: unsupported, restore: true},
		"agent 不在线":  {restore: true},
		"还在运行撤回了":    {status: "removed", running: true, restore: true},
		"还在运行撤不掉":    {status: unsupported, running: true, restore: true, code: CodeSteerPending},
		"已经读到":       {status: "taken", restore: true, code: CodeSteerRead},
	} {
		t.Run(name, func(t *testing.T) {
			q := newQueueScene(t)
			refs := `["` + attShot + `","` + attCat + `"]`
			require.NoError(t, q.st.Q.InsertSubagentSteer(q.ctx, db.InsertSubagentSteerParams{Key: "k", ThreadID: q.th.id, SubagentID: "Scout", Message: "look", Images: 2, Refs: refs, ImageRefs: refs, CreatedAt: 1}))
			attach := func(a *agentConn) {
				q.th.mu.Lock()
				q.th.agent = a
				q.th.mu.Unlock()
			}
			attach(nil) // 登记打码时 agent 不在线，不当场撤回
			_, werr := q.s.SetWithheld(q.ctx, q.th.id, WithheldInput{Refs: []string{attShot}, Marks: []string{"m1"}, Device: "d"})
			require.NoError(t, werr)
			if c.running {
				q.s.mu.Lock()
				q.s.subagents[q.th.id] = []rosterEntry{{id: "Scout"}}
				q.s.mu.Unlock()
			}
			if c.status != "" {
				attach(q.a)
			}
			done := make(chan error, 1)
			go func() { done <- q.s.CloseSubagentSteer(q.ctx, q.th.id, "Scout", "k", c.restore) }()
			if c.status != "" {
				m := q.recv()
				for ; m.Type != "subagent_queue_remove"; m = q.recv() {
				}
				if c.status == unsupported {
					resp, _ := json.Marshal(map[string]any{"id": m.ID, "type": "response", "command": m.Type, "success": false, "error": unsupported})
					q.s.onFrame(q.ctx, q.th, q.th.orbID, resp)
				} else {
					q.answer(m, map[string]any{"status": c.status, "instance": "i", "currentInstance": "i"})
				}
			}
			err := <-done
			open, lerr := q.s.SubagentSteers(q.ctx, q.th.id, "Scout")
			require.NoError(t, lerr)
			d, derr := q.s.GetComposerDraft(q.ctx, q.th.id)
			require.NoError(t, derr)
			if c.code != "" {
				requireCode(t, err, c.code)
				assert.Len(t, open, 1, "还列着")
				assert.Empty(t, d.Conflicts)
				return
			}
			require.NoError(t, err)
			assert.Empty(t, open)
			if c.restore {
				require.Len(t, d.Conflicts, 1)
				assert.Equal(t, "look", d.Conflicts[0].Text)
				assert.Contains(t, d.Conflicts[0].State, attCat)
				assert.NotContains(t, d.Conflicts[0].State, attShot, "被禁的图不放回")
			} else {
				assert.Empty(t, d.Conflicts)
			}
			requireCode(t, q.s.CloseSubagentSteer(q.ctx, q.th.id, "Scout", "k", c.restore), CodeSteerNotFound)
		})
	}
}
