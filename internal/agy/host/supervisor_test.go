package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// echoReady 是测试的 ready 回调：发一行 hello，要读回 got hello（替身的 acp 父进程逐行回显）。
func echoReady(calls *atomic.Int32) func(ctx context.Context, p *Proc) error {
	return func(ctx context.Context, p *Proc) error {
		calls.Add(1)
		got := make(chan error, 1)
		go func() {
			if _, err := io.WriteString(p.Stdin, "hello\n"); err != nil {
				got <- err
				return
			}
			line, err := bufio.NewReader(p.Stdout).ReadString('\n')
			if err != nil {
				got <- err
				return
			}
			if line != "got hello\n" {
				got <- fmt.Errorf("握手回应 %q", line)
				return
			}
			got <- nil
		}()
		select {
		case err := <-got:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func fastSupervisor(h *Host, ready func(context.Context, *Proc) error) *Supervisor {
	s := h.Supervisor(ready)
	s.base, s.max, s.readyTimeout = 50*time.Millisecond, 400*time.Millisecond, 5*time.Second
	return s
}

// 按需启动一次：并发的 Get 拿到同一个进程，ready 只调一次；父进程带着规定的参数启动，stderr 进 LogTail。
func TestSupervisorStartsOnceOnDemand(t *testing.T) {
	bin, dir := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	var readies atomic.Int32
	s := fastSupervisor(h, echoReady(&readies))
	t.Cleanup(s.Close)
	assert.Nil(t, s.Current(), "没调用 Get 之前不启动")

	var wg sync.WaitGroup
	procs := make([]*Proc, 8)
	for i := range procs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := s.Get(context.Background())
			assert.NoError(t, err)
			procs[i] = p
		}()
	}
	wg.Wait()
	for _, p := range procs {
		assert.Same(t, procs[0], p)
	}
	assert.EqualValues(t, 1, readies.Load())
	assert.Len(t, lines(t, filepath.Join(dir, "starts")), 1)
	assert.Contains(t, lines(t, filepath.Join(dir, "calls")),
		"acp_--process-per-session_--disable-telemetry_--gemini-dir_"+h.GeminiDir()+"_--log-file_"+h.acpLog())
	eventually(t, 2*time.Second, func() bool {
		return strings.Contains(h.LogTail(), fmt.Sprintf("boot %d", procs[0].Pid()))
	}, "stderr 进 LogTail")
}

// 启动失败按指数退避：退避期间 Get 等待（ctx 先到期则报退避），失败次数越多间隔越长；恢复后成功启动并清零。
func TestSupervisorBackoff(t *testing.T) {
	bin, dir := newFakeAgy(t, "crash")
	h := testHost(t, bin, Options{})
	var readies atomic.Int32
	s := fastSupervisor(h, echoReady(&readies))
	t.Cleanup(s.Close)

	// failOnce 让 Get 失败一次，返回排定的退避时长的上下界（失败时刻只知道落在这次调用之内）。
	failOnce := func() (lo, hi time.Duration) {
		start := time.Now()
		_, err := s.Get(context.Background())
		end := time.Now()
		require.Error(t, err, "进程一启动就退出，握手失败")
		assert.Contains(t, err.Error(), "握手失败")
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.retryAt.Sub(end), s.retryAt.Sub(start)
	}
	lo, hi := failOnce()
	assert.LessOrEqual(t, lo, s.base, "第一次失败退避 base")
	assert.GreaterOrEqual(t, hi, s.base)

	// 退避期调到远处再核对，免得慢机器上它自己先过了
	setRetry := func(at time.Time) {
		s.mu.Lock()
		s.retryAt = at
		s.mu.Unlock()
	}
	setRetry(time.Now().Add(time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	_, err := s.Get(ctx)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "退避")
	assert.Len(t, lines(t, filepath.Join(dir, "starts")), 1, "退避期间不再启动")

	retryAt := time.Now().Add(100 * time.Millisecond)
	setRetry(retryAt)
	lo, _ = failOnce()
	assert.False(t, time.Now().Before(retryAt), "Get 等到退避期满才重启")
	s.mu.Lock()
	failures, second := s.failures, s.retryAt.Sub(retryAt)
	s.mu.Unlock()
	assert.Equal(t, 2, failures)
	assert.LessOrEqual(t, lo, 2*s.base, "第二次失败退避翻倍")
	assert.GreaterOrEqual(t, second, 2*s.base, "第二次失败晚于上一次退避到期，从那时起至少再等两倍")

	setMode(t, dir, "")
	p, err := s.Get(context.Background())
	require.NoError(t, err, "恢复后等退避期满成功启动")
	assert.NotNil(t, p)
	s.mu.Lock()
	assert.Equal(t, 2, s.failures, "成功启动不立即清零：稳定运行够久后的意外退出才清零")
	s.mu.Unlock()
	assert.Len(t, lines(t, filepath.Join(dir, "starts")), 3)
}

// 握手成功后进程意外退出：计一次失败、退避后由下一次 Get 重启；Restart 是主动的，不退避。
func TestSupervisorRestartsAfterUnexpectedExit(t *testing.T) {
	bin, dir := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	var readies atomic.Int32
	s := fastSupervisor(h, echoReady(&readies))
	t.Cleanup(s.Close)

	p1, err := s.Get(context.Background())
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(p1.Pid(), syscall.SIGKILL))
	<-p1.Done()
	eventually(t, time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.failures == 1
	}, "意外退出计一次失败")
	p2, err := s.Get(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, p1.Pid(), p2.Pid())

	s.Restart()
	<-p2.Done()
	s.mu.Lock()
	assert.Equal(t, 0, s.failures, "Restart 清零退避")
	assert.True(t, s.retryAt.IsZero(), "Restart 之后立即可启动")
	s.mu.Unlock()
	p3, err := s.Get(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, p2.Pid(), p3.Pid())
	assert.EqualValues(t, 3, readies.Load())
	assert.Len(t, lines(t, filepath.Join(dir, "starts")), 3)

	s.Close()
	<-p3.Done()
	_, err = s.Get(context.Background())
	assert.ErrorIs(t, err, ErrSupervisorClosed)
}

// 空闲回收：有 Touch 时不回收；停止 Touch 满 idle 后进程被结束，且不计失败；下一次 Get 重新启动。
func TestSupervisorIdleRecycle(t *testing.T) {
	bin, _ := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	var readies atomic.Int32
	s := fastSupervisor(h, echoReady(&readies))
	s.idle = 150 * time.Millisecond
	t.Cleanup(s.Close)

	p, err := s.Get(context.Background())
	require.NoError(t, err)
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		s.Touch()
		time.Sleep(30 * time.Millisecond)
	}
	select {
	case <-p.Done():
		t.Fatal("有活动时不该回收")
	default:
	}
	select {
	case <-p.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("空闲满 idle 后应回收")
	}
	assert.Nil(t, s.Current())
	time.Sleep(20 * time.Millisecond)
	s.mu.Lock()
	assert.Equal(t, 0, s.failures, "空闲回收不算失败")
	s.mu.Unlock()
	p2, err := s.Get(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, p.Pid(), p2.Pid())
}

// ready 回调返回错误时进程被清理掉，不留僵尸也不留作当前进程。
func TestSupervisorReadyErrorKillsProcess(t *testing.T) {
	bin, _ := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	var started *Proc
	s := fastSupervisor(h, func(ctx context.Context, p *Proc) error {
		started = p
		return errors.New("initialize 失败")
	})
	t.Cleanup(s.Close)
	_, err := s.Get(context.Background())
	require.ErrorContains(t, err, "initialize 失败")
	select {
	case <-started.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("握手失败的进程应被杀掉")
	}
	assert.Nil(t, s.Current())
}
