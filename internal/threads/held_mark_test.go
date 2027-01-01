package threads

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/stretchr/testify/require"
)

func TestHeldWrittenWithoutAck(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	sc := &answerScene{fixture: f, l: newAgentLink(f, orb), th: th}
	sc.attach("b.1", 0, 1)
	f.agentStatus(th, "ready")
	writeLine(t, sc.st, heldPrompt)
	require.Eventually(t, func() bool { return f.hasUI(th, "ui-1") }, time.Second, time.Millisecond)
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	require.NoError(t, f.s.StartHeldAnswers(box, nil, nil, nil))
	held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "no-receipt"))
	require.NoError(t, err)
	_, err = f.st.DB.Exec(`UPDATE held_answers SET send_at=0 WHERE id=?`, held.ID)
	require.NoError(t, err)
	f.s.heldAnswers.Load().signal()
	_, frame := sc.readAnswer()
	require.Contains(t, frame, heldValue)
	// 对端读了命令但一直不确认，重启后即使同一个请求重现，也不能再送一次。
	again := f.restart()
	active := again.loaded(th.id)
	a := onProc(active, "b.1")
	again.frame(active, heldPrompt)
	require.NoError(t, again.s.StartHeldAnswers(box, nil, nil, nil))
	r := heldDone(t, again, held.ID)
	require.Equal(t, "failed", r.State)
	require.Equal(t, "unconfirmed", *r.Reason)
	require.Zero(t, heldCount(a))
}

func TestHeldMarkBeforeWrite(t *testing.T) {
	for _, phase := range []string{"before", "marked", "failed"} {
		t.Run(phase, func(t *testing.T) {
			f, th, a, box := heldScene(t)
			held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "mark-key"))
			require.NoError(t, err)
			if phase == "failed" {
				_, err = f.st.DB.Exec(`CREATE TRIGGER stop_mark BEFORE UPDATE OF attempted ON held_answers WHEN NEW.attempted=1 BEGIN SELECT RAISE(ABORT,'busy'); END`)
				require.NoError(t, err)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				require.NoError(t, f.s.heldAnswers.Load().flush(ctx, th.id))
				r := heldDone(t, f, held.ID)
				require.Equal(t, "failed", r.State)
				require.Equal(t, "undelivered", *r.Reason)
				require.Zero(t, heldCount(a))
				return
			}
			again := f.restart()
			_, err = again.st.DB.Exec(`UPDATE held_answers SET state='sending',attempted=? WHERE id=?`, phase == "marked", held.ID)
			require.NoError(t, err)
			th = again.loaded(th.id)
			b := onProc(th, "b.1")
			again.frame(th, heldPrompt)
			require.NoError(t, again.s.StartHeldAnswers(box, nil, nil, nil))
			r := heldDone(t, again, held.ID)
			if phase == "marked" {
				require.Equal(t, "failed", r.State)
				require.Equal(t, "unconfirmed", *r.Reason)
				require.Zero(t, heldCount(b))
			} else {
				require.Equal(t, "sent", r.State)
				require.Equal(t, 1, heldCount(b))
			}
		})
	}
}

type blockedNotice struct {
	entered, release chan struct{}
	thread           string
}

func (b *blockedNotice) PrepareHeldNotification(ctx context.Context, id string, option *int, text *string) (string, json.RawMessage, error) {
	close(b.entered)
	select {
	case <-b.release:
	case <-ctx.Done():
		return "", nil, ctx.Err()
	}
	return b.thread, json.RawMessage(answerFrame), nil
}
func TestHeldBlockedSaveIsLocal(t *testing.T) {
	f := newFixture(t, Config{})
	first, _, _ := readyThread(f)
	other, _, _ := readyThread(f)
	f.frame(first, heldPrompt)
	f.frame(other, heldPrompt)
	b := &blockedNotice{make(chan struct{}), make(chan struct{}), first.id}
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	require.NoError(t, f.s.StartHeldAnswers(box, nil, b, nil))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		var req apigen.HoldAnswerRequest
		_ = json.NewDecoder(strings.NewReader(`{"key":"blocked-save","notification":{"id":"ntf_1","option":0}}`)).Decode(&req)
		_, err := f.s.HoldAnswer(ctx, req)
		done <- err
	}()
	<-b.entered
	held, err := f.s.HoldAnswer(ctx, heldInput(t, other.id, "other-held"))
	require.NoError(t, err)
	rows, err := f.s.ListHeldAnswers(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	undone, err := f.s.UndoHeldAnswer(ctx, held.ID)
	require.NoError(t, err)
	require.Equal(t, apigen.HeldAnswerUndone, undone.State)
	close(b.release)
	require.NoError(t, <-done)
}
