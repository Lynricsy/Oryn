package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/stretchr/testify/require"
)

const heldPrompt = `{"type":"extension_ui_request","method":"input","title":"写一句","id":"ui-1"}`
const heldValue = "private-answer-81F560"

func heldInput(t *testing.T, id, key string) apigen.HoldAnswerRequest {
	t.Helper()
	var req apigen.HoldAnswerRequest
	require.NoError(t, json.Unmarshal(fmt.Appendf(nil, `{"key":%q,"ui":{"threadId":%q,"response":{"type":"extension_ui_response","id":"ui-1","value":%q}}}`, key, id, heldValue), &req))
	return req
}
func heldScene(t *testing.T) (*fixture, *thread, *agentConn, *secrets.Box) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	require.NoError(t, f.s.StartHeldAnswers(box, nil, nil, nil))
	f.frame(th, heldPrompt)
	return f, th, a, box
}
func heldCount(a *agentConn) int {
	n := 0
	for _, line := range sent(a) {
		if strings.Contains(line, `"extension_ui_response"`) {
			n++
		}
	}
	return n
}
func heldDone(t *testing.T, f *fixture, id string) db.HeldAnswer {
	t.Helper()
	var row db.HeldAnswer
	require.Eventually(t, func() bool {
		var err error
		row, err = f.st.Reader().GetHeldAnswer(f.ctx, id)
		return err == nil && row.SettledAt != nil
	}, 2*time.Second, 5*time.Millisecond)
	require.Nil(t, row.BodyEnc)
	return row
}
func TestHeldDevicesUndoAndTimer(t *testing.T) {
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			f, th, a, _ := heldScene(t)
			start := make(chan struct{})
			var wg sync.WaitGroup
			var answer [2]apigen.HeldAnswer
			var errs [2]error
			for k := range 2 {
				req := heldInput(t, th.id, fmt.Sprintf("device0%d", k))
				wg.Go(func() { <-start; answer[k], errs[k] = f.s.HoldAnswer(f.ctx, req) })
			}
			close(start)
			wg.Wait()
			if errs[0] != nil {
				answer[0], answer[1] = answer[1], answer[0]
				errs[0], errs[1] = errs[1], errs[0]
			}
			require.NoError(t, errs[0])
			var e *Error
			require.ErrorAs(t, errs[1], &e)
			require.Equal(t, "answer_held", e.Code)
			winner := answer[0]
			require.EqualValues(t, 3000, winner.SendAt-winner.HeldAt)
			require.Equal(t, 0, heldCount(a))
			same, err := f.s.HoldAnswer(f.ctx, apigen.HoldAnswerRequest{Key: winner.Key})
			require.NoError(t, err)
			require.Equal(t, winner.ID, same.ID)
			require.Equal(t, winner.SendAt, same.SendAt)
			h := f.s.heldAnswers.Load()
			start = make(chan struct{})
			var undo apigen.HeldAnswer
			var flushErr error
			wg.Go(func() { <-start; undo, err = f.s.UndoHeldAnswer(f.ctx, winner.ID) })
			wg.Go(func() { <-start; flushErr = h.flush(f.ctx, th.id) })
			close(start)
			wg.Wait()
			require.NoError(t, err)
			require.NoError(t, flushErr)
			r := heldDone(t, f, winner.ID)
			switch r.State {
			case "undone":
				require.Equal(t, apigen.HeldAnswerUndone, undo.State)
				require.Zero(t, heldCount(a))
			case "sent":
				require.NotEqual(t, apigen.HeldAnswerUndone, undo.State)
				require.Equal(t, 1, heldCount(a))
			default:
				t.Fatalf("unexpected %s", r.State)
			}
		})
	}
}
func TestHeldDirectAfterUndo(t *testing.T) {
	f, th, a, _ := heldScene(t)
	held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "wait-key"))
	require.NoError(t, err)
	direct := f.answerAsync(th, "direct-key", answerFrame)
	noAnswerYet(t, direct)
	require.True(t, f.hasUI(th, "ui-1"))
	_, err = f.s.UndoHeldAnswer(f.ctx, held.ID)
	require.NoError(t, err)
	require.NoError(t, <-direct)
	require.Equal(t, 1, heldCount(a))
}
func TestHeldEncryptedAndStopped(t *testing.T) {
	for _, stop := range []string{"archive", "abort", "undo", "expire", "message"} {
		t.Run(stop, func(t *testing.T) {
			f, th, a, box := heldScene(t)
			req := heldInput(t, th.id, "answer-key")
			held, err := f.s.HoldAnswer(f.ctx, req)
			require.NoError(t, err)
			r, err := f.st.Q.GetHeldAnswer(f.ctx, held.ID)
			require.NoError(t, err)
			raw, err := box.Open("held_answer/"+held.ID+"/ui-1", r.BodyEnc)
			require.NoError(t, err)
			require.Contains(t, string(raw), heldValue)
			_, wrongBinding := box.Open("held_answer/"+held.ID+"/other", r.BodyEnc)
			require.Error(t, wrongBinding)
			var file string
			require.NoError(t, f.st.DB.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&file))
			for _, p := range []string{file, file + "-wal"} {
				data, err := os.ReadFile(filepath.Clean(p))
				require.NoError(t, err)
				require.NotContains(t, string(data), heldValue)
			}
			switch stop {
			case "archive":
				_, err = f.s.Patch(f.ctx, th.id, apigen.ThreadPatch{Archived: new(true)})
			case "abort":
				f.abort(th)
			case "undo":
				_, err = f.s.UndoHeldAnswer(f.ctx, held.ID)
			case "expire":
				f.frame(th, `{"type":"extension_ui_request","method":"cancel","id":"end","targetId":"ui-1"}`)
				err = f.s.heldAnswers.Load().flush(f.ctx, th.id)
			case "message":
				err = f.s.Command(f.ctx, th.id, []byte(`{"type":"prompt","message":"继续"}`), noReply)
			}
			require.NoError(t, err)
			row := heldDone(t, f, held.ID)
			switch stop {
			case "message":
				require.Equal(t, "sent", row.State)
				commands := strings.Join(sent(a), "\n")
				require.Contains(t, commands, heldValue)
				require.Greater(t, strings.Index(commands, "继续"), strings.Index(commands, heldValue))
				return
			case "undo":
				require.Equal(t, "undone", row.State)
			case "expire":
				require.Equal(t, "expired", *row.Reason)
			default:
				require.Equal(t, "stopped", *row.Reason)
			}
			require.Zero(t, heldCount(a))
		})
	}
}
func TestHeldPromptRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name, frame, value string
		immediate          bool
	}{
		{"approval", askFrame, "乙", false}, {"secret", heldPrompt, "@s:key", false}, {"password", `{"type":"extension_ui_request","method":"input","id":"ui-1","password":true}`, "secret", false},
		{"form", `{"type":"extension_ui_request","method":"form","id":"ui-1","html":"<form><input type=password></form>"}`, "secret", false},
		{"timeout", `{"type":"extension_ui_request","method":"input","id":"ui-1","timeout":1000}`, "yes", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, a, _ := readyThread(f)
			box, err := secrets.New(make([]byte, 32))
			require.NoError(t, err)
			require.NoError(t, f.s.StartHeldAnswers(box, nil, nil, nil))
			f.frame(th, tc.frame)
			req := heldInput(t, th.id, "restricted")
			req.UI.Response["value"] = tc.value
			held, err := f.s.HoldAnswer(f.ctx, req)
			if tc.immediate {
				require.NoError(t, err)
				require.Equal(t, apigen.HeldAnswerSent, held.State)
				require.Equal(t, held.HeldAt, held.SendAt)
				require.Equal(t, 1, heldCount(a))
				return
			}
			var e *Error
			require.ErrorAs(t, err, &e)
			require.Equal(t, "not_undoable", e.Code)
			list, err := f.s.ListHeldAnswers(f.ctx)
			require.NoError(t, err)
			require.Empty(t, list)
			require.Zero(t, heldCount(a))
		})
	}
}
func TestHeldRestart(t *testing.T) {
	for _, phase := range []string{"held", "sending", "received", "gone", "unknown"} {
		t.Run(phase, func(t *testing.T) {
			f, th, a, box := heldScene(t)
			held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "restart-key"))
			require.NoError(t, err)
			f.s.Close()
			// 保留同一个数据库，在三个提交点分别断开服务，恢复线程与交付并发发生。
			_, err = f.st.DB.Exec(`UPDATE held_answers SET send_at=0 WHERE id=?`, held.ID)
			require.NoError(t, err)
			if phase != "held" && phase != "gone" {
				n, err := f.st.Q.ClaimHeldAnswer(f.ctx, db.ClaimHeldAnswerParams{ID: held.ID, Now: f.s.now()})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			}
			if phase == "received" {
				th.mu.Lock()
				th.agent.send([]byte(answerFrame))
				f.s.recordAnswerLocked(th, "ui-1", held.Key)
				th.mu.Unlock()
			}
			s := New(Config{DataDir: t.TempDir()}, f.st, f.orbs)
			t.Cleanup(s.Close)
			f.s = s
			th = f.loaded(th.id)
			b := onProc(th, "boot.1")
			ready := make(chan struct{})
			go func() {
				defer close(ready)
				if phase != "gone" && phase != "unknown" && phase != "received" {
					f.frame(th, heldPrompt)
				}
				th.mu.Lock()
				th.unsynced = false
				s.reconcileAnswersLocked(th)
				th.mu.Unlock()
			}()
			require.NoError(t, s.StartHeldAnswers(box, nil, nil, nil))
			<-ready
			r := heldDone(t, f, held.ID)
			n := heldCount(a) + heldCount(b)
			switch phase {
			case "gone":
				require.Equal(t, "expired", *r.Reason)
				require.Zero(t, n)
			case "unknown":
				require.Equal(t, "unconfirmed", *r.Reason)
				require.Zero(t, n)
			default:
				require.Equal(t, "sent", r.State)
				require.Equal(t, 1, n)
			}
		})
	}
}
func TestHeldExpiryAndRetention(t *testing.T) {
	f, th, _, _ := heldScene(t)
	held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "retain-key"))
	require.NoError(t, err)
	_, err = f.s.UndoHeldAnswer(f.ctx, held.ID)
	require.NoError(t, err)
	_, err = f.st.DB.Exec(`UPDATE held_answers SET settled_at=1`)
	require.NoError(t, err)
	list, err := f.s.ListHeldAnswers(f.ctx)
	require.NoError(t, err)
	require.Empty(t, list)
	require.NoError(t, f.st.Q.ExpireHeldAnswers(context.Background(), new(f.s.now()-86400000)))
	_, err = f.s.UndoHeldAnswer(f.ctx, held.ID)
	require.Error(t, err)
}
