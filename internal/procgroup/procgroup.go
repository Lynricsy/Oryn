// Package procgroup 把「子进程连同它派生的整棵进程树」的启动与收尾抽成可移植的几个函数：
// Unix 上是进程组（Setpgid + kill(-pgid, sig)），Windows 上是新进程组 + 按父子关系结束整棵进程树。
//
// 需要收尾后代时用 Start 和 Group.Wait；取消和主动停止也要用同一个 Group。
// 直接按 pid 发信号仅限能保证组长还没被回收的场合。
package procgroup

import (
	"os"
	"os/exec"
	"sync"
)

// RunKeepDescendants 启动并等待命令。取消时强停整组，命令自行退出则保留后台进程。
func RunKeepDescendants(cmd *exec.Cmd) error {
	g, err := Start(cmd)
	if err != nil {
		return err
	}
	return g.WaitKeepDescendants(cmd)
}

// WaitKeepDescendants 与 Wait 一样在排空期间允许取消整个组，但组长自行退出
// （包括非零退出）不清理后代。超过 WaitDelay 还没读完输出时按 os/exec 语义报错。
func (g *Group) WaitKeepDescendants(cmd *exec.Cmd) error {
	if err := g.waitCommand(cmd, false); err != nil {
		return err
	}
	return g.DrainError()
}

// DrainError 在等待结束后报告输出是否因 WaitDelay 到期而被截断。
// 默认 Wait 只报告进程和复制错误；需要完整结果的调用方应另外检查此错误。
func (g *Group) DrainError() error { return g.drainErr }

// Start 启动独立进程组。成功后只用返回的 Group.Wait 或 WaitKeepDescendants 等待命令。
// 非文件输出由组接管；调用方自建管道时传入读端和完成通知，启动失败仍由调用方关闭。
func Start(cmd *exec.Cmd, pipes ...*Pipe) (*Group, error) {
	Set(cmd)
	var err error
	own := len(pipes) == 0
	if own {
		pipes, err = capture(cmd)
	}
	// os/exec 赋值 Process 后才启动取消回调，但回调可能先于 Start 返回。
	// 谁先到谁取得组引用，不能在两者之间漏掉取消。
	open := sync.OnceValue(func() *Group {
		g := Open(cmd.Process)
		g.pipes = pipes
		g.stop = make(chan struct{})
		return g
	})
	if cmd.Cancel != nil {
		cmd.Cancel = func() error { return open().Kill() }
	}
	if err == nil {
		err = cmd.Start()
	}
	if own {
		for _, p := range pipes {
			_ = p.writer.Close()
			if err != nil {
				<-p.Done
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return open(), nil
}

// KillProcess 结束 p 及其全部后代；p 已经被 Wait 时，在 Windows 上什么也不做。
func KillProcess(p *os.Process) error {
	g := Open(p)
	defer g.Close()
	return g.Kill()
}
