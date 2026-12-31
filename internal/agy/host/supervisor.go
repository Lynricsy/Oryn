package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 监督（计划第 1 节）：一个长驻的 `agy acp --process-per-session` 父进程，会话是它的 worker。按需启动，ready 回调
// （上层的 ACP initialize 握手）60 s 内不成功就算启动失败；意外退出与启动失败之后按 1 s、2 s … 60 s 指数退避，
// 退避期间 Get 等到期再启动；空闲 30 分钟主动回收（长驻进程会握着过期的内存令牌）。

const (
	// readyTimeout 是 ready 回调（ACP 握手）的期限。
	readyTimeout = 60 * time.Second
	// idleRecycle 是父进程空闲多久主动回收。
	idleRecycle = 30 * time.Minute
	// backoffBase / backoffMax 是重启退避的起点与上限；进程稳定运行超过 backoffMax 后退避清零。
	backoffBase = time.Second
	backoffMax  = 60 * time.Second
)

// ErrSupervisorClosed 表示监督器已关闭。
var ErrSupervisorClosed = errors.New("antigravity: agy 监督器已关闭")

// Proc 是一个运行中的 agy 进程。Stdin / Stdout 是它的标准输入输出（Stdout 读到 EOF 时自动关闭）。
type Proc struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser

	pid   int
	group *procgroup.Group
	done  chan struct{}
	err   error
	// planned 为真表示是我们主动结束的（回收、重启、关闭、启动失败后的清理），不计入退避。
	planned atomic.Bool
}

// Pid 返回进程号（进程组号相同）。
func (p *Proc) Pid() int { return p.pid }

// Done 在进程退出后关闭。
func (p *Proc) Done() <-chan struct{} { return p.done }

// Err 返回进程的退出结果；Done 关闭之前为 nil。
func (p *Proc) Err() error {
	select {
	case <-p.done:
		return p.err
	default:
		return nil
	}
}

// Kill 以 SIGKILL 结束整个进程组（含 worker）；已退出时什么也不做。
func (p *Proc) Kill() {
	p.planned.Store(true)
	_ = p.group.Kill()
}

func (p *Proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// eofCloser 在读到 EOF 时关闭底层文件，读的一方不必记得 Close。
type eofCloser struct{ f *os.File }

func (e eofCloser) Read(b []byte) (int, error) {
	n, err := e.f.Read(b)
	if errors.Is(err, io.EOF) {
		_ = e.f.Close()
	}
	return n, err
}

func (e eofCloser) Close() error {
	if err := e.f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

// startProc 以沙箱启动 `bin args…`，stdin / stdout 是自建的管道（不经 exec 的拷贝协程，进程退出后剩余数据仍读得到），
// stderr 进 LogTail。进程不随任何请求的 ctx 结束，只由 Kill 或它自己退出。
func (h *Host) startProc(bin string, args ...string) (*Proc, error) {
	cmd, err := h.command(context.Background(), bin, args...)
	if err != nil {
		return nil, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, h.stderr
	group, waited, err := childproc.StartGroup(cmd, nil)
	// 子进程那一端在父进程里关掉：子进程退出后读端才能读到 EOF
	_ = inR.Close()
	_ = outW.Close()
	if err != nil {
		_ = inW.Close()
		_ = outR.Close()
		return nil, fmt.Errorf("antigravity: 启动 agy：%w", err)
	}
	p := &Proc{Stdin: inW, Stdout: eofCloser{outR}, pid: cmd.Process.Pid, group: group, done: make(chan struct{})}
	go func() {
		p.err = <-waited
		if p.err == nil {
			p.err = group.DrainError()
		}
		_ = inW.Close()
		close(p.done)
	}()
	return p, nil
}

// Supervisor 管长驻的 agy acp 父进程。
type Supervisor struct {
	h     *Host
	ready func(ctx context.Context, p *Proc) error

	// 以下时长默认取包级常量，测试可改。
	readyTimeout time.Duration
	idle         time.Duration
	base, max    time.Duration

	mu         sync.Mutex
	cur        *Proc
	curReady   time.Time
	starting   chan struct{}
	failures   int
	retryAt    time.Time
	lastErr    error
	lastActive time.Time
	idleTimer  *time.Timer
	closed     bool
}

// Supervisor 返回管 `agy acp --process-per-session` 父进程的监督器。ready 在每次启动后调用（上层做 ACP 握手并
// 留住连接），返回错误即启动失败；它的 ctx 带 60 s 期限。
func (h *Host) Supervisor(ready func(ctx context.Context, p *Proc) error) *Supervisor {
	return &Supervisor{h: h, ready: ready, readyTimeout: readyTimeout, idle: idleRecycle, base: backoffBase, max: backoffMax}
}

// acpArgs 是父进程的参数。
func (h *Host) acpArgs() []string {
	return []string{"acp", "--process-per-session", "--disable-telemetry", "--gemini-dir", h.GeminiDir(), "--log-file", h.acpLog()}
}

// Get 返回活着的父进程，没有就启动一个；退避期间等到期（ctx 先到则返回 ctx 的错误）。同一时刻只有一个启动，
// 其余调用方等它的结果。
func (s *Supervisor) Get(ctx context.Context) (*Proc, error) {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, ErrSupervisorClosed
		}
		if p := s.cur; p != nil && !p.exited() {
			s.lastActive = time.Now()
			s.mu.Unlock()
			return p, nil
		}
		if ch := s.starting; ch != nil {
			s.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if wait := time.Until(s.retryAt); wait > 0 {
			last := s.lastErr
			s.mu.Unlock()
			t := time.NewTimer(wait)
			select {
			case <-t.C:
				continue
			case <-ctx.Done():
				t.Stop()
				return nil, fmt.Errorf("agy 父进程在重启退避中（上次：%v）：%w", last, ctx.Err())
			}
		}
		ch := make(chan struct{})
		s.starting = ch
		s.mu.Unlock()
		p, err := s.start()
		s.mu.Lock()
		s.starting = nil
		close(ch)
		if err == nil && s.closed {
			p.Kill()
			err = ErrSupervisorClosed
		}
		if err != nil {
			if !errors.Is(err, ErrSupervisorClosed) {
				s.failed(err)
			}
			s.mu.Unlock()
			return nil, err
		}
		s.cur, s.curReady, s.lastActive = p, time.Now(), time.Now()
		s.armIdle(s.idle)
		s.mu.Unlock()
		go s.watch(p)
		return p, nil
	}
}

// start 启动并握手一个父进程；失败时清理掉它。
func (s *Supervisor) start() (*Proc, error) {
	b, err := s.h.Binary()
	if err != nil {
		return nil, err
	}
	if b.Path == "" {
		return nil, errors.New("antigravity: 还没有安装 agy")
	}
	p, err := s.h.startProc(b.Path, s.h.acpArgs()...)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.readyTimeout)
	defer cancel()
	// 握手期间进程退出时立即取消，不必等到期限
	go func() {
		select {
		case <-p.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := s.ready(ctx, p); err != nil {
		p.Kill()
		if p.exited() {
			return nil, fmt.Errorf("agy 握手失败：%w（agy 已退出：%v）", err, p.Err())
		}
		return nil, fmt.Errorf("agy 握手失败：%w", err)
	}
	if p.exited() {
		return nil, fmt.Errorf("agy 握手后立即退出：%v", p.Err())
	}
	return p, nil
}

// failed 记一次失败并排下次启动的时刻（持有 s.mu）。
func (s *Supervisor) failed(err error) {
	s.failures++
	s.lastErr = err
	s.retryAt = time.Now().Add(min(s.base<<min(s.failures-1, 16), s.max))
	s.h.log.Warn("agy 父进程启动失败或意外退出，退避后重启", "failures", s.failures, "retryAt", s.retryAt, "err", err)
}

// watch 等进程退出：意外退出计一次失败（稳定运行过 max 以上先清零退避）。
func (s *Supervisor) watch(p *Proc) {
	<-p.Done()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != p {
		return
	}
	s.cur = nil
	if p.planned.Load() {
		return
	}
	if time.Since(s.curReady) >= s.max {
		s.failures = 0
	}
	err := p.Err()
	if err == nil {
		err = errors.New("agy 父进程退出")
	}
	s.failed(err)
}

// Touch 记一次活动（有会话在用父进程），推迟空闲回收。
func (s *Supervisor) Touch() {
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
}

// armIdle 在 d 之后检查空闲（持有 s.mu）。
func (s *Supervisor) armIdle(d time.Duration) {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	s.idleTimer = time.AfterFunc(d, s.checkIdle)
}

// checkIdle 回收空闲够久的父进程，否则按剩余时间再查。
func (s *Supervisor) checkIdle() {
	s.mu.Lock()
	p := s.cur
	if p == nil || s.closed {
		s.mu.Unlock()
		return
	}
	if left := s.idle - time.Since(s.lastActive); left > 0 {
		s.armIdle(left)
		s.mu.Unlock()
		return
	}
	s.cur = nil
	s.mu.Unlock()
	s.h.log.Info("agy 父进程空闲，回收", "pid", p.pid)
	p.Kill()
}

// Current 返回活着的父进程，没有时为 nil（不启动）。
func (s *Supervisor) Current() *Proc {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil && !s.cur.exited() {
		return s.cur
	}
	return nil
}

// Restart 结束当前父进程并清零退避；下一次 Get 重新启动（登录、登出、换二进制之后用）。
func (s *Supervisor) Restart() {
	s.mu.Lock()
	p := s.cur
	s.cur, s.failures, s.retryAt, s.lastErr = nil, 0, time.Time{}, nil
	s.mu.Unlock()
	if p != nil {
		p.Kill()
	}
}

// Close 结束当前父进程；之后 Get 一律返回 ErrSupervisorClosed。
func (s *Supervisor) Close() {
	s.mu.Lock()
	s.closed = true
	p := s.cur
	s.cur = nil
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	s.mu.Unlock()
	if p != nil {
		p.Kill()
	}
}
