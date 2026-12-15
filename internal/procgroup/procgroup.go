// Package procgroup 把「子进程连同它派生的整棵进程树」的启动与收尾抽成可移植的几个函数：
// Unix 上是进程组（Setpgid + kill(-pgid, sig)），Windows 上是新进程组 + 按父子关系结束整棵进程树。
//
// 调用约定：Start 之前对 *exec.Cmd 调 Set；之后用 cmd.Process.Pid（即进程组长）调其它函数。
package procgroup
