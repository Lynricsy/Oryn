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

// 工作线程回话：协调对话给线程发过消息后的 24 小时内，线程能用 thread.send 补发给它（形同回报、outcome = message）；
// 没发过消息的对话、别的线程、过了窗口都不行，过窗后对话再发一次消息即恢复；按线程对限频；仍读不了协调对话。
func TestThreadReplyToConversation(t *testing.T) {
	e := newEnv(t, true)
	alpha := e.project("alpha")
	sp := e.space("Alpha", "")
	asst := e.assistant()
	x := e.newOrb()
	w := e.threadOn(x, "", alpha, "")
	peer := e.threadOn(e.newOrb(), "", alpha, "")

	send := func(from, to, msg string) error {
		_, err := e.c.onThreadSend(e.ctx, x, raw(apigen.LinkCtlThreadSendParams{ThreadID: from, Target: to, Message: msg}))
		return err
	}
	ask := func() {
		t.Helper()
		r := e.call(asst, ToolSendMessage, `{"threadId":"`+w.ID+`","message":"Core 什么时候发版？"}`, true)
		require.False(t, r.IsError, r.Text)
	}

	assert.Equal(t, CodeForbidden, ctlCode(t, send(w.ID, asst.ID, "hi")), "对话没给线程发过消息")
	ask()
	e.sent() // 清掉（没有 agent 的线程不会产生回报，这里只防御）

	require.NoError(t, send(w.ID, asst.ID, "CI 过了，今晚发版"))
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

	assert.Equal(t, CodeForbidden, ctlCode(t, send(w.ID, sp.ThreadID, "hi")), "授权只给发过消息的那个对话")
	_, err := e.c.onThreadSend(e.ctx, *peer.OrbID, raw(apigen.LinkCtlThreadSendParams{ThreadID: peer.ID, Target: asst.ID, Message: "hi"}))
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "授权只给收到消息的那个线程")
	_, err = e.c.onThreadGet(e.ctx, x, raw(apigen.LinkCtlThreadGetParams{ThreadID: w.ID, Target: asst.ID}))
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "仍读不了协调对话")
	assert.Equal(t, "invalid_params", ctlCode(t, send(w.ID, asst.ID, strings.Repeat("长", maxReportRunes+1))), "超长")

	e.clk.Add(replyWindow + time.Minute)
	assert.Equal(t, CodeForbidden, ctlCode(t, send(w.ID, asst.ID, "迟到的消息")), "过了回话窗口")
	ask()
	for i := range 10 { // 之前的发送早已滑出 10 分钟窗口
		require.NoError(t, send(w.ID, asst.ID, "进度"), i)
	}
	assert.Equal(t, CodeRateLimited, ctlCode(t, send(w.ID, asst.ID, "进度")), "10 分钟 10 条")
}
