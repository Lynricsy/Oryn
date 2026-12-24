package threads_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 主人的写入与更换环境交错：返回成功的内容一定在线程换完（或换失败）之后所在的 orb 里。写入经真实的写入口登记，
// 目标是登记返回的 orb；快照拍的是那一刻的 $HOME（threadstest.Orbs.Snapshot）。

type savedWrite struct {
	orb  string
	done func()
}

// begin 以旧 orb 的 id 登记一次写入（网页在收到更新之前用的就是它）。
func (e *swapEnv) begin(orbID, thread string) (savedWrite, error) {
	t, done, err := e.o.BeginThreadWrite(e.ctx, orbID, thread)
	if err != nil {
		return savedWrite{}, err
	}
	return savedWrite{orb: *t.OrbID, done: done}, nil
}

func (e *swapEnv) save(w savedWrite, name, data string) error {
	defer w.done()
	return os.WriteFile(filepath.Join(e.o.Home(w.orb), name), []byte(data), 0o644)
}

func (e *swapEnv) saved(thread, name string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.o.Home(e.orbOf(thread)), name))
	require.NoError(e.t, err)
	return string(b)
}

type begun struct {
	w   savedWrite
	err error
}

func (e *swapEnv) beginLater(orbID, thread string) <-chan begun {
	ch := make(chan begun, 1)
	go func() {
		w, err := e.begin(orbID, thread)
		ch <- begun{w, err}
	}()
	return ch
}

func (e *swapEnv) stillWaiting(ch <-chan begun) {
	e.t.Helper()
	select {
	case b := <-ch:
		e.t.Fatalf("更换期间写入就放行了：%+v", b)
	case <-time.After(100 * time.Millisecond):
	}
}

func (e *swapEnv) snapshotting() {
	e.t.Helper()
	require.Eventually(e.t, func() bool { return len(e.o.Snapshots()) == 1 }, 10*time.Second, 10*time.Millisecond)
}

// 写入通过了入口、还没落盘，更换才开始：等它落盘才拍快照。
func TestSwapWaitsForWriteInFlight(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	w, err := e.begin(x, a)
	require.NoError(t, err)
	v := e.swap(x, "large")
	time.Sleep(200 * time.Millisecond)
	assert.Empty(t, e.o.Snapshots(), "写入还没落盘")
	assert.Equal(t, threads.SwapStageQuiesce, e.op(v.ID).Stage)
	require.NoError(t, e.save(w, "f", "new"))
	require.Equal(t, threads.SwapStageDone, e.waitFinished(v.ID).Stage)
	assert.NotEqual(t, x, e.orbOf(a))
	assert.Equal(t, "new", e.saved(a, "f"))
}

// 快照正在拍（或已经拍完）时到来的写入等到换完，落在新 orb 上；换完之后仍用旧 orb id 的写入同样。
func TestSwapWriteDuringSnapshotLandsOnNewOrb(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	other := e.thread("")
	x := e.orbOf(a)
	e.o.GateSnapshots(true)
	v := e.swap(x, "large")
	e.snapshotting()
	ch := e.beginLater(x, a)
	e.stillWaiting(ch)
	e.o.GateSnapshots(false)
	require.Equal(t, threads.SwapStageDone, e.waitFinished(v.ID).Stage)
	b := <-ch
	require.NoError(t, b.err)
	assert.Equal(t, e.orbOf(a), b.w.orb)
	require.NoError(t, e.save(b.w, "f", "new"))
	assert.Equal(t, "new", e.saved(a, "f"))

	late, err := e.begin(x, a)
	require.NoError(t, err)
	assert.Equal(t, e.orbOf(a), late.orb, "旧 orb id")
	late.done()
	_, err = e.begin(x, other)
	assert.ErrorIs(t, err, orbs.ErrThreadNotOnOrb)
}

// 更换失败：等着的写入落在原 orb 上。
func TestSwapFailedWriteStaysOnOldOrb(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.o.FailSnapshots(errors.New("no space"))
	e.o.GateSnapshots(true)
	v := e.swap(x, "large")
	e.snapshotting()
	ch := e.beginLater(x, a)
	e.stillWaiting(ch)
	e.o.GateSnapshots(false)
	require.Equal(t, threads.SwapStageFailed, e.waitFinished(v.ID).Stage)
	b := <-ch
	require.NoError(t, b.err)
	assert.Equal(t, x, b.w.orb)
	require.NoError(t, e.save(b.w, "f", "kept"))
	assert.Equal(t, "kept", e.saved(a, "f"))
}

// 一直不结束的写入让更换按 quiesce_timeout 失败，不会永久卡住；期间与之后别的写入照常。
func TestSwapStuckWriteTimesOut(t *testing.T) {
	e := newSwapEnv(t, func(c *threads.Config) { c.Swap.QuiesceTimeout = 300 * time.Millisecond })
	a := e.thread("")
	x := e.orbOf(a)
	stuck, err := e.begin(x, a)
	require.NoError(t, err)
	defer stuck.done()
	v := e.swap(x, "large")
	w, err := e.begin(x, a)
	require.NoError(t, err)
	require.NoError(t, e.save(w, "f", "during"))
	op := e.waitFinished(v.ID)
	assert.Equal(t, threads.SwapStageFailed, op.Stage)
	assert.Equal(t, threads.SwapFailQuiesceTimeout, *op.ErrorCode)
	assert.Empty(t, e.o.Snapshots())
	assert.Equal(t, "during", e.saved(a, "f"))
}

// 控制面在拍快照期间重启：写入口只在内存里，StartSwaps 返回之前重新关上，续作换完后写入落在新 orb 上。
func TestSwapRestartKeepsWritesHeld(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.o.GateSnapshots(true)
	v := e.swap(x, "large")
	e.snapshotting()
	e.s.Close()
	e.o.OpenWrites(x, false)
	e.start()
	ch := e.beginLater(x, a)
	e.stillWaiting(ch)
	e.o.GateSnapshots(false)
	require.Equal(t, threads.SwapStageDone, e.waitFinished(v.ID).Stage)
	b := <-ch
	require.NoError(t, b.err)
	defer b.w.done()
	assert.Equal(t, e.orbOf(a), b.w.orb)
}

// 重启时读不到未结束的更换（一次性的读失败）：启动报错、不续作，不会在写入口开着时继续已拍过快照的更换；
// 下一次启动照常关上写入口并续作，期间的写入落在新 orb。
func TestSwapRestartReadFailure(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.o.GateSnapshots(true)
	v := e.swap(x, "large")
	e.snapshotting()
	e.s.Close()
	e.o.OpenWrites(x, false) // 写入口只在内存里
	e.o.Rebind()

	exec := func(q string) {
		t.Helper()
		_, err := e.st.DB.ExecContext(e.ctx, q)
		require.NoError(t, err)
	}
	exec(`ALTER TABLE swap_ops RENAME TO swap_ops_away`)
	broken := threads.New(e.cfg, e.st, e.o)
	broken.SetHandOver(e.ho)
	err := broken.StartSwaps()
	exec(`ALTER TABLE swap_ops_away RENAME TO swap_ops`)
	require.Error(t, err)
	e.o.GateSnapshots(false)
	time.Sleep(200 * time.Millisecond)
	assert.Nil(t, e.op(v.ID).FinishedAt, "启动失败时没有续作")
	assert.Len(t, e.o.Snapshots(), 1)
	broken.Close()

	e.o.GateSnapshots(true)
	e.o.Rebind()
	e.start()
	ch := e.beginLater(x, a)
	e.stillWaiting(ch)
	e.o.GateSnapshots(false)
	require.Equal(t, threads.SwapStageDone, e.waitFinished(v.ID).Stage)
	b := <-ch
	require.NoError(t, b.err)
	require.NoError(t, e.save(b.w, "during", "1"))
	assert.Equal(t, "1", e.saved(a, "during"))
}

// 连续保存贯穿整个更换：每个返回成功的内容都在，同一个文件是最后一次的内容。
func TestSwapContinuousWrites(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	stop, result := make(chan struct{}), make(chan int, 1)
	go func() {
		n := 0
		for {
			w, err := e.begin(x, a)
			if err == nil {
				err = os.WriteFile(filepath.Join(e.o.Home(w.orb), fmt.Sprintf("f%d", n)), nil, 0o644)
				if serr := e.save(w, "last", fmt.Sprint(n)); err == nil {
					err = serr
				}
			}
			if err != nil {
				t.Errorf("第 %d 次保存：%v", n, err)
				result <- n
				return
			}
			n++
			select {
			case <-stop:
				result <- n
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	require.Equal(t, threads.SwapStageDone, e.waitFinished(e.swap(x, "large").ID).Stage)
	time.Sleep(50 * time.Millisecond)
	close(stop)
	n := <-result
	require.Positive(t, n)
	assert.Equal(t, fmt.Sprint(n-1), e.saved(a, "last"))
	for i := range n {
		e.saved(a, fmt.Sprintf("f%d", i))
	}
}
