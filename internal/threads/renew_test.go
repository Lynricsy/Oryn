package threads_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// transcript 返回线程入库的条目 id（按序）。
func (e *swapEnv) transcript(id string) []string {
	e.t.Helper()
	rows, err := e.st.Q.ListEntriesAfter(e.ctx, db.ListEntriesAfterParams{ThreadID: id, Limit: 10000})
	require.NoError(e.t, err)
	var out []string
	for _, r := range rows {
		out = append(out, r.File+" "+r.EntryID)
	}
	return out
}

// sessions 返回线程在 orb 盘上的主会话文件内容（按文件名拼起来）。
func (e *swapEnv) sessions(orbID, id string) string {
	e.t.Helper()
	files, err := filepath.Glob(filepath.Join(e.o.Home(orbID), ".oryn", "threads", id, "*.jsonl"))
	require.NoError(e.t, err)
	var b strings.Builder
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(e.t, err)
		b.Write(raw)
	}
	return b.String()
}

func (e *swapEnv) kept(orbID string) []string {
	e.t.Helper()
	st, err := e.s.SwapStates(e.ctx, orbID)
	require.NoError(e.t, err)
	if st[orbID].Kept == nil {
		return nil
	}
	return st[orbID].Kept.ThreadIds
}

// 环境丢失后点一次「在新环境继续」：两个线程一起换到同一台新 orb，对话按记录写回、不重复入库，等着的消息只执行一次；
// 旧 orb 过了普通的保留期、清理跑多轮、控制面重启之后都还在。
func TestRenewLostOrb(t *testing.T) {
	e := newSwapEnv(t, func(c *threads.Config) { c.Swap.RetainOld = time.Millisecond })
	a := e.thread("")
	x := e.orbOf(a)
	b := e.thread(x)
	e.prompt(a, "before the loss")
	e.waitText(a, "before the loss")
	e.waitIdle(a)
	e.waitIdle(b)
	before := e.transcript(a)

	_, err := e.s.RenewOrb(e.ctx, x, "owner")
	assert.Equal(t, threads.CodeNotMissing, errCodeOf(err), "环境还在时不换")

	e.o.Lose(x, "missing: gone")
	e.prompt(a, "sent while lost")
	first, err := e.s.RenewOrb(e.ctx, x, "owner")
	require.NoError(t, err)
	second, err := e.s.RenewOrb(e.ctx, x, "owner")
	if err == nil {
		assert.Equal(t, first.ID, second.ID, "重复点击加入同一次")
	} else {
		assert.NotEmpty(t, errCodeOf(err)) // 已经换完
	}
	op := e.waitFinished(first.ID)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	assert.Equal(t, y, e.orbOf(a))
	assert.Equal(t, y, e.orbOf(b))
	e.waitText(a, "sent while lost")
	e.waitIdle(a)

	disk := e.sessions(y, a)
	assert.Contains(t, disk, "before the loss")
	assert.Equal(t, 1, strings.Count(disk, threadstest.RenewedLine))
	assert.Less(t, strings.Index(disk, "before the loss"), strings.Index(disk, threadstest.RenewedLine))
	assert.Less(t, strings.Index(disk, threadstest.RenewedLine), strings.Index(disk, "sent while lost"))
	assert.Equal(t, 1, strings.Count(disk, `"sent while lost"`), "只执行一次")
	after := e.transcript(a)
	require.Greater(t, len(after), len(before))
	assert.Equal(t, before, after[:len(before)], "旧记录原样，不重复入库")
	require.Eventually(t, func() bool {
		return strings.Contains(strings.Join(e.transcript(a), "\n"), "renewed1")
	}, 5*time.Second, 10*time.Millisecond, "说明也进转录")

	for range 3 {
		time.Sleep(5 * time.Millisecond)
		e.s.RetainSweepForTest(e.ctx)
		e.restart()
	}
	assert.NotContains(t, e.o.Deletes(), x, "旧 orb 只有主人能删")
	assert.ElementsMatch(t, []string{a, b}, e.kept(x))
	for id, want := range map[string]int{a: 1, b: 1, e.thread(""): 0} { // 打开线程就看得到，不靠推送
		require.NoError(t, e.s.Subscribe(e.ctx, id, func(snap threads.Snapshot) { assert.Len(t, snap.KeptOrbs, want) }))
	}
	assert.Nil(t, e.kept(y))
	rb, err := e.s.RollbackOf(e.ctx, y)
	require.NoError(t, err)
	assert.Nil(t, rb, "旧环境不能当成普通热换回滚")

	// 找回旧环境：线程留在新环境，旧环境里没有 agent
	starts := len(e.o.Starts(a))
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET lost_at = NULL, lost_reason = NULL WHERE id = ?`, x)
	require.NoError(t, err)
	require.NoError(t, e.o.Wake(e.ctx, x))
	require.Eventually(t, func() bool { _, ok := e.o.Ctl(x); return ok }, 5*time.Second, 10*time.Millisecond)
	e.s.RetainSweepForTest(e.ctx)
	assert.NotContains(t, e.o.Deletes(), x, "找回之后也不自动删")
	assert.Equal(t, y, e.orbOf(a))
	assert.Len(t, e.o.Starts(a), starts, "不在旧环境再起一个 agent")
	assert.Contains(t, e.sessions(x, a), "before the loss")
}

// 写回失败时停在原处：不带着空记忆启动，消息还在，再点一次就能继续。
func TestRenewFailureKeepsThread(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"import", errors.New("disk hiccup"), threads.SwapFailImport},
		{"old orbd", orbs.ErrOrbdOutdated, threads.SwapFailOrbdOutdated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSwapEnv(t, nil)
			a := e.thread("")
			x := e.orbOf(a)
			e.waitIdle(a)
			starts := len(e.o.Starts(a))
			e.o.Lose(x, "missing: gone")
			e.prompt(a, "keep me")
			e.o.FailRestoreSessions(tc.err)
			v, err := e.s.RenewOrb(e.ctx, x, "")
			require.NoError(t, err)
			op := e.waitFinished(v.ID)
			assert.Equal(t, threads.SwapStageFailed, op.Stage)
			assert.Equal(t, tc.code, *op.ErrorCode)
			assert.Equal(t, x, e.orbOf(a), "线程留在原处")
			assert.Len(t, e.o.Starts(a), starts, "没有启动 agent")
			require.Eventually(t, func() bool { return len(e.o.Deletes()) == 1 }, 5*time.Second, 10*time.Millisecond)
			assert.Equal(t, *op.ToOrbID, e.o.Deletes()[0], "只删没用上的新环境")

			e.o.FailRestoreSessions(nil)
			v, err = e.s.RenewOrb(e.ctx, x, "")
			require.NoError(t, err)
			op = e.waitFinished(v.ID)
			require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
			e.waitText(a, "keep me")
			e.waitIdle(a)
			assert.Equal(t, 1, strings.Count(e.sessions(*op.ToOrbID, a), `"keep me"`))
		})
	}
}

// 一直查不到的也能走出来；此时原来的环境恰好回来了，就留在那里。
func TestRenewUnavailableOrb(t *testing.T) {
	wait := func(e *swapEnv, x string) {
		o, err := e.st.Q.GetOrb(e.ctx, x)
		require.NoError(t, err)
		e.o.HoldWake(x)
		e.o.SetState(x, "waking")
		_, err = e.st.DB.ExecContext(e.ctx, `INSERT INTO jobs (id, provider_id, orb_id, op, error, created_at) VALUES ('job_wait', ?, ?, 'spawn', 'orb_unavailable: store_mismatch: other disk', 1)`, o.ProviderID, x)
		require.NoError(t, err)
	}
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.waitIdle(a)
	wait(e, x)
	v, err := e.s.RenewOrb(e.ctx, x, "")
	require.NoError(t, err)
	op := e.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	o, err := e.st.Q.GetOrb(e.ctx, x)
	require.NoError(t, err)
	assert.Equal(t, "failed", o.State)
	assert.NotNil(t, o.LostAt, "不再等待，之后由主人重新查找")
	assert.Equal(t, []string{a}, e.kept(x))
}

type hangingHandOver struct{}

func (hangingHandOver) HandOver(ctx context.Context, _, _ string, _ func(q *db.Queries) error) error {
	<-ctx.Done()
	return ctx.Err()
}

// 控制面在各阶段重启后接着做完，只建一台新 orb。
func TestRenewResumesAfterRestart(t *testing.T) {
	for _, stage := range []string{threads.SwapStageCreateOrb, threads.SwapStageImport, threads.SwapStageProbe, threads.SwapStageRebind} {
		t.Run(stage, func(t *testing.T) {
			e := newSwapEnv(t, nil)
			if stage == threads.SwapStageRebind { // 改绑事务之前停住，直到服务关闭
				e.hand = hangingHandOver{}
				e.restart()
				e.hand = nil
			}
			a := e.thread("")
			x := e.orbOf(a)
			e.prompt(a, "old talk")
			e.waitText(a, "old talk")
			e.waitIdle(a)
			before := e.transcript(a)
			e.o.Lose(x, "missing: gone")
			// 走到 stage 时停住：推进到下一步的写入失败，直到服务关闭
			at := stage
			if stage == threads.SwapStageRebind {
				at = ""
			}
			_, err := e.st.DB.ExecContext(e.ctx, `CREATE TRIGGER stop_at BEFORE UPDATE OF stage ON swap_ops WHEN OLD.stage = '`+at+`' BEGIN SELECT RAISE(ABORT, 'stopped'); END`)
			require.NoError(t, err)
			v, err := e.s.RenewOrb(e.ctx, x, "")
			require.NoError(t, err)
			e.waitOp(v.ID, "reach "+stage, func(op db.SwapOp) bool { return op.Stage == stage })
			e.prompt(a, "during")
			time.Sleep(50 * time.Millisecond)
			_, err = e.st.DB.ExecContext(e.ctx, `DROP TRIGGER stop_at`)
			require.NoError(t, err)
			e.restart()
			op := e.waitFinished(v.ID)
			require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
			e.waitText(a, "during")
			e.waitIdle(a)
			assert.Equal(t, before, e.transcript(a)[:len(before)])
			assert.Equal(t, 1, strings.Count(e.sessions(*op.ToOrbID, a), `"during"`))
			var n int
			require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT count(*) FROM orbs WHERE id <> ?`, x).Scan(&n))
			assert.Equal(t, 1, n, "只建一台")
		})
	}
}

// 换过一次之后新环境又丢了：普通更换留下的旧环境可能是最后一份，丢失期间不回收；在新环境继续之后两台都留着。
// 没有丢失时，普通更换的旧环境照常到期回收。
func TestRetainSweepWithLostTarget(t *testing.T) {
	setup := func(t *testing.T) (e *swapEnv, a, x, y string) {
		e = newSwapEnv(t, func(c *threads.Config) { c.Swap.RetainOld = time.Millisecond })
		a = e.thread("")
		x = e.orbOf(a)
		op := e.waitFinished(e.swap(x, "large").ID)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		e.waitIdle(a)
		time.Sleep(5 * time.Millisecond)
		return e, a, x, *op.ToOrbID
	}
	t.Run("normal", func(t *testing.T) {
		e, _, x, _ := setup(t)
		e.s.RetainSweepForTest(e.ctx)
		assert.Contains(t, e.o.Deletes(), x)
	})
	t.Run("lost", func(t *testing.T) {
		e, a, x, y := setup(t)
		e.o.Lose(y, "missing: gone")
		e.s.RetainSweepForTest(e.ctx)
		assert.NotContains(t, e.o.Deletes(), x)
		v, err := e.s.RenewOrb(e.ctx, y, "")
		require.NoError(t, err)
		require.Equal(t, threads.SwapStageDone, e.waitFinished(v.ID).Stage)
		_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET state = 'deleted', deleted_at = 1 WHERE id = ?`, y)
		require.NoError(t, err)
		e.s.RetainSweepForTest(e.ctx)
		assert.Empty(t, e.o.Deletes())
		assert.Equal(t, []string{a}, e.kept(x))
	})
	t.Run("rollback", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		y := *e.waitFinished(e.swap(x, "large").ID).ToOrbID
		e.waitIdle(a)
		e.o.Lose(y, "missing: gone")
		v, err := e.s.RollbackSwap(e.ctx, y, "")
		require.NoError(t, err)
		op := e.waitFinished(v.ID)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		assert.Equal(t, x, e.orbOf(a))
		e.s.RetainSweepForTest(e.ctx)
		assert.NotContains(t, e.o.Deletes(), y, "回滚时已经不见的那台不自动删")
		assert.Equal(t, []string{a}, e.kept(y))
	})
}

// putBack 记下放进新环境的附件；只为 Restore 使用，其余方法不会被调用。
type putBack struct {
	threads.Attachments
	mu  sync.Mutex
	err error
	got []string
}

func (p *putBack) Restore(_ context.Context, orbID, dir, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.got = append(p.got, orbID+"/"+dir+"/"+id)
	return nil
}

func (p *putBack) Revoke(context.Context, string, string, []string) error { return nil }

// 对话里只写着附件的路径：主人发过的附件按原路径放回新环境，不可发送的、已经从环境里删掉的不放。放不回去就停下，可以再试。
func TestRenewRestoresAttachments(t *testing.T) {
	att := func(n string) string { return "att_" + strings.Repeat("0", 26-len(n)) + n }
	sent, red, wiped, forked := att("SENT"), att("RED"), att("GNE"), att("FRK")
	e := newSwapEnv(t, nil)
	p := &putBack{err: errors.New("disk hiccup")}
	e.s.SetAttachments(p)
	a := e.thread("")
	x := e.orbOf(a)
	e.waitIdle(a)
	for id, c := range map[string]struct {
		dir   string
		state int
	}{sent: {a, 0}, red: {a, 0}, wiped: {a, 2}, forked: {"T-source", 0}} {
		require.NoError(t, e.st.Q.InsertAttachment(e.ctx, db.InsertAttachmentParams{ID: id, ThreadID: &a, Name: "f.png", Mime: "image/png", CreatedAt: 1}))
		_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO orb_attachment_copies (thread_id, orb_id, dir, ref, state, delivered_at) VALUES (?, ?, ?, ?, ?, 1)`, a, x, c.dir, id, c.state)
		require.NoError(t, err)
	}
	e.o.Lose(x, "missing: gone")
	_, err := e.s.SetWithheld(e.ctx, a, threads.WithheldInput{Refs: []string{red}, Marks: []string{"m-red"}, Device: "dev"})
	require.NoError(t, err)

	v, err := e.s.RenewOrb(e.ctx, x, "owner")
	require.NoError(t, err)
	op := e.waitFinished(v.ID)
	assert.Equal(t, threads.SwapStageFailed, op.Stage)
	assert.Equal(t, x, e.orbOf(a), "没放回去就不换")

	p.mu.Lock()
	p.err = nil
	p.mu.Unlock()
	v, err = e.s.RenewOrb(e.ctx, x, "owner")
	require.NoError(t, err)
	op = e.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	assert.ElementsMatch(t, []string{y + "/" + a + "/" + sent, y + "/T-source/" + forked}, p.got)
	var n int
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM orb_attachment_copies WHERE orb_id = ? AND state = 0`, y).Scan(&n))
	assert.Equal(t, 2, n, "之后打码时知道要删哪些")
}
