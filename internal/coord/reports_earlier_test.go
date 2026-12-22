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

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 一条消息的回复刚写完、下一条消息已经发来时，前一条的回复照样送达，后一条的终态也照常送达，且各只送一次。
func TestEarlierReplyStillReported(t *testing.T) {
	type run struct {
		e          *env
		id         string
		gen1, gen2 string
	}
	completed := func(r run, tag, text string, answers ...string) {
		r.e.c.TurnEnded(threads.TurnEvent{ThreadID: r.id, Tag: tag, Status: threads.TurnCompleted, Text: text, HasText: true, Answers: answers})
		r.e.waitReport(r.id)
	}
	for name, tc := range map[string]struct {
		play func(run)
		want []string
	}{
		// 真实 omp 的次序：第一条的最终回复写完即读入 steer，整个 run 只有一次 agent_end，两份标签都在那时结算
		"回复写完即读入新消息": {func(r run) {
			r.e.c.InterimReply(r.id, []string{r.gen1}, "FIRST")
			r.e.waitReport(r.id)
			completed(r, r.gen1, "SECOND", r.gen2)
			completed(r, r.gen2, "SECOND", r.gen2)
		}, []string{"FIRST", "SECOND"}},
		"前一回合已结束，终态晚于新登记": {func(r run) {
			completed(r, r.gen1, "FIRST", r.gen1)
			completed(r, r.gen2, "SECOND", r.gen2)
		}, []string{"FIRST", "SECOND"}},
		"一份回复同时回答两条": {func(r run) {
			completed(r, r.gen1, "BOTH", r.gen1, r.gen2)
			completed(r, r.gen2, "BOTH", r.gen1, r.gen2)
		}, []string{"BOTH"}},
		"一份回复同时回答两条，后一条先结算": {func(r run) {
			completed(r, r.gen2, "BOTH", r.gen1, r.gen2)
			completed(r, r.gen1, "BOTH", r.gen1, r.gen2)
		}, []string{"BOTH"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			chat := e.spaceChat(e.space("s", ""))
			r := run{e: e, id: e.spaceWork(chat).ID}
			send := func(msg string) string {
				details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+r.id+`","message":"`+msg+`"}`, true))
				return e.report(r.id).Gen
			}
			r.gen1, r.gen2 = send("one"), send("two")
			tc.play(r)
			got := e.sent()
			require.Len(t, got, len(tc.want), "%v", got)
			for i, w := range tc.want {
				assert.Contains(t, got[i], `"reply":"`+w+`"`)
			}
			if tc.want[0] == "FIRST" {
				assert.Contains(t, got[0], " is now working ("+r.gen1+").\n")
				assert.Contains(t, got[1], " is now idle ("+r.gen2+").\n")
			}
			assert.Empty(t, e.c.superseded)
		})
	}
}

// 主人的消息紧跟在回复之后（没有新登记）：回复先送达，登记保留到整个 run 的终态。
func TestInterimReplyKeepsRegistration(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"one"}`, true))
	gen := e.report(target.ID).Gen
	e.c.InterimReply(target.ID, []string{gen}, "FIRST")
	e.waitReport(target.ID)
	got := e.sent()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `"reply":"FIRST"`)
	assert.False(t, e.awaitingAck(target.ID))
	e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: gen, Status: threads.TurnCompleted, Text: "LAST", HasText: true})
	e.waitReport(target.ID)
	got = e.sent()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `"reply":"LAST"`)
}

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

// 中途回报没被接受时没有重投，也计入丢弃数，连同它带着的旧计数。
func TestInterimReportFailureCounted(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("s", ""))
	target := e.spaceWork(chat)
	e.c.reportDropped(e.ctx, chat.ID, 1)
	details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"one"}`, true))
	e.c.autoDeliver = func(_ context.Context, _ string, _ threads.AutoMessage, ack func(error)) (func() bool, error) {
		ack(errors.New("rejected"))
		return func() bool { return false }, nil
	}
	e.c.InterimReply(target.ID, []string{e.report(target.ID).Gen}, "FIRST")
	e.waitReport(target.ID)
	require.Eventually(t, func() bool {
		n := e.c.takeDropped(e.ctx, chat.ID)
		if n != 0 {
			assert.EqualValues(t, 2, n)
		}
		return n != 0
	}, 5*time.Second, 10*time.Millisecond)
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
	assert.Contains(t, b.Continue, "offset=4000", "条目还没入库：没有 seq，但说明怎么找")
	assert.NotContains(t, b.Continue, "seq=")

	e.entry(target.ID, "", "assistant", reply, "stop", "", 1)
	b = report()
	rest := len([]rune(want)) - maxReportRunes
	assert.Equal(t, fmt.Sprintf("read_thread threadId=%s seq=1 offset=4000，还剩 %d 字", target.ID, rest), b.Continue)
	r := e.call(chat, ToolReadThread, `{"threadId":"`+target.ID+`","seq":1,"offset":4000}`, true)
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
