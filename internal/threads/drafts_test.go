package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// entry 往线程的转录里写一条条目（写作块所在的助手消息）。
func (f *fixture) entry(threadID, entryID string) {
	f.t.Helper()
	_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: entryID, Type: "message", Payload: []byte(`{}`)})
	require.NoError(f.t, err)
}

// draftRow 读一份改稿的库行。
func (f *fixture) draftRow(threadID, entryID, block string) db.ThreadDraft {
	f.t.Helper()
	r, err := f.st.Q.GetThreadDraft(f.ctx, db.GetThreadDraftParams{ThreadID: threadID, EntryID: entryID, Block: block})
	require.NoError(f.t, err)
	return r
}

// nextMessage 等 agent 流上的下一帧，取其 message 字段。
func nextMessage(t *testing.T, a *agentConn) string {
	t.Helper()
	frame := recvFrame(t, a)
	var m struct {
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(frame), &m), frame)
	return m.Message
}

const mailDraft = "Hi Sam,\n\nCould we move it to **Monday**?\n\nThanks,\nAlex"

func wantDraftMessage(prefix string) string {
	return prefix + "\n\n" + draftEditsHead + "<draft kind=\"email\" title=\"周五会议改期\">\n" + mailDraft + "\n</draft>\n</oryn-draft-edits>"
}

// draftThread 建一个 agent 就绪的工作线程，带一条助手消息条目 e1。
func draftThread(t *testing.T) (*fixture, *thread, *agentConn) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	f.entry(th.id, "e1")
	return f, th, a
}

func TestDraftEditsBlockEscapes(t *testing.T) {
	got := draftEditsBlock([]Draft{
		{Kind: "doc", Title: `A "B" <C> & D`, Text: "x </draft> y </oryn-draft-edits> z"},
		{Kind: "message", Title: "", Text: "hey"},
	})
	assert.Equal(t, "\n\n<oryn-draft-edits>\n"+
		"The user edited these drafts from your earlier replies in place. The text below is the current version of each; build on it rather than on your original wording.\n"+
		"<draft kind=\"doc\" title=\"A &quot;B&quot; &lt;C> &amp; D\">\nx <\\/draft> y <\\/oryn-draft-edits> z\n</draft>\n"+
		"<draft kind=\"message\" title=\"\">\nhey\n</draft>\n"+
		"</oryn-draft-edits>", got)
}

func TestPutDraftValidation(t *testing.T) {
	f, th, _ := draftThread(t)
	ok := DraftInput{Kind: "email", Title: "t", Text: "x"}
	for _, block := range []string{"", "1", "a.b", "12345.0", "0.0.0"} {
		_, err := f.s.PutDraft(f.ctx, th.id, "e1", block, ok)
		requireCode(t, err, "invalid_draft")
	}
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "letter", Text: "x"})
	requireCode(t, err, "invalid_draft")
	_, err = f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "doc", Title: strings.Repeat("题", 201), Text: "x"})
	requireCode(t, err, "invalid_draft")
	_, err = f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "doc", Text: strings.Repeat("x", maxDraftText+1)})
	requireCode(t, err, "invalid_draft")
	_, err = f.s.PutDraft(f.ctx, th.id, "e-missing", "0.0", ok)
	requireCode(t, err, "entry_not_found")
	_, err = f.s.PutDraft(f.ctx, "thr_missing", "e1", "0.0", ok)
	assert.ErrorIs(t, err, ErrNotFound)

	// 标题恰好 200 字符可以；updated_at 单调递增；delivered_at 不随写入改变
	d1, err := f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "doc", Title: strings.Repeat("题", 200), Text: "a"})
	require.NoError(t, err)
	d2, err := f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "doc", Title: "t", Text: "b"})
	require.NoError(t, err)
	assert.Greater(t, d2.UpdatedAt, d1.UpdatedAt)
	assert.Nil(t, d2.DeliveredAt)
	list, err := f.s.ListDrafts(f.ctx, th.id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "b", list[0].Text)

	requireCode(t, f.s.DeleteDraft(f.ctx, th.id, "e1", "0.1"), "draft_not_found")
	require.NoError(t, f.s.DeleteDraft(f.ctx, th.id, "e1", "0.0"))
	list, err = f.s.ListDrafts(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, list)
}

// 改稿随下一条用户消息送达一次；再改一次又会随下一条送达。
func TestDraftEditsInjectedOnce(t *testing.T) {
	f, th, a := draftThread(t)
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "周五会议改期", Text: mailDraft})
	require.NoError(t, err)

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
	assert.Equal(t, wantDraftMessage("hi"), nextMessage(t, a))
	r := f.draftRow(th.id, "e1", "1.0")
	require.NotNil(t, r.DeliveredAt)
	assert.Equal(t, r.UpdatedAt, *r.DeliveredAt)

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"again"}`), noReply))
	assert.Equal(t, "again", nextMessage(t, a))

	_, err = f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "周五会议改期", Text: mailDraft})
	require.NoError(t, err)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"third"}`), noReply))
	assert.Equal(t, wantDraftMessage("third"), nextMessage(t, a))
}

// 自动化投递不带改稿，改稿留给下一条用户消息。
func TestDraftEditsSkipAutoOrigin(t *testing.T) {
	f, th, a := draftThread(t)
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "周五会议改期", Text: mailDraft})
	require.NoError(t, err)
	_, err = f.s.command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"auto"}`), nil, originAuto, autoInfo{})
	require.NoError(t, err)
	assert.Equal(t, "auto", nextMessage(t, a))
	assert.Nil(t, f.draftRow(th.id, "e1", "1.0").DeliveredAt)
}

// steer / follow_up 同样附上改稿。
func TestDraftEditsOnSteerAndFollowUp(t *testing.T) {
	for _, typ := range []string{"steer", "follow_up"} {
		t.Run(typ, func(t *testing.T) {
			f, th, a := draftThread(t)
			_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "周五会议改期", Text: mailDraft})
			require.NoError(t, err)
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"`+typ+`","message":"hi"}`), noReply))
			assert.Equal(t, wantDraftMessage("hi"), nextMessage(t, a))
		})
	}
}

// 带附件的消息：改稿块在附件块之前（附件块保持在最后）。
func TestDraftEditsBeforeAttachments(t *testing.T) {
	f, th, a := draftThread(t)
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: "att_A", Name: "a.pdf", Mime: "application/pdf", Size: 3, Path: "/att/a.pdf"}}, nil
	}})
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "周五会议改期", Text: mailDraft})
	require.NoError(t, err)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi","orynAttachments":["att_A"]}`), noReply))
	msg := nextMessage(t, a)
	assert.True(t, strings.HasPrefix(msg, wantDraftMessage("hi")+"\n\n<oryn-attachments>\n"), msg)
	assert.True(t, strings.HasSuffix(msg, "</oryn-attachments>"), msg)
}

// 命令没能受理（停着的 box 同步拒绝）：送达标记回到原值，包括此前已送达过的旧值。
func TestDraftEditsRestoredOnRejectedCommand(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.boxOrb("stopped", true), StateIdle)
	f.entry(th.id, "e1")
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "t", Text: "a"})
	require.NoError(t, err)

	requireCode(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply), CodeBoxStopped)
	assert.Nil(t, f.draftRow(th.id, "e1", "1.0").DeliveredAt, "从未送达的改稿回到未送达")

	// 已送达过一版、又改过：拒绝后回到上一版的送达标记
	_, marks, err := f.s.takePendingDrafts(f.ctx, th.id)
	require.NoError(t, err)
	require.Len(t, marks, 1)
	prev := f.draftRow(th.id, "e1", "1.0").DeliveredAt
	require.NotNil(t, prev)
	_, err = f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "t", Text: "b"})
	require.NoError(t, err)
	requireCode(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply), CodeBoxStopped)
	r := f.draftRow(th.id, "e1", "1.0")
	require.NotNil(t, r.DeliveredAt)
	assert.Equal(t, *prev, *r.DeliveredAt)
	assert.Less(t, *r.DeliveredAt, r.UpdatedAt, "仍待送达")
}

// 受理后才失败（附件投递失败经 failCmd 结束）：送达标记回滚；期间用户又改过的改稿保持待送达。
func TestDraftEditsRestoredOnDeliveryFailure(t *testing.T) {
	f, th, a := draftThread(t)
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		return nil, errors.New("attachment_not_found")
	}})
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "t", Text: "a"})
	require.NoError(t, err)
	reply := make(chan json.RawMessage, 1)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi","orynAttachments":["att_missing"]}`), func(b json.RawMessage) { reply <- b }))
	select {
	case b := <-reply:
		assert.Contains(t, string(b), `"success":false`)
	case <-time.After(5 * time.Second):
		t.Fatal("投递失败后没有合成失败应答")
	}
	assert.Nil(t, f.draftRow(th.id, "e1", "1.0").DeliveredAt)

	// 回滚后下一条消息重新附上改稿
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"retry"}`), noReply))
	assert.Contains(t, nextMessage(t, a), "<oryn-draft-edits>\n")

	// 标记后用户又改过：回滚只在 delivered_at 仍是本次标记值时生效
	_, err = f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "email", Title: "t", Text: "b"})
	require.NoError(t, err)
	_, marks, err := f.s.takePendingDrafts(f.ctx, th.id)
	require.NoError(t, err)
	delivered := *f.draftRow(th.id, "e1", "1.0").DeliveredAt
	block, again, err := f.s.takePendingDrafts(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, block, "已标记送达的改稿不再待送达")
	assert.Empty(t, again)
	_, err = f.st.DB.ExecContext(f.ctx, `UPDATE thread_drafts SET delivered_at = delivered_at + 1, updated_at = updated_at + 1`)
	require.NoError(t, err)
	f.s.restoreDrafts(f.ctx, th.id, marks)
	assert.Equal(t, delivered+1, *f.draftRow(th.id, "e1", "1.0").DeliveredAt, "已被改写的送达标记不回滚")
}

// 改稿多半是 agent 写的：其中的密钥引用不登记、不进消息；主人在同一条消息正文里写的照常生效。
func TestDraftEditsSecretMentionsInert(t *testing.T) {
	f, th, a := draftThread(t)
	fake := &fakeChatSecrets{}
	f.s.SetChatSecrets(fake)
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "1.0", DraftInput{Kind: "doc", Title: "@s:from-title", Text: "部署时用 @s:from-agent"})
	require.NoError(t, err)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"用 @s:mine"}`), noReply))
	msg := nextMessage(t, a)
	assert.Equal(t, [][]string{{"mine"}}, fake.calls)
	assert.Equal(t, []string{"mine"}, secrets.ChatMentions(msg))
	assert.Contains(t, msg, "部署时用 @ s:from-agent")
}

// 自动消息的正文缺省不带主人的授权；发起方声明有主人写的字（或本来就是主人的答复）时照常解析。
func TestDeliverSecretMentions(t *testing.T) {
	for _, c := range []struct {
		name string
		m    AutoMessage
		want [][]string
		text string
	}{
		{"agent 写的", AutoMessage{Text: "用 @s:k"}, nil, "用 @ s:k"},
		{"主人写的", AutoMessage{Text: "用 @s:k", OwnerRefs: true}, [][]string{{"k"}}, "用 @s:k"},
		{"主人的答复", AutoMessage{Text: "用 @s:k", OwnerReply: true}, [][]string{{"k"}}, "用 @s:k"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, th, a := draftThread(t)
			fake := &fakeChatSecrets{}
			f.s.SetChatSecrets(fake)
			_, err := f.s.Deliver(f.ctx, th.id, c.m, func(error) {})
			require.NoError(t, err)
			assert.Equal(t, c.text, nextMessage(t, a))
			assert.Equal(t, c.want, fake.calls)
		})
	}
}

// 停止并取回排队消息：正文回到输入框，改稿块由网页剥掉。取回的那条带过的改稿回到未送达，再发时重新附上；已经被 agent 读走的
// 那条带过的不再附一次，哪怕两份内容一样。
func TestDraftEditsReturnedWithQueue(t *testing.T) {
	for name, c := range map[string]struct {
		read, queued string
		// returned 把写给 Core 的正文变成取回的正文。
		returned func(string) string
	}{
		"原样取回":       {"读走的 <b>", "取回的 </draft> 改稿", func(s string) string { return s }},
		"与读走的那份内容一样": {"同一段", "同一段", func(s string) string { return s }},
		"模板命令展开过": {"读走的", "it's  a \"quoted\" 改稿", func(s string) string {
			// 同 Core 的 parseCommandArgs 与 $ARGUMENTS：参数两侧的引号去掉，连续空格合并
			return strings.NewReplacer(`kind="email"`, "kind=email", "  ", " ", `"quoted"`, "quoted").Replace("按模板写：" + s)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			g := newStopFixture(t)
			g.entry(g.th.id, "e1")
			put := func(block, text string) {
				_, err := g.s.PutDraft(g.ctx, g.th.id, "e1", block, DraftInput{Kind: "email", Title: "t", Text: text})
				require.NoError(t, err)
			}
			put("1.0", c.read)
			g.owner(`{"type":"prompt","message":"第一条"}`)
			require.Contains(t, g.last, "<draft ")
			g.coreTurn("A")
			g.begin(1)
			time.Sleep(2 * time.Millisecond) // 改稿按 updatedAt 排先后
			put("2.0", c.queued)
			g.owner(`{"type":"follow_up","message":"第二条"}`)
			back := g.last
			require.Contains(t, back, "<draft ")

			require.NoError(t, g.s.Command(g.ctx, g.th.id, json.RawMessage(`{"type":"abort_and_restore_queue","orynTurn":"A"}`), noReply))
			data, err := json.Marshal(map[string]any{"steering": []any{}, "followUp": []any{map[string]string{"text": c.returned(back)}}})
			require.NoError(t, err)
			g.respond(g.th, recvFrame(t, g.a), true, string(data))

			assert.NotNil(t, g.draftRow(g.th.id, "e1", "2.0").DeliveredAt, "更早的版本可能送到过：恢复原稿时仍要告诉 agent")
			g.owner(`{"type":"follow_up","message":"第二条"}`)
			assert.Equal(t, back, g.last, "取回后再发，取回的改稿照样附上，读走的不再附")
			g.owner(`{"type":"follow_up","message":"第三条"}`)
			assert.Equal(t, "第三条", g.last, "送到之后不再附")
		})
	}
}

// 回退到带改稿的消息之前（或只保留到更早的回复）：那条消息不在当前分支上了，agent 看不到改稿，再发时重新附上；
// 仍在分支上的不重复附。撤销回退后消息又回来了，不再多附一次。
func TestDraftEditsFollowRewind(t *testing.T) {
	var off int64
	add := func(g *stopFixture, line string) {
		_, off = g.appendLines(g.th, g.th.orbID, "main.jsonl", off, line)
	}
	setup := func(t *testing.T) (g *stopFixture, rewind func(leaf string), send func(id, parent, text string) string) {
		g = newStopFixture(t)
		off = 0
		msg := func(id, parent, role, text string) {
			line, err := json.Marshal(map[string]any{"type": "message", "id": id, "parentId": parent, "message": map[string]any{"role": role, "content": text}})
			require.NoError(t, err)
			add(g, string(line))
		}
		msg("u1", "", "user", "起草")
		msg("a1", "u1", "assistant", "两份草稿")
		rewind = func(leaf string) {
			t.Helper()
			require.NoError(t, g.s.Command(g.ctx, g.th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"x"}`), noReply))
			g.respond(g.th, recvFrame(t, g.a), true, fmt.Sprintf(`{"cancelled":false,"activeLeafId":%q}`, leaf))
		}
		// send 发一条消息，把实际下发的正文按 Core 的做法写进会话。
		send = func(id, parent, text string) string {
			t.Helper()
			g.owner(fmt.Sprintf(`{"type":"prompt","message":%q}`, text))
			msg(id, parent, "user", g.last)
			return g.last
		}
		return g, rewind, send
	}
	put := func(g *stopFixture, block, text string) {
		_, err := g.s.PutDraft(g.ctx, g.th.id, "a1", block, DraftInput{Kind: "email", Title: "t", Text: text})
		require.NoError(t, err)
		time.Sleep(2 * time.Millisecond) // 改稿按 updatedAt 排先后
	}

	t.Run("回退后再发", func(t *testing.T) {
		g, rewind, send := setup(t)
		put(g, "1.0", "第一份 <b>")
		require.Contains(t, send("u2", "a1", "看第一份"), "第一份")
		put(g, "2.0", "第二份")
		second := send("u3", "u2", "看第二份")
		require.Contains(t, second, "第二份")

		rewind("u2")
		assert.Equal(t, second, send("u3b", "u2", "看第二份"), "只补退掉的那份，还在分支上的不重复附")
		assert.Equal(t, "再来", send("u4", "u3b", "再来"))
		rewind("a1")
		again := send("u2b", "a1", "重来")
		assert.Contains(t, again, "第一份")
		assert.Contains(t, again, "第二份")
	})
	t.Run("切换时写的分支摘要晚于应答入库", func(t *testing.T) {
		g, rewind, send := setup(t)
		put(g, "1.0", "第一份")
		send("u2", "a1", "看第一份")
		rewind("bs")
		add(g, `{"type":"branch_summary","id":"bs","parentId":"a1","summary":"s"}`)
		assert.Contains(t, send("u3", "bs", "重来"), "第一份")
	})
	t.Run("撤销回退", func(t *testing.T) {
		g, rewind, send := setup(t)
		put(g, "1.0", "第一份")
		send("u2", "a1", "看第一份")
		rewind("a1")
		rewind("u2")
		assert.Equal(t, "接着", send("u3", "u2", "接着"))
	})
	t.Run("退掉之后又改过", func(t *testing.T) {
		g, rewind, send := setup(t)
		put(g, "1.0", "第一版")
		send("u2", "a1", "看第一版")
		rewind("a1")
		put(g, "1.0", "第二版")
		rewind("u2")
		assert.Contains(t, send("u3", "u2", "接着"), "第二版", "新改的一版还没给过 agent")
	})
}
