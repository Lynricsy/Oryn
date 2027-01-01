package server

import (
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 真正走过 Core 的自动重试后，收件箱仍应列出做完的线程，而不是只能从末轮转录临时拼出详情。
func TestE2EResultRetryRealOmp(t *testing.T) {
	start := make(chan struct{})
	var recovered atomic.Bool
	r := newRealRig(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct{ Tools []json.RawMessage }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if len(body.Tools) > 0 && !recovered.Load() { // 起标题等旁路请求不算
			select {
			case <-start:
			case <-req.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `data: {"error":{"message":"503 Service Unavailable","type":"server_error","code":"server_error"}}`+"\n\n")
			return
		}
		_, _ = io.WriteString(w, `data: {"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"重试成功"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	r.create()
	ws := r.dial()
	ws.send(map[string]any{"type": "sub", "threadId": r.id})
	ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "thread.snapshot" && m.ThreadID == r.id })
	close(start)
	// 只有会话级重试才放行，模型客户端内部的 HTTP 重发不算。
	// 重写失败条目和答复走不同通道，两边都到齐后再查，避免读到重写前的临时结果。
	var retried, reset bool
	ws.until(30*time.Second, func(m wsMsg) bool {
		if m.ThreadID != r.id {
			return false
		}
		switch m.Type {
		case "frame":
			switch m.frameType() {
			case "auto_retry_start":
				recovered.Store(true)
			case "auto_retry_end":
				retried = true
			case "session_settled":
				require.True(t, retried, "没有经历完整的会话重试")
			}
		case "transcript.reset":
			reset = true
		}
		return retried && reset
	})
	r.idle(r.id)
	require.Eventually(t, func() bool {
		rows, err := r.srv.Store.ListThreadResults(t.Context())
		return err == nil && len(rows) == 1 && rows[0].ThreadID == r.id && rows[0].Excerpt == "重试成功"
	}, 5*time.Second, 20*time.Millisecond, "收件箱里没有重试成功的结论")
	var detail apigen.ThreadResultDetail
	r.rest("GET", "/api/v1/threads/"+r.id+"/result", nil, &detail, 200)
	require.NotNil(t, detail.FinishedAt)
	require.Equal(t, apigen.ThreadResultCompleted, detail.Outcome)
	require.Len(t, detail.Replies, 1)
	require.Equal(t, "重试成功", detail.Replies[0].Text)
}
