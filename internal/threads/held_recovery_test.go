package threads

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/stretchr/testify/require"
)

func TestHeldWriteStallDoesNotBlockAnotherThread(t *testing.T) {
	f, th, _, _ := heldScene(t)
	other, _, _ := readyThread(f)
	req := heldInput(t, th.id, "blocked_write")
	tx, err := f.st.DB.BeginTx(f.ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	before := f.st.DB.Stats().WaitCount
	inserted := make(chan error, 1)
	go func() { _, err := f.s.HoldAnswer(f.ctx, req); inserted <- err }()
	require.Eventually(t, func() bool { return f.st.DB.Stats().WaitCount > before }, time.Second, time.Millisecond)
	start := time.Now()
	read := make(chan time.Duration, 1)
	go func() { f.s.heldAnswers.Load().pending(other.id, "other"); read <- time.Since(start) }()
	var elapsed time.Duration
	select {
	case elapsed = <-read:
	case <-time.After(500 * time.Millisecond):
		require.NoError(t, tx.Rollback())
		elapsed = <-read
		t.Errorf("另一个线程等写连接 %v", elapsed)
	}
	t.Logf("检查其他线程用时 %v", elapsed)
	_ = tx.Rollback()
	require.NoError(t, <-inserted)
}
func TestHeldReadFailureAtDelivery(t *testing.T) {
	f, th, a, _ := heldScene(t)
	held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "read-failure"))
	require.NoError(t, err)
	_, err = f.st.DB.Exec(`UPDATE held_answers SET state='sending'; ALTER TABLE held_answers RENAME TO offline_answers`)
	require.NoError(t, err)
	h := f.s.heldAnswers.Load()
	// 确认读连接已经执行失败，随后恢复同一份数据。
	f.st.ReadDB.SetMaxOpenConns(1)
	conn, err := f.st.ReadDB.Conn(f.ctx)
	require.NoError(t, err)
	before := f.st.ReadDB.Stats().WaitCount
	h.send(held.ID, false)
	require.Eventually(t, func() bool { return f.st.ReadDB.Stats().WaitCount > before }, time.Second, time.Millisecond)
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return f.st.ReadDB.Stats().InUse == 0 }, time.Second, time.Millisecond)
	_, err = f.st.DB.Exec(`ALTER TABLE offline_answers RENAME TO held_answers`)
	require.NoError(t, err)
	r := heldDone(t, f, held.ID)
	require.Equal(t, "sent", r.State)
	require.Equal(t, 1, heldCount(a))
}

func TestHeldRetrySettlement(t *testing.T) {
	for _, state := range []string{"sent", "failed"} {
		t.Run(state, func(t *testing.T) {
			f, th, a, _ := heldScene(t)
			held, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "write-failure"))
			require.NoError(t, err)
			if state == "failed" {
				f.frame(th, `{"type":"extension_ui_request","id":"cancel","targetId":"ui-1","method":"cancel"}`)
			}
			_, err = f.st.DB.Exec(`CREATE TABLE attempts(n INTEGER);INSERT INTO attempts VALUES(0);CREATE TRIGGER fail_receipt BEFORE UPDATE ON held_answers WHEN NEW.state='` + state + `' BEGIN UPDATE attempts SET n=n+1; SELECT RAISE(FAIL,'busy') WHERE (SELECT n FROM attempts)=1; END`)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
			defer cancel()
			require.NoError(t, f.s.heldAnswers.Load().flush(ctx, th.id))
			r := heldDone(t, f, held.ID)
			require.Equal(t, state, r.State)
			require.Equal(t, map[bool]int{true: 1}[state == "sent"], heldCount(a))
			var n int
			require.NoError(t, f.st.DB.QueryRow(`SELECT n FROM attempts`).Scan(&n))
			require.Equal(t, 2, n)
		})
	}
}
func TestHeldImmediateRetryWhileWaking(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	require.NoError(t, f.s.StartHeldAnswers(box, nil, nil, nil))
	f.frame(th, `{"type":"extension_ui_request","id":"ui-1","method":"input","timeout":30000}`)
	f.setOrbState(th.orbID, "waking")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: orbEventResync})
	req := heldInput(t, th.id, "retry-immediate")
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.s.HoldAnswer(ctx, req); done <- err }()
	require.Eventually(t, func() bool {
		r, err := f.st.Reader().HeldAnswerByKey(f.ctx, req.Key)
		return err == nil && r.State == "sending"
	}, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	got, err := f.s.HoldAnswer(f.ctx, req)
	require.NoError(t, err)
	require.Equal(t, apigen.HeldAnswerSending, got.State)
	require.Equal(t, 0, heldCount(a))
	f.setOrbState(th.orbID, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: orbEventResync})
	r := heldDone(t, f, got.ID)
	require.Equal(t, "sent", r.State)
	require.Equal(t, 1, heldCount(a))
}
func TestHeldDeletedReleasesWaiter(t *testing.T) {
	f, th, a, _ := heldScene(t)
	r, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "delete-held"))
	require.NoError(t, err)
	receipt := f.s.heldAnswers.Load().pending(th.id, r.RequestID)
	require.NotNil(t, receipt)
	_, err = f.st.DB.Exec(`DELETE FROM threads WHERE id=?`, th.id)
	require.NoError(t, err)
	f.s.threadRetired(th.id, true)
	ctx, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	require.NoError(t, receipt.wait(ctx))
	_, err = f.st.Reader().GetHeldAnswer(f.ctx, r.ID)
	require.True(t, errors.Is(err, sql.ErrNoRows))
	require.Zero(t, heldCount(a))
}
