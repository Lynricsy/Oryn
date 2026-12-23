package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 回合结束时状态没写进库（数据库繁忙）：之后没有任何事件，也要补写成 idle 并推送，不能一直显示「运行中」。
func TestUnsavedStateIsWrittenLater(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.stateRetry = 20 * time.Millisecond
	th, _, _ := readyThread(f)
	sink := &indexSink{}
	f.s.SetSink(sink)
	row := func() (string, bool, int64) {
		r, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		return r.State, r.Unread, r.StateChangedAt
	}
	f.frame(th, `{"type":"agent_start"}`)
	st, _, _ := row()
	require.Equal(t, StateWorking, st)

	_, err := f.st.DB.ExecContext(f.ctx, `CREATE TRIGGER inject_failure BEFORE UPDATE OF state ON threads BEGIN SELECT RAISE(ABORT, 'injected write failure'); END`)
	require.NoError(t, err)
	before := time.Now().UnixMilli()
	f.frame(th, `{"type":"agent_end","isTerminal":true}`)
	after := time.Now().UnixMilli()
	time.Sleep(100 * time.Millisecond)
	st, unread, _ := row()
	assert.Equal(t, StateWorking, st)
	assert.False(t, unread)
	_, err = f.st.DB.ExecContext(f.ctx, `DROP TRIGGER inject_failure`)
	require.NoError(t, err)

	require.Eventually(t, func() bool { st, _, _ := row(); return st == StateIdle }, 5*time.Second, 10*time.Millisecond)
	_, unread, at := row()
	assert.True(t, unread, "未读与状态一起补写")
	assert.GreaterOrEqual(t, at, before)
	assert.LessOrEqual(t, at, after, "状态时间是回合结束时，不是补写时")
	require.Eventually(t, func() bool {
		ups := sink.snapshot()
		return len(ups) > 0 && string(ups[len(ups)-1].State) == StateIdle
	}, 5*time.Second, 10*time.Millisecond)
	th.mu.Lock()
	defer th.mu.Unlock()
	assert.Zero(t, th.stateUnsaved)
}
