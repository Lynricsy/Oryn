package threads

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResultAbandonReadFailure(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	startResultTest(f, nil)
	_, err := f.st.DB.Exec(`INSERT INTO thread_results(thread_id,outcome,finished_at,from_seq,end_seq,excerpt,changes_state,collect_at,collect_from) VALUES(?,'completed',0,0,0,'','collecting',123,0)`, th.id)
	require.NoError(t, err)
	_, err = f.st.DB.Exec(`ALTER TABLE thread_results RENAME TO unavailable_results`)
	require.NoError(t, err)
	f.s.results.Load().abandon(f.ctx, th.id, 0)
	_, err = f.st.DB.Exec(`ALTER TABLE unavailable_results RENAME TO thread_results`)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var state string
		return f.st.ReadDB.QueryRow(`SELECT changes_state FROM thread_results WHERE thread_id=?`, th.id).Scan(&state) == nil && state == "tracking"
	}, 2*time.Second, 10*time.Millisecond)
}

func TestResultDuringResend(t *testing.T) {
	for _, phase := range []string{"reset", "restart-reset", "start", "end"} {
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			p, err := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "s.jsonl"})
			require.NoError(t, err)
			past := []string{msgLine("old-user", "", "user", 1), resultAnswer("old", "old-user", "历史结论", "stop")}
			now := []string{msgLine("u", "old", "user", 4), resultAnswer("a", "u", "本次结论", "stop")}
			const insert = `{"type":"custom","customType":"insertion","id":"insert"}`
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, past...)
			if phase != "start" {
				resultStart(f, th)
				f.appendLines(th, th.orbID, "s.jsonl", off, now...)
				if phase != "end" {
					resultEnd(f, th, "a")
					waitResult(t, f.st, th.id, "本次结论")
				}
			}
			f.s.onReset(f.ctx, th.orbID, p)
			switch phase {
			case "reset", "restart-reset":
				// 只搬完历史，两条边界暂时重合，此时又从头重发。
				first := append([]string{insert}, past...)
				f.appendLines(th, th.orbID, "s.jsonl", 0, first...)
				if phase == "restart-reset" {
					f.s.Close()
					f.s = New(Config{DataDir: t.TempDir()}, f.st, f.orbs)
					t.Cleanup(f.s.Close)
					startResultTest(f, nil)
					th, err = f.s.get(f.ctx, th.id)
					require.NoError(t, err)
				}
				f.s.onReset(f.ctx, th.orbID, p)
				_, off = f.appendLines(th, th.orbID, "s.jsonl", 0, first...)
				f.appendLines(th, th.orbID, "s.jsonl", off, now...)
				f.s.onResetDone(f.ctx, th.orbID, p)
			case "start":
				_, off = f.appendLines(th, th.orbID, "s.jsonl", 0, insert)
				resultStart(f, th)
				_, off = f.appendLines(th, th.orbID, "s.jsonl", off, past...)
				f.s.onResetDone(f.ctx, th.orbID, p)
				f.appendLines(th, th.orbID, "s.jsonl", off, now...)
				resultEnd(f, th, "a")
				waitResultCollector(t, f, th.id, false)
			case "end":
				// 末条仍在索引里，但历史与本轮都还可能换序号。
				_, off = f.appendLines(th, th.orbID, "s.jsonl", 0, past[0])
				resultEnd(f, th, "a")
				checkHidden := func() {
					t.Helper()
					var state int
					require.NoError(t, f.st.ReadDB.QueryRow(`SELECT state FROM entry_cursors c JOIN entries e USING(thread_id,file) WHERE c.thread_id=? AND c.file='s.jsonl' AND e.entry_id='a'`, th.id).Scan(&state))
					require.Equal(t, cursorRestart, state)
					waitResultCollector(t, f, th.id, true)
					d, err := f.st.GetThreadResult(f.ctx, th.id)
					assert.ErrorIs(t, err, sql.ErrNoRows, "重发未结束就发布了 %+v", d.Replies)
				}
				checkHidden()
				_, off = f.appendLines(th, th.orbID, "s.jsonl", off, insert, past[1])
				f.appendLines(th, th.orbID, "s.jsonl", off, now...)
				checkHidden()
				f.s.onResetDone(f.ctx, th.orbID, p)
				waitResultCollector(t, f, th.id, false)
			}
			d, err := f.st.GetThreadResult(f.ctx, th.id)
			if phase != "end" && errors.Is(err, sql.ErrNoRows) {
				return // 起点失效时可以不展示，不能展示空结论或串入历史。
			}
			require.NoError(t, err)
			require.Len(t, d.Replies, 1)
			require.Equal(t, "本次结论", d.Replies[0].Text)
			if phase == "end" {
				require.NotNil(t, d.FinishedAt)
				require.Equal(t, new("u"), d.FromTurn)
			}
		})
	}
}

// 等收集完成；重发中也可等到收集器已检查过末条、正等待下一批。
func waitResultCollector(t *testing.T, f *fixture, id string, resending bool) {
	t.Helper()
	w := f.s.results.Load()
	notified := false
	require.Eventually(t, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		c := w.waiting[id]
		if c == nil {
			_, queued := w.jobs[id]
			return !queued
		}
		if !resending {
			return false
		}
		if !notified {
			select {
			case c <- struct{}{}:
			default:
			}
			notified = true
		}
		return len(c) == 0
	}, 3*time.Second, 5*time.Millisecond)
}
