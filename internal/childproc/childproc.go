// Package childproc 启动「父进程死亡即被内核杀掉」的子进程：父进程被 SIGKILL 或崩溃、来不及走停止流程时，
// 子进程不会被 PID 1 收养留在原地。
package childproc

import (
	"os/exec"
	"runtime"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// Start 启动 cmd，并让它在启动它的进程死亡时收到 SIGKILL（Linux 的 Pdeathsig；其它平台无此能力，只是启动）。
// cmd.SysProcAttr 为 nil 时新建一个，已有的属性（Setpgid 等）保留。
//
// Pdeathsig 跟随的是创建子进程的 OS 线程而不是进程：Start 与 Wait 在同一个锁定且不解锁的 goroutine 里，
// 子进程退出前这个线程不会结束（goroutine 返回时被锁定的线程随之退出）。返回的通道在 cmd.Wait 返回后
// 收到它的结果（缓冲 1，没人读也不阻塞）；调用方不得再自己调用 cmd.Wait。
func Start(cmd *exec.Cmd) (<-chan error, error) {
	_, waited, err := start(cmd, nil, nil, nil)
	return waited, err
}

// StartGroup 同 Start，但组长退出时一并结束后代。可选的 restrict 在创建子进程的
// OS 线程上执行，限制只传给这个子进程；失败时不启动。
func StartGroup(cmd *exec.Cmd, restrict func() error, pipes ...*procgroup.Pipe) (*procgroup.Group, <-chan error, error) {
	return start(cmd, restrict, (*procgroup.Group).Wait, pipes)
}

// StartKeepDescendants 同 Start，取消时结束整组，命令自行退出则保留后台进程。
func StartKeepDescendants(cmd *exec.Cmd) (<-chan error, error) {
	_, waited, err := start(cmd, nil, (*procgroup.Group).WaitKeepDescendants, nil)
	return waited, err
}

func start(cmd *exec.Cmd, restrict func() error, waitGroup func(*procgroup.Group, *exec.Cmd) error, pipes []*procgroup.Pipe) (*procgroup.Group, <-chan error, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	setPdeathsig(cmd.SysProcAttr)
	var group *procgroup.Group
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
		var err error
		if waitGroup != nil {
			group, err = procgroup.Start(cmd, pipes...)
		} else {
			err = cmd.Start()
		}
		started <- err
		if err != nil {
			return
		}
		if waitGroup != nil {
			waited <- waitGroup(group, cmd)
		} else {
			waited <- cmd.Wait()
		}
	}()
	if err := <-started; err != nil {
		return nil, nil, err
	}
	return group, waited, nil
}
