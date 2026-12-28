package coord

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// recoveredTurns 是控制面重启后的两个协调对话与它们共同的线程：登记和写出记录都在，内存里的标签没有了。
type recoveredTurns struct {
	*twoSpaces
	at int64
}

func newRecoveredTurns(t *testing.T) *recoveredTurns {
	return &recoveredTurns{twoSpaces: newTwoSpaces(t)}
}

// wrote 登记 chat 的一次投递，并记下它写给了 agent；返回投递的正文。
func (s *recoveredTurns) wrote(chat apigen.Thread, gen, text string) string {
	s.t.Helper()
	text = `[Oryn message from Space "S" (` + chat.ID + `) — sent by an agent, not typed by the owner]` + "\n" + text
	require.NoError(s.t, s.st.Q.UpsertThreadReport(s.ctx, db.UpsertThreadReportParams{ThreadID: s.w.ID, ReportTo: chat.ID, RequestedAt: s.c.nowMs(), Gen: gen}))
	require.NoError(s.t, tt.Written(s.ctx, s.st, s.w.ID, gen, text))
	return text
}

// happens 写入会话条目，再报一次线程进入 state。
func (s *recoveredTurns) happens(state string, steps ...tt.Step) {
	s.t.Helper()
	s.at += 100
	require.NoError(s.t, tt.Append(s.ctx, s.st, s.w.ID, s.c.nowMs()+s.at, steps...))
	s.exec(s.t, `UPDATE threads SET state = ?, state_changed_at = ? WHERE id = ?`, state, s.c.nowMs(), s.w.ID)
	s.c.StateChanged(threads.StateEvent{ThreadID: s.w.ID, Prev: threads.StateWorking, State: state, PromptError: state == threads.StateError})
	s.c.EntriesAppended(s.w.ID)
	s.c.processReports(s.ctx)
}

// one 是 chat 恰好收到的那一条；过后再怎么推动都没有第二条。
func (s *recoveredTurns) one(chat apigen.Thread) string {
	s.t.Helper()
	s.consumed(chat)
	got := s.in.texts(chat.ID)
	require.Len(s.t, got, 1)
	s.rested(s.w.ID)
	s.c.settleRestedReports(s.ctx)
	s.c.retryReports(s.ctx)
	s.happens(threads.StateIdle)
	assert.Empty(s.t, s.in.texts(chat.ID), "只结算一次")
	return got[0]
}

func (s *recoveredTurns) assertUnconfirmed(text, gen string) {
	s.t.Helper()
	assert.Contains(s.t, text, "[Oryn thread report · automatic] "+s.w.ID+" is now unknown ("+gen+").\n")
	assert.Contains(s.t, text, `"outcome":"unknown"`)
	assert.Contains(s.t, text, "结果未确认：该回合中断，没有结束记录")
	assert.Contains(s.t, text, "threadId="+s.w.ID)
	for _, bad := range []string{"B-TEXT", "B-ERR", "completed", "is now error", "is now idle"} {
		assert.NotContains(s.t, text, bad)
	}
}

// A 的回合中断、没有结束记录，重启后无关的 B 回合成功或失败：A 得到「未确认」，不带 B 的正文与状态。
func TestReportInterruptedTurn(t *testing.T) {
	for state, reply := range map[string]tt.Step{
		threads.StateIdle:  tt.Reply("B-TEXT", "stop", ""),
		threads.StateError: tt.Reply("B-TEXT", "error", "B-ERR"),
	} {
		s := newRecoveredTurns(t)
		text := s.wrote(s.chatA, "rep_a", "go")
		s.happens(state, tt.User(text), tt.Reply("A-PART", "toolUse", ""), tt.User("owner's own"), reply)
		s.assertUnconfirmed(s.one(s.chatA), "rep_a")

		// B 的条目比状态晚到：先不下结论
		s = newRecoveredTurns(t)
		text = s.wrote(s.chatA, "rep_a", "go")
		s.happens(state, tt.User(text), tt.Reply("A-PART", "toolUse", ""))
		assert.Empty(t, s.in.texts(s.chatA.ID), state)
		s.happens(state, tt.User("owner's own"), reply)
		s.assertUnconfirmed(s.one(s.chatA), "rep_a")

		// 首次投递失败、重投时也一样
		s = newRecoveredTurns(t)
		s.in.set(s.in.fail, s.chatA.ID, true)
		text = s.wrote(s.chatA, "rep_a", "go")
		s.happens(state, tt.User(text), tt.User("owner's own"), reply)
		s.deferred(s.chatA)
		s.in.texts(s.chatA.ID)
		s.in.set(s.in.fail, s.chatA.ID, false)
		s.clk.Add(reportBackoffMax)
		s.c.retryReports(s.ctx)
		s.assertUnconfirmed(s.one(s.chatA), "rep_a")
	}
}

// 之后再没有别的回合：线程静止一阵后也要有回报，不会永远等着；还在跑时不下结论。
func TestReportInterruptedTurnAlone(t *testing.T) {
	s := newRecoveredTurns(t)
	text := s.wrote(s.chatA, "rep_a", "go")
	s.happens(threads.StateIdle, tt.User(text), tt.Reply("A-PART", "toolUse", ""))
	s.c.settleRestedReports(s.ctx)
	assert.Empty(t, s.in.texts(s.chatA.ID), "刚静止，条目可能还在路上")
	s.exec(t, `UPDATE threads SET state = 'working' WHERE id = ?`, s.w.ID)
	s.clk.Add(2 * reportRestedAfter)
	s.c.settleRestedReports(s.ctx)
	assert.Empty(t, s.in.texts(s.chatA.ID), "还在跑")
	s.exec(t, `UPDATE threads SET state = 'idle' WHERE id = ?`, s.w.ID)
	s.c.settleRestedReports(s.ctx)
	s.assertUnconfirmed(s.one(s.chatA), "rep_a")
}

// 回合中有主人插话、或崩溃后被自动续跑接上：仍归 A，取最终结果，只结算一次。
func TestReportSameTurn(t *testing.T) {
	part := tt.Reply("A-PART", "toolUse", "")
	for name, rest := range map[string][]tt.Step{
		"插话": {part, tt.Steer("owner's hint"), tt.Reply("A-FINAL", "stop", "")},
		"续跑": {part, tt.Crash(), tt.Reply("", "aborted", "exited"), tt.Custom("session_activation"), tt.Resume(), tt.Reply("A-FINAL", "stop", "")},
	} {
		s := newRecoveredTurns(t)
		text := s.wrote(s.chatA, "rep_a", "go")
		s.happens(threads.StateIdle, append([]tt.Step{tt.User(text)}, append(rest, tt.User("later"), tt.Reply("B-TEXT", "stop", ""))...)...)
		got := s.one(s.chatA)
		assert.Contains(t, got, `"outcome":"completed","reply":"A-FINAL"`, name)
		assert.NotContains(t, got, "B-TEXT", name)
	}

	// 没有重启：TurnEnded 就是终态，主人插话不影响
	s := newRecoveredTurns(t)
	gen := s.ask(s.chatA)
	s.endTurn(s.w.ID, gen, "A-FINAL")
	s.consumed(s.chatA)
	assertFinal(t, s.in.texts(s.chatA.ID), "A-FINAL")
}

// A、B 两个回合来自两个协调者：各收各的结果，A 中断也不影响 B。
func TestReportTurnsOfTwoCoordinators(t *testing.T) {
	s := newRecoveredTurns(t)
	a, b := s.wrote(s.chatA, "rep_a", "go"), s.wrote(s.chatB, "rep_b", "go")
	s.happens(threads.StateIdle, tt.User(a), tt.Reply("A-TEXT", "stop", ""), tt.User(b), tt.Reply("B-TEXT", "error", "B-ERR"))
	assert.Contains(t, s.one(s.chatA), `"outcome":"completed","reply":"A-TEXT"`)
	assert.Contains(t, s.one(s.chatB), `"outcome":"error","reply":"B-TEXT","error":"B-ERR"`)

	s = newRecoveredTurns(t)
	a, b = s.wrote(s.chatA, "rep_a", "go"), s.wrote(s.chatB, "rep_b", "go")
	s.happens(threads.StateIdle, tt.User(a), tt.Reply("A-PART", "toolUse", ""), tt.User(b), tt.Reply("B-TEXT", "stop", ""))
	s.assertUnconfirmed(s.one(s.chatA), "rep_a")
	assert.Contains(t, s.one(s.chatB), `"outcome":"completed","reply":"B-TEXT"`)
}

// 有几段答复的回报：结论再长，后面的更正也在；放不下时写明去哪里读全文。
func TestReportKeepsConclusionAndCorrection(t *testing.T) {
	body := func(replies ...string) reportBody {
		s := newEnv(t, true)
		target := s.workIn(s.space("s", ""), "w")
		details(t, s.call(s.assistant(), ToolSendMessage, `{"threadId":"`+target.ID+`","message":"hi"}`, true))
		gen := s.report(target.ID).Gen
		s.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: gen, Status: threads.TurnCompleted, HasText: true,
			Text: transcript.JoinTexts(replies, threads.MaxTurnTextRunes), Replies: replies})
		s.waitReport(target.ID)
		got := s.sent()
		require.Len(t, got, 1)
		var b reportBody
		require.NoError(t, json.Unmarshal([]byte(strings.Split(got[0], "\n")[2]), &b))
		return b
	}
	b := body("三个文件都改了", "是两个文件")
	assert.Equal(t, "三个文件都改了\n\n是两个文件", b.Reply)
	assert.Empty(t, b.Continue)

	b = body("都改了"+strings.Repeat("长", maxReportRunes*2), "是两个文件")
	assert.True(t, strings.HasPrefix(b.Reply, "都改了"))
	assert.True(t, strings.HasSuffix(b.Reply, "是两个文件"))
	assert.LessOrEqual(t, utf8.RuneCountInString(b.Reply), maxReportRunes)
	assert.Contains(t, b.Continue, "read_thread")
}
