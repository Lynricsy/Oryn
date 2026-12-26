package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 做完还要换人查：做完那一刻不出声；查过了说一次做完，要主人定时说的是要定什么，定了就撤掉。
func TestReviewHoldsDoneNotification(t *testing.T) {
	f := newFixture(t)
	id := f.thread("加个导出")
	f.s.SetReviews(func(string) bool { return true })
	stop := func() {
		f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle})
		f.advance(time.Minute)
	}
	stop()
	require.Empty(t, f.pushed())

	f.s.ReviewAsked(id, "查了 3 遍还没过，还有 1 处没改")
	f.advance(time.Minute)
	n := f.notifications()
	require.Len(t, n, 1)
	assert.Equal(t, KindInput, n[0].Kind)
	assert.Equal(t, "查了 3 遍还没过，还有 1 处没改", n[0].Body)
	f.s.ReviewAsked(id, "查了 3 遍还没过，还有 1 处没改") // 控制面重启后又登记一遍
	f.advance(time.Minute)
	require.Len(t, f.notifications(), 1)
	f.s.ReviewAnswered(id)
	f.s.processEvents(f.ctx)
	assert.NotNil(t, f.notifications()[0].ResolvedAt)

	f.s.ReviewDone(id)
	f.advance(time.Minute)
	assert.Equal(t, []string{KindInput, KindDone}, f.pushed())
}
