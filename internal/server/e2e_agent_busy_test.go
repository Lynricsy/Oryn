package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
)

// 同一个全新 HOME 里几个 omp 同时首次启动，会互相锁住 agent.db，报 SQLITE_BUSY 退出。orbd 自动重启最多 3 次，期间受理的消息留着、
// 起来后各送达一次；一直起不来的线程报错，点重试后照样各送达一次。
func TestFullStackAgentBusyAtStart(t *testing.T) {
	for name, fails := range map[string]int{"重启后起来": 3, "重启耗尽后重试": 4} {
		t.Run(name, func(t *testing.T) {
			s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
			dir := t.TempDir()
			starts := filepath.Join(dir, "starts")
			wrap := filepath.Join(dir, "omp")
			// 只有真正的会话启动（--mode）算数，取版本之类的照常
			require.NoError(t, os.WriteFile(wrap, fmt.Appendf(nil, `#!/bin/sh
case "$*" in *--mode*)
	echo x >> '%[1]s'
	if [ "$(wc -l < '%[1]s')" -le %[2]d ]; then
		echo 'SQLiteError: database is locked (errno: 5, code: "SQLITE_BUSY")' >&2
		exit 1
	fi
esac
exec '%[3]s' "$@"
`, starts, fails, filepath.Join(binDir, "fakeomp")), 0o755))
			t.Setenv("ORYN_AGENT_BIN", wrap) // orbd 在建线程时才启动，此时继承

			var created struct {
				Thread threadView `json:"thread"`
			}
			s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "第一条", "executor": map[string]any{"kind": "new_orb", "provider": "local"}}, &created, 201)
			id := created.Thread.ID
			count := func() int {
				b, _ := os.ReadFile(starts)
				return strings.Count(string(b), "\n")
			}
			require.Eventually(t, func() bool { return count() > 0 }, 60*time.Second, 5*time.Millisecond, "没有启动过")
			reply := make(chan json.RawMessage, 1)
			require.NoError(t, s.srv.Threads.CommandKeyed(context.Background(), id, "busy-key-2", json.RawMessage(`{"type":"follow_up","message":"第二条"}`), func(b json.RawMessage) { reply <- b }))

			if fails > 3 {
				th := s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "error" })
				assert.NotNil(t, th.Error, "要说明出错的原因")
				assert.Equal(t, 4, count(), "首次加三次重启")
				assert.Empty(t, s.userTexts(id))
				open, err := s.srv.Store.Q.ListOpenThreadSends(context.Background(), id)
				require.NoError(t, err)
				assert.NotEmpty(t, open, "没送达的消息还在库里")
				s.rest("POST", "/api/v1/threads/"+id+"/wake", nil, nil, 202)
			}
			require.Eventually(t, func() bool { return len(s.userTexts(id)) >= 2 }, 60*time.Second, 20*time.Millisecond, "消息没有送达")
			s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
			assert.Equal(t, []string{"第一条", "第二条"}, s.userTexts(id), "按顺序各一次")
			select {
			case b := <-reply:
				assert.Contains(t, string(b), `"success":true`)
			case <-time.After(10 * time.Second):
				t.Error("第二条没有应答")
			}
		})
	}
}
