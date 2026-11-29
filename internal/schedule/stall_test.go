package schedule

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 一个定时的触发事务持续失败：它按 1s、2s… 隔离，隔离期内的 Tick 不再尝试；同批的其他定时照常触发；
// 定时器醒在隔离到期，而不是 0 延迟重读同一批。库恢复后正常触发并清掉失败记录。
func TestTickQuarantinesFailingSchedule(t *testing.T) {
	f := newFixture(t)
	prj := f.project("ops")
	bad := f.putNew(Input{Name: "bad", Kind: KindEvery, Every: "1h", Prompt: "p", ProjectID: prj})
	good := f.putNew(Input{Name: "good", Kind: KindEvery, Every: "1h", Prompt: "p", ProjectID: prj})
	_, err := f.st.DB.ExecContext(f.ctx, fmt.Sprintf(`CREATE TRIGGER fail_bad BEFORE INSERT ON schedule_runs
WHEN NEW.schedule_id = '%s' BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`, bad.ID))
	require.NoError(t, err)

	f.advanceTick(time.Hour)
	assert.Len(t, f.runs(good.ID), 1, "失败的定时不挡同批其他定时")
	assert.Empty(t, f.runs(bad.ID))
	assert.Equal(t, 1, f.s.fireFails[bad.ID].n)
	assert.Equal(t, []time.Duration{time.Second}, f.timers.Active(), "醒在隔离到期，不是 0 延迟")

	// 隔离期内再 Tick（如别的事件触发）：不尝试
	f.advanceTick(500 * time.Millisecond)
	assert.Equal(t, 1, f.s.fireFails[bad.ID].n, "隔离期内不再尝试")
	assert.Equal(t, []time.Duration{500 * time.Millisecond}, f.timers.Active())

	f.advanceTick(500 * time.Millisecond)
	assert.Equal(t, 2, f.s.fireFails[bad.ID].n)
	assert.Equal(t, []time.Duration{2 * time.Second}, f.timers.Active(), "隔离时长翻倍")

	_, err = f.st.DB.ExecContext(f.ctx, `DROP TRIGGER fail_bad`)
	require.NoError(t, err)
	f.advanceTick(2 * time.Second)
	assert.Len(t, f.runs(bad.ID), 1, "库恢复后照常触发")
	assert.Empty(t, f.s.fireFails)
	require.Len(t, f.timers.Active(), 1)
	assert.Greater(t, f.timers.Active()[0], 50*time.Minute, "回到按下一次触发上定时器")
}

// 单次 Tick 超出预算时停下：上 0 延迟定时器，释放 loopMu 后下一次 Tick 继续处理剩下的。
func TestTickBudgetYieldsLoop(t *testing.T) {
	old := tickBudget
	tickBudget = 1
	t.Cleanup(func() { tickBudget = old })
	f := newFixture(t)
	prj := f.project("ops")
	a := f.putNew(Input{Name: "a", Kind: KindEvery, Every: "1h", Prompt: "p", ProjectID: prj})
	b := f.putNew(Input{Name: "b", Kind: KindEvery, Every: "1h", Prompt: "p", ProjectID: prj})

	f.advanceTick(time.Hour)
	assert.Equal(t, 1, len(f.runs(a.ID))+len(f.runs(b.ID)), "一次 Tick 只触发预算内的条数")
	assert.Equal(t, []time.Duration{0}, f.timers.Active(), "还有到期的：立即再来一轮")
	f.s.Tick(f.ctx)
	assert.Len(t, f.runs(a.ID), 1)
	assert.Len(t, f.runs(b.ID), 1)
}

func TestGateLimiter(t *testing.T) {
	l := newGateLimiter(2, 1)
	for range 3 {
		require.True(t, l.reserve())
	}
	assert.False(t, l.reserve(), "执行 + 排队满额后立即拒绝")

	var running, peak atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			assert.NoError(t, l.run(context.Background(), func() {
				n := running.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				<-release
				running.Add(-1)
			}))
		})
	}
	require.Eventually(t, func() bool { return running.Load() == 2 }, 5*time.Second, time.Millisecond)
	close(release)
	wg.Wait()
	assert.EqualValues(t, 2, peak.Load(), "同时执行不超过 workers")
	assert.True(t, l.reserve(), "结束后归还名额")

	// 排队中的闸门在停机时不再执行
	block := make(chan struct{})
	require.True(t, l.reserve())
	require.True(t, l.reserve())
	go func() { _ = l.run(context.Background(), func() { <-block }) }()
	go func() { _ = l.run(context.Background(), func() { <-block }) }()
	require.Eventually(t, func() bool { return len(l.slots) == 2 }, 5*time.Second, time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	assert.ErrorIs(t, l.run(ctx, func() { ran = true }), context.Canceled)
	assert.False(t, ran)
	close(block)
}

// blockingGate 是一直执行到 ctx 结束的本机闸门，记录同时执行的峰值。
type blockingGate struct {
	running, peak, started atomic.Int32
}

func (g *blockingGate) Available() error { return nil }

func (g *blockingGate) Run(ctx context.Context, _, _ string, _ time.Duration) (string, string, int, error) {
	g.started.Add(1)
	n := g.running.Add(1)
	for {
		p := g.peak.Load()
		if n <= p || g.peak.CompareAndSwap(p, n) {
			break
		}
	}
	<-ctx.Done()
	g.running.Add(-1)
	return "", "", 0, ctx.Err()
}

// 同时到期的大量本机闸门：同时执行不超过 localGateWorkers，超出排队额度的立即按失败返回；服务停机时执行中的
// 被取消、排队中的不再执行。
func TestLocalGatesBoundedAndStopWithService(t *testing.T) {
	f := newFixture(t)
	g := &blockingGate{}
	f.s.cfg.LocalGate = g
	prj := f.project("ops")
	const n = localGateWorkers + localGateQueue + 3
	for i := range n {
		f.putNew(Input{Name: fmt.Sprintf("s%d", i), Kind: KindEvery, Every: "1h", Prompt: "p", ProjectID: prj, Gate: gateInput("", "check")})
	}
	f.concurrent = true // 闸门 goroutine 入队时短暂持 mu

	f.advanceTick(time.Hour)
	assert.Len(t, f.th.Creates(), 3, "超出排队额度的闸门立即按执行失败处理（照常运行）")
	require.Eventually(t, func() bool { return g.running.Load() == localGateWorkers }, 5*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.EqualValues(t, localGateWorkers, g.peak.Load(), "同时执行不超过上限")

	f.s.stopLife()
	require.Eventually(t, func() bool {
		f.process()
		return len(f.th.Creates()) == n
	}, 5*time.Second, 5*time.Millisecond, "停机后每个闸门都有结果")
	assert.EqualValues(t, localGateWorkers, g.started.Load(), "排队中的闸门停机后不再执行")
	assert.EqualValues(t, localGateWorkers, g.peak.Load())
}
