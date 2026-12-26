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

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

const (
	// dbBusy 是磁盘停顿时 omp 的退出原因（真实 Core 抓到的），brokenOmp 是一直起不来的崩溃。
	dbBusy    = `SQLiteError: database is locked (errno: 5, code: "SQLITE_BUSY")`
	brokenOmp = "Error: broken install"
)

// busyOmp 让 agent 的前 fails 次启动报 msg 退出，返回启动次数。
func busyOmp(t *testing.T, fails int, msg string) (starts func() int) {
	t.Helper()
	dir := t.TempDir()
	count, wrap := filepath.Join(dir, "starts"), filepath.Join(dir, "omp")
	// 只有真正的会话启动（--mode）算数，取版本之类的照常
	require.NoError(t, os.WriteFile(wrap, fmt.Appendf(nil, `#!/bin/sh
case "$*" in *--mode*)
	echo x >> '%[1]s'
	if [ "$(wc -l < '%[1]s')" -le %[2]d ]; then
		echo '%[4]s' >&2
		exit 1
	fi
esac
exec '%[3]s' "$@"
`, count, fails, filepath.Join(binDir, "fakeomp"), msg), 0o755))
	t.Setenv("ORYN_AGENT_BIN", wrap) // orbd 在建线程时才启动，此时继承
	return func() int {
		b, _ := os.ReadFile(count)
		return strings.Count(string(b), "\n")
	}
}

// agent 启动就退出：orbd 自动重启最多 3 次，期间受理的消息留着，起来后各送达一次。一直起不来的线程报错（不停在准备中），点重试或再发
// 一条消息都重新计数，先前的消息仍按顺序各送达一次。磁盘停顿引起的（agent.db 被锁）不占这 3 次，停顿过去就自己起来。
func TestFullStackAgentBusyAtStart(t *testing.T) {
	for name, tc := range map[string]struct {
		fails int
		msg   string
		retry string
	}{
		"自动重启后起来":   {fails: 3, msg: brokenOmp},
		"耗尽后点重试":    {fails: 7, msg: brokenOmp, retry: "wake"},
		"耗尽后再发一条":   {fails: 7, msg: brokenOmp, retry: "send"},
		"数据库锁着不占次数": {fails: 4, msg: dbBusy},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
			starts := busyOmp(t, tc.fails, tc.msg)
			var created struct {
				Thread threadView `json:"thread"`
			}
			s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "第一条", "executor": map[string]any{"kind": "new_orb", "provider": "local"}}, &created, 201)
			id := created.Thread.ID
			reply := make(chan json.RawMessage, 2)
			send := func(key, text string) {
				b, _ := json.Marshal(map[string]string{"type": "follow_up", "message": text})
				require.NoError(t, s.srv.Threads.CommandKeyed(context.Background(), id, key, b, func(b json.RawMessage) { reply <- b }))
			}
			require.Eventually(t, func() bool { return starts() > 0 }, 60*time.Second, 5*time.Millisecond, "没有启动过")
			send("busy-key-2", "第二条")
			want := []string{"第一条", "第二条"}
			if tc.retry != "" {
				th := s.waitThread(id, 60*time.Second, func(v threadView) bool {
					assert.False(t, v.State == "error" && starts() < 4, "还会自动重启，不能先报错")
					return v.State == "error"
				})
				require.NotNil(t, th.Error, "要说明出错的原因")
				assert.Equal(t, "agent_failed", th.Error.Kind)
				assert.Equal(t, 4, starts(), "首次加三次重启")
				assert.Empty(t, s.userTexts(id))
				if tc.retry == "send" {
					send("busy-key-3", "第三条")
					want = append(want, "第三条")
				} else {
					s.rest("POST", "/api/v1/threads/"+id+"/wake", nil, nil, 202)
				}
			}
			require.Eventually(t, func() bool {
				if tc.retry == "" {
					assert.NotEqual(t, "error", s.threadRow(id).State, "还会自动重启，不能先报错")
				}
				return len(s.userTexts(id)) >= len(want)
			}, 60*time.Second, 20*time.Millisecond, "消息没有送达")
			s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
			assert.Equal(t, want, s.userTexts(id), "按顺序各一次")
			assert.Equal(t, tc.fails+1, starts())
			for range want[1:] {
				select {
				case b := <-reply:
					assert.Contains(t, string(b), `"success":true`)
				case <-time.After(10 * time.Second):
					t.Fatal("没有应答")
				}
			}
		})
	}
}

// 启动一直被拖住时主人停止（取回消息）：不再自动启动（打开页面、常驻检查也不行），环境照常能冻结；再发一条才重新启动，取回的
// 那条不执行。
func TestFullStackStopWhileStartStalls(t *testing.T) {
	for _, attach := range []bool{true, false} {
		t.Run(map[bool]string{true: "带附件", false: "带标题"}[attach], func(t *testing.T) {
			idle := config.Duration(6 * time.Second)
			s := newStack(t, config.Idle{AgentIdle: idle, UserIdle: idle, StopAfterFrozen: config.Duration(24 * time.Hour)})
			starts := busyOmp(t, 3, dbBusy)
			req := map[string]any{"prompt": "第一条", "title": "标题", "executor": map[string]any{"kind": "new_orb", "provider": "local"}}
			if attach {
				req["attachments"] = []string{s.upload("a.txt", "", []byte("x")).ID}
			}
			var created struct {
				Thread threadView `json:"thread"`
			}
			s.rest("POST", "/api/v1/threads", req, &created, 201)
			id := created.Thread.ID
			require.Eventually(t, func() bool { return starts() == 3 }, 60*time.Second, 5*time.Millisecond)
			_, err := s.srv.Threads.ReturnWaiting(context.Background(), id, []string{"first-message"})
			require.NoError(t, err)
			th := s.waitThread(id, 10*time.Second, func(v threadView) bool { return v.State == "idle" })
			s.srv.Threads.Focus(context.Background(), "conn-1", id)
			require.NoError(t, s.srv.Threads.KeepWarm(context.Background(), id))
			time.Sleep(5 * time.Second) // 不停的话 4 秒后就是第 4 次
			assert.Equal(t, 3, starts(), "停止之后不能再自动启动")
			s.waitOrbState(th.OrbID, "frozen", 30*time.Second)
			assert.Equal(t, 3, starts())
			frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": "第二条"})
			require.NoError(t, s.srv.Threads.CommandKeyed(context.Background(), id, "stall-key-2", frame, func(json.RawMessage) {}))
			require.Eventually(t, func() bool { return len(s.userTexts(id)) > 0 }, 60*time.Second, 20*time.Millisecond)
			s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
			assert.Equal(t, []string{"第二条"}, s.userTexts(id))
		})
	}
}

// 定时新开的线程一直起不来：运行按失败结算，不会一直等。
func TestE2EScheduleAgentNeverStarts(t *testing.T) {
	useM19Notify(t)
	useSchedClock(t)
	s, _ := newM9Stack(t)
	busyOmp(t, 1000, brokenOmp)
	var sc apigen.Schedule
	s.rest("POST", "/api/v1/schedules", map[string]any{"mode": "new_thread", "name": "digest", "kind": "every", "every": "1h", "prompt": "跑一次"}, &sc, 201)
	var run apigen.ScheduleRun
	s.rest("POST", "/api/v1/schedules/"+sc.ID+"/run", nil, &run, 200)
	done := s.waitRun(sc.ID, 1, "failed")
	require.NotNil(t, done.Error)
	assert.Equal(t, "thread_error", *done.Error)
}
