package threads

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/stretchr/testify/require"
)

func resultAnswer(id, parent, text, stop string) string {
	return fmt.Sprintf(`{"type":"message","id":%q,"parentId":%q,"message":{"role":"assistant","content":%q,"stopReason":%q,"timestamp":5}}`, id, parent, text, stop)
}
func startResultTest(f *fixture, sample resultSampler) {
	f.t.Helper()
	if sample == nil {
		sample = func(context.Context, string, string, string) (*apigen.ThreadResultChanges, []apigen.ThreadResultFile) {
			return nil, nil
		}
	}
	require.NoError(f.t, f.s.StartResults(f.ctx, strings.TrimSpace, sample, func(string) {}, "review_"))
}
func waitResult(t *testing.T, st *store.Store, id, text string) store.ResultDetail {
	t.Helper()
	var d store.ResultDetail
	require.Eventually(t, func() bool {
		var err error
		d, err = st.GetThreadResult(t.Context(), id)
		return err == nil && d.FinishedAt != nil && !d.ChangesPending && (text == "" && len(d.Replies) == 0 || len(d.Replies) > 0 && d.Replies[len(d.Replies)-1].Text == text)
	}, 3*time.Second, 5*time.Millisecond, "等待 %s", text)
	return d
}
func resultStart(f *fixture, th *thread) { f.frame(th, `{"type":"agent_start"}`) }
func resultEnd(f *fixture, th *thread, id string) {
	f.frame(th, `{"type":"message_start","messageId":"r","message":{"role":"assistant"}}`)
	f.frame(th, `{"type":"oryn_entry_committed","messageId":"r","entryId":"`+id+`"}`)
	f.frame(th, agentEnd(true, assistantMsg("完成", "stop", "")))
}

func TestResultLateEntriesAndCancellation(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	started := make(chan string, 1)
	canceled := make(chan struct{})
	startResultTest(f, func(ctx context.Context, id, from, to string) (*apigen.ThreadResultChanges, []apigen.ThreadResultFile) {
		started <- from + ":" + to
		<-ctx.Done()
		close(canceled)
		return &apigen.ThreadResultChanges{Files: 2}, nil
	})
	resultStart(f, th)
	_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u1", "", "user", 1), resultAnswer("a1", "u1", "第一段", "stop"), msgLine("u2", "a1", "user", 2))
	resultEnd(f, th, "a2")
	_, err := f.st.GetThreadResult(f.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
	f.appendLines(th, th.orbID, "s.jsonl", off, resultAnswer("a2", "u2", "第二段", "stop"))
	select {
	case span := <-started:
		require.Equal(t, "u1:u2", span)
	case <-time.After(2 * time.Second):
		t.Fatal("迟到的结论没有触发采样")
	}
	row, err := f.st.Reader().GetThread(f.ctx, th.id)
	require.NoError(t, err)
	require.Equal(t, StateIdle, row.State)
	list, err := f.st.ListThreadResults(f.ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "第二段", list[0].Excerpt)
	require.True(t, list[0].ChangesPending)
	resultStart(f, th)
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("再次开跑没有取消上次采样")
	}
	d := waitResult(t, f.st, th.id, "第二段")
	require.Len(t, d.Replies, 2)
	require.Nil(t, d.Changes)
	f.frame(th, `{"type":"extension_ui_request","id":"q","method":"select","options":["a"]}`)
	waitResult(t, f.st, th.id, "第二段")
	th.mu.Lock()
	f.s.switchLeafLocked(f.ctx, th, new("u1"), true)
	th.mu.Unlock()
	_, err = f.st.GetThreadResult(f.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestResultStopDuringPreparation(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	startResultTest(f, nil)
	resultStart(f, th)
	f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "上一次", "stop"))
	resultEnd(f, th, "a")
	waitResult(t, f.st, th.id, "上一次")
	sent(a) // 前一轮的状态刷新不是待中止的命令。
	f.sendKeyed(th.id, "prep-key-1", promptText("带图的"), noReply)
	written := sent(a)[0]
	require.Contains(t, written, `"type":"prompt"`)
	f.abort(th)
	f.respond(th, written, true, `{}`)
	f.frame(th, fmt.Sprintf(`{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"aborted","sessionSettled":true}`, idOf(t, written)))
	d := waitResult(t, f.st, th.id, "")
	require.Equal(t, "stopped", d.Outcome)
	require.Nil(t, d.FromTurn)
}

func TestResultRestart(t *testing.T) {
	for _, phase := range []string{"working", "awaiting_input", "collecting", "quiet"} {
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u1", "", "user", 1), resultAnswer("a1", "u1", "旧", "stop"))
			resultEnd(f, th, "a1")
			old := waitResult(t, f.st, th.id, "旧")
			th.mu.Lock()
			th.autoOnly = phase == "quiet"
			th.mu.Unlock()
			resultStart(f, th)
			if phase == "awaiting_input" {
				f.frame(th, `{"type":"extension_ui_request","id":"q","method":"select","options":["a"]}`)
			}
			answer := "新"
			if phase == "quiet" {
				answer = "[SILENT]"
			}
			f.appendLines(th, th.orbID, "s.jsonl", off, msgLine("u2", "a1", "user", 2), resultAnswer("a2", "u2", answer, "stop"))
			// 让收集器在结束事务之前退出，模拟事务提交后、排队尚未消费时重启。
			f.s.Close()
			if phase == "collecting" {
				resultEnd(f, th, "a2")
				_, err := f.st.GetThreadResult(f.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
			}
			f.s = New(Config{DataDir: t.TempDir()}, f.st, f.orbs)
			t.Cleanup(f.s.Close)
			startResultTest(f, nil)
			if phase != "collecting" {
				var err error
				th, err = f.s.get(f.ctx, th.id)
				require.NoError(t, err)
				onProc(th, "bootB.1")
				waitResult(t, f.st, th.id, "旧")
				th.mu.Lock()
				th.unsynced = false
				th.live.SetWorking(false)
				f.s.recompute(f.ctx, th)
				th.mu.Unlock()
			}
			if phase == "quiet" {
				d := waitResult(t, f.st, th.id, "旧")
				require.Equal(t, *old.FinishedAt, *d.FinishedAt)
			} else {
				d := waitResult(t, f.st, th.id, "新")
				require.Len(t, d.Replies, 1)
			}
		})
	}
}

func TestResultReviewAndAdvisor(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	startResultTest(f, nil)
	resultStart(f, th)
	_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u1", "", "user", 1), resultAnswer("a1", "u1", "初稿", "stop"))
	resultEnd(f, th, "a1")
	old := waitResult(t, f.st, th.id, "初稿")
	_, off = f.appendLines(th, th.orbID, "s.jsonl", off, `{"type":"custom_message","id":"adv","parentId":"a1","customType":"advisor"}`, resultAnswer("supp", "adv", "补充", "stop"))
	notifyAdvisorsSettled(f.s.observer(), th.id)
	d := waitResult(t, f.st, th.id, "补充")
	require.True(t, d.Replies[1].Supplement)
	require.Equal(t, *old.FinishedAt, *d.FinishedAt)
	f.frame(th, `{"type":"session_settled"}`)
	cmd := deliverTagged(t, f, th, a, AutoMessage{Tag: "review_check_1", Text: "再改"})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	resultStart(f, th)
	f.appendLines(th, th.orbID, "s.jsonl", off, msgLine("u2", "supp", "user", 2), resultAnswer("a2", "u2", "修改", "aborted"))
	resultEnd(f, th, "a2")
	d = waitResult(t, f.st, th.id, "修改")
	require.Equal(t, "stopped", d.Outcome)
	require.Equal(t, "u1", *d.FromTurn)
	require.Equal(t, "u2", *d.ToTurn)
	require.Len(t, d.Replies, 3)
	th.mu.Lock()
	th.failed = true
	f.s.recompute(f.ctx, th)
	th.mu.Unlock()
	_, err := f.st.GetThreadResult(f.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
