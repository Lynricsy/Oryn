package orbs

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/link"
)

// inflightRotation 搭好「源 orb 有一个模型请求正在流式应答时被拍快照」的现场：上游先回一段、等 release 关闭再回剩下的；
// 请求经 orb 的旧 link 发出，快照后令牌已轮换、orbd（新版行为：只关 ctl、保留旧会话）已用新令牌连上新 link。
// 旧会话上另有一条轮换前就建立、请求还没发出的 egress 流（pending）。返回 orb id、旧会话、在途请求的 egress 流、
// pending 流、上游收到的请求数与 release。
func inflightRotation(t *testing.T) (*harness, string, *link.Session, *link.Stream, *link.Stream, *atomic.Int32, chan struct{}) {
	t.Helper()
	got, release := make(chan struct{}), make(chan struct{})
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) > 1 {
			_, _ = io.WriteString(w, "late")
			return
		}
		_, _ = io.WriteString(w, "first,")
		w.(http.Flusher).Flush()
		close(got)
		<-release
		_, _ = io.WriteString(w, "last")
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	drv := newFakeDriver()
	drv.drainRedial = true
	h := newHarness(t, drv, fakeSetup{upstream: upstream.URL}, nil)
	ctx := context.Background()
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	o := drv.orbd(orb.ID)
	o.mu.Lock()
	oldSess, oldCtl := o.sess, o.ctl
	o.mu.Unlock()

	est, err := oldSess.Open(ctx, link.StreamHeader{T: link.StreamEgress})
	require.NoError(t, err)
	_, err = io.WriteString(est, "POST /llm/anth/v1/messages HTTP/1.1\r\nHost: 127.0.0.1:7811\r\nX-Api-Key: oryn-ph-sid1\r\nContent-Length: 0\r\n\r\n")
	require.NoError(t, err)
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("上游没有收到请求")
	}
	pending, err := oldSess.Open(ctx, link.StreamHeader{T: link.StreamEgress})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return orbStreams(h.svc, orb.ID) == 2 }, 10*time.Second, 10*time.Millisecond, "pending 流已被受理")

	_, err = takeSnapshot(ctx, h.svc, orb.ID)
	require.NoError(t, err)
	select {
	case <-oldCtl.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("旧代 link 的 ctl 没有关闭")
	}
	require.Eventually(t, func() bool {
		o.mu.Lock()
		cur := o.sess
		o.mu.Unlock()
		return cur != nil && cur != oldSess && h.svc.Connected(orb.ID)
	}, 10*time.Second, 20*time.Millisecond, "orbd 用新令牌建立新 link")
	return h, orb.ID, oldSess, est, pending, &hits, release
}

// fork 快照后轮换源 orb 的令牌：旧代 link 不能再收发 ctl，但轮换前已在途的模型请求在旧会话上完整跑完；
// 轮换前建立、轮换后才发出的请求回 503、不到上游；应答结束、连接都结束后旧会话随即关闭。
func TestSnapshotRotationLetsInFlightEgressFinish(t *testing.T) {
	_, _, oldSess, est, pending, hits, release := inflightRotation(t)
	assert.False(t, oldSess.IsClosed(), "在途请求没结束，旧会话保留")

	_, err := io.WriteString(pending, "POST /llm/anth/v1/messages HTTP/1.1\r\nHost: 127.0.0.1:7811\r\nX-Api-Key: oryn-ph-sid1\r\nContent-Length: 0\r\n\r\n")
	require.NoError(t, err)
	late, err := http.ReadResponse(bufio.NewReader(pending), nil)
	require.NoError(t, err)
	_ = late.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, late.StatusCode, "轮换后才到的请求被拒")
	assert.True(t, late.Close, "拒绝后关闭连接，客户端在新连接上重试")
	assert.EqualValues(t, 1, hits.Load(), "轮换后才到的请求不转发上游")

	close(release)
	resp, err := http.ReadResponse(bufio.NewReader(est), nil)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "在途的应答不被换令牌打断")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "first,last", string(body))
	require.Eventually(t, oldSess.IsClosed, 10*time.Second, 20*time.Millisecond, "在途请求结束后关闭旧会话")
}

// 退役中的 link 不躲过 Kick（越权、删除）：在途请求还没结束也立即关闭。
func TestKickClosesDrainingLink(t *testing.T) {
	h, orbID, oldSess, _, _, _, _ := inflightRotation(t)
	require.False(t, oldSess.IsClosed())
	h.svc.Kick(orbID, "test")
	require.Eventually(t, oldSess.IsClosed, 10*time.Second, 20*time.Millisecond)
}
