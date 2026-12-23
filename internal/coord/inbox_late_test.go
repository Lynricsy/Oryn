package coord

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
)

// lateEnv 同 inboxEnv，另记下系统通知。
func lateEnv(t *testing.T) (*env, *fakeAfter, chan string, *[]string) {
	t.Helper()
	e, fa, sent := inboxEnv(t)
	notices := &[]string{}
	e.c.cfg.PostSystem = func(_ context.Context, kind, title, body, link string) error {
		*notices = append(*notices, strings.Join([]string{kind, title, body, link}, "\n"))
		return nil
	}
	return e, fa, sent, notices
}

func assertNotSent(t *testing.T, sent chan string, msg string) {
	t.Helper()
	select {
	case got := <-sent:
		t.Fatalf("%s：%s", msg, got)
	default:
	}
}

func recvLate(t *testing.T, sent chan string) string {
	t.Helper()
	select {
	case got := <-sent:
		return got
	case <-time.After(15 * time.Second):
		t.Fatal("没有投递")
		return ""
	}
}

var hostDown = hostStub{err: errors.New("coordinator host is down")}

// 超过 24 小时没送到的收件留着：提醒主人一次、不带正文与来源名称，每小时再试，恢复后送到并带上原来的时间。
func TestInboxLateIsKeptAndDelivered(t *testing.T) {
	e, fa, sent, notices := lateEnv(t)
	id := e.workRow()
	e.c.host = hostDown
	at := e.clk.Now().UTC().Format(time.RFC3339)
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "private name", ThreadID: id, Outcome: "completed", Text: "private body"})
	require.True(t, fa.fireInbox())
	e.clk.Add(inboxMaxAge + time.Minute)
	for range 10 {
		e.c.retryInbox(e.ctx)
		e.clk.Add(inboxRetryEvery)
	}
	assert.Equal(t, 1, e.pendingInbox())
	require.Len(t, *notices, 1, "同一进程只提醒一次")
	assert.Contains(t, (*notices)[0], "/assistant")
	assert.Contains(t, (*notices)[0], "1 条")
	assert.NotContains(t, (*notices)[0], "private")

	// 恢复之后，下一次每小时的重试才送
	e.c.host = hostStub{}
	e.c.retryInbox(e.ctx)
	assertNotSent(t, sent, "两次重试之间不应投递")
	e.clk.Add(inboxLateEvery)
	e.c.retryInbox(e.ctx)
	items := inboxItems(t, recvLate(t, sent))
	require.Len(t, items, 1)
	assert.Equal(t, "private body", items[0].Reply)
	assert.True(t, items[0].Late)
	assert.Equal(t, at, items[0].ReceivedAt)
	assert.Zero(t, e.pendingInbox())
	e.c.retryInbox(e.ctx)
	assert.Len(t, *notices, 1)
	assertNotSent(t, sent, "只投一次")
}

// 迟到的受限收件（Webhook 的运行结果、研究发现）仍只投给受限的主线 agent，并带上原来的时间。
func TestInboxLateRestrictedStaysRestricted(t *testing.T) {
	e, fa, sent, _ := lateEnv(t)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	require.Eventually(t, func() bool {
		v, known := e.th.AgentVariant(e.ctx, main.ID)
		return known && v == ""
	}, 10*time.Second, 20*time.Millisecond, "主线以完整表起来")
	id := e.workRow()
	e.c.host = hostDown
	at := e.clk.Now().UTC().Format(time.RFC3339)
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "hook", ThreadID: id, Outcome: "completed", Text: "payload", Restricted: true})
	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	require.True(t, fa.fireInbox())
	e.clk.Add(inboxMaxAge + time.Minute)
	e.c.retryInbox(e.ctx)
	require.Equal(t, 2, e.pendingInbox())

	e.c.host = hostStub{}
	e.clk.Add(inboxLateEvery)
	first := waitSent(t, e, fa, sent)
	v, known := e.th.AgentVariant(e.ctx, main.ID)
	assert.True(t, known)
	assert.EqualValues(t, apigen.AgentVariantMainRestricted, v)
	assert.Contains(t, first, `"reply":"payload"`)
	assert.Contains(t, first, `"receivedAt":"`+at+`"`)
	second := waitSent(t, e, fa, sent)
	assert.True(t, strings.HasPrefix(second, researchHeader+" 1 finding(s).\n"), second)
	assert.Contains(t, second, `"receivedAt":"`+at+`"`)
	assert.Contains(t, second, `"summary":"S1"`)
	for _, st := range e.orbs.Starts(main.ID)[1:] {
		require.NotNil(t, st.Variant, "投递期间没有以完整表启动过")
	}
}

// 积压的迟到收件再多，也不占新收件的读取名额，不让主线停在受限的一段。
func TestInboxLateBacklogDoesNotBlockNewResults(t *testing.T) {
	e, fa, sent, _ := lateEnv(t)
	id := e.workRow()
	e.c.host = hostDown
	for i := range inboxScan + 1 {
		e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "trigger", SourceID: "hook", SourceName: fmt.Sprint(i), ThreadID: id, Outcome: "completed", Text: "old", Restricted: true})
	}
	require.True(t, fa.fireInbox())
	e.clk.Add(inboxMaxAge + time.Minute)
	e.c.retryInbox(e.ctx)
	e.clk.Add(inboxLateWindow)
	e.c.host = hostStub{}
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "new", ThreadID: id, Outcome: "completed", Text: "fresh"})
	require.True(t, fa.fireInbox())
	items := inboxItems(t, recvLate(t, sent))
	require.Len(t, items, 1)
	assert.Equal(t, "fresh", items[0].Reply)
	assert.False(t, items[0].Late)
	assert.Equal(t, inboxScan+1, e.pendingInbox())
	assert.False(t, e.c.botMain("bot_primary").restrict.want)
}
