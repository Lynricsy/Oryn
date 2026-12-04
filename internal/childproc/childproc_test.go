//go:build linux

package childproc

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// 子进程模式：用 Start 起一个 sleep，打印它的 pid 后一直等着被杀。
func TestMain(m *testing.M) {
	if os.Getenv("CHILDPROC_HELPER") == "1" {
		cmd := exec.Command("sleep", "1000")
		waited, err := Start(cmd)
		if err != nil {
			os.Exit(2)
		}
		// 让调度器跑一阵别的 goroutine：Pdeathsig 绑在 Start 所在的线程上，这个线程必须一直活着。
		done := make(chan struct{})
		go func() { time.Sleep(10 * time.Millisecond); close(done) }()
		<-done
		_, _ = os.Stdout.WriteString(strconv.Itoa(cmd.Process.Pid) + "\n")
		<-waited
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// 父进程被 SIGKILL 时，它用 Start 起的子进程随之被内核杀掉，不会被 PID 1 收养留在原地。
func TestStartKillsChildWhenParentDies(t *testing.T) {
	helper := exec.Command(os.Args[0], "-test.run=^$")
	helper.Env = append(os.Environ(), "CHILDPROC_HELPER=1")
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("读 helper 输出: %v", err)
	}
	pid, err := strconv.Atoi(line[:len(line)-1])
	if err != nil || pid <= 0 {
		t.Fatalf("helper 输出的 pid 无效: %q", line)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("sleep 子进程 %d 未在运行: %v", pid, err)
	}
	_ = helper.Process.Kill()
	_ = helper.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		// 孤儿被收养后若仍是僵尸也算已死：看 /proc 状态。
		if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil && zombie(b) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("父进程死亡 5s 后子进程 %d 仍在运行", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// zombie 判断 /proc/<pid>/stat 的状态字段是否为 Z。
func zombie(stat []byte) bool {
	for i := len(stat) - 1; i > 0; i-- {
		if stat[i] == ')' && i+2 < len(stat) {
			return stat[i+2] == 'Z'
		}
	}
	return false
}
