package coord

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 工作线程回话：回报登记指向某协调对话时（回合再长也一样）线程能用 thread.send 补发给它（形同回报、outcome = message）；
// 登记被消费或被别的对话替换后 24 小时内仍可，之后不行；没发过消息的对话、别的线程不行；按线程对限频；仍读不了协调对话。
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

	// 登记被别的对话替换：被替换的对话从此刻起还有 24 小时，新对话在登记期间一直可以
	ask(asst)
	ask(chat)
	e.sent()
	require.NoError(t, send(asst.ID, "被替换之后"))
	e.clk.Add(replyWindow + time.Minute)
	assert.Equal(t, CodeForbidden, ctlCode(t, send(asst.ID, "hi")), "被替换的登记超过 24 小时")
	require.NoError(t, send(chat.ID, "Space 的登记还在"))

	e.clk.Add(10 * time.Minute) // 之前的发送滑出限频窗口
	for i := range 10 {
		require.NoError(t, send(chat.ID, "进度"), i)
	}
	assert.Equal(t, CodeRateLimited, ctlCode(t, send(chat.ID, "进度")), "10 分钟 10 条")
}
