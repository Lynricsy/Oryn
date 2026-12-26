package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 做完还要换人查：做完那一刻不出声，查过了说一次做完。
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

	f.s.ReviewDone(id)
	f.advance(time.Minute)
	assert.Equal(t, []string{KindDone}, f.pushed())
}
