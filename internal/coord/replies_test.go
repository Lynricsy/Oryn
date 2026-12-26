package coord

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// 回话鉴权与登记的写入 / 回滚 / 消费互斥：send_message 在 repMu 下写了临时登记、投递失败回滚，期间到达的回话不能
// 把临时登记当授权；终态回报的应答在锁外到达时，也要等锁释放后才消费登记（回话读不到「已删登记、未记释放」的中间态）。
func TestThreadReplyWaitsForRegistrationLock(t *testing.T) {
	e := newEnv(t, true)
	asst := e.assistant()
	x := e.newOrb()
	w := e.threadOn(x, "", e.project("alpha"), "")
	const wait = 100 * time.Millisecond

	// send_message 持锁写下临时登记（投递还没结束）
	e.c.repMu.Lock()
	require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{ThreadID: w.ID, ReportTo: asst.ID, RequestedAt: e.c.nowMs(), Gen: "rep_tmp"}))
	done := make(chan error, 1)
	go func() {
		_, err := e.c.onThreadSend(e.ctx, x, raw(apigen.LinkCtlThreadSendParams{ThreadID: w.ID, Target: asst.ID, Message: "hi"}))
		done <- err
	}()
	select {
	case err := <-done:
		e.c.repMu.Unlock()
		t.Fatalf("回话没有等登记的锁：%v", err)
	case <-time.After(wait):
	}
	// 投递失败，回滚登记后放锁
	_, err := e.st.Q.DeleteThreadReportGen(e.ctx, db.DeleteThreadReportGenParams{ThreadID: w.ID, Gen: "rep_tmp"})
	require.NoError(t, err)
	e.c.repMu.Unlock()
	assert.Equal(t, CodeForbidden, ctlCode(t, <-done), "回滚掉的临时登记不算授权")
	assert.Empty(t, e.sent())

	// 别人持锁时终态回报被读到：放锁之前不消费登记
	require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{ThreadID: w.ID, ReportTo: asst.ID, RequestedAt: e.c.nowMs(), Gen: "rep_live"}))
	require.NoError(t, e.c.markSent(e.ctx, e.report(w.ID), e.c.nowMs(), false))
	e.c.repMu.Lock()
	m := threads.AutoMessage{Text: "report", Key: "rep_live", Peer: w.ID}
	e.c.sent(e.ctx, asst.ID, m, "written")
	e.c.read(e.ctx, asst.ID, m.Text)
	time.Sleep(wait)
	assert.Equal(t, "rep_live", e.report(w.ID).Gen, "持锁期间不消费登记")
	e.c.repMu.Unlock()
	require.Eventually(t, func() bool { return !e.hasReport(w.ID) }, 5*time.Second, 5*time.Millisecond, "放锁后消费")
	require.NoError(t, func() error {
		_, err := e.c.onThreadSend(e.ctx, x, raw(apigen.LinkCtlThreadSendParams{ThreadID: w.ID, Target: asst.ID, Message: "补充"}))
		return err
	}(), "消费后进入 24 小时回话窗口")
}

// 工作线程回话：回报登记指向某协调对话时（回合再长也一样）线程能用 thread.send 补发给它（形同回报、outcome = message）；
// 登记被消费后 24 小时内仍可，之后不行；没发过消息的对话、别的线程不行；按线程对限频；仍读不了协调对话。
func TestThreadReplyToConversation(t *testing.T) {
	e := newEnv(t, true)
	alpha := e.project("alpha")
	sp := e.space("Alpha", "")
	asst := e.assistant()
	chat := e.spaceChat(sp)
	x := e.newOrb()
	w := e.threadOn(x, "", alpha, sp.ID)
	peer := e.threadOn(e.newOrb(), "", alpha, "")

	send := func(to, msg string) error {
		_, err := e.c.onThreadSend(e.ctx, x, raw(apigen.LinkCtlThreadSendParams{ThreadID: w.ID, Target: to, Message: msg}))
		return err
	}
	ask := func(conv apigen.Thread) {
		t.Helper()
		r := e.call(conv, ToolSendMessage, `{"threadId":"`+w.ID+`","message":"Core 什么时候发版？"}`, true)
		require.False(t, r.IsError, r.Text)
	}
	consume := func() {
		e.c.repMu.Lock()
		e.c.consume(e.ctx, w.ID, e.report(w.ID).Gen)
		e.c.repMu.Unlock()
	}

	assert.Equal(t, CodeForbidden, ctlCode(t, send(asst.ID, "hi")), "对话没给线程发过消息")
	ask(asst)
	e.sent()

	// 任务跑了 30 小时还没结束：登记还在，照样能回话
	e.clk.Add(30 * time.Hour)
	require.NoError(t, send(asst.ID, "CI 过了，今晚发版"))
	texts := e.sent()
	require.Len(t, texts, 1)
	head, rest, ok := strings.Cut(texts[0], "\n")
	require.True(t, ok)
	assert.Equal(t, "[Oryn thread report · automatic] "+w.ID+" is now idle.", head, "首行同回报、不带登记代号")
	open := `<untrusted-thread-content thread="` + w.ID + `">` + "\n"
	require.True(t, strings.HasPrefix(rest, open), rest)
	inner, _, ok := strings.Cut(strings.TrimPrefix(rest, open), "\n</untrusted-thread-content>")
	require.True(t, ok)
	var body reportBody
	require.NoError(t, json.Unmarshal([]byte(inner), &body))
	assert.Equal(t, reportBody{Title: w.Title, Outcome: outcomeMessage, Reply: "CI 过了，今晚发版"}, body)

	assert.Equal(t, CodeForbidden, ctlCode(t, send(chat.ID, "hi")), "只回给登记指向的对话")
	_, err := e.c.onThreadSend(e.ctx, *peer.OrbID, raw(apigen.LinkCtlThreadSendParams{ThreadID: peer.ID, Target: asst.ID, Message: "hi"}))
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "只给收到消息的那个线程")
	_, err = e.c.onThreadGet(e.ctx, x, raw(apigen.LinkCtlThreadGetParams{ThreadID: w.ID, Target: asst.ID}))
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "仍读不了协调对话")
	assert.Equal(t, "invalid_params", ctlCode(t, send(asst.ID, strings.Repeat("长", maxReportRunes+1))), "超长")

	// 回报送出、登记被消费：之后 24 小时内仍可，过了就不行
	consume()
	e.clk.Add(replyWindow - time.Minute)
	require.NoError(t, send(asst.ID, "补充：发版推迟一小时"))
	e.clk.Add(2 * time.Minute)
	assert.Equal(t, CodeForbidden, ctlCode(t, send(asst.ID, "迟到的消息")), "登记消费后超过 24 小时")

	// 两个对话各有登记与窗口：一方的回报送出后只有它的窗口开始计时，另一方不受影响
	ask(asst)
	ask(chat)
	e.sent()
	r, ok := e.reportTo(w.ID, asst.ID)
	require.True(t, ok)
	e.c.repMu.Lock()
	e.c.consume(e.ctx, w.ID, r.Gen)
	e.c.repMu.Unlock()
	require.NoError(t, send(asst.ID, "回报之后的补充"))
	e.clk.Add(replyWindow + time.Minute)
	assert.Equal(t, CodeForbidden, ctlCode(t, send(asst.ID, "hi")), "登记消费后超过 24 小时")
	require.NoError(t, send(chat.ID, "Space 的登记还在"))

	e.clk.Add(10 * time.Minute) // 之前的发送滑出限频窗口
	for i := range 10 {
		require.NoError(t, send(chat.ID, "进度"), i)
	}
	assert.Equal(t, CodeRateLimited, ctlCode(t, send(chat.ID, "进度")), "10 分钟 10 条")
}

// 归档不打断正在跑的一轮：这一轮里的 oryn 命令照常可用，跑完照常回报；没有回合在跑时拒绝，并说明是因为归档。归档的线程仍只能用在自己的 orb 上。
func TestArchivedThreadMidTurn(t *testing.T) {
	s := newRecoveredTurns(t)
	s.c.SetTodos(&fakeTodos{})
	add := func(orb string) error {
		_, err := s.c.onTodoAdd(s.ctx, orb, raw(apigen.LinkCtlTodoAddParams{ThreadID: s.w.ID, Text: "补用例"}))
		return err
	}
	reply := func() error {
		_, err := s.c.onThreadSend(s.ctx, *s.w.OrbID, raw(apigen.LinkCtlThreadSendParams{ThreadID: s.w.ID, Target: s.chatA.ID, Message: "更正"}))
		return err
	}
	text := s.wrote(s.chatA, "rep_a", "go")
	s.exec(t, `UPDATE threads SET state = 'working' WHERE id = ?`, s.w.ID)
	details(t, s.call(s.chatA, ToolArchiveThread, `{"threadId":"`+s.w.ID+`"}`, true))
	require.NotNil(t, s.row(s.w.ID).ArchivedAt)

	for _, state := range []string{threads.StateWorking, threads.StateAwaitingInput} {
		s.exec(t, `UPDATE threads SET state = ? WHERE id = ?`, state, s.w.ID)
		require.NoError(t, add(*s.w.OrbID), state)
		require.NoError(t, reply(), state)
	}
	err := add(s.newOrb())
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	assert.ErrorContains(t, err, "does not belong to this orb")
	assert.Len(t, s.in.texts(s.chatA.ID), 2)

	s.happens(threads.StateIdle, tt.User(text), tt.Reply("A-DONE", "stop", ""))
	assert.Contains(t, s.one(s.chatA), "A-DONE", "归档之后这一轮照常回报")

	for _, err := range []error{add(*s.w.OrbID), reply()} {
		assert.Equal(t, CodeForbidden, ctlCode(t, err))
		assert.ErrorContains(t, err, "archived")
		assert.NotContains(t, err.Error(), "belong")
	}
}
