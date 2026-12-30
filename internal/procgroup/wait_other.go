//go:build !linux && !darwin

package procgroup

import "os/exec"

// Wait 在 Windows 上通过保留的进程句柄清理后代。其它非目标平台沿用原收尾顺序。
func (g *Group) Wait(cmd *exec.Cmd) error {
	err := cmd.Wait()
	g.drain(cmd.WaitDelay)
	_ = g.Kill()
	g.Close()
	pipeErr := g.finishPipes()
	if err != nil {
		return err
	}
	return pipeErr
}
