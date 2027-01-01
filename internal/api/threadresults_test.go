package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestThreadResults(t *testing.T) {
	ctx := t.Context()
	s, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	_, token, err := auth.CreateDevice(ctx, s, "results", "cli", "")
	require.NoError(t, err)
	h := api.NewRouter(&api.Server{Deps: api.Deps{Store: s, AuthMiddleware: auth.Middleware(s)}})
	const id = gateThreadID
	const list = "/api/v1/thread-results"
	const detail = "/api/v1/threads/" + id + "/result"
	get := func(path string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, "%s: %s", path, w.Body)
		if status == 404 {
			assert.Contains(t, w.Body.String(), `"code":"no_result"`)
		}
		assert.NotContains(t, w.Body.String(), "不公开")
		return w.Body.Bytes()
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	get(detail, 404)
	exec(`INSERT INTO threads (id, state, state_changed_at, session_dir, unread, created_at, updated_at, snoozed_until)
		VALUES (?, 'idle', 1, '/s', 1, 1, 1, 9999999999999)`, id)
	put := func(key, parent, typ, payload string) int64 {
		t.Helper()
		seq, err := s.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: id, File: "s.jsonl", EntryID: key, ParentID: &parent, Type: typ, Payload: []byte(payload)})
		require.NoError(t, err)
		return seq
	}
	get(detail, 404)
	put("silent", "", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"[SILENT]"}}`)
	get(detail, 404)
	start := put("old", "silent", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"不公开：上一次"}}`)
	put("u", "old", "message", `{"message":{"role":"user","content":"不公开：问题"}}`)
	text := "**结论**" + strings.Repeat("长", 600)
	put("a", "u", "message", `{"message":{"role":"assistant","stopReason":"stop","content":[{"type":"thinking","thinking":"不公开：思考"},{"type":"text","text":"`+text+`"}]}}`)
	put("adv", "a", "custom_message", `{"customType":"advisor","content":"不公开：建议"}`)
	end := put("extra", "adv", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"更正"}}`)
	put("fork", "u", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"不公开：旧分支"}}`)
	exec(`UPDATE threads SET leaf_entry_id='extra' WHERE id=?`, id)
	const empty = `{"results":[]}`
	assert.JSONEq(t, empty, string(get(list, 200)))
	want := apigen.ThreadResultDetail{ThreadID: id, Outcome: apigen.ThreadResultCompleted, Replies: []apigen.ThreadResultReply{
		{EntryID: "a", Text: text}, {EntryID: "extra", Text: "更正", Supplement: true},
	}}
	checkDetail := func() {
		t.Helper()
		var got apigen.ThreadResultDetail
		require.NoError(t, json.Unmarshal(get(detail, 200), &got))
		assert.Equal(t, want, got)
	}
	checkDetail()
	exec(`UPDATE threads SET hidden=1 WHERE id=?`, id)
	get(detail, 404)
	exec(`UPDATE threads SET hidden=0, kind='assistant' WHERE id=?`, id)
	get(detail, 404)
	exec(`UPDATE threads SET kind='work' WHERE id=?`, id)
	for _, state := range []string{"working", "awaiting_input", "error"} {
		exec(`UPDATE threads SET state=? WHERE id=?`, state, id)
		get(detail, 404)
	}
	exec(`UPDATE threads SET state='idle' WHERE id=?`, id)
	// 重启窗口：即使线程空闲，内部标记也不能当作无记录回退到上一轮。
	exec(`INSERT INTO thread_results (thread_id, outcome, finished_at, from_seq, end_seq, excerpt, changes_state)
		VALUES (?, 'stopped', 42, ?, ?, '不公开：尚未记好', 'tracking')`, id, start, end)
	for _, state := range []string{"tracking", "collecting"} {
		exec(`UPDATE thread_results SET changes_state=? WHERE thread_id=?`, state, id)
		get(detail, 404)
		assert.JSONEq(t, empty, string(get(list, 200)))
	}
	exec(`UPDATE thread_results SET changes_state='pending', excerpt='结论' WHERE thread_id=?`, id)
	want.Outcome, want.FinishedAt, want.ChangesPending = apigen.ThreadResultStopped, new(int64(42)), true
	checkDetail()
	assert.JSONEq(t, `{"results":[{"threadId":"`+id+`","outcome":"stopped","finishedAt":42,"excerpt":"结论","changesPending":true}]}`, string(get(list, 200)))
	exec(`UPDATE thread_results SET changes_state='ready', from_turn='u', to_turn='v',
		changes='{"files":1,"additions":3,"deletions":2,"atLeast":true}',
		files='[{"path":"private.go","mount":"other","status":"modified","binary":false,"additions":3,"deletions":2}]' WHERE thread_id=?`, id)
	assert.JSONEq(t, `{"results":[{"threadId":"`+id+`","outcome":"stopped","finishedAt":42,"excerpt":"结论","changesPending":false,
		"changes":{"files":1,"additions":3,"deletions":2,"atLeast":true}}]}`, string(get(list, 200)))
	put("new", "extra", "message", `{"message":{"role":"assistant","stopReason":"stop","content":"不公开：下一次"}}`)
	exec(`UPDATE threads SET leaf_entry_id='new' WHERE id=?`, id)
	want.ChangesPending = false
	want.Changes = &apigen.ThreadResultChanges{Files: 1, Additions: 3, Deletions: 2, AtLeast: new(true)}
	want.Files = []apigen.ThreadResultFile{{Path: "private.go", Mount: new("other"), Status: "modified", Additions: new(3), Deletions: new(2)}}
	want.Range = &struct {
		From string `json:"from"`
		To   string `json:"to"`
	}{"u", "v"}
	for _, field := range []string{"state='working'", "state='awaiting_input'", "unread=0", "archived_at=10", "bot_only=1"} {
		exec(`UPDATE threads SET `+field+` WHERE id=?`, id)
		assert.JSONEq(t, empty, string(get(list, 200)), field)
		checkDetail()
		exec(`UPDATE threads SET state='idle', unread=1, archived_at=NULL, bot_only=0 WHERE id=?`, id)
	}
	for _, field := range []string{"hidden=1", "kind='assistant'", "kind='space'"} {
		exec(`UPDATE threads SET `+field+` WHERE id=?`, id)
		assert.JSONEq(t, empty, string(get(list, 200)), field)
		get(detail, 404)
		exec(`UPDATE threads SET hidden=0, kind='work' WHERE id=?`, id)
	}
	// 准备时就停下，一句没说，不能拿上一次的答复填空。
	exec(`UPDATE thread_results SET changes_state='none', changes=NULL, files=NULL, from_turn=NULL, to_turn=NULL,
		from_seq=end_seq, excerpt='' WHERE thread_id=?`, id)
	assert.JSONEq(t, `{"threadId":"`+id+`","outcome":"stopped","finishedAt":42,"replies":[],"changesPending":false}`, string(get(detail, 200)))
}
