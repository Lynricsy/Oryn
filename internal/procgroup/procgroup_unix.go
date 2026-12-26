//go:build unix

package procgroup

import (
	"os"
	"os/exec"
	"syscall"
)

// Set 让 cmd 在自己的进程组里启动（Start 之前调用），以便之后整组发信号。
func Set(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// Group 是一个已经启动的进程和它的后代，在 Unix 上就是以它为组长的进程组。
type Group struct{ pid int }

// Open 在进程启动之后立刻调用；用完要 Close。
func Open(p *os.Process) *Group { return &Group{pid: p.Pid} }

// Kill 向整个进程组发 SIGKILL；组长自己已经退出时结束组里留下的后代。
func (g *Group) Kill() error { return Kill(g.pid) }

// Close 在 Unix 上是空操作。
func (g *Group) Close() {}

// Kill 向以 pid 为组长的进程组发 SIGKILL。
func Kill(pid int) error { return syscall.Kill(-pid, syscall.SIGKILL) }

// Terminate 向以 pid 为组长的进程组发 SIGTERM。
func Terminate(pid int) error { return syscall.Kill(-pid, syscall.SIGTERM) }

// TerminateOne 只向 pid 本身发 SIGTERM（让它自己收尾子进程）。
func TerminateOne(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// Suspend 暂停整个进程组（SIGSTOP）。
func Suspend(pid int) error { return syscall.Kill(-pid, syscall.SIGSTOP) }

// Resume 恢复被 Suspend 暂停的进程组（SIGCONT）。
func Resume(pid int) error { return syscall.Kill(-pid, syscall.SIGCONT) }

// Alive 报告 pid 是否仍存在（kill(pid, 0)）。
func Alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// KillChildrenOnExit 在 Unix 上是空操作：父进程退出时子进程靠各自的收尾路径（stdin EOF、Pdeathsig 等）结束。
func KillChildrenOnExit() error { return nil }
