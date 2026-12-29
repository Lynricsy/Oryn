// Package childproc 启动「父进程死亡即被内核杀掉」的子进程：父进程被 SIGKILL 或崩溃、来不及走停止流程时，
// 子进程不会被 PID 1 收养留在原地。
package childproc

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// Start 启动 cmd，并让它在启动它的进程死亡时收到 SIGKILL（Linux 的 Pdeathsig；其它平台无此能力，只是启动）。
// cmd.SysProcAttr 为 nil 时新建一个，已有的属性（Setpgid 等）保留。
//
// Pdeathsig 跟随的是创建子进程的 OS 线程而不是进程：Start 与 Wait 在同一个锁定且不解锁的 goroutine 里，
// 子进程退出前这个线程不会结束（goroutine 返回时被锁定的线程随之退出）。返回的通道在 cmd.Wait 返回后
// 收到它的结果（缓冲 1，没人读也不阻塞）；调用方不得再自己调用 cmd.Wait。
//
// onStart 在启动成功之后、开始 Wait 之前调用：要在进程可能被回收之前取得的东西（procgroup.Open）在这里取。
func Start(cmd *exec.Cmd, onStart ...func(*os.Process)) (<-chan error, error) {
	return StartRestricted(cmd, nil, onStart...)
}

// StartRestricted 同 Start，但先在创建子进程的那个 OS 线程上调用 restrict（nil = 不调用）：它对线程加的限制只传给这个
// 子进程，线程不再给别的 goroutine 用。restrict 失败时不启动。
func StartRestricted(cmd *exec.Cmd, restrict func() error, onStart ...func(*os.Process)) (<-chan error, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	setPdeathsig(cmd.SysProcAttr)
	started := make(chan error, 1)
	waited := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if restrict != nil {
			if err := restrict(); err != nil {
				started <- err
				return
			}
		}
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		for _, f := range onStart {
			f(cmd.Process)
		}
		started <- nil
		waited <- cmd.Wait()
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return waited, nil
}
