//go:build unix

package host

import (
	"errors"
	"os/exec"
	"syscall"
)

// setProcGroup 让命令自成进程组：agy 的 worker 是它的子进程，回收与取消时整组杀掉。
func setProcGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killGroup 杀掉以 pid 为组长的整个进程组；组已经不存在时不算错误。
func killGroup(pid int) error {
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
