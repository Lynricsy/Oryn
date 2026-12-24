package memory_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// cutEnv 模拟一个线程：控制面受理与看到读到的消息、会话条目何时同步过来、Core 每次发整段会话。
type cutEnv struct {
	*gwEnv
	id   string
	seq  int64
	said []cutLine
}

type cutLine struct {
	role, text string
	at         time.Time
}

func newCutEnv(t *testing.T) *cutEnv {
	t.Cleanup(memory.SetCutSyncWait(300 * time.Millisecond))
	g := newGWEnv(t)
	c := &cutEnv{gwEnv: g, id: "T-A"}
	c.newThread(t, "T-A")
	return c
}

func (c *cutEnv) newThread(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, c.st.Q.CreateThread(context.Background(), db.CreateThreadParams{ID: id, Kind: "work", ProjectID: new(prjA), Title: id,
		TitleSource: "auto", State: "idle", SessionDir: "threads/" + id, ShortCode: new(strings.ToLower(id)), CreatedAt: 1, UpdatedAt: 1, StateChangedAt: 1}))
}

func (c *cutEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := c.st.DB.Exec(q, args...)
	require.NoError(t, err)
}

// accept 受理一条消息；read 是控制面看到它被读到。msgAt 是消息自己的时间，与会话条目的时间差几毫秒。
func (c *cutEnv) accept(t *testing.T, key, state string) {
	c.exec(t, `INSERT INTO thread_sends (thread_id, key, rev, state, created_at) VALUES (?, ?, 0, ?, 1)`, c.id, key, state)
}

func (c *cutEnv) read(t *testing.T, key string, at time.Time) {
	t.Helper()
	require.NoError(t, c.st.Q.OpenMemoryCuts(context.Background(), db.OpenMemoryCutsParams{ThreadID: c.id, Key: key, MsgAt: at.UnixMilli() - 3, Anchor: c.seq}))
	c.exec(t, `UPDATE thread_sends SET state = 'done' WHERE thread_id = ? AND key = ?`, c.id, key)
}

// say 往会话里加一条；sync 为假表示控制面还没同步到。
func (c *cutEnv) say(t *testing.T, role, text string, at time.Time, sync bool) {
	t.Helper()
	c.said = append(c.said, cutLine{role, text, at})
	if sync {
		c.entry(t, "main.jsonl", at, map[string]any{"role": role, "timestamp": at.UnixMilli() - 3, "content": text})
	}
}

func (c *cutEnv) entry(t *testing.T, file string, at time.Time, msg map[string]any) {
	t.Helper()
	c.seq++
	b, _ := json.Marshal(map[string]any{"type": "message", "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"), "message": msg})
	c.exec(t, `INSERT INTO entries (thread_id, seq, file, entry_id, type, ts, payload) VALUES (?, ?, ?, ?, 'message', ?, ?)`,
		c.id, c.seq, file, fmt.Sprint("e", c.seq), at.UnixMilli(), b)
}

func (c *cutEnv) transcript() string {
	var parts []string
	for _, l := range c.said {
		parts = append(parts, fmt.Sprintf("[role: %s]\n[timestamp: %s]\n%s\n[%s:end]", l.role, l.at.UTC().Format("2006-01-02T15:04:05.000Z"), l.text, l.role))
	}
	return strings.Join(parts, "\n\n")
}

// write 像 Core 那样发一批写入，返回状态与转发给 Hindsight 的内容（document id → 内容）。
func (c *cutEnv) write(t *testing.T, items ...map[string]any) (int, map[string]string) {
	t.Helper()
	c.f.take()
	who := caller(c.id, new(prjA))
	code, _, _ := c.do(t, &who, http.MethodPost, "/v1/default/banks/omp/memories", map[string]any{"async": true, "items": items})
	out := map[string]string{}
	for _, call := range c.f.take() {
		for _, x := range asList(call.body["items"]) {
			it := x.(map[string]any)
			out[it["document_id"].(string)] = it["content"].(string)
		}
	}
	return code, out
}

func asList(v any) []any { l, _ := v.([]any); return l }

func (c *cutEnv) session() map[string]any {
	return map[string]any{"document_id": "S1", "content": c.transcript(), "context": "omp", "tags": []string{memory.ProjectTag(prjA)}}
}

// fact 是某次工具调用写的事实，id 的算法与 Core 相同。
func fact(call, text string) map[string]any {
	b, _ := json.Marshal([]any{"S1", call, 0, "project", "omp", text})
	h := sha256.Sum256(b)
	return map[string]any{"document_id": "omp-retain-" + hex.EncodeToString(h[:])[:32], "content": text, "context": "omp",
		"metadata": map[string]string{"session_id": "S1"}, "tags": []string{memory.ProjectTag(prjA)}}
}

func (c *cutEnv) call(t *testing.T, id string, at time.Time, text ...string) {
	args, _ := json.Marshal(map[string]any{"items": []any{map[string]any{"content": strings.Join(text, "")}}})
	c.entry(t, "main.jsonl", at, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": id, "name": "bash",
		"arguments": map[string]any{"command": "retain -j - <<E\n" + string(args) + "\nE"}}}})
}

func only(t *testing.T, m map[string]string) (doc, text string) {
	t.Helper()
	require.Len(t, m, 1)
	for doc, text = range m {
	}
	return doc, text
}

// 没忘掉过的线程原样写；忘掉之后只写新消息起的内容，写进新的 document。时钟快慢都一样，因为从不比较两边的时钟。
func TestForgetThenOnlyNewContent(t *testing.T) {
	for _, skew := range []time.Duration{0, 10 * time.Minute, -10 * time.Minute} {
		t.Run(skew.String(), func(t *testing.T) {
			c := newCutEnv(t)
			ctx := context.Background()
			now := time.Now().Truncate(time.Millisecond).Add(skew)
			c.say(t, "user", "OLD 问题", now, true)
			c.call(t, "old-call", now.Add(time.Second))
			_, got := c.write(t, c.session())
			doc, text := only(t, got)
			assert.Equal(t, "S1", doc)
			assert.Equal(t, c.transcript(), text, "没有分界时逐字节不变")

			c.accept(t, "queued", "accepted")                                 // 忘掉前已受理、还没读到
			c.say(t, "assistant", "OLD 还没同步的回答", now.Add(time.Minute), false) // 时间可能晚于控制面现在
			_, err := c.svc.ForgetThread(ctx, c.id)
			require.NoError(t, err)

			code, got := c.write(t, c.session(), fact("old-call:cmd:0", "OLD 事实"))
			assert.Equal(t, http.StatusOK, code, "还没有新消息：不写，也不让 Core 反复重试")
			assert.Empty(t, got)
			c.read(t, "queued", now.Add(2*time.Minute))
			c.say(t, "user", "OLD 忘掉前排着的", now.Add(2*time.Minute), true)
			_, got = c.write(t, c.session())
			assert.Empty(t, got, "忘掉前受理的消息不放行")

			c.accept(t, "new", "accepted")
			code, _ = c.write(t, c.session())
			assert.Equal(t, http.StatusServiceUnavailable, code, "新消息受理了、还没确认读到：让 Core 稍后重试")
			at := now.Add(3 * time.Minute)
			c.read(t, "new", at)
			c.say(t, "user", "NEW 问题", at, true)
			c.say(t, "assistant", "NEW 回答", at.Add(time.Second), true)
			c.call(t, "new-call", at.Add(2*time.Second))
			_, got = c.write(t, fact("old-call:cmd:0", "OLD 事实"), c.session(), fact("new-call:cmd:3", "NEW 事实"), fact("nobody", "OLD 对应不上"))
			require.Len(t, got, 2, "同一批里新旧混着时只写新的")
			for d, text := range got {
				assert.NotEqual(t, "S1", d, "不覆盖旧 document")
				assert.NotContains(t, text, "OLD")
				assert.Contains(t, text, "NEW")
			}

			// 供应商重复使用调用 id：凭原文分清是哪次
			c.call(t, "old-call", at.Add(3*time.Second), "NEW 用了旧 id，\n还带 \"引号\"")
			_, got = c.write(t, fact("old-call:cmd:0", "OLD 事实"), fact("old-call:cmd:0", "NEW 用了旧 id，\n还带 \"引号\""))
			_, text = only(t, got)
			assert.Contains(t, text, "NEW 用了旧 id")

			// 控制面重启后仍有效；再忘一次，之前的新内容也成了旧的，且换一个 document
			c.svc = memory.New(c.cfg)
			c.gw = memory.NewGateway(c.svc)
			_, first := c.write(t, c.session())
			_, err = c.svc.ForgetThread(ctx, c.id)
			require.NoError(t, err)
			_, got = c.write(t, c.session(), fact("new-call:cmd:3", "NEW 事实"))
			assert.Empty(t, got)
			at = at.Add(time.Minute)
			c.accept(t, "newer", "accepted")
			c.read(t, "newer", at)
			c.say(t, "user", "LAST 问题", at, true)
			_, got = c.write(t, c.session())
			d2, text := only(t, got)
			assert.NotContains(t, first, d2)
			assert.NotContains(t, text, "NEW")
			assert.Contains(t, text, "LAST")
		})
	}
}

// 回退到分界之前再说话、编辑重发：较早的那条不在会话里了，从最近读到的那条起写；离线缓存的旧整段不写。
func TestForgetSurvivesRewind(t *testing.T) {
	c := newCutEnv(t)
	now := time.Now().Truncate(time.Millisecond)
	c.say(t, "user", "OLD", now, true)
	old := c.session()
	_, err := c.svc.ForgetThread(context.Background(), c.id)
	require.NoError(t, err)
	for i, text := range []string{"N1", "N2"} {
		at := now.Add(time.Duration(i+1) * time.Minute)
		c.accept(t, text, "accepted")
		c.read(t, text, at)
		c.said = c.said[:1] // 回到分界之前
		c.say(t, "user", text, at, true)
	}
	_, got := c.write(t, c.session())
	_, text := only(t, got)
	assert.Contains(t, text, "N2")
	assert.NotContains(t, text, "OLD")
	code, got := c.write(t, old)
	assert.Equal(t, http.StatusOK, code)
	assert.Empty(t, got)
}

// 单独删掉的：整段会话那份之后只写新内容；事实那份 Core 再发也不写回来，别的记忆不动。
func TestDeletedDocumentsStayDeleted(t *testing.T) {
	c := newCutEnv(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	c.say(t, "user", "OLD", now, true)
	a, b := fact("c1", "甲"), fact("c2", "乙")
	c.write(t, c.session(), a, b)
	require.NoError(t, c.svc.DeleteDocument(ctx, a["document_id"].(string)))
	_, got := c.write(t, a, b)
	_, text := only(t, got)
	assert.Equal(t, "乙", text)
	_, got = c.write(t, c.session())
	assert.Len(t, got, 1, "删一条事实不影响会话那份")
	require.NoError(t, c.svc.DeleteDocument(ctx, "S1"))
	_, got = c.write(t, c.session())
	assert.Empty(t, got)
	docs, err := c.st.Q.ListMemoryDocumentsByThread(ctx, &c.id)
	require.NoError(t, err)
	require.Len(t, docs, 1)
	assert.Equal(t, b["document_id"], docs[0].DocumentID, "另一条还在")
}

// 复制出去的线程：先忘后复制沿用分界；先复制后忘时，还没写过记忆的一起设，已有自己记忆的不动、在预览里列出。
func TestForgetForks(t *testing.T) {
	c := newCutEnv(t)
	ctx := context.Background()
	for _, id := range []string{"T-F1", "T-F2"} {
		c.newThread(t, id)
	}
	c.exec(t, `UPDATE threads SET parent_thread_id = 'T-A', forked_from_entry_id = 'e1' WHERE id = 'T-F1'`)
	c.exec(t, `UPDATE threads SET parent_thread_id = 'T-F1', forked_from_entry_id = 'e1' WHERE id = 'T-F2'`)
	p, f2 := prjA, "T-F2"
	require.NoError(t, c.st.Q.UpsertMemoryDocument(ctx, db.UpsertMemoryDocumentParams{DocumentID: "F2", ProjectID: &p, ThreadID: &f2, Now: 1}))
	pre, err := c.svc.ForgetPreview(ctx, c.id)
	require.NoError(t, err)
	require.Len(t, pre.Forks, 1)
	assert.Equal(t, "T-F2", pre.Forks[0].ID)
	now := time.Now().Truncate(time.Millisecond)
	c.say(t, "user", "OLD", now, true)
	_, err = c.svc.ForgetThread(ctx, c.id)
	require.NoError(t, err)
	c.accept(t, "n", "accepted")
	c.read(t, "n", now.Add(time.Minute))
	c.say(t, "user", "NEW", now.Add(time.Minute), true)

	c.id = "T-F1"
	_, got := c.write(t, c.session())
	assert.Empty(t, got, "没写过记忆的副本跟着设")
	c.id = "T-F2"
	_, got = c.write(t, c.session())
	assert.Len(t, got, 1, "已有自己记忆的不动")

	c.newThread(t, "T-F3")
	require.NoError(t, memory.CopyCut(ctx, c.st.Q, "T-A", "T-F3"))
	c.id, c.seq = "T-F3", 0
	said := c.said
	c.said = nil
	for _, l := range said {
		c.say(t, l.role, l.text, l.at, true)
	}
	_, got = c.write(t, c.session())
	_, text := only(t, got)
	assert.Contains(t, text, "NEW")
	assert.NotContains(t, text, "OLD")
}

// 没有记忆、总开关关着、Hindsight 停着时忘掉也记下分界；没删完之前召回与整理都等着。
func TestForgetWhileServiceStopped(t *testing.T) {
	c := newCutEnv(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	c.say(t, "user", "OLD", now, true)
	c.write(t, c.session())
	c.f.srv.Close()
	out, err := c.svc.ForgetThread(ctx, c.id)
	require.NoError(t, err)
	assert.Equal(t, 1, out.Pending)
	cut, err := memory.CutOf(ctx, c.st.Q, c.id, memory.CutAgent)
	require.NoError(t, err)
	assert.NotNil(t, cut)
	who := caller(c.id, new(prjA))
	code, _, _ := c.do(t, &who, http.MethodPost, "/v1/default/banks/omp/memories/recall", map[string]any{"query": "x"})
	assert.Equal(t, http.StatusServiceUnavailable, code)

	c.newThread(t, "T-0")
	out, err = c.svc.ForgetThread(ctx, "T-0")
	require.NoError(t, err)
	assert.Zero(t, out.Deleted+out.Pending)
	cut, err = memory.CutOf(ctx, c.st.Q, "T-0", memory.CutAgent)
	require.NoError(t, err)
	assert.NotNil(t, cut, "0 条也记下")
}
