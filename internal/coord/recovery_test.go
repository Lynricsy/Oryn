package coord

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// sentMsg 是 autoDeliver 收到的一条自动消息。
type sentMsg struct {
	threadID string
	m        threads.AutoMessage
}

// captureDeliver 记下每条自动消息并立即接受。
type captureDeliver struct {
	mu   sync.Mutex
	msgs []sentMsg
}

func (c *captureDeliver) deliver(_ context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	c.mu.Lock()
	c.msgs = append(c.msgs, sentMsg{threadID: threadID, m: m})
	c.mu.Unlock()
	if ack != nil {
		ack(nil)
	}
	return func() bool { return false }, nil
}

func (c *captureDeliver) to(threadID string) []threads.AutoMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []threads.AutoMessage
	for _, s := range c.msgs {
		if s.threadID == threadID {
			out = append(out, s.m)
		}
	}
	return out
}

// M40 S5：重启后，主线立即收到一条恢复提示（create_thread 自动核实为已生效、电脑上的写操作「不确定」、视图作答已丢失）；
// 其它助手对话等到下一次进入 working 才以 steer 收到；被接受后不再重复；没有中断项时不投。
func TestRecoveryNotices(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	other := e.assistant()

	// 主线：create_thread 已建出子线程、但没来得及记 done（进程在这之后退出）
	r := e.call(main, ToolCreateThread, `{"prompt":"修 CI 的超时"}`, true)
	require.False(t, r.IsError, r.Text)
	child := details(t, r)["threadId"].(string)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE host_tool_intents SET state = 'pending', boot_id = 'boot_old' WHERE thread_id = ?`, main.ID)
	require.NoError(t, err)
	insert := func(threadID, tool, class, summary string) {
		id := "hti_" + tool + threadID[len(threadID)-4:]
		_, err := e.st.Q.InsertHostToolIntent(e.ctx, db.InsertHostToolIntentParams{ID: id, ThreadID: threadID, CallKey: id, ToolName: tool,
			Class: class, Summary: summary, BootID: "boot_old", StartedAt: e.c.nowMs() + 1})
		require.NoError(t, err)
	}
	insert(main.ID, computerToolPrefix+"bash", intentVerify, `{"command":"pnpm publish"}`)
	insert(main.ID, ToolRenderUI, intentRedo, "Pick a plan")
	insert(other.ID, ToolArchiveThread, intentRedo, `{"threadId":"thr_x"}`)

	// 「重启」
	c2 := New(Config{Now: e.clk.Now, PublicURL: "https://oryn.test/"}, e.st, e.th, nil, hostStub{}, e.sched)
	sink := &captureDeliver{}
	c2.autoDeliver = sink.deliver
	c2.interruptIntents(e.ctx)
	c2.noticeRecovery(e.ctx)

	got := sink.to(main.ID)
	require.Len(t, got, 1)
	text := got[0].Text
	assert.False(t, got[0].Steer)
	assert.True(t, strings.HasPrefix(got[0].Tag, recoveryTagPrefix), got[0].Tag)
	assert.True(t, strings.HasPrefix(text, "[Oryn recovery · automatic] "), text)
	assert.Contains(t, text, "- create_thread (verify) at ")
	assert.Contains(t, text, "修 CI 的超时")
	assert.Contains(t, text, "it DID take effect: thread "+child+" exists. Do not create it again.")
	assert.Contains(t, text, "- computer_bash (verify) at ")
	assert.Contains(t, text, "unknown whether it took effect")
	assert.Contains(t, text, "- render_ui (redo) at ")
	assert.Contains(t, text, "the owner's answer to this view was lost")
	assert.NotContains(t, text, "archive_thread", "别的对话的中断项不进主线")
	assert.Empty(t, sink.to(other.ID), "普通助手对话不为恢复提示被唤醒")

	require.Eventually(t, func() bool {
		var n int
		require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM host_tool_intents WHERE thread_id = ? AND noticed_at IS NULL`, main.ID).Scan(&n))
		return n == 0
	}, 5*time.Second, 10*time.Millisecond, "被接受后记为已提示")
	c2.noticeRecovery(e.ctx)
	assert.Len(t, sink.to(main.ID), 1, "已提示的不再投")

	// 普通对话下一次进入 working 时以 steer 插进那一回合，只一次
	c2.StateChanged(threads.StateEvent{ThreadID: other.ID, Prev: threads.StateIdle, State: threads.StateWorking})
	require.Eventually(t, func() bool { return len(sink.to(other.ID)) == 1 }, 5*time.Second, 10*time.Millisecond)
	m := sink.to(other.ID)[0]
	assert.True(t, m.Steer)
	assert.Contains(t, m.Text, "- archive_thread (redo) at ")
	assert.Contains(t, m.Text, "safe to repeat if still needed")
	c2.StateChanged(threads.StateEvent{ThreadID: other.ID, Prev: threads.StateIdle, State: threads.StateWorking})
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, sink.to(other.ID), 1)
}
