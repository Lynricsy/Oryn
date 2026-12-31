//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 只给状态读取器一个独立进程视图。systemctl 只替代服务管理边界，不替代
// 真实文件复制、进程 fd / 映射检查、结果发布或失败处理。
func holdFixture(t *testing.T, mode string) *cutover {
	t.Helper()
	d := t.TempDir()
	for _, name := range []string{"proc", "cg/fixture", "data", "run"} {
		must(t, os.MkdirAll(filepath.Join(d, name), 0700))
	}
	must(t, os.WriteFile(d+"/data/oryn.db", []byte("before"), 0600))
	must(t, os.WriteFile(d+"/cg/cgroup.controllers", []byte("cpu io\n"), 0600))
	must(t, os.WriteFile(d+"/cg/fixture/cgroup.events", []byte("populated 0\nfrozen 0\n"), 0600))
	const manager = `#!/bin/sh
case "$1" in
stop)
    if [ "$MODE" = stop-failed ]; then exit 1; fi
    if [ "$MODE" = retry-stop-failed ] && [ -e "$STATE" ]; then exit 2; fi
    ;;
start) : >"$STATE"; exit 1 ;;
show)
    if [ "$MODE" = query-error ]; then exit 1; fi
    if [ "$MODE" = query-timeout ]; then exec /bin/sleep 30; fi
    pid=0
    if [ "$MODE" = still-alive ] || { [ "$MODE" = retry-alive ] && [ -e "$STATE" ]; }; then pid=99; fi
    printf 'LoadState=loaded\nActiveState=inactive\nMainPID=%s\nControlPID=0\nJob=\nControlGroup=/fixture\n' "$pid"
    ;;
*) exit 1;;
esac
`
	must(t, os.WriteFile(d+"/systemctl", []byte(manager), 0700))
	t.Setenv("MODE", mode)
	t.Setenv("STATE", d+"/retry")
	t.Setenv("PATH", d+":/usr/bin:/bin")
	return &cutover{stopping: true, crossed: true, closed: true, reader: stopReader{proc: d + "/proc", cgroups: d + "/cg"}, upgradePlan: &upgradePlan{RunDir: d + "/run", ControlUnit: "fixture.service", Cold: config{Units: []string{"fixture.service", "side.service"}, Data: d + "/data", ReserveBytes: 1}}}
}

func TestHoldFinalProof(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		retry  bool
		detail string
	}{
		{"stop-failed", false, "停止命令"}, {"still-alive", false, "主PID=99"}, {"query-error", false, "状态查询失败"},
		{"cgroup-alive", false, "进程组仍有进程"}, {"query-timeout", false, "deadline exceeded"},
		{"retry-alive", true, "主PID=99"}, {"retry-stop-failed", true, "停止命令"},
		{"stopped", true, ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			u := holdFixture(t, tc.mode)
			if tc.mode == "query-timeout" {
				u.reader.timeout = 100 * time.Millisecond
			}
			if tc.mode == "cgroup-alive" {
				must(t, os.WriteFile(u.reader.cgroups+"/fixture/cgroup.events", []byte("populated 1\n"), 0600))
			}
			state, cause := u.failed()
			err := u.finish(state, cause)
			b, readErr := os.ReadFile(u.RunDir + "/result.json")
			must(t, readErr)
			var got result
			must(t, json.Unmarshal(b, &got))
			want, code := "HOLD_BLOCKED", 21
			if tc.detail == "" {
				want, code = "HOLD_STOPPED", 20
			}
			if exitCode(err) != code || got.Step != want || got.Proof == nil || !strings.Contains(strings.Join(got.Proof.Unconfirmed, " "), tc.detail) {
				t.Fatalf("%s: %v", b, err)
			}
			if !u.closed || u.serving {
				t.Fatal("状态未明时不应开入口")
			}
			_, statErr := os.Stat(u.RunDir + "/hold.json")
			if (statErr == nil) != tc.retry || strings.Contains(got.Proof.Stage, "重试失败") != tc.retry {
				t.Fatalf("留存或重试的时机不符：%s", b)
			}
			if code == 20 && (len(got.Proof.Confirmed) != 3 || len(got.Proof.Unconfirmed) != 0) {
				t.Fatalf("缺确认项：%s", b)
			}
		})
	}
}

func TestHoldExternalDatabaseOwner(t *testing.T) {
	u := holdFixture(t, "external")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// 同一个库通过另一路径被外部进程打开；不能仅靠文件名字判断。
	link := u.RunDir + "/alias"
	must(t, os.Link(u.Cold.Data+"/oryn.db", link))
	f, err := os.Open(link)
	must(t, err)
	child := exec.CommandContext(ctx, "/bin/sleep", "60")
	child.ExtraFiles = []*os.File{f}
	must(t, child.Start())
	defer func() { cancel(); _ = child.Wait() }()
	must(t, f.Close())
	pid := child.Process.Pid
	must(t, os.Symlink(fmt.Sprintf("/proc/%d", pid), fmt.Sprintf("%s/%d", u.reader.proc, pid)))
	state, cause := u.failed()
	err = u.finish(state, cause)
	if state != "HOLD_BLOCKED" || exitCode(err) != 21 || !slices.Contains(u.proof.Holders, pid) || !strings.Contains(err.Error(), "仍占用数据库") {
		t.Fatalf("%#v %v", u.proof, err)
	}
	if _, err := os.Stat(u.RunDir + "/hold"); !os.IsNotExist(err) {
		t.Fatal("库被占用时不应复制")
	}
	// 整份恢复从独立命令进入，不能因为升级单元已停止就漏掉脱离它的持有者。
	snap := t.TempDir()
	c := u.Cold
	c.Backup = snap
	c.UpgradeUnit = "upgrade.service"
	c.Schema = 202
	c.Files = []string{link}
	raw, err := json.Marshal(snapshot{Config: c, Hashes: []string{"unused", "unused"}})
	must(t, err)
	must(t, os.WriteFile(filepath.Join(snap, "manifest.json"), raw, 0600))
	err = restore(snap, digest(raw), true)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(pid)) || !strings.Contains(err.Error(), "仍占用数据库") {
		t.Fatalf("整份恢复没有报出占用 PID %d：%v", pid, err)
	}
	if _, err := os.Stat(filepath.Join(snap, "before-restore")); !os.IsNotExist(err) {
		t.Fatal("占用期间不能开始整份恢复")
	}
}

func TestHoldRecheckBeforePublish(t *testing.T) {
	u := holdFixture(t, "stopped")
	state, cause := u.failed()
	if state != "HOLD_STOPPED" {
		t.Fatal(state, cause)
	}
	// 服务刚刚停净，但另存完成到最终结果落盘之间又出现了写入者。
	must(t, os.WriteFile(u.reader.cgroups+"/fixture/cgroup.events", []byte("populated 1\n"), 0600))
	if err := u.finish(state, cause); exitCode(err) != 21 || !errors.Is(err, cause) {
		t.Fatalf("仍误报停止或丢掉重试错误：%v", err)
	}
}

func TestMappedDatabaseStillBusy(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "oryn.db")
	must(t, os.WriteFile(p, []byte("mapped"), 0600))
	f, err := os.Open(p)
	must(t, err)
	buf, err := unix.Mmap(int(f.Fd()), 0, 6, unix.PROT_READ, unix.MAP_PRIVATE)
	must(t, err)
	defer unix.Munmap(buf)
	must(t, f.Close())
	must(t, os.Symlink("/proc/self", filepath.Join(d, fmt.Sprint(os.Getpid()))))
	pids, err := (stopReader{proc: d}).openers(t.Context(), d)
	must(t, err)
	if !slices.Contains(pids, os.Getpid()) {
		t.Fatal("文件已关闭但映射仍在，不能宣称停净")
	}
}

func TestFalseSuccessStaysPartial(t *testing.T) {
	for _, status := range []string{"UPGRADED", "HOLD_RUNNING", "ROLLED_BACK", "CANCELLED"} {
		t.Run(status, func(t *testing.T) {
			u := holdFixture(t, "closed")
			err := u.finish(status, nil)
			if err == nil || !strings.Contains(err.Error(), "PARTIAL") {
				t.Fatal("入口未开误报成功", err)
			}
		})
	}
}
