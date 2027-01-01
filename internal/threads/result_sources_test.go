package threads

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/stretchr/testify/require"
)

// 不按发起者过滤；工作线程各自有结论，内部对话和子 agent 没有独立记录。
func TestResultSources(t *testing.T) {
	f := newFixture(t, Config{})
	startResultTest(f, func(ctx context.Context, id, from, to string) (*apigen.ThreadResultChanges, []apigen.ThreadResultFile) {
		return &apigen.ThreadResultChanges{Files: 1, Additions: 8}, []apigen.ThreadResultFile{{Path: "done.go"}}
	})
	parent, _, _ := readyThread(f)
	for _, tc := range []struct {
		name string
		set  func(*thread)
		skip bool
	}{
		{"开着的线程", func(th *thread) { f.s.Presence.Focus("web", th.id) }, false},
		{"派生工作线程", func(th *thread) { th.parent = parent.id }, false},
		{"定时新开", func(th *thread) { th.autoOnly = true }, false},
		{"Bot 派出", func(th *thread) { th.originBot = "bot" }, false},
		{"协调者派出", func(th *thread) { th.spaceID = "space" }, false},
		{"主线", func(th *thread) { th.main = true }, true},
		{"协调对话", func(th *thread) { th.kind = KindSpace }, true},
		{"研究员", func(th *thread) { th.kind = KindAssistant; th.research = "web" }, true},
		{"检查与备用", func(th *thread) { th.hidden = true }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := f.thread(parent.orbID, StateIdle)
			onProc(th, "boot")
			th.mu.Lock()
			tc.set(th)
			th.mu.Unlock()
			resultStart(f, th)
			f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "已交付", "stop"))
			resultEnd(f, th, "a")
			if tc.skip {
				var n int
				require.NoError(t, f.st.DB.QueryRow(`SELECT count(*) FROM thread_results WHERE thread_id=?`, th.id).Scan(&n))
				require.Zero(t, n)
				return
			}
			d := waitResult(t, f.st, th.id, "已交付")
			require.JSONEq(t, `{"files":1,"additions":8,"deletions":0}`, string(d.Changes))
			require.Contains(t, string(d.Files), "done.go")
		})
	}
}
func TestResultCardsAndSilent(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	startResultTest(f, nil)
	resultStart(f, th)
	require.NoError(t, f.s.RequestUI(f.ctx, th.id, json.RawMessage(`{"type":"extension_ui_request","id":"cfm_1","method":"select","options":["a"]}`)))
	_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "原结论", "stop"))
	resultEnd(f, th, "a")
	d := waitResult(t, f.st, th.id, "原结论")
	list, err := f.st.ListThreadResults(f.ctx)
	require.NoError(t, err)
	require.Empty(t, list)
	th.mu.Lock()
	delete(th.hostUI, "cfm_1")
	th.live.ResolveUI("cfm_1")
	f.s.recompute(f.ctx, th)
	th.mu.Unlock()
	list, err = f.st.ListThreadResults(f.ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, *d.FinishedAt, list[0].FinishedAt)
	f.frame(th, `{"type":"session_settled"}`)
	sent(a)
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "定期检查", Tag: "tick"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	resultStart(f, th)
	f.frame(th, `{"type":"extension_ui_request","id":"q","method":"select","options":["a"]}`)
	f.frame(th, `{"type":"extension_ui_request","id":"cancel","method":"cancel","targetId":"q"}`)
	f.appendLines(th, th.orbID, "s.jsonl", off, msgLine("u2", "a", "user", 3), resultAnswer("a2", "u2", "[SILENT]", "stop"))
	f.frame(th, agentEnd(true, assistantMsg("[SILENT]", "stop", "")))
	d2, err := f.st.GetThreadResult(f.ctx, th.id)
	require.NoError(t, err)
	require.Equal(t, d, d2)
}
func TestResultUnknownBoundary(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	startResultTest(f, nil)
	resultStart(f, th)
	f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "旧结论", "stop"))
	resultEnd(f, th, "a")
	waitResult(t, f.st, th.id, "旧结论")
	resultStart(f, th)
	resultEnd(f, th, "missing")
	require.Eventually(t, func() bool {
		var state string
		return f.st.DB.QueryRow(`SELECT changes_state FROM thread_results WHERE thread_id=?`, th.id).Scan(&state) == nil && state == "tracking"
	}, 7*time.Second, 20*time.Millisecond)
	list, err := f.st.ListThreadResults(f.ctx)
	require.NoError(t, err)
	require.Empty(t, list)
}
