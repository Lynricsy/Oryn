package realtime_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/threads"
)

const replayThread = "T-01932f6e-8d1a-7c3b-9f2e-0000000000a1"

// 补发按页读：游标被多次调用，每页至多 200 条且带字节预算，不会一次要整段历史；每页读取预算在发出后都归还。
func TestPublicReplayPaged(t *testing.T) {
	e := newEnv(t)
	e.seedThread(replayThread, 450)
	var mu sync.Mutex
	var sizes []int
	var pages, released atomic.Int32
	pub := e.pubServerWith(func(next realtime.BackfillCursor) realtime.BackfillCursor {
		return func(ctx context.Context, maxEntries, maxBytes int) ([]threads.Entry, func(), error) {
			assert.Equal(t, 200, maxEntries)
			assert.Positive(t, maxBytes)
			es, release, err := next(ctx, maxEntries, maxBytes)
			mu.Lock()
			sizes = append(sizes, len(es))
			mu.Unlock()
			if err != nil {
				return nil, nil, err
			}
			pages.Add(1)
			var once sync.Once
			return es, func() { once.Do(func() { released.Add(1); release() }) }, nil
		}
	})
	p, _, err := dialPublic(t, pub, "share=shr_p&thread="+replayThread+"&after=0")
	require.NoError(t, err)
	snap := p.next(func(msg) bool { return true })
	p.next(func(m msg) bool { return m.Type == "entries" && m.LastSeq == snap.LastSeq })
	mu.Lock()
	assert.Equal(t, []int{200, 200, 50, 0}, sizes, "逐页读到空页为止")
	mu.Unlock()
	require.Eventually(t, func() bool { return released.Load() == pages.Load() }, 5*time.Second, 10*time.Millisecond,
		"每页（含末尾空页）的读取预算都要归还")
}

// 补发期间客户端断开：进行中的读库随连接 ctx 取消，不会读完整段历史。
func TestPublicReplayCanceledOnDisconnect(t *testing.T) {
	e := newEnv(t)
	e.seedThread(replayThread, 450)
	canceled := make(chan struct{})
	var calls atomic.Int32
	pub := e.pubServerWith(func(next realtime.BackfillCursor) realtime.BackfillCursor {
		return func(ctx context.Context, maxEntries, maxBytes int) ([]threads.Entry, func(), error) {
			if calls.Add(1) == 1 {
				return next(ctx, maxEntries, maxBytes)
			}
			<-ctx.Done() // 第二页卡住，直到连接断开
			close(canceled)
			return nil, nil, ctx.Err()
		}
	})
	p, _, err := dialPublic(t, pub, "share=shr_c&thread="+replayThread+"&after=0")
	require.NoError(t, err)
	p.next(func(m msg) bool { return m.Type == "share.snapshot" })
	require.Eventually(t, func() bool { return calls.Load() == 2 }, 5*time.Second, 10*time.Millisecond)
	_ = p.ws.CloseNow()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("客户端断开后补发没有被取消")
	}
}

// 全局同时补发的连接数有上限（16）：多出来的连接等名额，前面的连接断开后才开始补发。
func TestPublicReplayGlobalLimit(t *testing.T) {
	e := newEnv(t)
	e.seedThread(replayThread, 10)
	var inFlight, entered, peak atomic.Int32
	pub := e.pubServerWith(func(realtime.BackfillCursor) realtime.BackfillCursor {
		return func(ctx context.Context, _, _ int) ([]threads.Entry, func(), error) {
			entered.Add(1)
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			<-ctx.Done()
			inFlight.Add(-1)
			return nil, nil, ctx.Err()
		}
	})
	var clients []*pubClient
	for range 17 {
		p, _, err := dialPublic(t, pub, "share=shr_g&thread="+replayThread+"&after=0")
		require.NoError(t, err)
		clients = append(clients, p)
	}
	require.Eventually(t, func() bool { return entered.Load() == 16 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.EqualValues(t, 16, entered.Load(), "第 17 条连接在等名额")
	_ = clients[0].ws.CloseNow()
	require.Eventually(t, func() bool { return entered.Load() == 17 }, 5*time.Second, 10*time.Millisecond, "名额归还后排队的连接开始补发")
	assert.LessOrEqual(t, peak.Load(), int32(16))
	for _, c := range clients {
		_ = c.ws.CloseNow()
	}
	require.Eventually(t, func() bool { return inFlight.Load() == 0 }, 5*time.Second, 10*time.Millisecond)
}
