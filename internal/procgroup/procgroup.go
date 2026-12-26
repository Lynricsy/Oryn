// Package procgroup 把「子进程连同它派生的整棵进程树」的启动与收尾抽成可移植的几个函数：
// Unix 上是进程组（Setpgid + kill(-pgid, sig)），Windows 上是新进程组 + 按父子关系结束整棵进程树。
//
// 调用约定：Start 之前对 *exec.Cmd 调 Set；之后用 cmd.Process.Pid（即进程组长）调其它函数，但只能在它被 Wait 之前——
// 之后 pid 可能已经分给别的进程。Wait 之后还要收拾后代的，启动后立刻 Open、之后用 Group；可能与 Wait 同时发生的用 KillProcess。
package procgroup

import "os"

// KillProcess 结束 p 及其全部后代；p 已经被 Wait 时，在 Windows 上什么也不做。
func KillProcess(p *os.Process) error {
	g := Open(p)
	defer g.Close()
	return g.Kill()
}
