package threads

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/stretchr/testify/require"
)

func TestResultRewriteBetweenMessages(t *testing.T) {
	for _, kind := range []string{"subagent", "deleted"} {
		for _, during := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/during=%t", kind, during), func(t *testing.T) {
				f := newFixture(t, Config{})
				th, _, _ := readyThread(f)
				startResultTest(f, nil)
				past := []string{msgLine("old-user", "", "user", 1), resultAnswer("old", "old-user", "历史结论", "stop")}
				_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, past...)
				if kind == "subagent" {
					f.appendLines(th, th.orbID, "s/worker.jsonl", 0, msgLine("child", "", "assistant", 3))
				} else {
					_, off = f.appendLines(th, th.orbID, "s.jsonl", off, `{"type":"custom","customType":"transient","id":"deleted","parentId":"old"}`)
				}
				resultStart(f, th)
				now := []string{msgLine("u", "old", "user", 4), resultAnswer("a", "u", "本次结论", "stop")}
				f.appendLines(th, th.orbID, "s.jsonl", off, now...)
				if !during {
					resultEnd(f, th, "a")
					waitResult(t, f.st, th.id, "本次结论")
				}
				p, _ := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "s.jsonl"})
				f.s.onReset(f.ctx, th.orbID, p)
				_, off = f.appendLines(th, th.orbID, "s.jsonl", 0, append([]string{`{"type":"custom","customType":"insertion","id":"insert"}`}, past...)...)
				f.appendLines(th, th.orbID, "s.jsonl", off, now...)
				f.s.onResetDone(f.ctx, th.orbID, p)
				if during {
					resultEnd(f, th, "a")
				}
				d := waitResult(t, f.st, th.id, "本次结论")
				require.Len(t, d.Replies, 1)
				require.Equal(t, "u", *d.FromTurn)
			})
		}
	}
}
func TestResultRetryWrite(t *testing.T) {
	for _, phase := range []string{"collect", "diff", "advisor", "permanent"} {
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			startResultTest(f, nil)
			resultStart(f, th)
			_, off := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u", "", "user", 1), resultAnswer("a", "u", "结论", "stop"))
			condition := "new.changes_state='pending'"
			if phase == "diff" {
				condition = "old.changes_state='pending'"
			}
			if phase == "advisor" {
				resultEnd(f, th, "a")
				waitResult(t, f.st, th.id, "结论")
				condition = "new.end_seq>old.end_seq"
			}
			// RAISE(FAIL) 保留本语句在错误前已经写入的次数，便于验证退避而非空转。
			_, err := f.st.DB.Exec(`CREATE TABLE hits(n INTEGER); INSERT INTO hits VALUES(0); CREATE TRIGGER fail_result BEFORE UPDATE ON thread_results WHEN ` + condition + ` BEGIN UPDATE hits SET n=n+1; SELECT RAISE(FAIL,'result write failed') WHERE (SELECT n FROM hits)=1 OR '` + phase + `'='permanent'; END`)
			require.NoError(t, err)
			if phase == "advisor" {
				f.appendLines(th, th.orbID, "s.jsonl", off, `{"type":"custom_message","id":"adv","parentId":"a","customType":"advisor"}`, resultAnswer("b", "adv", "补充", "stop"))
				notifyAdvisorsSettled(f.s.observer(), th.id)
			} else {
				resultEnd(f, th, "a")
			}
			if phase == "permanent" {
				require.Eventually(t, func() bool {
					var st string
					return f.st.DB.QueryRow(`SELECT changes_state FROM thread_results WHERE thread_id=?`, th.id).Scan(&st) == nil && st == "tracking"
				}, 3*time.Second, 10*time.Millisecond)
			} else {
				d := waitResult(t, f.st, th.id, map[bool]string{true: "补充", false: "结论"}[phase == "advisor"])
				require.NotNil(t, d.FinishedAt)
			}
			var hits int
			require.NoError(t, f.st.DB.QueryRow(`SELECT n FROM hits`).Scan(&hits))
			require.GreaterOrEqual(t, hits, 2)
			require.LessOrEqual(t, hits, 6)
		})
	}
}
