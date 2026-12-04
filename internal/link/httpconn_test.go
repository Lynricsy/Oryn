package link

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 控制面（http.Transport 经 Session.Open）读了一点应答就放弃：服务端（http.Server 经 NewHTTPServerConn）的写立即失败，
// 而不是等流控窗口写满后的写超时（这里给 1 分钟）。M39 S3 遗留：放弃导出后 orbd 的单飞锁挂到写超时、期间回 409 busy。
func TestHTTPServerConnAbandon(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a, b := net.Pipe()
	srvCh := make(chan *Session, 1)
	go func() {
		s, err := NewConnSession(b, false)
		if err == nil {
			srvCh <- s
		}
	}()
	cli, err := NewConnSession(a, true)
	require.NoError(t, err)
	srv := <-srvCh
	defer cli.Close()
	defer srv.Close()

	ln := NewStreamListener("test")
	defer ln.Close()
	go func() {
		for {
			st, err := srv.AcceptStream(ctx)
			if err != nil {
				return
			}
			ln.Push(NewHTTPServerConn(st, time.Minute))
		}
	}()
	writeErr := make(chan error, 1)
	hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		buf := make([]byte, 32<<10)
		for range 1 << 10 { // 32 MiB：远超 yamux 的流控窗口
			if _, err := w.Write(buf); err != nil {
				writeErr <- err
				return
			}
		}
		writeErr <- nil
	})}
	go func() { _ = hs.Serve(ln) }()
	defer hs.Close()

	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return cli.Open(ctx, StreamHeader{T: StreamFS})
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://orbd/big", nil)
	require.NoError(t, err)
	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	_, err = io.ReadFull(resp.Body, make([]byte, 64<<10))
	require.NoError(t, err)
	abandoned := time.Now()
	require.NoError(t, resp.Body.Close())

	select {
	case err := <-writeErr:
		require.Error(t, err, "放弃后服务端的写必须失败")
		assert.Less(t, time.Since(abandoned), 5*time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("服务端的写在对端关流后仍然挂着")
	}
}
