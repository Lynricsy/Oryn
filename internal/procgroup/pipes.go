package procgroup

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
	"time"
)

// Pipe 是由调用方读取的输出管道。读者结束时关闭 Done，Wait 负责关闭读端。
type Pipe struct {
	Reader *os.File
	Done   chan struct{}
	writer *os.File
	err    error
}

type output struct {
	pipes []*Pipe
	stop  chan struct{}
}

// 持 Group.mu 调用。不把后续 SIGKILL 挡在第一次 SIGTERM 之后。
func (g *Group) interruptDrain() {
	if g.stop != nil {
		select {
		case <-g.stop:
		default:
			close(g.stop)
		}
	}
}

// capture 接管非文件输出，避免 os/exec 在回收组长之后才等待复制结束。
// 相同的 stdout、stderr 共用一根管道，保持日志顺序，不并发写同一个 writer。
func capture(cmd *exec.Cmd) (pipes []*Pipe, err error) {
	combined := cmd.Stdout != nil && reflect.ValueOf(cmd.Stdout).Comparable() && cmd.Stdout == cmd.Stderr
	for _, dst := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		if dst == &cmd.Stderr && combined {
			cmd.Stderr = cmd.Stdout
			break
		}
		if _, file := (*dst).(*os.File); *dst == nil || file {
			continue
		}
		r, w, err := os.Pipe()
		if err != nil {
			return pipes, err
		}
		p := &Pipe{Reader: r, Done: make(chan struct{}), writer: w}
		pipes = append(pipes, p)
		go func(out io.Writer) {
			defer close(p.Done)
			defer r.Close()
			_, p.err = io.Copy(out, r)
		}(*dst)
		*dst = w
	}
	return pipes, nil
}

// 两路并行读，共用一个期限；两路都已结束时无需定时器。主动停止时跳过等待。
func (g *Group) drain(delay time.Duration) {
	var deadline <-chan time.Time
	for _, p := range g.pipes {
		select {
		case <-p.Done:
			continue
		default:
		}
		if delay <= 0 {
			return
		}
		if deadline == nil {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			deadline = timer.C
		}
		select {
		case <-p.Done:
		case <-deadline:
			return
		case <-g.stop:
			return
		}
	}
}

// 清理进程组后，脱离组的后代仍可能持有写端。截断未读完的管道，等读者
// 停止后调用方才能取用缓冲区。只忽略主动关闭读端引起的错误。
func (g *Group) finishPipes() error {
	var first error
	for _, p := range g.pipes {
		_ = p.Reader.Close()
		<-p.Done
		var pathErr *os.PathError
		if first == nil && !(errors.As(p.err, &pathErr) && pathErr.Op == "read" && errors.Is(p.err, os.ErrClosed)) {
			first = p.err
		}
	}
	return first
}
