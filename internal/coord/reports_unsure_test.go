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

// 投出之后不知道有没有读到的回报（契约见 reportphase.go）。

// unsure 让 chat 的回报投出、应答丢了、收下它的进程也没了：发送队列只能记「不确定」。返回那条回报的正文。
func (s *twoSpaces) unsure(chat apigen.Thread, gen string) string {
	s.t.Helper()
	s.in.set(s.in.hold, chat.ID, true)
	s.endTurn(s.w.ID, gen, "A-FINAL")
	got := s.in.texts(chat.ID)
	require.Len(s.t, got, 1)
	s.exec(s.t, `UPDATE thread_sends SET state = 'returned', unsure = 1 WHERE thread_id = ? AND key = ?`, chat.ID, gen)
	s.in.set(s.in.hold, chat.ID, false)
	return got[0]
}

// told 推进到「待确认」通知投出并被读到，返回 chat 收到的全部正文。
func (s *twoSpaces) told(c *Service, chat apigen.Thread) []string {
	s.t.Helper()
	c.retryReports(s.ctx)
	require.Eventually(s.t, func() bool {
		c.retryReports(s.ctx)
		r, ok := s.reportTo(s.w.ID, chat.ID)
		return ok && r.Phase == phaseCheck && r.NextAt != nil
	}, 5*time.Second, 5*time.Millisecond)
	require.Empty(s.t, s.in.texts(chat.ID))
	s.clk.Add(reportCheckAfter)
	c.retryReports(s.ctx)
	c.retryReports(s.ctx)
	require.Equal(s.t, phaseNoted, s.phase(chat))
	return s.in.texts(chat.ID)
}

func (s *twoSpaces) phase(chat apigen.Thread) string {
	r, ok := s.reportTo(s.w.ID, chat.ID)
	if !ok {
		return "gone"
	}
	return r.Phase
}

// 会话记录追平之后再过一分钟仍没有证据，才告诉协调对话一次；没追平就一直等。重启多少次都不重投、不再提醒；别的消息里引用编号、
// 引用通知都不算读到。证据迟到时自动结清，不发任何东西。
func TestReportUnconfirmed(t *testing.T) {
	s := newTwoSpaces(t)
	gen := s.ask(s.chatA)
	report := s.unsure(s.chatA, gen)
	c := s.restart()

	s.orbs.SetBehind(true)
	for range 3 {
		s.clk.Add(10 * time.Minute)
		c.retryReports(s.ctx)
		time.Sleep(20 * time.Millisecond)
	}
	assert.Empty(t, s.in.texts(s.chatA.ID), "还没追平，不下结论")
	r, ok := s.reportTo(s.w.ID, s.chatA.ID)
	require.True(t, ok)
	assert.Nil(t, r.NextAt, "没有开始计时")
	s.orbs.SetBehind(false)

	got := s.told(c, s.chatA)
	require.Len(t, got, 1)
	b := unwrapReport(t, got[0])
	assert.Equal(t, stateUnconfirmed, b.Outcome)
	for _, want := range []string{gen, s.w.ID, "read_thread threadId=" + s.w.ID, time.UnixMilli(*r.ReportedAt).UTC().Format(time.RFC3339)} {
		assert.Contains(t, b.Error, want)
	}
	assert.NotContains(t, got[0], "A-FINAL")

	c.read(s.ctx, s.chatA.ID, gen+" 是什么？")
	c.read(s.ctx, s.chatA.ID, "> "+report)
	require.NoError(t, tt.Append(s.ctx, s.st, s.chatA.ID, 1, tt.Reply(report, "stop", "")))
	for range 3 {
		c = s.restart()
		s.clk.Add(time.Hour)
		c.retryReports(s.ctx)
	}
	assert.Empty(t, s.in.texts(s.chatA.ID), "只提醒一次")
	assert.Equal(t, phaseNoted, s.phase(s.chatA))
	list := s.call(s.chatA, ToolListThreads, `{}`, true)
	assert.Contains(t, list.Text, `"unconfirmedReport":{"report":"`+gen+`"`)

	c.read(s.ctx, s.chatA.ID, report)
	c.retryReports(s.ctx)
	assert.Equal(t, "gone", s.phase(s.chatA))
	c.retryReports(s.ctx)
	assert.Empty(t, s.in.texts(s.chatA.ID), "它已经读到了，不再说什么")
	assert.NotContains(t, s.call(s.chatA, ToolListThreads, `{}`, true).Text, "unconfirmedReport")
}

// 协调对话又给线程发消息，只结清已经告诉过它的；还没读到、也没告诉过的留着。
func TestNewMessageKeepsUnread(t *testing.T) {
	s := newTwoSpaces(t)
	gen := s.ask(s.chatA)
	s.unsure(s.chatA, gen)
	phases := func() map[string]string {
		rs, err := s.st.Q.ListThreadReports(s.ctx, s.w.ID)
		require.NoError(t, err)
		out := map[string]string{}
		for _, r := range rs {
			out[r.Gen] = r.Phase
		}
		return out
	}
	next := s.ask(s.chatA)
	assert.Equal(t, map[string]string{gen: phaseReport, next: phaseWaiting}, phases())
	s.endTurn(s.w.ID, next, "B-FINAL")
	assertFinal(t, s.in.texts(s.chatA.ID), "B-FINAL")
	require.Eventually(t, func() bool { return len(phases()) == 1 }, 5*time.Second, 5*time.Millisecond)

	require.Len(t, s.told(s.restart(), s.chatA), 1)
	last := s.ask(s.chatA)
	assert.Equal(t, map[string]string{last: phaseWaiting}, phases())
}

// 两个协调对话一个读到、一个没读到：互不影响。
func TestReportUnconfirmedPerReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	genA, genB := s.ask(s.chatA), s.ask(s.chatB)
	s.unsure(s.chatA, genA)
	s.endTurn(s.w.ID, genB, "B-FINAL")
	s.consumed(s.chatB)
	assertFinal(t, s.in.texts(s.chatB.ID), "B-FINAL")
	require.Len(t, s.told(s.restart(), s.chatA), 1)
	assert.Empty(t, s.in.texts(s.chatB.ID))
}

// 几份一起没法确认（升级时留下的也是这样）：合成一条，各自结清。
func TestReportsUnconfirmedTogether(t *testing.T) {
	s := newTwoSpaces(t)
	gen := s.ask(s.chatA)
	report := s.unsure(s.chatA, gen)
	for _, g := range []string{"rep_old_1", "rep_old_2"} { // 升级前投出的：没有写出记录
		w := s.threadOn(s.newOrb(), "", "", s.a.ID)
		at := s.c.nowMs()
		require.NoError(t, s.st.Q.UpsertThreadReport(s.ctx, db.UpsertThreadReportParams{ThreadID: w.ID, ReportTo: s.chatA.ID, RequestedAt: at, Gen: g}))
		s.exec(t, `UPDATE thread_reports SET phase = 'report', sent_at = ?, reported_at = ? WHERE gen = ?`, at, at, g)
		s.exec(t, `INSERT INTO thread_sends (thread_id, key, rev, created_at, state, origin, peer, unsure) VALUES (?, ?, 0, ?, 'returned', 1, ?, 1)`, s.chatA.ID, g, at, w.ID)
	}
	got := s.told(s.restart(), s.chatA)
	require.Len(t, got, 1)
	for _, g := range []string{gen, "rep_old_1", "rep_old_2"} {
		assert.Contains(t, got[0], g)
	}
	c := s.restart()
	c.read(s.ctx, s.chatA.ID, report)
	c.retryReports(s.ctx)
	var left int
	require.NoError(t, s.st.DB.QueryRow(`SELECT COUNT(*) FROM thread_reports WHERE phase = 'noted'`).Scan(&left))
	assert.Equal(t, 2, left, "其中一份有了证据，只结清它")
}

// 「待确认」通知自己投不出去的退避重投，不产生新的登记；它自己也不确定时不再发第二条。
func TestUnconfirmedNoteDelivery(t *testing.T) {
	s := newTwoSpaces(t)
	gen := s.ask(s.chatA)
	s.unsure(s.chatA, gen)
	c := s.restart()
	c.retryReports(s.ctx)
	require.Eventually(t, func() bool { r, _ := s.reportTo(s.w.ID, s.chatA.ID); return r.NextAt != nil }, 5*time.Second, 5*time.Millisecond)
	s.clk.Add(reportCheckAfter)
	s.in.set(s.in.fail, s.chatA.ID, true)
	c.retryReports(s.ctx)
	require.Eventually(t, func() bool { r, _ := s.reportTo(s.w.ID, s.chatA.ID); return r.Phase == phaseNote && r.NextAt != nil }, 5*time.Second, 5*time.Millisecond)
	first := s.in.texts(s.chatA.ID)
	require.Len(t, first, 1)

	s.in.set(s.in.fail, s.chatA.ID, false)
	s.in.set(s.in.hold, s.chatA.ID, true)
	s.clk.Add(reportBackoffBase + time.Second)
	c.retryReports(s.ctx)
	assert.Equal(t, first, s.in.texts(s.chatA.ID))
	s.exec(t, `UPDATE thread_sends SET state = 'returned', unsure = 1 WHERE thread_id = ?`, s.chatA.ID)
	for range 3 {
		c = s.restart()
		s.clk.Add(time.Hour)
		c.retryReports(s.ctx)
	}
	assert.Empty(t, s.in.texts(s.chatA.ID))
	assert.Equal(t, phaseNoted, s.phase(s.chatA))
	rs, err := s.st.Q.ListThreadReports(s.ctx, s.w.ID)
	require.NoError(t, err)
	assert.Len(t, rs, 1)
}

// 说了「结果未确认」之后找到了那个回合的结束记录：发一条更正，写明更正的是哪一份，只发一次。
func TestReportOutcomeCorrectedOnce(t *testing.T) {
	s := newRecoveredTurns(t)
	text := s.wrote(s.chatA, "rep_a", "go")
	s.happens(threads.StateIdle, tt.User(text), tt.Reply("A-PART", "toolUse", ""))
	s.clk.Add(2 * reportRestedAfter)
	s.c.settleRestedReports(s.ctx)
	s.assertUnconfirmed(s.one(s.chatA), "rep_a")
	s.happens(threads.StateIdle, tt.Reply("A-FINAL", "stop", ""))
	require.Eventually(t, func() bool { return s.phase(s.chatA) == "gone" }, 5*time.Second, 5*time.Millisecond)
	got := s.in.texts(s.chatA.ID)
	assertFinal(t, got, "A-FINAL")
	assert.Contains(t, unwrapReport(t, got[0]).Corrects, "rep_a")
	s.happens(threads.StateIdle, tt.User("later"), tt.Reply("B-TEXT", "stop", ""))
	s.restart().retryReports(s.ctx)
	assert.Empty(t, s.in.texts(s.chatA.ID))
}
