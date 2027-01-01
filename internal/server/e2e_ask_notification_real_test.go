package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/stretchr/testify/require"
)

func realAskNotification(t *testing.T) (*stopRig, apigen.Notification) {
	t.Helper()
	r := newStopRig(t)
	w := r.dial()
	w.send(map[string]any{"type": "sub", "threadId": r.id})
	first := r.owner()
	args, _ := json.Marshal(map[string]string{"html": `<form><fieldset><legend>选哪个</legend><label><input type="radio" name="x" value="jia" checked> 甲方案</label><label><input type="radio" name="x" value="yi"> 乙方案</label></fieldset></form>`})
	r.llm.mu.Lock()
	r.llm.calls = map[string][]map[string]any{first: {{"name": "ask", "arguments": string(args)}}}
	r.llm.mu.Unlock()
	r.running(first)
	close(r.llm.gate(first))
	var n apigen.Notification
	w.until(30*time.Second, func(m wsMsg) bool {
		n = m.Notification
		return n.ThreadID != nil && *n.ThreadID == r.id && n.Kind == "input"
	})
	require.NotNil(t, n.Request, "实时通知缺少表单")
	require.NotNil(t, n.QuickAnswer)
	require.Equal(t, new(true), n.QuickAnswer.Ask)
	require.Len(t, n.QuickAnswer.Options, 2)
	var list apigen.NotificationList
	r.rest("GET", "/api/v1/notifications", nil, &list, 200)
	require.Equal(t, n.ID, list.Notifications[0].ID)
	require.Equal(t, n.QuickAnswer, list.Notifications[0].QuickAnswer)
	return r, n
}

// 不靠切换到线程页补数据：第一条实时通知就能发起暂存和撤回。
func TestRealOmpAskNotification(t *testing.T) {
	r, n := realAskNotification(t)
	var list apigen.NotificationList
	// 复用同一份控制面数据，orbd 与等待作答的 omp 保持运行。
	r.restart()
	require.Eventually(t, func() bool {
		pending := r.srv.Threads.PendingRequests()[r.id]
		return len(pending) == 1
	}, 30*time.Second, 20*time.Millisecond)
	r.coreSettled()
	checkRecoveredAsk(t, r)
	r.rest("GET", "/api/v1/notifications", nil, &list, 200)
	require.Equal(t, n.ID, list.Notifications[0].ID)
	require.Equal(t, n.QuickAnswer, list.Notifications[0].QuickAnswer)
	var held apigen.HeldAnswer
	r.rest("POST", "/api/v1/held-answers", map[string]any{"key": "undo-ask-test", "notification": map[string]any{"id": n.ID, "option": 0}}, &held, 200)
	require.Equal(t, apigen.HeldAnswerHeld, held.State)
	r.rest("POST", "/api/v1/held-answers/"+held.ID+"/undo", nil, &held, 200)
	require.Equal(t, apigen.HeldAnswerUndone, held.State)
	require.Len(t, r.srv.Threads.PendingRequests()[r.id], 1)
	r.rest("POST", "/api/v1/notifications/"+n.ID+"/answer", map[string]any{"option": 1}, nil, 200)
	r.idle()
}

func TestRealOmpAskReplayAfterUndelivered(t *testing.T) {
	r, n := realAskNotification(t)
	th := r.waitThread(r.id, 30*time.Second, func(v threadView) bool { return v.State == "awaiting_input" })
	var req struct{ ID string }
	require.NoError(t, json.Unmarshal(r.srv.Threads.PendingRequests()[r.id][0], &req))

	// 让 orbd 无法读取这次作答，重启控制面丢掉尚未交付的命令。
	pid := procOf(t, r.stack, th.OrbID, filepath.Join(binDir, "orbd"))
	require.NoError(t, syscall.Kill(pid, syscall.SIGSTOP))
	defer func() {
		if pid != 0 {
			_ = syscall.Kill(pid, syscall.SIGCONT)
		}
	}()
	waitStopped(t, pid)
	r.srv.Orbs.Kick(th.OrbID, "test")
	require.Eventually(t, func() bool { _, up := r.srv.Orbs.Ctl(th.OrbID); return !up }, 10*time.Second, 10*time.Millisecond)
	frame, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": req.ID, "data": map[string]string{"x": "jia"}})
	_, err := r.srv.Threads.UIResponseKeyed(t.Context(), r.id, "undelivered-ask", frame)
	require.NoError(t, err)
	r.restart()
	require.NoError(t, syscall.Kill(pid, syscall.SIGCONT))
	pid = 0
	require.Eventually(t, func() bool {
		pending := r.srv.Threads.PendingRequests()[r.id]
		if len(pending) != 1 {
			return false
		}
		var got struct{ ID string }
		return json.Unmarshal(pending[0], &got) == nil && got.ID == req.ID
	}, 30*time.Second, 20*time.Millisecond)
	r.coreSettled()
	var list apigen.NotificationList
	r.rest("GET", "/api/v1/notifications", nil, &list, 200)
	var open []apigen.Notification
	for _, item := range list.Notifications {
		if item.ThreadID != nil && *item.ThreadID == r.id && item.Kind == "input" && item.ResolvedAt == nil {
			open = append(open, item)
		}
	}
	require.Len(t, open, 1)
	require.Equal(t, n.ID, open[0].ID)
	require.NotNil(t, open[0].Request)
	require.Equal(t, n.QuickAnswer, open[0].QuickAnswer)
	r.rest("POST", "/api/v1/notifications/"+n.ID+"/answer", map[string]any{"option": 1}, nil, 200)
	r.idle()
}

func checkRecoveredAsk(t *testing.T, r *stopRig) {
	t.Helper()
	var calls []json.RawMessage
	require.NoError(t, r.srv.Threads.Subscribe(context.Background(), r.id, func(s threads.Snapshot) {
		for _, raw := range s.Agent.Live {
			var frame struct{ Type, ToolName string }
			require.NoError(t, json.Unmarshal(raw, &frame))
			if frame.Type == "tool_execution_start" && frame.ToolName == "ask" {
				calls = append(calls, raw)
			}
		}
	}))
	require.Len(t, calls, 1)
	require.NotContains(t, string(calls[0]), `"orynAt"`)
}
