package coord

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// inboxes 按接收的协调对话分别处理投递：fail 里的对话应答报错（可改），其余受理并接受。
type inboxes struct {
	mu   sync.Mutex
	fail map[string]bool
	hold map[string]bool // 受理、不应答
	got  map[string][]string
}

func (b *inboxes) deliver(_ context.Context, conv string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	b.mu.Lock()
	b.got[conv] = append(b.got[conv], m.Text)
	fail, hold := b.fail[conv], b.hold[conv]
	b.mu.Unlock()
	switch {
	case ack == nil || hold:
	case fail:
		ack(errors.New("agent_error: busy"))
	default:
		ack(nil)
	}
	return func() bool { return false }, nil
}

func (b *inboxes) set(m map[string]bool, conv string, v bool) {
	b.mu.Lock()
	m[conv] = v
	b.mu.Unlock()
}

// texts 取走 conv 收到的正文。
func (b *inboxes) texts(conv string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.got[conv]
	delete(b.got, conv)
	return out
}

// twoSpaces 是都能联系同一条线程的两个 Space：线程在 A 里、属于 B 的项目。
type twoSpaces struct {
	*env
	a, b         apigen.Space
	chatA, chatB apigen.Thread
	w            db.Thread
	in           *inboxes
}

func newTwoSpaces(t *testing.T) *twoSpaces {
	t.Helper()
	e := newEnv(t, true)
	e.exec(t, `UPDATE orbs SET state = 'ready'`) // 协调 orb，在 threads 缓存它的状态之前
	prj := e.project("alpha")
	s := &twoSpaces{env: e, a: e.space("A", ""), b: e.space("B", prj)}
	s.chatA, s.chatB = e.spaceChat(s.a), e.spaceChat(s.b)
	s.w = e.threadOn(e.newOrb(), "", prj, s.a.ID)
	s.exec(t, `UPDATE orbs SET state = 'ready'`)
	s.in = &inboxes{fail: map[string]bool{}, hold: map[string]bool{}, got: map[string][]string{}}
	e.c.autoDeliver = reads(e.c, s.in.deliver)
	return s
}

// ask 让 chat 给线程发一条消息，返回它的登记代号。
func (s *twoSpaces) ask(chat apigen.Thread) string {
	s.t.Helper()
	details(s.t, s.call(chat, ToolSendMessage, `{"threadId":"`+s.w.ID+`","message":"go"}`, true))
	r, ok := s.reportTo(s.w.ID, chat.ID)
	require.True(s.t, ok)
	return r.Gen
}

// consumed 等 chat 读到它的那份回报：登记被消费，或回报说的是「结果未确认」、留着等迟到的结局。
func (s *twoSpaces) consumed(chat apigen.Thread) {
	s.t.Helper()
	require.Eventually(s.t, func() bool { r, ok := s.reportTo(s.w.ID, chat.ID); return !ok || r.Phase == phaseLate }, 5*time.Second, 5*time.Millisecond)
}

// deferred 等 chat 的登记进入退避。
func (s *twoSpaces) deferred(chat apigen.Thread) {
	s.t.Helper()
	require.Eventually(s.t, func() bool { r, ok := s.reportTo(s.w.ID, chat.ID); return ok && r.NextAt != nil }, 5*time.Second, 5*time.Millisecond)
}

func assertFinal(t *testing.T, texts []string, reply string) {
	t.Helper()
	require.Len(t, texts, 1)
	assert.Contains(t, texts[0], `"outcome":"completed","reply":"`+reply+`"`)
}

// 两个协调对话先后给同一条线程发消息：各收到一次终态；同一个协调对话重复发消息只有一份。
func TestReportEachReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	stale := s.ask(s.chatA)
	genA := s.ask(s.chatA)
	genB := s.ask(s.chatB)
	s.endTurn(s.w.ID, stale, "OLD")
	assert.Empty(t, s.in.texts(s.chatA.ID), "被自己的新消息替换的登记不再回报")
	s.endTurn(s.w.ID, genA, "DONE-A")
	s.consumed(s.chatA)
	assertFinal(t, s.in.texts(s.chatA.ID), "DONE-A")
	assert.Empty(t, s.in.texts(s.chatB.ID), "别人那次投递的终态不算 B 的")
	s.endTurn(s.w.ID, genB, "DONE-B")
	s.consumed(s.chatB)
	assertFinal(t, s.in.texts(s.chatB.ID), "DONE-B")
	assert.Empty(t, s.in.texts(s.chatA.ID))
}

// 等输入时两边都知道，登记都留着。
func TestReportQuestionEachReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	s.ask(s.chatA)
	s.ask(s.chatB)
	s.c.StateChanged(threads.StateEvent{ThreadID: s.w.ID, Prev: threads.StateWorking, State: threads.StateAwaitingInput})
	s.waitReport(s.w.ID)
	for _, chat := range []apigen.Thread{s.chatA, s.chatB} {
		got := s.in.texts(chat.ID)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], outcomeNeedsInput)
		_, ok := s.reportTo(s.w.ID, chat.ID)
		assert.True(t, ok)
	}
}

// 线程移出 A 的范围：A 只收到不含正文、标题、状态的范围通知，B 仍收到完整终态。
func TestReportScopePerReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	genA, genB := s.ask(s.chatA), s.ask(s.chatB)
	_, err := s.th.Patch(s.ctx, s.w.ID, apigen.ThreadPatch{SpaceID: new("")})
	require.NoError(t, err)
	s.endTurn(s.w.ID, genA, "THE-REPLY")
	s.endTurn(s.w.ID, genB, "THE-REPLY")
	s.consumed(s.chatA)
	s.consumed(s.chatB)
	got := s.in.texts(s.chatA.ID)
	require.Len(t, got, 1)
	assertScopeNotice(t, got[0], s.w, "THE-REPLY")
	assertFinal(t, s.in.texts(s.chatB.ID), "THE-REPLY")
}

// 一方投递失败、退避重投时，另一方照常收到一次；重投只给失败的那一方。
func TestReportRetryPerReceiver(t *testing.T) {
	for _, aFails := range []bool{true, false} {
		s := newTwoSpaces(t)
		bad, good := s.chatA, s.chatB
		if !aFails {
			bad, good = good, bad
		}
		s.in.set(s.in.fail, bad.ID, true)
		genA, genB := s.ask(s.chatA), s.ask(s.chatB)
		s.turnRecorded(genA, "DONE")
		s.endTurn(s.w.ID, genA, "DONE")
		s.endTurn(s.w.ID, genB, "DONE")
		s.consumed(good)
		s.deferred(bad)
		assertFinal(t, s.in.texts(good.ID), "DONE")
		assert.Len(t, s.in.texts(bad.ID), 1)

		s.in.set(s.in.fail, bad.ID, false)
		s.clk.Add(reportBackoffBase + time.Second)
		s.c.retryReports(s.ctx)
		s.consumed(bad)
		assertFinal(t, s.in.texts(bad.ID), "DONE")
		assert.Empty(t, s.in.texts(good.ID), "已送达的一方不重复")
	}
}

// turnRecorded 把「A、B 的消息先后进入同一回合、回合以 reply 结束」写进转录。
func (s *twoSpaces) turnRecorded(gen, reply string) {
	s.t.Helper()
	r, err := s.st.Q.GetThreadReportGen(s.ctx, db.GetThreadReportGenParams{ThreadID: s.w.ID, Gen: gen})
	require.NoError(s.t, err)
	line := func(name string, c apigen.Thread) string {
		return `[Oryn message from Space "` + name + `" (` + c.ID + `) — sent by an agent, not typed by the owner]` + "\ngo"
	}
	at := r.RequestedAt
	u := s.entry(s.w.ID, "", "user", line("A", s.chatA), "", "", at+10)
	s.entry(s.w.ID, u, "assistant", "working", "toolUse", "", at+11)
	require.NoError(s.t, tt.Append(s.ctx, s.st, s.w.ID, at+12, tt.Steer(line("B", s.chatB)), tt.Reply(reply, "stop", "")))
	s.arrived(s.w.ID, line("B", s.chatB))
}

// 一方正在重试、另一方还没得到终态时控制面重启：两边最终各一次。两条消息进了同一个回合，先发的不能因为后面跟着别人的消息就
// 认不出终态。
func TestReportRestartEachReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	s.in.set(s.in.fail, s.chatA.ID, true)
	genA := s.ask(s.chatA)
	s.ask(s.chatB)
	s.turnRecorded(genA, "DONE")
	s.endTurn(s.w.ID, genA, "DONE")
	s.deferred(s.chatA)
	s.in.texts(s.chatA.ID)

	s.in.set(s.in.fail, s.chatA.ID, false)
	c2 := New(Config{Now: s.clk.Now, PublicURL: "https://oryn.test/"}, s.st, s.th, nil, hostStub{}, s.sched)
	c2.autoDeliver = reads(c2, s.in.deliver)
	c2.StateChanged(threads.StateEvent{ThreadID: s.w.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	c2.processReports(s.ctx)
	s.consumed(s.chatB)
	assertFinal(t, s.in.texts(s.chatB.ID), "DONE")
	assert.Empty(t, s.in.texts(s.chatA.ID), "A 还在退避")

	s.clk.Add(reportBackoffBase + time.Second)
	c2.retryReports(s.ctx)
	s.consumed(s.chatA)
	assertFinal(t, s.in.texts(s.chatA.ID), "DONE")
	c2.retryReports(s.ctx)
	assert.Empty(t, s.in.texts(s.chatB.ID))
	assert.Empty(t, s.in.texts(s.chatA.ID))
}

// 重启后两边都没有终态、条目晚到：一方先有结果时，另一方仍会继续重查。
func TestReportRecheckEachReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	genA := s.ask(s.chatA)
	s.clk.Add(time.Second)
	s.ask(s.chatB)
	rB, _ := s.reportTo(s.w.ID, s.chatB.ID)
	rA, err := s.st.Q.GetThreadReportGen(s.ctx, db.GetThreadReportGenParams{ThreadID: s.w.ID, Gen: genA})
	require.NoError(t, err)
	c2 := New(Config{Now: s.clk.Now, PublicURL: "https://oryn.test/"}, s.st, s.th, nil, hostStub{}, s.sched)
	c2.autoDeliver = reads(c2, s.in.deliver)
	c2.StateChanged(threads.StateEvent{ThreadID: s.w.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	c2.processReports(s.ctx)

	head := func(c apigen.Thread) string {
		return `[Oryn message from Space "renamed" (` + c.ID + `) — sent by an agent, not typed by the owner]` + "\ngo"
	}
	u := s.entry(s.w.ID, "", "user", head(s.chatA), "", "", rA.RequestedAt+1)
	x := s.entry(s.w.ID, u, "assistant", "FOR-A", "stop", "", rA.RequestedAt+2)
	c2.EntriesAppended(s.w.ID)
	c2.processReports(s.ctx)
	s.consumed(s.chatA)
	assertFinal(t, s.in.texts(s.chatA.ID), "FOR-A")
	assert.Empty(t, s.in.texts(s.chatB.ID), "A 的回合不是 B 的")

	y := s.entry(s.w.ID, x, "user", head(s.chatB), "", "", rB.RequestedAt+3)
	s.entry(s.w.ID, y, "assistant", "FOR-B", "stop", "", rB.RequestedAt+4)
	c2.EntriesAppended(s.w.ID)
	c2.processReports(s.ctx)
	s.consumed(s.chatB)
	assertFinal(t, s.in.texts(s.chatB.ID), "FOR-B")
	c2.EntriesAppended(s.w.ID)
	c2.processReports(s.ctx)
	c2.mu.Lock()
	assert.Empty(t, c2.recheck, "都有了结果就不再重查")
	c2.mu.Unlock()
}

// 线程主动发的后续消息按各自的窗口与范围分别送达。
func TestFollowUpEachReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	genA := s.ask(s.chatA)
	s.ask(s.chatB)
	s.endTurn(s.w.ID, genA, "DONE")
	s.consumed(s.chatA)
	s.in.texts(s.chatA.ID)
	send := func(conv, msg string) error {
		_, err := s.c.onThreadSend(s.ctx, *s.w.OrbID, raw(apigen.LinkCtlThreadSendParams{ThreadID: s.w.ID, Target: conv, Message: msg}))
		return err
	}
	require.NoError(t, send(s.chatA.ID, "FOR-A"))
	require.NoError(t, send(s.chatB.ID, "FOR-B"))
	for conv, want := range map[string]string{s.chatA.ID: "FOR-A", s.chatB.ID: "FOR-B"} {
		got := s.in.texts(conv)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], `"outcome":"message","reply":"`+want+`"`)
	}
	s.clk.Add(replyWindow + time.Minute)
	assert.Equal(t, CodeForbidden, ctlCode(t, send(s.chatA.ID, "late")), "A 的窗口从它的回报送达起算")
	require.NoError(t, send(s.chatB.ID, "B 的登记还在"))
}

// 一方的 Space 归档或删除，不影响另一方。
func TestReportReceiverGone(t *testing.T) {
	for name, leave := range map[string]func(s *twoSpaces) error{
		"归档": func(s *twoSpaces) error {
			_, err := s.c.UpdateSpace(s.ctx, s.a.ID, apigen.SpacePatch{Archived: new(true)})
			return err
		},
		"删除": func(s *twoSpaces) error { return s.c.DeleteSpace(s.ctx, s.a.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newTwoSpaces(t)
			genA, genB := s.ask(s.chatA), s.ask(s.chatB)
			require.NoError(t, leave(s))
			s.endTurn(s.w.ID, genA, "DONE")
			s.endTurn(s.w.ID, genB, "DONE")
			s.consumed(s.chatA)
			s.consumed(s.chatB)
			assert.Empty(t, s.in.texts(s.chatA.ID))
			assertFinal(t, s.in.texts(s.chatB.ID), "DONE")
		})
	}
}

// 重启前还没写给 agent 的消息按各自的派发者判断能否续投，后来的派发者不替先来的作主。
func TestMayResumePerReceiver(t *testing.T) {
	s := newTwoSpaces(t)
	genA, genB := s.ask(s.chatA), s.ask(s.chatB)
	_, err := s.th.Patch(s.ctx, s.w.ID, apigen.ThreadPatch{SpaceID: new("")})
	require.NoError(t, err)
	assert.False(t, s.c.MayResume(s.ctx, s.w.ID, "", genA))
	assert.True(t, s.c.MayResume(s.ctx, s.w.ID, "", genB))
}

// 新消息投递失败时，正在退避重投的上一份回报原样恢复，仍会送到；别的协调对话的登记不动。
func TestFailedSendKeepsPendingReport(t *testing.T) {
	s := newTwoSpaces(t)
	s.in.set(s.in.fail, s.chatA.ID, true)
	genA, genB := s.ask(s.chatA), s.ask(s.chatB)
	s.endTurn(s.w.ID, genA, "DONE")
	s.deferred(s.chatA)
	before, _ := s.reportTo(s.w.ID, s.chatA.ID)
	require.NoError(t, s.th.Archive(s.ctx, s.w.ID))
	r := s.call(s.chatA, ToolSendMessage, `{"threadId":"`+s.w.ID+`","message":"again"}`, true)
	require.True(t, r.IsError)
	require.True(t, strings.HasPrefix(r.Text, "archived"), r.Text)
	after, ok := s.reportTo(s.w.ID, s.chatA.ID)
	require.True(t, ok)
	assert.Equal(t, before, after)
	b, _ := s.reportTo(s.w.ID, s.chatB.ID)
	assert.Equal(t, genB, b.Gen)
}
