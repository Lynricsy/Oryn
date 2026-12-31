package payments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// linkServer 的启停由 Service.mu 串行化。监督协程只拿自己的锁，stop 可以同步等它回收端口。
type linkServer struct {
	url string
	// onChange 在进入或离开 running 时异步调用（调用方可能持着 Service.mu）：只有自己的子进程就绪时才把路由交给 Bots。
	onChange func()
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.Mutex
	state    apigen.PaymentsLinkServer
}

func (p *linkServer) status() apigen.PaymentsLinkServer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *linkServer) running() bool {
	return p.status().State == apigen.PaymentsLinkServerRunning
}

func (p *linkServer) set(state apigen.PaymentsLinkServerState, message *string) {
	p.mu.Lock()
	was := p.state.State == apigen.PaymentsLinkServerRunning
	p.state = apigen.PaymentsLinkServer{State: state, URL: &p.url, Error: message}
	p.mu.Unlock()
	if was != (state == apigen.PaymentsLinkServerRunning) && p.onChange != nil {
		go p.onChange()
	}
}

func (p *linkServer) stop() {
	if p.cancel != nil {
		p.cancel()
		<-p.done
		p.cancel = nil
	}
	p.set(apigen.PaymentsLinkServerStopped, nil)
}

func (p *linkServer) start(ctx context.Context, b *binary, port int) {
	if p.cancel != nil {
		return
	}
	ctx, p.cancel = context.WithCancel(ctx)
	p.done = make(chan struct{})
	p.set(apigen.PaymentsLinkServerStarting, nil)
	go func() {
		defer close(p.done)
		delay := time.Second
		for ctx.Err() == nil {
			stable, err := p.run(ctx, b, port)
			if ctx.Err() != nil {
				return
			}
			p.set(apigen.PaymentsLinkServerFailed, new(err.Error()))
			if stable {
				delay = time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
				delay = min(2*delay, time.Minute)
				p.set(apigen.PaymentsLinkServerStarting, nil)
			}
		}
	}()
}

func (p *linkServer) run(ctx context.Context, b *binary, port int) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := b.command(ctx, b.path, "serve", "--port", strconv.Itoa(port))
	out := tail{limit: 4096}
	// 端口被别的进程占着时，探测会连到那个进程：只有自己的子进程报告监听成功之后才探测。
	listening := &readyLine{w: &out, marker: []byte("listening on " + p.url)}
	cmd.Stdout, cmd.Stderr = listening, listening
	wait, err := childproc.StartKeepDescendants(cmd)
	if err != nil {
		return false, err
	}
	probe, endProbe := context.WithTimeout(ctx, 30*time.Second)
	defer endProbe()
	var ready time.Time
	lastErr := errors.New("link-cli serve 没有报告监听成功")
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for ready.IsZero() {
		select {
		case err = <-wait:
			return false, fmt.Errorf("link-cli serve 提前退出（%v）：%s", err, out.buf)
		case <-probe.Done():
			cancel()
			<-wait
			return false, fmt.Errorf("Link MCP 未就绪（%v）：%s", lastErr, out.buf)
		case <-tick.C:
			if !listening.seen.Load() {
				continue
			}
			// 复用 Streamable HTTP 客户端，完成 initialize 和只读的 tools/list。
			attempt, stop := context.WithTimeout(probe, 2*time.Second)
			_, lastErr = mcpprobe.ListTools(attempt, nil, p.url, nil)
			stop()
			if lastErr == nil {
				ready = time.Now()
			}
		}
	}
	tick.Stop()
	endProbe()
	p.set(apigen.PaymentsLinkServerRunning, nil)
	err = <-wait
	if err == nil {
		err = errors.New("link-cli serve 意外退出")
	}
	return time.Since(ready) >= 5*time.Minute, errors.New(out.reason(err))
}

// readyLine 把输出转给 w，并记下是否出现过 marker（可能跨越两次 Write）。exec 对同一个 Stdout / Stderr 只用一个协程写。
type readyLine struct {
	w      *tail
	marker []byte
	carry  []byte
	seen   atomic.Bool
}

func (r *readyLine) Write(b []byte) (int, error) {
	r.w.Write(b)
	if !r.seen.Load() {
		r.carry = append(r.carry, b...)
		if bytes.Contains(r.carry, r.marker) {
			r.seen.Store(true)
			r.carry = nil
		} else if k := len(r.marker) - 1; len(r.carry) > k {
			r.carry = append(r.carry[:0], r.carry[len(r.carry)-k:]...)
		}
	}
	return len(b), nil
}
