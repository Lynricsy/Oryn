//go:build linux || darwin

package procgroup

import (
	"os"
	"os/exec"
	"syscall"
)

// Wait 是组长唯一的回收者。先只观察退出，借未回收的组长保留组号，
// 清掉仍持有管道等资源的后代，封住并发停止入口，最后才让 os/exec 回收。
func (g *Group) Wait(cmd *exec.Cmd) error {
	return g.waitCommand(cmd, true)
}

func (g *Group) waitCommand(cmd *exec.Cmd, cleanup bool) error {
	return g.wait(cmd, cleanup, waitForExit)
}

func (g *Group) wait(cmd *exec.Cmd, cleanup bool, observe func(int) error) error {
	if cmd.ProcessState != nil {
		return os.ErrProcessDone
	}
	err := observe(g.pid)
	for err == syscall.EINTR {
		err = observe(g.pid)
	}
	if err == nil {
		g.drain(cmd.WaitDelay, cleanup)
	}
	// ECHILD 表示已经不拥有该子进程，不能再按组号操作。其余监听失败
	// 在仍拥有组长时终止任务并报告错误，避免无人收尾或取消后一直挂住。
	if err != syscall.ECHILD && (err != nil || cleanup) {
		_ = g.Kill()
	}
	g.Close()
	pipeErr := g.finishPipes()
	werr := cmd.Wait()
	if err != nil {
		return os.NewSyscallError("observe group leader", err)
	}
	if werr != nil {
		return werr
	}
	return pipeErr
}
