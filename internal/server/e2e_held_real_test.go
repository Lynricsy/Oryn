package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/stretchr/testify/require"
)

// 同一个连接上旧页面直接作答，不能把后面的 ping、同一线程的 get_state 或到点投递堵在读循环里。
func TestRealOmpHeldAnswerDoesNotBlockWS(t *testing.T) {
	r := newStopRig(t)
	w := r.dial()
	first := r.owner()
	args, _ := json.Marshal(map[string]string{"html": `<form><label>意见<input type="text" name="choice"></label></form>`})
	r.llm.mu.Lock()
	r.llm.calls = map[string][]map[string]any{first: {{"name": "ask", "arguments": string(args)}}}
	r.llm.mu.Unlock()
	r.running(first)
	close(r.llm.gate(first))
	r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "awaiting_input" })
	pending := r.srv.Threads.PendingRequests()[r.id]
	require.Len(t, pending, 1)
	var ask struct{ ID string }
	require.NoError(t, json.Unmarshal(pending[0], &ask))
	frame := map[string]any{"type": "extension_ui_response", "id": ask.ID, "data": map[string]string{"choice": "held-response"}}
	var held apigen.HeldAnswer
	r.rest("POST", "/api/v1/held-answers", map[string]any{"key": "ws-001234", "ui": map[string]any{"threadId": r.id, "response": frame}}, &held, 200)
	require.Equal(t, apigen.HeldAnswerHeld, held.State)
	w.until(time.Second, func(m wsMsg) bool { return m.Type == "held_answer.changed" })
	frame["data"] = map[string]string{"choice": "direct-response"}
	w.send(map[string]any{"type": "ui.response", "id": "late", "threadId": r.id, "frame": frame})
	w.send(map[string]any{"type": "ping"})
	w.send(map[string]any{"type": "cmd", "id": "probe", "threadId": r.id, "frame": map[string]string{"type": "get_state"}})
	var ping, probe bool
	w.until(2*time.Second, func(m wsMsg) bool {
		require.NotEqual(t, "late", m.ID)
		ping = ping || m.Type == "pong"
		probe = probe || m.Type == "res" && m.ID == "probe"
		return ping && probe
	})
	require.Len(t, r.srv.Threads.PendingRequests()[r.id], 1)
	// 导出读的是主会话，不应带入暂存内容或回执。
	res, err := http.NewRequest(http.MethodGet, r.http.URL+"/api/v1/threads/"+r.id+"/export?format=json", nil)
	require.NoError(t, err)
	res.Header.Set("Authorization", "Bearer "+r.token)
	export, err := http.DefaultClient.Do(res)
	require.NoError(t, err)
	b, err := io.ReadAll(export.Body)
	export.Body.Close()
	require.NoError(t, err)
	require.Equal(t, 200, export.StatusCode)
	require.NotContains(t, string(b), "held-response")
	require.NotContains(t, string(b), held.ID)
	w.until(5*time.Second, func(m wsMsg) bool {
		if m.ID != "late" {
			return false
		}
		require.Equal(t, "ui_resolved", m.Code)
		return true
	})
	var all apigen.HeldAnswerList
	r.rest("GET", "/api/v1/held-answers", nil, &all, 200)
	require.Len(t, all.Answers, 1)
	require.Equal(t, apigen.HeldAnswerSent, all.Answers[0].State)
	require.GreaterOrEqual(t, *all.Answers[0].SettledAt, held.SendAt)
	r.idle()
	r.llm.mu.Lock()
	last := string(r.llm.last)
	r.llm.mu.Unlock()
	require.True(t, strings.Contains(last, "held-response"), "模型没收到暂存回答")
	require.False(t, strings.Contains(last, "direct-response"), "模型不应收到第二份回答")
}
