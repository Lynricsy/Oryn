package coord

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

	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 限速、投递失败与被顶替时丢掉的回报，在下一条送达的回报里注明一次。
func TestDroppedReportsNoted(t *testing.T) {
	const note = "期间丢弃了 %d 条回报"
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	turn := func(text string) []string {
		t.Helper()
		details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
		e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: e.report(target.ID).Gen, Status: threads.TurnCompleted, Text: text, HasText: true})
		e.waitReport(target.ID)
		return e.sent()
	}
	for e.c.lim.allow(chat.ID+"|report", e.clk.Now(), reportRules) {
	}
	assert.Empty(t, turn("lost 1"), "超过限速")
	assert.False(t, e.hasReport(target.ID))
	assert.Empty(t, turn("lost 2"), "超过限速")
	e.clk.Add(2 * time.Hour)

	// 终态回报投不出去、退避中又被新消息顶替
	e.c.autoDeliver = func(context.Context, string, threads.AutoMessage, func(error)) (func() bool, error) {
		return nil, errors.New("down")
	}
	assert.Empty(t, turn("lost 3"))
	require.NotNil(t, e.report(target.ID).NextAt)
	e.c.autoDeliver = nil

	got := turn("arrived")
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `"reply":"arrived"`)
	assert.Contains(t, got[0], fmt.Sprintf(note, 3))
	got = turn("next")
	require.Len(t, got, 1)
	assert.NotContains(t, got[0], "期间丢弃了", "只注明一次")
}

// 等输入的回报不重投：没被接受就计入丢弃数，连同它带着的旧计数；超过限速只丢这一条，登记留着等终态。
func TestNeedsInputReportDropped(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"one"}`, true))
	ask := func() {
		e.c.StateChanged(threads.StateEvent{ThreadID: target.ID, Prev: threads.StateWorking, State: threads.StateAwaitingInput})
		e.waitReport(target.ID)
	}
	dropped := func(want int64) {
		t.Helper()
		require.Eventually(t, func() bool {
			n := e.c.takeDropped(e.ctx, chat.ID)
			if n != 0 {
				assert.Equal(t, want, n)
			}
			return n != 0
		}, 5*time.Second, 10*time.Millisecond)
	}
	e.c.reportDropped(e.ctx, chat.ID, 1)
	e.c.autoDeliver = (&reportScript{steps: []string{"ack_fail"}}).deliver
	ask()
	dropped(2)

	for e.c.lim.allow(chat.ID+"|report", e.clk.Now(), reportRules) {
	}
	ask()
	dropped(1)
	assert.True(t, e.hasReport(target.ID), "登记留着，终态照常回报")
}

// 状态回报（密钥解不开时不带正文的回报）自身投递失败、次数用尽后丢弃：计入丢弃数，下一条回报注明。
func TestWithheldReportDropCounted(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	src := &fakeReadSecrets{err: fmt.Errorf("解密 x: %w", secrets.ErrUnreadable)}
	e.c.SetReadSecrets(src, src)
	e.c.autoDeliver = (&reportScript{steps: []string{"sync_fail"}}).deliver
	e.finish(chat, target.ID, "REPLY-TEXT")
	for range reportMaxAttempts - 1 {
		require.True(t, e.hasReport(target.ID))
		e.clk.Add(reportBackoffMax)
		e.c.retryReports(e.ctx)
	}
	require.False(t, e.hasReport(target.ID))
	sc := &reportScript{steps: []string{"ack"}}
	e.c.autoDeliver = sc.deliver
	e.finish(chat, target.ID, "next")
	require.Len(t, sc.sentTexts(), 1)
	assert.Contains(t, sc.sentTexts()[0], "期间丢弃了 1 条回报")
}

// 线程离开范围后，没送成的只是范围通知，不算丢弃的回报：投递失败到放弃，或等重投时登记被别的对话顶替。
func TestScopeNoticeNotCountedAsDropped(t *testing.T) {
	d := departures()[0]
	e, sp, chat, target := leaveEnv(t, d.inSpace)
	asst := e.assistant()
	for name, lose := range map[string]func(){
		"投递失败到放弃": func() {
			for range reportMaxAttempts - 1 {
				require.True(t, e.hasReport(target.ID))
				e.clk.Add(reportBackoffMax)
				e.c.retryReports(e.ctx)
			}
			require.False(t, e.hasReport(target.ID))
		},
		"登记被顶替": func() { e.askThread(asst, target.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			sc := &reportScript{steps: []string{"sync_fail"}}
			e.c.autoDeliver = sc.deliver
			gen := e.askThread(chat, target.ID)
			d.leave(e, sp, target.ID)
			e.endTurn(target.ID, gen, "REPLY-TEXT")
			require.NotNil(t, e.report(target.ID).NextAt)
			lose()
			for _, text := range sc.sentTexts() {
				assertScopeNotice(t, text, target, "REPLY-TEXT")
			}

			d.goBack(e, sp, target.ID)
			sc = &reportScript{steps: []string{"ack"}}
			e.c.autoDeliver = sc.deliver
			e.endTurn(target.ID, e.askThread(chat, target.ID), "NEXT")
			require.Len(t, sc.sentTexts(), 1)
			assert.Contains(t, sc.sentTexts()[0], "NEXT")
			assert.NotContains(t, sc.sentTexts()[0], "期间丢弃了")
			require.Eventually(t, func() bool { return !e.hasReport(target.ID) }, 5*time.Second, 10*time.Millisecond)
		})
	}
}

// 回报里没给全的回复写明 seq 与偏移；照着读，拼起来就是脱敏后的全文。
func TestReportContinue(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.SetReadSecrets(fakeReadSecrets{thread: target.ID}, fakeReadSecrets{})
	reply := strings.Repeat("前", maxReportRunes-5) + fakeChatSecret + strings.Repeat("后", 1000)
	want := strings.ReplaceAll(reply, fakeChatSecret, "[REDACTED:deploy]")
	report := func() reportBody {
		t.Helper()
		details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"go"}`, true))
		e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: e.report(target.ID).Gen, Status: threads.TurnCompleted, Text: reply, HasText: true})
		e.waitReport(target.ID)
		got := e.sent()
		require.Len(t, got, 1)
		return unwrapReport(t, got[0])
	}
	b := report()
	assert.Contains(t, b.Continue, "read_thread threadId="+target.ID, "条目还没入库：没有 seq，说明从头读")
	assert.NotContains(t, b.Continue, "seq=")

	e.entry(target.ID, "", "assistant", reply, "stop", "", 1)
	b = report()
	rest := len([]rune(want)) - maxReportRunes
	assert.Equal(t, fmt.Sprintf("read_thread threadId=%s seq=1 offset=4000 check=%s，还剩 %d 字", target.ID, readCheck(want), rest), b.Continue)
	r := e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`","seq":1,"offset":4000,"check":"`+readCheck(want)+`"}`, true)
	require.False(t, r.IsError, r.Text)
	m := testPartRe.FindStringSubmatch(r.Text)
	require.NotNil(t, m)
	assert.True(t, b.Reply+m[5] == want, "拼回的正文与脱敏后的全文不同")
}

// unwrapReport 解出回报包裹里的 JSON。
func unwrapReport(t *testing.T, text string) reportBody {
	t.Helper()
	lines := strings.Split(text, "\n")
	require.GreaterOrEqual(t, len(lines), 3, text)
	var b reportBody
	require.NoError(t, json.Unmarshal([]byte(lines[2]), &b))
	return b
}
