package coord

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// broken 让查找回合结局的读库在 fn 期间失败。
func (e *env) broken(fn func()) {
	e.t.Helper()
	e.exec(e.t, `ALTER TABLE tagged_inputs RENAME TO tagged_inputs_gone`)
	fn()
	e.exec(e.t, `ALTER TABLE tagged_inputs_gone RENAME TO tagged_inputs`)
}

// 重启后无关的技能回合成功或失败：不带它的正文与状态。
func TestReportInterruptedBySkill(t *testing.T) {
	for state, reply := range map[string]tt.Step{
		threads.StateIdle:  tt.Reply("B-TEXT", "stop", ""),
		threads.StateError: tt.Reply("B-TEXT", "error", "B-ERR"),
	} {
		s := newRecoveredTurns(t)
		text := s.wrote(s.chatA, "rep_a", "go")
		s.happens(state, tt.User(text), tt.Reply("A-PART", "toolUse", ""), tt.Skill(false), reply)
		s.assertUnconfirmed(s.one(s.chatA), "rep_a")
	}
}

// 读库临时失败不说明回合没有结束记录：什么也不发、登记留着，恢复后照实回报。
func TestReportKeptWhenLookupFails(t *testing.T) {
	final := []tt.Step{tt.Reply("A-FINAL", "stop", "")}
	check := func(s *recoveredTurns, during func()) {
		t.Helper()
		s.broken(during)
		assert.Empty(t, s.in.texts(s.chatA.ID))
		r, ok := s.reportTo(s.w.ID, s.chatA.ID)
		require.True(t, ok, "登记还在")
		assert.Zero(t, r.Attempts)
	}

	// 状态与条目事件、静止后的补扫
	s := newRecoveredTurns(t)
	text := s.wrote(s.chatA, "rep_a", "go")
	check(s, func() {
		s.happens(threads.StateIdle, append([]tt.Step{tt.User(text)}, final...)...)
		s.rested(s.w.ID)
		s.c.settleRestedReports(s.ctx)
	})
	s.c.settleRestedReports(s.ctx)
	assertFinal(t, []string{s.one(s.chatA)}, "A-FINAL")

	// 退避后的重投
	s = newRecoveredTurns(t)
	s.in.set(s.in.fail, s.chatA.ID, true)
	text = s.wrote(s.chatA, "rep_a", "go")
	s.happens(threads.StateIdle, append([]tt.Step{tt.User(text)}, final...)...)
	s.deferred(s.chatA)
	s.in.texts(s.chatA.ID)
	s.in.set(s.in.fail, s.chatA.ID, false)
	s.clk.Add(reportBackoffMax)
	s.broken(func() { s.c.retryReports(s.ctx) })
	assert.Empty(t, s.in.texts(s.chatA.ID))
	s.c.retryReports(s.ctx)
	assertFinal(t, []string{s.one(s.chatA)}, "A-FINAL")

	// 本进程看到回合结束、却没看到正文
	s = newRecoveredTurns(t)
	gen := s.ask(s.chatA)
	r, _ := s.reportTo(s.w.ID, s.chatA.ID)
	text = `[Oryn message from Space "S" (` + s.chatA.ID + `) — sent by an agent, not typed by the owner]` + "\ngo"
	require.NoError(t, tt.Written(s.ctx, s.st, s.w.ID, gen, text))
	require.NoError(t, tt.Append(s.ctx, s.st, s.w.ID, r.RequestedAt+1, tt.User(text), final[0]))
	check(s, func() {
		s.c.TurnEnded(threads.TurnEvent{ThreadID: s.w.ID, Tag: gen, Status: threads.TurnCompleted})
		s.c.processReports(s.ctx)
	})
	s.c.EntriesAppended(s.w.ID)
	s.c.processReports(s.ctx)
	assertFinal(t, []string{s.one(s.chatA)}, "A-FINAL")
}

// 重启前投出的回报：对方已经收下的只消费登记，还没有结果的等着，确定没送达的恰好再投一次。
func TestReportRedeliveredOnlyIfNotReceived(t *testing.T) {
	for _, tc := range []struct {
		state string
		sent  int
		kept  bool
	}{{"done", 0, false}, {"queued", 0, true}, {"written", 0, true}, {"accepted", 0, true}, {"returned", 1, false}} {
		t.Run(tc.state, func(t *testing.T) {
			s := newRecoveredTurns(t)
			s.in.set(s.in.hold, s.chatA.ID, true)
			text := s.wrote(s.chatA, "rep_a", "go")
			s.happens(threads.StateIdle, tt.User(text), tt.Reply("A-FINAL", "stop", ""))
			require.Len(t, s.in.texts(s.chatA.ID), 1)
			frame := []byte(`{"type":"prompt","message":"report"}`)
			require.NoError(t, s.st.Q.InsertThreadSend(s.ctx, db.InsertThreadSendParams{ThreadID: s.chatA.ID, Key: "rep_a", State: tc.state, Frame: frame, Attachments: "[]", Peer: s.w.ID, CreatedAt: 1}))
			if tc.state == "done" || tc.state == "returned" {
				s.exec(t, `UPDATE thread_sends SET frame = NULL WHERE key = 'rep_a'`)
			}
			s.in.set(s.in.hold, s.chatA.ID, false)

			s.clk.Add(time.Second)
			c2 := New(Config{Now: s.clk.Now, PublicURL: "https://oryn.test/"}, s.st, s.th, nil, hostStub{}, s.sched)
			c2.autoDeliver = s.in.deliver
			c2.retryReports(s.ctx)
			assert.Len(t, s.in.texts(s.chatA.ID), tc.sent)
			if !tc.kept {
				s.consumed(s.chatA)
				return
			}
			_, ok := s.reportTo(s.w.ID, s.chatA.ID)
			assert.True(t, ok)
			s.exec(t, `UPDATE thread_sends SET state = 'done', frame = NULL WHERE key = 'rep_a'`) // 发送队列有了结果
			c2.retryReports(s.ctx)
			assert.Empty(t, s.in.texts(s.chatA.ID))
			s.consumed(s.chatA)
		})
	}
}

// A 的投递已经执行完、B 的还排着时重启：A 收到自己的终态，B 不会被当成中断；B 执行完后照常收到。
func TestReportWhileOtherStillQueued(t *testing.T) {
	s := newRecoveredTurns(t)
	head := func(c apigen.Thread) string {
		return `[Oryn message from Space "S" (` + c.ID + `) — sent by an agent, not typed by the owner]` + "\ngo"
	}
	textA := s.wrote(s.chatA, "rep_a", "go")
	require.NoError(t, s.st.Q.UpsertThreadReport(s.ctx, db.UpsertThreadReportParams{ThreadID: s.w.ID, ReportTo: s.chatB.ID, RequestedAt: s.c.nowMs(), Gen: "rep_b"}))
	require.NoError(t, s.st.Q.InsertThreadSend(s.ctx, db.InsertThreadSendParams{ThreadID: s.w.ID, Key: "snd_b", State: "queued", Frame: []byte(`{"type":"prompt"}`),
		Attachments: "[]", Tag: "rep_b", Peer: s.chatB.ID, CreatedAt: s.c.nowMs()}))
	s.happens(threads.StateIdle, tt.User(textA), tt.Reply("FOR-A", "stop", ""))
	assertFinal(t, []string{s.one(s.chatA)}, "FOR-A") // one 里已推进到静止补扫
	assert.Empty(t, s.in.texts(s.chatB.ID))
	_, ok := s.reportTo(s.w.ID, s.chatB.ID)
	require.True(t, ok)

	require.NoError(t, tt.Written(s.ctx, s.st, s.w.ID, "rep_b", head(s.chatB)))
	s.happens(threads.StateIdle, tt.User(head(s.chatB)), tt.Reply("FOR-B", "stop", ""))
	assertFinal(t, []string{s.one(s.chatB)}, "FOR-B")
}

// 续投前按原来派发它的协调对话核对范围：登记被同一个协调对话的新消息替换、对话已删除、Space 换了项目都一样。
func TestMayResumeByDispatcher(t *testing.T) {
	s := newTwoSpaces(t)
	old := s.ask(s.chatB)
	s.ask(s.chatB)
	assert.True(t, s.c.MayResume(s.ctx, s.w.ID, s.chatB.ID, old))
	s.exec(t, `UPDATE spaces SET project_id = NULL WHERE id = ?`, s.b.ID)
	assert.False(t, s.c.MayResume(s.ctx, s.w.ID, s.chatB.ID, old), "登记已被替换，仍按 B 现在的范围")
	assert.True(t, s.c.MayResume(s.ctx, s.w.ID, s.chatA.ID, "rep_any"))
	assert.False(t, s.c.MayResume(s.ctx, s.chatB.ID, s.w.ID, ""), "要送给 B 的回报")
	assert.True(t, s.c.MayResume(s.ctx, s.chatA.ID, s.w.ID, ""))
	s.exec(t, `DELETE FROM threads WHERE id = ?`, s.chatA.ID)
	assert.False(t, s.c.MayResume(s.ctx, s.w.ID, s.chatA.ID, "rep_any"), "派发它的对话已经删除")
}
