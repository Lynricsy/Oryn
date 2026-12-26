package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 命令在跑时重启控制面：再打开线程，那张工具卡仍是运行中，看得到之后的输出；跑完即收掉，命令只执行一次。
func TestE2EToolRunningAcrossRestartRealOmp(t *testing.T) {
	r := newStopRig(t)
	name := r.owner()
	args, _ := json.Marshal(map[string]any{"command": "for i in $(seq 1 24); do echo tick-$i; sleep 0.5; done"})
	r.llm.mu.Lock()
	r.llm.calls = map[string][]map[string]any{name: {{"name": "bash", "arguments": string(args)}}}
	r.llm.mu.Unlock()
	r.running(name)
	close(r.llm.gate(name))
	live := func() string {
		var out []byte
		require.NoError(t, r.srv.Threads.Subscribe(context.Background(), r.id, func(s threads.Snapshot) { out, _ = json.Marshal(s.Agent.Live) }))
		return string(out)
	}
	require.Eventually(t, func() bool { return strings.Contains(live(), "tick-3") }, 30*time.Second, 100*time.Millisecond)
	r.restart()
	require.Eventually(t, func() bool {
		l := live()
		return strings.Contains(l, "tool_execution_start") && strings.Contains(l, "tick-12")
	},
		30*time.Second, 100*time.Millisecond, "重启后看不到在跑的命令和输出")
	r.idle()
	require.Eventually(t, func() bool { return live() == "[]" }, 10*time.Second, 100*time.Millisecond, "结果入库后收掉")
}
