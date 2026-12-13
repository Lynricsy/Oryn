package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestDoneWaitsForAdvisors(t *testing.T) {
	settledIdle := func(id string, advisorWait bool) threads.StateEvent {
		return threads.StateEvent{ThreadID: id, Prev: threads.StateWorking, State: threads.StateIdle, AdvisorWait: advisorWait}
	}

	t.Run("全部表态后才开始去抖", func(t *testing.T) {
		f := newFixture(t)
		id := f.thread("t")
		f.s.StateChanged(settledIdle(id, true))
		assert.Equal(t, []time.Duration{defaultAdvisorWait}, f.timers.Delays(), "先只有等待上限")
		f.s.AdvisorsSettled(id)
		assert.Equal(t, []time.Duration{defaultDoneDelay}, f.timers.Delays(), "表态后改为普通去抖")
		f.flush()
		require.Len(t, f.notifications(), 1)
	})

	t.Run("advisor 唤醒 agent 时不发上一轮的完成通知", func(t *testing.T) {
		f := newFixture(t)
		id := f.thread("t")
		f.s.StateChanged(settledIdle(id, true))
		f.s.StateChanged(threads.StateEvent{ThreadID: id, Prev: threads.StateIdle, State: threads.StateWorking})
		f.s.AdvisorsSettled(id) // 上一轮的迟到结算：没有在等的定时器，不应复活通知
		f.flush()
		assert.Empty(t, f.notifications())

		f.s.StateChanged(settledIdle(id, false))
		f.flush()
		require.Len(t, f.notifications(), 1, "被唤醒的那一轮结束后照常通知")
	})

	t.Run("等待上限到了照常发送", func(t *testing.T) {
		f := newFixture(t)
		id := f.thread("t")
		f.s.StateChanged(settledIdle(id, true))
		f.flush()
		require.Len(t, f.notifications(), 1)
	})

	t.Run("没在等 advisor 时结算不改去抖", func(t *testing.T) {
		f := newFixture(t)
		id := f.thread("t")
		f.s.StateChanged(settledIdle(id, false))
		f.s.AdvisorsSettled(id)
		assert.Equal(t, []time.Duration{defaultDoneDelay}, f.timers.Delays())
		assert.Equal(t, 1, f.timers.Active())
	})
}
