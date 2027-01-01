package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/stretchr/testify/require"
)

func TestResultRewriteKeepsActivity(t *testing.T) {
	for _, during := range []bool{true, false} {
		t.Run(fmt.Sprint(during), func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			history := []string{msgLine("u1", "", "user", 1), resultAnswer("a1", "u1", "历史", "stop"), msgLine("u2", "a1", "user", 3), resultAnswer("a2", "u2", "本次", "stop")}
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, history[:2]...)
			resultStart(f, th)
			f.appendLines(th, th.orbID, "s.jsonl", off, history[2:]...)
			if !during {
				resultEnd(f, th, "a2")
				waitResult(t, f.st, th.id, "本次")
			}
			p, _ := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "s.jsonl"})
			f.s.onReset(f.ctx, th.orbID, p)
			f.appendLines(th, th.orbID, "s.jsonl", 0, append([]string{`{"type":"custom","id":"insert","customType":"history"}`}, history...)...)
			f.s.onResetDone(f.ctx, th.orbID, p)
			row, err := f.st.Reader().GetThread(f.ctx, th.id)
			require.NoError(t, err)
			require.Equal(t, "a2", *row.LeafEntryID)
			require.Greater(t, row.LastSeq, int64(5))
			if during {
				resultEnd(f, th, "a2")
			}
			d := waitResult(t, f.st, th.id, "本次")
			require.Len(t, d.Replies, 1)
			require.Equal(t, "u2", *d.FromTurn)
		})
	}
}
func TestResultMoveWhileWorking(t *testing.T) {
	for _, marker := range []bool{true, false} {
		t.Run(fmt.Sprint(marker), func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("bad", "u", "坏的", "error"))
			if marker {
				_, off = f.appendLines(th, th.orbID, "s.jsonl", off, `{"type":"custom","id":"move","customType":"oryn-leaf","parentId":"u","activeLeafId":"u"}`)
			} else {
				th.mu.Lock()
				f.s.switchLeafLocked(f.ctx, th, new("u"), true)
				th.mu.Unlock()
			}
			f.appendLines(th, th.orbID, "s.jsonl", off, resultAnswer("good", "u", "重试成功", "stop"))
			resultEnd(f, th, "good")
			d := waitResult(t, f.st, th.id, "重试成功")
			require.Len(t, d.Replies, 1)
		})
	}
}
func TestResultFailedStateWrite(t *testing.T) {
	for _, failed := range []string{"working", "error"} {
		t.Run(failed, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "旧的", "stop"))
			resultEnd(f, th, "a")
			waitResult(t, f.st, th.id, "旧的")
			_, err := f.st.DB.Exec(`CREATE TRIGGER fail_state BEFORE UPDATE OF state ON threads WHEN new.state='` + failed + `' BEGIN SELECT RAISE(ABORT,'test');END`)
			require.NoError(t, err)
			if failed == "error" {
				th.mu.Lock()
				th.failed = true
				f.s.recompute(f.ctx, th)
				th.mu.Unlock()
			} else {
				resultStart(f, th)
			}
			_, err = f.st.DB.Exec(`DROP TRIGGER fail_state`)
			require.NoError(t, err)
			if failed == "error" {
				th.mu.Lock()
				th.failed = false
				th.live.SetWorking(true)
				f.s.recompute(f.ctx, th)
				th.mu.Unlock()
				var count int
				require.NoError(t, f.st.DB.QueryRow(`SELECT count(*) FROM thread_results WHERE thread_id=? AND finished_at>0`, th.id).Scan(&count))
				require.Zero(t, count)
				return
			}
			f.appendLines(th, th.orbID, "s.jsonl", off, msgLine("u2", "a", "user", 3), resultAnswer("a2", "u2", "新的", "stop"))
			resultEnd(f, th, "a2")
			d := waitResult(t, f.st, th.id, "新的")
			require.Len(t, d.Replies, 1)
		})
	}
}
func TestResultLatePreviousAnswer(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		t.Run(fmt.Sprint(stopped), func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1))
			resultEnd(f, th, "a")
			resultStart(f, th)
			_, off = f.appendLines(th, th.orbID, "s.jsonl", off, resultAnswer("a", "u", "上一次迟到", "stop"))
			if stopped {
				f.frame(th, `{"type":"prompt_result","id":"prep","status":"aborted","sessionSettled":true}`)
				d := waitResult(t, f.st, th.id, "")
				require.Equal(t, "stopped", d.Outcome)
				return
			}
			f.appendLines(th, th.orbID, "s.jsonl", off, msgLine("u2", "a", "user", 4), resultAnswer("a2", "u2", "本次", "stop"))
			resultEnd(f, th, "a2")
			d := waitResult(t, f.st, th.id, "本次")
			require.Len(t, d.Replies, 1)
			require.Equal(t, "u2", *d.FromTurn)
		})
	}
}
func TestResultAdvisorBeforeEntries(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	startResultTest(f, nil)
	resultStart(f, th)
	_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "结论", "stop"))
	resultEnd(f, th, "a")
	d := waitResult(t, f.st, th.id, "结论")
	notifyAdvisorsSettled(f.s.observer(), th.id)
	w := f.s.results.Load()
	require.Eventually(t, func() bool { w.mu.Lock(); defer w.mu.Unlock(); _, queued := w.jobs[th.id]; return !queued }, time.Second, time.Millisecond)
	_, off = f.appendLines(th, th.orbID, "s.jsonl", off, `{"type":"custom_message","id":"adv","parentId":"a","customType":"advisor"}`)
	f.appendLines(th, th.orbID, "s.jsonl", off, resultAnswer("b", "adv", "更正", "stop"))
	got := waitResult(t, f.st, th.id, "更正")
	require.Equal(t, *d.FinishedAt, *got.FinishedAt)
	require.True(t, got.Replies[1].Supplement)
}

type resultFlushOrbs struct {
	Orbs
	called  chan struct{}
	current bool
	err     error
}

func (o *resultFlushOrbs) FlushEntries(context.Context, string, string) (bool, error) {
	select {
	case o.called <- struct{}{}:
	default:
	}
	return o.current, o.err
}
func TestResultNotCaughtUp(t *testing.T) {
	for _, mode := range []string{"behind", "error", "old"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			if mode != "old" {
				o := &resultFlushOrbs{Orbs: f.orbs, called: make(chan struct{}, 1)}
				if mode == "error" {
					o.err = context.DeadlineExceeded
				}
				f.s.orbs = o
			}
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("mid", "u", "还在做", "toolUse"))
			f.frame(th, agentEnd(true, assistantMsg("做完了", "stop", "")))
			require.Never(t, func() bool { _, err := f.st.GetThreadResult(f.ctx, th.id); return err == nil }, 300*time.Millisecond, 10*time.Millisecond)
			f.appendLines(th, th.orbID, "s.jsonl", off, resultAnswer("final", "mid", "做完了", "stop"))
			if mode == "old" {
				waitResult(t, f.st, th.id, "做完了")
			} else {
				_, err := f.st.GetThreadResult(f.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
			}
		})
	}
}
