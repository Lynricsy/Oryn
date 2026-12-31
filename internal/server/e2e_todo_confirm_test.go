package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 真控制面、协调宿主和 fakeomp。通过通知批准，观察网页能收到的待答数据和撤卡原因。
func TestE2ETodoConfirmation(t *testing.T) {
	useM19Notify(t)
	s, _ := newM9Stack(t)
	var project struct{ ID string }
	s.rest("POST", "/api/v1/projects", map[string]string{"name": "确认范围"}, &project, 201)
	base := "/api/v1/projects/" + project.ID + "/todos"
	complete := func(text string) string {
		var td apigen.ProjectTodo
		s.rest("POST", base, map[string]string{"text": text}, &td, 201)
		s.rest("PATCH", base+"/"+td.ID, map[string]bool{"done": true}, nil, 200)
		return td.ID
	}
	var asst apigen.ThreadEnvelope
	s.rest("POST", "/api/v1/assistant/conversations", nil, &asst, 201)
	conv := asst.Thread.ID
	ws := s.dial()
	request := func() string {
		s.send(conv, `hosttool oryn {"op":"clearDoneProjectTodos","args":{"id":"`+project.ID+`"}}`)
		s.waitThread(conv, 60*time.Second, func(v threadView) bool {
			reply, final := lastAssistantMsg(t, s, conv)
			return v.State == "awaiting_input" && final && strings.Contains(reply, `"confirmationId"`)
		})
		n := s.waitNotification(30*time.Second, func(n apigen.Notification) bool {
			return n.Kind == "input" && n.ThreadID != nil && *n.ThreadID == conv && n.QuickAnswer != nil
		})
		return n.ID
	}
	remaining := func(n int) {
		t.Helper()
		var a apigen.AssistantAttention
		s.rest("GET", "/api/v1/assistant/attention", nil, &a, 200)
		for _, w := range a.Waiting {
			if w.ThreadID == conv && w.Kind == apigen.AttentionConfirm {
				require.NotNil(t, w.Remaining)
				require.Equal(t, n, *w.Remaining)
				t.Logf("待答 remaining=%d", *w.Remaining)
				return
			}
		}
		require.Zero(t, n, "未找到确认卡")
	}
	resolved := func(id, reason string) {
		ws.until(10*time.Second, func(m wsMsg) bool {
			if m.Type != "notifications.resolved" || !slices.Contains(m.IDs, id) {
				return false
			}
			require.Equal(t, reason, m.Reason)
			t.Logf("notifications.resolved reason=%s", m.Reason)
			return true
		})
	}
	first := complete("第一条")
	complete("第二条")
	note := request()
	remaining(2)
	later := complete("出卡后完成")
	s.rest("DELETE", base+"/"+first, nil, nil, 204)
	remaining(1)
	s.rest("POST", "/api/v1/notifications/"+note+"/answer", map[string]int{"option": 0}, nil, 200)
	resolved(note, "answered")
	s.waitEntry(conv, "api_call clearDoneProjectTodos "+base+": approved and done.", 30*time.Second)
	s.settledReply(conv)
	s.idle(conv)
	var list apigen.ProjectTodoList
	s.rest("GET", base, nil, &list, 200)
	require.Len(t, list.Todos, 1)
	require.Equal(t, later, list.Todos[0].ID)
	t.Logf("批准后仅留下：%s", list.Todos[0].Text)

	note = request()
	remaining(1)
	s.rest("DELETE", base, nil, nil, 200)
	resolved(note, "nothing_left")
	s.srv.Coord.ProjectTodosChanged(project.ID)
	remaining(0)
	s.rest("POST", "/api/v1/notifications/"+note+"/answer", map[string]int{"option": 0}, nil, 409)
	const text = "no completed to-dos left to clear"
	s.waitEntry(conv, text, 30*time.Second)
	s.settledReply(conv)
	s.idle(conv)
	rows, err := s.srv.Store.Q.ListEntriesAfter(t.Context(), db.ListEntriesAfterParams{ThreadID: conv, Limit: 1000})
	require.NoError(t, err)
	count := 0
	for _, row := range rows {
		if strings.Contains(string(row.Payload), text) && strings.Contains(string(row.Payload), `"role":"user"`) {
			count++
		}
	}
	assert.Equal(t, 1, count, "重复变更只通知 Bot 一次")
	t.Logf("撤卡后再批 409，Bot 收到 %d 条自动消息", count)
}
