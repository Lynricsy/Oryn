package orbsock

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sockPath 返回测试用的控制口：Unix 上是临时 HOME 下的 orbd.sock；Windows 上 orbd 只有 runner 形态，用按临时 HOME
// 区分的命名管道。
func sockPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return RunnerPath(t.TempDir())
	}
	return Path(t.TempDir())
}

func serve(t *testing.T, path string, h Handler) {
	t.Helper()
	ln, err := Listen(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Serve(ctx, ln, h) }()
	t.Cleanup(func() { cancel(); <-done })
}

// 活着的监听者不能被抢占（两种平台都适用；Unix 上残留 socket 文件的替换见 orbsock_unix_test.go）。
func TestListenLiveNotReplaced(t *testing.T) {
	path := sockPath(t)
	ln, err := Listen(path)
	require.NoError(t, err)
	defer ln.Close()
	_, err = Listen(path)
	assert.Error(t, err, "live listener must not be replaced")
}

func TestCallStreamsLogsThenResultOrError(t *testing.T) {
	path := sockPath(t)
	serve(t, path, func(_ context.Context, method string, params json.RawMessage, out *Responder) (any, error) {
		switch method {
		case "echo":
			out.Log(StreamStdout, "a\n")
			out.Log(StreamStderr, "b\n")
			return json.RawMessage(params), nil
		case "busy":
			out.Log(StreamSystem, "x")
			return nil, Errorf(CodeBusy, "in progress")
		default:
			return nil, errors.New("plain")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var logs []string
	raw, err := Call(ctx, path, "echo", map[string]int{"n": 1}, func(s, d string) { logs = append(logs, s+":"+d) })
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":1}`, string(raw))
	assert.Equal(t, []string{"stdout:a\n", "stderr:b\n"}, logs)

	_, err = Call(ctx, path, "busy", nil, nil)
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, CodeBusy, e.Code)

	_, err = Call(ctx, path, "other", nil, nil)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, CodeInternal, e.Code)
}

// 调用方断开连接时取消处理器的 ctx（手动重跑随 Ctrl-C 停止）。
func TestDisconnectCancelsHandler(t *testing.T) {
	path := sockPath(t)
	canceled := make(chan struct{})
	serve(t, path, func(ctx context.Context, _ string, _ json.RawMessage, _ *Responder) (any, error) {
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := Call(ctx, path, "wait", nil, nil); errc <- err }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("handler ctx not canceled after client disconnect")
	}
	assert.ErrorIs(t, <-errc, context.Canceled)
}

// OD3：客户端连上后只写半行就停住，服务端 ctx 结束时 Serve 仍须返回（关闭该连接）。
func TestServeReturnsWithIdleClient(t *testing.T) {
	path := sockPath(t)
	ln, err := Listen(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Serve(ctx, ln, func(context.Context, string, json.RawMessage, *Responder) (any, error) { return nil, nil })
	}()
	c, err := dial(context.Background(), path)
	require.NoError(t, err)
	defer c.Close()
	_, err = c.Write([]byte(`{"method":"setup.st`))
	require.NoError(t, err)
	// 等服务端确实接受了该连接（读到数据之前它阻塞在 readLine）：再发一个完整请求到另一条连接并得到应答。
	cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer ccancel()
	_, err = Call(cctx, path, "ping", nil, nil)
	require.NoError(t, err)

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return while a client held an unfinished request")
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Read(make([]byte, 1))
	assert.Error(t, err, "服务端已关闭该连接")
}
