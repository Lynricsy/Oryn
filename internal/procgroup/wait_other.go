//go:build !linux && !darwin && !windows

package procgroup

import "os/exec"

// Wait 在其它非目标平台沿用原收尾顺序。
func (g *Group) Wait(cmd *exec.Cmd) error {
	return g.waitCommand(cmd, true)
}

func (g *Group) waitCommand(cmd *exec.Cmd, cleanup bool) error {
	err := cmd.Wait()
	g.drain(cmd.WaitDelay, cleanup)
	if cleanup {
		_ = g.Kill()
	}
	g.Close()
	pipeErr := g.finishPipes()
	if err != nil {
		return err
	}
	return pipeErr
}
