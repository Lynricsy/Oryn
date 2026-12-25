package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 带 --until 的循环在真实的 Core 上每轮之后执行条件命令，条件满足就停，不会跑满次数。控制面按 orbd 报告的版本放行。
// 没有钉住的 omp 时跳过（CI 没有）。
func TestE2ELoopConditionRealOmp(t *testing.T) {
	r := newStopRig(t)
	command := func(frame map[string]any) (ok bool, raw string, data struct {
		Enabled   bool
		Condition json.RawMessage
	}) {
		t.Helper()
		b, _ := json.Marshal(frame)
		ch := make(chan json.RawMessage, 1)
		require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, b, func(m json.RawMessage) { ch <- m }))
		select {
		case m := <-ch:
			resp := struct {
				Success bool
				Data    any
			}{Data: &data}
			require.NoError(t, json.Unmarshal(m, &resp), string(m))
			return resp.Success, string(m), data
		case <-time.After(30 * time.Second):
			require.FailNow(t, "没有应答", string(b))
			return
		}
	}

	runs := filepath.Join(t.TempDir(), "runs")
	count := func() int {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "x")
	}
	text, name := r.hold()
	close(r.llm.gate(name)) // 每一轮都立刻答完
	// 第三次检查时满足；条件不执行的话会跑满 10 轮
	args := "10 --until 'echo x >> " + runs + "; test $(wc -l < " + runs + ") -ge 3' " + text
	ok, raw, state := command(map[string]any{"type": "set_loop_mode", "enabled": true, "args": args})
	require.True(t, ok, raw)
	assert.NotEmpty(t, state.Condition, raw)

	require.Eventually(t, func() bool {
		_, _, s := command(map[string]any{"type": "get_loop_mode"})
		return !s.Enabled
	}, 90*time.Second, 200*time.Millisecond, "循环没有停")
	r.idle()
	assert.Equal(t, 3, count(), "条件满足的那次检查之后不再有新的一轮")
	r.llm.mu.Lock()
	defer r.llm.mu.Unlock()
	assert.Equal(t, 3, r.llm.seen[name], "任务一共跑了三轮")
}
