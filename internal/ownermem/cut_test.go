package ownermem_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 忘掉时还没同步到控制面的旧内容，序号在遗忘水位之后：等到第一条新消息才接着写，之前的一律不写。从没写过的线程也一样能先忘掉。
func TestForgetSourceSkipsUnsyncedEntries(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "a", "work", "idle", 1, time.Hour)
	e.thread(t, "b", "work", "working", 1, time.Hour) // 还没到写入的时候
	require.Equal(t, 1, e.scan(t))
	_, err := e.svc.ForgetSource(ctx, "a")
	require.NoError(t, err)
	_, err = e.svc.ForgetSource(ctx, "b")
	require.Error(t, err, "没写过：如实说没有，但分界已记下")
	e.exec(t, `UPDATE threads SET state = 'idle' WHERE id = 'b'`)

	texts := func(from int) string {
		e.hs.mu.Lock()
		defer e.hs.mu.Unlock()
		b, _ := json.Marshal(e.hs.retains[from:])
		return string(b)
	}
	n := e.retainCount()
	for _, id := range []string{"a", "b"} {
		e.turns(t, id, 1, 2) // 晚到的旧内容
		e.touch(t, id, 40*time.Minute)
	}
	e.scan(t)
	assert.Equal(t, n, e.retainCount(), "还没有新消息：什么也不写")
	for _, id := range []string{"a", "b"} {
		require.NoError(t, e.st.Q.OpenMemoryCuts(ctx, db.OpenMemoryCutsParams{ThreadID: id, Key: "new", MsgAt: 777, Anchor: 0}))
		e.turns(t, id, 3, 1)
		e.exec(t, `UPDATE entries SET payload = json_set(payload, '$.message.timestamp', 777) WHERE thread_id = ? AND entry_id = 'e6'`, id)
		e.touch(t, id, 35*time.Minute)
	}
	e.scan(t)
	got := texts(n)
	assert.Contains(t, got, "第 3 个问题")
	for i := range 3 {
		assert.NotContains(t, got, fmt.Sprintf("第 %d 个", i))
	}
}
