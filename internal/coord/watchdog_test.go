package coord

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// watchdogAborts 返回看门狗对 threadID 的处置记录数。
func (e *env) watchdogAborts(threadID string) int {
	n := 0
	for _, a := range e.actions() {
		if a.Action == string(apigen.ActionAbortThread) && deref(a.TargetThreadID) == threadID && strings.HasPrefix(a.Summary, "watchdog:") {
			n++
		}
	}
	return n
}

// M36 S7：working 且 10 分钟没有帧、没有在途宿主工具、没有异步工作 → 中止并在回到空闲后投说明；有在途工具、有异步
// 工作、刚有帧或刚进入 working 时不处置；30 分钟内不重复处置。
func TestWatchdog(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	now := e.c.nowMs()
	setWorking := func(since int64) {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'working', state_changed_at = ? WHERE id = ?`, since, a.ID)
		require.NoError(t, err)
	}
	var mu sync.Mutex
	prog := threads.Progress{Working: true, LastFrameAt: now - 11*time.Minute.Milliseconds()}
	e.c.progress = func(id string) (threads.Progress, bool) {
		mu.Lock()
		defer mu.Unlock()
		return prog, id == a.ID
	}
	set := func(p threads.Progress) {
		mu.Lock()
		prog = p
		mu.Unlock()
	}
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver
	setWorking(now - 20*time.Minute.Milliseconds())

	old := now - 11*time.Minute.Milliseconds()
	for _, c := range []struct {
		why string
		p   threads.Progress
	}{
		{"有在途宿主工具（如 30 分钟上限的 computer_bash）", threads.Progress{Working: true, HostCalls: 1, LastFrameAt: old}},
		{"Core 有未完成的异步工作", threads.Progress{Working: true, PendingAsync: true, LastFrameAt: old}},
		{"5 分钟前还有帧", threads.Progress{Working: true, LastFrameAt: now - 5*time.Minute.Milliseconds()}},
	} {
		set(c.p)
		e.c.watchdog(e.ctx)
		assert.Zero(t, e.watchdogAborts(a.ID), c.why)
	}
	// 刚进入 working（上一回合的帧很旧）：从进入 working 算
	set(threads.Progress{Working: true, LastFrameAt: old})
	setWorking(now - time.Minute.Milliseconds())
	e.c.watchdog(e.ctx)
	assert.Zero(t, e.watchdogAborts(a.ID), "回合刚开始")

	setWorking(now - 20*time.Minute.Milliseconds())
	e.c.watchdog(e.ctx)
	assert.Equal(t, 1, e.watchdogAborts(a.ID))
	assert.Empty(t, sink.to(a.ID), "回到空闲之前不投说明")
	e.c.StateChanged(threads.StateEvent{ThreadID: a.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	require.Eventually(t, func() bool { return len(sink.to(a.ID)) == 1 }, 5*time.Second, 10*time.Millisecond)
	m := sink.to(a.ID)[0]
	assert.Equal(t, watchdogText, m.Text)
	assert.True(t, strings.HasPrefix(m.Tag, "wdg_"), m.Tag)

	// 30 分钟内不重复处置；之后可以
	e.c.watchdog(e.ctx)
	assert.Equal(t, 1, e.watchdogAborts(a.ID))
	e.clk.Add(31 * time.Minute)
	set(threads.Progress{Working: true, LastFrameAt: e.c.nowMs() - 11*time.Minute.Milliseconds()})
	e.c.watchdog(e.ctx)
	assert.Equal(t, 2, e.watchdogAborts(a.ID))
}
