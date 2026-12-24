package orbdrt

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StartKeeper 从旧 orbd 的子进程里调用：沿父进程找到旧 orbd，以它的启动环境另起一个 Keeper 模式的 orbd 后立即返回。
func StartKeeper() error {
	pid := os.Getppid()
	for ; ; pid = parentOf(pid) {
		if pid <= 1 {
			return errors.New("not started by orbd")
		}
		if comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); strings.TrimSpace(string(comm)) == "orbd" {
			break
		}
	}
	environ, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(filepath.Dir(self), "keeper.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(self, "run")
	for kv := range bytes.SplitSeq(environ, []byte{0}) {
		if len(kv) > 0 {
			cmd.Env = append(cmd.Env, string(kv))
		}
	}
	cmd.Env = append(cmd.Env, keeperEnv+"="+strconv.Itoa(pid))
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

// KeeperTakeOver 在 Keeper 连控制面之前暂停旧 orbd。先等一下，让它把启动命令的结果答复完。
func KeeperTakeOver() {
	time.Sleep(time.Second)
	if pid, err := strconv.Atoi(os.Getenv(keeperEnv)); err == nil && pid > 1 {
		_ = syscall.Kill(pid, syscall.SIGSTOP)
	}
}

func parentOf(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	f := bytes.Fields(b[bytes.LastIndexByte(b, ')')+1:])
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(string(f[1]))
	return ppid
}
