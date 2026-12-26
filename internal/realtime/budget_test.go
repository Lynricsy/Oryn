package realtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serverConn 返回一条真实 WebSocket 的服务端 conn（不跑读写循环）。
func serverConn(t *testing.T, h *Hub) *conn {
	t.Helper()
	got := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		got <- ws
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cl.CloseNow() })
	ws := <-got
	cctx, ccancel := context.WithCancel(context.Background())
	t.Cleanup(ccancel)
	return &conn{h: h, id: "ws-test", ws: ws, ctx: cctx, cancel: ccancel, wake: make(chan struct{}, 1)}
}

func (c *conn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// CP18：index 发出前暂存的广播与补发期间暂存的线程事件同样计入单连接预算，积压超限后再来消息即断开。
// 最大的一条不算在内（Issue #6）：第三条到达时其余积压已超限才断开。
func TestBufferedMessagesCountTowardBudget(t *testing.T) {
	h := &Hub{MaxPending: 100, conns: map[*conn]struct{}{}, subs: map[string]map[*conn]*sub{}}
	idx := serverConn(t, h)
	h.conns[idx] = struct{}{}
	big := map[string]string{"type": "orb", "pad": strings.Repeat("x", 110)}
	h.toAll(big)
	h.toAll(big)
	assert.False(t, idx.isClosed())
	h.toAll(big)
	assert.True(t, idx.isClosed(), "indexBuf 超出预算")

	h2 := &Hub{MaxPending: 100, conns: map[*conn]struct{}{}, subs: map[string]map[*conn]*sub{}}
	c := serverConn(t, h2)
	s := &sub{buffering: true}
	h2.subs["T-1"] = map[*conn]*sub{c: s}
	h2.toThread("T-1", big)
	h2.toThread("T-1", big)
	assert.False(t, c.isClosed())
	h2.toThread("T-1", big)
	assert.True(t, c.isClosed(), "sub.buf 超出预算")

	// 补发出错时移除订阅并退回暂存预算
	h3 := &Hub{MaxPending: 1000, conns: map[*conn]struct{}{}, subs: map[string]map[*conn]*sub{}}
	c3 := serverConn(t, h3)
	s3 := &sub{buffering: true}
	h3.subs["T-1"] = map[*conn]*sub{c3: s3}
	h3.toThread("T-1", big)
	h3.unsubscribe(c3, "T-1", s3)
	assert.Empty(t, h3.subs)
	c3.mu.Lock()
	assert.Zero(t, c3.pending)
	c3.mu.Unlock()
}

// Issue #6：单条超过预算的消息（如带大图的帧）不让空闲连接被判为慢消费者；快照与补发批次不计入预算，
// 由 waitReplay 按写出进度流控。积压真正超限后再来消息才以 1008 断开。
func TestOversizedMessageNotSlowConsumer(t *testing.T) {
	h := &Hub{MaxPending: 100}
	c := serverConn(t, h)
	huge := map[string]string{"pad": strings.Repeat("x", 1000)}

	c.sendReplay(huge)
	c.sendReplay(huge)
	c.mu.Lock()
	assert.Zero(t, c.pending, "快照与补发批次不计入积压预算")
	assert.Greater(t, c.replay, 2000)
	c.mu.Unlock()

	c.send(huge)
	for range 6 {
		c.send(map[string]string{"type": "pong"})
	}
	assert.False(t, c.isClosed(), "大消息还在送，后面跟来的小消息不断开")
	c.send(map[string]string{"pad": strings.Repeat("x", 90)})
	c.send(map[string]string{"type": "pong"})
	assert.True(t, c.isClosed(), "除它以外的积压已超限时再来消息即断开")
}

func TestWaitReplayFollowsWrites(t *testing.T) {
	h := &Hub{MaxPending: 100}
	c := serverConn(t, h)
	go c.writeLoop()
	c.sendReplay(map[string]string{"pad": strings.Repeat("x", 1000)})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, c.waitReplay(ctx, 0))
	c.mu.Lock()
	assert.Zero(t, c.replay)
	c.mu.Unlock()

	c.close(websocket.StatusNormalClosure, "")
	assert.ErrorIs(t, c.waitReplay(ctx, -1), context.Canceled, "连接关闭后不再等待")
}

// 同一连接的多个订阅共享窗口：同一次排空必须唤醒全部等待者，取消一个不应影响其余订阅。
func TestReplayDrainBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &conn{h: &Hub{}, replay: 100}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		canceled := make(chan error, 1)
		go func() { canceled <- c.waitReplay(ctx, 0) }()
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- c.waitReplay(t.Context(), 0) }()
		}
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-canceled, context.Canceled)
		synctest.Wait()
		require.Empty(t, done)
		c.mu.Lock()
		c.replay = 0
		c.wakeReplayLocked()
		c.mu.Unlock()
		synctest.Wait()
		require.Len(t, done, 2)
		require.NoError(t, <-done)
		require.NoError(t, <-done)
	})
}

func TestPublicWindowExcludesBufferedLive(t *testing.T) {
	c := &conn{h: &Hub{MaxPending: 1000}, public: true}
	mine := &pubSub{buffering: true}
	mine.stash(c, []byte("buffered"))
	c.enqueue([]byte("page"))
	c.sendReplay("snap")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// 4 字节页面和 6 字节快照占窗口，暂存的实时帧不占。已取消的上下文仅在需要等待时返回错误。
	require.ErrorIs(t, c.waitWindow(ctx, 9, mine), context.Canceled)
	require.NoError(t, c.waitWindow(ctx, 10, mine))
}

// 无需补发的订阅（afterSeq = lastSeq）同样受补发流控：此前的快照未写出时不再取、不再排入新快照，
// 慢连接上反复 sub 不会无限积压。svc 为 nil：越过等待就会 panic。
func TestSubscribeWaitsForPendingSnapshot(t *testing.T) {
	h := &Hub{MaxPending: 100}
	c := serverConn(t, h) // 不跑 writeLoop：模拟不读的慢客户端
	c.sendReplay(map[string]string{"pad": strings.Repeat("x", 1000)})
	c.mu.Lock()
	before := c.replay
	c.mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- h.subscribe(c, "T-1", 5, nil, 0) }()
	select {
	case err := <-done:
		t.Fatalf("积压未回落时订阅不应继续：%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	c.mu.Lock()
	assert.Equal(t, before, c.replay, "没有排入新快照")
	c.mu.Unlock()

	c.close(websocket.StatusNormalClosure, "")
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("连接关闭后订阅应立即返回")
	}
}
